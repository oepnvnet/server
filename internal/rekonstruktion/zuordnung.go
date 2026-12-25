package rekonstruktion

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oepnvnet/server/internal/absturz"
	"github.com/oepnvnet/server/internal/einstellungen"
)

// Echtzeitquelle beschreibt, wie die Echtzeit einer Quelle zum Fahrplan der Auskunft passt.
type Echtzeitquelle struct {
	Name    string
	Direkt  bool   // Trip-IDs und stop_sequence passen zum Fahrplan
	Halte   string // GTFS-Quelle mit den Haltestellen der Echtzeit
	Fahrten string // GTFS-Quelle mit den Fahrten der Echtzeit (leer: keine)
	Strom   string // Teil der Abruf-Adresse innerhalb der Fahrt-Quelle (leer: alle)
	// IRIS: Meldungen der DB je Bahnhof, zugeordnet über Zugnummer und Soll-Minute (iris_echtzeit.go)
	IRIS       bool
	Kategorien []string // IRIS-Gattungen, deren Meldungen zählen
	Klassen    []string // Verkehrsklassen der Fahrten, die Meldungen bekommen können
}

// Zuordnungsregeln steuern, wie Echtzeit fremder Quellen Fahrten des Fahrplans findet.
type Zuordnungsregeln struct {
	Umkreis, UmkreisOhneNamen float64 // Meter
	Namensanteil              int     // Prozent
	Toleranz                  int64   // Sekunden: Soll gegen Soll
	Frueh, Spaet              int64   // Sekunden: Prognose gegen Soll
	Drift                     int64   // Sekunden: Änderung der Verspätung zwischen Halten
	Abstand                   int64   // Sekunden: Vorsprung der kleinsten Abweichung bei Gleichstand
	Pruefhalte, Mindesthalte  int
	MaxOffen                  int
	Stapel                    int           // Halte oder Fahrten je Abfrage
	Kerne                     int           // so viele Goroutinen ordnen zu
	Fassung                   time.Duration // es gilt die Fahrplanfassung der fremden Quelle, die so lange nach Beginn des Betriebstags vorlag
}

// Echtzeitplan nennt die Echtzeitquellen in Rangfolge und die Regeln der Zuordnung.
type Echtzeitplan struct {
	Quellen []Echtzeitquelle
	Regeln  Zuordnungsregeln
}

// NeuerEchtzeitplan bildet den Plan aus den Einstellungen. Eine Quelle passt direkt, wenn sie keinen
// Eintrag in auskunft.echtzeit_zuordnung hat oder ihre Fahrt-Quelle der Fahrplan der Auskunft ist.
func NeuerEchtzeitplan(e einstellungen.Auskunft) (Echtzeitplan, error) {
	eintraege := map[string]Echtzeitquelle{}
	for _, s := range e.EchtzeitZuordnung {
		rt, halte, fahrten, strom, err := einstellungen.ZuordnungEintrag(s)
		if err != nil {
			return Echtzeitplan{}, fmt.Errorf("auskunft.echtzeit_zuordnung: %w", err)
		}
		eintraege[rt] = Echtzeitquelle{Name: rt, Halte: halte, Fahrten: fahrten, Strom: strom}
	}
	plan := Echtzeitplan{Regeln: Zuordnungsregeln{
		Umkreis: float64(e.ZuordnungUmkreis), UmkreisOhneNamen: float64(e.ZuordnungUmkreisNamen), Namensanteil: e.ZuordnungNamensanteil,
		Toleranz: int64(e.ZuordnungToleranz.D().Seconds()), Frueh: int64(e.ZuordnungFrueh.D().Seconds()), Spaet: int64(e.ZuordnungSpaet.D().Seconds()),
		Drift: int64(e.ZuordnungDrift.D().Seconds()), Abstand: int64(e.ZuordnungAbstand.D().Seconds()), Pruefhalte: e.ZuordnungPruefhalte, Mindesthalte: e.ZuordnungMindesthalte, MaxOffen: e.ZuordnungMaxOffen,
		Stapel: e.ZuordnungStapel, Kerne: e.ZuordnungKerne, Fassung: e.ZuordnungFassung.D(),
	}}
	for _, q := range e.EchtzeitVorrang {
		if q == e.IRISEchtzeit {
			plan.Quellen = append(plan.Quellen, Echtzeitquelle{Name: q, IRIS: true, Kategorien: e.IRISEchtzeitKategorien, Klassen: e.IRISEchtzeitKlassen})
			continue
		}
		eq, ok := eintraege[q]
		if !ok || eq.Fahrten == e.FahrplanQuelle {
			eq = Echtzeitquelle{Name: q, Direkt: true}
		}
		plan.Quellen = append(plan.Quellen, eq)
	}
	return plan, nil
}

