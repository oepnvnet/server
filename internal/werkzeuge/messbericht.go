package werkzeuge

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
)

// Abfrager führt eine Abfrage aus und liefert eine Tabelle aus Text (erste Zeile: Spaltennamen).
type Abfrager interface {
	AlsText(ctx context.Context, a *datenbank.Abfrage, sql string) ([][]string, error)
}

var abfrageMessbericht = datenbank.Benenne("messbericht")

// Messbericht schreibt den Stand der Datenbank als Markdown: Platz je Tabelle, Zeilen je Tag,
// Zuordnungsquote, Lücken und Quarantäne im Zeitraum von bis bis.
func Messbericht(ctx context.Context, w io.Writer, a Abfrager, von, bis time.Time) error {
	zeitraum := fmt.Sprintf("BETWEEN '%s' AND '%s'", von.Format(time.DateOnly), bis.Format(time.DateOnly))
	abschnitte := []struct{ titel, sql string }{
		{"Platz je Tabelle", "SELECT table AS Tabelle, sum(rows) AS Zeilen, formatReadableSize(sum(data_compressed_bytes)) AS Gespeichert, formatReadableSize(sum(data_uncompressed_bytes)) AS Unkomprimiert FROM system.parts WHERE database = currentDatabase() AND active AND NOT endsWith(table, '_aktuell') GROUP BY table ORDER BY sum(data_compressed_bytes) DESC"},
		{"Echtzeit-Änderungen je Tag und Quelle", "SELECT toDate(abgerufen) AS Tag, quelle AS Quelle, count() AS Zeilen, uniqExact(trip_id) AS Fahrten FROM echtzeit_aenderung WHERE toDate(abgerufen) " + zeitraum + " GROUP BY Tag, Quelle ORDER BY Tag, Quelle"},
		{"IRIS je Tag", "SELECT toDate(abgerufen) AS Tag, count() AS Aenderungen, uniqExact(eva) AS Bahnhoefe FROM iris_aenderung WHERE toDate(abgerufen) " + zeitraum + " GROUP BY Tag ORDER BY Tag"},
		{"Zuordnungsquote IRIS zu GTFS-RT", "SELECT * FROM zuordnungsquote WHERE betriebstag " + zeitraum + " ORDER BY betriebstag"},
		{"Lücken", "SELECT quelle AS Quelle, von AS Von, bis AS Bis, art AS Art, grund AS Grund FROM messluecke WHERE toDate(von) " + zeitraum + " ORDER BY von"},
		{"Quarantäne", "SELECT quelle AS Quelle, count() AS Datensaetze, any(fehler) AS Beispiel FROM quarantaene FINAL WHERE tag " + zeitraum + " GROUP BY quelle ORDER BY quelle"},
	}
	fmt.Fprintf(w, "# Messbericht %s bis %s\n", von.Format(time.DateOnly), bis.Format(time.DateOnly))
	for _, ab := range abschnitte {
		fmt.Fprintf(w, "\n## %s\n\n", ab.titel)
		t, err := a.AlsText(ctx, abfrageMessbericht, ab.sql)
		if err != nil {
			fmt.Fprintf(w, "Abfrage fehlgeschlagen: %v\n", err)
			continue
		}
		if len(t) <= 1 {
			fmt.Fprintln(w, "keine Daten")
			continue
		}
		for i, zeile := range t {
			fmt.Fprintf(w, "| %s |\n", strings.Join(zeile, " | "))
			if i == 0 {
				fmt.Fprintf(w, "|%s\n", strings.Repeat("---|", len(zeile)))
			}
		}
	}
	return nil
}
