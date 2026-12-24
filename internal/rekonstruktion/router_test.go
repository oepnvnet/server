package rekonstruktion

import (
	"cmp"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"
)

func wegText(p *Fahrplan, w Weg) string {
	var t []string
	for _, a := range w.Abschnitte {
		name := func(h int32) string {
			if h < 0 {
				return "*"
			}
			return p.Halte[h].ID
		}
		if a.Fuss {
			t = append(t, "zu Fuß "+name(a.Von)+"-"+name(a.Nach))
		} else {
			t = append(t, p.Fahrten[a.Fahrt].ID+" "+name(a.Von)+"-"+name(a.Nach))
		}
	}
	return strings.Join(t, ", ")
}

func sucheAb(p *Fahrplan, h, m int, start, ziel string, z *Zeitleiste, bis uint32) Suche {
	ab := zeit(p, h, m)
	return Suche{Ab: ab, Start: []Startpunkt{{Halt: p.HaltNach[start], Bereit: ab}}, Ziel: []Fussweg{{Halt: p.HaltNach[ziel]}}, Direkt: -1, Bis: bis, Tage: []Tag{{testTag, z}}}
}

func TestRouterFruehesteAnkunft(t *testing.T) {
	p := testPlan(t)
	r := NeuerRouter(p, NeuesNetz(p, testEinstellungen()), testEinstellungen())
	w := r.Suche(sucheAb(p, 8, 0, "A", "D", nil, Soll))
	if !w.Gefunden || w.Ankunft != zeit(p, 8, 35) || wegText(p, w) != "F1 A-B1, zu Fuß B1-E, F4 E-D, zu Fuß D-*" || w.Umstiege() != 1 {
		t.Fatalf("A→D: %s um %s", wegText(p, w), time.Unix(w.Ankunft, 0).In(p.Zone))
	}
	// F4 fällt aus: Stationsumstieg B1 → B2 genau 5 min
	z := NeueZeitleiste(testTag)
	z.Fuege(p, "rt", 3, []uint32{1}, []uint32{uint32(zeit(p, 7, 0))}, []int64{0}, []int64{0}, []uint8{0}, []uint8{3})
	w = r.Suche(sucheAb(p, 8, 0, "A", "D", z, Ist))
	if w.Ankunft != zeit(p, 8, 40) || !strings.Contains(wegText(p, w), "F2 B2-D") {
		t.Fatalf("ohne F4: %s um %s", wegText(p, w), time.Unix(w.Ankunft, 0).In(p.Zone))
	}
	// Soll-Wissen sieht den Ausfall nicht
	if w := r.Suche(sucheAb(p, 8, 0, "A", "D", z, Soll)); w.Ankunft != zeit(p, 8, 35) {
		t.Fatal("Soll kennt keinen Ausfall")
	}
	// Sitzenbleiben gegen schnellere Fahrt: ab 8:00 nach C mit F5 (8:20), ab 8:06 nur noch F1 (8:30)
	if w := r.Suche(sucheAb(p, 8, 0, "A", "C", nil, Soll)); w.Ankunft != zeit(p, 8, 20) || wegText(p, w) != "F5 A-C, zu Fuß C-*" {
		t.Fatalf("A→C ab 8:00: %s", wegText(p, w))
	}
	if w := r.Suche(sucheAb(p, 7, 59, "A", "C", nil, Soll)); w.Ankunft != zeit(p, 8, 20) {
		t.Fatal("A→C ab 7:59")
	}
}

func TestRouterUmstiegszeitFensterUndDirekt(t *testing.T) {
	p := testPlan(t)
	e := testEinstellungen()
	e.Suchfenster = e.Suchfenster / 12 // 30 min: ab 7:00 liegt nichts im ersten Fenster
	r := NeuerRouter(p, NeuesNetz(p, e), e)
	if w := r.Suche(sucheAb(p, 7, 0, "A", "D", nil, Soll)); w.Ankunft != zeit(p, 8, 35) {
		t.Fatalf("Fenster wird verdoppelt: %v", w)
	}
	// längere Umstiegszeit am Halt: Fußweg B1→E (214 s + Umstieg) reicht nicht mehr für F4 um 8:16
	e.UmstiegHalt = 3 * e.UmstiegHalt
	r = NeuerRouter(p, NeuesNetz(p, e), e)
	if w := r.Suche(sucheAb(p, 8, 0, "A", "D", nil, Soll)); w.Ankunft != zeit(p, 8, 40) {
		t.Fatalf("mit 6 min Umstieg: %s", wegText(p, w))
	}
	s := sucheAb(p, 8, 0, "B1", "E", nil, Soll)
	s.Direkt = 200
	if w := r.Suche(s); !w.Gefunden || len(w.Abschnitte) != 1 || !w.Abschnitte[0].Fuss || w.Ankunft != zeit(p, 8, 0)+200 {
		t.Fatalf("direkter Fußweg: %v", w)
	}
	if w := r.Suche(sucheAb(p, 9, 0, "A", "D", nil, Soll)); w.Gefunden {
		t.Fatal("nach 9 Uhr fährt nichts mehr")
	}
}

