package rekonstruktion

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

// Gleichnamige Halte verschiedener Städte tragen in den Fakten ihre Stadt (#69). Der Name bleibt, wo er die Stadt schon
// nennt oder nur einmal vorkommt, und ein Ort über einer Gemeindegrenze bleibt ein Ort.
func TestStationsnamen(t *testing.T) {
	p := &Fahrplan{}
	halt := func(name string, lat, lon float64) {
		p.Halte = append(p.Halte, Halt{ID: fmt.Sprint(len(p.Halte)), Name: name, Lat: lat, Lon: lon, Station: -1})
		p.HaltIdx = append(p.HaltIdx, int32(len(p.Halte)-1))
	}
	halt("Marienplatz", 48.137, 11.575)
	halt("Marienplatz", 48.764, 9.168)
	halt("Köln Hbf", 50.943, 6.958)
	halt("Köln Hbf", 50.878, 6.876) // Ersatzhalt in Hürth
	halt("Bergstraße", 48.9998, 10) // 45 m auseinander, dazwischen die Gemeindegrenze bei 49 Grad
	halt("Bergstraße", 49.0002, 10)
	halt("Bergstraße", 49.0003, 10)
	halt("Göttingen", 51.536, 9.926)
	halt("Rathaus", 50.33, 11.9)
	halt("Rathaus", 53.55, 9.99)
	halt("Frankfurt (Main) Süd", 50.099, 8.686)
	halt("Frankfurt (Main) Süd", 0, 0) // falsche Koordinate
	gemeinde := func(lat, lon float64) string {
		switch {
		case lat == 0:
			return "unbekannt"
		case lat > 53:
			return "Hamburg"
		case lat > 50.9:
			return "Köln"
		case lat > 50.8:
			return "Hürth"
		case lat > 50.2:
			return "Hof (Kreisfreie Stadt Hof)"
		case lat > 50:
			return "Frankfurt am Main"
		case lat > 49:
			return "Nordheim"
		case lat > 48.9:
			return "Südheim"
		case lon > 11:
			return "München"
		}
		return "Stuttgart"
	}
	x := baueStationsnamen(p, gemeinde, 400)
	var namen []string
	for s := range p.Halte {
		namen = append(namen, x.von(p, int32(s)))
	}
	erwartet := []string{"Marienplatz (München)", "Marienplatz (Stuttgart)", "Köln Hbf", "Köln Hbf (Hürth)", "Bergstraße", "Bergstraße", "Bergstraße",
		"Göttingen", "Rathaus (Hof, Kreisfreie Stadt Hof)", "Rathaus (Hamburg)", "Frankfurt (Main) Süd", "Frankfurt (Main) Süd"}
	if !slices.Equal(namen, erwartet) {
		t.Fatalf("Namen\n%q, erwartet\n%q", namen, erwartet)
	}
	a := &Auskunft{}
	if n := a.NamenZu("Marienplatz"); !slices.Equal(n, []string{"Marienplatz"}) {
		t.Fatalf("ohne Gemeinden: %v", n)
	}
	a.stationen.Store(x)
	for name, w := range map[string]string{
		"Marienplatz":           "Marienplatz|Marienplatz (München)|Marienplatz (Stuttgart)", // alter Link: alle Städte
		"Marienplatz (München)": "Marienplatz (München)",
		"Köln Hbf":              "Köln Hbf", // ohne den Ersatzhalt in Hürth
		"Göttingen":             "Göttingen",
	} {
		if n := strings.Join(a.NamenZu(name), "|"); n != w {
			t.Errorf("NamenZu(%s) = %s, erwartet %s", name, n, w)
		}
	}
	if n, ids := a.StationenZu("Marienplatz (Stuttgart)"); !slices.Equal(n, []string{"Marienplatz"}) || !slices.Equal(ids, []string{"1"}) {
		t.Fatalf("StationenZu: %s %v", n, ids)
	}
	if n, ids := a.StationenZu("Göttingen"); !slices.Equal(n, []string{"Göttingen"}) || ids != nil {
		t.Fatalf("StationenZu ohne Stadt: %s %v", n, ids)
	}
	p.Fahrten = nil
	for name, w := range map[string]string{"Marienplatz (München)": "[0]", "Marienplatz": "[0 1]", "Göttingen": "[7]", "Köln Hbf": "[2]", "Gibtsnicht": "[]"} {
		if s := a.stationenMitNamen(p, name); fmt.Sprint(s) != w {
			t.Errorf("Stationen zu %s: %v, erwartet %s", name, s, w)
		}
	}
	// neuer Fahrplan, dessen Namen noch fehlen: der Zusatz der Stadt schadet nicht
	if s := a.stationenMitNamen(&Fahrplan{Halte: p.Halte}, "Marienplatz (München)"); fmt.Sprint(s) != "[0 1]" {
		t.Errorf("neuer Fahrplan: %v", s)
	}
}

