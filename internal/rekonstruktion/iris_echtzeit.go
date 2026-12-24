package rekonstruktion

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/cespare/xxhash/v2"
	"github.com/oepnvnet/server/internal/datenbank"
)

// Echtzeit aus IRIS (DB): Ist-Zeiten und Ausfälle je Bahnhof. IRIS ergänzt die Echtzeit jeder anderen Quelle, statt mit ihr
// um den Rang zu streiten (15.12.2026, je Halt verglichen): DELFI meldete von 724 ganz ausgefallenen Zügen und S-Bahnen
// zwei, kannte dafür fünf Minuten vor der Abfahrt mehr Verspätungen (IRIS fragt der Sammler je Bahnhof nur alle paar
// Minuten ab). Darum gilt je Halt die jüngste Meldung, und einen Ausfall aus IRIS nimmt nur IRIS zurück. IRIS kennt keine
// Trip-IDs; eine Meldung findet ihre Fahrt über Zugnummer (trip_short_name) und Soll-Minute am Halt. Derselbe Zug
// ist zur selben geplanten Minute nur an einem Halt; Schlüssel, die auf mehrere Fahrten passen, bleiben ungenutzt.

// irisZeile ist eine Meldung aus IRIS zu einem Halt: Zugnummer, Soll und Ist (Unix-Sekunden, Ist 0: ohne Angabe),
// Abrufzeit, Ankunft oder Abfahrt und ob der Halt ausfällt.
type irisZeile struct {
	zug       string
	soll, ist int64
	t         uint32
	abfahrt   bool
	ausfall   bool
}

// irisZiel ist Fahrt und Position im Fahrplan; f < 0: mehrdeutig.
type irisZiel struct{ f, pos int32 }

// irisVerzeichnis findet Fahrt und Halt zu Zugnummer und Soll-Minute: nach Schlüssel sortiert, 16 Byte je Eintrag (eine
// Map mit der Zugnummer als Text brauchte rund das Fünffache; ein Tag hat rund eine Million Einträge).
type irisVerzeichnis []irisEintrag

type irisEintrag struct {
	k uint64
	z irisZiel
}

// irisSchluesselVon fasst Zugnummer und Soll-Minute (Unix-Sekunden / 60) zusammen.
func irisSchluesselVon(zug string, minute int64) uint64 {
	return xxhash.Sum64String(zug) ^ uint64(minute)*0x9E3779B97F4A7C15
}

func (v irisVerzeichnis) finde(zug string, minute int64) (irisZiel, bool) {
	k := irisSchluesselVon(zug, minute)
	i, ok := slices.BinarySearchFunc(v, k, func(e irisEintrag, k uint64) int { return cmp.Compare(e.k, k) })
	if !ok {
		return irisZiel{}, false
	}
	return v[i].z, true
}

// irisIndex ordnet je Fahrt des Tages d mit Zugnummer in den Verkehrsklassen klassen jeder Soll-Ankunft und
// -Abfahrt ihre Position zu.
func irisIndex(p *Fahrplan, d Datum, klassen []string) irisVerzeichnis {
	basis := d.Basis(p.Zone)
	var alle irisVerzeichnis
	for _, f := range p.Aktiv(d) {
		x := p.Fahrten[f]
		if x.Nummer == "" || x.OhneSollzeiten || !slices.Contains(klassen, Verkehrsklasse(p.Linien[x.Linie].Typ)) {
			continue
		}
		a, e := p.Positionen(f)
		for k := a; k < e; k++ {
			ziel := irisZiel{f, k - a}
			alle = append(alle, irisEintrag{irisSchluesselVon(x.Nummer, (basis+int64(p.An[k]))/60), ziel})
			if p.Ab[k] != p.An[k] {
				alle = append(alle, irisEintrag{irisSchluesselVon(x.Nummer, (basis+int64(p.Ab[k]))/60), ziel})
			}
		}
	}
	slices.SortFunc(alle, func(a, b irisEintrag) int {
		return cmp.Or(cmp.Compare(a.k, b.k), cmp.Compare(a.z.f, b.z.f), cmp.Compare(a.z.pos, b.z.pos))
	})
	idx := alle[:0]
	for _, e := range alle {
		if n := len(idx); n > 0 && idx[n-1].k == e.k {
			if idx[n-1].z != e.z {
				idx[n-1].z = irisZiel{-1, -1}
			}
			continue
		}
		idx = append(idx, e)
	}
	return slices.Clip(slices.Clone(idx))
}

