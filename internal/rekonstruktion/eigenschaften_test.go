package rekonstruktion

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"log/slog"
	"maps"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
)

// Eigenschaften der Rekonstruktion an zufälligen kleinen Fahrten. Zwei Prüfungen in Folge fanden Fälle, in denen das Ergebnis
// daran hing, in welcher Reihenfolge oder in wie vielen Schritten ein Tag lädt; einzelne Beispiele decken das nicht ab.
//
// Mehr Fälle als im CI:  go test ./internal/rekonstruktion -run Eigenschaften -eigenschaften 2000000
// Ein Fall noch einmal:  go test ./internal/rekonstruktion -run Eigenschaften -eigenschaften-saat 4711
var (
	eigenschaftenFaelle = flag.Int("eigenschaften", 20_000, "so viele zufällige Fahrten prüft TestEigenschaftenDerRekonstruktion")
	eigenschaftenSaat   = flag.Uint64("eigenschaften-saat", 0, "prüft nur den Fall mit dieser Saat")
)

const (
	zfDelfi = "delfi_original_rt"
	zfVBB   = "vbb_rt"
	zfIRIS  = "iris"
)

// zufallsMeldung ist eine Meldung, wie sie eine Quelle zu einer Zeit liefert.
type zufallsMeldung struct {
	art    string // "halt": Fahrt f, Halt k; "iris"; "plan": Halt aus iris_plan; "status": Fahrt f; "zusatz": Status der zusätzlichen Fahrt; "zusatzhalt"
	quelle string
	f      int32 // 0: behaltene Fahrt, 1: dieselbe unter einem anderen Unternehmen
	k      int32
	t      uint32
	an, ab int32 // Verspätung in Sekunden, ohneZeit: keine
	st     uint8 // Halt-Status, bei status der Fahrtstatus
	seite  int   // IRIS: 0 Ankunft, 1 Abfahrt
	aus    bool  // IRIS: entfällt
}

func (m zufallsMeldung) String() string {
	d := func(v int32) string {
		if v == ohneZeit {
			return "-"
		}
		return fmt.Sprintf("%+d", v)
	}
	return fmt.Sprintf("%s %s f%d k%d t=%d an %s ab %s st %d seite %d aus %v", m.art, m.quelle, m.f, m.k, m.t%86400/60, d(m.an), d(m.ab), m.st, m.seite, m.aus)
}

// zufallsFall ist eine Fahrt mit zwei Kennungen und allen Meldungen zu ihr.
type zufallsFall struct {
	p         *Fahrplan
	f, d      int32  // die behaltene Fahrt und dieselbe unter einem anderen Unternehmen
	nummer    string // Zugnummer; auch die Kennung der zusätzlichen Fahrt
	h0, n     int32  // erster Halt und Zahl der Halte
	bekannt   []bool // Halte, die IRIS führt
	idx       irisVerzeichnis
	meldungen []zufallsMeldung
}

func leererZufallsplan(vorlage *Fahrplan) *Fahrplan {
	return &Fahrplan{Quelle: "q", Version: "v", Zone: vorlage.Zone, Kalender: vorlage.Kalender,
		Linien: []Linie{{ID: "L", Name: "RE1", Typ: 2}, {ID: "M", Name: "RE1", Typ: 2, Betreiber: "andere"}}}
}

