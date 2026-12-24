package verarbeitung

import (
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/MobilityData/gtfs-realtime-bindings/golang/gtfs"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/oepnvnet/server/internal/rohspeicher"
)

// GTFSRT liest GTFS-Realtime-Feeds. Er merkt sich je Halt, Fahrt und Meldung einen
// Fingerabdruck und schreibt nur, was sich geändert hat.
type GTFSRT struct {
	mu      sync.Mutex
	halte   map[string]map[uint64]uint64 // je Startdatum: Schlüssel (schluessel) → Fingerabdruck
	fahrten map[string]map[uint64]uint64
	meldung map[uint64]uint64
}

func NeuGTFSRT() *GTFSRT {
	return &GTFSRT{halte: map[string]map[uint64]uint64{}, fahrten: map[string]map[uint64]uint64{}, meldung: map[uint64]uint64{}}
}

// neu meldet, ob sich der Fingerabdruck geändert hat, und merkt ihn sich.
func neu(m map[string]map[uint64]uint64, tag string, schluessel, fa uint64) bool {
	t := m[tag]
	if t == nil {
		t = map[uint64]uint64{}
		m[tag] = t
	}
	if alt, ok := t[schluessel]; ok && alt == fa {
		return false
	}
	t[schluessel] = fa
	return true
}

// haltSchluessel ist der Schlüssel eines Halts einer Fahrt, ohne einen Text zu bauen (jeder Abruf von DELFI hat rund
// 100.000 Halte).
func haltSchluessel(quelle, trip string, seq uint32, stop string) uint64 {
	h := fnvBasis
	h.text(quelle)
	h.trenner()
	h.text(trip)
	h.trenner()
	h.zahl(uint64(seq))
	h.text(stop)
	return uint64(h)
}

// raeume vergisst Betriebstage, die mehr als zwei Tage vor dem Abrufzeitpunkt liegen.
func raeume(m map[string]map[uint64]uint64, abgerufen time.Time) {
	grenze := abgerufen.AddDate(0, 0, -2).Format("20060102")
	for tag := range m {
		if tag < grenze {
			delete(m, tag)
		}
	}
}

// feedZerlegen liefert Kopf und Einträge einer FeedMessage als rohe Bytes, ohne sie zu entpacken.
func feedZerlegen(b []byte) (kopf []byte, eintraege [][]byte, err error) {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return nil, nil, protowire.ParseError(n)
		}
		b = b[n:]
		if typ == protowire.BytesType && (num == 1 || num == 2) {
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return nil, nil, protowire.ParseError(m)
			}
			if num == 1 {
				kopf = v
			} else {
				eintraege = append(eintraege, v)
			}
			b = b[m:]
			continue
		}
		m := protowire.ConsumeFieldValue(num, typ, b)
		if m < 0 {
			return nil, nil, protowire.ParseError(m)
		}
		b = b[m:]
	}
	return kopf, eintraege, nil
}

func unixZeit(e *gtfs.TripUpdate_StopTimeEvent) *time.Time {
	if e == nil || e.Time == nil || *e.Time == 0 {
		return nil
	}
	return zeiger(time.Unix(*e.Time, 0).UTC())
}

func verspaetung(e *gtfs.TripUpdate_StopTimeEvent) *int32 {
	if e == nil || e.Delay == nil {
		return nil
	}
	return zeiger(*e.Delay)
}

func text(t *gtfs.TranslatedString) string {
	if t == nil || len(t.Translation) == 0 {
		return ""
	}
	for _, tr := range t.Translation {
		if tr.GetLanguage() == "de" {
			return tr.GetText()
		}
	}
	return t.Translation[0].GetText()
}