// Die Fakten tragen den Namen mit Stadt, die Tafel nimmt ihn an und zeigt nur diese Station.
func TestFaktenUndTafelMitStadt(t *testing.T) {
	a := testAuskunft(t)
	p := a.p
	p.Halte[4].Name = "Christusplatz" // D und C heißen gleich, 11 km auseinander
	a.MitGemeinden(func(lat, lon float64) string {
		if lat > 52.25 {
			return "Dorf"
		}
		return "Stadt"
	})
	p.indexeOhneSortieren()
	ziel := &faktenSpeicher{stand: map[Datum][2]int64{}}
	e := einstellungen.Vorgaben().Editor
	e.AbTag = testTag.String()
	fs := NeuerFaktenschreiber(a, ziel, e, nil, nil)
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 12, 0)+86400, 0) }
	if err := fs.Runde(context.Background()); err != nil {
		t.Fatal(err)
	}
	je := map[string]bool{}
	for _, z := range ziel.zeilen {
		je[z[18].(string)+" "+z[19].(string)] = true
	}
	if !je["C Christusplatz (Stadt)"] || !je["D Christusplatz (Dorf)"] || !je["A Anfang"] || je["C Christusplatz"] {
		t.Fatalf("Stationen in den Fakten: %v", je)
	}
	for name, w := range map[string]int{"Christusplatz (Dorf)": 4, "Christusplatz (Stadt)": 2, "Christusplatz": 6} {
		tafel, err := a.Bahntafel(context.Background(), name, time.Unix(zeit(p, 8, 0), 0), time.Time{}, "an", "ist", nil)
		if err != nil || len(tafel.Zeilen) != w {
			t.Errorf("Tafel %s: %v %+v, erwartet %d Ankünfte", name, err, tafel, w)
		}
	}
}

