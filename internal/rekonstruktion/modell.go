// Package rekonstruktion beantwortet im Nachhinein, wann man von A nach B angekommen wäre:
// laut Fahrplan, als realistischer Reisender mit dem damaligen Wissen und rückblickend bestmöglich.
package rekonstruktion

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"
)

// Datum ist ein Kalendertag als Zahl der Tage seit dem 01.01.1970.
type Datum int32

func DatumAus(t time.Time) Datum {
	j, m, d := t.Date()
	return Datum(time.Date(j, m, d, 0, 0, 0, 0, time.UTC).Unix() / 86400)
}

func (d Datum) Zeit() time.Time { return time.Unix(int64(d)*86400, 0).UTC() }

func (d Datum) String() string { return d.Zeit().Format(time.DateOnly) }

// Basis liefert den Bezugspunkt der GTFS-Zeiten eines Betriebstags: Mittag minus 12 Stunden Ortszeit.
// So bleiben Fahrten an Tagen mit Zeitumstellung richtig.
func (d Datum) Basis(zone *time.Location) int64 {
	j, m, t := d.Zeit().Date()
	return time.Date(j, m, t, 12, 0, 0, 0, zone).Add(-12 * time.Hour).Unix()
}

// Halt ist eine Haltestelle, ein Bahnsteig oder eine Station.
type Halt struct {
	ID       string
	Name     string
	Lat, Lon float64
	Station  int32 // Index der übergeordneten Station, -1 ohne
}

type Linie struct {
	ID        string
	Name      string
	Typ       uint16 // route_type
	Betreiber string // Name des Unternehmens (betreiberRegeln), aus gtfs_betreiber
	agency    string // Name im Fahrplan, sobald Betreiber ein anderer sein kann (benenneBetreiber); lesen mit agencyName
}

type Fahrt struct {
	ID       string
	Linie    int32
	Ziel     string
	Nummer   string
	Kalender int32
	// OhneSollzeiten: an allen Halten dieselbe Soll-Zeit (Fehler der Quelle); keine Verspätung berechenbar
	OhneSollzeiten bool
}

// MarkiereOhneSollzeiten markiert Fahrten mit mindestens mindest Halten, die an allen Halten dieselbe
// Soll-Zeit haben, und liefert ihre Zahl. mindest 0 schaltet die Prüfung ab.
func (p *Fahrplan) MarkiereOhneSollzeiten(mindest int) int {
	n := 0
	for f := range p.Fahrten {
		a, e := p.Positionen(int32(f))
		flach := mindest > 0 && int(e-a) >= mindest
		for k := a; flach && k < e; k++ {
			flach = p.An[k] == p.An[a] && p.Ab[k] == p.An[a]
		}
		p.Fahrten[f].OhneSollzeiten = flach
		if flach {
			n++
		}
	}
	p.ohneSollzeiten = n
	return n
}

// OhneSollzeiten liefert die Zahl der Fahrten ohne verwertbare Sollzeiten.
func (p *Fahrplan) OhneSollzeiten() int { return p.ohneSollzeiten }

// Kalender gibt an, an welchen Tagen eine service_id fährt.
type Kalender struct {
	ID       string
	Tage     uint8 // Bit 0 Montag … Bit 6 Sonntag
	Von, Bis Datum
	Plus     []Datum // Ausnahme: fährt zusätzlich
	Minus    []Datum // Ausnahme: fährt nicht
}

func (k *Kalender) Aktiv(d Datum) bool {
	for _, x := range k.Minus {
		if x == d {
			return false
		}
	}
	for _, x := range k.Plus {
		if x == d {
			return true
		}
	}
	if d < k.Von || d > k.Bis {
		return false
	}
	wochentag := (int(d.Zeit().Weekday()) + 6) % 7 // Montag = 0
	return k.Tage&(1<<wochentag) != 0
}

