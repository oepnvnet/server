package rekonstruktion

import (
	"slices"
	"testing"

	"github.com/oepnvnet/server/internal/einstellungen"
)

// Namen der Unternehmen aus agency_name (#90): Zählnummern und Unterstriche fallen weg, bekannte Kennungen werden zum
// Unternehmen, Platzhalter bleiben als „unbekannt (…)“ unterscheidbar und fehlen auf Karte und Tafel.
func TestBetreiberNamen(t *testing.T) {
	r, err := neueBetreiberRegeln(einstellungen.Vorgaben().Editor)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []struct{ agency, name, anzeige string }{
		{"AKMasten", "Autokraft Kiel GmbH", "Autokraft Kiel GmbH"},
		{"ODEG Ostdeutsche Eisenbahn GmbH", "Ostdeutsche Eisenbahn GmbH", "Ostdeutsche Eisenbahn GmbH"},
		{"vlexx1", "vlexx", "vlexx"},
		{"DB Regio Bus Mitte GmbH1", "DB Regio Bus Mitte GmbH", "DB Regio Bus Mitte GmbH"},
		{"RVM Kreis Coesfeld 33", "RVM Kreis Coesfeld", "RVM Kreis Coesfeld"},
		{"VKP_Hamburg", "VKP Hamburg", "VKP Hamburg"},
		{"BOGESTRA Stadtbahn, Linie U35", "BOGESTRA Stadtbahn, Linie U35", "BOGESTRA Stadtbahn, Linie U35"},
		{"Stadtwerke Passau", "Stadtwerke Passau", "Stadtwerke Passau"},
		{"ExpressBus München", "ExpressBus München", "ExpressBus München"},
		{"Privatunternehmer-Bus (VVS)", "Privatunternehmer-Bus (VVS)", "Privatunternehmer-Bus (VVS)"},
		{"Bus8", "unbekannt (Bus8)", ""},
		{"Bus6", "unbekannt (Bus6)", ""}, // nicht mit Bus8 zusammengefasst: Linie 5 gibt es in beiden
		{"nph-Linienbündel 02", "unbekannt (nph-Linienbündel 02)", ""},
		{"Fahrplan 2022 AST/Rufbus", "unbekannt (Fahrplan 2022 AST/Rufbus)", ""},
		{"Euskirchen", "unbekannt (Euskirchen)", ""},
		{"Stadtverkehr Euskirchen", "Stadtverkehr Euskirchen", "Stadtverkehr Euskirchen"},
		{"", "", ""},
	} {
		if n := r.name(f.agency); n != f.name || betreiberAnzeige(n) != f.anzeige {
			t.Errorf("%q: %q (Anzeige %q), erwartet %q (%q)", f.agency, n, betreiberAnzeige(n), f.name, f.anzeige)
		}
		if n := r.name(f.agency); r.name(n) != n && f.anzeige != "" {
			t.Errorf("%q: zweimal angewandt %q", f.agency, r.name(n))
		}
	}
}