// Halte eines großen Bahnhofs, die der Fahrplan einzeln führt, gehören zum Bahnhof (Prüfung vom 24.12.2026): der Köln Hbf
// ohne Stadtbahn, Frankfurt (Main) Hauptbahnhof ohne S-Bahn.
func TestNebenhalte(t *testing.T) {
	p := &Fahrplan{Linien: []Linie{{Name: "RE1", Typ: 106}, {Name: "18", Typ: 0}, {Name: "S8", Typ: 109}}}
	halt := func(name string, meter float64, linie int32) {
		p.Halte = append(p.Halte, Halt{ID: name, Name: name, Lat: 50.943 + meter/meterJeGrad, Lon: 6.959, Station: -1})
		h := int32(len(p.Halte) - 1)
		p.FuegeFahrt(Fahrt{ID: name, Linie: linie}, []int32{h, h}, []uint32{1, 2}, []int32{0, 60}, []int32{0, 60})
	}
	const zug, bahn, sbahn = 0, 1, 2
	halt("Köln Hbf", 0, zug)
	halt("Köln Dom/Hbf", -190, bahn)
	halt("HBF/Kirchenallee", 150, bahn)                // ohne die Stadt
	halt("Köln Hbf (tief)", 60, sbahn)                 // Tiefbahnhof
	halt("Köln Hansaring", 300, sbahn)                 // kein Bahnhof im Namen
	halt("Köln Eifelwall Bahnhof", 350, bahn)          // anderer Bahnhof der Stadt
	halt("Köln Messe/Deutz Hbf", 900, bahn)            // zu weit
	halt("Neustadt Bahnhof", 20000, zug)               // kleiner Bahnhof mit Busbahnhof
	halt("Neustadt Bahnhof/ZOB", 20120, bahn)          //
	halt("Neustadt Bahnhofstraße", 20100, bahn)        //
	halt("Neustadt Altstadt Bahnhof", 20900, zug)      // eigener Bahnhof der Stadt, zu weit weg
	halt("Neustadt Bahnhof/ZOB (Steig A)", 20490, zug) // zu weit vom Bahnhof, aber nahe an seinem Nebenhalt
	p.FuegeFahrt(Fahrt{ID: "RE1", Linie: zug}, []int32{7, 8}, []uint32{1, 2}, []int32{0, 60}, []int32{0, 60})
	p.FuegeFahrt(Fahrt{ID: "RE1 b", Linie: zug}, []int32{7, 7, 7}, []uint32{1, 2, 3}, []int32{0, 60, 90}, []int32{0, 60, 90})
	p.FuegeFahrt(Fahrt{ID: "RE1 c", Linie: zug}, []int32{8, 8}, []uint32{1, 2}, []int32{0, 60}, []int32{0, 60})
	gemeinde := func(lat, _ float64) string {
		if lat > 51 {
			return "Neustadt (Landkreis Coburg)"
		}
		return "Köln"
	}
	namen := func(x *stationsnamen) string {
		var n []string
		for s := range p.Halte {
			n = append(n, x.von(p, int32(s)))
		}
		return strings.Join(n, "|")
	}
	x := baueStationsnamen(p, gemeinde, 400)
	w := "Köln Hbf|Köln Hbf|Köln Hbf|Köln Hbf|Köln Hansaring|Köln Eifelwall Bahnhof|Köln Messe/Deutz Hbf|Neustadt Bahnhof|Neustadt Bahnhof|Neustadt Bahnhofstraße|Neustadt Altstadt Bahnhof|Neustadt Bahnhof"
	if n := namen(x); n != w {
		t.Fatalf("Namen\n%s, erwartet\n%s", n, w)
	}
	a := &Auskunft{}
	a.stationen.Store(x)
	if s := a.stationenMitNamen(p, "Köln Hbf"); fmt.Sprint(s) != "[0 1 2 3]" {
		t.Fatalf("Tafel des Köln Hbf: Stationen %v", s)
	}
	if s := a.stationenMitNamen(p, "Köln Dom/Hbf"); fmt.Sprint(s) != "[1]" { // wer den Nebenhalt nennt, bekommt nur ihn
		t.Fatalf("Tafel von Köln Dom/Hbf: Stationen %v", s)
	}
	if n := a.NamenZu("Köln Dom/Hbf"); !slices.Equal(n, []string{"Köln Dom/Hbf", "Köln Hbf"}) {
		t.Fatalf("Köln Dom/Hbf steht in den Fakten unter %v", n)
	}
	if n, ids := a.StationenZu("Köln Hbf"); len(n) != 4 || len(ids) != 4 {
		t.Fatalf("Köln Hbf im Fahrplan: %v %v", n, ids)
	}
	if n := namen(baueStationsnamen(p, gemeinde, 0)); strings.Count(n, "Köln Dom/Hbf") != 1 { // aus
		t.Fatalf("ohne Umkreis: %s", n)
	}
	if n := namen(baueStationsnamen(p, gemeinde, 100)); !strings.HasPrefix(n, "Köln Hbf|Köln Dom/Hbf|HBF/Kirchenallee|Köln Hbf|") { // anderer Wert als die Vorgabe
		t.Fatalf("Umkreis 100 m: %s", n)
	}
}