// Namen liefert die Quellen in Rangfolge.
func (ep Echtzeitplan) Namen() []string {
	n := make([]string, len(ep.Quellen))
	for i, q := range ep.Quellen {
		n[i] = q.Name
	}
	return n
}

// FremderHalt ist eine Haltestelle aus dem Fahrplan einer fremden Quelle.
type FremderHalt struct {
	ID, Name string
	Lat, Lon float64
}

// FremdeFahrt ist eine Sollfahrt aus dem Fahrplan einer fremden Quelle (Zeiten in Sekunden ab Basis).
type FremdeFahrt struct {
	Linie string
	Halte []FremdeHaltzeit
}

type FremdeHaltzeit struct {
	Seq    uint32
	StopID string
	An, Ab int32 // ohneZeit ohne Angabe
}

// fremdeZeile ist eine Echtzeitangabe einer fremden Quelle zu einem Halt.
type fremdeZeile struct {
	stop     string
	route    string
	seq      uint32
	t        uint32
	an, ab   int64 // Unix-Sekunden, 0 ohne Angabe
	anV, abV int32 // Verspätung in Sekunden
	mitAnV   bool
	mitAbV   bool
	hst, fst uint8
}

// prognose liefert die vorhergesagte Zeit (Abfahrt vor Ankunft) und, falls bekannt, das Soll in Sekunden ab Basis.
func (r fremdeZeile) prognose(basis int64) (zeit int64, soll int64, mitSoll bool) {
	switch {
	case r.ab != 0:
		zeit = r.ab
		if r.mitAbV {
			return zeit, r.ab - int64(r.abV) - basis, true
		}
	case r.an != 0:
		zeit = r.an
		if r.mitAnV {
			return zeit, r.an - int64(r.anV) - basis, true
		}
	}
	return zeit, 0, false
}

// Zuordnungsstand zählt je Quelle und Tag, wie viele fremde Fahrten eine Fahrt des Fahrplans fanden.
type Zuordnungsstand struct {
	Fahrten      int `json:"fahrten"`
	Zugeordnet   int `json:"zugeordnet"`
	Mehrdeutig   int `json:"mehrdeutig"`
	OhneTreffer  int `json:"ohne_treffer"`
	OhneHalte    int `json:"ohne_halte"` // keine Haltestelle der Fahrt im Fahrplan gefunden
	Verworfen    int `json:"verworfen"`  // Zeilen über zuordnung_max_offen
	Abgelegt     int `json:"abgelegt"`   // Zeilen von Fahrten, deren Sollfahrt keine oder mehrere Fahrten fand
	OffeneZeilen int `json:"offene_zeilen"`
}

type zuordnungErgebnis uint8

const (
	ergebnisOffen zuordnungErgebnis = iota
	ergebnisZugeordnet
	ergebnisMehrdeutig
	ergebnisOhneTreffer
	ergebnisOhneHalte
)

// zugeordnet merkt sich die Fahrt des Fahrplans und die Verspätung am Prüfhalt; seqHalt nennt je
// stop_sequence den Halt der Sollfahrt, falls die Echtzeit Halte-IDs außerhalb des Katalogs nutzt (VBN).
type zugeordnet struct {
	f       int32
	delta   int64
	seqHalt map[uint32]string
}

