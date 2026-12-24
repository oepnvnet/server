package abfrage

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/gleise"
)

// Netz einer Linie: Halte mit Werten aus den Ankünften, ganzer Laufweg aus dem Fahrplan (auch Halte ohne Ankunft,
// etwa vor einer laufenden Fahrt), Grenze editor.netz_max_halte; doppelte Zeilen des Fahrplans zählen einmal. Ein
// Bahnhof zeigt nur die Halte der Auswahl. Ohne Auswahl eine verständliche Meldung.
func TestNetzEinerLinie(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.NetzMaxHalte, e.NetzFahrplan, e.NetzNamenTage = 3, "plan_test", 3 // andere Werte als die Vorgabe
	werte := regel{"GROUP BY h ORDER BY n DESC", [][]any{
		{"Wismar Bahnhof", 53.9, 11.4, uint64(40), f64(91.5), f64(1.2)},
		{"Bad Kleinen Bahnhof", 53.77, 11.47, uint64(38), f64(80.0), f64(2.5)}}}
	version := regel{"FROM gtfs_version", [][]any{{"pv1"}}}
	plan := regel{"FROM gtfs_fahrtinhalt AS i", [][]any{
		{"", uint64(7), uint64(30), uint32(0), "Wismar Bahnhof", "S:" + "Wismar Bahnhof", 53.9, 11.4, "", ""},
		{"", uint64(7), uint64(30), uint32(1), "Bad Kleinen Bahnhof", "S:" + "Bad Kleinen Bahnhof", 53.77, 11.47, "", ""},
		{"", uint64(7), uint64(30), uint32(1), "Bad Kleinen Bahnhof", "S:" + "Bad Kleinen Bahnhof", 53.77, 11.47, "", ""},
		{"", uint64(7), uint64(30), uint32(2), "Schwerin Hbf", "S:" + "Schwerin Hbf", 53.63, 11.41, "", ""},
		{"", uint64(7), uint64(30), uint32(3), "Ludwigslust Bahnhof", "S:" + "Ludwigslust Bahnhof", 53.33, 11.49, "", ""}}}
	d, l := anlagenDienst(t, e, version, werte, plan)
	linie := []Filter{{Dimension: "linie", Operator: "ist", Werte: []string{"RE8 · ODEG"}}}
	n, err := d.Netz(context.Background(), Kartenfrage{Von: "2026-10-07", Bis: "2026-10-07", Filter: linie})
	if err != nil {
		t.Fatal(err)
	}
	if len(n.Halte) != 3 || n.Halte[0].Name != "Wismar Bahnhof" || *n.Halte[1].Puenktlichkeit != 80 || n.Halte[2].Name != "Ludwigslust Bahnhof" || n.Halte[2].Halte != 0 || !n.Gekappt {
		t.Fatalf("Halte: %+v", n)
	}
	if len(n.Kanten) != 1 || n.Kanten[0].A != 0 || n.Kanten[0].B != 1 || n.Kanten[0].Fahrten != 30 || n.Kanten[0].Weg != nil {
		t.Fatalf("Kanten: %+v", n.Kanten)
	}
	sql := ""
	for i, s := range l.sqls {
		if strings.Contains(s, "FROM gtfs_fahrtinhalt") {
			sql = s + fmt.Sprint(l.par[i])
		}
	}
	// Linie: alle Fahrten laut Fahrplan, gleich an welchem Tag
	// Linie: alle Fahrten laut Fahrplan, benannt wie in den Ankünften der letzten editor.netz_namen_tage Tage
	if !strings.Contains(sql, "IN (@netz_werte)") || !strings.Contains(sql, "t.version = @pv") || !strings.Contains(sql, "netz_werte [RE8 · ODEG]") ||
		!strings.Contains(sql, "pv pv1") || !strings.Contains(sql, "plan plan_test") || !strings.Contains(sql, "tag BETWEEN @namen_von AND @bis") ||
		!strings.Contains(sql, "namen_von 2026-10-05") || !strings.Contains(sql, "WHERE name IN (@netz_werte)") {
		t.Fatalf("Abfrage: %s", sql)
	}
	d, l = anlagenDienst(t, e, werte, plan)
	n, err = d.Netz(context.Background(), Kartenfrage{Von: "2026-10-07", Bis: "2026-10-07", Filter: []Filter{{Dimension: "gemeinde", Operator: "ist", Werte: []string{"Wismar"}}}})
	if err != nil || len(n.Halte) != 2 || len(n.Kanten) != 1 || n.Gekappt {
		t.Fatalf("Ort: nur die Halte mit Ankünften: %v %+v", err, n)
	}
	for _, s := range l.sqls {
		if strings.Contains(s, "FROM gtfs_fahrtinhalt AS i") && !strings.Contains(s, "FROM ankunft_aktuell WHERE") {
			t.Fatalf("Ort: Fahrten aus den Ankünften erwartet: %s", s)
		}
	}
	if _, err := d.Netz(context.Background(), Kartenfrage{Von: "2026-10-07"}); err == nil || !strings.Contains(err.Error(), "Auswahl") {
		t.Fatalf("ohne Auswahl: %v", err)
	}
}

