package rekonstruktion

import (
	"cmp"
	"math"
	"slices"
	"strings"

	"github.com/cespare/xxhash/v2"
)

// musterIndex ordnet die Fahrten nach ihrem Haltemuster (der Folge ihrer Halte). Bahntafel und Karte suchen darüber
// nur die Fahrten, die einen Bahnhof bedienen oder im Zeitfenster unterwegs sind, statt alle Fahrten des Tages
// durchzugehen (17.12.2026: 0,4 s je Tafel, 36 % der Rechenzeit unter Last). Der Index gehört zum Fahrplan und
// entsteht einmal nach dem Laden; ob eine Fahrt an einem Tag verkehrt, sagt die Bitliste des Tages (aktivBits).
//
// Umfang mit dem DELFI-Fahrplan vom Dezember 2026: 3,6 Mio. Fahrten in 294.000 Mustern; je Fahrt 4 Byte, je Halt
// eines Musters 6 Byte, je Halt des Fahrplans 4 Byte für den Bahnhof und je Bahnhof 4 Byte für die Namensliste.
type musterIndex struct {
	// je Muster m: die Fahrten fahrten[fahrtStart[m]:fahrtStart[m+1]], aufsteigend nach erster Abfahrt (Soll)
	fahrtStart []int32
	fahrten    []int32
	von        []int32 // je Fahrt ihr Muster
	erste      []int32 // erste Abfahrt (Soll ab Basis) je Eintrag in fahrten: die Suche liest sie am Stück
	// je Muster: seine Halte als Positionen einer Fahrt mit diesem Muster (HaltIdx[kopf:kopfEnde])
	kopf, kopfEnde []int32
	// je Muster: Rahmen (w, s, o, n) um die Bahnhöfe seiner Halte, für Karten mit Ausschnitt
	rahmen [][4]float64
	// je Muster: kleinster und größter Abstand einer Sollzeit (An oder Ab) zur ersten Abfahrt über alle seine Fahrten
	vor, nach []int32
	// je Bahnhof b (ort eines Halts): die Muster, die ihn bedienen, und die Stelle in der Fahrt
	ortStart  []int32
	ortMuster []int32
	ortStelle []uint16
	// alle Bahnhöfe nach Namen sortiert
	namen []int32
}

// musterIndexAus schaltet den Index ab (Tests vergleichen damit die Antworten mit und ohne Index).
var musterIndexAus = false

// index liefert den Musterindex des Fahrplans; beim ersten Aufruf entsteht er (Aktualisiere baut ihn gleich nach dem
// Laden). nil: ein Muster hat mehr Halte, als eine Stelle fasst; dann gehen Tafel und Karte alle Fahrten durch.
func (p *Fahrplan) index() *musterIndex {
	if musterIndexAus {
		return nil
	}
	p.idxEinmal.Do(func() { p.idx = baueMusterIndex(p) })
	return p.idx
}