// fremdStand hält je Quelle und Tag Zuordnungen, wartende Zeilen und abgebildete Halte.
type fremdStand struct {
	mu         sync.Mutex
	fahrt      map[string]zugeordnet
	offen      map[string][]fremdeZeile
	ergebnis   map[string]zuordnungErgebnis
	soll       map[string]*FremdeFahrt // Sollfahrten der Quelle für wartende Fahrten (nil: nicht gefunden)
	route      map[string]string       // Linie (route_id) wartender Fahrten
	linie      map[string]string       // route_id → Linienname aus der Fahrt-Quelle
	halt       map[string][]int32      // fremder Halt → Halte des Fahrplans (leer: keiner)
	zeilen     int
	verworfen  int
	abgelegt   int
	endgueltig map[string]bool                 // Fahrten mit Sollfahrt ohne eindeutigen Treffer: neue Zeilen werden abgelegt
	zuletzt    atomic.Pointer[Zuordnungsstand] // Stand nach dem letzten ordneZu
}

func neuerFremdStand() *fremdStand {
	return &fremdStand{fahrt: map[string]zugeordnet{}, offen: map[string][]fremdeZeile{}, ergebnis: map[string]zuordnungErgebnis{},
		soll: map[string]*FremdeFahrt{}, halt: map[string][]int32{}, route: map[string]string{}, linie: map[string]string{}, endgueltig: map[string]bool{}}
}

// stand zählt die Zuordnungen. Läuft gerade eine, die auf ClickHouse wartet, gilt der Stand davor: /health wartet nicht mit.
func (s *fremdStand) stand() Zuordnungsstand {
	if !s.mu.TryLock() {
		if alt := s.zuletzt.Load(); alt != nil {
			return *alt
		}
		return Zuordnungsstand{}
	}
	defer s.mu.Unlock()
	return s.zaehle()
}

// zaehle: Aufruf mit gehaltenem s.mu.
func (s *fremdStand) zaehle() Zuordnungsstand {
	st := Zuordnungsstand{Fahrten: len(s.ergebnis), Verworfen: s.verworfen, Abgelegt: s.abgelegt, OffeneZeilen: s.zeilen}
	for _, e := range s.ergebnis {
		switch e {
		case ergebnisZugeordnet:
			st.Zugeordnet++
		case ergebnisMehrdeutig:
			st.Mehrdeutig++
		case ergebnisOhneTreffer:
			st.OhneTreffer++
		case ergebnisOhneHalte:
			st.OhneHalte++
		}
	}
	return st
}

// Zuordnung liefert den Stand der Zuordnung je fremder Quelle.
func (z *Zeitleiste) Zuordnung() map[string]Zuordnungsstand {
	z.mu.RLock()
	staende := make(map[string]*fremdStand, len(z.fremd))
	for q, s := range z.fremd {
		staende[q] = s
	}
	fest := z.zuordnungFest
	z.mu.RUnlock() // ordneZu hält den Stand und wartet auf die Zeitleiste
	m := map[string]Zuordnungsstand{}
	for q, s := range fest {
		m[q] = s
	}
	for q, s := range staende {
		m[q] = s.stand()
	}
	return m
}

// --- Halte -------------------------------------------------------------------------------------

// zuordnungsWoerter liefert die Wörter eines Haltestellennamens ab 3 Zeichen, Kürzel ausgeschrieben
// („Hbf“ → „hauptbahnhof“), Umlaute ersetzt, ohne Wiederholung.
func zuordnungsWoerter(name string) []string {
	r := strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss")
	var w []string
	for _, x := range woerter(name) {
		if x = r.Replace(x); len(x) >= 3 && !slices.Contains(w, x) {
			w = append(w, x)
		}
	}
	return w
}

