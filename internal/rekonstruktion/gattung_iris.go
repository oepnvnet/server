package rekonstruktion

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/oepnvnet/server/internal/datenbank"
)

// irisQuelle liefert je Zugnummer die häufigste IRIS-Gattung aus einer Liste (ClickHouse oder eine Fälschung in Tests).
type irisQuelle interface {
	IRISGattungen(ctx context.Context, kategorien []string, tage int) (map[string]string, error)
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

// BenenneNachGattung setzt die IRIS-Gattung vor Liniennamen aus Ziffern: Fahrt mit Zugnummer 554 auf Linie
// „19“ und IRIS-Gattung ICE fährt danach als „ICE 19“. Gleiche Linie mit mehreren Gattungen bekommt je
// Gattung eine eigene Linie. Nur Züge (Verkehrsklasse zug). Liefert die Zahl umbenannter Fahrten.
func (p *Fahrplan) BenenneNachGattung(gattung map[string]string) int {
	neu := map[[2]string]int32{} // (alte Linie, Gattung) → neue Linie
	n := 0
	for i := range p.Fahrten {
		f := &p.Fahrten[i]
		li := p.Linien[f.Linie]
		g := gattung[f.Nummer]
		if g == "" || !nurZiffern(strings.TrimSpace(li.Name)) || Verkehrsklasse(li.Typ) != "zug" {
			continue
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

// IRISGattungen liest je Zugnummer die häufigste Gattung aus kategorien in iris_plan der letzten tage Tage.
func (q CHQuelle) IRISGattungen(ctx context.Context, kategorien []string, tage int) (map[string]string, error) {
	heute := time.Now().UTC()
	if !q.FahrplanStand.IsZero() { // die Tage, an denen dieser Fahrplan galt; Zugnummern wechseln mit dem Fahrplan
		heute = q.FahrplanStand.AddDate(0, 0, tage)
	}
	rows, err := q.CH.Zeilen(ctx, abfrageIrisGattungen, `SELECT zugnummer, argMax(kategorie, n) FROM (
		SELECT zugnummer, kategorie, count() AS n FROM iris_plan
		WHERE betriebstag BETWEEN toDate(@heute) - @tage AND toDate(@heute) + 2 AND kategorie IN (@kategorien) AND zugnummer != ''
		GROUP BY zugnummer, kategorie) GROUP BY zugnummer`,
		clickhouse.Named("heute", heute.Format(time.DateOnly)), clickhouse.Named("tage", tage), clickhouse.Named("kategorien", kategorien))
	if err != nil {
		return nil, fmt.Errorf("Gattungen aus IRIS lassen sich nicht lesen: %w", err)
	}
	defer rows.Close()
	aus := map[string]string{}
	for rows.Next() {
		var nummer, kategorie string
		if err := rows.Scan(&nummer, &kategorie); err != nil {
			return nil, err
		}
		aus[ZugNummer(nummer)] = kategorie
	}
	return aus, rows.Err()
}
