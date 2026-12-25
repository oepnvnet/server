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
	h := func(h uint8) *uint8 { return &h }
	d, l := anlagenDienst(t, e,
		regel{"netex_bahnhof", [][]any{{uint32(8000098), "Essen Hbf"}, {uint32(8000207), "Köln Hbf"}, {uint32(1), "Kleinhalt"}}},
		regel{"uniqExact(betriebstag)", [][]any{{uint64(0)}}},
		regel{"GROUPING SETS", [][]any{{uint8(0), "", h(7), uint32(0), uint64(1000), uint64(30)}, {uint8(0), "", h(8), uint32(0), uint64(1000), uint64(10)},
			{uint8(0), "", (*uint8)(nil), uint32(0), uint64(5), uint64(0)}, // ohne Zeit
			{uint8(1), "", (*uint8)(nil), uint32(8000207), uint64(900), uint64(90)}, {uint8(1), "", (*uint8)(nil), uint32(8000098), uint64(773), uint64(318)}, {uint8(1), "", (*uint8)(nil), uint32(1), uint64(49), uint64(49)}}},
	)
	g, err := d.GleiswechselIm(context.Background(), Musterfrage{Von: "2026-10-07"})
	if err != nil {
		t.Fatal(err)
	}
	if g.Halte != 2000 || g.Wechsel != 40 || g.Prozent != 2 || len(g.Stunden) != 2 || g.Stunden[0].Prozent != 3 || len(g.Bahnhoefe) != 2 || g.Bahnhoefe[0].Bahnhof != "Essen Hbf" || g.MinHalte != 50 {
		t.Fatalf("Gleiswechsel: %+v", g)
	}
	sql := strings.Join(l.sqls, "\n")
	for _, teil := range []string{"FROM gleis_tag WHERE tag BETWEEN"} {
		if !strings.Contains(sql, teil) {
			t.Fatalf("SQL ohne %q", teil)
		}
	}
}

// Ohne editor.verdichten hält niemand gleis_tag frisch; die Frage rechnet dann mit den Angaben je Halt.
func TestGleiswechselOhneVerdichten(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.Verdichten = false
	d, l := anlagenDienst(t, e)
	if _, err := d.GleiswechselIm(context.Background(), Musterfrage{Von: "2026-10-07"}); err != nil {
		t.Fatal(err)
	}
	if sql := strings.Join(l.sqls, "\n"); strings.Contains(sql, "gleis_tag") || !strings.Contains(sql, "FROM iris_plan") {
		t.Fatalf("SQL: %s", sql)
	}
}

func TestGleiswechselAmBahnhof(t *testing.T) {
	sieben := uint8(7)
	d, l := anlagenDienst(t, einstellungen.Vorgaben().Editor,
		regel{"FROM ankunft_bahnhof_aktuell", [][]any{{50.943, 6.958, uint64(145)}}},
		regel{"uniqExact(betriebstag)", [][]any{{uint64(0)}}},
		regel{"lower(name) IN (@namen)", [][]any{{uint32(8000207)}}},
		regel{"FROM gleis_tag WHERE tag BETWEEN", [][]any{{uint8(0), "", &sieben, uint32(0), uint64(100), uint64(8)}}},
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
