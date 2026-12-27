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
	gelesen   bool // schon beim letzten Laden da: zählt nicht noch einmal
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

// irisEnde ist die letzte Ankunft der Fahrten, die irisIndex aufnimmt, in Sekunden ab Beginn des Tages.
func irisEnde(p *Fahrplan, d Datum, klassen []string) (ende int32) {
	for _, f := range p.Aktiv(d) {
		if x := p.Fahrten[f]; x.Nummer != "" && slices.Contains(klassen, Verkehrsklasse(p.Linien[x.Linie].Typ)) {
			_, letzte := p.Spanne(f)
			ende = max(ende, letzte)
		}
	}
	return ende
}

// irisErgebnis zählt, was mit den Meldungen geschah.
type irisErgebnis struct {
	Zugeordnet, Mehrdeutig, OhneFahrt int
}

func zaehlt(x irisZeile) int {
	if x.gelesen {
		return 0
	}
	return 1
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
			e.OhneFahrt += zaehlt(x)
			continue
		case ziel.f < 0:
			e.Mehrdeutig += zaehlt(x)
			continue
		}
		e.Zugeordnet += zaehlt(x)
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
			switch {
			case h.ausfall && h.abfahrt:
				hst[i] = irisAbAus
			case h.ausfall:
				hst[i] = irisAnAus
			case h.an == 0 && h.ab == 0: // Rücknahme ohne Zeit: Sie gilt nur für ihre Seite
				hst[i] = irisGeplant
				if h.abfahrt {
					ab[i] = 1
				} else {
					an[i] = 1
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

// irisPlanSpielraum: So weit vor der letzten geladenen Meldung sucht ladeIRIS noch nach neuen Halten.
const irisPlanSpielraum = 10 * time.Minute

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
	ab := time.Unix(int64(z.ladeAb(eq.Name)), 0).UTC()
	// Der Fahrplan eines Halts kommt oft erst nach den ersten Meldungen zu ihm. Diese zählen, sobald er da ist; er kann etwas
	// später sichtbar werden als die Meldungen desselben Abrufs.
	planAb := ab.Add(-irisPlanSpielraum)
	tag := z.Datum.Zeit()
	// betriebstag in IRIS ist der Kalendertag, an dem der Lauf beginnt; eine Fahrt nach 24 Uhr steht unter dem Folgetag
	// Beim Nachladen nur die Züge mit neuen Meldungen; am Stück braucht es die Liste nicht, sie wäre so groß wie der Plan. Beide
	// Seiten verbindet der Hash der ID: Mit den IDs selbst brauchte ein ganzer Tag rund ein Gigabyte.
	nurNeue := ""
	if z.Stand(eq.Name) > 0 {
		nurNeue = `AND (abgerufen >= @planab OR cityHash64(eva, iris_id) IN (SELECT cityHash64(eva, iris_id) FROM iris_aenderung
				WHERE betriebstag BETWEEN @von AND @bis AND abgerufen >= @ab AND art IN ('ar', 'dp')))`
	}
	rows, err := q.CH.Zeilen(ctx, abfrageLadeIris, `SELECT p.plan.1, toInt64(if(c.art = 'dp', p.plan.3, p.plan.2)), ifNull(toInt64(toUnixTimestamp(c.ist_zeit)), toInt64(0)),
		toUInt32(toUnixTimestamp(c.abgerufen)), c.art = 'dp', c.status = 'c', toUInt32(toUnixTimestamp(greatest(c.abgerufen, p.geplant)))
		FROM (SELECT cityHash64(eva, iris_id) AS id, art, ist_zeit, abgerufen, status FROM iris_aenderung
			WHERE betriebstag BETWEEN @von AND @bis AND art IN ('ar', 'dp') AND (ist_zeit IS NOT NULL OR status IN ('c', 'p'))) AS c
		INNER JOIN (SELECT cityHash64(eva, iris_id) AS id, min(abgerufen) AS geplant,
				argMax((zugnummer, ifNull(toUnixTimestamp(soll_an), toUInt32(0)), ifNull(toUnixTimestamp(soll_ab), toUInt32(0)), toString(kategorie)), abgerufen) AS plan
			FROM iris_plan WHERE betriebstag BETWEEN @von AND @bis `+nurNeue+`
			GROUP BY id HAVING empty(@kategorien) OR plan.4 IN (@kategorien)) AS p ON p.id = c.id
		WHERE (c.abgerufen >= @ab OR p.geplant >= @planab) AND if(c.art = 'dp', p.plan.3, p.plan.2) != 0`,
		clickhouse.Named("von", tag), clickhouse.Named("bis", tag.AddDate(0, 0, 1)), clickhouse.Named("kategorien", append([]string{}, eq.Kategorien...)), clickhouse.Named("ab", ab), clickhouse.Named("planab", planAb))
	if err != nil {
		return fmt.Errorf("Echtzeit aus IRIS für den %s lässt sich nicht laden: %w", z.Datum, err)
	}
	defer rows.Close()
	var e irisErgebnis
	hoechste, lesbar, err := leseIRIS(rows, z.gelesenBis(eq.Name), func(zeilen []irisZeile) {
		x := z.fuegeIRIS(p, eq.Name, idx, zeilen)
		e.Zugeordnet, e.Mehrdeutig, e.OhneFahrt = e.Zugeordnet+x.Zugeordnet, e.Mehrdeutig+x.Mehrdeutig, e.OhneFahrt+x.OhneFahrt
	})
	if err != nil {
		return fmt.Errorf("Echtzeit aus IRIS für den %s lässt sich nicht lesen: %w", z.Datum, err)
	}
	if err := q.ladeIRISGeplant(ctx, z, eq, idx, ab, planAb); err != nil {
		return err
	}
	z.MerkeStand(eq.Name, hoechste)
	z.merkeGelesen(eq.Name, lesbar)
	z.mu.Lock()
	z.irisJe.Zugeordnet += e.Zugeordnet
	z.irisJe.Mehrdeutig += e.Mehrdeutig
	z.irisJe.OhneFahrt += e.OhneFahrt
	z.mu.Unlock()
	return nil
}

// ergebniszeilen ist, was das Lesen von einer Abfrage braucht (driver.Rows).
type ergebniszeilen interface {
	Next() bool
	Scan(ziele ...any) error
	Err() error
}

// leseIRIS gibt die Meldungen in Stapeln von irisStapel an ordneZu und liefert die letzte Abrufzeit. Nach einem Fehler verfällt der
// angefangene Stapel: Die Zeilen sind nicht geordnet, zu einem Ausfall darin fehlt vielleicht die Rücknahme. Liefe danach die Frist
// des Tages ab (Auskunft.schliesse), bliebe er stehen.
//
// lesbar ist die Zeit, seit der es die letzte Meldung samt Plan gibt; bis gelesen ging das vorige Laden.
func leseIRIS(rows ergebniszeilen, gelesen uint32, ordneZu func([]irisZeile)) (hoechste, lesbar uint32, err error) {
	zeilen := make([]irisZeile, 0, 1024)
	for rows.Next() {
		var x irisZeile
		var seit uint32
		if err := rows.Scan(&x.zug, &x.soll, &x.ist, &x.t, &x.abfahrt, &x.ausfall, &seit); err != nil {
			return 0, 0, err
		}
		x.gelesen, lesbar = gelesen > 0 && seit <= gelesen, max(lesbar, seit)
		x.zug = ZugNummer(x.zug) // iris_plan nennt manche Nummer mit führenden Nullen
		if zeilen, hoechste = append(zeilen, x), max(hoechste, x.t); len(zeilen) >= irisStapel {
			ordneZu(zeilen)
			zeilen = zeilen[:0]
		}
	}
	if err := rows.Err(); err != nil {
		return 0, 0, err
	}
	ordneZu(zeilen)
	return hoechste, lesbar, nil
}

// irisGeplantZeile ist ein Halt eines Zugs mit Ausfällen, wie ihn iris_plan nennt.
type irisGeplantZeile struct {
	zug    string
	an, ab int64 // Soll (Unix-Sekunden), 0: ohne
}

var abfrageLadeIrisGeplant = datenbank.Benenne("lade_iris_geplant")

// ladeIRISGeplant lädt zu Zügen mit Ausfällen alle Halte, die IRIS führt, wenn seit ab ein Ausfall oder seit planAb ein Halt
// dazukam. iris_aenderung nennt nur Änderungen; ohne diese Halte bliebe offen, ob ein Zug sie bedient oder ob IRIS sie nicht
// kennt (ausfaelleAusIRIS). Die Züge eines Laufs teilen die iris_id bis auf die Nummer des Halts am Ende.
func (q CHQuelle) ladeIRISGeplant(ctx context.Context, z *Zeitleiste, eq Echtzeitquelle, idx irisVerzeichnis, ab, planAb time.Time) error {
	tag := z.Datum.Zeit()
	rows, err := q.CH.Zeilen(ctx, abfrageLadeIrisGeplant, `WITH aus AS (SELECT cityHash64(replaceRegexpOne(iris_id, '-[0-9]+$', '')) AS lauf, max(abgerufen) AS letzter FROM iris_aenderung
			WHERE betriebstag BETWEEN @von AND @bis AND status = 'c' AND art IN ('ar', 'dp') GROUP BY lauf)
		SELECT plan.1, toInt64(plan.2), toInt64(plan.3) FROM (SELECT cityHash64(eva, iris_id) AS id,
				argMax((zugnummer, ifNull(toUnixTimestamp(soll_an), toUInt32(0)), ifNull(toUnixTimestamp(soll_ab), toUInt32(0))), abgerufen) AS plan
			FROM (SELECT eva, iris_id, zugnummer, soll_an, soll_ab, abgerufen, cityHash64(replaceRegexpOne(iris_id, '-[0-9]+$', '')) AS lauf
				FROM iris_plan WHERE betriebstag BETWEEN @von AND @bis)
			WHERE lauf IN (SELECT lauf FROM aus WHERE letzter >= @ab) OR abgerufen >= @planab AND lauf IN (SELECT lauf FROM aus)
			GROUP BY id)`,
		clickhouse.Named("von", tag), clickhouse.Named("bis", tag.AddDate(0, 0, 1)), clickhouse.Named("ab", ab), clickhouse.Named("planab", planAb))
	if err != nil {
		return fmt.Errorf("Halte der Züge mit Ausfällen für den %s lassen sich nicht aus IRIS laden: %w", z.Datum, err)
	}
	defer rows.Close()
	var zeilen []irisGeplantZeile
	for rows.Next() {
		var x irisGeplantZeile
		if err := rows.Scan(&x.zug, &x.an, &x.ab); err != nil {
			return fmt.Errorf("Halte der Züge mit Ausfällen für den %s sind nicht lesbar: %w", z.Datum, err)
		}
		x.zug = ZugNummer(x.zug)
		zeilen = append(zeilen, x)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("Halte der Züge mit Ausfällen für den %s: %w", z.Datum, err)
	}
	z.fuegeIRISGeplant(eq.Name, idx, zeilen)
	return nil
}

// fuegeIRISGeplant merkt die Halte, die IRIS führt. Sie stehen vor allen Meldungen des Tages: Jede geht ihnen vor, auch ein
// Ausfall, der schon bekannt ist.
func (z *Zeitleiste) fuegeIRISGeplant(quelle string, idx irisVerzeichnis, zeilen []irisGeplantZeile) {
	je := map[int32][]aenderung{}
	for _, x := range zeilen {
		for i, soll := range [2]int64{x.an, x.ab} {
			if ziel, ok := idx.finde(x.zug, soll/60); soll != 0 && ok && ziel.f >= 0 && ziel.pos <= maxPos {
				je[ziel.f] = append(je[ziel.f], aenderung{ps: uint16(ziel.pos) | irisGeplant<<12 | irisPs, an: seiteGilt(i == 0), ab: seiteGilt(i == 1)})
			}
		}
	}
	z.mu.Lock()
	defer z.mu.Unlock()
	z.oeffne()
	for f, neu := range je {
		z.nimm(quelle, f, neu, true)
	}
}

// IRISZuordnung liefert, wie viele Meldungen aus IRIS eine Fahrt fanden.
func (z *Zeitleiste) IRISZuordnung() irisErgebnis {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.irisJe
}