// Mit Bahnhof zählen nur die Begründungen seiner IRIS-Stationen; ohne IRIS-Station ein Hinweis statt Zahlen.
func TestUrsachenAmBahnhof(t *testing.T) {
	d, l := anlagenDienst(t, einstellungen.Vorgaben().Editor,
		regel{"FROM ankunft_bahnhof_aktuell", [][]any{{53.9, 11.4, uint64(100)}}},
		regel{"FROM netex_bahnhof", [][]any{{uint32(8010381)}}},
		regel{"FROM iris_meldung", [][]any{{uint16(80), uint64(5)}}})
	a, err := d.Ursachen(context.Background(), Musterfrage{Von: "2026-10-07", Bahnhof: "Wismar Hbf"})
	if err != nil {
		t.Fatal(err)
	}
	iris := ""
	for _, s := range l.sqls {
		if strings.Contains(s, "FROM iris_meldung") {
			iris = s
		}
	}
	if a.Bahnhof != "Wismar Hbf" || a.Nennung != 5 || !strings.Contains(a.Hinweis, "Wismar Hbf") || !strings.Contains(iris, "eva IN (@evas)") {
		t.Fatalf("Ursachen: %+v\n%s", a, iris)
	}
	d, _ = anlagenDienst(t, einstellungen.Vorgaben().Editor, regel{"FROM ankunft_bahnhof_aktuell", [][]any{{53.9, 11.4, uint64(100)}}})
	a, err = d.Ursachen(context.Background(), Musterfrage{Von: "2026-10-07", Bahnhof: "Busbahnhof Wismar"})
	if err != nil || len(a.Gruppen) != 0 || !strings.Contains(a.Hinweis, "nur für Bahnhöfe der DB") {
		t.Fatalf("ohne IRIS: %v %+v", err, a)
	}
}

// Mit Auswahl rechnet die Entstehung auf den Fahrten, die sie berühren, und zählt nur Ankünfte in ihr.
func TestEntstehungMitAuswahl(t *testing.T) {
	d, l := anlagenDienst(t, einstellungen.Vorgaben().Editor, regel{"lagInFrame", [][]any{{"Bad Kleinen", "Wismar Hbf", 40.0, uint64(12), float32(11.47), float32(53.77), float32(11.4), float32(53.9)}}})
	a, err := d.Entstehung(context.Background(), Musterfrage{Von: "2026-10-07", Filter: []Filter{{Dimension: "bahnhof", Operator: "ist", Werte: []string{"Wismar Hbf"}}}})
	if err != nil || len(a) != 1 || a[0].Nach != "Wismar Hbf" {
		t.Fatalf("Entstehung: %v %+v", err, a)
	}
	s := l.sqls[0]
	if !strings.Contains(s, "(tag, fahrt) IN (SELECT tag, fahrt FROM ankunft_aktuell WHERE tag BETWEEN @von AND @bis AND toString(station_name) IN (@f0))") ||
		strings.Count(s, "toString(station_name) IN (@f0)") != 2 || strings.Contains(s, "verkehrsmittel IN") {
		t.Fatalf("SQL der Auswahl:\n%s", s)
	}
}