func (p *GTFSRT) Verarbeite(k Kontext, aus Ausgabe) error {
	d := k.Datensatz
	if d.Art != rohspeicher.ArtAntwort || len(d.Inhalt) == 0 {
		return nil
	}
	// Einträge einzeln entpacken: der ganze gtfs.de-Feed belegte als Go-Objekte rund 444 MB.
	kopfRoh, eintraege, err := feedZerlegen(d.Inhalt)
	var kopf gtfs.FeedHeader
	if err == nil {
		err = proto.Unmarshal(kopfRoh, &kopf)
	}
	if err != nil {
		return fmt.Errorf("GTFS-RT-Feed von %s ist kein lesbares Protobuf: %w", d.Strom, err)
	}
	zone := k.Zone
	if zone == nil {
		zone = time.UTC
	}
	feedZeit := d.Zeit
	if ts := kopf.GetTimestamp(); ts > 0 {
		feedZeit = time.Unix(int64(ts), 0).UTC()
	}
	ortsdatum := feedZeit.In(zone).Format("20060102")

	p.mu.Lock()
	defer p.mu.Unlock()
	raeume(p.halte, d.Zeit)
	raeume(p.fahrten, d.Zeit)

	e := &gtfs.FeedEntity{}
	for _, roh := range eintraege {
		e.Reset()
		if err := proto.Unmarshal(roh, e); err != nil {
			return fmt.Errorf("Eintrag im GTFS-RT-Feed von %s ist kein lesbares Protobuf: %w", d.Strom, err)
		}
		if tu := e.TripUpdate; tu != nil {
			trip := tu.GetTrip()
			start := trip.GetStartDate()
			if start == "" {
				start = ortsdatum
			}
			startDatum := datum(start)
			tripID, route := trip.GetTripId(), trip.GetRouteId()
			fahrtStatus := uint8(trip.GetScheduleRelationship())
			fahrzeug := tu.GetVehicle().GetId()
			if fahrzeug == "" {
				fahrzeug = tu.GetVehicle().GetLabel()
			}
			fschl := schluessel(k.Quelle, tripID)
			if neu(p.fahrten, start, fschl, fingerabdruck(route, fahrtStatus, fahrzeug)) {
				if err := aus.Fuege("echtzeit_fahrt", k.Quelle, d.Zeit, startDatum, tripID, route, fahrtStatus, fahrzeug); err != nil {
					return err
				}
			}
			// Ein eigener Schlüssel hält den Status fest, sobald eine Fahrt einmal nicht planmäßig war: So kommt jeder Wechsel
			// in echtzeit_fahrt_aenderung, auch der zurück, und die vielen immer planmäßigen Fahrten nicht.
			wschl := schluessel(k.Quelle, tripID, "wechsel")
			if _, kennt := p.fahrten[start][wschl]; (kennt || fahrtStatus != 0) && neu(p.fahrten, start, wschl, uint64(fahrtStatus)) {
				if err := aus.Fuege("echtzeit_fahrt_aenderung", k.Quelle, d.Zeit, startDatum, tripID, fahrtStatus); err != nil {
					return err
				}
			}
			for _, s := range tu.StopTimeUpdate {
				anZeit, anVer := unixZeit(s.Arrival), verspaetung(s.Arrival)
				abZeit, abVer := unixZeit(s.Departure), verspaetung(s.Departure)
				haltStatus := uint8(s.GetScheduleRelationship())
				seq := s.GetStopSequence()
				hschl := haltSchluessel(k.Quelle, tripID, seq, s.GetStopId())
				fa := fingerabdruck(s.GetStopId(), anZeit, anVer, abZeit, abVer, haltStatus, fahrtStatus)
				if !neu(p.halte, start, hschl, fa) {
					continue
				}
				if err := aus.Fuege("echtzeit_aenderung", k.Quelle, d.Zeit, feedZeit, startDatum, tripID, route, seq, s.GetStopId(), anZeit, anVer, abZeit, abVer, haltStatus, fahrtStatus); err != nil {
					return err
				}
			}
		}
		if a := e.Alert; a != nil {
			var beginn, ende *time.Time
			for _, z := range a.ActivePeriod {
				if z.Start != nil && (beginn == nil || time.Unix(int64(*z.Start), 0).Before(*beginn)) {
					beginn = zeiger(time.Unix(int64(*z.Start), 0).UTC())
				}
				if z.End != nil && (ende == nil || time.Unix(int64(*z.End), 0).After(*ende)) {
					ende = zeiger(time.Unix(int64(*z.End), 0).UTC())
				}
			}
			linien, halte, fahrten := []string{}, []string{}, []string{}
			for _, ie := range a.InformedEntity {
				if r := ie.GetRouteId(); r != "" && !slices.Contains(linien, r) {
					linien = append(linien, r)
				}
				if s := ie.GetStopId(); s != "" && !slices.Contains(halte, s) {
					halte = append(halte, s)
				}
				if t := ie.GetTrip().GetTripId(); t != "" && !slices.Contains(fahrten, t) {
					fahrten = append(fahrten, t)
				}
			}
			kopf, beschreibung := text(a.HeaderText), text(a.DescriptionText)
			id := schluessel(k.Quelle, e.GetId())
			fa := fingerabdruck(beginn, ende, a.GetCause(), a.GetEffect(), kopf, beschreibung, linien, halte, fahrten)
			if alt, ok := p.meldung[id]; ok && alt == fa {
				continue
			}
			p.meldung[id] = fa
			if err := aus.Fuege("meldung", k.Quelle, e.GetId(), d.Zeit, beginn, ende, uint16(a.GetCause()), uint16(a.GetEffect()), kopf, beschreibung, linien, halte, fahrten); err != nil {
				return err
			}
		}
	}
	return nil
}