// Bahnhöfe unter Namen anderer Quellen der Bahn, etwa der Aufzüge (#87): dieselben Wörter in anderer Schreibweise finden den
// Bahnhof, Zusätze in Klammern dürfen fehlen, solange nur eine Stadt passt.
func TestBahnhofNachWoertern(t *testing.T) {
	p := &Fahrplan{Linien: []Linie{{Name: "RE1", Typ: 106}, {Name: "18", Typ: 3}}}
	halt := func(name string, lat float64, linie int32) {
		p.Halte = append(p.Halte, Halt{ID: name, Name: name, Lat: lat, Lon: 9, Station: -1})
		h := int32(len(p.Halte) - 1)
		p.FuegeFahrt(Fahrt{ID: name, Linie: linie}, []int32{h, h}, []uint32{1, 2}, []int32{0, 60}, []int32{0, 60})
	}
	halt("Mainz, Hauptbahnhof", 50, 0)
	halt("S+U Berlin Hauptbahnhof", 52, 0)
	halt("Kassel Bahnhof Wilhelmshöhe", 51, 0)
	halt("Hauptbahnhof", 48, 0) // Stuttgart
	halt("Münster, Hauptbahnhof", 53, 0)
	halt("Neustadt (Weinstr), Hbf", 49, 0)
	halt("Neustadt (Holst), Hbf", 54, 0)
	halt("Beispieldorf Rathaus", 47, 1) // nur Busse
	p.Indexe(make([]uint64, len(p.Fahrten)))
	a := &Auskunft{}
	a.stationen.Store(baueStationsnamen(p, func(lat, _ float64) string {
		return map[float64]string{50: "Mainz", 52: "Berlin", 51: "Kassel", 48: "Stuttgart", 53: "Münster (Kreisfreie Stadt Münster)", 49: "Neustadt an der Weinstraße", 54: "Neustadt in Holstein", 47: "Beispieldorf"}[lat]
	}, 400))
	for name, w := range map[string]string{
		"Mainz Hbf": "Mainz, Hauptbahnhof", "Berlin Hauptbahnhof": "S+U Berlin Hauptbahnhof", "Kassel-Wilhelmshöhe": "Kassel Bahnhof Wilhelmshöhe",
		"Stuttgart Hbf": "Hauptbahnhof", "Münster (Westf) Hbf": "Münster, Hauptbahnhof", "Neustadt (Weinstr) Hbf": "Neustadt (Weinstr), Hbf",
		"Neustadt Hbf": "", "Neustadt (Aisch) Hbf": "", "Rathaus Beispieldorf": "", "Bahnhof": "", "Mainz, Hauptbahnhof": "",
	} {
		erwartet := []string{name}
		if w != "" {
			erwartet = append(erwartet, w)
		}
		if n := a.NamenZu(name); !slices.Equal(n, erwartet) {
			t.Errorf("NamenZu(%s) = %v, erwartet %v", name, n, erwartet)
		}
		if s := a.stationenMitNamen(p, name); w != "" && (len(s) != 1 || p.Halte[s[0]].Name != w) {
			t.Errorf("Tafel für %s: Stationen %v, erwartet %s", name, s, w)
		}
	}
}

// Ein Name mit Stadt, den ein Halt im Fahrplan schon trägt, fällt nicht mit ihm zusammen (Prüfung vom 24.12.2026, Befund 14);
// liegt der Halt in derselben Stadt, stehen beide unter dem Namen, wie zwei gleichnamige Halte einer Stadt.
func TestStationsnamenOhneZusammenfall(t *testing.T) {
	p := &Fahrplan{}
	for i, h := range []struct {
		name string
		lat  float64
	}{{"Markt", 50}, {"Markt", 51}, {"Markt (A)", 52}, {"Markt (B)", 51.1}} {
		p.Halte = append(p.Halte, Halt{ID: fmt.Sprint(i), Name: h.name, Lat: h.lat, Lon: 10, Station: -1})
		p.HaltIdx = append(p.HaltIdx, int32(i))
	}
	x := baueStationsnamen(p, func(lat, _ float64) string { return map[int]string{50: "A", 51: "B", 52: "C"}[int(lat)] }, 0)
	var namen []string
	for s := range p.Halte {
		namen = append(namen, x.von(p, int32(s)))
	}
	if !slices.Equal(namen, []string{"Markt (A, 2)", "Markt (B)", "Markt (A)", "Markt (B)"}) || !slices.Equal(x.zu["Markt (B)"], []int32{1, 3}) || x.zu["Markt (A)"] != nil {
		t.Fatalf("%q, %v", namen, x.zu)
	}
}

// Auch zwei ergänzte Namen fallen nicht zusammen: Die Gemeinden heißen „A“ und „A, 2“, und „Markt (A)“ gibt es schon (zweite
// Prüfung vom 24.12.2026, Rest von Befund 14).
func TestStationsnamenErgaenzteVerschieden(t *testing.T) {
	p := &Fahrplan{}
	for i, h := range []struct {
		name string
		lat  float64
	}{{"Markt", 50}, {"Markt", 51}, {"Markt (A)", 52}} {
		p.Halte = append(p.Halte, Halt{ID: fmt.Sprint(i), Name: h.name, Lat: h.lat, Lon: 10, Station: -1})
		p.HaltIdx = append(p.HaltIdx, int32(i))
	}
	x := baueStationsnamen(p, func(lat, _ float64) string { return map[int]string{50: "A", 51: "A, 2", 52: "C"}[int(lat)] }, 0)
	je := map[string]int32{}
	for s := range p.Halte {
		je[x.von(p, int32(s))]++
	}
	if len(je) != 3 || len(x.zu[x.von(p, 0)]) != 1 || len(x.zu[x.von(p, 1)]) != 1 {
		t.Fatalf("Namen %v, zurück %v", je, x.zu)
	}
}
