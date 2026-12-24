package rekonstruktion

import (
	"cmp"
	"math"
	"slices"
	"strings"
)

// Stationsnamen der Auswertungen: Verbünde nennen Halte oft ohne die Stadt, „Marienplatz“ gibt es in München, Stuttgart
// und Ingolstadt. In den Fakten steht dann „Marienplatz (München)“, sonst mischten sich die Zahlen verschiedener Städte.
// Tafel, Karte und Fahrten zeigen weiter den Namen aus dem Fahrplan.

// gleicherOrtMeter: Stationen gleichen Namens, die höchstens so weit auseinander liegen, sind derselbe Ort, auch wenn
// eine Gemeindegrenze zwischen ihnen verläuft.
const gleicherOrtMeter = 1000

// ausland steht statt der Gemeinde an einer Station außerhalb der Gemeindegrenzen.
const ausland = "Ausland"

// stationsnamen sind die Namen zu einem Fahrplan.
type stationsnamen struct {
	p    *Fahrplan
	name map[int32]string    // Station → Name in den Fakten, nur wo er vom Fahrplan abweicht
	zu   map[string][]int32  // Name in den Fakten → Stationen, nur für mehrdeutige Namen
	aus  map[string][]string // mehrdeutiger Name im Fahrplan → seine Namen in den Fakten
}

// benenneStationen baut die Stationsnamen zu p, sobald die Gemeinden geladen sind; nil: ohne Gemeinden. Der
// Faktenschreiber ruft das vor jeder Runde auf (rund 1 s je Fahrplan), alle anderen lesen den Stand.
func (a *Auskunft) benenneStationen(p *Fahrplan) *stationsnamen {
	if x := a.stationen.Load(); x != nil && x.p == p {
		return x
	}
	g := a.gemeinden.Load()
	if g == nil {
		return nil
	}
	x := baueStationsnamen(p, *g)
	a.stationen.Store(x)
	a.log.Info("Gleichnamige Halte verschiedener Städte unterschieden", "namen", len(x.aus), "stationen", len(x.name))
	return x
}

// von liefert den Namen einer Station in den Fakten.
func (x *stationsnamen) von(p *Fahrplan, station int32) string {
	if x != nil && x.p == p {
		if n, ok := x.name[station]; ok {
			return n
		}
	}
	return p.Halte[station].Name
}

// stationenMitNamen liefert die Stationen zu einem Namen aus den Fakten oder dem Fahrplan. Ein mehrdeutiger Name ohne
// Stadt meint alle seine Stationen.
func (a *Auskunft) stationenMitNamen(p *Fahrplan, name string) []int32 {
	if x := a.stationen.Load(); x != nil && x.p == p {
		if s, ok := x.zu[name]; ok {
			return s
		}
	}
	mit := func(name string) (aus []int32) {
		if idx := p.index(); idx != nil {
			return idx.orteMitNamen(p, name)
		}
		for h := range p.Halte {
			if s := ort(p, int32(h)); s == int32(h) && p.Halte[s].Name == name {
				aus = append(aus, s)
			}
		}
		return aus
	}
	if s := mit(name); len(s) > 0 {
		return s
	}
	// „Marienplatz (München)“, solange die Namen zu einem neuen Fahrplan noch fehlen
	if i := strings.LastIndex(name, " ("); i > 0 && strings.HasSuffix(name, ")") {
		return mit(name[:i])
	}
	return nil
}

// NamenZu liefert die Namen, unter denen ein Halt in den Fakten steht: für einen mehrdeutigen Namen ohne Stadt (alte
// Links, Namen von Tafel und Karte) alle seine Städte.
func (a *Auskunft) NamenZu(name string) []string {
	if x := a.stationen.Load(); x != nil && x.zu[name] == nil && len(x.aus[name]) > 0 {
		return append([]string{name}, x.aus[name]...)
	}
	return []string{name}
}

// StationenZu liefert zu einem Namen aus den Fakten den Namen im Fahrplan und die IDs der Stationen; ohne IDs steht der
// Name so im Fahrplan und meint alle Stationen, die ihn tragen.
func (a *Auskunft) StationenZu(name string) (string, []string) {
	x := a.stationen.Load()
	if x == nil || len(x.zu[name]) == 0 {
		return name, nil
	}
	ids := make([]string, len(x.zu[name]))
	for i, s := range x.zu[name] {
		ids[i] = x.p.Halte[s].ID
	}
	return x.p.Halte[x.zu[name][0]].Name, ids
}

