package rekonstruktion

import (
	"cmp"
	"context"
	"maps"
	"math"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

const keinWert = math.MinInt16

// Ist als Zeitpunkt: alles, was je bekannt wurde.
const Ist = math.MaxUint32

// Soll als Zeitpunkt: nichts ist bekannt.
const Soll = 0

const fahrtAusgefallen = 0x80

// aenderung ist eine Echtzeitangabe zu einem Halt einer Fahrt (8 Byte; 11.10.2026 von 12 Byte verkleinert, damit
// die Echtzeit von vier Wochen für die Sicht „Reise“ in den Speicher passt).
type aenderung struct {
	t      uint16 // Abrufzeit als Schritt seit Zeitleiste.t0 (auskunft.echtzeit_abruf_raster je Schritt)
	ps     uint16 // Bits 0–11: Position des Halts in der Fahrt; 12–13: Halt-Status (0 planmäßig, 1 ausgelassen, 2 keine Daten; aus IRIS siehe irisAnAus); 14: aus IRIS; 15: Fahrt ausgefallen
	an, ab int16  // Verspätung in Sekunden, keinWert = ohne Angabe
}

const (
	posMaske      = 0x0fff
	maxPos        = posMaske
	irisPs        = 0x4000
	ausgefallenPs = 0x8000
)

// Halt-Status einer Angabe aus IRIS, das Ankunft und Abfahrt getrennt meldet: Endet ein Zug vorzeitig, entfällt am letzten
// Halt nur die Abfahrt. 0: der Halt gilt, für die Seite mit Zeit, ohne Zeit für beide.
const (
	irisAnAus   = 1 // die Ankunft entfällt
	irisAbAus   = 2 // die Abfahrt entfällt
	irisGeplant = 3 // die Seiten, an denen an und ab 1 sind, gelten, ohne Zeit: IRIS führt den Halt (Schritt 0, vor allen Meldungen) oder nimmt den Ausfall einer Seite zurück
)

// Halt-Status 3 einer anderen Quelle: Die Angabe gilt der ganzen Fahrt, nicht dem Halt (fuegeFahrtStatus). Mit ausgefallenPs
// fällt sie aus, ohne fährt sie wieder; an == ersatzFaehrt: Unter anderer Kennung fährt eine zusätzliche Fahrt an ihrer Stelle.
const (
	ganzeFahrt      = 3
	ersatzFaehrt    = 1
	ersatzFaelltAus = 2
)

func (x aenderung) pos() uint16       { return x.ps & posMaske }
func (x aenderung) haltStatus() uint8 { return uint8(x.ps>>12) & 3 }
func (x aenderung) ausIRIS() bool     { return x.ps&irisPs != 0 }
func (x aenderung) ausgefallen() bool { return x.ps&ausgefallenPs != 0 }

// faelltAus meldet, ob die Angabe den Halt oder eine seiner Seiten streicht.
func (x aenderung) faelltAus() bool {
	return x.haltStatus() == irisAnAus || x.ausIRIS() && x.haltStatus() == irisAbAus
}

// Grenzen der Erkennung eines anderen Laufs (Lage): Ein Halt gilt als passiert, wenn seine gemeldete Zeit mindestens
// vorbeiNach vor dem Abruf lag; die S-Bahn Berlin meldet Prognosen, die bis zu vier Minuten in der Vergangenheit
// liegen, während der Zug noch fährt. Ein früherer Halt widerspricht erst, wenn er mehr als fremdAb nach dem passierten
// liegt. Gemessen auf der Aufnahme vom 14.12.2026 mit S-Bahn Berlin, Stadtwerke Bonn und SWU Ulm (Takt 10 bis 30 min).
const (
	vorbeiNach = 5 * 60
	fremdAb    = 5 * 60
	// zuFruehAb: Meldet ein Abruf jeden seiner Halte vor dem letzten mindestens so viel vor dem Soll, gehört er zum vorigen
	// Lauf: kein Fahrzeug fährt an allen Halten so viel zu früh ab. Der DELFI-Feed meldet für SWU Ulm und Stadtwerke Bonn
	// unter einer trip_id auch die Zeiten des vorigen Laufs, einen Takt (10 bis 40 min) zu früh (#108).
	zuFruehAb = 8 * 60
	// gesehenBis: An einem Halt gilt das Fahrzeug als gesehen, wenn der Abruf seine Zeit höchstens so lange danach meldet;
	// ältere Zeiten können eine stehengebliebene Prognose sein.
	gesehenBis = 10 * 60
	// taktSpiel: So weit darf eine Meldung vom Soll der späteren Fahrt abweichen, zu der sie gehört.
	taktSpiel = 3 * 60
)

// lauf sagt, zu welchem Lauf ein Abruf gehört.
type lauf int

const (
	eigenerLauf   lauf = iota
	fremderAbruf       // nur dieser Abruf zählt nicht
	spaetererLauf      // dieser und alle folgenden zählen nicht
)

// vorbeiHalt ist ein Halt, an dem die Fahrt laut einem Abruf schon war, mit der gemeldeten Zeit.
type vorbeiHalt struct {
	pos  int
	zeit int64
}

// vorbei hält fest, wie weit eine Fahrt laut den Abrufen schon ist: pos und zeit sind der höchste bestätigte Halt,
// offen die Halte, die erst der letzte Abruf als passiert meldet. gesehen ist der höchste Halt, dessen Zeit bei seinem
// Abruf gerade erreicht war (das Fahrzeug war dort), sobald der nächste Abruf nicht widerspricht; gesehenOffen der des
// letzten Abrufs. voriger: ein Abruf gehörte zum vorigen Lauf, und seither meldete keiner den eigenen.
type vorbei struct {
	vorbeiHalt
	offen                 []vorbeiHalt
	gesehen, gesehenOffen vorbeiHalt
	voriger               bool
}

// laufVon prüft, zu welchem Lauf ein Abruf einer Fahrt gehört (Änderungen mit gleicher Abrufzeit). a ist der Beginn der
// Fahrt in den Positionen, n ihre Zahl der Halte, an und ab die Verspätungen je Halt aus den Abrufen davor (keinWert ohne).
//
//   - Fremd ist nur dieser Abruf: Alle Halte vor dem letzten liegen mindestens zuFruehAb vor dem Soll (voriger Lauf), oder
//     sie liegen gleich nach einem solchen Abruf so viel nach dem Soll (nächster Lauf, der eigene fehlt noch).
//   - Ein späterer Lauf beginnt: Ein Halt vor dem höchsten bestätigten passierten Halt soll später als dieser liegen; oder
//     ein Halt vor einem, an dem das Fahrzeug schon gesehen wurde, bekommt noch eine um mehr als fremdAb spätere Zeit,
//     und die passt zu einer späteren Fahrt der Linie.
//
// Passiert ist ein Halt erst, wenn der nächste Abruf der Fahrt ihn bestätigt: Er nennt den Halt nicht oder mit einer
// Zeit, die höchstens fremdAb von der vorigen abweicht. Der DELFI-Feed wechselt
// zwischen einem frischen und einem veralteten Stand (18.12.2026, RE1 26857: Köln Hbf ab 07:29, drei Minuten später
// wieder die alte Prognose 07:16, dann 07:30); ein einzelner Abruf mit einer alten Zeit machte den Halt sonst zu einem
// passierten und die echte Verspätung danach zu einem anderen Lauf. Ebenso meldet er Abfahrten, die noch gar nicht
// stattfanden, als vergangen (S12 32226: um 06:50 Abfahrt 06:34, um 07:00 dann 06:45).
func (z *Zeitleiste) laufVon(p *Fahrplan, f int32, abruf []aenderung, a int32, n int, basis int64, an, ab []int16, v *vorbei) lauf {
	zeitAm := func(x aenderung) (int, int64, bool) {
		k := int(x.pos())
		if k >= n {
			return k, 0, false
		}
		zeit, ok := x.zeitAm(basis, p.An[a+int32(k)], p.Ab[a+int32(k)])
		return k, zeit, ok
	}
	frueh, spaet, abfahrten := true, true, 0
	for _, x := range abruf {
		d := x.ab
		if d == keinWert {
			d = x.an
		}
		if d == keinWert || int(x.pos()) >= n-1 { // am letzten Halt kommt ein Zug mit Reserve auch 10 min zu früh an
			continue
		}
		abfahrten++
		frueh, spaet = frueh && d <= -zuFruehAb, spaet && d >= zuFruehAb
	}
	if abfahrten > 0 {
		switch {
		case frueh:
			v.voriger = true
			return fremderAbruf
		case v.voriger && spaet:
			return fremderAbruf // die eigene Fahrt kann noch kommen
		}
		v.voriger = false
	}
	// bestätigen, was der vorige Abruf als passiert meldete und dieser nicht anders meldet
	bleibt := func(o vorbeiHalt) bool {
		for _, x := range abruf {
			if k, zeit, ok := zeitAm(x); k == o.pos && (!ok || zeit > o.zeit+fremdAb || zeit < o.zeit-fremdAb) {
				return false
			}
		}
		return true
	}
	for _, o := range v.offen {
		if o.pos >= v.pos && bleibt(o) { // derselbe Halt erneut: die jüngste Zeit gilt
			v.vorbeiHalt = o
		}
	}
	v.offen = v.offen[:0]
	if o := v.gesehenOffen; o.pos > v.gesehen.pos && bleibt(o) {
		v.gesehen = o
	}
	v.gesehenOffen.pos = -1
	// verspaetungVor: was für den Halt k bisher galt, die eigene Angabe oder die des nächsten Halts davor
	verspaetungVor := func(k int) int64 {
		for ; k >= 0; k-- {
			if ab[k] != keinWert {
				return int64(ab[k])
			}
			if an[k] != keinWert {
				return int64(an[k])
			}
		}
		return 0
	}
	for _, x := range abruf {
		k, zeit, ok := zeitAm(x)
		if !ok {
			continue
		}
		if k < v.pos && zeit > v.zeit+fremdAb {
			return spaetererLauf
		}
		if d := x.an; k < v.gesehen.pos {
			if d == keinWert {
				d = x.ab
			}
			if int64(d) > verspaetungVor(k)+fremdAb && zeit <= int64(z.zeit(x.t))-gesehenBis && z.passtSpaeter(p, f, int64(d)) {
				return spaetererLauf
			}
		}
		if t := int64(z.zeit(x.t)); k > v.gesehenOffen.pos && zeit <= t && zeit >= t-gesehenBis {
			v.gesehenOffen = vorbeiHalt{k, zeit}
		}
		if zeit+vorbeiNach <= int64(z.zeit(x.t)) {
			if m := len(v.offen); m > 0 && v.offen[m-1].pos == k {
				v.offen[m-1].zeit = zeit // derselbe Halt erneut: die jüngste Zeit gilt
			} else {
				v.offen = append(v.offen, vorbeiHalt{k, zeit})
			}
		}
	}
	return eigenerLauf
}

// passtSpaeter meldet, ob eine Verspätung von d Sekunden genau zu einer späteren Fahrt derselben Linie passt: Dann ist es
// deren Lauf. Ein verspäteter Zug, dessen Zeiten der Feed nachträglich berichtigt, trifft selten einen Takt.
func (z *Zeitleiste) passtSpaeter(p *Fahrplan, f int32, d int64) bool {
	idx := p.index()
	return idx != nil && idx.andererLauf(p, z.Datum, f, d, taktSpiel)
}

// zeitAm liefert die gemeldete Zeit am Halt (Ankunft, sonst Abfahrt) als Unix-Sekunden; false ohne Zeit.
func (x aenderung) zeitAm(basis int64, sollAn, sollAb int32) (int64, bool) {
	switch {
	case x.an != keinWert:
		return basis + int64(sollAn) + int64(x.an), true
	case x.ab != keinWert:
		return basis + int64(sollAb) + int64(x.ab), true
	}
	return 0, false
}

// vorTag: so viele Schritte liegen vor Mitternacht UTC des Tages, ein Viertel des Fensters und volle Minuten.
const vorTag = 16380

// VorgabeAbrufRaster: so viele Sekunden je Schritt der Abrufzeit, wenn die Einstellung fehlt (Tests).
const VorgabeAbrufRaster = 5

// Zeitleiste hält die Echtzeit eines Betriebstags: je Fahrt alle Änderungen nach Abrufzeit.
type Zeitleiste struct {
	Datum Datum

	// geladen: Beginn des letzten Ladens am Stück (Auskunft.ladeGanz). Bis dahin fehlt nichts, auch keine Meldung, die später
	// eingetragen oder berichtigt wurde; seither kam nur, was jünger ist als das schon Geladene. Nullzeit: unbekannt.
	geladen time.Time
	anfang  time.Time    // geladen, als der Tag in den Speicher kam: Ab da zählt auskunft.echtzeit_abschluss_frist, wenn er schon vorbei war
	frisch  atomic.Int64 // Unix-Sekunden: Beginn des letzten gelungenen Nachladens
	laden   sync.Mutex   // wer nachlädt oder abschließt, hält sie
	abruf   sync.Mutex   // hält, wer nachlädt, und der Faktenschreiber, solange er endgültige Fahrten liest (zwischenAbrufen)
	// abgeloest: Ein am Stück geladener Tag tritt gerade an die Stelle von diesem, er lädt nicht mehr nach. nachStop bricht ein
	// laufendes Nachladen ab.
	abgeloest atomic.Bool
	nachStop  atomic.Pointer[context.CancelCauseFunc]
	// bestaetigt: Seit dem Laden am Stück lud der Tag mindestens einmal nach, zuletzt mit Erfolg. Erst dann ist auch da, was kam, während er gelesen und
	// getauscht wurde; so lange wird keine Fahrt endgültig.
	bestaetigt  atomic.Bool
	nochNach    int          // so viele Nachladen müssen nach dem nächsten noch gelingen, bis der Tag bestätigt ist (holeRest); unter laden
	gescheitert atomic.Int64 // so oft brach das Nachladen ab; ein Teil kam dabei vielleicht an
	nr          uint64       // je Zeitleiste eine andere
	fassung     atomic.Int64 // steigt mit jeder Änderung und beim Schließen (herkunft.go)
	// endgueltig: abgeschlossen, und nichts fehlt.
	endgueltig atomic.Bool
	ohnePlan   bool // der Fahrplan kennt an dem Tag keine Fahrt: Es gibt nichts zu laden
	// ohneEchtzeit: So viele Fahrten verloren ihre Echtzeit, weil sich ihr Soll änderte, seit die Tagesdatei entstand (ganzerTag).
	ohneEchtzeit int

	mu         sync.RWMutex
	jeFahrt    map[int32][]aenderung
	quelleVon  map[int32]string  // je Fahrt die Quelle ihrer Echtzeit
	rang       map[string]int    // Rangfolge der Quellen (auskunft.echtzeit_vorrang), 0 zuerst
	stand      map[string]uint32 // je Quelle: höchste geladene Abrufzeit
	zurueck    map[string]uint32 // je Quelle: ab hier liest das nächste Nachladen noch einmal (ladeAb), nil: ab stand
	zeilen     int
	gezaehlt   map[string]uint32 // je Quelle: Bis zu dieser Abrufzeit sind alle Zeilen einmal gelesen und in den Zählern (gelesenBis)
	unpassend  int               // Änderungen ohne passende Fahrt oder Position
	verdraengt map[string]int    // je Quelle: Änderungen, die einer Quelle mit höherem Rang weichen
	ohneHaltJe map[string]int    // je Quelle: Änderungen ohne passende Position
	fremd      map[string]*fremdStand
	irisIdx    irisVerzeichnis        // Fahrten des Tages nach Zugnummer und Soll-Minute (ladeIRIS)
	zusatz     map[string]zusatzfahrt // zusätzliche Fahrten der direkten Quelle nach trip_id (ladeFahrtStatus)
	fahrtStand map[string]uint32      // je direkter Quelle: höchste geladene Abrufzeit aus echtzeit_fahrt_aenderung
	faelltAus  map[int32]bool         // Fahrten, die einmal als ganz ausgefallen gemeldet waren
	irisPlan   *Fahrplan              // Fahrplan, zu dem irisIdx gehört
	irisJe     irisErgebnis           // zugeordnete Meldungen aus IRIS

	nachfolger        map[uint64]int32 // alte trip_id (Hash) → Fahrt im geladenen Fahrplan (ladeNachfolger)
	nachfolgerGeladen bool

	doppelt map[int32][]int32      // je Fahrt ihre doppelten, die der Tag weglässt (Fahrplan.doppelteAm)
	versatz map[int32]halteVersatz // je weggelassener Fahrt, wie ihr Soll neben dem der behaltenen liegt; fehlt: gleich

	t0     uint32 // Abrufzeit des Schritts 0: ein Viertel des Fensters vor Mitternacht UTC des Tages
	raster uint32 // Sekunden je Schritt; das Fenster umfasst 65535 Schritte

	abgeschlossen bool                       // kein Nachladen mehr: Zuordnung und IRIS-Index freigegeben (Abschliessen)
	zuordnungFest map[string]Zuordnungsstand // Stand der Zuordnung beim Abschließen
	flach         *flacherTag                // abgeschlossen: alle Änderungen am Stück statt jeFahrt und quelleVon
}

// flacherTag hält die Änderungen eines abgeschlossenen Tags am Stück: je Fahrt (aufsteigend sortiert) ein Bereich in
// werte und die Nummer ihrer Quelle. Spart je Fahrt die eigene Liste und den Eintrag in zwei Maps (rund 40 MB je Tag).
type flacherTag struct {
	fahrten []int32
	start   []uint32 // len(fahrten)+1 Grenzen in werte
	werte   []aenderung
	quelle  []uint8 // je Fahrt Index in quellen
	quellen []string
}

func (fl *flacherTag) finde(f int32) (int, bool) { return slices.BinarySearch(fl.fahrten, f) }

// setzeDoppelte nennt die Fahrten, die der Tag wegen einer gleichen Fahrt weglässt. Ihre Verspätungen zählen gegen ihr eigenes
// Soll; liegt es an einem Halt anders als das der behaltenen, rechnet aenderungen sie um.
func (z *Zeitleiste) setzeDoppelte(p *Fahrplan, d map[int32][]int32) {
	versatz := map[int32]halteVersatz{}
	for f, gs := range d {
		for _, g := range gs {
			if v := p.versatzVon(g, f); v != nil {
				versatz[g] = v
			}
		}
	}
	z.mu.Lock()
	z.doppelt, z.versatz = d, versatz
	z.mu.Unlock()
}

// auf rechnet eine Angabe zu einem Halt einer weggelassenen Fahrt auf das Soll der behaltenen um.
func (v halteVersatz) auf(x aenderung) aenderung {
	if v == nil || x.haltStatus() != 0 || int(x.pos()) >= len(v) {
		return x
	}
	um := func(d int16, versatz int32) int16 {
		if d == keinWert {
			return d
		}
		return verspaetung(1<<40+int64(d)+int64(versatz), 1<<40)
	}
	x.an, x.ab = um(x.an, v[x.pos()][0]), um(x.ab, v[x.pos()][1])
	return x
}

// traeger liefert die Fahrt, deren Echtzeit außer IRIS für f gilt: f selbst oder eine doppelte Fahrt, wenn nur sie welche hat
// oder ihre Quelle höheren Rang hat (Aufruf mit gehaltenem z.mu). Die Positionen beider Fahrten entsprechen einander.
func (z *Zeitleiste) traeger(f int32) int32 {
	d := z.doppelt[f]
	if len(d) == 0 {
		return f
	}
	bester, rang := f, math.MaxInt
	for _, g := range append([]int32{f}, d...) {
		if q := z.quelleDirekt(g); q != "" && z.rangVon(q) < rang && slices.ContainsFunc(z.direkt(g), zuHalten) {
			bester, rang = g, z.rangVon(q)
		}
	}
	return bester
}

// zurFahrt meldet eine Angabe zur ganzen Fahrt.
func (x aenderung) zurFahrt() bool { return !x.ausIRIS() && x.haltStatus() == ganzeFahrt }

// zuHalten meldet eine Angabe zu einem Halt aus einer anderen Quelle als IRIS. Nur für sie gilt der Rang der Quellen; IRIS und
// der Status der ganzen Fahrt stehen immer daneben.
func zuHalten(x aenderung) bool { return !x.ausIRIS() && x.haltStatus() != ganzeFahrt }

// marke meldet einen Halt, den iris_plan nennt: Er sagt etwas über die Ausfälle daneben, ist aber selbst keine Echtzeit.
func (x aenderung) marke() bool { return x.t == 0 && x.ausIRIS() && x.haltStatus() == irisGeplant }

// quelleDirekt liefert die Quelle der Echtzeit unter genau dieser Fahrt (Aufruf mit gehaltenem z.mu).
func (z *Zeitleiste) quelleDirekt(f int32) string {
	if fl := z.flach; fl != nil {
		if i, ok := fl.finde(f); ok {
			return fl.quellen[fl.quelle[i]]
		}
		return ""
	}
	return z.quelleVon[f]
}

// aenderungen liefert die Änderungen einer Fahrt nach Abrufzeit (Aufruf mit gehaltenem z.mu). Nennt der Fahrplan die Fahrt
// doppelt, sind es die zu den Halten aus der Quelle mit dem höchsten Rang und dazu alle aus IRIS und zur ganzen Fahrt, gleich
// unter welcher der Fahrten sie stehen: Fällt der Zug unter einer Kennung aus, fällt er aus, bis eine spätere Meldung ihn wieder
// fahren lässt.
func (z *Zeitleiste) aenderungen(f int32) []aenderung {
	d := z.doppelt[f]
	if len(d) == 0 {
		return z.direkt(f)
	}
	t := z.traeger(f)
	alle := slices.Clone(z.direkt(t))
	if v := z.versatz[t]; t != f && v != nil {
		for i, x := range alle {
			alle[i] = v.auf(x)
		}
	}
	for _, g := range append([]int32{f}, d...) {
		if g == t {
			continue
		}
		for _, x := range z.direkt(g) {
			if !zuHalten(x) {
				alle = append(alle, z.versatz[g].auf(x))
			}
		}
	}
	slices.SortFunc(alle, nachAbruf)
	return alle
}

// direkt liefert die Änderungen unter genau dieser Fahrt (Aufruf mit gehaltenem z.mu).
func (z *Zeitleiste) direkt(f int32) []aenderung {
	if fl := z.flach; fl != nil {
		if i, ok := fl.finde(f); ok {
			return fl.werte[fl.start[i]:fl.start[i+1]]
		}
		return nil
	}
	return z.jeFahrt[f]
}

// nachAbruf ordnet nach Schritt und Position, Angaben zur ganzen Fahrt nach denen zu ihren Halten; Angaben im selben Schritt am selben Halt nach ihren Werten, damit dieselben
// Daten in jeder Reihenfolge (ClickHouse, parallele Zuordnung) dieselbe Zeitleiste ergeben.
func nachAbruf(x, y aenderung) int {
	return cmp.Or(cmp.Compare(x.t, y.t), cmp.Compare(b2i(x.zurFahrt()), b2i(y.zurFahrt())), cmp.Compare(x.pos(), y.pos()), cmp.Compare(x.ps, y.ps), cmp.Compare(x.an, y.an), cmp.Compare(x.ab, y.ab))
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// oeffne macht einen flachen Tag wieder änderbar (kommt nur vor, wenn ein abgeschlossener Tag doch Angaben erhält).
// Aufruf mit gehaltenem z.mu.
func (z *Zeitleiste) oeffne() {
	fl := z.flach
	if fl == nil {
		return
	}
	z.jeFahrt, z.quelleVon = make(map[int32][]aenderung, len(fl.fahrten)), make(map[int32]string, len(fl.fahrten))
	for i, f := range fl.fahrten {
		z.jeFahrt[f] = slices.Clone(fl.werte[fl.start[i]:fl.start[i+1]])
		z.quelleVon[f] = fl.quellen[fl.quelle[i]]
	}
	z.flach = nil
}

func NeueZeitleiste(d Datum) *Zeitleiste { return NeueZeitleisteMit(d, VorgabeAbrufRaster) }

// NeueZeitleisteMit legt die Zeitleiste mit raster Sekunden je Schritt der Abrufzeit an (auskunft.echtzeit_abruf_raster).
func NeueZeitleisteMit(d Datum, raster int) *Zeitleiste {
	r := uint32(max(raster, 1))
	return &Zeitleiste{nr: zaehlerZeitleisten.Add(1), Datum: d, jeFahrt: map[int32][]aenderung{}, quelleVon: map[int32]string{}, stand: map[string]uint32{},
		verdraengt: map[string]int{}, ohneHaltJe: map[string]int{}, fremd: map[string]*fremdStand{},
		raster: r, t0: uint32(max(d.Zeit().Unix()-int64(r)*vorTag, 0))}
}

// schritt rechnet eine Abrufzeit in den Schritt der Zeitleiste um (abgerundet, am Rand des Fensters gekappt). Meldungen hinter dem
// Rand fielen auf denselben Schritt, und die höchste Verspätung bliebe stehen: Das Fenster reicht deshalb mit 5 s je Schritt 68
// Stunden nach Mitternacht, bis zur Ankunft der längsten Fernbusse.
func (z *Zeitleiste) schritt(t uint32) uint16 {
	if t <= z.t0 {
		return 0
	}
	return uint16(min((t-z.t0)/z.raster, 65535))
}

// zeit rechnet einen Schritt zurück in die Abrufzeit (Beginn des Schritts).
func (z *Zeitleiste) zeit(s uint16) uint32 { return z.t0 + uint32(s)*z.raster }

// bisSchritt: alles bis zur Abrufzeit bis (Ist: alles) als Schritt.
func (z *Zeitleiste) bisSchritt(bis uint32) uint16 {
	if bis == Ist {
		return 65535
	}
	return z.schritt(bis)
}

// SetzeVorrang legt die Rangfolge der Quellen fest: je Fahrt gilt die erste Quelle mit Daten. Eine Quelle
// außerhalb der Liste steht hinter allen anderen.
func (z *Zeitleiste) SetzeVorrang(quellen []string) {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.rang = map[string]int{}
	for i, q := range quellen {
		z.rang[q] = i
	}
}

func (z *Zeitleiste) rangVon(q string) int {
	if r, ok := z.rang[q]; ok {
		return r
	}
	return len(z.rang)
}

// QuelleVon liefert die Quelle der Echtzeit einer Fahrt (leer ohne Echtzeit).
func (z *Zeitleiste) QuelleVon(f int32) string {
	if z == nil {
		return ""
	}
	z.mu.RLock()
	defer z.mu.RUnlock()
	return z.quelleDirekt(z.traeger(f))
}

// FahrtenJeQuelle zählt die Fahrten mit Echtzeit je Quelle.
func (z *Zeitleiste) FahrtenJeQuelle() map[string]int {
	z.mu.RLock()
	defer z.mu.RUnlock()
	m := map[string]int{}
	if fl := z.flach; fl != nil {
		for _, q := range fl.quelle {
			if fl.quellen[q] != "" { // nur Halte aus iris_plan
				m[fl.quellen[q]]++
			}
		}
		return m
	}
	for _, q := range z.quelleVon {
		m[q]++
	}
	return m
}

// OhneHalt liefert je Quelle die Änderungen ohne passende Position in der Fahrt.
func (z *Zeitleiste) OhneHalt() map[string]int {
	z.mu.RLock()
	defer z.mu.RUnlock()
	v := make(map[string]int, len(z.ohneHaltJe))
	for q, n := range z.ohneHaltJe {
		v[q] = n
	}
	return v
}

// Verdraengt liefert je Quelle die Änderungen, die einer Quelle mit höherem Rang gewichen sind.
func (z *Zeitleiste) Verdraengt() map[string]int {
	z.mu.RLock()
	defer z.mu.RUnlock()
	v := make(map[string]int, len(z.verdraengt))
	for q, n := range z.verdraengt {
		v[q] = n
	}
	return v
}

// gelesenBis liefert je Quelle, bis zu welcher Abrufzeit ein Laden zu Ende kam. Anders als der Stand zählt dabei auch, was zu keiner
// Fahrt passt.
func (z *Zeitleiste) gelesenBis(quelle string) uint32 {
	z.mu.RLock()
	defer z.mu.RUnlock()
	return z.gezaehlt[quelle]
}

func (z *Zeitleiste) merkeGelesen(quelle string, t uint32) {
	z.mu.Lock()
	defer z.mu.Unlock()
	if z.gezaehlt == nil {
		z.gezaehlt = map[string]uint32{}
	}
	z.gezaehlt[quelle] = max(z.gezaehlt[quelle], t)
}

// Stand liefert je Quelle die höchste geladene Abrufzeit (für das Nachladen).
func (z *Zeitleiste) Stand(quelle string) uint32 {
	z.mu.RLock()
	defer z.mu.RUnlock()
	return z.stand[quelle]
}

// ladeAb liefert je Quelle die Abrufzeit, ab der das nächste Nachladen liest: den Stand, oder einen früheren (setzeZurueck).
func (z *Zeitleiste) ladeAb(quelle string) uint32 {
	z.mu.RLock()
	defer z.mu.RUnlock()
	return z.abGesperrt(quelle, z.stand[quelle])
}

// abGesperrt: Aufruf mit gehaltenem z.mu.
func (z *Zeitleiste) abGesperrt(schluessel string, stand uint32) uint32 {
	if z.zurueck != nil {
		return min(stand, z.zurueck[schluessel])
	}
	return stand
}

// staende liefert für alle Quellen, auch für die Meldungen zu ganzen Fahrten, ab wann das nächste Nachladen liest: Bis dahin fehlt
// nichts, was sie bis zum letzten gelungenen Laden brachten.
func (z *Zeitleiste) staende() map[string]uint32 {
	z.mu.RLock()
	defer z.mu.RUnlock()
	m := maps.Clone(z.stand)
	maps.Copy(m, z.fahrtStand) // Schlüssel „<quelle>/fahrt“
	for k, t := range m {
		m[k] = z.abGesperrt(k, t)
	}
	return m
}

// setzeZurueck lässt das nächste Nachladen bei ab beginnen, nil: wieder beim eigenen Stand. Der Stand steigt schon mit der ersten
// geladenen Fahrt; bricht das Laden danach ab, fehlen die übrigen.
func (z *Zeitleiste) setzeZurueck(ab map[string]uint32) {
	z.mu.Lock()
	z.zurueck = ab
	z.mu.Unlock()
}

// Umfang liefert die Zahl der Änderungen und der nicht zuordenbaren Angaben.
func (z *Zeitleiste) Umfang() (zeilen, unpassend int) {
	z.mu.RLock()
	defer z.mu.RUnlock()
	return z.zeilen, z.unpassend
}

func verspaetung(zeit, soll int64) int16 {
	if zeit == 0 {
		return keinWert
	}
	d := zeit - soll
	if d > math.MaxInt16 || d <= math.MinInt16 { // über 9 h daneben: keine Verspätung, sondern ein Fehler im Feed
		return keinWert
	}
	return int16(d)
}

// Fuege übernimmt die Änderungen einer Fahrt aus einer Quelle. an und ab sind Unix-Sekunden
// (0 ohne Angabe), hst ist der Halt-Status, fst der Fahrt-Status (3 = ausgefallen).
func (z *Zeitleiste) Fuege(p *Fahrplan, quelle string, f int32, seq, t []uint32, an, ab []int64, hst, fst []uint8) {
	z.fuegeNach(p, quelle, 0, f, seq, t, an, ab, hst, fst)
}

// fuegeNach ist Fuege; die Zähler übergehen Änderungen bis gelesen. So weit las die Zeitleiste schon einmal (gelesenBis vor dem Laden), und
// nach jedem Laden am Stück liest sie überlappend.
func (z *Zeitleiste) fuegeNach(p *Fahrplan, quelle string, gelesen uint32, f int32, seq, t []uint32, an, ab []int64, hst, fst []uint8) {
	a, e := p.Positionen(f)
	pos := make([]int32, len(seq))
	for i := range seq {
		k, ok := slices.BinarySearch(p.Seq[a:e], seq[i])
		pos[i] = int32(k)
		if !ok {
			pos[i] = -1
		}
	}
	z.fuegeGezaehlt(p, quelle, gelesen, f, pos, t, an, ab, hst, fst, false)
	if len(t) > 0 {
		z.MerkeStand(quelle, slices.Max(t))
	}
}

// FuegePositionen übernimmt Änderungen mit bekannter Position in der Fahrt (-1: ohne passenden Halt).
// Hat die Fahrt schon Echtzeit einer Quelle mit höherem Rang, weichen die neuen Angaben; hat sie Echtzeit
// einer Quelle mit niedrigerem Rang, ersetzen die neuen Angaben diese ganz. Angaben aus IRIS (fuegeIRIS) bleiben daneben
// stehen, gleich welche Quelle gilt.
func (z *Zeitleiste) FuegePositionen(p *Fahrplan, quelle string, f int32, pos []int32, t []uint32, an, ab []int64, hst, fst []uint8) {
	z.fuege(p, quelle, f, pos, t, an, ab, hst, fst, false)
	if len(t) > 0 {
		z.MerkeStand(quelle, slices.Max(t))
	}
}

// fuege ist FuegePositionen, ohne den Stand der Quelle zu ändern.
func (z *Zeitleiste) fuege(p *Fahrplan, quelle string, f int32, pos []int32, t []uint32, an, ab []int64, hst, fst []uint8, iris bool) {
	z.fuegeGezaehlt(p, quelle, 0, f, pos, t, an, ab, hst, fst, iris)
}

// fuegeGezaehlt ist fuege; die Zähler übergehen Änderungen bis gelesen (fuegeNach).
func (z *Zeitleiste) fuegeGezaehlt(p *Fahrplan, quelle string, gelesen uint32, f int32, pos []int32, t []uint32, an, ab []int64, hst, fst []uint8, iris bool) {
	a, e := p.Positionen(f)
	basis := z.Datum.Basis(p.Zone)
	neu := make([]aenderung, 0, len(pos))
	unpassend, zaehlen := 0, 0
	for i := range pos {
		k := pos[i]
		if k < 0 || k >= e-a || k > maxPos {
			if t[i] > gelesen {
				unpassend++
			}
			continue
		}
		if t[i] > gelesen {
			zaehlen++
		}
		x := aenderung{t: z.schritt(t[i]), ps: uint16(k) | uint16(hst[i]&3)<<12}
		x.an = verspaetung(an[i], basis+int64(p.An[a+int32(k)]))
		x.ab = verspaetung(ab[i], basis+int64(p.Ab[a+int32(k)]))
		if iris && hst[i] == irisGeplant {
			x.an, x.ab = seiteGilt(an[i] != 0), seiteGilt(ab[i] != 0)
		}
		if fst[i] == 3 {
			x.ps |= ausgefallenPs
		}
		if iris {
			x.ps |= irisPs
		}
		neu = append(neu, x)
	}
	z.mu.Lock()
	defer z.mu.Unlock()
	z.oeffne()
	z.unpassend += unpassend
	z.ohneHaltJe[quelle] += unpassend
	z.nimmGezaehlt(quelle, f, neu, zaehlen, iris)
}

// seiteGilt ist der Wert einer Seite in einer Angabe irisGeplant.
func seiteGilt(gilt bool) int16 {
	if gilt {
		return 1
	}
	return keinWert
}

// nimm übernimmt fertige Änderungen einer Quelle (Aufruf mit gehaltenem z.mu); ohne eine bleibt alles, wie es ist, auch die
// Echtzeit einer Quelle mit niedrigerem Rang.
// daneben: Die Angaben ersetzen keine andere Quelle und weichen keiner (IRIS, Status der ganzen Fahrt).
func (z *Zeitleiste) nimm(quelle string, f int32, neu []aenderung, daneben bool) {
	z.nimmGezaehlt(quelle, f, neu, len(neu), daneben)
}

// nimmGezaehlt ist nimm; weichen die neuen, zählen davon nur zaehlen.
func (z *Zeitleiste) nimmGezaehlt(quelle string, f int32, neu []aenderung, zaehlen int, daneben bool) {
	if len(neu) == 0 {
		return
	}
	bisher, ok := z.quelleVon[f]
	alt := z.jeFahrt[f]
	zuvor := len(alt)
	ohneHalte := ok && !slices.ContainsFunc(alt, zuHalten)
	if ok && bisher != quelle && !daneben && !ohneHalte {
		if z.rangVon(quelle) > z.rangVon(bisher) {
			z.verdraengt[quelle] += zaehlen
			return
		}
		n := len(alt)
		alt = slices.DeleteFunc(alt, zuHalten)
		z.verdraengt[bisher] += n - len(alt)
		z.zeilen -= n - len(alt)
	}
	meldung := slices.ContainsFunc(neu, func(x aenderung) bool { return !x.marke() })
	if meldung && (!ok || !daneben || ohneHalte && z.rangVon(quelle) < z.rangVon(bisher)) { // die Fahrt nennt die Quelle ihrer Halte, sonst die mit dem höchsten Rang
		z.quelleVon[f] = quelle
	}
	vorher := len(alt)
	alt = append(alt, neu...)
	slices.SortFunc(alt, nachAbruf)
	alt = slices.Compact(alt) // gleiche Zeilen aus überlappendem Nachladen
	z.jeFahrt[f] = alt
	z.zeilen += len(alt) - vorher
	if len(alt) != zuvor || vorher != zuvor || z.quelleVon[f] != bisher {
		z.fassung.Add(1)
	}
}

// MerkeStand hält fest, bis wohin eine Quelle geladen ist, auch wenn keine Zeilen kamen.
func (z *Zeitleiste) MerkeStand(quelle string, t uint32) {
	z.mu.Lock()
	z.stand[quelle] = max(z.stand[quelle], t)
	z.mu.Unlock()
}

// HatEchtzeit meldet, ob es zu einer Fahrt überhaupt Echtzeit gibt.
func (z *Zeitleiste) HatEchtzeit(f int32) bool {
	if z == nil {
		return false
	}
	z.mu.RLock()
	defer z.mu.RUnlock()
	return slices.ContainsFunc(z.aenderungen(f), func(x aenderung) bool { return !x.marke() })
}

// Lage beschreibt eine Fahrt zu einem Wissensstand: Zeiten je Position (Unix-Sekunden),
// bediente Halte, Ausfall.
type Lage struct {
	An, Ab      []int64
	Bedient     []bool // der Halt gilt, mindestens zum Ankommen oder Abfahren
	AnAus       []bool // die Ankunft entfällt; am letzten Halt und bei ganz ausgelassenen Halten wie !Bedient
	AbAus       []bool // die Abfahrt entfällt, etwa wo ein Zug vorzeitig endet
	Ausgefallen bool
	Echtzeit    bool // mindestens eine Angabe bekannt

	an, ab []int16
	st     []uint8
	plus   []int64        // je Halt die Verspätung der Seite, nach der er zählt: am ersten Halt der Abfahrt, sonst der Ankunft
	wann   [][2]uint16    // je Halt der Schritt der letzten Zeit der anderen Quelle zu Ankunft und Abfahrt
	irisZ  [][2]irisSeite // je Halt die letzte Zeit aus IRIS zu Ankunft und Abfahrt
	gilt   []aenderung    // die Angaben, die zählen, in ihrer Reihenfolge (ErsteAbweichung)
	z      *Zeitleiste    // nil: ohne Echtzeit
	p      *Fahrplan      // mit f und basis: wovon diese Lage handelt
	f      int32
	basis  int64
	dann   *Lage       // eine frühere Lage derselben Fahrt (ErsteAbweichung)
	iris   [][2]uint8  // je Halt die letzte Angabe aus IRIS zu Ankunft und Abfahrt: 0 keine, 1 gilt, 2 entfällt
	da     []uint8     // je Halt: Das Fahrzeug war laut der letzten Meldung schon dort, je Quelle und Seite ein Bit (sieh)
	delfi  []aenderung // die Angaben eines Abrufs ohne die aus IRIS
	vorbei vorbei
}

func vergroessere[T any](s []T, n int) []T {
	if cap(s) < n {
		return make([]T, n)
	}
	return s[:n]
}

// fremdeLaeufeErlaubt schaltet das Verwerfen von Angaben eines anderen Laufs ab (nur für Vergleiche in Tests).
var fremdeLaeufeErlaubt bool

// Lage berechnet die Fahrt f mit allem, was bis zur Abrufzeit bis bekannt war (Soll, Ist oder ein
// Zeitpunkt). Halte ohne eigene Angabe übernehmen die Verspätung des vorigen Halts, vor der ersten
// Angabe gilt das Soll. Eine Zeitleiste nil liefert das Soll.
//
// Angaben eines anderen Laufs fallen weg (laufVon): War die Fahrt laut einem Abruf schon an einem Halt vorbei und meldet der
// nächste Abruf diesen Halt nicht anders, kann ein späterer Abruf keinen früheren Halt nach dieser Zeit melden. Ein
// solcher Abruf und alle danach gehören zu einem anderen Lauf.
// Der DELFI-Feed meldet für SWU Ulm nach dem Ende einer Fahrt die Zeiten des nächsten Laufs unter derselben trip_id
// (Linie 4 am 15.12.2026, Fahrt 10:04: bis 10:32 Halte 12 bis 14 pünktlich, ab 11:01 Halte 0 bis 22 mit +19 bis
// +26 Minuten); ohne diese Regel erschien fast jede Fahrt um einen Takt verspätet.
func (z *Zeitleiste) Lage(p *Fahrplan, f int32, basis int64, bis uint32, l *Lage) {
	a, e := p.Positionen(f)
	n := int(e - a)
	l.An, l.Ab, l.Bedient = vergroessere(l.An, n), vergroessere(l.Ab, n), vergroessere(l.Bedient, n)
	l.an, l.ab, l.st = vergroessere(l.an, n), vergroessere(l.ab, n), vergroessere(l.st, n)
	l.wann, l.irisZ, l.da = vergroessere(l.wann, n), vergroessere(l.irisZ, n), vergroessere(l.da, n)
	l.plus = vergroessere(l.plus, n)
	l.iris, l.AnAus, l.AbAus = vergroessere(l.iris, n), vergroessere(l.AnAus, n), vergroessere(l.AbAus, n)
	for i := range n {
		l.an[i], l.ab[i], l.st[i], l.iris[i] = keinWert, keinWert, 0, [2]uint8{}
		l.AnAus[i], l.AbAus[i], l.wann[i], l.irisZ[i], l.da[i] = false, false, [2]uint16{}, [2]irisSeite{{d: keinWert}, {d: keinWert}}, 0
	}
	l.Ausgefallen, l.Echtzeit, l.gilt, l.z = false, false, l.gilt[:0], z
	l.p, l.f, l.basis = p, f, basis
	if z != nil && bis > Soll {
		z.mu.RLock()
		defer z.mu.RUnlock() // auch nach einem Absturz: Karte und Fahrzeuge fangen ihn ab
		grenze := z.bisSchritt(bis)
		alle := z.aenderungen(f)
		l.vorbei = vorbei{vorbeiHalt: vorbeiHalt{pos: -1}, offen: l.vorbei.offen[:0], gesehen: vorbeiHalt{pos: -1}, gesehenOffen: vorbeiHalt{pos: -1}}
		abrufEnde := 0 // Ende des laufenden Abrufs (Änderungen mit gleicher Abrufzeit) in alle
		weg := false   // der laufende Abruf gehört zu einem anderen Lauf
		ende := false  // ab hier gehört alles außer IRIS zu einem späteren Lauf
		var fahrt fahrtStatus
		for i, x := range alle {
			if x.t > grenze {
				break
			}
			if i >= abrufEnde && !fremdeLaeufeErlaubt && !ende {
				abruf := l.delfi[:0]
				for abrufEnde = i; abrufEnde < len(alle) && alle[abrufEnde].t == x.t; abrufEnde++ {
					if y := alle[abrufEnde]; zuHalten(y) { // IRIS ordnet über die Soll-Minute zu: nie ein anderer Lauf
						abruf = append(abruf, y)
					}
				}
				l.delfi = abruf
				if len(abruf) > 0 {
					lauf := z.laufVon(p, f, abruf, a, n, basis, l.an, l.ab, &l.vorbei)
					ende = lauf == spaetererLauf
					weg = lauf == fremderAbruf
				}
			}
			k := int(x.pos())
			switch {
			case x.zurFahrt():
				if x.an == ersatzFaehrt {
					fahrt.ersatz = true
				} else if x.an == ersatzFaelltAus {
					fahrt.ersatz = false
				} else {
					fahrt.setze(x)
					l.gilt = append(l.gilt, x)
				}
				continue
			case k >= n:
				continue
			case x.ausIRIS():
				aus, gilt := z.nimmIRIS(p, x, a, basis, l)
				if gilt {
					l.gilt = append(l.gilt, x)
				}
				if !aus && x.t > 0 {
					fahrt.irisFaehrt = x.t
				}
				l.sieh(x, basis, p.An[a+int32(k)], p.Ab[a+int32(k)], z)
				continue
			case weg || ende:
				continue
			}
			l.Echtzeit = true
			l.gilt = append(l.gilt, x)
			fahrt.setze(x)
			l.sieh(x, basis, p.An[a+int32(k)], p.Ab[a+int32(k)], z)
			switch {
			case x.haltStatus() != 0: // ausgelassen oder ohne Daten: Was vorher zum Halt gemeldet war, ist hinfällig
				l.an[k], l.ab[k] = keinWert, keinWert
				for i := range l.irisZ[k] { // ohne Daten auch eine Prognose aus IRIS; eine Zeit, die schon erreicht war, bleibt
					if !l.irisZ[k][i].da {
						l.irisZ[k][i].d = keinWert
					}
				}
			default:
				if x.an != keinWert {
					l.an[k], l.wann[k][0] = x.an, x.t
				}
				if x.ab != keinWert {
					l.ab[k], l.wann[k][1] = x.ab, x.t
				}
			}
			l.st[k] = x.haltStatus()
		}
		for i, st := range l.st {
			l.AnAus[i], l.AbAus[i] = st == 1, st == 1
		}
		// was IRIS jetzt streicht; ein zurückgenommener Ausfall sagt nichts mehr
		irisAus := slices.ContainsFunc(l.iris, func(x [2]uint8) bool { return x[0] == 2 || x[1] == 2 })
		if irisAus {
			ausfaelleAusIRIS(l.iris, l.AnAus, l.AbAus)
		}
		if fahrt.aus {
			l.rechneZeiten(p, a, basis)
			fahrt.setzeDurch(int64(z.zeit(fahrt.seit)), irisAus, l)
		}
		// IRIS und gtfs.de melden eine ausgefallene Fahrt als „alle Halte ausgelassen“, ohne Status für die Fahrt
		if n > 0 && l.Echtzeit && !l.Ausgefallen {
			l.Ausgefallen = true
			for i := range n {
				l.Ausgefallen = l.Ausgefallen && l.entfaellt(i, n)
			}
		}
	}
	l.rechneZeiten(p, a, basis)
	if l.Ausgefallen {
		for i := range n {
			l.Bedient[i], l.AnAus[i], l.AbAus[i] = false, true, true
		}
	}
}

// irisSeite ist die letzte Zeit aus IRIS zu einer Seite eines Halts.
type irisSeite struct {
	d  int16  // Verspätung, keinWert: keine
	t  uint16 // Schritt der Meldung
	da bool   // die Zeit war bei der Meldung erreicht
}

// rechneZeiten rechnet aus den Verspätungen und den Seiten, die entfallen, welche Halte gelten und wann. Eine Verspätung gilt
// für die nächsten Halte ohne eigene Angabe weiter, aber nur von Ankünften und Abfahrten, die stattfinden.
//
// Zeiten laufen entlang der Fahrt vorwärts: Ist-Angaben ergeben vereinzelt eine Ankunft vor der Abfahrt am vorigen bedienten
// Halt (etwa eine große Verspätung, die am nächsten Halt fehlt). Unverändert käme die Fahrt in der Suche scheinbar früher an
// und zerrisse den Weg (10.10.2026: Hamburg Hbf → Berlin Hbf ohne Ergebnis, obwohl der ICE 18 fuhr); der Reisende plante dann
// immer wieder denselben Anschluss.
func (l *Lage) rechneZeiten(p *Fahrplan, a int32, basis int64) {
	n := len(l.An)
	var zuletzt int64
	var bisher mitlaufend
	for i := range n {
		sollAn, sollAb := basis+int64(p.An[a+int32(i)]), basis+int64(p.Ab[a+int32(i)])
		l.Bedient[i] = !l.entfaellt(i, n)
		if !l.Bedient[i] {
			l.An[i], l.Ab[i], l.plus[i] = sollAn+bisher.s, sollAb+bisher.s, bisher.s
			continue
		}
		if l.st[i] == 2 { // keine Daten: Soll, die Verspätung reicht nicht weiter
			bisher = mitlaufend{}
		}
		beginnt := l.AnAus[i]
		if i == 0 && !beginnt { // am ersten Halt zählt die Abfahrt, eine Ankunft nur, solange nichts anderes bekannt ist
			if d := l.seite(0, 1, false, mitlaufend{}, 0); d.bekannt {
				bisher = d
			} else if d := l.seite(0, 0, false, mitlaufend{}, 0); d.bekannt {
				bisher = d
			}
		} else {
			seite := 0
			if beginnt { // der Zug beginnt hier, seine Ankunft gibt es nicht
				seite = 1
			}
			if d := l.seite(i, seite, beginnt, bisher, 0); d.bekannt {
				bisher = d
			}
		}
		l.An[i] = max(sollAn+bisher.s, zuletzt)
		if i > 0 && !beginnt && !l.AbAus[i] {
			if d := l.seite(i, 1, false, bisher, sollAb-sollAn); d.bekannt {
				bisher = d
			}
		}
		l.Ab[i] = max(sollAb+bisher.s, l.An[i])
		zuletzt = l.Ab[i]
		if l.plus[i] = l.An[i] - sollAn; i == 0 {
			l.plus[i] = l.Ab[i] - sollAb
		}
	}
}

// mitlaufend ist die Verspätung, die entlang der Fahrt zuletzt galt: Sekunden, ob sie aus einer Meldung stammen und, kam die aus IRIS, deren
// Schritt.
type mitlaufend struct {
	s       int64
	bekannt bool
	iris    uint16 // 0: aus einer anderen Quelle
}

const (
	// langerHalt: Ab so viel geplanter Zeit am Halt holt ein Zug dort Verspätung auf, und die Abfahrt aus IRIS weiß das.
	langerHalt = 10 * 60
	// deutlichWeniger: So viel kleiner ist keine Unschärfe zwischen zwei Abrufen mehr.
	deutlichWeniger = 10 * 60
	// deutlichJuenger: Abrufe einer Runde liegen höchstens so weit auseinander.
	deutlichJuenger = 60
)

// seite wählt für Ankunft (0) oder Abfahrt (1) am Halt i zwischen der letzten Angabe der anderen Quelle und der letzten aus
// IRIS; bekannt false: Keine gilt, die Verspätung davor reicht weiter. Die jüngere gilt. Ist das die aus IRIS, muss der Zug schon da
// gewesen sein, hier beginnen (beginnt), sonst nichts bekannt sein oder IRIS mehr Verspätung nennen als die andere Quelle:
// Eine kleinere Prognose aus IRIS ist meist die ältere, der Sammler fragt jeden Bahnhof nur alle paar Minuten ab.
//
// Das gilt auch, wenn die Verspätung davor selbst aus IRIS kommt: Oft nennt IRIS für spätere Halte noch den alten Wert. Am 14.
// und 15.12.2026 traf die Verspätung davor auf 2 Minuten genau öfter (60 bis 68 %) als die kleinere Prognose (51 bis 65 %).
// Umgekehrt ist es in zwei Fällen, und nur dann gilt die kleinere: bei der Abfahrt nach einem langen Halt (49 bis 70 gegen 35
// bis 47 %; halt sind dessen geplante Sekunden) und bei einer Ankunft, die jünger ist und deutlich weniger nennt (über 15 Minuten
// weniger: im Mittel 12 statt 28 Minuten daneben). Ohne das behielt der NJ 403 am 25.12.2026 seine 24 Minuten aus Mainz bis Basel,
// obwohl er in Frankfurt 28 Minuten steht und IRIS für Mannheim +6 nannte.
//
// Die Wahl fällt am Ende aus den letzten Angaben, nicht bei jeder Meldung neu: Sonst hinge sie daran, was zu einem Halt bekannt
// war, der später entfiel.
func (l *Lage) seite(i, seite int, beginnt bool, bisher mitlaufend, halt int64) mitlaufend {
	fremd := func(d int16) mitlaufend {
		if d == keinWert {
			return mitlaufend{}
		}
		return mitlaufend{s: int64(d), bekannt: true}
	}
	eigen, anders := l.an[i], l.ab[i]
	if seite == 1 {
		eigen, anders = anders, eigen
	}
	if beginnt {
		anders = keinWert
	}
	x := l.irisZ[i][seite]
	if x.d == keinWert || l.iris[i][seite] == 2 {
		return fremd(eigen)
	}
	vergleich := anders
	if eigen != keinWert {
		vergleich = eigen
	}
	if eigen != keinWert && l.wann[i][seite] > x.t {
		return fremd(eigen)
	}
	switch {
	case x.da || beginnt:
	case vergleich != keinWert:
		if x.d <= vergleich {
			return fremd(eigen)
		}
	case bisher.bekannt && int64(x.d) <= bisher.s:
		juenger := bisher.iris != 0 && int64(l.z.zeit(x.t))-int64(l.z.zeit(bisher.iris)) > deutlichJuenger
		if bisher.iris == 0 || halt < langerHalt && !(juenger && bisher.s-int64(x.d) > deutlichWeniger) {
			return fremd(eigen)
		}
	}
	return mitlaufend{s: int64(x.d), bekannt: true, iris: x.t}
}

// EndetNach liefert die letzte Position, bis zu der die Fahrt von Halt i aus durchfährt: den nächsten Halt, an dem sie
// ankommt und nicht weiterfährt, sonst den letzten.
func (l *Lage) EndetNach(i int) int {
	for k := i + 1; k < len(l.Bedient); k++ {
		if l.Bedient[k] && l.AbAus[k] {
			return k
		}
	}
	return len(l.Bedient) - 1
}

// entfaellt meldet, ob an Halt i von n weder Ankunft noch Abfahrt gilt; am ersten Halt zählt nur die Abfahrt, am letzten
// nur die Ankunft.
func (l *Lage) entfaellt(i, n int) bool {
	return (l.AnAus[i] || i == 0) && (l.AbAus[i] || i == n-1) && (l.AnAus[i] || l.AbAus[i])
}

// fahrtStatus sammelt beim Durchgehen der Meldungen, was über die ganze Fahrt bekannt ist.
type fahrtStatus struct {
	aus        bool   // zuletzt als ausgefallen gemeldet
	seit       uint16 // Schritt, seit dem sie ausfällt
	ersatz     bool   // eine zusätzliche Fahrt unter anderer Kennung fährt an ihrer Stelle
	irisFaehrt uint16 // Schritt der letzten Meldung aus IRIS, nach der ein Halt gilt
}

func (s *fahrtStatus) setze(x aenderung) {
	if x.ausgefallen() && !s.aus {
		s.seit = x.t
	}
	s.aus = x.ausgefallen()
}

// sieh merkt, ob das Fahrzeug nach der letzten Meldung einer Quelle zu einer Seite des Halts schon dort war: Die gemeldete Zeit
// war beim Abruf erreicht. Ankunft und Abfahrt und die Quellen stehen für sich: Dass ein Zug erst später abfährt oder eine
// zweite Quelle noch die alte Prognose nennt, widerlegt seine Ankunft nicht.
func (l *Lage) sieh(x aenderung, basis int64, sollAn, sollAb int32, z *Zeitleiste) {
	if x.haltStatus() != 0 || x.ausgefallen() {
		return
	}
	for i, seite := range [2]struct {
		d    int16
		soll int32
	}{{x.an, sollAn}, {x.ab, sollAb}} {
		if seite.d == keinWert || i == 0 && x.pos() == 0 { // am ersten Halt war es erst mit der Abfahrt
			continue
		}
		bit := uint8(1) << (i + 2*b2i(x.ausIRIS()))
		if basis+int64(seite.soll)+int64(seite.d) <= int64(z.zeit(x.t)) {
			l.da[x.pos()] |= bit
		} else {
			l.da[x.pos()] &^= bit
		}
	}
}

// abgefahren sind die Bits in Lage.da, nach denen das Fahrzeug den Halt schon verließ.
const abgefahren = 0b1010

// setzeDurch trägt den Ausfall der ganzen Fahrt ein; An, Ab und Bedient gelten dabei ohne ihn. DELFI meldet ihn auch für
// Fahrten, die fuhren: Manche Unternehmen (S-Bahn Berlin und Hannover) nehmen jede Fahrt an ihrem Ende so aus dem Feed.
// Gemessen gegen IRIS am 14. und 15.12.2026: Vor der Abfahrt und ohne Zeichen, dass der Zug unterwegs ist, stimmt der Ausfall
// bei 99 % der Züge, danach nur bei der Hälfte.
//
//   - Nennt IRIS danach noch Zeiten oder streicht IRIS nur einen Teil, gilt IRIS; ebenso fährt sie, wenn unter anderer Kennung
//     eine zusätzliche Fahrt an ihrer Stelle fährt.
//   - War das Fahrzeug schon an einem Halt, der gilt, bleiben die Halte bis dorthin und die, deren Zeit bis zur Meldung
//     erreicht war; der Rest fällt aus.
//   - Sonst fällt die ganze Fahrt aus.
func (s *fahrtStatus) setzeDurch(seit int64, irisAus bool, l *Lage) {
	irisFaehrt := slices.ContainsFunc(l.iris, func(x [2]uint8) bool { return x[0] == 1 || x[1] == 1 })
	if s.ersatz || irisFaehrt && (irisAus || s.irisFaehrt > s.seit) {
		return
	}
	l.Echtzeit = true
	gesehen := -1
	for i, da := range l.da {
		if da != 0 && l.Bedient[i] {
			gesehen = i
		}
	}
	if gesehen < 0 {
		l.Ausgefallen = true
		return
	}
	for i := range l.An {
		l.AnAus[i] = l.AnAus[i] || i > gesehen && l.An[i] > seit
		l.AbAus[i] = l.AbAus[i] || (i > gesehen || i == gesehen && l.da[i]&abgefahren == 0) && l.Ab[i] > seit
	}
}

// ErsteAbweichung liefert die Abrufzeit der ersten Meldung, die ankündigt, was am Halt pos geschah (Vorlauf einer Störung): bei
// einem Halt, der ausfällt, jede Abweichung ab schwelle Sekunden oder Streichung davor, sonst eine Verspätung oder Verfrühung ab
// schwelle in dieselbe Richtung wie am Ende. Eine Prognose, die der anderen Quelle weicht, die Meldungen eines anderen Laufs und
// ein zurückgenommener Ausfall kündigen nichts an: Nennen DELFI und IRIS den Halt, zählt eine Meldung erst, wenn die Fahrt mit
// ihr an diesem Halt so weit abwich.
func (l *Lage) ErsteAbweichung(pos int, schwelle int16) (uint32, bool) {
	entfaellt := !l.Bedient[pos] || pos > 0 && l.AnAus[pos]
	frueh, spaet := true, true // welche Richtung zählt; war der Halt am Ende pünktlich, jede
	if !entfaellt && l.plus[pos] >= int64(schwelle) {
		frueh = false
	} else if !entfaellt && l.plus[pos] <= -int64(schwelle) {
		spaet = false
	}
	var streicht *aenderung // die erste Streichung irgendeines Halts: Halte, die IRIS nicht führt, fallen mit ihr aus
	for i, x := range l.gilt {
		if entfaellt && x.ausgefallen() {
			return l.z.zeit(x.t), true
		}
		if streicht == nil && x.faelltAus() {
			streicht = &l.gilt[i]
		}
		if int(x.pos()) != pos || x.zurFahrt() {
			continue
		}
		if x.haltStatus() == 0 {
			d := x.an
			if pos == 0 { // am ersten Halt zählt die Abfahrt
				d = x.ab
			}
			if d != keinWert && (spaet && d >= schwelle || frueh && d <= -schwelle) && l.wichAb(pos, x, int64(schwelle), spaet, frueh) {
				return l.z.zeit(x.t), true
			}
			continue
		}
		aus := x.haltStatus() == 1 // andere Quellen streichen den ganzen Halt, IRIS eine Seite: Es zählt die, nach der der Halt zählt
		if x.ausIRIS() && pos == 0 {
			aus = x.haltStatus() == irisAbAus
		}
		if entfaellt && aus {
			return l.z.zeit(x.t), true
		}
	}
	if entfaellt && streicht != nil {
		return l.z.zeit(streicht.t), true
	}
	return 0, false
}

// wichAb meldet, ob die Fahrt nach allem, was bis zur Meldung x bekannt war, am Halt pos ab schwelle abwich.
func (l *Lage) wichAb(pos int, x aenderung, schwelle int64, spaet, frueh bool) bool {
	if !x.ausIRIS() && l.irisZ[pos][0].d == keinWert && l.irisZ[pos][1].d == keinWert {
		return true // nur eine Quelle: Ihre letzte Angabe gilt
	}
	if l.dann == nil {
		l.dann = new(Lage)
	}
	l.z.Lage(l.p, l.f, l.basis, l.z.zeit(x.t), l.dann)
	return spaet && l.dann.plus[pos] >= schwelle || frueh && l.dann.plus[pos] <= -schwelle
}

// nimmIRIS übernimmt eine Angabe aus IRIS in l und meldet, ob sie einen Halt oder eine Seite streicht und ob sie mehr sagt als
// die andere Quelle bis dahin (für den Vorlauf). Ob der Halt gilt, hängt nicht daran, ob auch die Zeit zählt (seite): Nimmt IRIS
// einen Ausfall mit einer kleineren Prognose zurück, fährt der Zug wieder, mit der Verspätung der anderen Quelle.
func (z *Zeitleiste) nimmIRIS(p *Fahrplan, x aenderung, a int32, basis int64, l *Lage) (aus, gilt bool) {
	k := int(x.pos())
	seiten := &l.iris[k]
	switch x.haltStatus() {
	case irisAnAus:
		l.Echtzeit, seiten[0] = true, 2
		return true, true
	case irisAbAus:
		l.Echtzeit, seiten[1] = true, 2
		return true, true
	}
	for i, d := range [2]int16{x.an, x.ab} {
		if d != keinWert {
			seiten[i] = 1
		}
	}
	if x.marke() {
		return false, false
	}
	l.Echtzeit = true
	if l.st[k] == 1 { // die andere Quelle ließ den Halt vorher aus
		l.st[k] = 0
	}
	if x.haltStatus() == irisGeplant {
		return false, false
	}
	soll := [2]int32{p.An[a+int32(k)], p.Ab[a+int32(k)]}
	for i, d := range [2]int16{x.an, x.ab} {
		if d == keinWert {
			continue
		}
		da := basis+int64(soll[i])+int64(d) <= int64(z.zeit(x.t))
		l.irisZ[k][i] = irisSeite{d, x.t, da}
		sonst := [2]int16{l.an[k], l.ab[k]}[i]
		gilt = gilt || da || sonst == keinWert || d > sonst
		if l.st[k] == 2 { // die andere Quelle hat keine Daten mehr, IRIS schon
			l.st[k] = 0
		}
	}
	return false, gilt
}

// ausfaelleAusIRIS setzt die Ausfälle aus IRIS durch: Was IRIS zuletzt als ausgefallen meldete, fällt aus, auch wenn eine
// andere Quelle den Halt danach mit einer Zeit nennt. Eine Seite, zu der IRIS nichts sagt, folgt der anderen des Halts.
//
// Halte, die IRIS gar nicht führt (Strecken anderer Betreiber), fallen nur mit aus, wenn das nahe liegt: zwischen
// ausgefallenen Halten, höchstens so viele wie auf beiden Seiten zusammen, und an den Enden der Fahrt neben mindestens
// zwei ausgefallenen und höchstens so vielen, wie dort ausfallen. Lässt ein Zug nur einen Halt aus, bleibt der Rest.
func ausfaelleAusIRIS(iris [][2]uint8, anAus, abAus []bool) {
	n := len(iris)
	for i, s := range iris {
		if s[0] == 2 || s[1] == 2 && s[0] == 0 {
			anAus[i] = true
		}
		if s[1] == 2 || s[0] == 2 && s[1] == 0 {
			abAus[i] = true
		}
	}
	unbekannt := func(i int) bool { return iris[i] == [2]uint8{} }
	aus := func(i int) bool { return !unbekannt(i) && anAus[i] && abAus[i] }
	for i := 0; i < n; {
		if !unbekannt(i) {
			i++
			continue
		}
		j := i
		for j < n && unbekannt(j) {
			j++
		}
		// ausgefallene Halte unmittelbar davor und dahinter; der nächste zählt schon, wenn nur seine Seite dorthin entfällt
		davor, dahinter := 0, 0
		if i > 0 && !unbekannt(i-1) && abAus[i-1] {
			for davor = 1; i-davor-1 >= 0 && aus(i-davor) && aus(i-davor-1); davor++ {
			}
		}
		if j < n && anAus[j] {
			for dahinter = 1; j+dahinter < n && aus(j+dahinter-1) && aus(j+dahinter); dahinter++ {
			}
		}
		var mit bool
		switch {
		case i == 0 && j == n:
		case i == 0:
			mit = dahinter >= max(2, j-i)
		case j == n:
			mit = davor >= max(2, j-i)
		default:
			mit = davor > 0 && dahinter > 0 && j-i <= davor+dahinter
		}
		for ; i < j; i++ {
			if mit {
				anAus[i], abAus[i] = true, true
			}
		}
	}
}

// BekanntAb liefert die erste Abrufzeit in (nach, bis], zu der bekannt war, dass die Fahrt am Halt pos nicht abfährt. Sie fragt
// Lage nach jeder Streichung: Fährt im selben Abruf eine andere Fahrt an ihrer Stelle, ist nichts ausgefallen; fällt auch die später
// aus, ist es das dann. l dient zum Rechnen.
func (z *Zeitleiste) BekanntAb(p *Fahrplan, f int32, basis int64, pos int, nach, bis uint32, l *Lage) (uint32, bool) {
	if z == nil {
		return 0, false
	}
	for _, t := range z.streichungen(f, nach, bis) {
		if z.Lage(p, f, basis, z.zeit(t), l); l.Ausgefallen || l.AbAus[pos] {
			return z.zeit(t), true
		}
	}
	return 0, false
}

// streichungen liefert die Schritte in (nach, bis], zu denen etwas an der Fahrt ausfiel.
func (z *Zeitleiste) streichungen(f int32, nach, bis uint32) (schritte []uint16) {
	z.mu.RLock()
	defer z.mu.RUnlock()
	von, grenze := z.bisSchritt(nach), z.bisSchritt(bis)
	for _, x := range z.aenderungen(f) {
		if x.t > grenze {
			break
		}
		if x.t > von && (x.ausgefallen() || x.faelltAus() || x.zurFahrt() && x.an == ersatzFaelltAus) && (len(schritte) == 0 || schritte[len(schritte)-1] != x.t) {
			schritte = append(schritte, x.t)
		}
	}
	return schritte
}

// Straffe kürzt die Änderungen je Fahrt auf ihre Länge (beim Anhängen entsteht Reserve); nach dem Laden
// eines Tages aufgerufen.
func (z *Zeitleiste) Straffe() {
	z.mu.Lock()
	defer z.mu.Unlock()
	if z.flach != nil {
		return
	}
	for f, l := range z.jeFahrt {
		if cap(l) > len(l) {
			z.jeFahrt[f] = slices.Clone(l)
		}
	}
}

// Abschliessen gibt frei, was nur zum Nachladen gebraucht wird: den Stand der Zuordnung fremder Quellen (offene Zeilen,
// abgebildete Halte und Fahrten) und den IRIS-Index. Die Zähler der Zuordnung bleiben für /health. Für Tage, die
// Aktualisiere nicht mehr nachlädt (vor gestern).
//
// Dabei kommen alle Änderungen am Stück in einen flachen Tag (flacherTag), auch Wiederholungen: Aus ihnen liest Lage, dass
// ein Zug inzwischen da war (irisGilt) oder ein Halt passiert ist (laufVon). Ohne sie nannten bis Dezember 2026 rund 130
// Fahrten je Tag nach dem Abschließen andere Zeiten als vorher; sie sind unter einem Prozent der Änderungen.
func (z *Zeitleiste) Abschliessen() {
	fest := z.Zuordnung()
	z.mu.Lock()
	defer z.mu.Unlock()
	if z.abgeschlossen {
		return
	}
	z.zuordnungFest, z.fremd = fest, map[string]*fremdStand{}
	z.irisIdx, z.irisPlan, z.nachfolger, z.zusatz, z.faelltAus = nil, nil, nil, nil, nil
	z.abgeschlossen = true
	fl := &flacherTag{fahrten: make([]int32, 0, len(z.jeFahrt))}
	for f := range z.jeFahrt {
		fl.fahrten = append(fl.fahrten, f)
	}
	slices.Sort(fl.fahrten)
	fl.start = make([]uint32, 1, len(fl.fahrten)+1)
	fl.werte = make([]aenderung, 0, z.zeilen)
	fl.quelle = make([]uint8, len(fl.fahrten))
	nummer := map[string]uint8{}
	for i, f := range fl.fahrten {
		fl.werte = append(fl.werte, z.jeFahrt[f]...)
		fl.start = append(fl.start, uint32(len(fl.werte)))
		q := z.quelleVon[f]
		k, ok := nummer[q]
		if !ok && len(fl.quellen) < 256 {
			k = uint8(len(fl.quellen))
			nummer[q] = k
			fl.quellen = append(fl.quellen, q)
		}
		fl.quelle[i] = k
	}
	fl.werte = slices.Clip(fl.werte)
	z.flach, z.jeFahrt, z.quelleVon = fl, nil, nil
	z.zeilen = len(fl.werte)
	z.fassung.Add(1)
}

// Abgeschlossen meldet, ob Abschliessen schon lief.
func (z *Zeitleiste) Abgeschlossen() bool {
	z.mu.RLock()
	defer z.mu.RUnlock()
	return z.abgeschlossen
}