// neuerZufallsfall legt eine zufällige Fahrt in p an und denkt sich Meldungen zu ihr aus.
func neuerZufallsfall(p *Fahrplan, r *rand.Rand) *zufallsFall {
	f := int32(len(p.Fahrten))
	z := &zufallsFall{p: p, f: f, d: f + 1, nummer: fmt.Sprint(1000 + f), h0: int32(len(p.Halte)), n: 2 + r.Int32N(5)}
	var halte, an, ab []int32
	var seq []uint32
	um := uhr(8, 0)
	for i := range z.n {
		p.Halte = append(p.Halte, Halt{ID: fmt.Sprintf("de:%s:%d", z.nummer, i), Name: fmt.Sprint(z.nummer, " ", i), Lat: 50 + float64(i)/10, Lon: 10, Station: -1})
		halte, seq, an = append(halte, z.h0+i), append(seq, uint32(i+1)), append(an, um)
		um += r.Int32N(3) * 60
		ab = append(ab, um)
		um += (3 + r.Int32N(12)) * 60
		z.bekannt = append(z.bekannt, r.IntN(4) > 0)
	}
	p.FuegeFahrt(Fahrt{ID: "F" + z.nummer, Linie: 0, Nummer: z.nummer}, halte, seq, an, ab)
	anD, abD := slices.Clone(an), slices.Clone(ab)
	if r.IntN(2) == 0 { // das andere Unternehmen nennt an Zwischenhalten andere Zeiten
		for i := 1; i < int(z.n)-1; i++ {
			anders := (r.Int32N(9) - 4) * 60
			anD[i], abD[i] = anD[i]+anders, abD[i]+anders
		}
	}
	p.FuegeFahrt(Fahrt{ID: "D" + z.nummer, Linie: 1, Nummer: z.nummer}, halte, seq, anD, abD)
	basis := testTag.Basis(p.Zone)
	for i := range z.n {
		if !z.bekannt[i] {
			continue
		}
		for _, soll := range slices.Compact([]int32{an[i], ab[i]}) {
			z.idx = append(z.idx, irisEintrag{irisSchluesselVon(z.nummer, (basis+int64(soll))/60), irisZiel{f: z.f, pos: i}})
		}
	}
	z.ordneIndex()
	// Meldungen: wenige Abrufzeiten, damit oft mehrere auf dieselbe fallen
	zeitpunkt := func() uint32 { return uint32(basis) + uint32(uhr(7, 0)) + uint32(r.IntN(26))*300 }
	verspaetet := func() int32 {
		switch r.IntN(8) {
		case 0:
			return ohneZeit
		case 1:
			return r.Int32N(90)*60 - 300
		}
		return r.Int32N(8) * 60
	}
	for range r.IntN(5) { // ein Abruf nennt mehrere Halte
		m := zufallsMeldung{art: "halt", quelle: zfDelfi, t: zeitpunkt()}
		if r.IntN(3) == 0 {
			m.quelle = zfVBB
		} else if r.IntN(4) == 0 {
			m.f = 1
		}
		for k := r.Int32N(z.n); k < z.n; k++ {
			x := m
			x.k, x.an, x.ab = k, verspaetet(), verspaetet()
			switch r.IntN(9) {
			case 0, 1:
				x.st, x.an, x.ab = 1, ohneZeit, ohneZeit
			case 2:
				x.st = 2
			}
			z.meldungen = append(z.meldungen, x)
			if r.IntN(4) == 0 {
				break
			}
		}
	}
	for range r.IntN(7) {
		k := r.Int32N(z.n)
		if !z.bekannt[k] {
			continue
		}
		m := zufallsMeldung{art: "iris", quelle: zfIRIS, k: k, t: zeitpunkt(), seite: r.IntN(2), an: ohneZeit, ab: ohneZeit, aus: r.IntN(2) == 0}
		if v := verspaetet(); !m.aus && m.seite == 0 {
			m.an = v
		} else if !m.aus {
			m.ab = v
		}
		z.meldungen = append(z.meldungen, m)
		if r.IntN(3) == 0 { // meist kommen beide Seiten zusammen
			m.seite = 1 - m.seite
			m.an, m.ab = m.ab, m.an
			z.meldungen = append(z.meldungen, m)
		}
	}
	for k, da := range z.bekannt {
		if da { // iris_plan kommt je Stunde und Bahnhof, oft nach den ersten Meldungen
			z.meldungen = append(z.meldungen, zufallsMeldung{art: "plan", quelle: zfIRIS, k: int32(k), t: zeitpunkt()})
		}
	}
	for range r.IntN(3) {
		z.meldungen = append(z.meldungen, zufallsMeldung{art: "status", quelle: zfDelfi, f: r.Int32N(4) / 3, t: zeitpunkt(), st: []uint8{0, 3, 3, 3}[r.IntN(4)]})
	}
	if r.IntN(4) == 0 {
		for range 1 + r.IntN(2) {
			z.meldungen = append(z.meldungen, zufallsMeldung{art: "zusatz", quelle: zfDelfi, t: zeitpunkt(), st: []uint8{1, 1, 3}[r.IntN(3)]})
		}
		for k := range z.n {
			if r.IntN(4) > 0 {
				z.meldungen = append(z.meldungen, zufallsMeldung{art: "zusatzhalt", quelle: zfDelfi, k: k, t: zeitpunkt(), an: r.Int32N(3) * 60})
			}
		}
	}
	return z
}

func (z *zufallsFall) ordneIndex() {
	slices.SortFunc(z.idx, func(a, b irisEintrag) int { return cmp.Compare(a.k, b.k) })
}

func (z *zufallsFall) fahrt(f int32) int32 {
	if f == 1 {
		return z.d
	}
	return z.f
}

