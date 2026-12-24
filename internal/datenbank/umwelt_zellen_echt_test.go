package datenbank

import (
	"context"
	"os"
	"testing"

	"github.com/oepnvnet/server/internal/einstellungen"
)

// Ohne Fakten (Neuaufbau in eine leere Datenbank) kommen die Zellen aus den Haltestellen der Fahrpläne, sonst aus den Fakten.
func TestRadolanZellenAusFahrplan(t *testing.T) {
	adresse := os.Getenv("FS_TEST_CLICKHOUSE")
	if adresse == "" {
		t.Skip("FS_TEST_CLICKHOUSE nicht gesetzt")
	}
	ctx := context.Background()
	e := einstellungen.Vorgaben().ClickHouse
	e.Adresse, e.Datenbank = adresse, "fahrtenschreiber_test_radolan"
	c, err := Verbinde(ctx, e, os.Getenv("FS_TEST_CLICKHOUSE_PASSWORT"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Schliesse()
	defer c.conn.Exec(ctx, abfrageRadolanZellen, "DROP DATABASE "+e.Datenbank+" SYNC")
	pruefe := func(was string, zelle int) {
		t.Helper()
		z, err := c.RadolanZellen(ctx, 7)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := z[zelle]; !ok || len(z) != 1 {
			t.Fatalf("%s: %v, erwartet nur %d", was, z, zelle)
		}
	}
	schreibe := func(sql string) {
		t.Helper()
		if err := c.conn.Exec(ctx, abfrageRadolanZellen, sql); err != nil {
			t.Fatal(err)
		}
	}
	// Kassel Hbf und ein Halt außerhalb des Rasters
	schreibe("INSERT INTO gtfs_haltestelle (quelle, version, stop_id, lat, lon) VALUES ('g', 'v', 'a', 51.3183, 9.4893), ('g', 'v', 'b', 40, 10)")
	pruefe("aus dem Fahrplan", 437886)
	// München Hbf
	schreibe("INSERT INTO ankunft_bahnhof (tag, station, lat, lon) VALUES (today(), 's', 48.1402, 11.56)")
	pruefe("aus den Fakten", 103247)
}
