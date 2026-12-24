// Package zusammenhang rechnet, was Wetter, Spiele und Ferien mit der Pünktlichkeit machen: einmal am Tag im Verarbeiter,
// aus kleinen Tageswerten (Tabelle zusammenhang_tag), mit den Regeln aus docs/betrieb.md „Zusammenhänge“. Eine Aussage,
// die eine Regel nicht erfüllt, liefert es nicht aus.
package zusammenhang

import (
	"math"
	"math/rand/v2"
	"slices"
)

// Zaehler sind die Halte einer Zelle.
type Zaehler struct {
	Alle  float64 // im Fahrplan
	Echt  float64 // davon mit Echtzeit
	Halte float64 // davon gefahren
	Spaet float64 // davon später als die Toleranz
}

func (z *Zaehler) plus(o Zaehler) {
	z.Alle += o.Alle
	z.Echt += o.Echt
	z.Halte += o.Halte
	z.Spaet += o.Spaet
}

// Zelle ist ein Tag einer Schicht (gleicher Ort, gleiche Tageszeit, gleiche Tagesart, gleicher Zeitabschnitt): die Halte mit
// dem Ereignis und die ohne.
type Zelle struct {
	Tag       int // Tage seit 1970
	Mit, Ohne Zaehler
}

// Schaetzung vergleicht den Anteil später Halte mit und ohne Ereignis, in Prozent und Prozentpunkten.
type Schaetzung struct {
	Mit            float64
	Ohne           float64 // dieselben Orte, Tageszeiten und Tagesarten ohne Ereignis
	Unterschied    float64
	Von, Bis       float64 // 95-%-Bereich des Unterschieds
	P              float64
	Ereignistage   int
	Vergleichstage int
	EchtMit        float64 // Anteil der Halte mit Echtzeit, zur Kontrolle
	EchtOhne       float64
}

const ziehungen = 1000

// rechner schätzt den Unterschied über alle Schichten: je Schicht Anteil mit minus Anteil ohne Ereignis, gewichtet nach den
// Halten mit Ereignis. Die Unsicherheit kommt aus dem Ziehen ganzer Tage oder Wochen (gruppe) mit Zurücklegen: Millionen Halte
// an 70 Tagen sind 70 Beobachtungen des Wetters. Schichten kommen einzeln an, darum passt ein Jahr in wenig Speicher.
type rechner struct {
	gewicht map[int][]float64 // je Tag, wie oft jede Ziehung ihn zieht; Stelle 0 ist die Schätzung selbst (immer 1)

	summeN, summeMit, summeOhne []float64
	hN, hS, hVN, hVS            []float64 // eine Schicht

	echtN, echtMit, echtOhne float64
	jeTagMit, jeTagOhne      map[int]float64
}

func neuerRechner(tage []int, gruppe func(int) int, saat uint64) *rechner {
	r := &rechner{gewicht: make(map[int][]float64, len(tage)), jeTagMit: map[int]float64{}, jeTagOhne: map[int]float64{}}
	for _, f := range []*[]float64{&r.summeN, &r.summeMit, &r.summeOhne, &r.hN, &r.hS, &r.hVN, &r.hVS} {
		*f = make([]float64, ziehungen+1)
	}
	nr := map[int]int{}
	var folge []int
	for _, t := range tage {
		if g := gruppe(t); !slices.Contains(folge, g) {
			nr[g] = len(folge)
			folge = append(folge, g)
		}
	}
	je := make([][]float64, len(folge))
	for i := range je {
		je[i] = make([]float64, ziehungen+1)
		je[i][0] = 1
	}
	z := rand.New(rand.NewPCG(saat, 20261224)) // feste Saat: dieselben Daten geben dieselben Grenzen
	for b := 1; b <= ziehungen; b++ {
		for range folge {
			je[z.IntN(len(folge))][b]++
		}
	}
	for _, t := range tage {
		r.gewicht[t] = je[nr[gruppe(t)]]
	}
	return r
}

// schicht nimmt alle Tage einer Schicht auf. Tage außerhalb der Tage des Rechners zählen nicht.
func (r *rechner) schicht(zellen []Zelle) {
	var mit, ohne Zaehler
	for _, z := range zellen {
		if r.gewicht[z.Tag] != nil {
			mit.plus(z.Mit)
			ohne.plus(z.Ohne)
		}
	}
	if mit.Alle > 0 && ohne.Alle > 0 {
		r.echtN += mit.Alle
		r.echtMit += mit.Echt
		r.echtOhne += mit.Alle * ohne.Echt / ohne.Alle
	}
	if mit.Halte == 0 || ohne.Halte == 0 {
		return // nichts zu vergleichen
	}
	for _, f := range [][]float64{r.hN, r.hS, r.hVN, r.hVS} {
		clear(f)
	}
	for _, z := range zellen {
		g := r.gewicht[z.Tag]
		if g == nil {
			continue
		}
		if z.Mit.Halte > 0 {
			r.jeTagMit[z.Tag] += z.Mit.Halte
			for b, w := range g {
				r.hN[b] += w * z.Mit.Halte
				r.hS[b] += w * z.Mit.Spaet
			}
		}
		if z.Ohne.Halte > 0 {
			r.jeTagOhne[z.Tag] += z.Ohne.Halte
			for b, w := range g {
				r.hVN[b] += w * z.Ohne.Halte
				r.hVS[b] += w * z.Ohne.Spaet
			}
		}
	}
	for b := range r.hN {
		if r.hN[b] > 0 && r.hVN[b] > 0 {
			r.summeN[b] += r.hN[b]
			r.summeMit[b] += r.hS[b]
			r.summeOhne[b] += r.hN[b] * r.hVS[b] / r.hVN[b]
		}
	}
}

