package umwelt

import (
	"strings"
	"testing"
	"time"
)

func TestHandEreignisse(t *testing.T) {
	berlin, _ := time.LoadLocation("Europe/Berlin")
	tab, err := leseCSV("streiks", strings.NewReader("# Bemerkung\nbeginn,ende,gebiet,betreiber,verkehr,name,quelle,vollstaendig\n"+
		"2026-11-03 02:00,2026-11-04,\"05,06\",ver.di,nahverkehr,Warnstreik,https://beispiel.test/a,ja\n"), Handtabellen["streiks"])
	if err != nil {
		t.Fatal(err)
	}
	e, err := HandEreignisse(tab, berlin)
	if err != nil {
		t.Fatal(err)
	}
	if len(e) != 2 || e[0].Gebiet != "05" || e[1].Gebiet != "06" || e[0].Art != "streik" || e[0].Quelle != "hand_streiks" {
		t.Fatalf("Ereignisse: %+v", e)
	}
	// Beginn 02:00 Ortszeit (01:00 UTC), Ende: Ende des 4.11. (5.11. 00:00 Ortszeit)
	if !e[0].Beginn.Equal(time.Date(2026, 11, 3, 1, 0, 0, 0, time.UTC)) || !e[0].Ende.Equal(time.Date(2026, 11, 4, 23, 0, 0, 0, time.UTC)) {
		t.Fatalf("Zeitraum %s bis %s", e[0].Beginn.UTC(), e[0].Ende.UTC())
	}
	if e[0].Daten["betreiber"] != "ver.di" || e[0].Link != "https://beispiel.test/a" {
		t.Fatalf("Angaben: %v %s", e[0].Daten, e[0].Link)
	}
	for _, kaputt := range []string{
		"2026-11-03,2026-11-04,05,x,bahn,ohne Quelle,,ja\n",
		"2026-11-03,2026-11-02,05,x,bahn,Ende vor Beginn,https://x.test,ja\n",
		"2026-11-03,2026-11-04,Bayern,x,bahn,Land als Name,https://x.test,ja\n",
	} {
		tab, err := leseCSV("streiks", strings.NewReader("beginn,ende,gebiet,betreiber,verkehr,name,quelle,vollstaendig\n"+kaputt), Handtabellen["streiks"])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := HandEreignisse(tab, berlin); err == nil {
			t.Errorf("kein Fehler für %q", kaputt)
		}
	}
	// die eingebauten Tabellen lassen sich lesen
	for name, pflicht := range Handtabellen {
		tab, err := LeseTabelle("", name, pflicht...)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := HandEreignisse(tab, berlin); err != nil {
			t.Fatal(err)
		}
	}
	if s, err := Stadien(); err != nil || !s["FC Bayern München"].MitOrt || s["FC Bayern München"].Name != "Allianz-Arena" {
		t.Fatalf("Stadien: %v %v", err, s["FC Bayern München"])
	}
}

func TestKreiszahlen(t *testing.T) {
	z, err := Kreiszahlen("")
	if err != nil {
		t.Fatal(err)
	}
	je, werte := map[string]map[string]bool{}, map[string]float64{}
	for _, k := range z {
		if je[k.Merkmal] == nil {
			je[k.Merkmal] = map[string]bool{}
		}
		je[k.Merkmal][k.Kreis] = true
		werte[k.Merkmal+"|"+k.Kreis] = k.Wert
	}
	// jedes Merkmal für alle 400 Kreise
	if len(je) != 6 {
		t.Fatalf("%d Merkmale", len(je))
	}
	for m, kreise := range je {
		if len(kreise) != 400 {
			t.Errorf("%s: %d Kreise", m, len(kreise))
		}
	}
	// Berlin hat die geringste Pkw-Dichte, Wolfsburg die höchste
	if werte["pkw_je_1000|11000"] != 339 || werte["pkw_je_1000|03103"] != 940 {
		t.Fatalf("Pkw-Dichte: Berlin %v, Wolfsburg %v", werte["pkw_je_1000|11000"], werte["pkw_je_1000|03103"])
	}
}

func TestGemeindezahlen(t *testing.T) {
	z, err := Gemeindezahlen("")
	if err != nil {
		t.Fatal(err)
	}
	werte := map[string]float64{}
	for _, g := range z {
		werte[g.Merkmal+"|"+g.AGS] = g.Wert
	}
	// zwei Merkmale für alle rund 10.900 Gemeinden, auch die ohne Ampel
	if len(werte) != len(z) || len(z) < 21000 {
		t.Fatalf("%d Zeilen, %d verschieden", len(z), len(werte))
	}
	// Berlin zählt selbst über 2.000 Ampelanlagen
	if b := werte["ampeln|11000000"]; b < 2000 || b > 2800 {
		t.Errorf("Berlin: %v Ampeln", b)
	}
	// ein eigener Ordner ohne die Tabelle hält den Umweltlauf nicht auf
	if z, err := Gemeindezahlen(t.TempDir()); err != nil || len(z) != 0 {
		t.Errorf("Ordner ohne Tabelle: %d Zeilen, %v", len(z), err)
	}
}

func TestNaechster(t *testing.T) {
	orte := []Punkt{{"kassel", 51.297, 9.444}, {"goettingen", 51.500, 9.951}}
	n := Naechster([]Punkt{{"06611000", 51.3127, 9.4797}, {"03159016", 51.5413, 9.9158}, {"09162000", 48.137, 11.575}}, orte, 30000)
	if n["06611000"].Ort != "kassel" || n["03159016"].Ort != "goettingen" || n["06611000"].Abstand > 5000 {
		t.Fatalf("Zuordnung: %v", n)
	}
	if _, ok := n["09162000"]; ok {
		t.Fatal("München hat keinen Ort im Umkreis von 30 km")
	}
}
