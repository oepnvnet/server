package rekonstruktion

import (
	"cmp"
	"fmt"
	"maps"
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

// umwegPlan ist Köln Hbf (O), Mülheim (M) und Bonn (Z), dazu ein Halt dahinter (W): Der RE5 kommt aus M, hält in O und fährt nach Z.
func umwegPlan(fahrten ...func(*Fahrplan)) *Fahrplan {
	zone, _ := time.LoadLocation("Europe/Berlin")
	p := &Fahrplan{Quelle: "q", Version: "v", Zone: zone, Linien: []Linie{{Name: "RE5", Typ: 2}}, Kalender: []Kalender{{Tage: 0x7f, Von: testTag - 1, Bis: testTag + 1}}}
	for i, id := range []string{"O", "M", "Z", "W"} {
		p.Halte = append(p.Halte, Halt{ID: id, Name: id, Lat: 50 + float64(i)/5, Lon: 7, Station: -1})
	}
	for _, f := range fahrten {
		f(p)
	}
	hashes := make([]uint64, len(p.Fahrten))
	for i := range hashes {
		hashes[i] = uint64(i + 1)
	}
	p.Indexe(hashes)
	return p
}

// faehrt legt eine Fahrt an: „O 7:07 M 7:15“; Sekunden sind erlaubt.
func faehrt(id, lauf string) func(*Fahrplan) {
	return func(p *Fahrplan) {
		var halte, zeiten []int32
		var seq []uint32
		w := strings.Fields(lauf)
		for i := 0; i < len(w); i += 2 {
			halte = append(halte, int32(slices.IndexFunc(p.Halte, func(h Halt) bool { return h.ID == w[i] })))
			var h, m, s int
			fmt.Sscanf(w[i+1]+":0", "%d:%d:%d", &h, &m, &s)
			zeiten, seq = append(zeiten, uhr(h, m)+int32(s)), append(seq, uint32(i+1))
		}
		p.FuegeFahrt(Fahrt{ID: id, Ziel: "Z"}, halte, seq, zeiten, slices.Clone(zeiten))
	}
}

// Kein Umweg bei gleicher Ankunft (#215): Hinausfahren und in den Zug steigen, der danach am Start hält, oder aus einem Zug aussteigen,
// der selbst zum Ziel fährt, ist kein Vorschlag. Ein Umstieg mehr bleibt, wenn er früher ankommt.
func TestKeineUmwege(t *testing.T) {
	re5 := faehrt("RE5", "M 7:25 O 7:32 Z 7:55")
	hinaus := faehrt("S11", "O 7:07 M 7:15")
	for name, f := range map[string]struct {
		plan *Fahrplan
		soll string
	}{
		"hinaus und zurück":                  {umwegPlan(hinaus, re5), "RE5 O-Z, zu Fuß Z-*"},
		"aus dem Zug, der selbst hinfährt":   {umwegPlan(faehrt("RE1", "O 7:10 M 7:20 Z 7:55:20"), faehrt("IC", "M 7:30 Z 7:55")), "RE1 O-Z, zu Fuß Z-*"},
		"später los, ohne Umstieg":           {umwegPlan(hinaus, faehrt("RB", "M 7:25 Z 7:55"), faehrt("ICE", "O 7:35 Z 7:55:40")), "ICE O-Z, zu Fuß Z-*"},
		"eine Minute früher mit Umstieg":     {umwegPlan(hinaus, faehrt("RB", "M 7:25 Z 7:54"), re5), "S11 O-M, RB M-Z, zu Fuß Z-*"},
		"zwei Umstiege, einer genügt":        {umwegPlan(hinaus, faehrt("BusA", "M 7:20 W 7:30"), faehrt("BusB", "W 7:40 Z 7:55"), faehrt("BusC", "M 7:25 Z 7:55:30")), "S11 O-M, BusC M-Z, zu Fuß Z-*"},
		"einer weniger, aber zu knapp":       {umwegPlan(hinaus, faehrt("BusA", "M 7:20 W 7:30"), faehrt("BusB", "W 7:40 Z 7:55"), faehrt("Knapp", "M 7:16 Z 7:55")), "S11 O-M, BusA M-W, BusB W-Z, zu Fuß Z-*"},
		"der direkte ist am Start schon weg": {umwegPlan(faehrt("S6", "O 7:02 M 7:08"), faehrt("RE5", "O 6:58 M 7:20 Z 7:50")), "S6 O-M, RE5 M-Z, zu Fuß Z-*"},
	} {
		r := NeuerRouter(f.plan, NeuesNetz(f.plan, testEinstellungen()), testEinstellungen())
		if w := r.Suche(sucheAb(f.plan, 7, 0, "O", "Z", nil, Soll)); wegText(f.plan, w) != f.soll {
			t.Errorf("%s: %s statt %s", name, wegText(f.plan, w), f.soll)
		}
	}
}

// Auf zufälligen Netzen ist jeder Weg fahrbar, kommt in der Minute der frühesten Ankunft an und braucht so wenige Fahrten wie möglich.
// Verglichen wird mit einer einfachen Rechnung: die früheste Ankunft mit höchstens k Fahrten, Runde für Runde.
func TestWenigsteUmstiegeZufall(t *testing.T) {
	e := testEinstellungen()
	umstieg := int64(e.UmstiegHalt.D().Seconds())
	umwege := 0
	for saat := range uint64(3000) {
		z := rand.New(rand.NewPCG(saat, 7))
		halte := 4 + z.IntN(5)
		p := umwegPlan(func(p *Fahrplan) {
			p.Halte = p.Halte[:0]
			for i := range halte {
				p.Halte = append(p.Halte, Halt{ID: string(rune('A' + i)), Lat: 50 + float64(i)/300*float64(1+z.IntN(3)), Lon: 7 + z.Float64()/300, Station: -1})
			}
			for range 6 + z.IntN(14) {
				weg, zeit := z.Perm(halte)[:2+z.IntN(min(4, halte-1))], uhr(7, 0)+z.Int32N(3600)
				var h, um []int32
				var seq []uint32
				for i, x := range weg {
					h, um, seq = append(h, int32(x)), append(um, zeit), append(seq, uint32(i))
					zeit += 60 + z.Int32N(900)
				}
				p.FuegeFahrt(Fahrt{ID: "f"}, h, seq, um, slices.Clone(um))
			}
		})
		n := NeuesNetz(p, e)
		r := NeuerRouter(p, n, e)
		s := sucheAb(p, 7, 0, "A", "B", nil, Soll)
		w := r.Suche(s)
		// bereit[h]: ab wann man mit höchstens k Fahrten in h einsteigen kann
		bereit, zielGehen := map[int32]int64{}, r.zielMitFuss(s.Ziel)
		for _, x := range r.startMitFuss(s.Start) {
			bereit[x.Halt] = x.Bereit
		}
		frueheste := make([]int64, 8) // je Zahl der Fahrten
		for k := range frueheste {
			neu := maps.Clone(bereit)
			frueheste[k] = unendlich
			nimm := func(h int32, t int64) {
				if alt, ok := neu[h]; !ok || t < alt {
					neu[h] = t
				}
			}
			for f := range p.Fahrten {
				a, ende := p.Positionen(int32(f))
				basis, drin := testTag.Basis(p.Zone), false
				for i := a; i < ende; i++ {
					h := p.HaltIdx[i]
					if an := basis + int64(p.An[i]); drin {
						nimm(h, an+umstieg)
						for _, u := range n.Umstiege(h) {
							nimm(u.Halt, an+int64(u.Dauer))
						}
						if g, ok := zielGehen[h]; ok {
							frueheste[k] = min(frueheste[k], an+int64(g))
						}
					}
					if b, ok := bereit[h]; ok && b <= basis+int64(p.Ab[i]) {
						drin = true
					}
				}
			}
			bereit = neu
			if k > 0 {
				frueheste[k] = min(frueheste[k], frueheste[k-1])
			}
		}
		beste := frueheste[len(frueheste)-1]
		if w.Gefunden != (beste < unendlich) {
			t.Fatalf("Saat %d: gefunden %v", saat, w.Gefunden)
		}
		if !w.Gefunden {
			continue
		}
		soll := slices.IndexFunc(frueheste, func(x int64) bool { return (x-s.Ab)/60 <= (beste-s.Ab)/60 })
		if w.Umstiege() != soll || (w.Ankunft-s.Ab)/60 != (beste-s.Ab)/60 {
			t.Fatalf("Saat %d: %s mit %d Umstiegen um %d, möglich %d um %d", saat, wegText(p, w), w.Umstiege(), w.Ankunft-s.Ab, soll, beste-s.Ab)
		}
		if exakt := slices.Index(frueheste, beste); exakt > soll {
			umwege++
		}
		jetzt, mitFahrt := s.Ab, false
		for _, a := range w.Abschnitte {
			if !a.Fuss {
				basis, start := testTag.Basis(p.Zone), p.Start[a.Fahrt]
				if a.Ab != basis+int64(p.Ab[start+int32(a.PosVon)]) || a.An != basis+int64(p.An[start+int32(a.PosNach)]) || a.PosNach <= a.PosVon {
					t.Fatalf("Saat %d: die Fahrt passt nicht zum Plan: %+v", saat, a)
				}
				if mitFahrt {
					jetzt += umstieg
				}
			}
			if a.Ab < jetzt {
				t.Fatalf("Saat %d: Abschnitt beginnt, bevor man da ist: %s %+v", saat, wegText(p, w), w.Abschnitte)
			}
			jetzt, mitFahrt = a.An, !a.Fuss
		}
	}
	if umwege < 5 {
		t.Fatalf("nur %d Netze mit einem Umweg in derselben Minute: Der Test prüft zu wenig", umwege)
	}
}
