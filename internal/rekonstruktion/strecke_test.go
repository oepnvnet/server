package rekonstruktion

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/gleise"
)

func TestStreckennetzWeg(t *testing.T) {
	p := testPlan(t)
	// F5 fährt A → C ohne Halt; F1 hält dazwischen in B (Station von B1)
	n := NeuesStreckennetz(p, []string{"zug", "sbahn"}, 10000, 130)
	a, b, c := p.HaltNach["A"], p.HaltNach["B"], p.HaltNach["C"]
	if w := n.Weg(a, c); !slices.Equal(w, []int32{b}) {
		t.Fatalf("A → C über B erwartet: %v", w)
	}
	if w := n.Weg(c, a); !slices.Equal(w, []int32{b}) {
		t.Fatalf("Rückrichtung: %v", w)
	}
	if w := n.Weg(a, b); w != nil {
		t.Fatalf("A → B hat keinen Bahnhof dazwischen: %v", w)
	}
	if w := NeuesStreckennetz(p, []string{"zug", "sbahn"}, 30000, 130).Weg(a, c); w != nil {
		t.Fatalf("ab 30 km bleibt A → C (22 km) gerade: %v", w)
	}
	if w := NeuesStreckennetz(p, []string{"bus"}, 10000, 130).Weg(a, c); w != nil {
		t.Fatalf("nur Busse: kein Bahnweg: %v", w)
	}
}

func TestDurchfahrtImBahnhof(t *testing.T) {
	a := testAuskunft(t)
	p := a.p
	_, liste, err := a.HaltFahrten(context.Background(), "B", time.Unix(zeit(p, 8, 15), 0), true, verkehrAus(""))
	if err != nil {
		t.Fatal(err)
	}
	var durch []HaltFahrt
	for _, f := range liste {
		if f.Durchfahrt {
			durch = append(durch, f)
		}
	}
	// F5 (RE5) A 8:05 → C 8:20, B liegt in der Mitte: etwa 8:12:30
	if len(durch) != 1 || durch[0].Linie != "RE5" || durch[0].Soll.Unix() != zeit(p, 8, 12)+30 {
		t.Fatalf("Durchfahrt RE5 um 8:12:30 erwartet: %+v", durch)
	}
	// mit Echtzeit für F5 entsteht der Abschnitt A – C; er läuft über B
	z, _ := a.tag(context.Background(), p, DatumAus(time.Unix(zeit(p, 8, 15), 0).In(a.zone)))
	s5, _ := p.Positionen(4)
	t0 := uint32(zeit(p, 8, 0))
	z.Fuege(p, "rt", 4, []uint32{1, 2}, []uint32{t0, t0}, []int64{zeit(p, 0, 0) + int64(p.An[s5]) + 60, zeit(p, 0, 0) + int64(p.An[s5+1]) + 60},
		[]int64{zeit(p, 0, 0) + int64(p.Ab[s5]) + 60, zeit(p, 0, 0) + int64(p.Ab[s5+1]) + 60}, []uint8{0, 0}, []uint8{0, 0})
	k, _ := a.Kartenlage(context.Background(), time.Unix(zeit(p, 8, 16), 0), true, verkehrAus(""))
	_, kanten, _, _ := k.GeoJSON([4]float64{-180, -90, 180, 90}, 100, 0)
	for _, f := range kanten["features"].([]any) {
		pr := f.(map[string]any)["properties"].(map[string]any)
		if pr["u"] == 1 && pr["p"] == nil && len(f.(map[string]any)["geometry"].(map[string]any)["coordinates"].([][]float64)) == 3 {
			return
		}
	}
	t.Fatalf("Abschnitt A – C über B fehlt: %v", kanten["features"])
}

func TestOhneSchleifen(t *testing.T) {
	for _, f := range []struct{ weg, aus []int32 }{
		{[]int32{2, 3, 4, 3, 5}, []int32{2, 3, 5}},
		{[]int32{2, 1, 3}, []int32{3}}, // Start kommt im Weg vor
		{[]int32{2, 9}, []int32{2}},    // Ziel im Weg: der Weg endet dort
		{[]int32{2, 3}, []int32{2, 3}},
	} {
		if w := ohneSchleifen(1, 9, f.weg); !slices.Equal(w, f.aus) {
			t.Fatalf("%v: %v, erwartet %v", f.weg, w, f.aus)
		}
	}
}

