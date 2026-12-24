package rekonstruktion

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/cespare/xxhash/v2"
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
	wechsel []statusWechsel
	halte   []haltMinute
}

type statusWechsel struct {
	t      uint32
	status uint8
}

// haltMinute ist eine Station (stationsTeil) und die Minute der Sollabfahrt, am letzten Halt der Ankunft.
type haltMinute struct {
	station string
	minute  int64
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
	ab := z.fahrtStand[schluessel]
	z.mu.Unlock()
	rows, err := q.CH.Zeilen(ctx, abfrageFahrtStatus, `SELECT trip_id, cityHash64(trip_id), toUInt32(toUnixTimestamp(abgerufen)), fahrt_status
		FROM echtzeit_fahrt_aenderung WHERE quelle = ? AND start_datum = ? AND abgerufen >= ? ORDER BY trip_id, abgerufen`, quelle, z.Datum.Zeit(), time.Unix(int64(ab), 0).UTC())
	if err != nil {
		return fehler(err)
	}
	je := map[int32][]statusWechsel{}
	zusatz := map[string][]statusWechsel{}
	hoechste := ab
	for rows.Next() {
		var trip string
		var hash uint64
		var w statusWechsel
		if err := rows.Scan(&trip, &hash, &w.t, &w.status); err != nil {
			rows.Close()
			return fehler(err)
		}
		hoechste = max(hoechste, w.t)
		f, ok := p.FahrtNachHash(hash)
		if !ok {
			f, ok = z.nachfolger[hash]
		}
		if ok {
			je[f] = append(je[f], w)
		} else if _, kennt := z.zusatz[trip]; kennt || w.status == fahrtZusaetzlich || zusatz[trip] != nil {
			zusatz[trip] = append(zusatz[trip], w)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return fehler(err)
	}
	halte, err := q.zusatzHalte(ctx, z, quelle, zusatz)
	if err != nil {
		return fehler(err)
	}
	z.fuegeFahrtStatus(p, quelle, je, zusatz, halte)
	z.mu.Lock()
	if z.fahrtStand == nil {
		z.fahrtStand = map[string]uint32{}
	}
	z.fahrtStand[schluessel] = hoechste
	z.mu.Unlock()
	return nil
}

// zusatzHalte lädt die Halte der zusätzlichen Fahrten, die z noch ohne Halte kennt.
func (q CHQuelle) zusatzHalte(ctx context.Context, z *Zeitleiste, quelle string, neu map[string][]statusWechsel) (map[string][]haltMinute, error) {
	var trips []string
	for trip := range neu {
		if len(z.zusatz[trip].halte) == 0 {
			trips = append(trips, trip)
		}
	}
	slices.Sort(trips)
	halte := map[string][]haltMinute{}
	for teil := range slices.Chunk(trips, zusatzStapel) {
		if err := q.ladeZusatzHalte(ctx, z.Datum, quelle, teil, halte); err != nil {
			return nil, err
		}
	}
	return halte, nil
}

// zusatzStapel: so viele Fahrten nennt eine Abfrage. DELFI hat am Tag rund 2.900 zusätzliche mit Kennungen von 90 Zeichen;
// alle zusammen überschreiten die 256 KiB, die ClickHouse für eine Abfrage zulässt.
const zusatzStapel = 500

func (q CHQuelle) ladeZusatzHalte(ctx context.Context, tag Datum, quelle string, trips []string, halte map[string][]haltMinute) error {
	rows, err := q.CH.Zeilen(ctx, abfrageZusatzHalte, `SELECT trip_id, stop_id, ifNull(toInt64(toUnixTimestamp(argMin(coalesce(ab_zeit, an_zeit), abgerufen))), toInt64(0)) -
			argMin(toInt64(coalesce(if(ab_zeit IS NULL, an_verspaetung, ab_verspaetung), 0)), abgerufen)
		FROM echtzeit_aenderung WHERE quelle = ? AND start_datum = ? AND trip_id IN (?) GROUP BY trip_id, stop_sequence, stop_id ORDER BY trip_id, stop_sequence`,
		quelle, tag.Zeit(), trips)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var trip, stop string
		var soll int64
		if err := rows.Scan(&trip, &stop, &soll); err != nil {
			return err
		}
		if soll > 0 {
			halte[trip] = append(halte[trip], haltMinute{stationsTeil(stop), soll / 60})
		}
	}
	return rows.Err()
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

// fuegeFahrtStatus übernimmt Wechsel des Status und ordnet zusätzliche Fahrten den ausgefallenen zu, an deren Stelle sie
// fahren.
func (z *Zeitleiste) fuegeFahrtStatus(p *Fahrplan, quelle string, je map[int32][]statusWechsel, zusatz map[string][]statusWechsel, halte map[string][]haltMinute) {
	z.mu.Lock()
	defer z.mu.Unlock()
	if len(je) == 0 && len(zusatz) == 0 {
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
			if w.status == fahrtFaelltAus || w.status == fahrtGeloescht {
				x.ps |= ausgefallenPs
				z.faelltAus[f] = true
			}
			neu = append(neu, x)
		}
		z.nimm(quelle, f, neu, true)
	}
	for trip, ws := range zusatz {
		e := z.zusatz[trip]
		e.wechsel = append(e.wechsel, ws...)
		if len(e.halte) == 0 {
			e.halte = halte[trip]
		}
		z.zusatz[trip] = e
	}
	z.ordneErsatzZu(p, quelle)
}

// ordneErsatzZu vermerkt an ausgefallenen Fahrten die zusätzlichen, die an ihrer Stelle fahren (Aufruf mit gehaltenem z.mu).
func (z *Zeitleiste) ordneErsatzZu(p *Fahrplan, quelle string) {
	if len(z.zusatz) == 0 || len(z.faelltAus) == 0 {
		return
	}
	basis := z.Datum.Basis(p.Zone)
	wo := func(h haltMinute) uint64 { return xxhash.Sum64String(h.station) ^ uint64(h.minute)*0x9E3779B97F4A7C15 }
	an := map[uint64][]int32{}
	for f := range z.faelltAus {
		s, e := p.Positionen(f)
		for i := s; i < e; i++ {
			k := wo(haltMinute{stationsTeil(p.Halte[p.HaltIdx[i]].ID), (basis + int64(p.Ab[i])) / 60})
			an[k] = append(an[k], f)
		}
	}
	for _, x := range z.zusatz {
		treffer := map[int32]int{}
		for _, h := range x.halte {
			gezaehlt := map[int32]bool{} // je Halt eine Fahrt höchstens einmal
			for m := int64(-ersatzMinuten); m <= ersatzMinuten; m++ {
				for _, f := range an[wo(haltMinute{h.station, h.minute + m})] {
					if !gezaehlt[f] {
						gezaehlt[f] = true
						treffer[f]++
					}
				}
			}
		}
		for f, n := range treffer {
			if s, e := p.Positionen(f); float64(n) < ersatzAnteil*float64(e-s) {
				continue
			}
			var neu []aenderung
			for _, w := range x.wechsel {
				a := aenderung{t: z.schritt(w.t), ps: ganzeFahrt << 12, an: ersatzFaehrt, ab: keinWert}
				if w.status == fahrtFaelltAus || w.status == fahrtGeloescht {
					a.an = ersatzFaelltAus
				}
				neu = append(neu, a)
			}
			z.nimm(quelle, f, neu, true)
		}
	}
}