// namenAehnlich prüft, ob mindestens anteil Prozent der Wörter des kürzeren Namens im anderen stehen.
func namenAehnlich(a, b []string, anteil int) bool {
	if len(a) > len(b) {
		a, b = b, a
	}
	if len(a) == 0 {
		return false
	}
	gleich := 0
	for _, x := range a {
		if slices.Contains(b, x) {
			gleich++
		}
	}
	return gleich*100 >= anteil*len(a)
}

func entfernung(lat1, lon1, lat2, lon2 float64) float64 {
	const r = 6371000.0
	dlat := (lat2 - lat1) * math.Pi / 180
	dlon := (lon2 - lon1) * math.Pi / 180 * math.Cos((lat1+lat2)/2*math.Pi/180)
	return r * math.Sqrt(dlat*dlat+dlon*dlon)
}

// haltGitter ordnet die Halte des Fahrplans Zellen von etwa umkreis Metern zu.
type haltGitter struct {
	zelleLat, zelleLon float64
	zellen             map[[2]int32][]int32
	woerter            [][]string
	kinder             map[int32][]int32 // Station → Halte
}

func (p *Fahrplan) gitter(umkreis float64) *haltGitter {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.hg != nil && p.hgUmkreis == umkreis {
		return p.hg
	}
	g := &haltGitter{zelleLat: umkreis / 111_320, zelleLon: umkreis / (111_320 * math.Cos(51*math.Pi/180)),
		zellen: map[[2]int32][]int32{}, woerter: make([][]string, len(p.Halte)), kinder: map[int32][]int32{}}
	for i, h := range p.Halte {
		if h.Lat != 0 || h.Lon != 0 {
			k := [2]int32{int32(math.Floor(h.Lat / g.zelleLat)), int32(math.Floor(h.Lon / g.zelleLon))}
			g.zellen[k] = append(g.zellen[k], int32(i))
		}
		g.woerter[i] = zuordnungsWoerter(h.Name)
		if h.Station >= 0 {
			g.kinder[h.Station] = append(g.kinder[h.Station], int32(i))
		}
	}
	p.hg, p.hgUmkreis = g, umkreis
	return g
}

// bildeHalt findet die Halte des Fahrplans zu einem fremden Halt: bei gleicher ID diesen Halt mit seiner
// Station und deren Bahnsteigen, dazu alle Halte im Umkreis mit ähnlichem Namen oder ganz nah. DELFI-Original
// führt manche Haltestelle unter zwei IDs (etwa de:03241:841:3:845 und 000090841005, gleiche Koordinate);
// die gleiche ID allein fände dann nur eine davon.
func (p *Fahrplan) bildeHalt(h FremderHalt, r Zuordnungsregeln) []int32 {
	g := p.gitter(r.Umkreis)
	var menge []int32
	if i, ok := p.HaltNach[h.ID]; ok {
		st := i
		if p.Halte[i].Station >= 0 {
			st = p.Halte[i].Station
		}
		menge = append([]int32{st}, g.kinder[st]...)
		if !slices.Contains(menge, i) {
			menge = append(menge, i)
		}
	}
	if h.Lat == 0 && h.Lon == 0 {
		return menge
	}
	w := zuordnungsWoerter(h.Name)
	la, lo := int32(math.Floor(h.Lat/g.zelleLat)), int32(math.Floor(h.Lon/g.zelleLon))
	for dy := int32(-1); dy <= 1; dy++ {
		for dx := int32(-1); dx <= 1; dx++ {
			for _, i := range g.zellen[[2]int32{la + dy, lo + dx}] {
				x := p.Halte[i]
				d := entfernung(h.Lat, h.Lon, x.Lat, x.Lon)
				if (d <= r.UmkreisOhneNamen || (d <= r.Umkreis && namenAehnlich(w, g.woerter[i], r.Namensanteil))) && !slices.Contains(menge, i) {
					menge = append(menge, i)
				}
			}
		}
	}
	return menge
}

// --- Fahrten -----------------------------------------------------------------------------------

// punkt ist ein geprüfter Halt einer fremden Fahrt.
type punkt struct {
	stop     string // fremder Halt
	halte    []int32
	soll     int64 // Sekunden ab Basis
	mitSoll  bool
	prognose int64 // Unix-Sekunden, 0 ohne
}

