package abfrage

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/oepnvnet/server/internal/einstellungen"
)

func TestGleiswechselBundesweit(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.GleiswechselMinHalte, e.GleiswechselAnzahl = 50, 3 // andere Werte als die Vorgabe
	d, l := anlagenDienst(t, e,
		regel{"netex_bahnhof", [][]any{{"Essen Hbf", uint64(773), uint64(318)}, {"Köln Hbf", uint64(900), uint64(90)}}},
		regel{"toHour(p.soll", [][]any{{"", uint8(7), uint64(1000), uint64(30)}, {"", uint8(8), uint64(1000), uint64(10)}}},
	)
	g, err := d.GleiswechselIm(context.Background(), Musterfrage{Von: "2026-10-07"})
	if err != nil {
		t.Fatal(err)
	}
	if g.Halte != 2000 || g.Wechsel != 40 || g.Prozent != 2 || len(g.Stunden) != 2 || g.Stunden[0].Prozent != 3 || len(g.Bahnhoefe) != 2 || g.Bahnhoefe[0].Bahnhof != "Essen Hbf" || g.MinHalte != 50 {
		t.Fatalf("Gleiswechsel: %+v", g)
	}
	sql := strings.Join(l.sqls, "\n")
	for _, teil := range []string{"argMaxIf(ist_gleis", "@min", "LIMIT @anzahl", "toHour(p.soll, @zone)"} {
		if !strings.Contains(sql, teil) {
			t.Fatalf("SQL ohne %q", teil)
		}
	}
}

func TestGleiswechselAmBahnhof(t *testing.T) {
	d, l := anlagenDienst(t, einstellungen.Vorgaben().Editor,
		regel{"FROM ankunft_bahnhof_aktuell", [][]any{{50.943, 6.958, uint64(145)}}},
		regel{"lower(name) IN (@namen)", [][]any{{uint32(8000207)}}},
		regel{"toHour(p.soll", [][]any{{"", uint8(7), uint64(100), uint64(8)}}},
	)
	g, err := d.GleiswechselIm(context.Background(), Musterfrage{Von: "2026-10-07", Bahnhof: "Köln Hbf"})
	if err != nil || g.Bahnhof != "Köln Hbf" || !g.Gefunden || g.Prozent != 8 || len(g.Bahnhoefe) != 0 {
		t.Fatalf("am Bahnhof: %v %+v", err, g)
	}
	if !strings.Contains(strings.Join(l.sqls, "\n"), "eva IN (@evas)") {
		t.Fatal("die Abfrage grenzt auf die EVA-Nummern des Bahnhofs ein")
	}
	// ohne IRIS-Station: verständlicher Hinweis statt Fehler
	d, _ = anlagenDienst(t, einstellungen.Vorgaben().Editor, regel{"FROM ankunft_bahnhof_aktuell", [][]any{{50.0, 7.0, uint64(10)}}})
	g, err = d.GleiswechselIm(context.Background(), Musterfrage{Von: "2026-10-07", Bahnhof: "Bushalt"})
	if err != nil || g.Gefunden || !strings.Contains(g.Hinweis, "Bushalt") {
		t.Fatalf("ohne Station: %v %+v", err, g)
	}
}

func TestNamensFormen(t *testing.T) {
	f := namensFormen("S+U Jungfernheide Bhf (Berlin)")
	for _, soll := range []string{"jungfernheide", "berlin jungfernheide", "berlin-jungfernheide", "s+u jungfernheide bhf (berlin)"} {
		if !slices.Contains(f, soll) {
			t.Fatalf("%q fehlt in %v", soll, f)
		}
	}
	if f := namensFormen("Köln Hbf"); !slices.Contains(f, "köln hbf") {
		t.Fatalf("Köln Hbf: %v", f)
	}
}
