package zusammenhang

import (
	"math"
	"math/rand/v2"
	"slices"
	"testing"
)

func tageBis(n int) []int {
	t := make([]int, n)
	for i := range t {
		t[i] = 20000 + i
	}
	return t
}

func nahe(t *testing.T, was string, ist, soll, abweichung float64) {
	t.Helper()
	if math.Abs(ist-soll) > abweichung {
		t.Errorf("%s: %.4f, erwartet %.4f", was, ist, soll)
	}
}

// Von Hand gerechnet: Ort A 20 statt 10 %, Ort B 10 statt 5 %, dreimal so viele Halte mit Ereignis in B. Alles in einen Topf
// geworfen käme ohne Ereignis 9 % heraus, weil A mehr Vergleichshalte hat.
func TestGleichesMitGleichemVergleichen(t *testing.T) {
	r := neuerRechner(tageBis(2), jederTag, 1)
	r.schicht([]Zelle{{Tag: 20000, Mit: Zaehler{120, 110, 100, 20}}, {Tag: 20001, Ohne: Zaehler{500, 450, 400, 40}}})
	r.schicht([]Zelle{{Tag: 20000, Mit: Zaehler{300, 300, 300, 30}}, {Tag: 20001, Ohne: Zaehler{100, 100, 100, 5}}})
	r.schicht([]Zelle{{Tag: 20000, Mit: Zaehler{900, 900, 900, 900}}})                                  // nichts zu vergleichen
	r.schicht([]Zelle{{Tag: 30000, Mit: Zaehler{900, 900, 900, 900}, Ohne: Zaehler{900, 900, 900, 0}}}) // Tag gehört nicht dazu
	s, ok := r.ergebnis()
	if !ok {
		t.Fatal("kein Ergebnis")
	}
	nahe(t, "mit", s.Mit, 12.5, 1e-9)
	nahe(t, "ohne", s.Ohne, 6.25, 1e-9)
	nahe(t, "Unterschied", s.Unterschied, 6.25, 1e-9)
	nahe(t, "Echtzeit mit", s.EchtMit, 100*410.0/420, 1e-9)
	nahe(t, "Echtzeit ohne", s.EchtOhne, 100*(120*0.9+300)/420, 1e-9)
}

// schwankend: jeden zweiten Tag das Ereignis, der Anteil schwankt an Tagen mit Ereignis mit bekannter Streuung um 20 %.
func schwankend(tage []int, halte float64) (zellen []Zelle, streuung float64) {
	z := rand.New(rand.NewPCG(7, 7))
	var werte []float64
	for i, t := range tage {
		if i%2 == 0 {
			p := 0.2 + 0.03*z.NormFloat64()
			werte = append(werte, 100*p)
			zellen = append(zellen, Zelle{Tag: t, Mit: Zaehler{halte, halte, halte, halte * p}})
		} else {
			zellen = append(zellen, Zelle{Tag: t, Ohne: Zaehler{halte, halte, halte, halte * 0.1}})
		}
	}
	m := 0.0
	for _, w := range werte {
		m += w / float64(len(werte))
	}
	for _, w := range werte {
		streuung += (w - m) * (w - m) / float64(len(werte))
	}
	return zellen, math.Sqrt(streuung)
}

// Die Unsicherheit hängt an der Zahl der Tage, nicht an der Zahl der Halte: halbe Breite 1,96 × Streuung / Wurzel(Tage).
func TestUnsicherheitZaehltTage(t *testing.T) {
	tage := tageBis(120)
	for _, halte := range []float64{10, 1e6} {
		zellen, streuung := schwankend(tage, halte)
		r := neuerRechner(tage, jederTag, 3)
		r.schicht(zellen)
		s, _ := r.ergebnis()
		soll := 1.96 * streuung / math.Sqrt(60)
		nahe(t, "halbe Breite", (s.Bis-s.Von)/2, soll, 0.15*soll)
		if s.Ereignistage != 60 || s.Vergleichstage != 60 || s.P > 0.002 {
			t.Fatalf("%+v", s)
		}
	}
}

// Tage einer Woche, die sich gleichen, sind eine Beobachtung: Sieben gleiche Tage machen den Bereich rund √7-mal so breit.
func TestWochenBleibenZusammen(t *testing.T) {
	tage := tageBis(7 * 40)
	z := rand.New(rand.NewPCG(5, 5))
	var zellen []Zelle
	je := map[int]float64{}
	for _, tag := range tage {
		w := jedeWoche(tag)
		if _, ok := je[w]; !ok {
			je[w] = 0.2 + 0.03*z.NormFloat64()
		}
		zellen = append(zellen, Zelle{Tag: tag, Mit: Zaehler{100, 100, 100, 100 * je[w]}, Ohne: Zaehler{100, 100, 100, 10}})
	}
	breite := func(gruppe func(int) int) float64 {
		r := neuerRechner(tage, gruppe, 9)
		r.schicht(zellen)
		s, _ := r.ergebnis()
		return s.Bis - s.Von
	}
	nahe(t, "Wochen zu Tagen", breite(jedeWoche)/breite(jederTag), math.Sqrt(7), 0.4)
}

