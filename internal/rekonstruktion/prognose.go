package rekonstruktion

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"sync"
	"time"
)

// Güte der Prognosen (A2): Für jeden Halt mit tatsächlicher Ankunft, was die Echtzeit auskunft.prognose_stufen_min
// Minuten vorher vorhersagte (Lage zum damaligen Wissensstand; fehlte jede Angabe, gilt der Plan, denn den sah
// man). Ausgewertet über eine gleichmäßige Stichprobe von auskunft.prognose_stichprobe Fahrten mit Echtzeit.

// PrognoseStufe ist die Güte zu einem Vorlauf.
type PrognoseStufe struct {
	VorMin   int     `json:"vor_min"`
	Halte    int     `json:"halte"`
	Abw      float64 `json:"abw_min"`         // mittlere Abweichung (Betrag), Minuten
	Genau1   float64 `json:"genau1"`          // Prozent höchstens 1 Minute daneben
	Genau3   float64 `json:"genau3"`          // Prozent höchstens 3 Minuten daneben
	Neigung  float64 `json:"neigung"`         // Mittel aus Prognose minus Ist: negativ = zu früh vorhergesagt (zu optimistisch)
	OhneVorh float64 `json:"ohne_vorhersage"` // Prozent der Halte, für die zu dem Zeitpunkt noch keine Angabe vorlag
}

// PrognoseGruppe ist eine Quelle oder Verkehrsklasse.
type PrognoseGruppe struct {
	Name   string          `json:"name"`
	Stufen []PrognoseStufe `json:"stufen"`
}

// Prognosen ist die Antwort für einen Tag.
type Prognosen struct {
	Tag     string           `json:"tag"`
	Fahrten int              `json:"fahrten"` // in der Stichprobe
	Gesamt  []PrognoseStufe  `json:"gesamt"`
	Quellen []PrognoseGruppe `json:"quellen"`
	Verkehr []PrognoseGruppe `json:"verkehr"`
}

type prognoseSumme struct {
	n, genau1, genau3, ohne int
	abw, neigung            float64
}

func (s *prognoseSumme) nimm(fehler float64, ohne bool) {
	s.n++
	s.abw += math.Abs(fehler)
	s.neigung += fehler
	if math.Abs(fehler) <= 1 {
		s.genau1++
	}
	if math.Abs(fehler) <= 3 {
		s.genau3++
	}
	if ohne {
		s.ohne++
	}
}

func (s prognoseSumme) stufe(vor int) PrognoseStufe {
	if s.n == 0 {
		return PrognoseStufe{VorMin: vor}
	}
	n := float64(s.n)
	return PrognoseStufe{VorMin: vor, Halte: s.n, Abw: runde(s.abw / n), Genau1: runde(100 * float64(s.genau1) / n), Genau3: runde(100 * float64(s.genau3) / n),
		Neigung: runde(s.neigung / n), OhneVorh: runde(100 * float64(s.ohne) / n)}
}

type prognoseSpeicher struct {
	mu sync.Mutex
	m  map[string]gemerkt[*Prognosen]

	gleiche rechnungen[string, *Prognosen]
}

// Prognosen wertet einen Tag (JJJJ-MM-TT) aus.
func (a *Auskunft) Prognosen(ctx context.Context, tag string) (*Prognosen, error) {
	t, err := time.Parse(time.DateOnly, tag)
	if err != nil {
		return nil, EingabeFehler{fmt.Errorf("Der Tag %q ist kein Datum. Form wie 2026-10-09 verwenden.", tag)}
	}
	a.mu.RLock()
	p := a.p
	a.mu.RUnlock()
	if p == nil {
		return nil, ErrNichtBereit
	}
	d := DatumAus(t)
	if err := p.Gueltig(d); err != nil {
		return nil, EingabeFehler{err}
	}
	schluessel := fmt.Sprintf("%s|%s|%v|%d", p.kennung(), tag, a.e.PrognoseStufenMin, a.e.PrognoseStichprobe)
	return merke(ctx, a, p, &a.prognose.gleiche, schluessel, false, func() (gemerkt[*Prognosen], bool) {
		a.prognose.mu.Lock()
		defer a.prognose.mu.Unlock()
		x, ok := a.prognose.m[schluessel]
		return x, ok
	}, func(x gemerkt[*Prognosen]) {
		a.prognose.mu.Lock()
		defer a.prognose.mu.Unlock()
		if a.prognose.m == nil {
			a.prognose.m = map[string]gemerkt[*Prognosen]{}
		}
		a.prognose.m[schluessel] = x
	}, func(ctx context.Context) (*Prognosen, error) { return a.rechnePrognosen(ctx, p, d) })
}

