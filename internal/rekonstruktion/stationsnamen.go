package rekonstruktion

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"
)

// Stationsnamen der Auswertungen: Verbünde nennen Halte oft ohne die Stadt, „Marienplatz“ gibt es in München, Stuttgart
// und Ingolstadt. In den Fakten steht dann „Marienplatz (München)“, sonst mischten sich die Zahlen verschiedener Städte.
// Tafel, Karte und Fahrten zeigen weiter den Namen aus dem Fahrplan.

// Große Bahnhöfe bestehen im Fahrplan aus mehreren Halten: Die S-Bahnen halten an „Frankfurt (Main) Hauptbahnhof tief“, die
// Stadtbahnen an „Köln Dom/Hbf“. In den Fakten und auf der Tafel gehören sie zum Bahnhof (nebenhalte).

// gleicherOrtMeter: Stationen gleichen Namens, die höchstens so weit auseinander liegen, sind derselbe Ort, auch wenn
// eine Gemeindegrenze zwischen ihnen verläuft.
const gleicherOrtMeter = 1000

// ausland steht statt der Gemeinde an einer Station außerhalb der Gemeindegrenzen.
const ausland = "Ausland"

// stationsnamen sind die Namen zu einem Fahrplan.
type stationsnamen struct {
	p    *Fahrplan
	name map[int32]string    // Station → Name in den Fakten, nur wo er vom Fahrplan abweicht
	zu   map[string][]int32  // Name in den Fakten → Stationen, für mehrdeutige Namen und Bahnhöfe mit Nebenhalten
	aus  map[string][]string // mehrdeutiger Name im Fahrplan → seine Namen in den Fakten
	wort map[string]int32    // Bahnhöfe mit Zügen oder S-Bahnen nach den Wörtern ihres Namens (wortSchluessel)
	kurz map[string]int32    // dasselbe ohne Zusätze in Klammern („Münster (Westf) Hbf“); -1: in mehreren Städten
}

// wortSchluessel fasst Schreibweisen eines Bahnhofs zusammen: „Mainz Hbf“ und „Mainz, Hauptbahnhof“, „Berlin
// Hauptbahnhof“ und „S+U Berlin Hauptbahnhof“, „Kassel-Wilhelmshöhe“ und „Kassel Bahnhof Wilhelmshöhe“. Andere Quellen
// der Bahn, etwa die der Aufzüge, nennen Bahnhöfe anders als DELFI (#87). Leer: nichts, was den Bahnhof unterscheidet.
func wortSchluessel(woerter ...string) string {
	var w []string
	for _, x := range woerter {
		if x != "bahnhof" && !ohneBedeutung[x] && !slices.Contains(w, x) {
			w = append(w, x)
		}
	}
	slices.Sort(w)
	return strings.Join(w, " ")
}

// merkeWoerter trägt die Bahnhöfe nach ihren Wörtern ein, auch mit denen der Stadt, wenn der Name sie nicht nennt
// („Hauptbahnhof“ in Stuttgart). Tragen mehrere dieselben Wörter, gilt der mit den meisten Zügen.
func (x *stationsnamen) merkeWoerter(bahn []int32, gemeinde func(lat, lon float64) string) {
	x.wort, x.kurz = map[string]int32{}, map[string]int32{}
	setze := func(k string, s int32) {
		if alt, ok := x.wort[k]; k != "" && (!ok || bahn[s] > bahn[alt]) {
			x.wort[k] = s
		}
	}
	setzeKurz := func(k string, s int32) {
		alt, ok := x.kurz[k]
		switch {
		case k == "" || ok && alt < 0:
		case ok && x.p.abstand(alt, s) > 5*gleicherOrtMeter:
			x.kurz[k] = -1
		case !ok || bahn[s] > bahn[alt]:
			x.kurz[k] = s
		}
	}
	for s, n := range bahn {
		if n == 0 {
			continue
		}
		h := x.p.Halte[s]
		w := woerter(h.Name)
		setze(wortSchluessel(w...), int32(s))
		setzeKurz(wortSchluessel(woerter(ohneKlammern(h.Name))...), int32(s))
		if stadt, _, _ := strings.Cut(gemeinde(h.Lat, h.Lon), " ("); stadt != "" && !traegtStadt(h.Name, stadt) {
			setze(wortSchluessel(append(woerter(stadt), w...)...), int32(s))
			setzeKurz(wortSchluessel(append(woerter(stadt), woerter(ohneKlammern(h.Name))...)...), int32(s))
		}
	}
}