// Fahrplan ist eine Version des Soll-Fahrplans. Die Halte der Fahrten liegen hintereinander:
// Fahrt f belegt die Positionen Start[f] bis Ende[f]-1.
type Fahrplan struct {
	Quelle   string
	Version  string
	Zone     *time.Location
	Halte    []Halt
	HaltNach map[string]int32
	Linien   []Linie
	Fahrten  []Fahrt
	Kalender []Kalender

	// Start und Ende je Fahrt in HaltIdx, Seq, An, Ab; Fahrten mit gleichem Inhalt teilen ihre Positionen
	Start   []int32
	Ende    []int32
	HaltIdx []int32
	Seq     []uint32
	An, Ab  []int32 // Sekunden ab Mittag minus 12 h des Betriebstags

	fahrtHash []uint64 // Fahrt → cityHash64(trip_id)
	// nachHash: alle Fahrten nach (fahrtHash, Fahrt) sortiert, für FahrtNachHash; 4 Byte je Fahrt statt einer Map
	// (3,6 Mio. Fahrten: 15 MB statt rund 100 MB, aufgebaut in einem Bruchteil der Zeit)
	nachHash []int32
	// hashFach: je Wert der obersten hashFachBits Bits die erste Stelle in nachHash. Hashes sind gleichverteilt, ein Fach
	// hält so nur wenige Fahrten: Eine Tagesdatei sucht rund 500.000 Fahrten, die Suche über alle war zwei Fünftel der
	// Rechenzeit einer Reise. Entsteht bei der ersten Suche.
	hashFach      []int32
	hashFachBauen sync.Once

	mu             sync.Mutex // schützt aktiv und zeitraum, die bei gleichzeitigen Anfragen entstehen
	aktiv          map[Datum][]int32
	bits           map[Datum]bitListe          // aktiv als Bitliste (Musterindex)
	aktivReihe     []Datum                     // Tage in aktiv und bits, älteste zuerst (merkeTag)
	weicht         map[int32][]int32           // doppelte Fahrten: je Fahrt die Fahrten, denen sie weicht (sucheDoppelte)
	doppelt        map[Datum]map[int32][]int32 // je Tag zu jeder behaltenen Fahrt die weggelassenen
	ende           map[Datum]int32             // späteste Ankunft der an einem Tag aktiven Fahrten
	ohneSollzeiten int
	// spaetesterBeginn: Fahrten, die laut Soll erst so viele Sekunden nach Beginn des Betriebstags abfahren, sind ein
	// Fehler im Fahrplan und verkehren nie (begrenzeBeginn); 0: keine Grenze
	spaetesterBeginn int32
	// eigenePositionen: Fahrten, die beim Ersetzen der Sollzeiten eigene Positionen bekamen (geteilter Inhalt,
	// verschiedener Ersatz)
	eigenePositionen int
	hg               *haltGitter // Halte nach Lage, für die Zuordnung fremder Echtzeit
	hgUmkreis        float64
	zeitraum         [2]int32 // früheste Abfahrt, späteste Ankunft aller Fahrten (Sekunden ab Basis)
	zeitGesetzt      bool
	zielNamen        sync.Map // Halt → lesbares Ziel (zielName)
	idxEinmal        sync.Once
	idx              *musterIndex // Fahrten nach Haltemuster für Tafel, Karte und Suche (index)
}

// Zeitraum liefert früheste Abfahrt und späteste Ankunft aller Fahrten (Sekunden ab Basis des
// Betriebstags). Ein Betriebstag kann nur in diesem Bereich Fahrten haben.
func (p *Fahrplan) Zeitraum() (int32, int32) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.zeitGesetzt {
		von, bis := int32(math.MaxInt32), int32(math.MinInt32)
		for f := range p.Fahrten {
			e, l := p.Spanne(int32(f))
			von, bis = min(von, e), max(bis, l)
		}
		p.zeitraum, p.zeitGesetzt = [2]int32{von, bis}, true
	}
	return p.zeitraum[0], p.zeitraum[1]
}

