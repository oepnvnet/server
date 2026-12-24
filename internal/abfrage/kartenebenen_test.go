package abfrage

import (
	"context"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

// Ein Fahrzeug an einer Station, die ihre Zahl selbst meldet, zählt nicht doppelt; viele Kacheln kosten einmal lesen.
func TestLeihKachelnZaehlenNichtDoppelt(t *testing.T) {
	zuletzt := time.Date(2026, 10, 8, 10, 58, 0, 0, time.UTC)
	d, l := anlagenDienst(t, einstellungen.Vorgaben().Editor,
		regel{"FROM gbfs_station_status", [][]any{{"https://gbfs.nextbike.net/maps/gbfs/v2/nextbike_kg/de", "Neumarkt ", 50.936, 6.948, uint32(4), uint64(7)}}},
		regel{"SELECT toString(system), toString(any(quelle))", [][]any{{"https://gbfs.nextbike.net/maps/gbfs/v2/nextbike_kg/de", "gbfs_de", uint64(2), zuletzt}}},
		regel{"FROM gbfs_fahrzeug", [][]any{
			{uint64(1), "gbfs_de", "https://gbfs.nextbike.net/maps/gbfs/v2/nextbike_kg/de", "196", 50.936, 6.948, uint64(7), uint8(1), zuletzt},
			{uint64(2), "gbfs_de", "https://gbfs.api.ridedott.com/public/v2/cologne", "dott_scooter", 50.937, 6.949, uint64(0), uint8(1), zuletzt}}})
	x, y := leihKachelVon(50.936, 6.948)
	for range 2 {
		k, err := d.leihKacheln(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		f := k[[2]int32{x, y}]
		if len(f) != 2 || f[0].N != 4 || f[0].Station != "Neumarkt" || f[0].Anbieter != "nextbike" || f[1].Anbieter != "Dott" || f[1].Art != "Roller" {
			t.Fatalf("Station mit 4 Rädern und ein Roller erwartet: %+v", f)
		}
	}
	if len(l.sqls) != 3 { // Stationen, Systeme, eine Scheibe Fahrzeuge
		t.Fatalf("%d Abfragen statt 3", len(l.sqls))
	}
	d.jetzt = func() time.Time { return time.Date(2026, 10, 8, 11, 6, 0, 0, time.UTC) }
	if _, err := d.leihKacheln(context.Background()); err != nil || len(l.sqls) != 5 {
		t.Fatalf("nach %v Stationen und neue Zeilen lesen: %d Abfragen, %v", leihAlter, len(l.sqls), err)
	}
}