// Verbindungen eines Bahnhofs: alle Linien laut Fahrplan, auch ohne Fahrt im Zeitraum (IC 2000), mit Werten aus den
// Ankünften; Fernverkehr zuerst, dann nach Gattung, Grenze editor.ansicht_verbindungen_anzahl. Halte und Strecken je
// Linie aus den Laufwegen laut Fahrplan; erreichbare Halte je Linie ohne den Bahnhof selbst.
func TestVerbindungenAmBahnhof(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.AnsichtVerbindungenAnzahl = 4 // anderer Wert als die Vorgabe
	d, l := anlagenDienst(t, e,
		regel{"FROM gtfs_version", [][]any{{"pv1"}}},
		regel{"map(toString(headsign)", [][]any{
			{"ICE 25 · DB Fernverkehr AG", "ICE", "Fernverkehr", uint64(40), []string{"München Hbf"}},
			{"IC 2000 · DB Fernverkehr AG", "IC", "Fernverkehr", uint64(6), []string{"Köln Hbf"}},
			{"RE8 · ODEG", "RE", "Nahverkehr", uint64(400), []string{"Wismar Bahnhof"}},
			{"RB11 · DB Regio", "RB", "Nahverkehr", uint64(300), []string{"Rostock Hbf"}},
			{"241 · NWM", "Bus", "Nahverkehr", uint64(30), []string{"Neukloster"}}}},
		regel{"map(toString(richtung)", [][]any{
			{"ICE 25 · DB Fernverkehr AG", "Zug", "ICE", "Fernverkehr", uint64(2), f64(50), f64(8), f64(0), []string{"München Hbf"}, "09:10", "17:10"},
			{"RE8 · ODEG", "Zug", "RE", "Nahverkehr", uint64(32), f64(90), f64(1.5), f64(2), []string{"Wismar Bahnhof", "Elsterwerda"}, "05:12", "23:40"},
			{"RB11 · DB Regio", "Zug", "RB", "Nahverkehr", uint64(20), f64(80), f64(2.5), f64(0), []string{"Rostock Hbf"}, "05:30", "22:10"}}},
		regel{"GROUP BY h ORDER BY n DESC", [][]any{
			{"Wismar Bahnhof", 53.9, 11.47, uint64(52), f64(86), f64(1.8)},
			{"Bad Kleinen Bahnhof", 53.77, 11.47, uint64(32), f64(85), f64(2)}}},
		regel{"FROM gtfs_fahrtinhalt AS i", [][]any{
			{"RB11 · DB Regio", uint64(5), uint64(20), uint32(0), "Wismar Bahnhof", "S:Wismar Bahnhof", 53.9, 11.47, "SH1", "v1"},
			{"RB11 · DB Regio", uint64(5), uint64(20), uint32(1), "Rostock Hbf", "S:Rostock Hbf", 54.08, 12.13, "SH1", "v1"},
			{"RE8 · ODEG", uint64(3), uint64(32), uint32(0), "Wismar Bahnhof", "S:Wismar Bahnhof", 53.9, 11.47, "", ""},
			{"RE8 · ODEG", uint64(3), uint64(32), uint32(1), "Bad Kleinen Bahnhof", "S:Bad Kleinen Bahnhof", 53.77, 11.47, "", ""}}},
		regel{"FROM gtfs_verlaufpunkt", [][]any{{"v1", "SH1", []float32{11.47, 11.8, 12.13}, []float32{53.9, 54.0, 54.08}}}})
	v, err := d.Verbindungen(context.Background(), Kartenfrage{Von: "2026-10-08", Bis: "2026-10-08", Filter: []Filter{{Dimension: "bahnhof", Operator: "ist", Werte: []string{"Wismar Bahnhof"}}}})
	if err != nil {
		t.Fatal(err)
	}
	li := v.Linien
	if len(li) != 4 || !v.Gekappt || li[0].Gattung != "ICE" || !li[0].Fernverkehr || li[0].Fahrten != 2 || li[0].FahrtenPlan != 40 ||
		li[1].Linie != "IC 2000 · DB Fernverkehr AG" || li[1].Fahrten != 0 || li[1].FahrtenPlan != 6 || li[1].Puenktlichkeit != nil ||
		li[2].Linie != "RE8 · ODEG" || li[2].Fernverkehr || li[2].Ziele != 1 || li[2].Verkehrsmittel != "Zug" || li[3].Erste != "05:30" {
		t.Fatalf("Linien: %+v", li)
	}
	k := v.Kanten[1]
	if len(v.Halte) != 3 || v.Halte[2].Name != "Rostock Hbf" || len(v.Kanten) != 2 || k.A != 0 || k.B != 2 || k.L != 3 || k.Fahrten != 20 {
		t.Fatalf("Netz: %+v %+v", v.Halte, v.Kanten)
	}
	sql := ""
	for i, s := range l.sqls {
		if strings.Contains(s, "FROM gtfs_fahrtinhalt AS i") {
			sql = s + fmt.Sprint(l.par[i])
		}
	}
	if !strings.Contains(sql, "t.version = @pv") || !strings.Contains(sql, "name IN (@halt_namen)") || !strings.Contains(sql, "IN (@linien)") ||
		!strings.Contains(sql, "[ICE 25 · DB Fernverkehr AG IC 2000 · DB Fernverkehr AG RE8 · ODEG RB11 · DB Regio]") {
		t.Fatalf("SQL der Laufwege: %s", sql)
	}
	// Weg aus dem Verlauf SH1, in Richtung von Halt A (Wismar) nach B (Rostock); RE8 ohne Verlauf bleibt gerade
	if len(k.Weg) != 3 || k.Weg[0] != [2]float64{11.47, 53.9} || k.Weg[2] != [2]float64{12.13, 54.08} || v.Kanten[0].Weg != nil {
		t.Fatalf("Wege: %+v", v.Kanten)
	}
	if _, err := d.Verbindungen(context.Background(), Kartenfrage{Von: "2026-10-08", Filter: []Filter{{Dimension: "linie", Operator: "ist", Werte: []string{"RE8 · ODEG"}}}}); err == nil || !strings.Contains(err.Error(), "Bahnhof") {
		t.Fatalf("ohne Bahnhof: %v", err)
	}
}

