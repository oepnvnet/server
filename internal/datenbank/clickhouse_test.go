package datenbank

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

var abfrageTestSicht = Benenne("test_sicht")

// Läuft nur mit einem echten Server: FS_TEST_CLICKHOUSE=host:port, FS_TEST_CLICKHOUSE_PASSWORT.
func TestClickHouseEcht(t *testing.T) {
	adresse := os.Getenv("FS_TEST_CLICKHOUSE")
	if adresse == "" {
		t.Skip("FS_TEST_CLICKHOUSE nicht gesetzt")
	}
	ctx := context.Background()
	e := einstellungen.Vorgaben().ClickHouse
	e.Adresse = adresse
	e.Datenbank = "fahrtenschreiber_test_datenbank"
	if b := os.Getenv("FS_TEST_CLICKHOUSE_BENUTZER"); b != "" {
		e.Benutzer = b
	}
	c, err := Verbinde(ctx, e, os.Getenv("FS_TEST_CLICKHOUSE_PASSWORT"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Schliesse()
	if _, _, ok, err := c.Stand(ctx, "test_unbekannt"); err != nil || ok {
		t.Fatalf("Stand einer unbekannten Quelle: %v, %v", ok, err)
	}
	tag := time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC)
	if err := c.SetzeStand(ctx, "test", tag, 42, tag); err != nil {
		t.Fatal(err)
	}
	if t2, nr, ok, err := c.Stand(ctx, "test"); err != nil || !ok || nr != 42 || !t2.Equal(tag) {
		t.Fatalf("Stand: %s %d %v %v", t2, nr, ok, err)
	}
	jetzt := time.Now().UTC()
	verspaetung := int32(120)
	zeilen := Zeilen{}
	zeilen.Fuege("echtzeit_aenderung", "test", jetzt, jetzt, tag, "t1", "r1", uint32(3), "s1", &jetzt, &verspaetung, (*time.Time)(nil), (*int32)(nil), uint8(0), uint8(0))
	zeilen.Fuege("meldung", "test", "m1", jetzt, (*time.Time)(nil), &jetzt, uint16(1), uint16(2), "Kopf", "Text", []string{"r1"}, []string{}, []string{"t1"})
	zeilen.Fuege("iris_meldung", "r1", uint32(8000105), "", jetzt, "h", (*uint16)(nil), "", "", (*time.Time)(nil), (*time.Time)(nil), &jetzt, uint8(0))
	for tab, z := range zeilen {
		if err := c.Schreibe(ctx, tab, z); err != nil {
			t.Fatalf("%s: %v", tab, err)
		}
	}
	if err := c.Loesche(ctx, "echtzeit_aenderung", "quelle = ?", "test"); err != nil {
		t.Fatal(err)
	}
	for _, sicht := range []string{"messluecke", "fahrt_zuordnung", "zuordnungsquote"} {
		if _, err := c.AlsText(ctx, abfrageTestSicht, "SELECT * FROM "+sicht+" LIMIT 1"); err != nil {
			t.Fatalf("Sicht %s: %v", sicht, err)
		}
	}
}