// baueStationsnamen sucht Namen, die Stationen in mehreren Gemeinden tragen. gemeinde liefert die Gemeinde einer Stelle
// (leer oder „unbekannt“ außerhalb Deutschlands).
func baueStationsnamen(p *Fahrplan, gemeinde func(lat, lon float64) string) *stationsnamen {
	x := &stationsnamen{p: p, name: map[int32]string{}, zu: map[string][]int32{}, aus: map[string][]string{}}
	bedient := make([]bool, len(p.Halte))
	for _, h := range p.HaltIdx {
		bedient[ort(p, h)] = true
	}
	gleich := map[string][]int32{}
	for s, b := range bedient {
		if b && p.Halte[s].Name != "" {
			gleich[p.Halte[s].Name] = append(gleich[p.Halte[s].Name], int32(s))
		}
	}
	for name, stationen := range gleich {
		if len(stationen) < 2 {
			continue
		}
		stadt := map[int32]string{}
		for _, s := range stationen {
			g := gemeinde(p.Halte[s].Lat, p.Halte[s].Lon)
			if g == "" || g == "unbekannt" {
				g = ausland
			}
			stadt[s] = g
		}
		orte := map[string][]int32{}
		for _, gruppe := range p.nachbarn(stationen, gleicherOrtMeter) {
			g := stadtDerGruppe(name, gruppe, stadt)
			orte[g] = append(orte[g], gruppe...)
		}
		if len(orte) < 2 {
			continue
		}
		// trägt der Name genau eine der Städte („Köln Hbf“), bleibt er dort, wie er ist
		eigene, traeger := "", 0
		for g := range orte {
			if traegtStadt(name, g) {
				eigene, traeger = g, traeger+1
			}
		}
		if traeger == 1 && len(orte[ausland]) > 0 { // „Augsburg, Fraunhoferstraße“ weit weg: falsche Koordinate
			orte[eigene] = append(orte[eigene], orte[ausland]...)
			delete(orte, ausland)
		}
		if len(orte) < 2 {
			continue
		}
		for g, st := range orte {
			n := name
			if traeger != 1 || g != eigene {
				n = name + " (" + strings.NewReplacer(" (", ", ", ")", "").Replace(g) + ")"
				for _, s := range st {
					x.name[s] = n
				}
			}
			slices.Sort(st)
			x.zu[n] = st
			x.aus[name] = append(x.aus[name], n)
		}
		slices.Sort(x.aus[name])
	}
	return x
}

// nachbarn teilt Stationen in Gruppen, in denen jede höchstens meter von einer anderen entfernt ist.
func (p *Fahrplan) nachbarn(stationen []int32, meter float64) [][]int32 {
	st := slices.Clone(stationen) // von Süd nach Nord: verglichen wird nur, was in der Breite nahe liegt
	slices.SortFunc(st, func(a, b int32) int { return cmp.Or(cmp.Compare(p.Halte[a].Lat, p.Halte[b].Lat), cmp.Compare(a, b)) })
	gruppe := make([]int, len(st))
	for i := range gruppe {
		gruppe[i] = i
	}
	var wurzel func(int) int
	wurzel = func(i int) int {
		if gruppe[i] != i {
			gruppe[i] = wurzel(gruppe[i])
		}
		return gruppe[i]
	}
	for i := range st {
		for j := i + 1; j < len(st) && (p.Halte[st[j]].Lat-p.Halte[st[i]].Lat)*meterJeGrad <= meter; j++ {
			if p.abstand(st[i], st[j]) <= meter {
				gruppe[wurzel(j)] = wurzel(i)
			}
		}
	}
	je := map[int][]int32{}
	for i, s := range st {
		je[wurzel(i)] = append(je[wurzel(i)], s)
	}
	aus := make([][]int32, 0, len(je))
	for _, g := range je {
		aus = append(aus, g)
	}
	return aus
}

const meterJeGrad = 111_320.0 // je Breitengrad

// abstand liefert die Entfernung zweier Halte in Metern (eben gerechnet, für kurze Wege).
func (p *Fahrplan) abstand(a, b int32) float64 {
	x, y := p.Halte[a], p.Halte[b]
	return math.Hypot((x.Lon-y.Lon)*meterJeGrad*math.Cos(x.Lat*math.Pi/180), (x.Lat-y.Lat)*meterJeGrad)
}

// stadtDerGruppe wählt die Stadt eines Orts, der über eine Gemeindegrenze reicht: die der Name trägt, sonst die mit den
// meisten Stationen, bei Gleichstand die erste im Alphabet.
func stadtDerGruppe(name string, gruppe []int32, stadt map[int32]string) string {
	zahl := map[string]int{}
	for _, s := range gruppe {
		zahl[stadt[s]]++
	}
	beste, wert := "", -1
	for g, n := range zahl {
		if g == ausland {
			n = 0
		} else if traegtStadt(name, g) {
			n += len(gruppe)
		}
		if n > wert || n == wert && g < beste {
			beste, wert = g, n
		}
	}
	return beste
}

// allgemeineWoerter beginnen viele Gemeindenamen; erst das nächste Wort unterscheidet sie.
var allgemeineWoerter = map[string]bool{"bad": true, "sankt": true, "st": true, "neu": true, "alt": true, "groß": true, "klein": true,
	"markt": true, "stadt": true, "hansestadt": true, "ober": true, "unter": true, "hohen": true}

// traegtStadt meldet, ob der Name eines Halts die Gemeinde nennt: „Frankfurt (Main) Hbf“ nennt „Frankfurt am Main“.
func traegtStadt(name, gemeinde string) bool {
	kern, _, _ := strings.Cut(gemeinde, " (")
	im := woerter(name)
	for _, w := range woerter(kern) {
		if !slices.ContainsFunc(im, func(x string) bool { return strings.HasPrefix(x, w) }) {
			return false
		}
		if !allgemeineWoerter[w] {
			return true
		}
	}
	return false
}