// lade spielt Meldungen so ein, wie LadeEchtzeit es bei einem Aufruf tut: je Quelle alle neuen, DELFI vor VBB vor IRIS.
func (z *zufallsFall) lade(zl *Zeitleiste, ms []zufallsMeldung) {
	basis := testTag.Basis(z.p.Zone)
	a, _ := z.p.Positionen(z.f)
	wann := func(soll, v int32) int64 {
		if v == ohneZeit {
			return 0
		}
		return basis + int64(soll) + int64(v)
	}
	halte := func(quelle string, f int32) {
		var pos []int32
		var t []uint32
		var an, ab []int64
		var hst, fst []uint8
		for _, m := range ms {
			if m.art == "halt" && m.quelle == quelle && m.f == f {
				pos, t = append(pos, m.k), append(t, m.t)
				an, ab = append(an, wann(z.p.An[a+m.k], m.an)), append(ab, wann(z.p.Ab[a+m.k], m.ab))
				hst, fst = append(hst, m.st), append(fst, 0)
			}
		}
		if len(pos) > 0 {
			zl.FuegePositionen(z.p, quelle, z.fahrt(f), pos, t, an, ab, hst, fst)
		}
	}
	halte(zfDelfi, 0)
	halte(zfDelfi, 1)
	je, zusatz := map[int32][]statusWechsel{}, map[string][]statusWechsel{}
	var zh []zusatzMeldung
	var iris []irisZeile
	var plan []irisGeplantZeile
	for _, m := range ms {
		switch m.art {
		case "status":
			je[z.fahrt(m.f)] = append(je[z.fahrt(m.f)], statusWechsel{m.t, m.st})
		case "zusatz":
			zusatz[z.nummer] = append(zusatz[z.nummer], statusWechsel{m.t, m.st})
		case "zusatzhalt":
			zh = append(zh, zusatzMeldung{z.nummer, zusatzHalt{uint32(m.k), stationsTeil(z.p.Halte[z.h0+m.k].ID)}, zusatzSoll{m.t, (basis + int64(z.p.Ab[a+m.k]+m.an)) / 60}})
		case "iris":
			soll, v := z.p.An[a+m.k], m.an
			if m.seite == 1 {
				soll, v = z.p.Ab[a+m.k], m.ab
			}
			iris = append(iris, irisZeile{zug: z.nummer, soll: basis + int64(soll), ist: wann(soll, v), t: m.t, abfahrt: m.seite == 1, ausfall: m.aus})
		case "plan":
			plan = append(plan, irisGeplantZeile{z.nummer, basis + int64(z.p.An[a+m.k]), basis + int64(z.p.Ab[a+m.k])})
		}
	}
	zl.fuegeFahrtStatus(z.p, zfDelfi, je, zusatz, zh)
	halte(zfVBB, 0)
	zl.fuegeIRIS(z.p, zfIRIS, z.idx, iris)
	zl.fuegeIRISGeplant(zfIRIS, z.idx, plan)
}

func (z *zufallsFall) leer() *Zeitleiste {
	zl := NeueZeitleiste(testTag)
	zl.SetzeVorrang([]string{zfDelfi, zfVBB, zfIRIS})
	zl.setzeDoppelte(z.p, map[int32][]int32{z.f: {z.d}})
	return zl
}

// sicht nennt alles, was Tafel, Karte, Reise und Fakten aus der Fahrt lesen, zu mehreren Wissensständen.
func (z *zufallsFall) sicht(zl *Zeitleiste) string {
	var b strings.Builder
	var l Lage
	basis := testTag.Basis(z.p.Zone)
	for _, bis := range []uint32{uint32(basis) + uint32(uhr(7, 40)), uint32(basis) + uint32(uhr(8, 20)), Ist} {
		zl.Lage(z.p, z.f, basis, bis, &l)
		fmt.Fprintf(&b, "bis %d: Echtzeit %v, ausgefallen %v;", bis%86400/60, l.Echtzeit, l.Ausgefallen)
		a, _ := z.p.Positionen(z.f)
		for i := range l.An {
			t0, ok := l.ErsteAbweichung(i, 60)
			fmt.Fprintf(&b, " [%+d %+d gilt %v an %v ab %v seit %d %v]", l.An[i]-basis-int64(z.p.An[a+int32(i)]), l.Ab[i]-basis-int64(z.p.Ab[a+int32(i)]), l.Bedient[i], !l.AnAus[i], !l.AbAus[i], t0%86400/60, ok)
		}
		b.WriteByte('\n')
	}
	fmt.Fprintf(&b, "Quelle %q, Echtzeit %v", zl.QuelleVon(z.f), zl.HatEchtzeit(z.f))
	return b.String()
}

// pruefe liefert die erste verletzte Eigenschaft, leer: alle gelten.
func (z *zufallsFall) pruefe(r *rand.Rand) string {
	ganz := z.leer()
	z.lade(ganz, z.meldungen)
	soll := z.sicht(ganz)
	vergleiche := func(was string, zl *Zeitleiste) string {
		if s := z.sicht(zl); s != soll {
			return fmt.Sprintf("%s\nam Stück:\n%s\nso:\n%s", was, soll, s)
		}
		return ""
	}
	// in Schritten geladen, nach der Zeit und in einer anderen Reihenfolge derselben Zeit
	gemischt := slices.Clone(z.meldungen)
	r.Shuffle(len(gemischt), func(i, j int) { gemischt[i], gemischt[j] = gemischt[j], gemischt[i] })
	anders := z.leer()
	z.lade(anders, gemischt)
	if s := vergleiche("andere Reihenfolge derselben Meldungen", anders); s != "" {
		return s
	}
	slices.SortStableFunc(gemischt, func(a, b zufallsMeldung) int { return int(int64(a.t) - int64(b.t)) })
	schritte := z.leer()
	for rest := gemischt; len(rest) > 0; {
		n := 1 + r.IntN(len(rest))
		z.lade(schritte, rest[:n])
		rest = rest[n:]
	}
	if s := vergleiche("in Schritten geladen", schritte); s != "" {
		return s
	}
	ganz.Abschliessen()
	if s := vergleiche("abgeschlossen", ganz); s != "" {
		return s
	}
	return z.pruefeInhalt(ganz)
}