type kandidat struct {
	f   int32
	pos int32
}

// waehle nimmt bis zu n Elemente gleichmäßig verteilt, erstes und letztes eingeschlossen.
func waehle[T any](x []T, n int) []T {
	if len(x) <= n {
		return x
	}
	aus := make([]T, 0, n)
	for i := range n {
		aus = append(aus, x[i*(len(x)-1)/max(n-1, 1)])
	}
	return aus
}

// punkte bildet die Prüfhalte einer fremden Fahrt: aus ihrer Sollfahrt, sonst aus der Echtzeit.
// Hat die Sollfahrt an allen Halten dieselbe Zeit (Fehler im Fahrplan, etwa BSAG bei gtfs.de), stimmt nur
// die erste Abfahrt; dann zählt nur der erste Halt, bei Gleichstand entscheidet der Linienname.
func punkte(zeilen []fremdeZeile, soll *FremdeFahrt, halt map[string][]int32, basis int64, n int) []punkt {
	var alle []punkt
	if soll != nil {
		flach := true
		for _, h := range soll.Halte {
			s := h.Ab
			if s == ohneZeit {
				s = h.An
			}
			if s == ohneZeit || len(halt[h.StopID]) == 0 {
				continue
			}
			if len(alle) > 0 && alle[0].soll != int64(s) {
				flach = false
			}
			alle = append(alle, punkt{stop: h.StopID, halte: halt[h.StopID], soll: int64(s), mitSoll: true})
		}
		if flach && len(alle) > 1 {
			return alle[:1]
		}
	}
	if len(alle) == 0 {
		// je Halt die neueste Angabe, nach Zeit und bei gleicher Zeit nach Halt geordnet; die Reihenfolge der
		// Zeilen (ClickHouse liefert sie je Abfrage anders) spielt keine Rolle
		letzte := map[string]fremdeZeile{}
		for _, r := range zeilen {
			if r.an == 0 && r.ab == 0 {
				continue
			}
			if alt, ok := letzte[r.stop]; !ok || neuer(r, alt) {
				letzte[r.stop] = r
			}
		}
		for stop, r := range letzte {
			if len(halt[stop]) == 0 {
				continue
			}
			zeit, s, mit := r.prognose(basis)
			alle = append(alle, punkt{stop: stop, halte: halt[stop], soll: s, mitSoll: mit, prognose: zeit})
		}
		slices.SortFunc(alle, func(a, b punkt) int {
			return cmp.Or(cmp.Compare(a.prognose, b.prognose), strings.Compare(a.stop, b.stop))
		})
	}
	return waehle(alle, n)
}

// neuer meldet, ob Zeile a nach b kommt: spätere Abrufzeit, dann höhere stop_sequence, dann die Werte selbst.
func neuer(a, b fremdeZeile) bool {
	if a.t != b.t {
		return a.t > b.t
	}
	return cmp.Or(cmp.Compare(a.seq, b.seq), cmp.Compare(a.ab, b.ab), cmp.Compare(a.an, b.an), cmp.Compare(a.abV, b.abV), cmp.Compare(a.anV, b.anV),
		vergleicheBool(a.mitAbV, b.mitAbV), vergleicheBool(a.mitAnV, b.mitAnV)) > 0
}

func vergleicheBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}

// passt prüft einen Punkt gegen Position k der Fahrt; delta ist die Verspätung am ersten Punkt
// (nur bei Prognosen ohne Soll, sonst mitDelta = false).
func passt(p *Fahrplan, k int32, x punkt, basis int64, r Zuordnungsregeln, delta int64, mitDelta bool) (int64, bool) {
	soll := int64(p.Ab[k])
	if x.mitSoll {
		return 0, abs64(soll-x.soll) <= r.Toleranz
	}
	d := x.prognose - (basis + soll)
	if d < -r.Frueh || d > r.Spaet {
		return d, false
	}
	return d, !mitDelta || abs64(d-delta) <= r.Drift
}

