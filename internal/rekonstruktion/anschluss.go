package rekonstruktion

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sort"
	"time"
)

// Anschlusssicherheit (V3): An einem Bahnhof gilt jedes Paar aus ankommender und abfahrender Fahrt als geplanter
// Umstieg, wenn laut Plan zwischen Ankunft und Abfahrt mindestens auskunft.anschluss_umstieg und höchstens
// auskunft.anschluss_fenster liegen (andere Fahrt, Verkehrsklassen aus auskunft.anschluss_verkehr). Er hielt,
// wenn nach Ist-Zeiten noch mindestens auskunft.anschluss_umstieg blieben und beide Züge fuhren.

// Anschluss ist ein Linienpaar an einem Bahnhof.
type Anschluss struct {
	Von        string  `json:"von"`         // ankommende Linie
	Herkunft   string  `json:"herkunft"`    // woher sie kommt (erster Halt)
	Nach       string  `json:"nach"`        // abfahrende Linie
	Ziel       string  `json:"ziel"`        // wohin sie fährt (letzter Halt)
	Geplant    int     `json:"geplant"`     // geplante Umstiege mit Echtzeit beider Züge
	Gehalten   int     `json:"gehalten"`    // davon hielten
	Ausfall    int     `json:"ausfall"`     // einer der Züge fiel aus oder hielt nicht
	PufferMin  float64 `json:"puffer_min"`  // Umstiegszeit laut Plan, Median
	VerlustMin float64 `json:"verlust_min"` // Median der Minuten, die bei gerissenen Umstiegen fehlten
}

// Anschluesse ist die Antwort für einen Bahnhof und Zeitraum.
type Anschluesse struct {
	Bahnhof    string      `json:"bahnhof"`
	Von        string      `json:"von"`
	Bis        string      `json:"bis"`
	UmstiegMin int         `json:"umstieg_min"`
	FensterMin int         `json:"fenster_min"`
	Geplant    int         `json:"geplant"`
	Gehalten   int         `json:"gehalten"`
	Ausfall    int         `json:"ausfall"`
	OhneDaten  int         `json:"ohne_daten"` // geplante Umstiege ohne Echtzeit eines Zuges
	Haeufig    []Anschluss `json:"haeufig"`    // die häufigsten Paare
	Wacklig    []Anschluss `json:"wacklig"`    // die unsichersten Paare mit mindestens auskunft.anschluss_mindestzahl
	Hinweise   []string    `json:"hinweise"`
}

type anschlussHalt struct {
	fahrt          int32
	linie, ort     string // Linie und Herkunft bzw. Ziel
	soll, ist      int64
	echtzeit, fuhr bool
}