// benenneStationen baut die Stationsnamen zu p, sobald die Gemeinden geladen sind; nil: ohne Gemeinden. Der
// Faktenschreiber ruft das vor jeder Runde auf (rund 1 s je Fahrplan), alle anderen lesen den Stand.
func (a *Auskunft) benenneStationen(p *Fahrplan) *stationsnamen {
	alt := a.stationen.Load()
	if alt != nil && alt.p == p {
		return alt
	}
	g := a.gemeinden.Load()
	if g == nil {
		return nil
	}
	x := baueStationsnamen(p, *g, float64(a.e.BahnhofUmkreis))
	neu := false // sonst gilt p nicht, oder jemand anderes war schneller
	a.legeFuer(p, func() { neu = a.stationen.CompareAndSwap(alt, x) })
	if !neu {
		return x
	}
	a.BeiwerkNeu()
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
	if s, ok := a.bahnhofNachWoertern(p, name); ok {
		return a.stationenMitNamen(p, a.stationen.Load().von(p, s))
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
	if x := a.stationen.Load(); x != nil && x.zu[name] == nil {
		if s, ok := a.bahnhofNachWoertern(x.p, name); ok {
			return []string{name, x.von(x.p, s)}
		}
	}
	return []string{name}
}

// bahnhofNachWoertern findet den Bahnhof zu einem Namen, den der Fahrplan so nicht kennt („Mainz Hbf“).
func (a *Auskunft) bahnhofNachWoertern(p *Fahrplan, name string) (int32, bool) {
	x := a.stationen.Load()
	if x == nil || x.p != p {
		return 0, false
	}
	if idx := p.index(); idx != nil && len(idx.orteMitNamen(p, name)) > 0 {
		return 0, false
	}
	if s, ok := x.wort[wortSchluessel(woerter(name)...)]; ok {
		return s, true
	}
	s, ok := x.kurz[wortSchluessel(woerter(ohneKlammern(name))...)]
	return s, ok && s >= 0
}

var klammern = regexp.MustCompile(`\([^()]*\)`)

func ohneKlammern(name string) string { return klammern.ReplaceAllString(name, " ") }

// StationenZu liefert zu einem Namen aus den Fakten die Namen im Fahrplan und die IDs der Stationen; ohne IDs steht der
// Name so im Fahrplan und meint alle Stationen, die ihn tragen.
func (a *Auskunft) StationenZu(name string) (namen, ids []string) {
	x := a.stationen.Load()
	if x == nil || len(x.zu[name]) == 0 {
		return []string{name}, nil
	}
	for _, s := range x.zu[name] {
		if n := x.p.Halte[s].Name; !slices.Contains(namen, n) {
			namen = append(namen, n)
		}
		ids = append(ids, x.p.Halte[s].ID)
	}
	return namen, ids
}

// baueStationsnamen sucht Namen, die Stationen in mehreren Gemeinden tragen. gemeinde liefert die Gemeinde einer Stelle
// (leer oder „unbekannt“ außerhalb Deutschlands), bahnhofMeter der Umkreis für Nebenhalte (0: keine).
func baueStationsnamen(p *Fahrplan, gemeinde func(lat, lon float64) string, bahnhofMeter float64) *stationsnamen {
	x := &stationsnamen{p: p, name: map[int32]string{}, zu: map[string][]int32{}, aus: map[string][]string{}}
	bedient := make([]bool, len(p.Halte))
	for _, h := range p.HaltIdx {
		bedient[ort(p, h)] = true
	}
	neben := p.nebenhalte(bedient, gemeinde, bahnhofMeter)
	gleich := map[string][]int32{}
	for s, b := range bedient {
		if _, n := neben[int32(s)]; b && !n && p.Halte[s].Name != "" {
			gleich[p.Halte[s].Name] = append(gleich[p.Halte[s].Name], int32(s))
		}
	}
	vergeben := map[string]bool{} // Namen mit Stadt, die schon jemand trägt
	for _, name := range slices.Sorted(maps.Keys(gleich)) {
		stationen := gleich[name]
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
		for _, g := range slices.Sorted(maps.Keys(orte)) { // sortiert, damit dieselben Halte bei jedem Laden gleich heißen
			st, n := orte[g], name
			var mit []int32
			if traeger != 1 || g != eigene {
				ort := strings.NewReplacer(" (", ", ", ")", "").Replace(g)
				n = name + " (" + ort + ")"
				// Heißt ein anderer Halt im Fahrplan schon so, gehört er dazu, wenn er in derselben Stadt liegt (dort steht jeder
				// Name einmal); sonst bekommt dieser einen Namen, den es noch nicht gibt, statt mit ihm zusammenzufallen.
				for i := 2; vergeben[n] || len(gleich[n]) > 0; i++ {
					if !vergeben[n] && !slices.ContainsFunc(gleich[n], func(s int32) bool { return gemeinde(p.Halte[s].Lat, p.Halte[s].Lon) != g }) {
						mit = gleich[n]
						break
					}
					n = fmt.Sprintf("%s (%s, %d)", name, ort, i)
				}
				vergeben[n] = true
				for _, s := range st {
					x.name[s] = n
				}
			}
			st = append(slices.Clone(st), mit...)
			slices.Sort(st)
			x.zu[n] = st
			x.aus[name] = append(x.aus[name], n)
		}
		slices.Sort(x.aus[name])
	}
	for s, bahnhof := range neben {
		for { // Nebenhalt eines Nebenhalts („Heilbronn Hbf/Willy-Brandt-Pl. (Steig A)“): bis zum Bahnhof selbst
			b, ok := neben[bahnhof]
			if !ok {
				break
			}
			bahnhof = b
		}
		n := x.von(p, bahnhof)
		x.name[s] = n
		if x.zu[n] == nil { // sonst stehen die Stationen des Bahnhofs schon da
			x.zu[n] = slices.Clone(gleich[n])
		}
		x.zu[n] = append(x.zu[n], s)
		if alt := p.Halte[s].Name; !slices.Contains(x.aus[alt], n) {
			if len(x.aus[alt]) == 0 && len(gleich[alt]) > 0 { // denselben Namen gibt es auch als eigenen Halt
				x.aus[alt] = append(x.aus[alt], alt)
			}
			x.aus[alt] = append(x.aus[alt], n)
			slices.Sort(x.aus[alt])
		}
	}
	for n := range x.zu {
		slices.Sort(x.zu[n])
	}
	x.merkeWoerter(p.halteJe(bedient, "zug", "sbahn"), gemeinde)
	return x
}

// halteJe zählt je Station die Halte der Fahrten in diesen Verkehrsklassen; Fahrten mit gleichem Inhalt zählen einmal, das
// genügt für den Vergleich.
func (p *Fahrplan) halteJe(bedient []bool, klassen ...string) []int32 {
	n := make([]int32, len(p.Halte))
	for f := range p.Fahrten {
		if f > 0 && p.Start[f] == p.Start[f-1] || !slices.Contains(klassen, Verkehrsklasse(p.Linien[p.Fahrten[f].Linie].Typ)) {
			continue
		}
		for _, h := range p.HaltIdx[p.Start[f]:p.Ende[f]] {
			if o := ort(p, h); bedient[o] {
				n[o]++
			}
		}
	}
	return n
}

// nebenhalte findet zu Bahnhöfen mit Zügen die Halte, die zu ihnen gehören, und liefert je Halt die Station des Bahnhofs:
// höchstens meter entfernt, seltener von Zügen bedient, „Bahnhof“ oder „Hauptbahnhof“ im Namen und sonst alle Wörter des
// Bahnhofs, außer denen seiner Stadt („HBF/Kirchenallee“ gehört zu „Hamburg Hbf“, „Göttingen Groner Tor“ nicht zu
// „Göttingen“).
func (p *Fahrplan) nebenhalte(bedient []bool, gemeinde func(lat, lon float64) string, meter float64) map[int32]int32 {
	aus := map[int32]int32{}
	if meter <= 0 {
		return aus
	}
	zuege := p.halteJe(bedient, "zug")
	jeName := map[string]int32{} // Züge aller Stationen eines Namens nahe beieinander wären genauer, der Name genügt
	var st []int32
	for s, b := range bedient {
		if b {
			st = append(st, int32(s))
			jeName[p.Halte[s].Name] += zuege[s]
		}
	}
	slices.SortFunc(st, func(a, b int32) int { return cmp.Or(cmp.Compare(p.Halte[a].Lat, p.Halte[b].Lat), cmp.Compare(a, b)) })
	for i, m := range st {
		if zuege[m] == 0 {
			continue
		}
		var kern []string // Wörter des Bahnhofs ohne die seiner Stadt
		for j := i; j >= 0 && (p.Halte[m].Lat-p.Halte[st[j]].Lat)*meterJeGrad <= meter; j-- {
			kern = p.pruefeNebenhalt(aus, m, st[j], kern, jeName, gemeinde, meter)
		}
		for j := i + 1; j < len(st) && (p.Halte[st[j]].Lat-p.Halte[m].Lat)*meterJeGrad <= meter; j++ {
			kern = p.pruefeNebenhalt(aus, m, st[j], kern, jeName, gemeinde, meter)
		}
	}
	return aus
}

// ohneBedeutung sind Wörter, die ein Halt weglassen darf: Kürzel der Berliner Haltestellennamen.
var ohneBedeutung = map[string]bool{"s": true, "u": true}

// pruefeNebenhalt trägt s in aus ein, wenn der Halt zum Bahnhof m gehört. kern merkt sich die Wörter von m (nil: noch nicht
// bestimmt), damit die Gemeinde nur für Bahnhöfe mit Nachbarn gesucht wird.
func (p *Fahrplan) pruefeNebenhalt(aus map[int32]int32, m, s int32, kern []string, jeName map[string]int32, gemeinde func(lat, lon float64) string, meter float64) []string {
	nm, ns := p.Halte[m].Name, p.Halte[s].Name
	if nm == ns || jeName[ns] >= jeName[nm] || p.abstand(m, s) > meter {
		return kern
	}
	im := woerter(ns)
	if !slices.ContainsFunc(im, func(w string) bool { return bahnhofsWoerter[w] }) {
		return kern
	}
	if kern == nil {
		kern = []string{}
		stadt := woerter(gemeinde(p.Halte[m].Lat, p.Halte[m].Lon))
		for _, w := range woerter(nm) {
			if !bahnhofsWoerter[w] && !ohneBedeutung[w] && !slices.Contains(stadt, w) {
				kern = append(kern, w)
			}
		}
	}
	for _, w := range kern {
		if !slices.Contains(im, w) {
			return kern
		}
	}
	// nennt der Halt einen anderen Bahnhof derselben Stadt („Holzkirchner Bahnhof“ neben „München Hbf“), gehört er nicht dazu
	if slices.Contains(woerter(nm), "hauptbahnhof") && !slices.Contains(im, "hauptbahnhof") {
		return kern
	}
	if alt, ok := aus[s]; !ok || p.abstand(m, s) < p.abstand(alt, s) {
		aus[s] = m
	}
	return kern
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