// Die Zählsortierung ordnet wie die stabile Vergleichssortierung (Abfahrt, Ankunft, dann Einfügereihenfolge),
// auch mit Ausreißern, die auf die Vergleichssortierung ausweichen.
func TestSortiereVerbindungen(t *testing.T) {
	zufall := rand.New(rand.NewPCG(1, 2))
	for _, ausreisser := range []bool{false, true} {
		v := make([]verbindung, 5000)
		for i := range v {
			ab := 90_000 + zufall.Int32N(600)
			v[i] = verbindung{ab: ab, an: ab + zufall.Int32N(300), ff: int32(i / 7), posVon: uint16(i % 7)}
		}
		if ausreisser {
			v[17].an += 400 * 86400
		}
		soll := slices.Clone(v)
		slices.SortStableFunc(soll, func(x, y verbindung) int { return cmp.Or(cmp.Compare(x.ab, y.ab), cmp.Compare(x.an, y.an)) })
		if ist, _ := sortiereVerbindungen(v, make([]verbindung, 0, 6000)); !slices.Equal(ist, soll) {
			t.Fatalf("Reihenfolge weicht ab (Ausreißer %v)", ausreisser)
		}
	}
}

// Der Korridor nimmt Halte zwischen Start und Ziel und schließt ferne aus; Faktor 0 schaltet ihn ab.
func TestKorridor(t *testing.T) {
	p := testPlan(t)
	p.Halte = append(p.Halte, Halt{ID: "M", Name: "München", Lat: 48.14, Lon: 11.56, Station: -1})
	e := testEinstellungen()
	e.KorridorFaktor, e.KorridorRand = 1.2, 5000 // andere Werte als die Vorgabe
	r := NeuerRouter(p, nil, e)
	s := Suche{Start: []Startpunkt{{Halt: 0}}, Ziel: []Fussweg{{Halt: 4}}} // A (52,0) → D (52,3)
	k := r.korridor(s)
	if !k[0] || !k[1] || !k[3] || !k[4] || k[len(p.Halte)-1] {
		t.Fatalf("Korridor A → D: %v", k)
	}
	if !r.imKorridor(k, 0) {
		t.Fatal("F1 (A → B1 → C) liegt im Korridor")
	}
	e.KorridorFaktor = 0
	if NeuerRouter(p, nil, e).korridor(s) != nil {
		t.Fatal("Faktor 0 schaltet den Korridor ab")
	}
}

// Der Start nutzt Fußwege: ab B1 ist der Bus F4 an der Ecke E (205 m) schneller als F3 ab B1 (8:35 statt 8:50).
// Ohne die Fußwege fand die Suche Fernbahnsteige hinter den nächsten Halten nicht (Hamburg Hbf → Berlin Hbf,
// 10.10.2026).
func TestRouterFussAnStartUndZiel(t *testing.T) {
	p := testPlan(t)
	r := NeuerRouter(p, NeuesNetz(p, testEinstellungen()), testEinstellungen())
	w := r.Suche(sucheAb(p, 8, 10, "B1", "D", nil, Soll))
	if !w.Gefunden || w.Ankunft != zeit(p, 8, 35) || !strings.HasPrefix(wegText(p, w), "zu Fuß *-E, F4 E-D") {
		t.Fatalf("B1 → D: %s um %s", wegText(p, w), time.Unix(w.Ankunft, 0).In(p.Zone))
	}
}

// Eine Ist-Angabe mit Ankunft vor der Abfahrt am vorigen Halt (große Verspätung am ersten Halt, keine am
// zweiten) darf den Weg nicht zerreißen: die Zeiten laufen entlang der Fahrt vorwärts.
func TestRouterZeitenVorwaerts(t *testing.T) {
	p := testPlan(t)
	r := NeuerRouter(p, NeuesNetz(p, testEinstellungen()), testEinstellungen())
	z := NeueZeitleiste(testTag)
	// F5 (A 8:05 → C 8:20): Abfahrt in A 30 min später, Ankunft in C ohne Angabe zur Verspätung (0)
	z.Fuege(p, "rt", 4, []uint32{1, 2}, []uint32{uint32(zeit(p, 7, 0)), uint32(zeit(p, 7, 0))}, []int64{0, zeit(p, 8, 20)}, []int64{zeit(p, 8, 35), 0}, []uint8{0, 0}, []uint8{0, 0})
	var l Lage
	z.Lage(p, 4, testTag.Basis(p.Zone), Ist, &l)
	if l.Ab[0] != zeit(p, 8, 35) || l.An[1] != zeit(p, 8, 35) {
		t.Fatalf("Lage läuft vorwärts: ab A %s, an C %s", uhrzeit(p, l.Ab[0]), uhrzeit(p, l.An[1]))
	}
	w := r.Suche(sucheAb(p, 8, 0, "A", "C", z, Ist))
	if !w.Gefunden || w.Ankunft < zeit(p, 8, 20) {
		t.Fatalf("A → C mit Zeitreise: %v %s um %s", w.Gefunden, wegText(p, w), time.Unix(w.Ankunft, 0).In(p.Zone))
	}
	for _, a := range w.Abschnitte {
		if a.An < a.Ab {
			t.Fatalf("Abschnitt endet vor seinem Beginn: %+v", a)
		}
	}
}