func abs64(x int64) int64 {
	if x < 0 {
		return -x
	}
	return x
}

// finde sucht die Fahrt des Fahrplans zu den Prüfhalten einer fremden Fahrt. index liefert je Halt die
// Positionen aktiver Fahrten. linie (leer: unbekannt) entscheidet bei Gleichstand.
func finde(p *Fahrplan, pk []punkt, index map[int32][]kandidat, basis int64, r Zuordnungsregeln, linie string) (zugeordnet, zuordnungErgebnis) {
	if len(pk) == 0 {
		return zugeordnet{}, ergebnisOhneHalte
	}
	anker := pk[0]
	bestes := map[int32]int{}
	deltas := map[int32]int64{}
	kosten := map[int32]int64{} // Abweichung am Prüfhalt: Soll gegen Soll oder Verspätung
	for _, h := range anker.halte {
		for _, c := range index[h] {
			d, ok := passt(p, p.Start[c.f]+c.pos, anker, basis, r, 0, false)
			if !ok {
				continue
			}
			punkte := 1
			a, e := p.Positionen(c.f)
			for _, x := range pk[1:] {
				for k := a; k < e; k++ {
					if !slices.Contains(x.halte, p.HaltIdx[k]) {
						continue
					}
					if _, ok := passt(p, k, x, basis, r, d, !anker.mitSoll); ok {
						punkte++
						break
					}
				}
			}
			k := abs64(d)
			if anker.mitSoll {
				k = abs64(int64(p.Ab[p.Start[c.f]+c.pos]) - anker.soll)
			}
			// bei gleicher Wertung die kleinere Verspätung, unabhängig von der Reihenfolge der Kandidaten
			if alt, ok := bestes[c.f]; !ok || punkte > alt || (punkte == alt && (k < kosten[c.f] || (k == kosten[c.f] && d < deltas[c.f]))) {
				bestes[c.f], deltas[c.f], kosten[c.f] = punkte, d, k
			}
		}
	}
	noetig := min(r.Mindesthalte, len(pk))
	hoechst := 0
	var beste []int32
	for f, n := range bestes {
		switch {
		case n < noetig:
		case n > hoechst:
			hoechst, beste = n, []int32{f}
		case n == hoechst:
			beste = append(beste, f)
		}
	}
	if len(beste) > 1 && linie != "" {
		w := strings.ToLower(strings.ReplaceAll(linie, " ", ""))
		var gleich []int32
		for _, f := range beste {
			if strings.ToLower(strings.ReplaceAll(p.Linien[p.Fahrten[f].Linie].Name, " ", "")) == w {
				gleich = append(gleich, f)
			}
		}
		if len(gleich) > 0 {
			beste = gleich
		}
	}
	if len(beste) > 1 {
		// bei gleicher Abweichung die kleinere trip_id vorn: beste kommt aus einer Map, und die Nummern der Fahrten
		// wechseln mit jedem Laden des Fahrplans
		slices.SortFunc(beste, func(a, b int32) int {
			return cmp.Or(cmp.Compare(kosten[a], kosten[b]), strings.Compare(p.Fahrten[a].ID, p.Fahrten[b].ID))
		})
		if kosten[beste[1]]-kosten[beste[0]] >= r.Abstand {
			beste = beste[:1]
		}
	}
	switch len(beste) {
	case 0:
		return zugeordnet{}, ergebnisOhneTreffer
	case 1:
		return zugeordnet{f: beste[0], delta: deltas[beste[0]]}, ergebnisZugeordnet
	}
	return zugeordnet{}, ergebnisMehrdeutig
}

