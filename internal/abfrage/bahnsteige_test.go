package abfrage

import (
	"context"
	"strings"
	"testing"

	"github.com/oepnvnet/server/internal/einstellungen"
)

func TestBahnsteigeAm(t *testing.T) {
	h76, h96 := uint16(76), uint16(96)
	l442, b9 := float32(442), float32(9)
	d, l := anlagenDienst(t, einstellungen.Vorgaben().Editor,
		regel{"FROM ankunft_bahnhof_aktuell", [][]any{{53.553, 10.007, uint64(400)}}},
		regel{"lower(name) IN (@namen)", [][]any{{uint32(8002549)}}},
		regel{"FROM netex_steig", [][]any{
			{"Bahnsteig Gleis 11/12", "railIslandPlatform", []string{"11", "12"}, []string{}, &h76, (*float32)(nil), (*float32)(nil), "outdoors", "", "true", "true", "false", "true", "true", "unknown", uint8(0)},
			{"Bahnsteig Gleis 5/6", "railIslandPlatform", []string{"5", "6"}, []string{"A", "B"}, &h76, &l442, &b9, "outdoors", "wellLit", "true", "true", "false", "true", "true", "unknown", uint8(1)},
			{"Bahnsteig Gleis 1/2", "railIslandPlatform", []string{"1", "2"}, []string{}, &h96, (*float32)(nil), (*float32)(nil), "indoors", "", "partial", "", "", "", "", "", uint8(0)},
		}},
	)
	b, err := d.BahnsteigeAm(context.Background(), Musterfrage{Von: "2026-10-07", Bahnhof: "Hamburg Hbf"})
	if err != nil || !b.Gefunden || len(b.Steige) != 3 {
		t.Fatalf("Bahnsteige: %v %+v", err, b)
	}
	if b.Steige[0].Gleise[0] != "1" || b.Steige[1].Gleise[0] != "5" || b.Steige[2].Gleise[0] != "11" {
		t.Fatalf("Reihenfolge nach Gleis: %+v", b.Steige)
	}
	if s := b.Steige[1]; *s.HoeheCm != 76 || *s.LaengeM != 442 || !s.Wetterschutz || len(s.Abschnitte) != 2 {
		t.Fatalf("Gleis 5/6: %+v", s)
	}
	sql := strings.Join(l.sqls, "\n")
	for _, teil := range []string{"eva IN (@evas)", "argMax(vorhanden, abgerufen) = 1", "max(abgerufen)"} {
		if !strings.Contains(sql, teil) {
			t.Fatalf("SQL ohne %q", teil)
		}
	}
	// Bahnhof ohne DB-Station: Hinweis statt Fehler
	d, _ = anlagenDienst(t, einstellungen.Vorgaben().Editor, regel{"FROM ankunft_bahnhof_aktuell", [][]any{{50.0, 7.0, uint64(10)}}})
	b, err = d.BahnsteigeAm(context.Background(), Musterfrage{Von: "2026-10-07", Bahnhof: "Bushalt"})
	if err != nil || b.Gefunden || !strings.Contains(b.Hinweis, "Bushalt") {
		t.Fatalf("ohne Station: %v %+v", err, b)
	}
	if _, err := d.BahnsteigeAm(context.Background(), Musterfrage{Von: "2026-10-07"}); err == nil || !strings.Contains(err.Error(), "Bahnhof fehlt") {
		t.Fatalf("ohne Bahnhof: %v", err)
	}
}