// Anschluesse wertet die Umstiege am Bahnhof name von Tag von bis Tag bis (JJJJ-MM-TT) aus.
func (a *Auskunft) Anschluesse(ctx context.Context, name, von, bis string) (*Anschluesse, error) {
	a.mu.RLock()
	p := a.p
	a.mu.RUnlock()
	if p == nil {
		return nil, ErrNichtBereit
	}
	t0, err1 := time.Parse(time.DateOnly, von)
	t1, err2 := time.Parse(time.DateOnly, bis)
	if err1 != nil || err2 != nil || t1.Before(t0) {
		return nil, EingabeFehler{fmt.Errorf("Der Zeitraum %q bis %q passt nicht. Zwei Tage im Format 2026-10-09 angeben, der erste nicht nach dem zweiten.", von, bis)}
	}
	d0, d1 := DatumAus(t0), DatumAus(t1)
	if int(d1-d0)+1 > a.e.AnschlussMaxTage {
		d0 = d1 - Datum(a.e.AnschlussMaxTage-1)
	}
	station := map[int32]bool{}
	for _, s := range a.stationenMitNamen(p, name) {
		station[s] = true
	}
	if len(station) == 0 {
		return nil, EingabeFehler{fmt.Errorf("Den Bahnhof %q kennt der Fahrplan nicht. Den Namen aus der Suche wählen.", name)}
	}
	verkehr := map[string]bool{}
	for _, v := range a.e.AnschlussVerkehr {
		verkehr[v] = true
	}
	umstieg, fenster := int64(a.e.AnschlussUmstieg.D().Seconds()), int64(a.e.AnschlussFenster.D().Seconds())
	ant := &Anschluesse{Bahnhof: name, Von: d0.String(), Bis: d1.String(), UmstiegMin: int(umstieg / 60), FensterMin: int(fenster / 60), Haeufig: []Anschluss{}, Wacklig: []Anschluss{}, Hinweise: []string{}}
	type schluessel struct{ von, herkunft, nach, ziel string }
	paare := map[schluessel]*Anschluss{}
	puffer, verlust := map[schluessel][]float64{}, map[schluessel][]float64{}
	var l Lage
	for tag := d0; tag <= d1; tag++ {
		if p.Gueltig(tag) != nil {
			continue
		}
		z, err := a.tag(ctx, p, tag)
		if err != nil {
			return nil, err
		}
		basis := tag.Basis(p.Zone)
		var an, ab []anschlussHalt
		for _, f := range p.Aktiv(tag) {
			x := p.Fahrten[f]
			if x.OhneSollzeiten || !verkehr[Verkehrsklasse(p.Linien[x.Linie].Typ)] {
				continue
			}
			s, e := p.Positionen(f)
			pos := -1
			for i := s; i < e; i++ {
				if station[ort(p, p.HaltIdx[i])] {
					pos = int(i - s)
					break
				}
			}
			if pos < 0 {
				continue
			}
			z.Lage(p, f, basis, Ist, &l)
			k := s + int32(pos)
			fuhr := !l.Ausgefallen && l.Bedient[pos]
			linie := p.Linien[x.Linie].Name
			if pos > 0 {
				an = append(an, anschlussHalt{f, linie, p.Halte[ort(p, p.HaltIdx[s])].Name, basis + int64(p.An[k]), l.An[pos], l.Echtzeit, fuhr})
			}
			if k < e-1 {
				ab = append(ab, anschlussHalt{f, linie, p.Halte[ort(p, p.HaltIdx[e-1])].Name, basis + int64(p.Ab[k]), l.Ab[pos], l.Echtzeit, fuhr})
			}
		}
		sort.Slice(ab, func(i, j int) bool { return ab[i].soll < ab[j].soll })
		for _, x := range an {
			erst := sort.Search(len(ab), func(i int) bool { return ab[i].soll >= x.soll+umstieg })
			for _, y := range ab[erst:] {
				if y.soll > x.soll+fenster {
					break
				}
				if y.fahrt == x.fahrt || (y.linie == x.linie && y.ort == x.ort) {
					continue // sitzen bleiben oder dieselbe Linie zurück
				}
				ant.Geplant++
				k := schluessel{x.linie, x.ort, y.linie, y.ort}
				pa := paare[k]
				if pa == nil {
					pa = &Anschluss{Von: x.linie, Herkunft: x.ort, Nach: y.linie, Ziel: y.ort}
					paare[k] = pa
				}
				switch {
				case !x.fuhr || !y.fuhr:
					pa.Ausfall++
					ant.Ausfall++
				case !x.echtzeit || !y.echtzeit:
					ant.OhneDaten++
				default:
					pa.Geplant++
					puffer[k] = append(puffer[k], float64(y.soll-x.soll)/60)
					if y.ist-x.ist >= umstieg {
						pa.Gehalten++
						ant.Gehalten++
					} else {
						verlust[k] = append(verlust[k], float64(umstieg-(y.ist-x.ist))/60)
					}
				}
			}
		}
	}
	liste := make([]Anschluss, 0, len(paare))
	for k, pa := range paare {
		if v := quantilWert(puffer[k], .5); v != nil {
			pa.PufferMin = runde(*v)
		}
		if v := quantilWert(verlust[k], .5); v != nil {
			pa.VerlustMin = runde(*v)
		}
		liste = append(liste, *pa)
	}
	ant.Haeufig, ant.Wacklig = ordneAnschluesse(liste, a.e.AnschlussPaare, a.e.AnschlussMindestzahl)
	if ant.Geplant == 0 {
		ant.Hinweise = append(ant.Hinweise, "An diesem Bahnhof gab es im Zeitraum keine geplanten Umstiege zwischen den gewählten Verkehrsmitteln.")
	}
	return ant, nil
}

// ordneAnschluesse liefert die häufigsten und die unsichersten Paare, je höchstens n. Gleichstände entscheidet das
// Paar selbst (Von, Herkunft, Nach, Ziel), sonst hinge die Reihenfolge an der Reihenfolge der Map und wechselte bei
// gleicher Anfrage (Issue #27).
func ordneAnschluesse(liste []Anschluss, n, mindestzahl int) (haeufig, wacklig []Anschluss) {
	paar := func(x, y Anschluss) int {
		return cmp.Or(cmp.Compare(x.Von, y.Von), cmp.Compare(x.Herkunft, y.Herkunft), cmp.Compare(x.Nach, y.Nach), cmp.Compare(x.Ziel, y.Ziel))
	}
	slices.SortFunc(liste, func(x, y Anschluss) int {
		return cmp.Or(cmp.Compare(y.Geplant+y.Ausfall, x.Geplant+x.Ausfall), paar(x, y))
	})
	wacklig = []Anschluss{}
	for _, x := range liste {
		if x.Geplant+x.Ausfall >= mindestzahl && x.Gehalten < x.Geplant+x.Ausfall {
			wacklig = append(wacklig, x)
		}
	}
	anteil := func(x Anschluss) float64 { return float64(x.Gehalten) / float64(max(1, x.Geplant+x.Ausfall)) }
	slices.SortFunc(wacklig, func(x, y Anschluss) int {
		return cmp.Or(cmp.Compare(anteil(x), anteil(y)), cmp.Compare(y.Geplant+y.Ausfall, x.Geplant+x.Ausfall), paar(x, y))
	})
	return liste[:min(len(liste), n)], wacklig[:min(len(wacklig), n)]
}

// quantilWert liefert den Wert, unter dem der Anteil q der Werte liegt; ohne Werte nil.
func quantilWert(w []float64, q float64) *float64 {
	if len(w) == 0 {
		return nil
	}
	s := slices.Clone(w)
	slices.Sort(s)
	v := s[min(len(s)-1, int(q*float64(len(s))))]
	return &v
}