func baueMusterIndex(p *Fahrplan) *musterIndex {
	// Muster: gleiche Folge von Halten; der Hash sammelt Kandidaten, der Vergleich entscheidet
	type musterKopf struct{ start, ende int32 }
	var koepfe []musterKopf
	nachHash := map[uint64][]int32{}
	musterVon := make([]int32, len(p.Fahrten))
	var vor, nach []int32
	for f := range p.Fahrten {
		s, e := p.Start[f], p.Ende[f]
		if e-s > math.MaxUint16 {
			return nil
		}
		if f > 0 && s == p.Start[f-1] { // gleicher Inhalt wie die Fahrt davor (so legt das Laden sie ab)
			musterVon[f] = musterVon[f-1]
			continue
		}
		h := xxhash.Sum64(alsBytes(p.HaltIdx[s:e]))
		m := int32(-1)
		for _, k := range nachHash[h] {
			if kk := koepfe[k]; slices.Equal(p.HaltIdx[kk.start:kk.ende], p.HaltIdx[s:e]) {
				m = k
				break
			}
		}
		if m < 0 {
			m = int32(len(koepfe))
			koepfe = append(koepfe, musterKopf{s, e})
			nachHash[h] = append(nachHash[h], m)
			vor, nach = append(vor, math.MaxInt32), append(nach, math.MinInt32)
		}
		musterVon[f] = m
		erste := p.Ab[s]
		for k := s; k < e; k++ {
			vor[m] = min(vor[m], p.An[k]-erste, p.Ab[k]-erste)
			nach[m] = max(nach[m], p.An[k]-erste, p.Ab[k]-erste)
		}
	}
	nachHash = nil
	x := &musterIndex{von: musterVon, fahrtStart: make([]int32, len(koepfe)+1), fahrten: make([]int32, len(p.Fahrten)), erste: make([]int32, len(p.Fahrten)), vor: vor, nach: nach}
	for _, m := range musterVon {
		x.fahrtStart[m+1]++
	}
	for m := range koepfe {
		x.fahrtStart[m+1] += x.fahrtStart[m]
	}
	fuell := slices.Clone(x.fahrtStart[:len(koepfe)])
	for f, m := range musterVon {
		x.fahrten[fuell[m]] = int32(f)
		fuell[m]++
	}
	// je Muster nach erster Abfahrt ordnen; sortiert werden Paare am Stück, nicht Verweise in den Fahrplan
	type paar struct{ erste, f int32 }
	var puffer []paar
	for m := range koepfe {
		teil := x.fahrten[x.fahrtStart[m]:x.fahrtStart[m+1]]
		puffer = puffer[:0]
		for _, f := range teil {
			puffer = append(puffer, paar{p.Ab[p.Start[f]], f})
		}
		slices.SortFunc(puffer, func(a, b paar) int { return cmp.Or(cmp.Compare(a.erste, b.erste), cmp.Compare(a.f, b.f)) })
		for i, y := range puffer {
			teil[i] = y.f
			x.erste[int(x.fahrtStart[m])+i] = y.erste
		}
	}
	x.kopf, x.kopfEnde, x.rahmen = make([]int32, len(koepfe)), make([]int32, len(koepfe)), make([][4]float64, len(koepfe))
	for m, k := range koepfe {
		x.kopf[m], x.kopfEnde[m] = k.start, k.ende
		r := [4]float64{math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)}
		for _, h := range p.HaltIdx[k.start:k.ende] {
			o := p.Halte[ort(p, h)]
			r[0], r[1], r[2], r[3] = min(r[0], o.Lon), min(r[1], o.Lat), max(r[2], o.Lon), max(r[3], o.Lat)
		}
		x.rahmen[m] = r
	}
	// Bahnhöfe: je Muster jede Stelle an ihrem Bahnhof
	x.ortStart = make([]int32, len(p.Halte)+1)
	for _, k := range koepfe {
		for _, h := range p.HaltIdx[k.start:k.ende] {
			x.ortStart[ort(p, h)+1]++
		}
	}
	for b := range p.Halte {
		x.ortStart[b+1] += x.ortStart[b]
	}
	n := x.ortStart[len(p.Halte)]
	x.ortMuster, x.ortStelle = make([]int32, n), make([]uint16, n)
	fuell = slices.Clone(x.ortStart[:len(p.Halte)])
	for m, k := range koepfe {
		for i, h := range p.HaltIdx[k.start:k.ende] {
			b := ort(p, h)
			x.ortMuster[fuell[b]], x.ortStelle[fuell[b]] = int32(m), uint16(i)
			fuell[b]++
		}
	}
	// Namensliste aller Bahnhöfe
	istOrt := make([]bool, len(p.Halte))
	for h := range p.Halte {
		istOrt[ort(p, int32(h))] = true
	}
	for b, ja := range istOrt {
		if ja {
			x.namen = append(x.namen, int32(b))
		}
	}
	slices.SortFunc(x.namen, func(a, b int32) int {
		return cmp.Or(strings.Compare(p.Halte[a].Name, p.Halte[b].Name), cmp.Compare(a, b))
	})
	return x
}

// orteMitNamen liefert die Bahnhöfe mit genau diesem Namen.
func (x *musterIndex) orteMitNamen(p *Fahrplan, name string) []int32 {
	i, _ := slices.BinarySearchFunc(x.namen, name, func(b int32, n string) int { return strings.Compare(p.Halte[b].Name, n) })
	j := i
	for j < len(x.namen) && p.Halte[x.namen[j]].Name == name {
		j++
	}
	return x.namen[i:j]
}

// andererLauf meldet, ob an diesem Tag eine Fahrt mit denselben Halten und Liniennamen rund versatz Sekunden nach f
// beginnt, höchstens spiel davon entfernt.
func (x *musterIndex) andererLauf(p *Fahrplan, d Datum, f int32, versatz, spiel int64) bool {
	s, _ := p.Positionen(f)
	mitte := int64(p.Ab[s]) + versatz
	heute := p.aktivBits(d)
	for _, g := range x.fahrtenAb(x.von[f], mitte-spiel, mitte+spiel) {
		if g != f && heute.hat(g) && p.Linien[p.Fahrten[g].Linie].Name == p.Linien[p.Fahrten[f].Linie].Name {
			return true
		}
	}
	return false
}

// fahrtenAb liefert die Fahrten des Musters m, deren erste Abfahrt (Soll, Sekunden ab Basis) in [von, bis] liegt.
func (x *musterIndex) fahrtenAb(m int32, von, bis int64) []int32 {
	a, e := x.fahrtStart[m], x.fahrtStart[m+1]
	erste := x.erste[a:e]
	i, _ := slices.BinarySearchFunc(erste, von, func(t int32, v int64) int { return cmp.Compare(int64(t), v) })
	j := i
	for j < len(erste) && int64(erste[j]) <= bis {
		j++
	}
	return x.fahrten[int(a)+i : int(a)+j]
}

// musterImRahmen markiert die Muster, die einen Bahnhof im Rahmen (w, s, o, n) bedienen könnten (ihr eigener Rahmen
// überschneidet ihn).
func (x *musterIndex) musterImRahmen(r [4]float64) []bool {
	drin := make([]bool, len(x.rahmen))
	for m, q := range x.rahmen {
		drin[m] = q[0] <= r[2] && q[2] >= r[0] && q[1] <= r[3] && q[3] >= r[1]
	}
	return drin
}