func (a *Auskunft) rechnePrognosen(ctx context.Context, p *Fahrplan, d Datum) (*Prognosen, error) {
	z, err := a.ganzerTag(ctx, p, d)
	if err != nil {
		return nil, err
	}
	basis := d.Basis(p.Zone)
	var mit []int32
	for _, f := range p.Aktiv(d) {
		if !p.Fahrten[f].OhneSollzeiten && z.QuelleVon(f) != "" {
			mit = append(mit, f)
		}
	}
	schritt := max(1, (len(mit)+a.e.PrognoseStichprobe-1)/a.e.PrognoseStichprobe)
	stufen := a.e.PrognoseStufenMin
	gesamt := make([]prognoseSumme, len(stufen))
	jeQuelle, jeVerkehr := map[string][]prognoseSumme{}, map[string][]prognoseSumme{}
	var ist, vorher Lage
	fahrten := 0
	for k := 0; k < len(mit); k += schritt {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		f := mit[k]
		z.Lage(p, f, basis, Ist, &ist)
		if ist.Ausgefallen || !ist.Echtzeit {
			continue
		}
		fahrten++
		q, v := z.QuelleVon(f), Verkehrsklasse(p.Linien[p.Fahrten[f].Linie].Typ)
		if jeQuelle[q] == nil {
			jeQuelle[q] = make([]prognoseSumme, len(stufen))
		}
		if jeVerkehr[v] == nil {
			jeVerkehr[v] = make([]prognoseSumme, len(stufen))
		}
		for i := 1; i < len(ist.Bedient); i++ {
			if ist.AnAus[i] || ist.an[i] == keinWert {
				continue // ohne eigene Ist-Angabe am Halt gibt es nichts zu vergleichen
			}
			for j, vor := range stufen {
				wissen := ist.An[i] - int64(vor)*60
				z.Lage(p, f, basis, uint32(wissen), &vorher)
				fehler := float64(vorher.An[i]-ist.An[i]) / 60
				ohne := !vorher.Echtzeit
				gesamt[j].nimm(fehler, ohne)
				jeQuelle[q][j].nimm(fehler, ohne)
				jeVerkehr[v][j].nimm(fehler, ohne)
			}
		}
	}
	aus := &Prognosen{Tag: d.String(), Fahrten: fahrten, Quellen: []PrognoseGruppe{}, Verkehr: []PrognoseGruppe{}}
	for j, vor := range stufen {
		aus.Gesamt = append(aus.Gesamt, gesamt[j].stufe(vor))
	}
	gruppen := func(m map[string][]prognoseSumme) []PrognoseGruppe {
		var g []PrognoseGruppe
		for name, s := range m {
			x := PrognoseGruppe{Name: name}
			for j, vor := range stufen {
				x.Stufen = append(x.Stufen, s[j].stufe(vor))
			}
			if x.Stufen[0].Halte >= a.e.PrognoseMinHalte {
				g = append(g, x)
			}
		}
		slices.SortFunc(g, func(a, b PrognoseGruppe) int {
			return cmp.Or(cmp.Compare(b.Stufen[0].Halte, a.Stufen[0].Halte), cmp.Compare(a.Name, b.Name))
		})
		return g
	}
	aus.Quellen, aus.Verkehr = gruppen(jeQuelle), gruppen(jeVerkehr)
	return aus, nil
}
