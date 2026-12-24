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
	x := baueStationsnamen(p, gemeinde)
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
	if n, ids := a.StationenZu("Marienplatz (Stuttgart)"); n != "Marienplatz" || !slices.Equal(ids, []string{"1"}) {
		t.Fatalf("StationenZu: %s %v", n, ids)
	}
	if n, ids := a.StationenZu("Göttingen"); n != "Göttingen" || ids != nil {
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
		tafel, err := a.Bahntafel(context.Background(), name, time.Unix(zeit(p, 8, 0), 0), "an", "ist", nil)
		if err != nil || len(tafel.Zeilen) != w {
			t.Errorf("Tafel %s: %v %+v, erwartet %d Ankünfte", name, err, tafel, w)
		}
	}
}
