package grenzen

import (
	"fmt"
	"strings"
	"testing"
)

const testLaender = `{"type":"FeatureCollection","features":[
 {"type":"Feature","properties":{"GEN":"Quadratland"},"geometry":{"type":"Polygon","coordinates":[[[0,0],[10,0],[10,10],[0,10],[0,0]],[[4,4],[6,4],[6,6],[4,6],[4,4]]]}},
 {"type":"Feature","properties":{"gen":"Inselland"},"geometry":{"type":"MultiPolygon","coordinates":[[[[20,20],[21,20],[21,21],[20,21],[20,20]]],[[[30,30],[31,30],[31,31],[30,31],[30,30]]]]}},
 {"type":"Feature","properties":{"gen":"Seeland (Bodensee)"},"geometry":{"type":"Polygon","coordinates":[[[40,40],[41,40],[41,41],[40,41],[40,40]]]}}]}`

func TestLand(t *testing.T) {
	g, err := Lies(strings.NewReader(testLaender), []string{"GEN", "gen"})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []struct {
		lat, lon float64
		land     string
	}{{1, 1, "Quadratland"}, {5, 5, ""}, {30.5, 30.5, "Inselland"}, {50, 50, ""}, {40.5, 40.5, "Seeland"}} {
		if l := g.Land(f.lat, f.lon); l != f.land {
			t.Fatalf("%v/%v: %q, erwartet %q", f.lat, f.lon, l, f.land)
		}
	}
	var leer *Grenzen
	if leer.Land(1, 1) != "" {
		t.Fatal("ohne Grenzen leer")
	}
	if _, err := Lies(strings.NewReader(`{"type":"FeatureCollection","features":[]}`), []string{"GEN"}); err == nil {
		t.Fatal("leere Sammlung soll einen Fehler liefern")
	}
}

const testGemeinden = `{"type":"FeatureCollection","features":[
 {"type":"Feature","properties":{"ags":"01001000","gen":"Neustadt"},"geometry":{"type":"Polygon","coordinates":[[[0,0],[1,0],[1,1],[0,1],[0,0]]]}},
 {"type":"Feature","properties":{"ags":"01001000","gen":"Neustadt"},"geometry":{"type":"Polygon","coordinates":[[[1,0],[2,0],[2,1],[1,1],[1,0]]]}},
 {"type":"Feature","properties":{"ags":"02002001","gen":"Neustadt"},"geometry":{"type":"Polygon","coordinates":[[[0,1],[1,1],[1,2],[0,2],[0,1]]]}},
 {"type":"Feature","properties":{"ags":"03003001","gen":"Altdorf"},"geometry":{"type":"Polygon","coordinates":[[[7,7],[8,7],[8,8],[7,8],[7,7]]]}}]}`

const testKreise = `{"type":"FeatureCollection","features":[
 {"type":"Feature","properties":{"ags":"01001","gen":"Kassel","bez":"Landkreis"},"geometry":{"type":"Polygon","coordinates":[[[0,0],[2,0],[2,1],[0,1],[0,0]]]}},
 {"type":"Feature","properties":{"ags":"02002","gen":"Kassel","bez":"Kreisfreie Stadt"},"geometry":{"type":"Polygon","coordinates":[[[0,1],[1,1],[1,2],[0,2],[0,1]]]}}]}`

func TestGebiete(t *testing.T) {
	l, _ := Lies(strings.NewReader(testLaender), []string{"GEN", "gen"})
	gem, err := LiesMit(strings.NewReader(testGemeinden), Felder{Name: []string{"gen"}, Schluessel: []string{"ags"}})
	if err != nil {
		t.Fatal(err)
	}
	kr, err := LiesMit(strings.NewReader(testKreise), Felder{Name: []string{"gen"}, Schluessel: []string{"ags"}, Zusatz: []string{"bez"}})
	if err != nil {
		t.Fatal(err)
	}
	g := NeueGebiete(l, gem, kr, "unbekannt")
	for _, f := range []struct {
		lat, lon float64
		erwartet Gebiet
	}{
		{0.5, 1.5, Gebiet{"Quadratland", "Landkreis Kassel", "Neustadt (Landkreis Kassel)", "01001000"}},
		{1.5, 0.5, Gebiet{"Quadratland", "Kreisfreie Stadt Kassel", "Neustadt (Kreisfreie Stadt Kassel)", "02002001"}},
		{7.5, 7.5, Gebiet{"Quadratland", "Kreis 03003", "Altdorf", "03003001"}}, // Kreis fehlt in der Liste
		{50, 50, Gebiet{"unbekannt", "unbekannt", "unbekannt", ""}},
	} {
		if b := g.Bestimme(f.lat, f.lon); b != f.erwartet {
			t.Fatalf("%v/%v: %+v, erwartet %+v", f.lat, f.lon, b, f.erwartet)
		}
	}
	var leer *Gebiete
	if leer.Bestimme(1, 1) != (Gebiet{}) {
		t.Fatal("ohne Gebiete leer")
	}
	// ohne Gemeinden: nur das Land
	if b := NeueGebiete(l, nil, nil, "?").Bestimme(1, 1); b != (Gebiet{"Quadratland", "?", "?", ""}) {
		t.Fatalf("ohne Gemeinden: %+v", b)
	}
}