// ZieleErgaenzen setzt bei Fahrten ohne Ziel (DELFI von gtfs.de liefert kein headsign) den Namen des letzten
// Halts, bei Bahnsteigen den der Station.
func (p *Fahrplan) ZieleErgaenzen() {
	for f := range p.Fahrten {
		if p.Fahrten[f].Ziel != "" {
			continue
		}
		_, e := p.Positionen(int32(f))
		h := p.HaltIdx[e-1]
		if s := p.Halte[h].Station; s >= 0 {
			h = s
		}
		p.Fahrten[f].Ziel = p.Halte[h].Name
	}
}

// Positionen liefert Anfang und Ende (exklusiv) der Halte einer Fahrt.
func (p *Fahrplan) Positionen(f int32) (int32, int32) { return p.Start[f], p.Ende[f] }

const hashFachBits = 20

// FahrtNachHash findet eine Fahrt über cityHash64 ihrer trip_id.
func (p *Fahrplan) FahrtNachHash(h uint64) (int32, bool) {
	p.hashFachBauen.Do(func() {
		x := make([]int32, 1<<hashFachBits+1)
		for _, f := range p.nachHash {
			x[p.fahrtHash[f]>>(64-hashFachBits)+1]++
		}
		for i := 1; i < len(x); i++ {
			x[i] += x[i-1]
		}
		p.hashFach = x
	})
	fach := h >> (64 - hashFachBits)
	i, ende := int(p.hashFach[fach]), int(p.hashFach[fach+1])
	for i < ende && p.fahrtHash[p.nachHash[i]] < h {
		i++
	}
	if i >= len(p.nachHash) || p.fahrtHash[p.nachHash[i]] != h {
		return 0, false
	}
	for i+1 < len(p.nachHash) && p.fahrtHash[p.nachHash[i+1]] == h { // doppelte trip_id: die letzte Fahrt gilt
		i++
	}
	return p.nachHash[i], true
}

// TagesEnde liefert die späteste Ankunft (Sekunden ab Basis) der Fahrten, die am Betriebstag d verkehren; ohne
// Fahrt an d die späteste Ankunft aller Fahrten. Ein Tag ist vorbei, wenn seine Fahrten es sind: einzelne lange
// Fahrten an anderen Tagen (Fernbusse bis 68:55 im DELFI-Fahrplan) halten ihn so nicht offen.
func (p *Fahrplan) TagesEnde(d Datum) int32 {
	p.mu.Lock()
	e, ok := p.ende[d]
	p.mu.Unlock()
	if ok {
		return e
	}
	aktiv := p.Aktiv(d)
	if len(aktiv) == 0 {
		_, e = p.Zeitraum()
	} else {
		e = math.MinInt32
		for _, f := range aktiv {
			_, l := p.Spanne(f)
			e = max(e, l)
		}
	}
	p.mu.Lock()
	if p.ende == nil {
		p.ende = map[Datum]int32{}
	}
	p.ende[d] = e
	p.mu.Unlock()
	return e
}

// Aktiv liefert die Fahrten, die am Betriebstag d verkehren, doppelte nur einmal (zwischengespeichert).
func (p *Fahrplan) Aktiv(d Datum) []int32 {
	p.mu.Lock()
	defer p.mu.Unlock()
	if a, ok := p.aktiv[d]; ok {
		return a
	}
	jeKalender := make([]int8, len(p.Kalender))
	var a []int32
	for f := range p.Fahrten {
		k := p.Fahrten[f].Kalender
		if k < 0 || p.beginntNie(int32(f)) {
			continue
		}
		if jeKalender[k] == 0 {
			jeKalender[k] = -1
			if p.Kalender[k].Aktiv(d) {
				jeKalender[k] = 1
			}
		}
		if jeKalender[k] == 1 {
			a = append(a, int32(f))
		}
	}
	a, doppelt := p.ohneDoppelte(a)
	if p.aktiv == nil {
		p.aktiv = map[Datum][]int32{}
	}
	if p.doppelt == nil {
		p.doppelt = map[Datum]map[int32][]int32{}
	}
	p.aktiv[d], p.doppelt[d] = a, doppelt
	p.merkeTag(d)
	return a
}

