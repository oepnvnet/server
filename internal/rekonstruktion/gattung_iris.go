package rekonstruktion

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/oepnvnet/server/internal/datenbank"
)

// gattungTage nennt eine IRIS-Gattung und die Betriebstage, an denen eine Zugnummer sie trug.
type gattungTage struct {
	Gattung string
	Tage    []Datum
}

// irisQuelle liefert je Zugnummer ihre IRIS-Gattungen aus einer Liste (ClickHouse oder eine Fälschung in Tests).
type irisQuelle interface {
	IRISGattungen(ctx context.Context, kategorien []string) (map[string][]gattungTage, error)
}

// nurZiffern meldet, ob s aus Ziffern besteht (Liniennamen wie „62“ im DELFI-Fahrplan der DB Fernverkehr).
func nurZiffern(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// gattungFuer wählt die Gattung einer Fahrt aus denen ihrer Zugnummer: die von den Tagen, an denen die Fahrt selbst verkehrt. Trug die
// Nummer da verschiedene, zählt die häufigere, bei Gleichstand die jüngere. Kennt IRIS die Nummer nur von anderen Tagen, gilt die
// jüngste. IRIS zählt nach dem Kalendertag der Abfahrt: Eine Fahrt nach 24 Uhr steht dort versatz Tage später.
func gattungFuer(k *Kalender, versatz Datum, bekannt []gattungTage) string {
	beste, gemeinsam, letzter := "", -1, Datum(0)
	for _, g := range bekannt {
		n, neuester := 0, Datum(0)
		for _, t := range g.Tage {
			neuester = max(neuester, t)
			if k != nil && k.Aktiv(t-versatz) {
				n++
			}
		}
		if n > gemeinsam || n == gemeinsam && (neuester > letzter || neuester == letzter && g.Gattung < beste) {
			beste, gemeinsam, letzter = g.Gattung, n, neuester
		}
	}
	return beste
}

// BenenneNachGattung setzt die IRIS-Gattung vor Liniennamen aus Ziffern: Fahrt mit Zugnummer 554 auf Linie
// „19“ und IRIS-Gattung ICE fährt danach als „ICE 19“. Gleiche Linie mit mehreren Gattungen bekommt je
// Gattung eine eigene Linie. Nur Züge (Verkehrsklasse zug). Liefert die Zahl umbenannter Fahrten.
func (p *Fahrplan) BenenneNachGattung(gattungen map[string][]gattungTage) int {
	type frage struct {
		nummer            string
		kalender, versatz int32
	}
	gewaehlt := map[frage]string{}
	neu := map[[2]string]int32{} // (alte Linie, Gattung) → neue Linie
	n := 0
	for i := range p.Fahrten {
		f := &p.Fahrten[i]
		li := p.Linien[f.Linie]
		bekannt := gattungen[ZugNummer(f.Nummer)]
		if len(bekannt) == 0 || !nurZiffern(strings.TrimSpace(li.Name)) || Verkehrsklasse(li.Typ) != "zug" {
			continue
		}
		erste, _ := p.Spanne(int32(i))
		q := frage{f.Nummer, f.Kalender, max(erste, 0) / 86400}
		g, da := gewaehlt[q]
		if !da {
			var k *Kalender
			if f.Kalender >= 0 {
				k = &p.Kalender[f.Kalender]
			}
			g = gattungFuer(k, Datum(q.versatz), bekannt)
			gewaehlt[q] = g
		}
		k := [2]string{fmt.Sprint(f.Linie), g}
		idx, ok := neu[k]
		if !ok {
			nl := li
			nl.Name = g + " " + strings.TrimSpace(li.Name)
			p.Linien = append(p.Linien, nl)
			idx = int32(len(p.Linien) - 1)
			neu[k] = idx
		}
		f.Linie = idx
		n++
	}
	return n
}

var abfrageIrisGattungen = datenbank.Benenne("iris_gattungen")

// IRISGattungen liest je Zugnummer die Gattungen aus kategorien und ihre Tage aus der ganzen Aufzeichnung. Mit wenigen Tagen verlor
// jeder Zug seinen Namen, der in dieser Zeit nicht fuhr (ICE 1525 nach Weihnachten 2026). Die Abfrage liest nur zwei kleine Spalten: 40
// Mio. Zeilen, rund 80 Tage, brauchten auf zwei Kernen 0,5 s.
func (q CHQuelle) IRISGattungen(ctx context.Context, kategorien []string) (map[string][]gattungTage, error) {
	rows, err := q.CH.Zeilen(ctx, abfrageIrisGattungen, `SELECT zugnummer, toString(kategorie), groupUniqArray(betriebstag) FROM iris_plan
		WHERE kategorie IN (@kategorien) AND zugnummer != '' GROUP BY zugnummer, kategorie`, clickhouse.Named("kategorien", kategorien))
	if err != nil {
		return nil, fmt.Errorf("Gattungen aus IRIS lassen sich nicht lesen: %w", err)
	}
	defer rows.Close()
	aus := map[string][]gattungTage{}
	for rows.Next() {
		var nummer, kategorie string
		var tage []time.Time
		if err := rows.Scan(&nummer, &kategorie, &tage); err != nil {
			return nil, err
		}
		g := gattungTage{Gattung: kategorie, Tage: make([]Datum, len(tage))}
		for i, t := range tage {
			g.Tage[i] = DatumAus(t)
		}
		nummer = ZugNummer(nummer) // iris_plan nennt manche mit führenden Nullen
		aus[nummer] = append(aus[nummer], g)
	}
	return aus, rows.Err()
}