// pruefeInhalt prüft den Endstand gegen die Meldungen selbst.
func (z *zufallsFall) pruefeInhalt(zl *Zeitleiste) string {
	basis := testTag.Basis(z.p.Zone)
	a, _ := z.p.Positionen(z.f)
	var l Lage
	zl.Lage(z.p, z.f, basis, Ist, &l)
	traeger := zl.traeger(z.f) // unter dieser Kennung zählen die Angaben zu Halten
	quelle := zl.quelleDirekt(traeger)
	n := int(z.n)
	streicht, war := make([]bool, n), make([]bool, n)
	streichtIRIS, zusatz := false, false
	type stimme struct { // eine Quelle zu einer Seite eines Halts
		iris  bool
		k     int32
		seite int
	}
	letzte := map[stimme]uint32{}
	da := map[stimme]bool{}    // nach ihrer letzten Meldung war das Fahrzeug dort; von mehreren zur selben Zeit nach allen
	eine := map[stimme]bool{}  // nach mindestens einer davon
	var status, fahrend uint32 // letzter Status der ganzen Fahrt, letzte Meldung, die sie fahren lässt
	erstesAus := uint32(0)
	faelltAus := true
	for _, m := range z.meldungen {
		switch {
		case m.art == "zusatz":
			zusatz = true
		case m.art == "status":
			if m.t > status {
				status, faelltAus = m.t, true
			}
			if m.t == status && m.st != 3 {
				faelltAus = false
			}
			if m.st == 3 && (erstesAus == 0 || m.t < erstesAus) {
				erstesAus = m.t
			}
		}
		if m.art != "iris" && (m.art != "halt" || z.fahrt(m.f) != traeger || m.quelle != quelle) {
			continue
		}
		streichtIRIS = streichtIRIS || m.aus
		if m.aus || m.art == "halt" && m.st == 1 {
			streicht[m.k] = true
		}
		if !m.aus {
			fahrend = max(fahrend, m.t)
		}
		for seite, v := range [2]int32{m.an, m.ab} {
			if m.st != 0 || v == ohneZeit || m.k == 0 && seite == 0 { // am ersten Halt zählt erst die Abfahrt
				continue
			}
			soll := [2]int32{z.p.An[a+m.k], z.p.Ab[a+m.k]}[seite]
			x, jetzt := stimme{m.art == "iris", m.k, seite}, basis+int64(soll)+int64(v) <= int64(m.t)
			if m.t > letzte[x] {
				letzte[x], da[x], eine[x] = m.t, jetzt, jetzt
			} else if m.t == letzte[x] {
				da[x], eine[x] = da[x] && jetzt, eine[x] || jetzt
			}
		}
	}
	irgendwo := false
	for x, w := range da {
		if w {
			war[x.k] = true
		}
	}
	for _, w := range eine {
		irgendwo = irgendwo || w
	}
	// Ein Ausfall der ganzen Fahrt gilt, wenn der Zug noch nirgends war, danach nichts mehr kommt und IRIS nichts streicht.
	if fremdeLaeufeErlaubt && status > 0 && faelltAus && !zusatz && !irgendwo && fahrend < erstesAus && !l.Ausgefallen &&
		!slices.ContainsFunc(l.iris, func(x [2]uint8) bool { return x[0] == 2 || x[1] == 2 }) {
		return "Der Ausfall der ganzen Fahrt gilt nicht\n" + z.sicht(zl)
	}
	davor := int64(0)
	for i := range n {
		// Ein Halt, an dem das Fahrzeug war und den niemand streicht, bleibt. Führt IRIS ihn nicht und streicht IRIS die Halte
		// daneben, fällt er mit ihnen aus.
		if fremdeLaeufeErlaubt && war[i] && !streicht[i] && !l.Bedient[i] && !(streichtIRIS && !z.bekannt[i]) {
			return fmt.Sprintf("Halt %d war erreicht und fällt trotzdem aus\n%s", i, z.sicht(zl))
		}
		if l.Bedient[i] {
			if l.An[i] < davor || l.Ab[i] < l.An[i] {
				return fmt.Sprintf("Zeiten laufen rückwärts an Halt %d\n%s", i, z.sicht(zl))
			}
			davor = l.Ab[i]
		}
	}
	// Der Vorlauf beginnt erst, als die Fahrt an dem Halt so abwich wie am Ende: Eine Prognose, die nicht galt, zählt nicht.
	// Geprüft sind Verspätungen; eine Verfrühung gilt nur, soweit der Zug vom Halt davor schon weg sein kann. Ausgenommen ist, was die
	// Meldungen selbst offen lassen: zwei verschiedene zum selben Halt zur selben Zeit und eine Prognose zu
	// einer Seite, die IRIS da noch streicht.
	widerspruch := map[[2]uint32]int{}
	for _, m := range z.meldungen {
		if m.art == "halt" {
			widerspruch[[2]uint32{uint32(m.k), m.t}]++
		}
	}
	for i := range n {
		if !l.Bedient[i] || i > 0 && l.AnAus[i] {
			continue
		}
		var dann Lage
		if t0, ok := l.ErsteAbweichung(i, 60); ok && t0 > uint32(basis) && widerspruch[[2]uint32{uint32(i), t0}] < 2 {
			if zl.Lage(z.p, z.f, basis, t0, &dann); fremdeLaeufeErlaubt && dann.Bedient[i] && !dann.AnAus[i] && !dann.AbAus[i] && l.plus[i] >= 60 && dann.plus[i] < 60 {
				return fmt.Sprintf("Halt %d kündigt um %d an, was da nicht galt: %+d, am Ende %+d\n%s", i, (int64(t0)-basis)/60, dann.plus[i], l.plus[i], z.sicht(zl))
			}
		}
	}
	// Ein gestrichener Halt gibt seine Verspätung nicht weiter: Mit jeder anderen dort ist der Rest der Fahrt derselbe.
	x := *z
	x.meldungen = slices.Clone(z.meldungen)
	geaendert := false
	for i, m := range x.meldungen {
		if m.art != "halt" && m.art != "iris" || l.st[m.k] != 1 && l.iris[m.k] != [2]uint8{2, 2} {
			continue
		}
		for _, v := range []*int32{&x.meldungen[i].an, &x.meldungen[i].ab} {
			if *v != ohneZeit {
				*v, geaendert = *v+1020, true
			}
		}
	}
	if !geaendert || !fremdeLaeufeErlaubt {
		return ""
	}
	y := x.leer()
	x.lade(y, x.meldungen)
	var m Lage
	y.Lage(z.p, z.f, basis, Ist, &m)
	for i := range n {
		if l.Bedient[i] != m.Bedient[i] || l.Bedient[i] && (l.An[i] != m.An[i] || l.Ab[i] != m.Ab[i]) {
			return fmt.Sprintf("Die Verspätung eines gestrichenen Halts wirkt an Halt %d\n%s\nmit anderer Verspätung dort:\n%s", i, z.sicht(zl), z.sicht(y))
		}
	}
	return ""
}

