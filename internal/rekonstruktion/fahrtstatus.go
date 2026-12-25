package rekonstruktion

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
)

// Status ganzer Fahrten: DELFI nennt die meisten Ausfälle nur je Fahrt, ohne einen Halt (am 15.12.2026 waren es 4.527, davon
// 2.128 ohne eine einzige Angabe zu ihren Halten). echtzeit_fahrt_aenderung hält jeden Wechsel fest.
const (
	fahrtZusaetzlich = 1
	fahrtFaelltAus   = 3
	fahrtGeloescht   = 7
)

// zusatzfahrt ist eine Fahrt, die nicht im Fahrplan steht: ihre Wechsel und die Halte mit ihrer Sollzeit.
type zusatzfahrt struct {
	wechsel map[statusWechsel]bool
	halte   map[zusatzHalt]zusatzSoll
}

type statusWechsel struct {
	t      uint32
	status uint8
}

// zusatzHalt ist ein Halt einer zusätzlichen Fahrt: stop_sequence und Station (stationsTeil).
type zusatzHalt struct {
	seq     uint32
	station string
}

// zusatzSoll ist die Minute der Sollabfahrt, am letzten Halt der Ankunft, aus der ersten Meldung zum Halt.
type zusatzSoll struct {
	t      uint32
	minute int64
}

// zusatzMeldung ist die erste Meldung zu einem Halt einer zusätzlichen Fahrt.
type zusatzMeldung struct {
	trip string
	halt zusatzHalt
	soll zusatzSoll
}

// Eine zusätzliche Fahrt fährt an der Stelle einer ausgefallenen, wenn sie mindestens ersatzAnteil ihrer Halte höchstens
// ersatzMinuten neben deren Sollzeit nennt. DELFI nimmt so am Tag gut 70 Fahrten heraus und stellt sie unter neuer Kennung
// wieder ein, etwa mit anderem Gleis.
const (
	ersatzAnteil  = 0.6
	ersatzMinuten = 2
)

var (
	abfrageFahrtStatus = datenbank.Benenne("fahrt_status")
	abfrageZusatzHalte = datenbank.Benenne("zusatz_halte")
)

// ladeFahrtStatus lädt die neuen Wechsel des Status ganzer Fahrten einer direkten Quelle und zu neuen zusätzlichen Fahrten
// ihre Halte. Das Ergebnis hängt nicht davon ab, in wie vielen Schritten ein Tag lädt.
func (q CHQuelle) ladeFahrtStatus(ctx context.Context, p *Fahrplan, z *Zeitleiste, quelle string) error {
	fehler := func(err error) error {
		return fmt.Errorf("Ausfälle ganzer Fahrten von %s für den %s lassen sich nicht laden: %w", quelle, z.Datum, err)
	}
	schluessel := quelle + "/fahrt"
	z.mu.Lock()
	ab, halteAb := z.abGesperrt(schluessel, z.fahrtStand[schluessel]), z.abGesperrt(schluessel+"/halte", z.fahrtStand[schluessel+"/halte"])
	z.mu.Unlock()
	rows, err := q.CH.Zeilen(ctx, abfrageFahrtStatus, `SELECT trip_id, cityHash64(trip_id), toUInt32(toUnixTimestamp(abgerufen)), fahrt_status
		FROM echtzeit_fahrt_aenderung WHERE quelle = ? AND start_datum = ? AND abgerufen >= ? ORDER BY trip_id, abgerufen`, quelle, z.Datum.Zeit(), time.Unix(int64(ab), 0).UTC())
	if err != nil {
		return fehler(err)
	}
	je := map[int32][]statusWechsel{}
	zusatz := map[string][]statusWechsel{}
	hoechste := ab
	err = leseFahrtStatus(rows, func(trip string, hash uint64, ws []statusWechsel) {
		for _, w := range ws {
			hoechste = max(hoechste, w.t)
		}
		f, ok := p.FahrtNachHash(hash)
		if !ok {
			f, ok = z.nachfolger[hash]
		}
		if ok {
			je[f] = append(je[f], ws...)
		} else {
			zusatz[trip] = append(zusatz[trip], ws...)
		}
	})
	rows.Close()
	var halte []zusatzMeldung
	var halteBis uint32
	if err == nil {
		halte, halteBis, err = q.zusatzHalte(ctx, z.Datum, quelle, halteAb)
	}
	// Auch nach einem Fehler: Schließt der Tag gleich danach (Auskunft.schliesse), fragt niemand mehr nach dem, was schon da ist.
	z.fuegeFahrtStatus(p, quelle, je, zusatz, halte)
	if err != nil {
		return fehler(err)
	}
	z.mu.Lock()
	if z.fahrtStand == nil {
		z.fahrtStand = map[string]uint32{}
	}
	z.fahrtStand[schluessel], z.fahrtStand[schluessel+"/halte"] = max(z.fahrtStand[schluessel], hoechste), max(z.fahrtStand[schluessel+"/halte"], halteBis)
	z.mu.Unlock()
	return nil
}

