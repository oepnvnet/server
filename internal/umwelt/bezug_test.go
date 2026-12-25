package umwelt

import "testing"

// Eine Gemeinde wechselt die Station nicht, nur weil ihre Mitte ein Stück gewandert ist, wohl aber, wenn eine andere deutlich
// näher liegt, die bisherige nicht mehr meldet oder zu weit weg ist.
func TestZuordnungBleibt(t *testing.T) {
	// ein Hundertstel Grad Breite sind rund 1,1 km; die Mitte liegt zwischen A (6,1 km) und B (5,0 km)
	mitte := []Punkt{{"06611000", 51.055, 9.5}}
	a, b, nah := Punkt{"A", 51.0, 9.5}, Punkt{"B", 51.1, 9.5}, Punkt{"C", 51.06, 9.5}
	for _, f := range []struct {
		name    string
		orte    []Punkt
		umkreis float64
		bisher  string
		ort     string
	}{
		{"ohne bisherige Station die nächste", []Punkt{a, b}, 20000, "", "B"},
		{"etwas weiter weg bleibt", []Punkt{a, b}, 20000, "A", "A"},
		{"deutlich nähere Station", []Punkt{a, b, nah}, 20000, "A", "C"},
		{"bisherige meldet nicht mehr", []Punkt{b}, 20000, "A", "B"},
		{"bisherige außerhalb des Umkreises", []Punkt{a, b}, 5500, "A", "B"},
	} {
		if z := Zuordnung(mitte, f.orte, f.umkreis, map[string]string{"06611000": f.bisher})["06611000"]; z.Ort != f.ort {
			t.Errorf("%s: %s, erwartet %s", f.name, z.Ort, f.ort)
		}
	}
}