func TestEigenschaftenDerRekonstruktion(t *testing.T) {
	vorlage := testPlan(t)
	// Andere Läufe unter derselben Kennung erkennt laufVon an den Zeiten aller Halte, auch später gestrichener; dafür gibt es
	// eigene Tests.
	defer func(alt bool) { fremdeLaeufeErlaubt = alt }(fremdeLaeufeErlaubt)
	von, bis := uint64(1), uint64(*eigenschaftenFaelle)
	if testing.Short() {
		bis /= 10
	}
	if *eigenschaftenSaat > 0 {
		von, bis = *eigenschaftenSaat, *eigenschaftenSaat
	}
	fehler := 0
	for saat := von; saat <= bis && fehler < 3; saat++ {
		z := neuerZufallsfall(leererZufallsplan(vorlage), rand.New(rand.NewPCG(saat, 1)))
		fremdeLaeufeErlaubt = saat%2 == 0
		probe := func(ms []zufallsMeldung) string {
			x := *z
			x.meldungen = ms
			return x.pruefe(rand.New(rand.NewPCG(saat, 2)))
		}
		s := probe(z.meldungen)
		if s == "" {
			continue
		}
		fehler++
		// verkleinern: Meldungen weglassen, solange der Fall eine Eigenschaft verletzt
		ms := z.meldungen
		for i := 0; i < len(ms); {
			if x := slices.Delete(slices.Clone(ms), i, i+1); probe(x) != "" {
				ms, s = x, probe(x)
			} else {
				i++
			}
		}
		var liste []string
		for _, m := range ms {
			liste = append(liste, m.String())
		}
		a, e := z.p.Positionen(z.f)
		t.Errorf("Saat %d: %s\nSoll an %v ab %v, IRIS führt %v\n%s", saat, s, z.p.An[a:e], z.p.Ab[a:e], z.bekannt, strings.Join(liste, "\n"))
	}
}

// zufallsTag ist ein Tag mit vielen zufälligen Fahrten, dessen Meldungen nach und nach in ClickHouse kommen.
type zufallsTag struct {
	t       *testing.T
	ch      *datenbank.ClickHouse
	p       *Fahrplan
	faelle  []*zufallsFall
	doppelt map[int32][]int32
	offen   map[string][][]any
	altID   func(f int32) string // Kennung, unter der die Echtzeit eine Fahrt nennt
}

var zufallsPlan = Echtzeitplan{Quellen: []Echtzeitquelle{{Name: zfDelfi, Direkt: true}, {Name: zfIRIS, IRIS: true, Klassen: []string{"zug"}}}}

// neuerZufallstag überspringt den Test ohne FS_TEST_CLICKHOUSE.
func neuerZufallstag(t *testing.T, name string, fahrten int, r *rand.Rand) *zufallsTag {
	t.Helper()
	adresse := os.Getenv("FS_TEST_CLICKHOUSE")
	if adresse == "" {
		t.Skip("FS_TEST_CLICKHOUSE nicht gesetzt")
	}
	ctx := context.Background()
	es := einstellungen.Vorgaben().ClickHouse
	es.Adresse, es.Datenbank = adresse, name // eigene Datenbank
	ch, err := datenbank.Verbinde(ctx, es, os.Getenv("FS_TEST_CLICKHOUSE_PASSWORT"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ch.Schliesse() })
	for tab, bedingung := range map[string]string{"echtzeit_aenderung": "quelle != ''", "echtzeit_fahrt_aenderung": "quelle != ''", "iris_plan": "eva >= 0", "iris_aenderung": "eva >= 0",
		"gtfs_version": "quelle != ''", "gtfs_fahrt": "quelle != ''", "gtfs_fahrtinhalt": "quelle != ''", "gtfs_haltestelle": "quelle != ''", "gtfs_linie": "quelle != ''"} {
		if err := ch.Loesche(ctx, tab, bedingung); err != nil {
			t.Fatal(err)
		}
	}
	p := leererZufallsplan(testPlan(t))
	p.weicht = map[int32][]int32{}
	z := &zufallsTag{t: t, ch: ch, p: p, doppelt: map[int32][]int32{}, offen: map[string][][]any{}, altID: func(f int32) string { return p.Fahrten[f].ID }}
	for len(z.faelle) < fahrten {
		x := neuerZufallsfall(p, r)
		z.faelle = append(z.faelle, x)
		z.doppelt[x.f], p.weicht[x.d] = []int32{x.d}, []int32{x.f}
	}
	if fahrten > 0 {
		z.indexiere()
	}
	return z
}

