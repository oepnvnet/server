package umwelt

import "testing"

// Orte mit bekanntem Gebiet, dazu Fehmarn (die Umrisse sind an der Küste vereinfacht) und ein Ort im Ausland.
func TestImPollengebiet(t *testing.T) {
	g, err := Pollengebiete()
	if err != nil {
		t.Fatal(err)
	}
	if len(g) != 27 {
		t.Fatalf("%d Gebiete, der DWD nennt 27", len(g))
	}
	for _, x := range g {
		if k, d, ok := ImPollengebiet(g, x.Lat, x.Lon, 0); !ok || d != 0 || k != x.Kennung {
			t.Errorf("Ort des Gebiets %s liegt in %s (%.0f m)", x.Kennung, k, d)
		}
	}
	for _, f := range []struct {
		name     string
		lat, lon float64
		gebiet   string
	}{
		{"Berlin", 52.52, 13.405, "50"},
		{"Schwerin", 53.63, 11.41, "20"},
		{"Köln", 50.94, 6.96, "41"},
		{"Saarbrücken", 49.234, 6.997, "103"},
		{"Freiburg", 47.996, 7.85, "111"},
		{"Würzburg", 49.79, 9.94, "124"},
		{"Frankfurt am Main", 50.11, 8.68, "92"},
		{"Westerland", 54.908, 8.307, "11"},
	} {
		if k, d, ok := ImPollengebiet(g, f.lat, f.lon, 5000); !ok || k != f.gebiet {
			t.Errorf("%s: Gebiet %s (%.0f m, %v), erwartet %s", f.name, k, d, ok, f.gebiet)
		}
	}
	if k, d, ok := ImPollengebiet(g, 48.8566, 2.3522, 5000); ok {
		t.Errorf("Paris liegt in Gebiet %s (%.0f m)", k, d)
	}
}