// baueIndex sammelt je gesuchtem Halt die Positionen der am Tag aktiven Fahrten, auf kerne Goroutinen
// verteilt (je Teil der Fahrten ein eigener Index, danach zusammengeführt in Reihenfolge der Fahrten).
func baueIndex(p *Fahrplan, d Datum, gesucht []bool, kerne int) (map[int32][]kandidat, error) {
	index := map[int32][]kandidat{}
	if !slices.Contains(gesucht, true) {
		return index, nil
	}
	aktiv := p.Aktiv(d)
	teile := max(1, min(kerne, len(aktiv)/1000+1))
	je := make([]map[int32][]kandidat, teile)
	if err := jeKern(teile, teile, func(t int) {
		m := map[int32][]kandidat{}
		for _, f := range aktiv[t*len(aktiv)/teile : (t+1)*len(aktiv)/teile] {
			a, e := p.Positionen(f)
			for k := a; k < e; k++ {
				if h := p.HaltIdx[k]; gesucht[h] {
					m[h] = append(m[h], kandidat{f: f, pos: k - a})
				}
			}
		}
		je[t] = m
	}); err != nil {
		return nil, err
	}
	for _, m := range je {
		for h, l := range m {
			index[h] = append(index[h], l...)
		}
	}
	return index, nil
}

// jeKern ruft f für 0 ≤ i < n auf, verteilt auf höchstens kerne Goroutinen. Stürzt ein Aufruf ab, beginnt kein weiterer, und der
// Absturz kommt als Fehler zurück.
func jeKern(n, kerne int, f func(i int)) error {
	var wg sync.WaitGroup
	var naechster atomic.Int64
	fehler := make([]error, max(1, min(kerne, n)))
	arbeite := func(err *error) {
		defer naechster.Store(int64(n)) // am Ende ohnehin erreicht; nach einem Absturz hören die übrigen auf
		defer absturz.Fange(err)
		for i := naechster.Add(1) - 1; i < int64(n); i = naechster.Add(1) - 1 {
			f(int(i))
		}
	}
	if len(fehler) == 1 {
		arbeite(&fehler[0])
		return fehler[0]
	}
	for i := range fehler {
		wg.Go(func() { arbeite(&fehler[i]) })
	}
	wg.Wait()
	return errors.Join(fehler...)
}

// positionen ordnet die Zeilen einer zugeordneten fremden Fahrt Positionen der Fahrt zu (-1: kein Halt)
// und ergänzt Zeiten aus Verspätungen ohne Uhrzeit.
func positionen(p *Fahrplan, zu zugeordnet, zeilen []fremdeZeile, halt map[string][]int32, basis int64) (pos []int32, an, ab []int64) {
	a, e := p.Positionen(zu.f)
	pos, an, ab = make([]int32, len(zeilen)), make([]int64, len(zeilen)), make([]int64, len(zeilen))
	// passende Positionen je fremdem Halt einmal je Fahrt (eine Fahrt hat viele Zeilen je Halt)
	passend := map[string][]int32{}
	for i, r := range zeilen {
		pos[i] = -1
		schluessel := r.stop
		if zu.seqHalt != nil && len(halt[r.stop]) == 0 {
			schluessel = zu.seqHalt[r.seq]
		}
		ks, ok := passend[schluessel]
		if !ok {
			menge := halt[schluessel]
			for k := a; k < e; k++ {
				if slices.Contains(menge, p.HaltIdx[k]) {
					ks = append(ks, k)
				}
			}
			passend[schluessel] = ks
		}
		zeit, _, _ := r.prognose(basis)
		besser := int64(math.MaxInt64)
		for _, k := range ks {
			abstand := int64(k - a) // ohne Uhrzeit: erste passende Position
			if zeit != 0 {
				abstand = abs64(basis + int64(p.Ab[k]) + zu.delta - zeit)
			}
			if abstand < besser {
				besser, pos[i] = abstand, k-a
			}
		}
		an[i], ab[i] = r.an, r.ab
		if pos[i] >= 0 {
			if an[i] == 0 && r.mitAnV {
				an[i] = basis + int64(p.An[a+pos[i]]) + int64(r.anV)
			}
			if ab[i] == 0 && r.mitAbV {
				ab[i] = basis + int64(p.Ab[a+pos[i]]) + int64(r.abV)
			}
		}
	}
	return pos, an, ab
}