// indexiere gibt den Fahrten die Hashes, die ClickHouse aus ihren trip_ids macht.
func (z *zufallsTag) indexiere() {
	var ids []string
	for _, f := range z.p.Fahrten {
		ids = append(ids, f.ID)
	}
	rows, err := z.ch.Zeilen(context.Background(), abfrageFahrtStatus, "SELECT cityHash64(arrayJoin(?))", ids)
	if err != nil {
		z.t.Fatal(err)
	}
	defer rows.Close()
	var hashes []uint64
	for rows.Next() {
		var h uint64
		if err := rows.Scan(&h); err != nil {
			z.t.Fatal(err)
		}
		hashes = append(hashes, h)
	}
	z.p.Indexe(hashes)
}

func (z *zufallsTag) schreibe(tab string, zeile ...any) { z.offen[tab] = append(z.offen[tab], zeile) }

// trageEin schreibt alles, was seit dem letzten Mal gesendet ist, in die Tabellen.
func (z *zufallsTag) trageEin() {
	for tab, zeilen := range z.offen {
		if err := z.ch.Schreibe(context.Background(), tab, zeilen); err != nil {
			z.t.Fatal(err)
		}
	}
	clear(z.offen)
}

// sende übersetzt eine Meldung in die Zeilen, die der Verarbeiter aus ihr macht. m.an verschiebt bei „plan“ das Soll.
func (z *zufallsTag) sende(x *zufallsFall, m zufallsMeldung) {
	p, tag, basis := z.p, testTag.Zeit(), testTag.Basis(z.p.Zone)
	a, _ := p.Positionen(x.f)
	an, ab := p.An[a+m.k], p.Ab[a+m.k]
	t := time.Unix(int64(m.t), 0).UTC()
	wann := func(soll, v int32) (*time.Time, *int32) {
		if v == ohneZeit {
			return nil, nil
		}
		t := time.Unix(basis+int64(soll)+int64(v), 0).UTC()
		return &t, &v
	}
	id := fmt.Sprintf("%s-%d", x.nummer, m.k)
	switch m.art {
	case "halt":
		if m.quelle != zfDelfi { // fremde Quellen gehen einen eigenen Weg (zuordnung.go)
			return
		}
		tan, van := wann(an, m.an)
		tab, vab := wann(ab, m.ab)
		z.schreibe("echtzeit_aenderung", m.quelle, t, t, tag, z.altID(x.fahrt(m.f)), "", uint32(m.k+1), "", tan, van, tab, vab, m.st, uint8(0))
	case "status":
		z.schreibe("echtzeit_fahrt_aenderung", m.quelle, t, tag, z.altID(x.fahrt(m.f)), m.st)
	case "zusatz":
		z.schreibe("echtzeit_fahrt_aenderung", m.quelle, t, tag, x.nummer, m.st)
	case "zusatzhalt":
		tab, vab := wann(ab+m.an, 60)
		z.schreibe("echtzeit_aenderung", m.quelle, t, t, tag, x.nummer, "", uint32(m.k), p.Halte[x.h0+m.k].ID, (*time.Time)(nil), (*int32)(nil), tab, vab, uint8(0), uint8(1))
	case "plan":
		tan, _ := wann(an, m.an)
		tab, _ := wann(ab, m.an)
		z.schreibe("iris_plan", tag, uint32(m.k), id, t, "RE", x.nummer, "", "", "", "", tan, tab, "", "", "", "")
	case "iris":
		art, soll, v, status := "ar", an, m.an, ""
		if m.seite == 1 {
			art, soll, v = "dp", ab, m.ab
		}
		ist, _ := wann(soll, v)
		if m.aus {
			status = "c"
		} else if ist == nil {
			status = "p"
		}
		z.schreibe("iris_aenderung", tag, uint32(m.k), id, t, art, ist, "", status, (*time.Time)(nil), "", "")
	}
}

// zufallsSendung ist eine Meldung und wann sie in der Datenbank steht.
type zufallsSendung struct {
	x  *zufallsFall
	m  zufallsMeldung
	um uint32
}