// Heißt eine kreisfreie Stadt wie andere Gemeinden, behält sie ihren Namen (#88): „Essen“ und „Essen (Landkreis Vechta)“.
func TestKreisfreieStadtOhneKreis(t *testing.T) {
	flaeche := func(ags, gen, bez string) string {
		return `{"type":"Feature","properties":{"ags":"` + ags + `","gen":"` + gen + `","bez":"` + bez + `"},"geometry":{"type":"Polygon","coordinates":[[[0,0],[1,0],[1,1],[0,1],[0,0]]]}}`
	}
	lies := func(f ...string) *Grenzen {
		g, err := LiesMit(strings.NewReader(`{"type":"FeatureCollection","features":[`+strings.Join(f, ",")+`]}`), Felder{Name: []string{"gen"}, Schluessel: []string{"ags"}, Zusatz: []string{"bez"}})
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	g := NeueGebiete(nil, lies(flaeche("05113000", "Essen", ""), flaeche("03453001", "Essen", ""), flaeche("08111000", "Stuttgart", ""), flaeche("08222001", "Stuttgart", ""),
		flaeche("09999001", "Neustadt", ""), flaeche("09998001", "Neustadt", "")),
		lies(flaeche("05113", "Essen", "Kreisfreie Stadt"), flaeche("03453", "Vechta", "Landkreis"), flaeche("08111", "Stuttgart", "Stadtkreis"), flaeche("08222", "Rhein", "Landkreis"),
			flaeche("09999", "Coburg", "Landkreis"), flaeche("09998", "Hof", "Kreisfreie Stadt")), "unbekannt")
	for ags, w := range map[string]string{"05113000": "Essen", "03453001": "Essen (Landkreis Vechta)", "08111000": "Stuttgart", "08222001": "Stuttgart (Landkreis Rhein)",
		"09999001": "Neustadt (Landkreis Coburg)", "09998001": "Neustadt (Kreisfreie Stadt Hof)"} {
		if n := g.gemeinde[ags]; n != w {
			t.Errorf("%s: %q, erwartet %q", ags, n, w)
		}
	}
}

func TestRasterVieleFlaechen(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"type":"FeatureCollection","features":[`)
	for x := range 100 {
		for y := range 100 {
			if x+y > 0 {
				b.WriteString(",")
			}
			fmt.Fprintf(&b, `{"type":"Feature","properties":{"ags":"%d-%d"},"geometry":{"type":"Polygon","coordinates":[[[%d,%d],[%d,%d],[%d,%d],[%d,%d],[%d,%d]]]}}`,
				x, y, x, y, x+1, y, x+1, y+1, x, y+1, x, y)
		}
	}
	b.WriteString("]}")
	g, err := LiesMit(strings.NewReader(b.String()), Felder{Schluessel: []string{"ags"}})
	if err != nil {
		t.Fatal(err)
	}
	if f := g.Finde(42.5, 17.5); f == nil || f.Schluessel != "17-42" {
		t.Fatalf("Fläche 17-42: %+v", f)
	}
	if n := len(g.raster[[2]int32{g.index(17.5), g.index(42.5)}]); n > 4 {
		t.Fatalf("Rasterzelle prüft %d Flächen, erwartet höchstens 4", n)
	}
}

// Einzelne Gemeinden heißen anders als in den Grenzen: VG250 nennt Frankfurt (Oder) nur „Frankfurt“.
func TestNenneUm(t *testing.T) {
	g := &Gebiete{gemeinde: map[string]string{"12053000": "Frankfurt", "06412000": "Frankfurt am Main"}}
	g.NenneUm(map[string]string{"12053000": "Frankfurt (Oder)", "99999999": "Nirgends"})
	if g.gemeinde["12053000"] != "Frankfurt (Oder)" || g.gemeinde["06412000"] != "Frankfurt am Main" || len(g.gemeinde) != 2 {
		t.Fatalf("%v", g.gemeinde)
	}
}
