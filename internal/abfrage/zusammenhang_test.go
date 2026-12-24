package abfrage

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

// Gruppen nach Wetterereignis, Schwere, Tagesart und Bundesland über editor.zahlen_tage Tage (hier 3), Mindestzahl
// der Halte aus editor.zusammenhang_min_halte (hier 50) als Parameter.
func TestZusammenhang(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.ZahlenTage, e.ZusammenhangMinHalte = 3, 50
	p := func(v float64) *float64 { return &v }
	d, l := anlagenDienst(t, e,
		regel{"toString(bundesland) AS l", [][]any{{"Niedersachsen", p(92.0), p(85.0), uint64(400)}}},
		regel{"GROUP BY wochentag, stunde", [][]any{{uint8(2), uint8(8), uint64(900), p(88.0), uint64(1)}, {uint8(2), uint8(3), uint64(40), p(99.0), uint64(1)}, {uint8(4), uint8(8), uint64(800), p(91.0), uint64(2)}}},
		regel{"wetter_ereignis) = '', 'keine Warnung'", [][]any{{"keine Warnung", uint64(1000), p(91.0), p(1.2), p(0.5)}, {"STURMBÖEN", uint64(300), p(84.0), p(2.5), p(1.5)}}},
	)
	z, err := d.Zusammenhang(context.Background(), "2026-10-09")
	if err != nil {
		t.Fatal(err)
	}
	if z.Von != "2026-10-07" || len(z.Ereignisse) != 2 || z.Ereignisse[1].Wert != "STURMBÖEN" || len(z.Laender) != 1 || *z.Laender[0].Mit != 85 {
		t.Fatalf("%+v", z)
	}
	if len(z.Woche) != 2 || z.TageJe[4] != 2 || z.TageJe[2] != 1 {
		t.Fatalf("Woche: %+v %v", z.Woche, z.TageJe)
	}
	for _, x := range z.Woche {
		if x.Halte < uint64(einstellungen.Vorgaben().Editor.WocheMinHalte) {
			t.Fatalf("Zelle unter der Mindestzahl: %+v", x)
		}
	}
	if !strings.Contains(fmt.Sprint(l.par), "{min 50}") || !strings.Contains(strings.Join(l.sqls, "\n"), "NOT LIKE 'ohne Kalender%'") {
		t.Fatalf("Parameter %v", l.par)
	}
}

// Mit editor.verdichten liest Zusammenhang die Tabelle ankunft_linie; die Pünktlichkeit kommt aus der Verteilung je Minute
// und folgt der Toleranz (ganze Minuten, höchstens 60). Ohne die verdichteten Tabellen bleibt ankunft der Rückweg.
func TestZusammenhangQuelle(t *testing.T) {
	faelle := []struct {
		name      string
		verdicht  bool
		toleranz  time.Duration
		tolMin    string
		sollQuell string
	}{
		{"verdichtet, Vorgabe", true, 0, "", "FROM ankunft_linie_aktuell WHERE"},
		{"verdichtet, 10 Minuten", true, 10 * time.Minute, "{tol_min 10}", "FROM ankunft_linie_aktuell WHERE"},
		{"verdichtet, 90 Sekunden zählen als 1 Minute", true, 90 * time.Second, "{tol_min 1}", "FROM ankunft_linie_aktuell WHERE"},
		{"verdichtet, über 60 Minuten", true, 3 * time.Hour, "{tol_min 60}", "FROM ankunft_linie_aktuell WHERE"},
		{"unverdichtet", false, 5 * time.Minute, "{tol 300}", "FROM ankunft_aktuell WHERE"},
	}
	for _, f := range faelle {
		t.Run(f.name, func(t *testing.T) {
			e := einstellungen.Vorgaben().Editor
			e.ZahlenTage, e.ZusammenhangMinHalte, e.Verdichten = 3, 50, f.verdicht
			if f.toleranz > 0 {
				e.ToleranzVorgabe = einstellungen.Dauer(f.toleranz)
			}
			d, l := anlagenDienst(t, e)
			if _, err := d.Zusammenhang(context.Background(), "2026-10-09"); err != nil {
				t.Fatal(err)
			}
			sql := strings.Join(l.sqls, "\n")
			soll := 5
			if f.verdicht {
				soll++ // der erste Tag mit Echtzeit
			}
			if len(l.sqls) != soll {
				t.Fatalf("erwartet %d Abfragen (3 Gruppen, Land, Woche, verdichtet der erste Tag), gelesen %d", soll, len(l.sqls))
			}
			if !strings.Contains(sql, f.sollQuell) {
				t.Fatalf("Quelle %q fehlt:\n%s", f.sollQuell, sql)
			}
			if f.verdicht && strings.Contains(sql, "FROM ankunft_aktuell WHERE") {
				t.Fatalf("verdichtet, aber ankunft gelesen:\n%s", sql)
			}
			if f.verdicht && !strings.Contains(sql, "@tol_min + 1") {
				t.Fatalf("Pünktlichkeit soll aus der Verteilung kommen:\n%s", sql)
			}
			if f.tolMin != "" && !strings.Contains(fmt.Sprint(l.par), f.tolMin) {
				t.Fatalf("Parameter ohne %s: %v", f.tolMin, l.par)
			}
		})
	}
}
