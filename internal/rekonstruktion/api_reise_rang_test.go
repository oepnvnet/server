package rekonstruktion

import (
	"testing"
)

// Was an einem von 15 Tagen fuhr, steht nicht vorn, auch wenn es da pünktlich war (#215). Fährt nichts an der Hälfte der Tage, zählt wie
// bisher die Verlässlichkeit.
func TestSeltenesStehtHinten(t *testing.T) {
	fahrt := func(tag, zug string, ist int) ReiseFahrt {
		return ReiseFahrt{Tag: tag, ZugAb: "07:30", Linie: zug, Zug: zug, SollMin: zeiger(30), IstMin: zeiger(ist), Abschnitte: []ReiseAbschnitt{{Linie: zug, Zug: zug}}}
	}
	tage := []string{"01", "02", "03", "04", "05", "06", "07"}
	var oft, einmal, zweimal ReiseAbfahrt
	oft.Ab, einmal.Ab, zweimal.Ab = "07:30", "07:30", "07:30"
	for i, tag := range tage {
		spaet := 30
		if i < 3 {
			spaet = 50
		}
		if i > 1 { // an fünf von sieben Tagen, an einem zu spät
			oft.Fahrten = append(oft.Fahrten, fahrt(tag, "RE5", spaet))
		}
	}
	einmal.Fahrten = []ReiseFahrt{fahrt("01", "S6", 30)}
	zweimal.Fahrten = []ReiseFahrt{fahrt("01", "RB", 30), fahrt("02", "RB", 30)}
	vorn := func(a ...ReiseAbfahrt) string {
		for _, v := range fasseZusammen(a) {
			if v.Rang == 1 {
				return v.Zuege[0]
			}
		}
		return ""
	}
	if v := vorn(oft, einmal, zweimal); v != "RE5" {
		t.Errorf("vorn steht %s", v)
	}
	leer := ReiseAbfahrt{Ab: "07:30"}
	for _, tag := range tage { // an den übrigen Tagen gab es keine Verbindung
		leer.Fahrten = append(leer.Fahrten, ReiseFahrt{Tag: tag})
	}
	if v := vorn(einmal, zweimal, leer); v != "RB" {
		t.Errorf("ohne häufige Verbindung steht vorn %s", v)
	}
}