// musterImKorridor markiert die Muster, die einen Halt im Korridor berühren (nil: kein Korridor).
func (x *musterIndex) musterImKorridor(p *Fahrplan, korridor []bool) []bool {
	if korridor == nil {
		return nil
	}
	// über die Bahnhöfe der Halte im Korridor: jede Stelle jedes Musters steht genau einmal unter ihrem Bahnhof
	drin := make([]bool, len(x.kopf))
	gesehen := make([]bool, len(p.Halte))
	for h, ja := range korridor {
		b := ort(p, int32(h))
		if !ja || gesehen[b] {
			continue
		}
		gesehen[b] = true
		for e := x.ortStart[b]; e < x.ortStart[b+1]; e++ {
			if m := x.ortMuster[e]; !drin[m] && korridor[p.HaltIdx[x.kopf[m]+int32(x.ortStelle[e])]] {
				drin[m] = true
			}
		}
	}
	return drin
}

// tagFahrt ist eine Fahrt an einem Betriebstag.
type tagFahrt struct {
	tag   Datum
	fahrt int32
}

// ordneTagFahrten sortiert nach Tag und Fahrt und entfernt Doppelte: die Reihenfolge, in der Tafel und Karte früher
// alle Fahrten des Tages durchgingen.
func ordneTagFahrten(l []tagFahrt) []tagFahrt {
	slices.SortFunc(l, func(a, b tagFahrt) int { return cmp.Or(cmp.Compare(a.tag, b.tag), cmp.Compare(a.fahrt, b.fahrt)) })
	return slices.Compact(l)
}

// fahrtenAmOrt liefert die Fahrten am Tag tag (Basis basis), die einen der Bahnhöfe orte bedienen und dort eine Sollzeit
// in [von, bis] (Unix-Sekunden) haben könnten; aktiv sagt, welche Fahrten am Tag verkehren. Das Ergebnis enthält jede
// solche Fahrt, aber auch Fahrten, die der Aufrufer noch genau prüfen muss.
func (x *musterIndex) fahrtenAmOrt(p *Fahrplan, orte []int32, tag Datum, basis, von, bis int64, aktiv bitListe, aus []tagFahrt) []tagFahrt {
	for _, b := range orte {
		for e := x.ortStart[b]; e < x.ortStart[b+1]; e++ {
			m := x.ortMuster[e]
			for _, f := range x.fahrtenAb(m, von-basis-int64(x.nach[m]), bis-basis-int64(x.vor[m])) {
				if aktiv.hat(f) {
					aus = append(aus, tagFahrt{tag, f})
				}
			}
		}
	}
	return aus
}

// fahrtenImFenster liefert die Fahrten am Tag tag (Basis basis), die zwischen von und bis (Unix-Sekunden) unterwegs
// sein könnten: mit Echtzeit (echtzeit) um puffer Sekunden Verspätung erweitert, ohne Echtzeit nur mit ihren Sollzeiten
// (ohne Angaben liegt jede Zeit der Fahrt zwischen ihrer frühesten und spätesten Sollzeit). Der Aufrufer prüft genau.
// muster (nil: alle) beschränkt die Suche auf markierte Muster.
func (x *musterIndex) fahrtenImFenster(p *Fahrplan, tag Datum, basis, von, bis, puffer int64, aktiv bitListe, echtzeit func(int32) bool, muster []bool, aus []tagFahrt) []tagFahrt {
	for m := range x.vor {
		if muster != nil && !muster[m] {
			continue
		}
		vor, nach := int64(x.vor[m]), int64(x.nach[m])
		for _, f := range x.fahrtenAb(int32(m), von-basis-puffer-nach, bis-basis+puffer-min(vor, 0)) {
			if !aktiv.hat(f) {
				continue
			}
			if erste := basis + int64(p.Ab[p.Start[f]]); (erste+nach < von || erste+vor > bis) && !echtzeit(f) {
				continue
			}
			aus = append(aus, tagFahrt{tag, f})
		}
	}
	return aus
}

// bitListe sagt je Fahrt, ob sie an einem Tag verkehrt.
type bitListe []uint64

func (b bitListe) hat(f int32) bool { return b[f>>6]&(1<<(f&63)) != 0 }

// aktivBits liefert die Fahrten des Betriebstags d als Bitliste (zwischengespeichert wie Aktiv).
func (p *Fahrplan) aktivBits(d Datum) bitListe {
	p.mu.Lock()
	b, ok := p.bits[d]
	p.mu.Unlock()
	if ok {
		return b
	}
	b = make(bitListe, (len(p.Fahrten)+63)/64)
	for _, f := range p.Aktiv(d) {
		b[f>>6] |= 1 << (f & 63)
	}
	p.mu.Lock()
	if p.bits == nil {
		p.bits = map[Datum]bitListe{}
	}
	p.bits[d] = b
	p.merkeTag(d)
	p.mu.Unlock()
	return b
}