// Eine Fahrt, die der Fahrplan unter zwei Unternehmen nennt, zählt je Tag einmal (#78): Es bleibt die mit bekanntem
// Unternehmen, mit der Echtzeit der anderen, wenn sie selbst keine hat. Fährt an einem Tag nur eine der beiden, bleibt
// sie. Gleiche Fahrten desselben Unternehmens und Fahrten zu anderen Zeiten oder Orten bleiben alle.
func TestDoppelteFahrten(t *testing.T) {
	p := testPlan(t)
	p.Halte = append(p.Halte, Halt{ID: "A2", Name: "Anfang ZOB", Lat: 52.001, Lon: 13.0, Station: -1}) // 111 m neben A
	aZOB := int32(len(p.Halte) - 1)
	n := int32(len(p.Linien))
	p.Linien[0].Betreiber = "Bahn GmbH"
	p.Linien = append(p.Linien, Linie{ID: "D1", Name: "RE1", Typ: 2, Betreiber: "Bus8"}, Linie{ID: "D2", Name: "RE1", Typ: 2, Betreiber: "Bahn GmbH"})
	p.Kalender = append(p.Kalender, Kalender{ID: "nur gestern", Tage: 0x7f, Von: testTag - 1, Bis: testTag - 1})
	fahrt := func(id string, linie, kalender, erster int32, ab int32) {
		z := []int32{ab, uhr(8, 10), uhr(8, 30)}
		p.FuegeFahrt(Fahrt{ID: id, Linie: linie, Kalender: kalender}, []int32{erster, 1, 3}, []uint32{1, 2, 3}, z, z)
	}
	fahrt("gleich", n, 0, aZOB, uhr(8, 0)) // wie F1, anderes Unternehmen
	fahrt("zweiter Wagen", n+1, 0, 0, uhr(8, 0))
	fahrt("früher", n, 0, aZOB, uhr(7, 59))
	fahrt("anderswo", n, 0, 6, uhr(8, 0))
	fahrt("gestern A", n, 1, aZOB, uhr(8, 0))
	hashes := make([]uint64, len(p.Fahrten))
	nr := map[string]int32{}
	for i := range hashes {
		hashes[i], nr[p.Fahrten[i].ID] = uint64(1000+i), int32(i)
	}
	p.Indexe(hashes)
	r, _ := neueBetreiberRegeln(einstellungen.Vorgaben().Editor)
	p.benenneBetreiber(r)

	fehlt := func(d Datum) (weg []string) {
		for i := range p.Fahrten {
			if p.Kalender[p.Fahrten[i].Kalender].Aktiv(d) && !slices.Contains(p.Aktiv(d), int32(i)) {
				weg = append(weg, p.Fahrten[i].ID)
			}
			if p.aktivBits(d).hat(int32(i)) != slices.Contains(p.Aktiv(d), int32(i)) {
				t.Fatalf("Bitliste und Aktiv weichen bei %s ab", p.Fahrten[i].ID)
			}
		}
		return weg
	}
	if w := fehlt(testTag); len(w) > 0 {
		t.Fatalf("ohne Suche fehlen %v", w)
	}
	p.sucheDoppelte(100) // A und A2 liegen 111 m auseinander
	p.indexeOhneSortieren()
	if w := fehlt(testTag); len(w) > 0 {
		t.Fatalf("bei 100 m fehlen %v", w)
	}
	p.sucheDoppelte(200)
	p.indexeOhneSortieren()
	if w := fehlt(testTag); !slices.Equal(w, []string{"gleich"}) {
		t.Fatalf("heute fehlen %v, erwartet nur „gleich“", w)
	}
	if w := fehlt(testTag - 1); !slices.Equal(w, []string{"gleich", "gestern A"}) {
		t.Fatalf("gestern fehlen %v", w)
	}

	// Echtzeit steht nur unter der weggelassenen Fahrt
	z := NeueZeitleiste(testTag)
	z.setzeDoppelte(p, p.doppelteAm(testTag))
	basis := testTag.Basis(p.Zone)
	melde := func(f int32, plus int64) {
		z.Fuege(p, "delfi", f, []uint32{3}, []uint32{uint32(zeit(p, 8, 5))}, []int64{zeit(p, 8, 30) + plus}, []int64{0}, []uint8{0}, []uint8{0})
	}
	melde(nr["gleich"], 240)
	for _, wann := range []string{"offen", "abgeschlossen"} {
		var l Lage
		z.Lage(p, nr["F1"], basis, Ist, &l)
		if !l.Echtzeit || l.An[2] != zeit(p, 8, 34) || z.QuelleVon(nr["F1"]) != "delfi" || !z.HatEchtzeit(nr["F1"]) {
			t.Fatalf("%s: F1 ohne die Echtzeit der doppelten Fahrt: %+v, Quelle %q", wann, l, z.QuelleVon(nr["F1"]))
		}
		z.Abschliessen()
	}
	// eigene Echtzeit geht vor
	melde(nr["F1"], 60)
	var l Lage
	if z.Lage(p, nr["F1"], basis, Ist, &l); l.An[2] != zeit(p, 8, 31) {
		t.Fatalf("eigene Echtzeit von F1 gilt nicht: %d", l.An[2]-basis)
	}
}