// Dasselbe über ClickHouse, nur mit einem echten Server (FS_TEST_CLICKHOUSE): Ein Tag mit vielen zufälligen Fahrten, den
// LadeEchtzeit in Schritten nachlädt, gleicht dem, der am Stück lädt, solange die Meldungen nach der Zeit kommen.
func TestEigenschaftenLadenEcht(t *testing.T) {
	r := rand.New(rand.NewPCG(max(*eigenschaftenSaat, 1), 3))
	z := neuerZufallstag(t, "fahrtenschreiber_test_eigenschaften", 600, r)
	lade := func(zl *Zeitleiste) {
		if err := (CHQuelle{CH: z.ch}).LadeEchtzeit(context.Background(), z.p, zl, zufallsPlan); err != nil {
			t.Fatal(err)
		}
	}
	var alle []zufallsSendung
	fremd := 0 // Meldungen der zusätzlichen Fahrten, die der Fahrplan nicht kennt
	for _, x := range z.faelle {
		for _, m := range x.meldungen {
			if m.art == "plan" {
				m.an = 0
			}
			if m.art == "zusatzhalt" {
				fremd++
			}
			alle = append(alle, zufallsSendung{x, m, m.t})
		}
	}
	slices.SortStableFunc(alle, func(a, b zufallsSendung) int { return cmp.Compare(a.um, b.um) })
	schritte, ganz := NeueZeitleiste(testTag), NeueZeitleiste(testTag)
	schritte.setzeDoppelte(z.p, z.doppelt)
	ganz.setzeDoppelte(z.p, z.doppelt)
	for i, s := range alle {
		z.sende(s.x, s.m)
		if i+1 == len(alle) || alle[i+1].um != s.um && r.IntN(2) == 0 {
			z.trageEin()
			lade(schritte)
		}
	}
	lade(ganz)
	ersatz := 0
	for _, ms := range ganz.jeFahrt {
		if slices.ContainsFunc(ms, func(x aenderung) bool { return x.zurFahrt() && x.an == ersatzFaehrt }) {
			ersatz++
		}
	}
	if i := ganz.IRISZuordnung(); i.Zugeordnet < 500 || i.Mehrdeutig > 0 || ersatz < 10 || ganz.unpassend != fremd {
		t.Fatalf("Der Tag prüft zu wenig: IRIS %+v, %d Fahrten mit Ersatz, %d Meldungen ohne Fahrt", i, ersatz, ganz.unpassend)
	}
	fehler := 0
	for _, x := range z.faelle {
		if a, b := x.sicht(ganz), x.sicht(schritte); a != b && fehler < 3 {
			fehler++
			t.Errorf("Zug %s\nam Stück:\n%s\nin Schritten:\n%s\n%v", x.nummer, a, b, x.meldungen)
		}
	}
}

// zufallsQuelle ist CHQuelle mit einem Fahrplan aus dem Speicher.
type zufallsQuelle struct {
	CHQuelle
	p        *Fahrplan
	waehrend *func() // läuft, nachdem ein Tag am Stück gelesen ist und bevor er fertig ist
}

func (q zufallsQuelle) LadeEchtzeit(ctx context.Context, p *Fahrplan, z *Zeitleiste, plan Echtzeitplan) error {
	ganz := len(z.staende()) == 0
	err := q.CHQuelle.LadeEchtzeit(ctx, p, z, plan)
	if ganz && *q.waehrend != nil {
		(*q.waehrend)()
	}
	return err
}

func (q zufallsQuelle) NeuesteVersion(context.Context, string) (string, error) {
	return q.p.Version, nil
}
func (q zufallsQuelle) LadeFahrplan(context.Context, string, string, *time.Location) (*Fahrplan, error) {
	return q.p, nil
}

