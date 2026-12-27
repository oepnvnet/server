package rekonstruktion

import (
	"cmp"
	"context"
	"math"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

const unendlich = math.MaxInt64

// Tag ist ein Betriebstag im Suchfenster mit seiner Echtzeit (nil: nur Soll).
type Tag struct {
	Datum      Datum
	Zeitleiste *Zeitleiste
}

// Startpunkt ist ein Halt, an dem man ab Bereit einsteigen kann; Gehen ist der Fußweg vom Startort.
type Startpunkt struct {
	Halt   int32
	Bereit int64
	Gehen  int32
}

// Suche beschreibt eine Verbindungssuche.
type Suche struct {
	Ab     int64        // frühester Beginn (Unix)
	Start  []Startpunkt // Einstiegsmöglichkeiten
	Ziel   []Fussweg    // Zielhalte mit Gehzeit zum Zielort
	Direkt int32        // Gehzeit Start → Ziel, -1 ohne direkten Weg
	Bis    uint32       // Wissensstand: Soll, Ist oder Abrufzeit
	Tage   []Tag

	Gesperrt map[FahrtAmTag]bool // Fahrten, die nicht genutzt werden (etwa schon verpasst)

	// Kontext der Anfrage (nil: keiner). Endet er, hört die Suche auf und findet nichts; wer sucht, prüft danach
	// Kontext.Err() und verwirft das Ergebnis.
	Kontext context.Context

	korridor       []bool // je Halt: liegt im Korridor (auskunft.korridor_faktor); nil ohne Korridor
	korridorMuster []bool // je Muster des Index: berührt den Korridor; nil ohne Korridor oder Index
}

// FahrtAmTag bezeichnet eine Fahrt an einem Betriebstag.
type FahrtAmTag struct {
	Datum Datum
	Fahrt int32
}

// Abschnitt ist ein Teil einer Reise: Fahrt oder Fußweg. Halt -1 steht für Start- oder Zielort.
type Abschnitt struct {
	Fuss            bool
	Von, Nach       int32
	Ab, An          int64
	Datum           Datum // Betriebstag der Fahrt
	Fahrt           int32
	PosVon, PosNach int
}

// Weg ist das Ergebnis einer Suche.
type Weg struct {
	Gefunden   bool
	Ankunft    int64
	Abschnitte []Abschnitt
}

type fensterFahrt struct {
	tag   int32
	fahrt int32
}

// verbindung ist eine Fahrt von einem Halt zum nächsten (24 Byte; eine lange Reise baut Millionen davon).
type verbindung struct {
	ab, an          int32 // Sekunden seit Netzstand.basis
	von, nach       int32
	ff              int32
	posVon, posNach uint16
}

// Router sucht die früheste Ankunft mit dem Connection-Scan-Verfahren.
type Router struct {
	p *Fahrplan
	n *Netz
	e einstellungen.Auskunft

	// zuletzt gebauter Korridor: eine Reise sucht viele Male zwischen denselben Halten (Soll, Ist, jede Neuplanung)
	korridorMu                     sync.Mutex
	korridorVon, korridorNach      int32
	korridorHalte, korridorMusterL []bool

	// Listen früherer Suchen zum Wiederverwenden (*Netzstand, *suchplatz): Neu angelegt kosteten sie je Suche bis zu
	// einigen hundert MB, die erst die Speicherbereinigung freigab. Ungenutzte gibt sync.Pool selbst frei.
	netze, plaetze sync.Pool
}

// beendet meldet, ob die Anfrage der Suche zu Ende ist.
func (s *Suche) beendet() bool { return s.Kontext != nil && s.Kontext.Err() != nil }

func NeuerRouter(p *Fahrplan, n *Netz, e einstellungen.Auskunft) *Router {
	return &Router{p: p, n: n, e: e}
}

// verbindungen baut die Verbindungen aller Fahrten, die im Fenster [ab, bis] fahren können, in die Listen von n.
func (r *Router) verbindungen(n *Netzstand, s Suche, bis int64) {
	puffer := int64(r.e.VerspaetungPuffer.D().Seconds())
	n.basis = s.Ab
	ff, v := n.ff[:0], n.verb[:0]
	var l Lage
	idx := r.p.index()
	var kandidaten []tagFahrt
	for ti, t := range s.Tage {
		basis := t.Datum.Basis(r.p.Zone)
		fahrten := r.p.Aktiv(t.Datum)
		if idx != nil { // nur Fahrten, die im Fenster unterwegs sein können; Reihenfolge wie Aktiv
			echtzeit := t.Zeitleiste.HatEchtzeit
			if s.Bis == Soll {
				echtzeit = func(int32) bool { return false }
			}
			kandidaten = ordneTagFahrten(idx.fahrtenImFenster(r.p, t.Datum, basis, s.Ab, bis, puffer, r.p.aktivBits(t.Datum), echtzeit, s.korridorMuster, kandidaten[:0]))
			fahrten = make([]int32, len(kandidaten))
			for i, k := range kandidaten {
				fahrten[i] = k.fahrt
			}
		}
		// Platz für alle Halte der Fahrten auf einmal: beim Anhängen lägen alte und neue Liste zugleich im Speicher
		if idx != nil {
			halte := 0
			for _, f := range fahrten {
				a, e := r.p.Positionen(f)
				halte += int(e - a)
			}
			v = slices.Grow(v, halte)
		}
		for i, f := range fahrten {
			if i%4096 == 0 && s.beendet() {
				return
			}
			if s.Gesperrt[FahrtAmTag{t.Datum, f}] || r.p.Fahrten[f].OhneSollzeiten {
				continue
			}
			erste, letzte := r.p.Spanne(f)
			if basis+int64(letzte)+puffer < s.Ab || basis+int64(erste)-puffer > bis {
				continue
			}
			if s.korridor != nil && s.korridorMuster == nil && !r.imKorridor(s.korridor, f) { // mit Index schon je Muster geprüft
				continue
			}
			t.Zeitleiste.Lage(r.p, f, basis, s.Bis, &l)
			if l.Ausgefallen {
				continue
			}
			a, _ := r.p.Positionen(f)
			fi := int32(len(ff))
			genutzt := false
			vorher := -1
			for i := range l.Bedient { // Lage liefert Zeiten, die entlang der Fahrt vorwärts laufen
				if !l.Bedient[i] {
					continue
				}
				if vorher >= 0 && !l.AbAus[vorher] && !l.AnAus[i] && l.Ab[vorher] >= s.Ab && l.Ab[vorher] <= bis {
					v = append(v, verbindung{ab: int32(l.Ab[vorher] - s.Ab), an: int32(l.An[i] - s.Ab), von: r.p.HaltIdx[a+int32(vorher)], nach: r.p.HaltIdx[a+int32(i)], ff: fi, posVon: uint16(vorher), posNach: uint16(i)})
					genutzt = true
				}
				vorher = i
			}
			if genutzt {
				ff = append(ff, fensterFahrt{int32(ti), f})
			}
		}
	}
	n.ff = ff
	n.verb, n.tausch = sortiereVerbindungen(v, n.tausch)
}

// sortiereVerbindungen ordnet nach Abfahrt, dann Ankunft, bei Gleichstand in der Einfügereihenfolge (Fahrt,
// Position). Zählsortierung in zwei stabilen Durchläufen (erst Ankunft, dann Abfahrt): Zeiten sind Sekunden in
// einem Bereich von wenigen Tagen, der Aufwand wächst linear. Die Vergleichssortierung kostete bei Millionen
// Verbindungen je Suche rund 60 % der Rechenzeit einer Reise (Messung 10.10.2026).
// tmp ist die zweite Liste der Zählsortierung (nil: neu); sie kommt zurück, damit die nächste Suche sie wieder nutzt.
func sortiereVerbindungen(v, tmp []verbindung) ([]verbindung, []verbindung) {
	if len(v) < 2 {
		return v, tmp
	}
	spanne := func(schluessel func(*verbindung) int64) int64 {
		lo, hi := schluessel(&v[0]), schluessel(&v[0])
		for i := range v {
			lo, hi = min(lo, schluessel(&v[i])), max(hi, schluessel(&v[i]))
		}
		return hi - lo
	}
	ab, an := func(x *verbindung) int64 { return int64(x.ab) }, func(x *verbindung) int64 { return int64(x.an) }
	// Ausreißer (Ist-Zeiten Tage daneben) machen die Zähltabelle groß: dann vergleichend sortieren
	if grenze := int64(4*len(v) + 1_000_000); spanne(ab) > grenze || spanne(an) > grenze {
		slices.SortStableFunc(v, func(x, y verbindung) int { return cmp.Or(cmp.Compare(x.ab, y.ab), cmp.Compare(x.an, y.an)) })
		return v, tmp
	}
	if cap(tmp) < len(v) {
		tmp = nil // vor dem Anlegen loslassen
		tmp = make([]verbindung, cap(v))
	}
	tmp = tmp[:len(v)]
	zaehle := func(von, nach []verbindung, schluessel func(*verbindung) int64) {
		lo, hi := schluessel(&von[0]), schluessel(&von[0])
		for i := range von {
			k := schluessel(&von[i])
			lo, hi = min(lo, k), max(hi, k)
		}
		pos := make([]int, hi-lo+2)
		for i := range von {
			pos[schluessel(&von[i])-lo+1]++
		}
		for i := 1; i < len(pos); i++ {
			pos[i] += pos[i-1]
		}
		for i := range von {
			k := schluessel(&von[i]) - lo
			nach[pos[k]] = von[i]
			pos[k]++
		}
	}
	zaehle(v, tmp, an)
	zaehle(tmp, v, ab)
	return v, tmp
}

// korridor markiert die Halte, über die ein Weg vom Start zum Ziel höchstens auskunft.korridor_faktor mal so
// lang ist wie die Luftlinie, plus auskunft.korridor_rand_m. Die Suche nimmt nur Fahrten, die einen solchen Halt
// berühren: Stadtbusse fern der Strecke fallen weg, das sind bei langen Reisen die meisten Verbindungen.
func (r *Router) korridor(s Suche) []bool {
	k, _ := r.korridorMitMustern(s)
	return k
}

// korridorMitMustern liefert den Korridor je Halt und je Muster des Index; zwischengespeichert für das letzte Paar.
func (r *Router) korridorMitMustern(s Suche) ([]bool, []bool) {
	if r.e.KorridorFaktor <= 0 || len(s.Start) == 0 || len(s.Ziel) == 0 {
		return nil, nil
	}
	von, nach := s.Start[0].Halt, s.Ziel[0].Halt
	r.korridorMu.Lock()
	if r.korridorHalte != nil && r.korridorVon == von && r.korridorNach == nach {
		k, m := r.korridorHalte, r.korridorMusterL
		r.korridorMu.Unlock()
		return k, m
	}
	r.korridorMu.Unlock()
	k := r.baueKorridor(von, nach)
	var m []bool
	if idx := r.p.index(); idx != nil {
		m = idx.musterImKorridor(r.p, k)
	}
	r.korridorMu.Lock()
	r.korridorVon, r.korridorNach, r.korridorHalte, r.korridorMusterL = von, nach, k, m
	r.korridorMu.Unlock()
	return k, m
}

func (r *Router) baueKorridor(von, nach int32) []bool {
	a, b := r.p.Halte[von], r.p.Halte[nach]
	km := func(lat1, lon1, lat2, lon2 float64) float64 { // flache Näherung, auf einigen hundert km genau genug
		x := (lon2 - lon1) * 111.32 * math.Cos((lat1+lat2)/2*math.Pi/180)
		y := (lat2 - lat1) * 110.57
		return math.Hypot(x, y)
	}
	grenze := r.e.KorridorFaktor*km(a.Lat, a.Lon, b.Lat, b.Lon) + float64(r.e.KorridorRand)/1000
	k := make([]bool, len(r.p.Halte))
	for i, h := range r.p.Halte {
		// Die Entfernung ist mindestens ihr Anteil in Nord-Süd-Richtung (Hypot ≥ |y|, Runden ändert daran nichts): Halte
		// weit nördlich oder südlich fallen ohne Kosinus und Wurzel heraus, mit genau demselben Ergebnis.
		if math.Abs((h.Lat-a.Lat)*110.57)+math.Abs((b.Lat-h.Lat)*110.57) > grenze {
			continue
		}
		k[i] = km(a.Lat, a.Lon, h.Lat, h.Lon)+km(h.Lat, h.Lon, b.Lat, b.Lon) <= grenze
	}
	return k
}

// imKorridor meldet, ob die Fahrt f einen Halt im Korridor berührt.
func (r *Router) imKorridor(k []bool, f int32) bool {
	a, e := r.p.Positionen(f)
	for _, h := range r.p.HaltIdx[a:e] {
		if k[h] {
			return true
		}
	}
	return false
}

// startMitFuss ergänzt die Startpunkte um die Halte, die von ihnen zu Fuß erreichbar sind (Netz.Umstiege).
// Start und Ziel bestehen aus den nächsten Halten um den Ort (auskunft.zugang_max); an großen Bahnhöfen sind das
// oft Bus- und S-Bahn-Steige, die Fernbahnsteige liegen dahinter. Ohne den Fußweg blieben sie unerreichbar
// (gefunden am 10.10.2026: Hamburg Hbf → Berlin Hbf ab 15 Uhr ohne Ergebnis, obwohl der ICE 18 fuhr).
func (r *Router) startMitFuss(start []Startpunkt) []Startpunkt {
	if r.n == nil {
		return start
	}
	beste := map[int32]int{} // Halt → Index in aus
	aus := make([]Startpunkt, 0, len(start))
	nimm := func(sp Startpunkt) {
		if i, ok := beste[sp.Halt]; ok {
			if sp.Bereit < aus[i].Bereit {
				aus[i] = sp
			}
			return
		}
		beste[sp.Halt] = len(aus)
		aus = append(aus, sp)
	}
	for _, sp := range start {
		nimm(sp)
	}
	for _, sp := range start {
		for _, u := range r.n.Umstiege(sp.Halt) {
			nimm(Startpunkt{Halt: u.Halt, Bereit: sp.Bereit + int64(u.Dauer), Gehen: sp.Gehen + u.Dauer})
		}
	}
	return aus
}

// zielMitFuss liefert je Halt die Gehzeit zum Zielort: von den Zielhalten selbst und von den Halten, die zu Fuß
// zu einem Zielhalt führen (Gegenstück zu startMitFuss).
func (r *Router) zielMitFuss(ziel []Fussweg) map[int32]int32 {
	g := map[int32]int32{}
	nimm := func(h, d int32) {
		if x, ok := g[h]; !ok || d < x {
			g[h] = d
		}
	}
	for _, z := range ziel {
		nimm(z.Halt, z.Dauer)
		if r.n != nil {
			for _, u := range r.n.Umstiege(z.Halt) {
				nimm(u.Halt, z.Dauer+u.Dauer)
			}
		}
	}
	return g
}

type herkunft struct {
	art   uint8 // 0 keine, 1 Start, 2 eigene Ankunft, 3 Fußweg
	von   int32 // Startpunkt (1) oder Halt (3)
	dauer int32
}

type ankunft struct{ ein, aus int32 }

// Suche liefert die früheste Ankunft, bei gleicher den Weg mit den wenigsten Umstiegen (ohneUmwege). Das Fenster beginnt mit auskunft.suchfenster und wird
// verdoppelt, bis die Ankunft im Fenster liegt oder auskunft.max_reisedauer erreicht ist.
func (r *Router) Suche(s Suche) Weg {
	s.korridor, s.korridorMuster = r.korridorMitMustern(s)
	fenster := r.e.Suchfenster.D()
	for {
		bis := s.Ab + int64(fenster.Seconds())
		w := r.suche(s, bis)
		if (w.Gefunden && w.Ankunft <= bis) || fenster >= r.e.MaxReisedauer.D() || s.beendet() {
			return w
		}
		fenster = min(fenster*2, r.e.MaxReisedauer.D())
	}
}

func (r *Router) suche(s Suche, bis int64) Weg {
	n := r.netz()
	defer r.GibFrei(n)
	r.verbindungen(n, s, bis)
	return r.scan(s, n)
}

// Netzstand sind die sortierten Verbindungen eines Zeitfensters zu einem Wissensstand. Viele Suchen im selben
// Fenster (etwa alle Abfahrtszeiten eines Tages) teilen ihn, statt die Verbindungen je Suche neu zu bauen.
type Netzstand struct {
	basis  int64 // Unix-Zeit, ab der die Zeiten der Verbindungen zählen
	ff     []fensterFahrt
	verb   []verbindung
	tausch []verbindung // zweite Liste der Sortierung
}

// Verbindungen liefert die Zahl der Verbindungen im Netzstand.
func (n *Netzstand) Verbindungen() int { return len(n.verb) }

func (r *Router) netz() *Netzstand {
	if n, ok := r.netze.Get().(*Netzstand); ok {
		return n
	}
	return &Netzstand{}
}

// GibFrei überlässt die Listen eines Netzstands der nächsten Suche; danach darf ihn niemand mehr benutzen.
func (r *Router) GibFrei(n *Netzstand) {
	n.ff, n.verb = n.ff[:0], n.verb[:0]
	r.netze.Put(n)
}

// BaueNetzstand baut die Verbindungen mit Abfahrt in [s.Ab, bis] zum Wissensstand s.Bis, im Korridor von
// s.Start nach s.Ziel. Nach der letzten Suche mit GibFrei zurückgeben.
func (r *Router) BaueNetzstand(s Suche, bis int64) *Netzstand {
	s.korridor, s.korridorMuster = r.korridorMitMustern(s)
	n := r.netz()
	r.verbindungen(n, s, bis)
	return n
}

// SucheIn sucht im Netzstand ab s.Ab; was nach dem Fenster des Netzstands liegt, findet sie nicht.
func (r *Router) SucheIn(n *Netzstand, s Suche) Weg { return r.scan(s, n) }

// suchplatz sind die Listen einer Suche je Halt und Fahrt, zum Wiederverwenden (549.000 Halte: rund 20 MB je Suche).
type suchplatz struct {
	ank, bereit []int64
	wegAn       []ankunft
	wegBereit   []herkunft
	ein         []int32
	stufen      []*stufe // für ohneUmwege, angelegt beim ersten Mal
}

func (r *Router) suchplatz(fahrten int) *suchplatz {
	x, ok := r.plaetze.Get().(*suchplatz)
	if n := len(r.p.Halte); !ok {
		x = &suchplatz{ank: make([]int64, n), bereit: make([]int64, n), wegAn: make([]ankunft, n), wegBereit: make([]herkunft, n)}
	}
	// wegAn und wegBereit gelten nur, wo ank und bereit gesetzt sind
	for i := range x.ank {
		x.ank[i], x.bereit[i] = unendlich, unendlich
	}
	x.ein = slices.Grow(x.ein[:0], fahrten)[:fahrten]
	for i := range x.ein {
		x.ein[i] = -1
	}
	return x
}

// scan ist das Connection-Scan-Verfahren über die nach Abfahrt sortierten Verbindungen ab s.Ab.
func (r *Router) scan(s Suche, netz *Netzstand) Weg {
	if s.beendet() {
		return Weg{}
	}
	s.Start = r.startMitFuss(s.Start)
	ff, verb, basis := netz.ff, netz.verb, netz.basis
	n := len(r.p.Halte)
	platz := r.suchplatz(len(ff))
	defer r.plaetze.Put(platz)
	ank, bereit, wegAn, wegBereit, ein := platz.ank, platz.bereit, platz.wegAn, platz.wegBereit, platz.ein
	for i, sp := range s.Start {
		if sp.Bereit < bereit[sp.Halt] {
			bereit[sp.Halt] = sp.Bereit
			wegBereit[sp.Halt] = herkunft{art: 1, von: int32(i)}
		}
	}
	zielGehen := r.zielMitFuss(s.Ziel)
	best, bestHalt := int64(unendlich), int32(-2)
	if s.Direkt >= 0 {
		best, bestHalt = s.Ab+int64(s.Direkt), -1
	}
	umstieg := int64(r.e.UmstiegHalt.D().Seconds())
	for ci := sort.Search(len(verb), func(i int) bool { return basis+int64(verb[i].ab) >= s.Ab }); ci < len(verb); ci++ {
		c := &verb[ci]
		ab, an := basis+int64(c.ab), basis+int64(c.an)
		if ab > best {
			break
		}
		if ein[c.ff] < 0 {
			if bereit[c.von] > ab {
				continue
			}
			ein[c.ff] = int32(ci)
		}
		if an >= ank[c.nach] {
			continue
		}
		ank[c.nach] = an
		wegAn[c.nach] = ankunft{ein[c.ff], int32(ci)}
		if an+umstieg < bereit[c.nach] {
			bereit[c.nach] = an + umstieg
			wegBereit[c.nach] = herkunft{art: 2}
		}
		for _, u := range r.n.Umstiege(c.nach) {
			if an+int64(u.Dauer) < bereit[u.Halt] {
				bereit[u.Halt] = an + int64(u.Dauer)
				wegBereit[u.Halt] = herkunft{art: 3, von: c.nach, dauer: u.Dauer}
			}
		}
		if g, ok := zielGehen[c.nach]; ok && an+int64(g) < best {
			best, bestHalt = an+int64(g), c.nach
		}
	}
	if bestHalt == -2 {
		return Weg{}
	}
	w := Weg{Gefunden: true, Ankunft: best}
	if bestHalt == -1 {
		w.Abschnitte = []Abschnitt{{Fuss: true, Von: -1, Nach: -1, Ab: s.Ab, An: best}}
		return w
	}
	var rueck []Abschnitt
	h := bestHalt
	rueck = append(rueck, Abschnitt{Fuss: true, Von: h, Nach: -1, Ab: ank[h], An: best})
	for schritte := 0; schritte < 4*n+8; schritte++ {
		a := wegAn[h]
		e, x := verb[a.ein], verb[a.aus]
		f := ff[e.ff]
		rueck = append(rueck, Abschnitt{Von: e.von, Nach: x.nach, Ab: basis + int64(e.ab), An: basis + int64(x.an), Datum: s.Tage[f.tag].Datum, Fahrt: f.fahrt, PosVon: int(e.posVon), PosNach: int(x.posNach)})
		b := wegBereit[e.von]
		switch b.art {
		case 1:
			sp := s.Start[b.von]
			if sp.Gehen > 0 {
				rueck = append(rueck, Abschnitt{Fuss: true, Von: -1, Nach: e.von, Ab: sp.Bereit - int64(sp.Gehen), An: sp.Bereit})
			}
			slices.Reverse(rueck)
			w.Abschnitte = rueck
			return r.ohneUmwege(s, netz, zielGehen, platz, w)
		case 2:
			h = e.von
		case 3:
			rueck = append(rueck, Abschnitt{Fuss: true, Von: b.von, Nach: e.von, Ab: ank[b.von], An: ank[b.von] + int64(b.dauer)})
			h = b.von
		default:
			return Weg{} // darf nicht vorkommen: Einstieg ohne Herkunft
		}
	}
	return Weg{}
}

// stufe hält je Halt, was mit genau so vielen Fahrten geht wie ihre Nummer. Zeiten in Sekunden seit Netzstand.basis.
type stufe struct {
	an     []int32   // früheste Ankunft
	wegAn  []ankunft // Einstieg und Ausstieg dazu
	bereit []int32   // ab dann kann man hier einsteigen
	her    []int32   // von diesem Halt zu Fuß, sonst hierAngekommen oder vomStart
}

const (
	nie            = math.MaxInt32
	hierAngekommen = -1 // mit der letzten Fahrt der Stufe
	vomStart       = -2 // Startpunkt i steht als vomStart-i
)

func (x *suchplatz) stufe(i, halte int) *stufe {
	if i == len(x.stufen) {
		x.stufen = append(x.stufen, &stufe{an: make([]int32, halte), wegAn: make([]ankunft, halte), bereit: make([]int32, halte), her: make([]int32, halte)})
	}
	st := x.stufen[i]
	for h := range st.an { // wegAn und her gelten nur, wo an und bereit gesetzt sind
		st.an[h], st.bereit[h] = nie, nie
	}
	return st
}

// ohneUmwege liefert den Weg mit den wenigsten Umstiegen, der in derselben Minute ankommt wie w. Die Suche nach der frühesten Ankunft
// nimmt den ersten Weg, den sie findet. Das war oft ein Umweg: von Köln Hbf mit der S-Bahn hinaus nach Mülheim und dort in den RE5, der
// danach in Köln Hbf hält (#215). Ein Umstieg mehr bleibt nur, wenn er eine frühere Ankunft bringt. Bei gleich vielen bleibt w: Es
// steigt so früh ein wie möglich und hat an jedem Umstieg die meiste Zeit.
//
// Sie sucht erst ohne Umstieg, dann mit einem und so weiter, jedes Mal ein Durchgang über die Verbindungen bis zur Ankunft.
func (r *Router) ohneUmwege(s Suche, netz *Netzstand, zielGehen map[int32]int32, platz *suchplatz, w Weg) Weg {
	umstiege := w.Umstiege()
	if umstiege == 0 {
		return w
	}
	verb, basis, halte := netz.verb, netz.basis, len(r.p.Halte)
	minute := (w.Ankunft-s.Ab)/60*60 + 59
	spaetestens := int32(s.Ab + minute - basis)
	start := platz.stufe(0, halte)
	for i, sp := range s.Start {
		if t := int32(sp.Bereit - basis); t < start.bereit[sp.Halt] {
			start.bereit[sp.Halt], start.her[sp.Halt] = t, int32(vomStart-i)
		}
	}
	umstieg := int32(r.e.UmstiegHalt.D().Seconds())
	erste := sort.Search(len(verb), func(i int) bool { return basis+int64(verb[i].ab) >= s.Ab })
	for fahrten := 1; fahrten <= umstiege && !s.beendet(); fahrten++ {
		davor, jetzt := platz.stufen[fahrten-1], platz.stufe(fahrten, halte)
		for i := range platz.ein {
			platz.ein[i] = -1
		}
		beste, ziel := spaetestens, int32(-1)
		for ci := erste; ci < len(verb) && verb[ci].ab <= beste; ci++ {
			c := &verb[ci]
			if platz.ein[c.ff] < 0 {
				if davor.bereit[c.von] > c.ab {
					continue
				}
				platz.ein[c.ff] = int32(ci)
			}
			if c.an > beste || c.an >= jetzt.an[c.nach] {
				continue
			}
			jetzt.an[c.nach], jetzt.wegAn[c.nach] = c.an, ankunft{platz.ein[c.ff], int32(ci)}
			if g, ok := zielGehen[c.nach]; ok && c.an+g <= beste && (ziel < 0 || c.an+g < beste) {
				beste, ziel = c.an+g, c.nach
			}
			if c.an+umstieg < jetzt.bereit[c.nach] {
				jetzt.bereit[c.nach], jetzt.her[c.nach] = c.an+umstieg, hierAngekommen
			}
			for _, u := range r.n.Umstiege(c.nach) {
				if c.an+u.Dauer < jetzt.bereit[u.Halt] {
					jetzt.bereit[u.Halt], jetzt.her[u.Halt] = c.an+u.Dauer, c.nach
				}
			}
		}
		if ziel >= 0 {
			return r.wegAusStufen(s, netz, platz.stufen[:fahrten+1], ziel, beste)
		}
	}
	return w
}

// wegAusStufen setzt den Weg zusammen, der mit der letzten Stufe am Halt h ankommt und um an am Ziel ist.
func (r *Router) wegAusStufen(s Suche, netz *Netzstand, stufen []*stufe, h, an int32) Weg {
	zeit := func(t int32) int64 { return netz.basis + int64(t) }
	letzte := len(stufen) - 1
	rueck := []Abschnitt{{Fuss: true, Von: h, Nach: -1, Ab: zeit(stufen[letzte].an[h]), An: zeit(an)}}
	for i := letzte; i > 0; i-- {
		a := stufen[i].wegAn[h]
		e, x := netz.verb[a.ein], netz.verb[a.aus]
		f := netz.ff[e.ff]
		rueck = append(rueck, Abschnitt{Von: e.von, Nach: x.nach, Ab: zeit(e.ab), An: zeit(x.an), Datum: s.Tage[f.tag].Datum, Fahrt: f.fahrt, PosVon: int(e.posVon), PosNach: int(x.posNach)})
		davor := stufen[i-1]
		switch her := davor.her[e.von]; {
		case her <= vomStart:
			if sp := s.Start[vomStart-her]; sp.Gehen > 0 {
				rueck = append(rueck, Abschnitt{Fuss: true, Von: -1, Nach: e.von, Ab: sp.Bereit - int64(sp.Gehen), An: sp.Bereit})
			}
		case her == hierAngekommen:
			h = e.von
		default:
			rueck = append(rueck, Abschnitt{Fuss: true, Von: her, Nach: e.von, Ab: zeit(davor.an[her]), An: zeit(davor.bereit[e.von])})
			h = her
		}
	}
	slices.Reverse(rueck)
	return Weg{Gefunden: true, Ankunft: zeit(an), Abschnitte: rueck}
}

// Dauer einer Reise ab Beginn.
func (w Weg) Dauer(ab int64) time.Duration { return time.Duration(w.Ankunft-ab) * time.Second }

// Umstiege zählt die Fahrten minus eins.
func (w Weg) Umstiege() int {
	n := 0
	for _, a := range w.Abschnitte {
		if !a.Fuss {
			n++
		}
	}
	return max(n-1, 0)
}
