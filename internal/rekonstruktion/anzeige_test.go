package rekonstruktion

import (
	"context"
	"testing"
	"time"
)

// Ziele aus dem Fahrplan, wie sie am 24.12.2026 auf den Tafeln standen.
func TestLesbaresZiel(t *testing.T) {
	for _, f := range [][3]string{
		{"MG Hbf /Europaplatz", "Mönchengladbach", "Mönchengladbach Hbf/Europaplatz"},
		{"Lüd., Bahnhof", "Lüdenscheid", "Lüdenscheid Bahnhof"},
		{"D-Flughafen Terminal S U", "Düsseldorf", "Düsseldorf Flughafen Terminal"},
		{"Hauptbahnhof", "Stuttgart", "Stuttgart Hauptbahnhof"},
		{"Hauptbahnhof/ZOB", "Kassel", "Kassel Hauptbahnhof/ZOB"},
		{"All. d. Kosmonauten/Rhinstr. (Berlin) [Pos 5-6]", "Berlin", "All. d. Kosmonauten/Rhinstr. (Berlin)"},
		{"Bahnhof", "Hagen (Kreisfreie Stadt Hagen)", "Hagen Bahnhof"},
		// was schon verständlich ist, bleibt
		{"Köln Hbf", "Köln", "Köln Hbf"},
		{"Frankfurt (Main) Hauptbahnhof", "Frankfurt am Main", "Frankfurt (Main) Hauptbahnhof"},
		{"Hann. Münden Bahnhof", "Hann. Münden", "Hann. Münden Bahnhof"},
		{"Bf. Dammtor", "Hamburg", "Bf. Dammtor"},
		{"S+U Berlin Hauptbahnhof", "Berlin", "S+U Berlin Hauptbahnhof"},
		{"K Bahnhof", "Karlsruhe", "K Bahnhof"}, // K ist hier nicht Köln
		{"Hauptbahnhof", "", "Hauptbahnhof"},    // Gemeinde noch unbekannt
	} {
		if z := lesbaresZiel(f[0], f[1]); z != f[2] {
			t.Errorf("%q in %q: %q, erwartet %q", f[0], f[1], z, f[2])
		}
	}
}

// Die Tafel nennt den Zug mit seiner Nummer und das Ziel mit der Stadt; linie, nummer und richtung bleiben wie im Fahrplan.
func TestTafelNenntZugUndZiel(t *testing.T) {
	a := testAuskunft(t)
	p := a.p
	p.Linien[0].Name, p.Fahrten[0].Nummer = "ICE 19", "556"
	p.Halte[p.HaltNach["C"]].Name = "Hauptbahnhof"
	a.MitGemeinden(func(lat, lon float64) string { return "Kassel" })
	tafel, err := a.Bahntafel(context.Background(), "Anfang", time.Unix(zeit(p, 7, 55), 0), time.Time{}, "ab", "", nil)
	if err != nil || len(tafel.Zeilen) == 0 {
		t.Fatalf("%+v %v", tafel, err)
	}
	if z := tafel.Zeilen[0]; z.Zug != "ICE 556" || z.Linie != "ICE 19" || z.Nummer != "556" || z.Richtung != "Hauptbahnhof" || z.ZielName != "Kassel Hauptbahnhof" {
		t.Errorf("%+v", z)
	}
	if z := tafel.Zeilen[1]; z.Zug != "RE5" {
		t.Errorf("im Nahverkehr heißt der Zug wie die Linie: %+v", z)
	}
}
