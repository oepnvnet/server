package abfrage

import (
	"cmp"
	"context"
	"slices"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/oepnvnet/server/internal/datenbank"
)

// Abdeckung je Quelle (B1): je Echtzeitquelle die Halte, für die sie die Echtzeit lieferte, Ausreißer (mehr als
// editor.zahlen_frueh_min zu früh oder über editor.zahlen_spitze_max_min zu spät) und die Änderungen je Stunde des
// Abrufs; eine Stunde ohne Änderung ist eine Lücke.

// ZahlenQuelle ist eine Echtzeitquelle an einem Tag.
type ZahlenQuelle struct {
	Quelle  string     `json:"quelle"`
	Halte   uint64     `json:"halte"`   // Halte mit Echtzeit aus dieser Quelle
	Frueh   uint64     `json:"frueh"`   // mehr als editor.zahlen_frueh_min zu früh
	Spaet   uint64     `json:"spaet"`   // mehr als editor.zahlen_spitze_max_min zu spät
	Stunden [24]uint64 `json:"stunden"` // Änderungen je Stunde des Abrufs (Ortszeit)
	Luecken int        `json:"luecken"` // Stunden ohne Änderung
}

var (
	abfrageAbdeckungAnkunft  = datenbank.Benenne("abdeckung_ankunft")
	abfrageAbdeckungEchtzeit = datenbank.Benenne("abdeckung_echtzeit")
)

// zahlenQuellen füllt z.Quellen für den Tag.
func (d *Dienst) zahlenQuellen(ctx context.Context, z *Zahlen) error {
	par := []any{clickhouse.Named("tag", z.Tag), clickhouse.Named("zone", d.e.Zeitzone), clickhouse.Named("frueh", d.e.ZahlenFruehMin*60), clickhouse.Named("spitze_max", d.e.ZahlenSpitzeMaxMin*60)}
	je := map[string]*ZahlenQuelle{}
	hole := func(q string) *ZahlenQuelle {
		if je[q] == nil {
			je[q] = &ZahlenQuelle{Quelle: q}
		}
		return je[q]
	}
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageAbdeckungAnkunft, "SELECT toString(echtzeit_quelle), count(), countIf(verspaetung_s < -@frueh), countIf(verspaetung_s > @spitze_max)"+
		" FROM ankunft_aktuell WHERE tag = @tag AND echtzeit = 1 GROUP BY 1", par...)
	if err != nil {
		return uebersetze(err)
	}
	for rows.Next() {
		var q string
		var h, f, s uint64
		if err := rows.Scan(&q, &h, &f, &s); err != nil {
			rows.Close()
			return uebersetze(err)
		}
		x := hole(q)
		x.Halte, x.Frueh, x.Spaet = h, f, s
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return uebersetze(err)
	}
	// Die Tabelle ist nach dem Betriebstag der Fahrt geordnet, nicht nach dem Abruf: Ohne start_datum liest die Abfrage alles
	// (25.12.2026: 115 Mio. Zeilen für acht Tage). Fast jede Meldung gilt einer Fahrt vom Tag davor, vom selben oder vom nächsten
	// (am 23.12.2026 alle bis auf 30 von 14,5 Mio.).
	rows, err = d.l.Zeilen(d.grenzen(ctx), abfrageAbdeckungEchtzeit, "SELECT quelle, toHour(abgerufen, @zone) AS h, count() FROM echtzeit_aenderung"+
		" WHERE start_datum BETWEEN toDate(@tag) - 1 AND toDate(@tag) + 1 AND abgerufen >= toDateTime(@tag, @zone) AND abgerufen < toDateTime(@tag, @zone) + INTERVAL 1 DAY GROUP BY quelle, h"+
		" UNION ALL SELECT 'iris', toHour(abgerufen, @zone) AS h, count() FROM iris_aenderung WHERE betriebstag = @tag GROUP BY h", par...)
	if err != nil {
		return uebersetze(err)
	}
	for rows.Next() {
		var q string
		var h uint8
		var n uint64
		if err := rows.Scan(&q, &h, &n); err != nil {
			rows.Close()
			return uebersetze(err)
		}
		if h < 24 {
			hole(q).Stunden[h] += n
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return uebersetze(err)
	}
	bis := 24
	if z.Tag == d.ortsTag(d.jetzt()) { // heute: nur die vergangenen Stunden zählen als Lücke
		bis = d.jetzt().In(mustZone(d.e.Zeitzone)).Hour()
	}
	z.Quellen = []ZahlenQuelle{}
	for _, x := range je {
		for h := 0; h < bis; h++ {
			if x.Stunden[h] == 0 {
				x.Luecken++
			}
		}
		z.Quellen = append(z.Quellen, *x)
	}
	slices.SortFunc(z.Quellen, func(a, b ZahlenQuelle) int {
		return cmp.Or(cmp.Compare(b.Halte, a.Halte), cmp.Compare(sum(b.Stunden), sum(a.Stunden)), cmp.Compare(a.Quelle, b.Quelle))
	})
	return nil
}

func sum(s [24]uint64) uint64 {
	var n uint64
	for _, x := range s {
		n += x
	}
	return n
}
