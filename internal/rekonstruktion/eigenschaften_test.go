package rekonstruktion

import (
	"cmp"
	"context"
	"flag"
	"fmt"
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
	streicht, war, zuletzt := make([]bool, n), make([]bool, n), make([]uint32, n)
	streichtIRIS := false
	for _, m := range z.meldungen {
		if m.art != "iris" && (m.art != "halt" || z.fahrt(m.f) != traeger || m.quelle != quelle) {
			continue
		}
		streichtIRIS = streichtIRIS || m.aus
		if m.aus || m.art == "halt" && m.st == 1 {
			streicht[m.k] = true
		}
		soll, v := z.p.An[a+m.k], m.an
		if v == ohneZeit || m.k == 0 { // am ersten Halt zählt erst die Abfahrt
			soll, v = z.p.Ab[a+m.k], m.ab
		}
		if m.st == 0 && v != ohneZeit && m.t >= zuletzt[m.k] { // die letzte Meldung zum Halt, von mehreren zur selben Zeit alle
			da := basis+int64(soll)+int64(v) <= int64(m.t)
			war[m.k], zuletzt[m.k] = da && (war[m.k] || m.t > zuletzt[m.k]), m.t
		}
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

// Dasselbe über ClickHouse, nur mit einem echten Server (FS_TEST_CLICKHOUSE): Ein Tag mit vielen zufälligen Fahrten, den
// LadeEchtzeit in Schritten nachlädt wie im Betrieb, gleicht dem, der am Stück lädt wie beim Neuaufbau.
func TestEigenschaftenLadenEcht(t *testing.T) {
	adresse := os.Getenv("FS_TEST_CLICKHOUSE")
	if adresse == "" {
		t.Skip("FS_TEST_CLICKHOUSE nicht gesetzt")
	}
	ctx := context.Background()
	es := einstellungen.Vorgaben().ClickHouse
	es.Adresse, es.Datenbank = adresse, "fahrtenschreiber_test_eigenschaften" // eigene Datenbank
	ch, err := datenbank.Verbinde(ctx, es, os.Getenv("FS_TEST_CLICKHOUSE_PASSWORT"))
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Schliesse()
	tag := testTag.Zeit()
	for tab, spalte := range map[string]string{"echtzeit_aenderung": "start_datum", "echtzeit_fahrt_aenderung": "start_datum", "iris_plan": "betriebstag", "iris_aenderung": "betriebstag"} {
		if err := ch.Loesche(ctx, tab, spalte+" = ?", tag); err != nil {
			t.Fatal(err)
		}
	}
	saat := max(*eigenschaftenSaat, 1)
	r := rand.New(rand.NewPCG(saat, 3))
	p := leererZufallsplan(testPlan(t))
	var faelle []*zufallsFall
	for len(faelle) < 600 {
		faelle = append(faelle, neuerZufallsfall(p, r))
	}
	var hashes []uint64
	doppelt := map[int32][]int32{}
	p.weicht = map[int32][]int32{}
	for _, x := range faelle {
		doppelt[x.f], p.weicht[x.d] = []int32{x.d}, []int32{x.f}
	}
	var ids []string
	for _, f := range p.Fahrten {
		ids = append(ids, f.ID)
	}
	rows, err := ch.Zeilen(ctx, abfrageFahrtStatus, "SELECT cityHash64(arrayJoin(?))", ids)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var h uint64
		if err := rows.Scan(&h); err != nil {
			t.Fatal(err)
		}
		hashes = append(hashes, h)
	}
	rows.Close()
	p.Indexe(hashes)

	basis := testTag.Basis(p.Zone)
	unix := func(t uint32) time.Time { return time.Unix(int64(t), 0).UTC() }
	offen := map[string][][]any{}
	schreibe := func(tab string, z []any) { offen[tab] = append(offen[tab], z) }
	sende := func(x *zufallsFall, m zufallsMeldung) {
		a, _ := p.Positionen(x.f)
		an, ab := p.An[a+m.k], p.Ab[a+m.k]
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
			schreibe("echtzeit_aenderung", []any{m.quelle, unix(m.t), unix(m.t), tag, p.Fahrten[x.fahrt(m.f)].ID, "", uint32(m.k + 1), "", tan, van, tab, vab, m.st, uint8(0)})
		case "status":
			schreibe("echtzeit_fahrt_aenderung", []any{m.quelle, unix(m.t), tag, p.Fahrten[x.fahrt(m.f)].ID, m.st})
		case "zusatz":
			schreibe("echtzeit_fahrt_aenderung", []any{m.quelle, unix(m.t), tag, x.nummer, m.st})
		case "zusatzhalt":
			v := m.an
			tab, vab := wann(ab+v, 60)
			schreibe("echtzeit_aenderung", []any{m.quelle, unix(m.t), unix(m.t), tag, x.nummer, "", uint32(m.k), p.Halte[x.h0+m.k].ID, (*time.Time)(nil), (*int32)(nil), tab, vab, uint8(0), uint8(1)})
		case "plan":
			tan, _ := wann(an, 0)
			tab, _ := wann(ab, 0)
			schreibe("iris_plan", []any{tag, uint32(m.k), id, unix(m.t), "RE", x.nummer, "", "", "", "", tan, tab, "", "", "", ""})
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
			schreibe("iris_aenderung", []any{tag, uint32(m.k), id, unix(m.t), art, ist, "", status, (*time.Time)(nil), "", ""})
		}
	}
	plan := Echtzeitplan{Quellen: []Echtzeitquelle{{Name: zfDelfi, Direkt: true}, {Name: zfIRIS, IRIS: true, Klassen: []string{"zug"}}}}
	lade := func(z *Zeitleiste) {
		if err := (CHQuelle{CH: ch}).LadeEchtzeit(ctx, p, z, plan); err != nil {
			t.Fatal(err)
		}
	}
	type sendung struct {
		x *zufallsFall
		m zufallsMeldung
	}
	var alle []sendung
	for _, x := range faelle {
		for _, m := range x.meldungen {
			alle = append(alle, sendung{x, m})
		}
	}
	slices.SortStableFunc(alle, func(a, b sendung) int { return cmp.Compare(a.m.t, b.m.t) })
	schritte := NeueZeitleiste(testTag)
	schritte.setzeDoppelte(p, doppelt)
	for i, s := range alle {
		sende(s.x, s.m)
		if i+1 == len(alle) || alle[i+1].m.t != s.m.t && r.IntN(2) == 0 {
			for tab, z := range offen {
				if err := ch.Schreibe(ctx, tab, z); err != nil {
					t.Fatal(err)
				}
			}
			clear(offen)
			lade(schritte)
		}
	}
	ganz := NeueZeitleiste(testTag)
	ganz.setzeDoppelte(p, doppelt)
	lade(ganz)
	ersatz, fremd := 0, 0 // fremd: Meldungen der zusätzlichen Fahrten, die der Fahrplan nicht kennt
	for _, s := range alle {
		if s.m.art == "zusatzhalt" {
			fremd++
		}
	}
	for _, ms := range ganz.jeFahrt {
		if slices.ContainsFunc(ms, func(x aenderung) bool { return x.zurFahrt() && x.an == ersatzFaehrt }) {
			ersatz++
		}
	}
	if i := ganz.IRISZuordnung(); i.Zugeordnet < 500 || i.Mehrdeutig > 0 || ersatz < 10 || ganz.unpassend != fremd {
		t.Fatalf("Der Tag prüft zu wenig: IRIS %+v, %d Fahrten mit Ersatz, %d Meldungen ohne Fahrt", i, ersatz, ganz.unpassend)
	}
	fehler := 0
	for _, x := range faelle {
		if a, b := x.sicht(ganz), x.sicht(schritte); a != b && fehler < 3 {
			fehler++
			t.Errorf("Zug %s\nam Stück:\n%s\nin Schritten:\n%s\n%v", x.nummer, a, b, x.meldungen)
		}
	}
}