// Vereinfachen: Punkte nahe der Geraden fallen weg, ein Knick über der Toleranz bleibt; Toleranz 0 behält alles.
func TestVereinfache(t *testing.T) {
	p := [][2]float64{{10, 53}, {10.0001, 53.00000001}, {10.0002, 53}, {10.01, 53.01}, {10.02, 53}}
	if r := vereinfache(p, 15); len(r) != 3 || r[1] != [2]float64{10.01, 53.01} {
		t.Fatalf("15 m: %v", r)
	}
	if r := vereinfache(p, 0); len(r) != 5 {
		t.Fatalf("0 m: %v", r)
	}
}

// Gleiswege haben Vorrang vor dem Verlauf des Fahrplans; die Streckendatei kennt Stationen, nicht Namen, und speichert
// in Richtung von der kleineren Kennung. Stufe aus editor.netz_gleis_stufe.
func TestWegAufGleisen(t *testing.T) {
	pfad := filepath.Join(t.TempDir(), "strecken.json.gz")
	fein := gleise.Kodiere([]gleise.Punkt{{53.77, 11.47}, {53.83, 11.44}, {53.9, 11.4}})
	grob := gleise.Kodiere([]gleise.Punkt{{53.77, 11.47}, {53.9, 11.4}})
	if err := gleise.Schreibe(pfad, &gleise.Datei{Strecken: []gleise.Strecke{{Von: "S:Bad Kleinen Bahnhof", Nach: "S:Wismar Bahnhof", Stufen: []string{grob, fein}}}}); err != nil {
		t.Fatal(err)
	}
	e := einstellungen.Vorgaben().Editor
	e.NetzGleisStufe = 1 // anderer Wert als die Vorgabe
	d, _ := anlagenDienst(t, e, regel{"FROM gtfs_version", [][]any{{"pv1"}}},
		regel{"GROUP BY h ORDER BY n DESC", [][]any{{"Wismar Bahnhof", 53.9, 11.4, uint64(40), f64(91.5), f64(1.2)}}},
		regel{"FROM gtfs_fahrtinhalt", [][]any{
			{"", uint64(7), uint64(30), uint32(0), "Wismar Bahnhof", "S:Wismar Bahnhof", 53.9, 11.4, "SH9", "v1"},
			{"", uint64(7), uint64(30), uint32(1), "Bad Kleinen Bahnhof", "S:Bad Kleinen Bahnhof", 53.77, 11.47, "SH9", "v1"}}})
	d.MitGleisen(pfad, time.Hour)
	n, err := d.Netz(context.Background(), Kartenfrage{Von: "2026-10-07", Bis: "2026-10-07", Filter: []Filter{{Dimension: "linie", Operator: "ist", Werte: []string{"RE8 · ODEG"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(n.Kanten) != 1 || len(n.Kanten[0].Weg) != 3 || n.Kanten[0].Weg[0] != [2]float64{11.4, 53.9} || n.Kanten[0].Weg[1] != [2]float64{11.44, 53.83} {
		t.Fatalf("Weg auf Gleisen von Wismar (A) nach Bad Kleinen: %+v", n.Kanten)
	}
}

// Ohne direkten Gleisweg zwischen zwei Halten: Weg über Bahnhöfe, durch die der Zug ohne Halt fährt (A über B nach C);
// länger als editor.netz_umweg_prozent der Luftlinie bleibt es beim Verlauf bzw. gerade.
func TestWegUeberDurchfahreneBahnhoefe(t *testing.T) {
	pfad := filepath.Join(t.TempDir(), "strecken.json.gz")
	ab := gleise.Kodiere([]gleise.Punkt{{53.9, 11.4}, {53.85, 11.42}, {53.8, 11.45}})
	bc := gleise.Kodiere([]gleise.Punkt{{53.8, 11.45}, {53.7, 11.42}, {53.6, 11.4}})
	if err := gleise.Schreibe(pfad, &gleise.Datei{Strecken: []gleise.Strecke{{Von: "A", Nach: "B", Stufen: []string{ab}}, {Von: "B", Nach: "C", Stufen: []string{bc}}}}); err != nil {
		t.Fatal(err)
	}
	netz := func(umweg int) *Netz {
		e := einstellungen.Vorgaben().Editor
		e.NetzUmwegProzent, e.NetzVerlaufToleranzM = umweg, 0
		d, _ := anlagenDienst(t, e, regel{"FROM gtfs_version", [][]any{{"pv1"}}},
			regel{"FROM gtfs_fahrtinhalt AS i", [][]any{
				{"", uint64(7), uint64(5), uint32(0), "Wismar Bahnhof", "A", 53.9, 11.4, "", ""},
				{"", uint64(7), uint64(5), uint32(1), "Schwerin Hbf", "C", 53.6, 11.4, "", ""}}})
		d.MitGleisen(pfad, time.Hour)
		n, err := d.Netz(context.Background(), Kartenfrage{Von: "2026-10-07", Bis: "2026-10-07", Filter: []Filter{{Dimension: "zugnummer", Operator: "ist", Werte: []string{"ICE 1001"}}}})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	n := netz(160)
	if len(n.Kanten) != 1 || len(n.Kanten[0].Weg) != 5 || n.Kanten[0].Weg[2] != [2]float64{11.45, 53.8} {
		t.Fatalf("Weg über B: %+v", n.Kanten)
	}
	if n := netz(100); n.Kanten[0].Weg != nil {
		t.Fatalf("Umweg über der Grenze: %+v", n.Kanten)
	}
}

// Busse: ein genauer Verlauf laut Fahrplan gilt vor der Straße; ein grober Verlauf (nur von Halt zu Halt) bleibt
// offen, dann gilt der Weg aus der Streckendatei der Straßen (auskunft.karte_strassen_datei); ohne beides gerade.
func TestWegAufStrassen(t *testing.T) {
	pfad := filepath.Join(t.TempDir(), "strassen.json.gz")
	ab := gleise.Kodiere([]gleise.Punkt{{53.90, 11.40}, {53.91, 11.42}, {53.90, 11.44}})
	bc := gleise.Kodiere([]gleise.Punkt{{53.90, 11.44}, {53.92, 11.46}, {53.90, 11.48}})
	if err := gleise.Schreibe(pfad, &gleise.Datei{Strecken: []gleise.Strecke{{Von: "A", Nach: "B", Stufen: []string{ab}}, {Von: "B", Nach: "C", Stufen: []string{bc}}}}); err != nil {
		t.Fatal(err)
	}
	e := einstellungen.Vorgaben().Editor
	e.NetzVerlaufToleranzM = 0
	d, _ := anlagenDienst(t, e, regel{"FROM gtfs_version", [][]any{{"pv1"}}},
		regel{"FROM gtfs_fahrtinhalt AS i", [][]any{
			{"", uint64(7), uint64(5), uint32(0), "Halt A", "A", 53.90, 11.40, "SH1", "v1"},
			{"", uint64(7), uint64(5), uint32(1), "Halt B", "B", 53.90, 11.44, "SH1", "v1"},
			{"", uint64(7), uint64(5), uint32(2), "Halt C", "C", 53.90, 11.48, "SH1", "v1"},
			{"", uint64(7), uint64(5), uint32(3), "Halt D", "D", 53.90, 11.52, "SH1", "v1"}}},
		// A–B genau (Bogen nach Süden), B–C und C–D grob von Halt zu Halt
		regel{"FROM gtfs_verlaufpunkt", [][]any{{"v1", "SH1", []float32{11.40, 11.42, 11.44, 11.44, 11.48, 11.52}, []float32{53.90, 53.89, 53.90, 53.90, 53.90, 53.90}}}})
	d.MitStrassen(pfad, time.Hour)
	n, err := d.Netz(context.Background(), Kartenfrage{Von: "2026-10-07", Bis: "2026-10-07", Filter: []Filter{{Dimension: "linie", Operator: "ist", Werte: []string{"5 · Stadtbus"}}}})
	if err != nil {
		t.Fatal(err)
	}
	weg := map[string][][2]float64{}
	for _, k := range n.Kanten {
		weg[n.Halte[k.A].Name+"–"+n.Halte[k.B].Name] = k.Weg
	}
	for name, w := range weg {
		switch {
		case (name == "Halt A–Halt B" || name == "Halt B–Halt A") && (len(w) != 3 || (w[1] != [2]float64{11.42, 53.89})):
			t.Fatalf("A–B aus dem Verlauf: %v", w)
		case (name == "Halt B–Halt C" || name == "Halt C–Halt B") && (len(w) != 3 || (w[1] != [2]float64{11.46, 53.92})):
			t.Fatalf("B–C von der Straße: %v", w)
		case (name == "Halt C–Halt D" || name == "Halt D–Halt C") && w != nil:
			t.Fatalf("C–D gerade: %v", w)
		}
	}
	if len(weg) != 3 {
		t.Fatalf("Kanten: %v", weg)
	}
}

// Filter auf Gattung oder Bereich: ist lässt nur die Werte zu, ist_nicht schließt sie aus; andere Dimensionen zählen nicht.
func TestPasstFilter(t *testing.T) {
	f := []Filter{{Dimension: "gattung", Operator: "ist", Werte: []string{"ICE", "IC"}}, {Dimension: "bereich", Operator: "ist_nicht", Werte: []string{"Nahverkehr"}},
		{Dimension: "bahnhof", Operator: "ist", Werte: []string{"Hamburg Hbf"}}}
	if !passtFilter(f, "gattung", "ICE") || passtFilter(f, "gattung", "RE") || passtFilter(f, "bereich", "Nahverkehr") || !passtFilter(f, "bereich", "Fernverkehr") || !passtFilter(nil, "gattung", "Bus") {
		t.Fatal("Filter falsch ausgewertet")
	}
	if _, d, ok := laufwegFilter([]Filter{f[0], {Dimension: "linie", Operator: "ist", Werte: []string{"ICE 25 · DB Fernverkehr AG"}}}); !ok || d != "linie" {
		t.Fatal("Linie neben Gattung nicht erkannt")
	}
}

// Wege bleiben kodiert im Speicher und kommen in beiden Richtungen mit denselben Punkten heraus, auch wenn die Datei
// sie von der größeren Kennung aus nennt.
func TestGleisWegKodiertBeideRichtungen(t *testing.T) {
	pfad := filepath.Join(t.TempDir(), "strecken.json.gz")
	zb := gleise.Kodiere([]gleise.Punkt{{53.6, 11.4}, {53.7, 11.42}, {53.8, 11.45}})
	if err := gleise.Schreibe(pfad, &gleise.Datei{Strecken: []gleise.Strecke{{Von: "Z", Nach: "B", Stufen: []string{zb}}}}); err != nil {
		t.Fatal(err)
	}
	g := &gleisWege{pfad: pfad, suche: 1}
	if w := g.weg("Z", "B"); len(w) != 3 || w[0] != [2]float64{11.4, 53.6} || w[2] != [2]float64{11.45, 53.8} {
		t.Fatalf("Z nach B wie in der Datei: %v", w)
	}
	if w := g.weg("B", "Z"); len(w) != 3 || w[0] != [2]float64{11.45, 53.8} || w[2] != [2]float64{11.4, 53.6} {
		t.Fatalf("B nach Z umgekehrt: %v", w)
	}
	if n := g.netz["B"]; len(n) != 1 || n[0].ziel != "Z" {
		t.Fatalf("Netz für die Suche über durchfahrene Bahnhöfe: %v", g.netz)
	}
	s := &gleisWege{pfad: pfad}
	if s.weg("B", "Z") == nil || len(s.netz) != 0 {
		t.Fatalf("Straßen: Weg ja, Netz nein (%d Einträge)", len(s.netz))
	}
}