// irisErgebnis zählt, was mit den Meldungen geschah.
type irisErgebnis struct {
	Zugeordnet, Mehrdeutig, OhneFahrt int
}

// fuegeIRIS übernimmt Meldungen aus IRIS in die Zeitleiste: je Fahrt die Positionen mit Ist-Zeit oder Ausfall
// (Halt-Status 1), zusätzlich zur Echtzeit anderer Quellen.
func (z *Zeitleiste) fuegeIRIS(p *Fahrplan, quelle string, idx irisVerzeichnis, zeilen []irisZeile) irisErgebnis {
	type halt struct {
		pos     int32
		t       uint32
		an, ab  int64
		abfahrt bool
		ausfall bool
	}
	var e irisErgebnis
	je := map[int32][]halt{}
	for _, x := range zeilen {
		ziel, ok := idx.finde(x.zug, x.soll/60)
		switch {
		case !ok:
			e.OhneFahrt++
			continue
		case ziel.f < 0:
			e.Mehrdeutig++
			continue
		}
		e.Zugeordnet++
		h := halt{pos: ziel.pos, t: x.t, abfahrt: x.abfahrt, ausfall: x.ausfall}
		if x.abfahrt {
			h.ab = x.ist
		} else {
			h.an = x.ist
		}
		je[ziel.f] = append(je[ziel.f], h)
	}
	for f, hs := range je {
		pos, t := make([]int32, len(hs)), make([]uint32, len(hs))
		an, ab := make([]int64, len(hs)), make([]int64, len(hs))
		hst, fst := make([]uint8, len(hs)), make([]uint8, len(hs))
		for i, h := range hs {
			pos[i], t[i], an[i], ab[i] = h.pos, h.t, h.an, h.ab
			if h.ausfall {
				hst[i] = irisAnAus
				if h.abfahrt {
					hst[i] = irisAbAus
				}
			}
		}
		z.fuege(p, quelle, f, pos, t, an, ab, hst, fst, true)
	}
	return e
}

var abfrageLadeIris = datenbank.Benenne("lade_iris")

// irisStapel: so viele Meldungen ordnet ladeIRIS am Stück zu; ein Tag hat rund vier Millionen, zusammen wären das im
// Arbeitsspeicher einige hundert MB.
const irisStapel = 200_000

