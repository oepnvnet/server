package abfrage

import (
	"context"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/oepnvnet/server/internal/datenbank"
)

// Wetterfrage fragt die Wetterwarnungen des DWD an den Bahnhöfen zu einem Zeitpunkt (Ebene „Wetter“ der Lage).
type Wetterfrage struct {
	Zeit string `json:"zeit"` // RFC 3339
}

// WetterOrt ist eine Gemeinde, für deren Bahnhöfe zum Zeitpunkt eine Warnung galt. Die Lage ist das Mittel der
// Bahnhöfe; Schwere und Ereignis stammen von der ernstesten Warnung (Reihenfolge aus editor.wetter_schwere).
type WetterOrt struct {
	Gemeinde string  `json:"gemeinde"`
	Lat      float64 `json:"lat"`
	Lon      float64 `json:"lon"`
	Schwere  string  `json:"schwere"`
	Ereignis string  `json:"ereignis"`
	Halte    uint64  `json:"halte"`
}

var abfrageWetterZu = datenbank.Benenne("wetter_zu")

// WetterZu liefert je Gemeinde die Warnung, die an ihren Bahnhöfen um zeit galt. Grundlage ist die Spalte wetter
// der Ankünfte (Warnzellen des DWD je Gemeinde zum Sollzeitpunkt) im Fenster editor.wetter_fenster um zeit.
func (d *Dienst) WetterZu(ctx context.Context, f Wetterfrage) ([]WetterOrt, error) {
	zeit, err := time.Parse(time.RFC3339, f.Zeit)
	if err != nil {
		return nil, eingabe("zeit = %q ist kein Zeitpunkt. Form wie 2026-10-07T08:00:00Z angeben.", f.Zeit)
	}
	zeit = zeit.UTC().Truncate(time.Minute)
	schluessel := "wetter-lage|" + zeit.Format(time.RFC3339)
	if a := d.ausSpeicher(schluessel); a != nil {
		return a.([]WetterOrt), nil
	}
	if err := d.belegeWartend(ctx); err != nil {
		return nil, err
	}
	defer d.frei()
	halb := d.e.WetterFenster.D() / 2
	von, bis := zeit.Add(-halb), zeit.Add(halb)
	// tag ist der Betriebstag in Ortszeit: einen Tag Rand auf jeder Seite, damit der Schlüssel der Tabelle greift
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageWetterZu, "SELECT any(gemeinde), avg(lat), avg(lon), argMax(wetter, s), argMax(wetter_ereignis, s), count()"+
		" FROM (SELECT ags, gemeinde, lat, lon, wetter, wetter_ereignis, indexOf(@schwere, wetter) AS s FROM ankunft_aktuell"+
		" WHERE tag BETWEEN toDate(@tag_von) AND toDate(@tag_bis) AND soll_an BETWEEN toDateTime(@von, 'UTC') AND toDateTime(@bis, 'UTC') AND s > 0 AND ags != '')"+
		" GROUP BY ags",
		clickhouse.Named("schwere", d.e.WetterSchwere),
		clickhouse.Named("tag_von", von.AddDate(0, 0, -1).Format(time.DateOnly)), clickhouse.Named("tag_bis", bis.AddDate(0, 0, 1).Format(time.DateOnly)),
		clickhouse.Named("von", von.Format(time.DateTime)), clickhouse.Named("bis", bis.Format(time.DateTime)))
	if err != nil {
		return nil, uebersetze(err)
	}
	defer rows.Close()
	aus := []WetterOrt{}
	for rows.Next() {
		var o WetterOrt
		if err := rows.Scan(&o.Gemeinde, &o.Lat, &o.Lon, &o.Schwere, &o.Ereignis, &o.Halte); err != nil {
			return nil, uebersetze(err)
		}
		aus = append(aus, o)
	}
	if err := rows.Err(); err != nil {
		return nil, uebersetze(err)
	}
	d.inSpeicher(schluessel, aus, d.ortsTag(von.AddDate(0, 0, -1)), d.ortsTag(bis)) // Fahrten vom Vortag reichen in das Fenster, das Fenster in den nächsten Tag
	return aus, nil
}