// begrenzeBeginn setzt den spätesten Beginn einer Fahrt und liefert die Zahl der Fahrten dahinter. Im DELFI-Fahrplan steht
// eine Buslinie mit Zeiten von 90:09 bis 90:55 Uhr; sie hielt jeden ihrer Tage fast vier Tage offen (#102). Fahrten, die
// am Betriebstag beginnen und Tage dauern (Fernbusse bis 68:55), bleiben.
func (p *Fahrplan) begrenzeBeginn(sekunden int32) (n int) {
	p.spaetesterBeginn = sekunden
	for f := range p.Fahrten {
		if p.beginntNie(int32(f)) {
			n++
		}
	}
	return n
}

func (p *Fahrplan) beginntNie(f int32) bool {
	return p.spaetesterBeginn > 0 && p.Ab[p.Start[f]] >= p.spaetesterBeginn
}

// aktivTageMax: so viele Tage behalten Aktiv und aktivBits zwischengespeichert (je Tag rund 3,7 MB mit dem DELFI-Fahrplan);
// genug für Reise über vier Wochen, die Karte und morgen. Bisher wuchs der Speicher mit jedem je gefragten Tag.
const aktivTageMax = 40

// merkeTag hält die Reihenfolge der zwischengespeicherten Tage und entfernt den am längsten nicht neu angelegten,
// sobald mehr als aktivTageMax Tage da sind (Aufruf mit gehaltenem p.mu).
func (p *Fahrplan) merkeTag(d Datum) {
	if !slices.Contains(p.aktivReihe, d) {
		p.aktivReihe = append(p.aktivReihe, d)
	}
	for len(p.aktivReihe) > aktivTageMax {
		alt := p.aktivReihe[0]
		p.aktivReihe = p.aktivReihe[1:]
		delete(p.aktiv, alt)
		delete(p.bits, alt)
		delete(p.doppelt, alt)
	}
}

// Gueltig meldet, ob der Fahrplan den Betriebstag abdeckt.
func (p *Fahrplan) Gueltig(d Datum) error {
	var von, bis Datum = 1 << 30, 0
	for i := range p.Kalender {
		von, bis = min(von, p.Kalender[i].Von), max(bis, p.Kalender[i].Bis)
		for _, x := range p.Kalender[i].Plus {
			von, bis = min(von, x), max(bis, x)
		}
	}
	if d < von || d > bis {
		return fmt.Errorf("Für den %s haben wir keinen Fahrplan, nur für die Zeit vom %s bis %s.", d.Zeit().Format("02.01.2006"), von.Zeit().Format("02.01.2006"), bis.Zeit().Format("02.01.2006"))
	}
	return nil
}

// deckt meldet, ob der Fahrplan am Betriebstag Fahrten hat: Der Tag liegt in seinem Zeitraum, und mindestens eine fährt.
func (p *Fahrplan) deckt(d Datum) error {
	if err := p.Gueltig(d); err != nil {
		return err
	}
	if len(p.Aktiv(d)) == 0 {
		return fmt.Errorf("Der Fahrplan %s (Version %s) hat am %s keine Fahrt.", p.Quelle, p.Version, d.Zeit().Format("02.01.2006"))
	}
	return nil
}

// giltErstAb liefert den ersten Tag nach d, an dem der Fahrplan eine Fahrt hat, wenn er an d keine hat.
func (p *Fahrplan) giltErstAb(d Datum) (Datum, bool) {
	if p.deckt(d) == nil {
		return 0, false
	}
	for ab := d + 1; ab <= d+60; ab++ {
		if p.deckt(ab) == nil {
			return ab, true
		}
	}
	return 0, false
}

// Indexe baut die Nachschlagetabellen nach dem Laden.
func (p *Fahrplan) Indexe(fahrtHashes []uint64) {
	p.fahrtHash, p.nachHash = fahrtHashes, sortiereNachHash(fahrtHashes)
	p.indexeOhneSortieren()
}