// Gleiche Fahrtnummer, gleicher Anfang und gleiches Ende genügen nicht (Prüfung vom 24.12.2026, Befund 11): Fahren zwei Züge
// dazwischen andere Wege, bleiben beide. Eine Minute Unterschied oder ein anders verorteter Bahnhof macht keine zwei Züge.
func TestDoppelteGleicheNummer(t *testing.T) {
	p := testPlan(t)
	p.Halte = append(p.Halte, Halt{ID: "N", Name: "Neuer Bahnhof", Lat: 52.115, Lon: 13.0, Station: -1}) // 1,7 km neben B
	neuer := int32(len(p.Halte) - 1)
	p.Halte = append(p.Halte, Halt{ID: "W", Name: "Bahnhof", Lat: 52.15, Lon: 13.0, Station: -1}) // heißt wie B, 5,6 km weiter
	weit := neuer + 1
	p.Fahrten[0].Nummer = "42"
	n := int32(len(p.Linien))
	p.Linien = append(p.Linien, Linie{ID: "X", Name: "RE1", Typ: 2, Betreiber: "Andere Bahn"})
	for i, f := range []struct {
		name  string
		mitte int32
		m     int
		weg   bool
	}{{"eine Minute anders", 1, 11, true}, {"gleicher Ort, Puffer", 1, 18, true}, {"anders verortet", neuer, 10, true}, {"anders verortet, andere Zeit", neuer, 14, false}, {"anderer Weg", 4, 10, false}, {"anderer Ort, gleicher Name", weit, 10, false}} {
		z := []int32{uhr(8, 0), uhr(8, f.m), uhr(8, 30)}
		p.FuegeFahrt(Fahrt{ID: f.name, Linie: n, Nummer: "42"}, []int32{0, f.mitte, 3}, []uint32{1, 2, 3}, z, z)
		if g := int32(len(p.Fahrten) - 1); p.gleicherLauf(0, g, true, 500) != f.weg {
			t.Errorf("%d %s: gleicher Zug %v, erwartet %v", i, f.name, !f.weg, f.weg)
		}
	}
}

// Die Echtzeit der weggelassenen Fahrt zählt gegen ihr eigenes Soll (zweite Prüfung vom 24.12.2026, Rest von Befund 11): Sie soll
// 8:20 in B sein, die behaltene 8:10. Kommt sie 8:20 an, ist die behaltene zehn Minuten zu spät und nicht pünktlich.
func TestDoppelteMitAnderemSoll(t *testing.T) {
	p := testPlan(t)
	z8 := []int32{uhr(8, 0), uhr(8, 20), uhr(8, 30)}
	p.FuegeFahrt(Fahrt{ID: "andere", Linie: 0}, []int32{0, 1, 3}, []uint32{1, 2, 3}, z8, z8)
	d := int32(len(p.Fahrten) - 1)
	z := NeueZeitleiste(testTag)
	z.setzeDoppelte(p, map[int32][]int32{0: {d}})
	irisMeldung{"rt", 8, 5, 1, 0, false}.in(z, p, d)
	irisMeldung{"rt", 8, 5, 2, 0, false}.in(z, p, d)
	for _, wann := range []string{"offen", "abgeschlossen"} {
		if s := lageText(z, p, 0); s != "+0 +10 +0 ausgefallen=false" {
			t.Errorf("%s: %s", wann, s)
		}
		z.Abschliessen()
	}
}

// Nennen drei Unternehmen denselben Zug und liegt der Halt bei jedem 1,8 km weiter, sind der erste und der dritte 3,6 km
// auseinander: Der dritte weicht nicht über den zweiten dem ersten (vierte Prüfung vom 25.12.2026, Befund 48).
func TestDoppelteOhneKette(t *testing.T) {
	for _, f := range []struct {
		schritt float64
		weg     []string
	}{{0.016, []string{"B"}}, {0.008, []string{"B", "C"}}} {
		p := testPlan(t)
		n, h := int32(len(p.Linien)), int32(len(p.Halte))
		nr := int32(len(p.Fahrten))
		for i, name := range []string{"A", "B", "C"} {
			p.Halte = append(p.Halte, Halt{ID: "K" + name, Name: "Bahnhof", Lat: 52.1 + float64(i)*f.schritt, Lon: 13, Station: -1})
			p.Linien = append(p.Linien, Linie{ID: "K" + name, Name: "RE9", Typ: 2, Betreiber: "Bahn " + name})
			z := []int32{uhr(9, 0), uhr(9, 10), uhr(9, 30)}
			p.FuegeFahrt(Fahrt{ID: name, Linie: n + int32(i), Nummer: "77"}, []int32{0, h + int32(i), 3}, []uint32{1, 2, 3}, z, z)
		}
		p.sucheDoppelte(500)
		var weg []string
		for g := nr; g < nr+3; g++ {
			if !slices.Contains(p.Aktiv(testTag), g) {
				weg = append(weg, p.Fahrten[g].ID)
			}
		}
		if !slices.Equal(weg, f.weg) || len(p.doppelteAm(testTag)[nr]) != len(f.weg) {
			t.Errorf("je %.3f Grad weiter: weg %v, erwartet %v; zu A gehören %v", f.schritt, weg, f.weg, p.doppelteAm(testTag)[nr])
		}
	}
}