// leseFahrtStatus gibt die Wechsel je Fahrt an ab, wie die Abfrage sie ordnet. Nach einem Fehler fehlt die letzte Fahrt: Von ihr kam
// vielleicht der Ausfall, aber nicht mehr, dass sie doch fährt.
func leseFahrtStatus(rows ergebniszeilen, ab func(trip string, hash uint64, ws []statusWechsel)) error {
	var fahrt string
	var fahrtHash uint64
	var ws []statusWechsel
	for rows.Next() {
		var trip string
		var hash uint64
		var w statusWechsel
		if err := rows.Scan(&trip, &hash, &w.t, &w.status); err != nil {
			return err
		}
		if len(ws) > 0 && trip != fahrt {
			ab(fahrt, fahrtHash, ws)
			ws = ws[:0]
		}
		fahrt, fahrtHash, ws = trip, hash, append(ws, w)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(ws) > 0 {
		ab(fahrt, fahrtHash, ws)
	}
	return nil
}

// zusatzHalte lädt die Halte zusätzlicher Fahrten aus den Meldungen seit ab und liefert die letzte Abrufzeit. Eine solche Fahrt
// nennt ihre Halte oft nicht alle auf einmal; darum zählt jede neue Meldung, nicht nur ein neuer Status.
func (q CHQuelle) zusatzHalte(ctx context.Context, tag Datum, quelle string, ab uint32) ([]zusatzMeldung, uint32, error) {
	rows, err := q.CH.Zeilen(ctx, abfrageZusatzHalte, `SELECT trip_id, stop_sequence, stop_id, toUInt32(toUnixTimestamp(min(abgerufen))), min((abgerufen, soll)).2, toUInt32(toUnixTimestamp(max(abgerufen)))
		FROM (SELECT trip_id, stop_sequence, stop_id, abgerufen, toInt64(toUnixTimestamp(assumeNotNull(coalesce(ab_zeit, an_zeit)))) - ifNull(if(ab_zeit IS NULL, an_verspaetung, ab_verspaetung), toInt32(0)) AS soll
			FROM echtzeit_aenderung WHERE quelle = ? AND start_datum = ? AND abgerufen >= ? AND fahrt_status = ? AND (ab_zeit IS NOT NULL OR an_zeit IS NOT NULL))
		GROUP BY trip_id, stop_sequence, stop_id`, quelle, tag.Zeit(), time.Unix(int64(ab), 0).UTC(), uint8(fahrtZusaetzlich))
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var aus []zusatzMeldung
	var bis uint32
	for rows.Next() {
		var x zusatzMeldung
		var stop string
		var soll int64
		var letzte uint32
		if err := rows.Scan(&x.trip, &x.halt.seq, &stop, &x.soll.t, &soll, &letzte); err != nil {
			return nil, 0, err
		}
		x.halt.station, x.soll.minute = stationsTeil(stop), soll/60
		aus, bis = append(aus, x), max(bis, letzte)
	}
	return aus, bis, rows.Err()
}

// stationsTeil kürzt eine DHID (de:05315:11201:2:3) auf die Station; andere Kennungen bleiben ganz.
func stationsTeil(id string) string {
	n := 0
	for i, c := range id {
		if c == ':' {
			if n++; n == 3 {
				return id[:i]
			}
		}
	}
	return id
}

// fuegeFahrtStatus übernimmt Wechsel des Status und die Halte zusätzlicher Fahrten und ordnet diese den ausgefallenen zu, an
// deren Stelle sie fahren. zusatz sind Wechsel von Fahrten, die der Fahrplan nicht kennt.
func (z *Zeitleiste) fuegeFahrtStatus(p *Fahrplan, quelle string, je map[int32][]statusWechsel, zusatz map[string][]statusWechsel, halte []zusatzMeldung) {
	z.mu.Lock()
	defer z.mu.Unlock()
	if len(je) == 0 && len(zusatz) == 0 && len(halte) == 0 {
		return
	}
	z.oeffne()
	if z.zusatz == nil {
		z.zusatz, z.faelltAus = map[string]zusatzfahrt{}, map[int32]bool{}
	}
	for f, ws := range je {
		var neu []aenderung
		for _, w := range ws {
			x := aenderung{t: z.schritt(w.t), ps: ganzeFahrt << 12, an: keinWert, ab: keinWert}
			if w.faelltAus() {
				x.ps |= ausgefallenPs
				z.faelltAus[f] = true
			}
			neu = append(neu, x)
		}
		z.nimm(quelle, f, neu, true)
	}
	fahrt := func(trip string) zusatzfahrt {
		e, ok := z.zusatz[trip]
		if !ok {
			e = zusatzfahrt{map[statusWechsel]bool{}, map[zusatzHalt]zusatzSoll{}}
			z.zusatz[trip] = e
		}
		return e
	}
	for trip, ws := range zusatz {
		for _, w := range ws {
			fahrt(trip).wechsel[w] = true
		}
	}
	for _, x := range halte { // je Halt gilt die früheste Meldung, gleich in welcher Reihenfolge sie laden
		e := fahrt(x.trip)
		if alt, ok := e.halte[x.halt]; !ok || x.soll.t < alt.t || x.soll.t == alt.t && x.soll.minute < alt.minute {
			e.halte[x.halt] = x.soll
		}
	}
	z.ordneErsatzZu(p, quelle)
}

func (w statusWechsel) faelltAus() bool {
	return w.status == fahrtFaelltAus || w.status == fahrtGeloescht
}

// ordneErsatzZu vermerkt an ausgefallenen Fahrten, wann eine zusätzliche an ihrer Stelle fährt (Aufruf mit gehaltenem z.mu).
// Der Vermerk entsteht jedes Mal ganz neu: Er hängt an allen bekannten Halten, nicht an denen beim ersten Laden.
func (z *Zeitleiste) ordneErsatzZu(p *Fahrplan, quelle string) {
	type stelle struct{ f, pos int32 }
	type ort struct {
		station string
		minute  int64
	}
	basis := z.Datum.Basis(p.Zone)
	an := map[ort][]stelle{}
	for f := range z.faelltAus {
		s, e := p.Positionen(f)
		for i := s; i < e; i++ {
			k := ort{stationsTeil(p.Halte[p.HaltIdx[i]].ID), (basis + int64(p.Ab[i])) / 60}
			an[k] = append(an[k], stelle{f, i - s})
		}
	}
	ersatz := map[int32][]zusatzfahrt{}
	for _, x := range z.zusatz {
		if !slices.ContainsFunc(slices.Collect(maps.Keys(x.wechsel)), func(w statusWechsel) bool { return w.status == fahrtZusaetzlich }) {
			continue
		}
		treffer := map[stelle]bool{}
		for h, soll := range x.halte {
			for m := int64(-ersatzMinuten); m <= ersatzMinuten; m++ {
				for _, w := range an[ort{h.station, soll.minute + m}] {
					treffer[w] = true
				}
			}
		}
		je := map[int32]int{}
		for w := range treffer {
			je[w.f]++
		}
		for f, n := range je {
			if s, e := p.Positionen(f); float64(n) >= ersatzAnteil*float64(e-s) {
				ersatz[f] = append(ersatz[f], x)
			}
		}
	}
	for f := range z.faelltAus {
		vorher := len(z.jeFahrt[f])
		z.jeFahrt[f] = slices.DeleteFunc(z.jeFahrt[f], func(x aenderung) bool { return x.zurFahrt() && x.an != keinWert })
		z.zeilen += len(z.jeFahrt[f]) - vorher
		z.nimm(quelle, f, z.ersatzZeiten(ersatz[f]), true)
	}
}

// ersatzZeiten liefert die Schritte, ab denen von den Fahrten mindestens eine fährt oder keine mehr.
func (z *Zeitleiste) ersatzZeiten(fahrten []zusatzfahrt) []aenderung {
	type wechsel struct {
		t     uint16
		fahrt int
		aus   bool
	}
	var alle []wechsel
	for i, x := range fahrten {
		for w := range x.wechsel {
			alle = append(alle, wechsel{z.schritt(w.t), i, w.faelltAus()})
		}
	}
	slices.SortFunc(alle, func(a, b wechsel) int { return cmp.Or(cmp.Compare(a.t, b.t), cmp.Compare(b2i(a.aus), b2i(b.aus))) })
	faehrt := make([]bool, len(fahrten))
	var aus []aenderung
	vorher := false
	for i, w := range alle {
		faehrt[w.fahrt] = !w.aus
		if i+1 < len(alle) && alle[i+1].t == w.t {
			continue
		}
		if jetzt := slices.Contains(faehrt, true); jetzt != vorher {
			x := aenderung{t: w.t, ps: ganzeFahrt << 12, an: ersatzFaehrt, ab: keinWert}
			if !jetzt {
				x.an = ersatzFaelltAus
			}
			aus, vorher = append(aus, x), jetzt
		}
	}
	return aus
}
