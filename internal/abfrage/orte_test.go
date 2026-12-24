package abfrage

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

// Orte verbindet die Kennzahlen je Gemeinde mit dem Standort ihres meistbefahrenen Bahnhofs; Gemeinden ohne
// Standort und unbekannte entfallen, kreisfreie Städte verlieren den Zusatz ihres Kreises (#88), die Grenze kommt aus editor.orte_anzahl.
func TestOrte(t *testing.T) {
	for _, anzahl := range []int{400, 2} {
		e := einstellungen.Vorgaben().Editor
		e.OrteAnzahl, e.Zwischenspeicher = anzahl, 0
		v, _ := LadeVerzeichnis(e, vorgabeGattungen)
		l := &sqlLeser{regeln: []struct {
			teil   string
			zeilen [][]any
		}{
			{"argMax(name", [][]any{{"Hamburg", "Hamburg Hbf", float32(53.55), float32(10.0)}, {"Köln (Kreisfreie Stadt Köln)", "Köln Hbf", float32(50.94), float32(6.96)}}},
			{"GROUP BY g ORDER BY anz_halte DESC", [][]any{
				{"Hamburg", f64(81.5), f64(2.4), f64(1.2), uint64(90000), uint64(85000)},
				{"Köln (Kreisfreie Stadt Köln)", f64(74.0), f64(3.1), f64(2.0), uint64(70000), uint64(66000)},
				{"Nirgendwo", f64(90), f64(1), f64(0), uint64(10), uint64(10)}}},
		}}
		d := NeuerDienst(v, l, e)
		d.jetzt = func() time.Time { return time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC) }
		o, err := d.Orte(context.Background(), Kartenfrage{Von: "2026-10-06", Bis: "2026-10-06", ToleranzMin: 5})
		if err != nil {
			t.Fatal(err)
		}
		if len(o) != 2 || o[0].Name != "Hamburg" || o[0].Bahnhof != "Hamburg Hbf" || o[0].Lat != 53.55 || *o[0].Puenktlichkeit != 81.5 || o[1].Halte != 70000 || o[1].Name != "Köln" {
			t.Fatalf("Orte: %+v", o)
		}
		gefunden := false
		for i, sql := range l.sqls {
			if !strings.Contains(sql, "toString(gemeinde) NOT IN ('', 'unbekannt')") {
				t.Fatalf("unbekannte Orte nicht ausgeschlossen: %s", sql)
			}
			if strings.Contains(sql, "LIMIT @grenze") {
				for _, p := range l.par[i] {
					if fmt.Sprint(p) == fmt.Sprintf("{grenze %d}", anzahl) {
						gefunden = true
					}
				}
			}
		}
		if !gefunden {
			t.Fatalf("Grenze %d fehlt in den Parametern: %v", anzahl, l.par)
		}
	}
}

// Ein Filter auf eine Gemeinde findet beide Formen des Namens: Fakten von vorher („Essen (Kreisfreie Stadt Essen)“) und
// nachher („Essen“), alte und neue Links.
func TestGemeindenamen(t *testing.T) {
	for name, w := range map[string]string{
		"Essen":                           "Essen|Essen (Kreisfreie Stadt Essen)|Essen (Stadtkreis Essen)",
		"Essen (Kreisfreie Stadt Essen)":  "Essen (Kreisfreie Stadt Essen)|Essen|Essen (Stadtkreis Essen)",
		"Neustadt (Landkreis Coburg)":     "Neustadt (Landkreis Coburg)",
		"Neustadt (Kreisfreie Stadt Hof)": "Neustadt (Kreisfreie Stadt Hof)",
	} {
		if n := strings.Join(gemeindenamen([]string{name}), "|"); n != w {
			t.Errorf("%s: %s, erwartet %s", name, n, w)
		}
	}
}