// ergebnis liefert die Schätzung; ok=false, wenn keine Schicht beide Seiten hat.
func (r *rechner) ergebnis() (Schaetzung, bool) {
	if r.summeN[0] == 0 {
		return Schaetzung{}, false
	}
	s := Schaetzung{Mit: 100 * r.summeMit[0] / r.summeN[0], Ohne: 100 * r.summeOhne[0] / r.summeN[0],
		Ereignistage: len(zaehlende(r.jeTagMit)), Vergleichstage: len(zaehlende(r.jeTagOhne)),
		EchtMit: 100 * r.echtMit / r.echtN, EchtOhne: 100 * r.echtOhne / r.echtN}
	s.Unterschied = s.Mit - s.Ohne
	var d []float64
	drunter, drueber := 0, 0
	for b := 1; b <= ziehungen; b++ {
		if r.summeN[b] == 0 {
			continue // Ziehung ohne einen Tag mit Ereignis
		}
		x := 100 * (r.summeMit[b] - r.summeOhne[b]) / r.summeN[b]
		d = append(d, x)
		if x <= 0 {
			drunter++
		}
		if x >= 0 {
			drueber++
		}
	}
	if len(d) == 0 {
		return Schaetzung{}, false
	}
	slices.Sort(d)
	s.Von, s.Bis = quantil(d, 0.025), quantil(d, 0.975)
	s.P = min(1, max(2*float64(min(drunter, drueber)), 1)/float64(len(d)))
	return s, true
}

// zaehlende liefert die Tage, die mindestens ein Zehntel des Mittels beitragen: Ein Schauer in einem Kreis macht noch
// keinen Regentag.
func zaehlende(jeTag map[int]float64) []int {
	summe := 0.0
	for _, n := range jeTag {
		summe += n
	}
	var t []int
	for tag, n := range jeTag {
		if n > 0 && n >= 0.1*summe/float64(len(jeTag)) {
			t = append(t, tag)
		}
	}
	slices.Sort(t)
	return t
}

func quantil(sortiert []float64, q float64) float64 {
	p := q * float64(len(sortiert)-1)
	i := int(math.Floor(p))
	if i+1 >= len(sortiert) {
		return sortiert[len(sortiert)-1]
	}
	return sortiert[i] + (p-float64(i))*(sortiert[i+1]-sortiert[i])
}

// benjaminiHochberg sagt je Test, ob er bei der Falscherkennungsrate q besteht: Unter vielen Fragen ist sonst immer eine
// auffällig.
func benjaminiHochberg(p []float64, q float64) []bool {
	folge := make([]int, len(p))
	for i := range folge {
		folge[i] = i
	}
	slices.SortStableFunc(folge, func(a, b int) int {
		switch {
		case p[a] < p[b]:
			return -1
		case p[a] > p[b]:
			return 1
		}
		return 0
	})
	letzter := -1
	for rang, i := range folge {
		if p[i] <= q*float64(rang+1)/float64(len(p)) {
			letzter = rang
		}
	}
	ok := make([]bool, len(p))
	for _, i := range folge[:letzter+1] {
		ok[i] = true
	}
	return ok
}

// Mindestens so viel braucht eine Aussage (docs/betrieb.md „Zusammenhänge“).
const (
	minEreignistage        = 5 // in jeder Hälfte
	minVergleichstage      = 20
	minVergleichstageHalb  = 10
	minStationen           = 20
	maxEchtzeitUnterschied = 5.0 // Prozentpunkte
	falscherkennung        = 0.05
)

// pruefung ist eine Aussage vor der Entscheidung.
type pruefung struct {
	ganz, erste, zweite Schaetzung
	okG, okE, okZ       bool
	stationen           int
	besteht             bool // erste Hälfte nach Benjamini-Hochberg
	nichtOeffentlich    []string
}

// genugTage: vor jedem Blick auf das Ergebnis. Nur solche Fragen zählen als Test.
func (p pruefung) genugTage() string {
	switch {
	case !p.okG || !p.okE || !p.okZ:
		return "keine vergleichbaren Tage in beiden Hälften"
	case p.erste.Ereignistage < minEreignistage || p.zweite.Ereignistage < minEreignistage:
		return "zu wenige Tage mit dem Ereignis"
	case p.ganz.Vergleichstage < minVergleichstage || p.erste.Vergleichstage < minVergleichstageHalb || p.zweite.Vergleichstage < minVergleichstageHalb:
		return "zu wenige Vergleichstage"
	case p.stationen < minStationen:
		return "zu wenige Haltestellen"
	}
	return ""
}

// verworfen nennt den Grund, warum die Aussage nicht erscheint; leer: sie erscheint.
func (p pruefung) verworfen() string {
	if g := p.genugTage(); g != "" {
		return g
	}
	gleich := func(s Schaetzung) bool { return s.Unterschied*p.ganz.Unterschied > 0 }
	sicher := func(s Schaetzung) bool { return s.Von > 0 || s.Bis < 0 }
	switch {
	case len(p.nichtOeffentlich) > 0:
		return "eine Quelle ist nicht öffentlich"
	case math.Abs(p.ganz.EchtMit-p.ganz.EchtOhne) > maxEchtzeitUnterschied:
		return "Anteil mit Echtzeit an Ereignistagen anders als sonst"
	case !sicher(p.ganz) || !p.besteht || !gleich(p.erste):
		return "kein sicherer Unterschied"
	case !sicher(p.zweite) || !gleich(p.zweite):
		return "in der zweiten Hälfte nicht bestätigt"
	}
	return ""
}
