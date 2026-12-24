package abfrage

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

// Alle Linien eines Verbunds: Filter über den Kreis, Grenze aus editor.linien_max, eine Linie mehr zeigt „gekappt“.
func TestLinien(t *testing.T) {
	for _, max := range []int{3000, 2} {
		e := einstellungen.Vorgaben().Editor
		e.LinienMax, e.Zwischenspeicher = max, 0
		e.Verbuende = []string{"AB|Verbund A|Landkreis Eins"}
		v, _ := LadeVerzeichnis(e, vorgabeGattungen)
		l := &sqlLeser{regeln: []struct {
			teil   string
			zeilen [][]any
		}{
			{"GROUP BY l ORDER BY anz_halte DESC", [][]any{
				{"210 · nahbus", f64(90.1), f64(1.7), f64(0.1), uint64(9000), uint64(4000)},
				{"RE4 · DB Regio", f64(80.0), f64(2.5), f64(0.5), uint64(5000), uint64(5000)},
				{"S1 · S-Bahn", f64(95.0), f64(0.5), f64(0.0), uint64(3000), uint64(3000)}}},
		}}
		d := NeuerDienst(v, l, e)
		d.jetzt = func() time.Time { return time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC) }
		z, gekappt, err := d.Liste(context.Background(), Listenfrage{Kartenfrage: Kartenfrage{Von: "2026-10-06", Bis: "2026-10-06", ToleranzMin: 5,
			Filter: []Filter{{Dimension: "verbund", Operator: "ist", Werte: []string{"Verbund A (AB)"}}}}})
		if err != nil {
			t.Fatal(err)
		}
		if want := min(max, 3); len(z) != want || gekappt != (max < 3) || z[0].Wert != "210 · nahbus" || *z[0].Puenktlichkeit != 90.1 {
			t.Fatalf("max %d: %d Linien, gekappt %v: %+v", max, len(z), gekappt, z)
		}
		sql := l.sqls[len(l.sqls)-1]
		if !strings.Contains(sql, "multiIf(landkreis IN ('Landkreis Eins'), 'Verbund A (AB)', '')") || !strings.Contains(sql, "FROM ankunft_linie_aktuell") {
			t.Fatalf("SQL ohne Verbund oder nicht aus ankunft_linie: %s", sql)
		}
	}
}

// Liste nach Verkehrsunternehmen; eine Dimension außerhalb von editor.listen_dimensionen meldet einen Fehler.
func TestListeNachBetreiber(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.Zwischenspeicher = 0
	e.BetreiberNamen = []string{"NWM|nahbus NWM"}
	v, err := LadeVerzeichnis(e, vorgabeGattungen)
	if err != nil {
		t.Fatal(err)
	}
	l := &sqlLeser{regeln: []struct {
		teil   string
		zeilen [][]any
	}{{"GROUP BY l ORDER BY anz_halte DESC", [][]any{{"nahbus NWM", f64(90.1), f64(1.7), f64(0.1), uint64(9000), uint64(4000)}}}}}
	d := NeuerDienst(v, l, e)
	d.jetzt = func() time.Time { return time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC) }
	z, _, err := d.Liste(context.Background(), Listenfrage{Kartenfrage: Kartenfrage{Von: "2026-10-06", Bis: "2026-10-06", ToleranzMin: 5}, Dimension: "betreiber"})
	if err != nil || len(z) != 1 || z[0].Wert != "nahbus NWM" {
		t.Fatalf("%v %+v", err, z)
	}
	if sql := l.sqls[len(l.sqls)-1]; !strings.Contains(sql, "SELECT toString(if(startsWith(toString(betreiber), 'unbekannt ('), 'unbekannt', transform(toString(betreiber), ['NWM'], ['nahbus NWM'], toString(betreiber)))) AS l") {
		t.Fatalf("SQL ohne Anzeigenamen der Betreiber: %s", sql)
	}
	e.ListenDimensionen = []string{"linie"}
	d = NeuerDienst(v, l, e)
	if _, _, err := d.Liste(context.Background(), Listenfrage{Dimension: "betreiber"}); err == nil || !strings.Contains(err.Error(), "Möglich sind: linie") {
		t.Fatalf("Liste nach betreiber ohne Freigabe: %v", err)
	}
}
