package umwelt

import (
	"context"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
)

// Die Stationsliste des DWD nennt auch längst geschlossene Stationen. Eine Gemeinde bekommt die nächste, die noch meldet.
func TestBezugNurZuMeldendenStationen(t *testing.T) {
	adresse := os.Getenv("FS_TEST_CLICKHOUSE")
	if adresse == "" {
		t.Skip("FS_TEST_CLICKHOUSE nicht gesetzt")
	}
	ctx := context.Background()
	e := einstellungen.Vorgaben()
	e.ClickHouse.Adresse, e.ClickHouse.Datenbank = adresse, "fahrtenschreiber_test_umwelt"
	ch, err := datenbank.Verbinde(ctx, e.ClickHouse, os.Getenv("FS_TEST_CLICKHOUSE_PASSWORT"))
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Schliesse()
	for _, tabelle := range []string{"umwelt_ort", "umwelt_punkt", "umwelt_bezug"} {
		if err := ch.Loesche(ctx, tabelle, "1 = 1"); err != nil {
			t.Fatal(err)
		}
	}
	jetzt := time.Now().UTC().Truncate(time.Second)
	ort := func(id string, lat float32) []any {
		return []any{"dwd_schnee", id, id, lat, float32(9.49), float32(200), "Hessen", map[string]string{}, jetzt}
	}
	if err := ch.Schreibe(ctx, "umwelt_ort", [][]any{ort("geschlossen", 51.32), ort("meldet", 51.36), ort("ohne Schnee", 51.33)}); err != nil {
		t.Fatal(err)
	}
	tag := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	if err := ch.Schreibe(ctx, "umwelt_punkt", [][]any{
		{"dwd_schnee", "schneehoehe_cm", "geschlossen", tag.AddDate(0, -2, 0), uint32(86400), float32(0), jetzt},
		{"dwd_schnee", "schneehoehe_cm", "meldet", tag, uint32(86400), float32(3), jetzt},
		{"dwd_schnee", "niederschlag_mm", "ohne Schnee", tag, uint32(86400), float32(1), jetzt},
	}); err != nil {
		t.Fatal(err)
	}
	l, err := NeuerLauf(e, ch, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.bezug(ctx, []gemeindemitte{{"06611000", 51.3183, 9.4893, 1}}, jetzt); err != nil {
		t.Fatal(err)
	}
	text, err := ch.AlsText(ctx, abfrageOrte, "SELECT ort FROM umwelt_bezug FINAL WHERE quelle = 'dwd_schnee'")
	if err != nil || len(text) != 2 || text[1][0] != "meldet" {
		t.Fatalf("Station der Gemeinde: %v %v, erwartet die nächste, die noch Schnee meldet", text, err)
	}

	// Garmisch-Partenkirchen: UV-Index vom Hohenpeißenberg statt von der näheren Zugspitze, Pollen nach dem Gebiet, in dem es liegt
	uv := func(id string, lat, lon, hoehe float32) []any {
		return []any{"dwd_uv", id, id, lat, lon, hoehe, "", map[string]string{}, jetzt}
	}
	if err := ch.Schreibe(ctx, "umwelt_ort", [][]any{uv("Zugspitze", 47.42, 10.99, 2960), uv("Hohenpeißenberg", 47.8, 11.01, 977)}); err != nil {
		t.Fatal(err)
	}
	q := e.Quellen["dwd_pollen"]
	q.Aktiv = true
	l.e.Quellen["dwd_pollen"] = q
	if _, err := l.bezug(ctx, []gemeindemitte{{"09180117", 47.4938, 11.0955, 1}}, jetzt); err != nil {
		t.Fatal(err)
	}
	text, err = ch.AlsText(ctx, abfrageOrte, "SELECT quelle, ort FROM umwelt_bezug FINAL WHERE ags = '09180117' ORDER BY quelle")
	if err != nil || len(text) != 3 || text[1][1] != "121" || text[2][1] != "Hohenpeißenberg" {
		t.Fatalf("Garmisch-Partenkirchen: %v %v", text, err)
	}
}