// indexeOhneSortieren baut die Nachschlagetabellen außer nachHash (aus der Fahrplandatei schon geordnet).
func (p *Fahrplan) indexeOhneSortieren() {
	p.HaltNach = make(map[string]int32, len(p.Halte))
	for i, h := range p.Halte {
		p.HaltNach[h.ID] = int32(i)
	}
	p.mu.Lock()
	p.aktiv, p.bits, p.doppelt, p.ende, p.zeitGesetzt, p.aktivReihe = nil, nil, nil, nil, false, nil
	p.idxEinmal, p.idx = sync.Once{}, nil // Fahrten oder Halte geändert: der Musterindex entsteht neu
	p.mu.Unlock()
}

// sortiereNachHash liefert die Fahrten nach (Hash, Fahrt) geordnet; sortiert werden Paare am Stück, nicht Verweise
// (3,6 Mio. Fahrten: 0,3 statt 2,7 s).
func sortiereNachHash(hashes []uint64) []int32 {
	type paar struct {
		h uint64
		f int32
	}
	l := make([]paar, len(hashes))
	for f, h := range hashes {
		l[f] = paar{h, int32(f)}
	}
	slices.SortFunc(l, func(a, b paar) int { return cmp.Or(cmp.Compare(a.h, b.h), cmp.Compare(a.f, b.f)) })
	aus := make([]int32, len(l))
	for i, x := range l {
		aus[i] = x.f
	}
	return aus
}

// Spanne liefert erste Abfahrt und letzte Ankunft (Soll, Sekunden ab Basis) einer Fahrt.
func (p *Fahrplan) Spanne(f int32) (int32, int32) {
	a, e := p.Positionen(f)
	return p.Ab[a], p.An[e-1]
}

// FuegeFahrt hängt eine Fahrt mit ihren Halten an (Halte nach stop_sequence sortiert).
func (p *Fahrplan) FuegeFahrt(f Fahrt, halte []int32, seq []uint32, an, ab []int32) {
	p.FuegeFahrten([]Fahrt{f}, halte, seq, an, ab)
}

// FuegeFahrten fügt Fahrten mit gleichem Inhalt (Halte, Zeiten) hinzu; sie teilen eine Folge von Positionen.
func (p *Fahrplan) FuegeFahrten(fs []Fahrt, halte []int32, seq []uint32, an, ab []int32) {
	a := int32(len(p.HaltIdx))
	p.HaltIdx = append(p.HaltIdx, halte...)
	p.Seq = append(p.Seq, seq...)
	p.An = append(p.An, an...)
	p.Ab = append(p.Ab, ab...)
	e := int32(len(p.HaltIdx))
	for _, f := range fs {
		p.Fahrten = append(p.Fahrten, f)
		p.Start = append(p.Start, a)
		p.Ende = append(p.Ende, e)
	}
}

// Straffe kürzt die Listen des Fahrplans auf ihre Länge (beim Anhängen entsteht Reserve).
func (p *Fahrplan) Straffe() {
	p.HaltIdx, p.Seq, p.An, p.Ab = slices.Clip(slices.Clone(p.HaltIdx)), slices.Clip(slices.Clone(p.Seq)), slices.Clip(slices.Clone(p.An)), slices.Clip(slices.Clone(p.Ab))
	p.Start, p.Ende, p.Fahrten = slices.Clone(p.Start), slices.Clone(p.Ende), slices.Clone(p.Fahrten)
}

func unixZeit(t int64) time.Time { return time.Unix(t, 0) }

// ZugNummer bereinigt die Nummer einer Fahrt (trip_short_name): ohne Leerraum und ohne führende Nullen,
// „005431“ wird „5431“. Nummern aus Ziffern und Buchstaben bleiben, wie sie sind.
func ZugNummer(s string) string {
	s = strings.TrimSpace(s)
	for _, c := range s {
		if c < '0' || c > '9' {
			return s
		}
	}
	if t := strings.TrimLeft(s, "0"); t != "" {
		return t
	}
	return s
}