// Ohne Wirkung schließt der Bereich die Null in rund 95 von 100 Fällen ein.
func TestOhneWirkungSeltenAuffaellig(t *testing.T) {
	tage := tageBis(60)
	z := rand.New(rand.NewPCG(11, 11))
	daneben := 0
	for i := range 200 {
		r := neuerRechner(tage, jederTag, uint64(i))
		var zellen []Zelle
		for j, tag := range tage {
			c := Zaehler{100, 100, 100, 100 * (0.2 + 0.03*z.NormFloat64())}
			if j%2 == 0 {
				zellen = append(zellen, Zelle{Tag: tag, Mit: c})
			} else {
				zellen = append(zellen, Zelle{Tag: tag, Ohne: c})
			}
		}
		r.schicht(zellen)
		if s, _ := r.ergebnis(); s.Von > 0 || s.Bis < 0 {
			daneben++
		}
	}
	if daneben > 22 || daneben < 2 {
		t.Fatalf("%d von 200 auffällig, erwartet rund 10", daneben)
	}
}

func TestBenjaminiHochberg(t *testing.T) {
	for _, f := range []struct {
		p    []float64
		soll []bool
	}{
		{nil, []bool{}},
		{[]float64{0.04, 0.01, 0.03, 0.005}, []bool{true, true, true, true}}, // 0,04 besteht nur, weil die anderen klein sind
		{[]float64{0.01, 0.04, 0.5, 0.6}, []bool{true, false, false, false}}, // allein wäre 0,04 auffällig
	} {
		if ist := benjaminiHochberg(f.p, 0.05); !slices.Equal(ist, f.soll) {
			t.Errorf("%v: %v, erwartet %v", f.p, ist, f.soll)
		}
	}
}

func TestZaehlendeTage(t *testing.T) {
	// ein Schauer mit 5 von sonst 1.000 Halten ist kein Regentag
	if ist := zaehlende(map[int]float64{3: 1000, 1: 900, 2: 5}); !slices.Equal(ist, []int{1, 3}) {
		t.Fatal(ist)
	}
}

func TestVerworfen(t *testing.T) {
	gut := func(tage, vergleich int) Schaetzung {
		return Schaetzung{Mit: 12, Ohne: 8, Unterschied: 4, Von: 2, Bis: 6, P: 0.001, Ereignistage: tage, Vergleichstage: vergleich, EchtMit: 80, EchtOhne: 80}
	}
	for _, f := range []struct {
		name   string
		aendre func(*pruefung)
		grund  string
	}{
		{"alles erfüllt", func(*pruefung) {}, ""},
		{"vier Tage in einer Hälfte", func(p *pruefung) { p.zweite.Ereignistage = 4 }, "zu wenige Tage mit dem Ereignis"},
		{"19 Vergleichstage", func(p *pruefung) { p.ganz.Vergleichstage = 19 }, "zu wenige Vergleichstage"},
		{"19 Haltestellen", func(p *pruefung) { p.stationen = 19 }, "zu wenige Haltestellen"},
		{"Quelle nicht öffentlich", func(p *pruefung) { p.nichtOeffentlich = []string{"rki"} }, "eine Quelle ist nicht öffentlich"},
		{"weniger Echtzeit bei Ereignis", func(p *pruefung) { p.ganz.EchtMit = 74 }, "Anteil mit Echtzeit an Ereignistagen anders als sonst"},
		{"einer von vielen Tests", func(p *pruefung) { p.besteht = false }, "kein sicherer Unterschied"},
		{"Null im Bereich", func(p *pruefung) { p.ganz.Von = -0.1 }, "kein sicherer Unterschied"},
		{"zweite Hälfte unsicher", func(p *pruefung) { p.zweite.Von = -0.1 }, "in der zweiten Hälfte nicht bestätigt"},
		{"zweite Hälfte umgekehrt", func(p *pruefung) { p.zweite.Unterschied, p.zweite.Von, p.zweite.Bis = -4, -6, -2 }, "in der zweiten Hälfte nicht bestätigt"},
	} {
		p := pruefung{ganz: gut(10, 20), erste: gut(5, 10), zweite: gut(5, 10), okG: true, okE: true, okZ: true, stationen: 20, besteht: true}
		f.aendre(&p)
		if ist := p.verworfen(); ist != f.grund {
			t.Errorf("%s: %q, erwartet %q", f.name, ist, f.grund)
		}
	}
}

// Verglichen wird nie über einen Fahrplanwechsel hinweg (13.12.2026) und nie weiter als vier Wochen.
func TestAbschnitt(t *testing.T) {
	const wechsel = 20800 // 13.12.2026
	if datum(wechsel) != "2026-12-13" {
		t.Fatal(datum(wechsel))
	}
	if abschnitt(wechsel-1) == abschnitt(wechsel) || abschnitt(wechsel) != abschnitt(wechsel+27) || abschnitt(wechsel) == abschnitt(wechsel+28) {
		t.Fatal(abschnitt(wechsel-1), abschnitt(wechsel), abschnitt(wechsel+27), abschnitt(wechsel+28))
	}
}