func TestGleisStrecken(t *testing.T) {
	a := testAuskunft(t)
	p := a.p
	pfad := t.TempDir() + "/strecken.json.gz"
	a.e.KarteStreckenDatei = pfad
	// Verlauf C → A über einen Bogen nach Osten, zwei Stufen; gespeichert in Richtung C → A
	fein := []gleise.Punkt{{52.2, 13.0}, {52.15, 13.01}, {52.1, 13.02}, {52.05, 13.01}, {52.0, 13.0}}
	grob := []gleise.Punkt{{52.2, 13.0}, {52.1, 13.02}, {52.0, 13.0}}
	if err := gleise.Schreibe(pfad, &gleise.Datei{Strecken: []gleise.Strecke{{Von: "C", Nach: "A", Meter: 22500, Stufen: []string{gleise.Kodiere(fein), gleise.Kodiere(grob)}}}}); err != nil {
		t.Fatal(err)
	}
	g := a.gleisStreckenVon(context.Background(), p)
	ia, ic := p.HaltNach["A"], p.HaltNach["C"]
	v := g.gleisVerlauf(ia, ic, 0)
	if len(v) != 5 || v[0] != [2]float64{13.0, 52.0} || v[4] != [2]float64{13.0, 52.2} {
		t.Fatalf("A → C fein (Länge, Breite): %v", v)
	}
	if v := g.gleisVerlauf(ic, ia, 1); len(v) != 3 || v[0] != [2]float64{13.0, 52.2} {
		t.Fatalf("C → A grob: %v", v)
	}
	if v := g.gleisVerlauf(ia, ic, 9); len(v) != 3 {
		t.Fatalf("Stufe über der gröbsten: gröbste erwartet, %v", v)
	}
	if g.gleisVerlauf(ia, p.HaltNach["D"], 0) != nil {
		t.Fatal("ohne Strecke nil")
	}
	a.e.KarteGleiseAbZoom = []int{12, 9} // anderer Wert als die Vorgabe wäre gleichwertig zu prüfen
	if a.gleisStufe(13) != 0 || a.gleisStufe(10) != 1 || a.gleisStufe(5) != 2 {
		t.Fatal("Stufe je Zoomstufe")
	}
	a.e.KarteGleiseAbZoom = []int{8}
	if a.gleisStufe(10) != 0 || a.gleisStufe(5) != 1 {
		t.Fatal("Stufe je Zoomstufe mit [8]")
	}
}

func TestSetzeTypen(t *testing.T) {
	p := testPlan(t)
	// Linie L6 (Bus 6, Typ 3) und L3 (S3, 109): L3 wird Bus, unbekannte Linie bleibt folgenlos
	n := p.SetzeTypen([]gleise.LinieOhneGleis{{RouteID: "L3", NeuerTyp: 3}, {RouteID: "L6", NeuerTyp: 3}, {RouteID: "X", NeuerTyp: 3}})
	if n != 1 || p.Linien[2].Typ != 3 || p.Linien[5].Typ != 3 {
		t.Fatalf("%d geändert, Typen %d %d", n, p.Linien[2].Typ, p.Linien[5].Typ)
	}
}

func TestGeteilterInhalt(t *testing.T) {
	p := testPlan(t)
	vorher := len(p.HaltIdx)
	p.FuegeFahrten([]Fahrt{{ID: "G1", Linie: 0}, {ID: "G2", Linie: 0}}, []int32{0, 3}, []uint32{1, 2}, []int32{uhr(9, 0), uhr(9, 20)}, []int32{uhr(9, 0), uhr(9, 20)})
	n := int32(len(p.Fahrten))
	a1, e1 := p.Positionen(n - 2)
	a2, e2 := p.Positionen(n - 1)
	if a1 != a2 || e1 != e2 || e1-a1 != 2 || len(p.HaltIdx) != vorher+2 {
		t.Fatalf("zwei Fahrten, eine Folge: %d–%d und %d–%d, %d Positionen neu", a1, e1, a2, e2, len(p.HaltIdx)-vorher)
	}
	p.Straffe()
	if cap(p.HaltIdx) != len(p.HaltIdx) || cap(p.An) != len(p.An) {
		t.Fatal("Straffe kürzt auf die Länge")
	}
	if a, e := p.Positionen(n - 1); a != a2 || e != e2 {
		t.Fatal("Positionen nach Straffe")
	}
}