// Der Betrieb eines Tages über ClickHouse: Auskunft und Faktenschreiber laufen alle zehn Minuten, während Meldungen mit
// Verspätung und in falscher Reihenfolge eingetragen werden, IRIS Sollzeiten berichtigt und die Hälfte der Fahrten in der Echtzeit
// noch die Kennung des vorigen Fahrplans trägt. Die Fakten gleichen denen, die ein Neuaufbau am Ende am Stück schreibt (dritte
// Prüfung vom 25.12.2026, Befunde 30 und 31).
func TestEigenschaftenBetriebEcht(t *testing.T) {
	r := rand.New(rand.NewPCG(max(*eigenschaftenSaat, 1), 5))
	z := neuerZufallstag(t, "fahrtenschreiber_test_betrieb", 300, r)
	p, ctx := z.p, context.Background()
	basis := testTag.Basis(p.Zone)
	um := func(h, m int) time.Time { return time.Unix(basis+int64(uhr(h, m)), 0).UTC() }

	// Fahrplanwechsel: Am Betriebstag galt „alt“, geladen ist „v“
	z.altID = func(f int32) string {
		if f/2%2 == 0 {
			return "alt" + p.Fahrten[f].ID
		}
		return p.Fahrten[f].ID
	}
	z.schreibe("gtfs_version", "q", "url", "alt", um(-72, 0), "", uint64(1))
	z.schreibe("gtfs_version", "q", "url", "v", um(30, 0), "", uint64(1))
	for _, v := range []string{"alt", "v"} {
		for _, l := range p.Linien {
			z.schreibe("gtfs_linie", "q", v, l.ID, "", l.Name, "", l.Typ)
		}
	}
	for f, x := range p.Fahrten {
		inhalt := uint64(1000 + f)
		z.schreibe("gtfs_fahrt", "q", "alt", z.altID(int32(f)), p.Linien[x.Linie].ID, "immer", "", x.Nummer, uint8(0), inhalt)
		z.schreibe("gtfs_fahrt", "q", "v", x.ID, p.Linien[x.Linie].ID, "immer", "", x.Nummer, uint8(0), inhalt)
	}

	var alle []zufallsSendung
	for _, x := range z.faelle {
		for _, m := range x.meldungen {
			spaet := uint32(0)
			if r.IntN(3) == 0 { // ein nachgeholter Abruf steht erst später in der Datenbank, mit seiner Zeit
				spaet = uint32(r.IntN(18)) * 300
			}
			if m.art == "plan" {
				m.an = 0
				if r.IntN(4) == 0 { // erst ein falsches Soll, später berichtigt
					falsch := m
					falsch.an = 1200 * (1 + r.Int32N(3))
					alle = append(alle, zufallsSendung{x, falsch, m.t})
					m.t += 1800
				}
			}
			alle = append(alle, zufallsSendung{x, m, m.t + spaet})
		}
	}
	slices.SortStableFunc(alle, func(a, b zufallsSendung) int { return cmp.Compare(a.um, b.um) })

	var waehrend func()
	var jetzt time.Time
	auskunft := func(jetzt *time.Time) (*Auskunft, *Faktenschreiber, *faktenSpeicher) {
		es := testEinstellungen()
		es.FahrplanQuelle, es.VerspaetungPuffer = "q", einstellungen.Dauer(3*time.Hour)
		a, err := NeueAuskunft(es, zufallsQuelle{CHQuelle{CH: z.ch}, p, &waehrend}, NeueGeo("http://127.0.0.1:1", "", "test", time.Second), slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		a.echtzeit = zufallsPlan
		a.jetzt = func() time.Time { return *jetzt }
		e := einstellungen.Vorgaben().Editor
		e.AbTag, e.BisTag = testTag.String(), testTag.String()
		ziel := &faktenSpeicher{stand: map[Datum][2]int64{}}
		return a, NeuerFaktenschreiber(a, ziel, e, nil, nil), ziel
	}
	schritt := func(a *Auskunft, fs *Faktenschreiber) {
		if err := a.Aktualisiere(ctx); err != nil {
			t.Fatal(err)
		}
		vorher := maps.Clone(a.tage)
		if err := rundeGanz(fs); err != nil {
			t.Fatal(err)
		}
		if x := verloren(a, vorher); x != "" {
			t.Fatal(jetzt.Format(time.DateTime), x)
		}
	}
	jetzt = um(6, 50)
	a, fs, betrieb := auskunft(&jetzt)
	rest := alle
	sende := func() {
		n := 0
		for n < len(rest) && int64(rest[n].um) <= jetzt.Unix() {
			z.sende(rest[n].x, rest[n].m)
			n++
		}
		rest = rest[n:]
		z.trageEin()
	}
	waehrend = func() { // Während ein Tag am Stück lädt, kommt mehr dazu, und das Nachladen läuft weiter
		jetzt = jetzt.Add(5 * time.Minute)
		sende()
		if err := a.ladeNach(ctx); err != nil {
			t.Error(err)
		}
	}
	for ; betrieb.stand[testTag][1] != 1 && jetzt.Before(um(50, 0)); jetzt = jetzt.Add(10 * time.Minute) {
		if len(rest) == 0 && jetzt.After(um(40, 0)) && jetzt.Before(um(48, 0)) { // es kommt nichts mehr; der Tag schließt nach dem Folgetag
			jetzt = um(48, 0)
		}
		sende()
		schritt(a, fs)
	}
	waehrend = nil
	b, fs2, neuaufbau := auskunft(&jetzt)
	schritt(b, fs2)
	if len(rest) > 0 || neuaufbau.stand[testTag][1] != 1 || len(neuaufbau.zeilen) < 1000 {
		t.Fatalf("Der Tag schließt nicht: %d Meldungen übrig, Stand %v, %d Zeilen", len(rest), neuaufbau.stand, len(neuaufbau.zeilen))
	}
	x, y := faktenText(betrieb), faktenText(neuaufbau)
	fehler := 0
	for k, v := range y {
		if x[k] != v {
			if fehler++; fehler < 6 {
				t.Errorf("%s: Betrieb %q, Neuaufbau %q", k, x[k], v)
			}
		}
	}
	if fehler > 0 || len(x) != len(y) {
		t.Fatalf("%d von %d Halten anders, Betrieb %d", fehler, len(y), len(x))
	}
}

// faktenText beschreibt je Fahrt und Halt, was in den Fakten steht; doppelte Zeilen stehen doppelt da.
func faktenText(f *faktenSpeicher) map[string]string {
	sp := datenbank.Spalten["ankunft"]
	m := map[string]string{}
	for _, x := range f.zeilen {
		w := map[string]any{}
		for i, n := range sp {
			if v, ok := x[i].(*int32); ok && v != nil {
				w[n] = *v
			} else if v, ok := x[i].(*time.Time); ok && v != nil {
				w[n] = v.Unix()
			} else {
				w[n] = x[i]
			}
		}
		m[fmt.Sprint(x[0].(time.Time).Format(time.DateOnly), " ", w["fahrt"], " ", w["pos"])] += fmt.Sprint(w["status"], " ", w["ist_an"], " ", w["verspaetung_s"], " Vorlauf ", w["vorlauf_s"], " ", w["echtzeit"], " ", w["echtzeit_quelle"], ";")
	}
	return m
}