// ladeIRIS lädt neue Meldungen aus IRIS (iris_aenderung mit Zugnummer und Soll aus iris_plan) für die Gattungen
// eq.Kategorien (leer: alle) und ordnet sie den Fahrten des Tages zu. Der Index der Fahrten entsteht einmal je
// Zeitleiste. Aus iris_plan liest die Abfrage nur die Züge mit neuen Meldungen: Beim Nachladen jede Minute sind das wenige.
func (q CHQuelle) ladeIRIS(ctx context.Context, p *Fahrplan, z *Zeitleiste, eq Echtzeitquelle) error {
	z.mu.Lock()
	if z.irisIdx == nil || z.irisPlan != p {
		z.irisIdx, z.irisPlan = irisIndex(p, z.Datum, eq.Klassen), p
	}
	idx := z.irisIdx
	z.mu.Unlock()
	ab := time.Unix(int64(z.Stand(eq.Name)), 0).UTC()
	tag := z.Datum.Zeit()
	// betriebstag in IRIS ist der Kalendertag des Halts; ein Betriebstag reicht über Mitternacht hinaus
	rows, err := q.CH.Zeilen(ctx, abfrageLadeIris, `SELECT p.zugnummer, toInt64(toUnixTimestamp(if(c.art = 'dp', p.soll_ab, p.soll_an))), ifNull(toInt64(toUnixTimestamp(c.ist_zeit)), toInt64(0)),
		toUInt32(toUnixTimestamp(c.abgerufen)), c.art = 'dp', c.status = 'c'
		FROM iris_aenderung AS c
		INNER JOIN (SELECT eva, iris_id, argMax(zugnummer, abgerufen) AS zugnummer, argMax(soll_an, abgerufen) AS soll_an, argMax(soll_ab, abgerufen) AS soll_ab
			FROM iris_plan WHERE betriebstag BETWEEN @von AND @bis AND (empty(@kategorien) OR kategorie IN (@kategorien))
				AND (eva, iris_id) IN (SELECT eva, iris_id FROM iris_aenderung WHERE betriebstag BETWEEN @von AND @bis AND abgerufen >= @ab AND art IN ('ar', 'dp'))
			GROUP BY eva, iris_id) AS p
			ON p.eva = c.eva AND p.iris_id = c.iris_id
		WHERE c.betriebstag BETWEEN @von AND @bis AND c.abgerufen >= @ab AND c.art IN ('ar', 'dp')
			AND if(c.art = 'dp', p.soll_ab, p.soll_an) IS NOT NULL AND (c.ist_zeit IS NOT NULL OR c.status IN ('c', 'p'))`,
		clickhouse.Named("von", tag), clickhouse.Named("bis", tag.AddDate(0, 0, 1)), clickhouse.Named("kategorien", append([]string{}, eq.Kategorien...)), clickhouse.Named("ab", ab))
	if err != nil {
		return fmt.Errorf("Echtzeit aus IRIS für den %s lässt sich nicht laden: %w", z.Datum, err)
	}
	defer rows.Close()
	zeilen := make([]irisZeile, 0, 1024)
	var hoechste uint32
	var e irisErgebnis
	ordneZu := func() {
		x := z.fuegeIRIS(p, eq.Name, idx, zeilen)
		e.Zugeordnet, e.Mehrdeutig, e.OhneFahrt = e.Zugeordnet+x.Zugeordnet, e.Mehrdeutig+x.Mehrdeutig, e.OhneFahrt+x.OhneFahrt
		zeilen = zeilen[:0]
	}
	for rows.Next() {
		var x irisZeile
		if err := rows.Scan(&x.zug, &x.soll, &x.ist, &x.t, &x.abfahrt, &x.ausfall); err != nil {
			return fmt.Errorf("Echtzeit aus IRIS für den %s ist nicht lesbar: %w", z.Datum, err)
		}
		x.zug = ZugNummer(x.zug) // iris_plan nennt manche Nummer mit führenden Nullen
		if zeilen, hoechste = append(zeilen, x), max(hoechste, x.t); len(zeilen) >= irisStapel {
			ordneZu()
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("Echtzeit aus IRIS für den %s: %w", z.Datum, err)
	}
	ordneZu()
	if err := q.ladeIRISGeplant(ctx, z, eq, idx, ab); err != nil {
		return err
	}
	z.MerkeStand(eq.Name, hoechste)
	z.mu.Lock()
	z.irisJe.Zugeordnet += e.Zugeordnet
	z.irisJe.Mehrdeutig += e.Mehrdeutig
	z.irisJe.OhneFahrt += e.OhneFahrt
	z.mu.Unlock()
	return nil
}

// irisGeplantZeile ist ein Halt eines Zugs mit Ausfällen, an dem IRIS mindestens eine Seite nicht streicht.
type irisGeplantZeile struct {
	zug            string
	an, ab         int64 // Soll (Unix-Sekunden), 0: ohne
	anGilt, abGilt bool
}

var abfrageLadeIrisGeplant = datenbank.Benenne("lade_iris_geplant")

// ladeIRISGeplant lädt zu Zügen, für die seit ab ein Ausfall kam, die Halte, die IRIS weiter führt. iris_aenderung nennt nur
// Änderungen; ohne diese Halte bliebe offen, ob ein Zug sie bedient oder ob IRIS sie nicht kennt (ausfaelleAusIRIS). Die Züge
// eines Laufs teilen die iris_id bis auf die Nummer des Halts am Ende.
func (q CHQuelle) ladeIRISGeplant(ctx context.Context, z *Zeitleiste, eq Echtzeitquelle, idx irisVerzeichnis, ab time.Time) error {
	tag := z.Datum.Zeit()
	rows, err := q.CH.Zeilen(ctx, abfrageLadeIrisGeplant, `WITH aus AS (SELECT eva, iris_id, art, abgerufen FROM iris_aenderung WHERE betriebstag BETWEEN @von AND @bis AND status = 'c' AND art IN ('ar', 'dp'))
		SELECT nummer, ifNull(toInt64(toUnixTimestamp(an)), toInt64(0)), ifNull(toInt64(toUnixTimestamp(ab)), toInt64(0)),
			(eva, iris_id, 'ar') NOT IN (SELECT eva, iris_id, toString(art) FROM aus), (eva, iris_id, 'dp') NOT IN (SELECT eva, iris_id, toString(art) FROM aus)
		FROM (SELECT eva, iris_id, argMax(zugnummer, abgerufen) AS nummer, argMax(soll_an, abgerufen) AS an, argMax(soll_ab, abgerufen) AS ab
			FROM iris_plan WHERE betriebstag BETWEEN @von AND @bis
				AND replaceRegexpOne(iris_id, '-[0-9]+$', '') IN (SELECT replaceRegexpOne(iris_id, '-[0-9]+$', '') FROM aus WHERE abgerufen >= @ab)
			GROUP BY eva, iris_id)`,
		clickhouse.Named("von", tag), clickhouse.Named("bis", tag.AddDate(0, 0, 1)), clickhouse.Named("ab", ab))
	if err != nil {
		return fmt.Errorf("Halte der Züge mit Ausfällen für den %s lassen sich nicht aus IRIS laden: %w", z.Datum, err)
	}
	defer rows.Close()
	var zeilen []irisGeplantZeile
	for rows.Next() {
		var x irisGeplantZeile
		var anGilt, abGilt uint8
		if err := rows.Scan(&x.zug, &x.an, &x.ab, &anGilt, &abGilt); err != nil {
			return fmt.Errorf("Halte der Züge mit Ausfällen für den %s sind nicht lesbar: %w", z.Datum, err)
		}
		x.zug, x.anGilt, x.abGilt = ZugNummer(x.zug), anGilt == 1 && x.an != 0, abGilt == 1 && x.ab != 0
		zeilen = append(zeilen, x)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("Halte der Züge mit Ausfällen für den %s: %w", z.Datum, err)
	}
	z.fuegeIRISGeplant(eq.Name, idx, zeilen)
	return nil
}

// fuegeIRISGeplant merkt die Halte, die IRIS weiter führt. Sie stehen vor allen Meldungen des Tages: Jede spätere geht vor.
func (z *Zeitleiste) fuegeIRISGeplant(quelle string, idx irisVerzeichnis, zeilen []irisGeplantZeile) {
	je := map[int32][]aenderung{}
	for _, x := range zeilen {
		for _, seite := range []struct {
			soll   int64
			an, ab int16
			gilt   bool
		}{{x.an, 1, keinWert, x.anGilt}, {x.ab, keinWert, 1, x.abGilt}} {
			if !seite.gilt {
				continue
			}
			if ziel, ok := idx.finde(x.zug, seite.soll/60); ok && ziel.f >= 0 && ziel.pos <= maxPos {
				je[ziel.f] = append(je[ziel.f], aenderung{ps: uint16(ziel.pos) | irisGeplant<<12 | irisPs, an: seite.an, ab: seite.ab})
			}
		}
	}
	z.mu.Lock()
	defer z.mu.Unlock()
	z.oeffne()
	for f, neu := range je {
		if slices.ContainsFunc(z.jeFahrt[f], func(x aenderung) bool { return x.ausIRIS() && x.faelltAus() }) {
			z.nimm(quelle, f, neu, true)
		}
	}
}

// IRISZuordnung liefert, wie viele Meldungen aus IRIS eine Fahrt fanden.
func (z *Zeitleiste) IRISZuordnung() irisErgebnis {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.irisJe
}
