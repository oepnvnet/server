package rekonstruktion

import (
	"cmp"
	"slices"
)

// Doppelte Fahrten: Der DELFI-Fahrplan enthält manche Fahrt zweimal, einmal je Verkehrsunternehmen oder Verbund, das sie
// liefert, mit eigener trip_id, eigenen Haltestellen-IDs und eigenem agency_name (15.12.2026: rund 4.400 Paare, etwa der
// RE1 der ODEG oder die Linie 1901 unter „Stadtbus Weiden“ und „PVU-1000er-Linien“). An einem Tag, an dem beide
// verkehren, zählt nur eine davon: Aktiv lässt die andere weg, und damit Tafel, Karte, Suche und Fakten. Hat die
// behaltene Fahrt keine Echtzeit, gilt die der anderen (Zeitleiste.traeger).

// sucheDoppelte findet alle Paare und merkt sich je Fahrt die Fahrten, denen sie weicht. Zwei Fahrten sind dieselbe, wenn
// Linienname, Verkehrsmittel und Zahl der Halte gleich sind, die Betreiber verschieden, und wenn sie an jedem Halt zur selben
// Zeit höchstens meter voneinander halten. Bei gleicher Fahrtnummer dürfen Unternehmen Zwischenhalte verschieden angeben
// (zwischenhaltPasst), der erste und der letzte müssen gleich sein. meter 0: keine Suche.
// Gleiche Fahrten desselben Betreibers bleiben beide: das können zwei Wagen sein.
func (p *Fahrplan) sucheDoppelte(meter int) {
	p.weicht = nil
	if meter <= 0 {
		return
	}
	type schluessel struct {
		name, klasse   string
		ab, an, anzahl int32
	}
	je := map[schluessel][]int32{}
	fahrten := make([]int32, len(p.Linien)) // Fahrten je Linie
	for f := range p.Fahrten {
		li := p.Fahrten[f].Linie
		fahrten[li]++
		if p.Fahrten[f].OhneSollzeiten { // überall dieselbe Zeit: sagt nichts über die Fahrt
			continue
		}
		a, e := p.Positionen(int32(f))
		k := schluessel{p.Linien[li].Name, Verkehrsklasse(p.Linien[li].Typ), p.Ab[a], p.An[e-1], e - a}
		je[k] = append(je[k], int32(f))
	}
	// Vorrang: die Fahrt mit bekanntem Unternehmen, dann die der Linie mit mehr Fahrten, dann nach Namen und ID
	vor := func(f, g int32) int {
		lf, lg := p.Fahrten[f].Linie, p.Fahrten[g].Linie
		rang := func(l int32) int {
			if betreiberUnbekannt(p.Linien[l].Betreiber) {
				return 1
			}
			return 0
		}
		return cmp.Or(cmp.Compare(rang(lf), rang(lg)), cmp.Compare(fahrten[lg], fahrten[lf]),
			cmp.Compare(p.Linien[lf].Betreiber, p.Linien[lg].Betreiber), cmp.Compare(p.Linien[lf].ID, p.Linien[lg].ID), cmp.Compare(p.Fahrten[f].ID, p.Fahrten[g].ID))
	}
	type paar struct {
		f, g   int32 // Beginn der Positionen (Fahrten mit gleichem Inhalt teilen sie)
		nummer bool
	}
	gleich := map[paar]bool{}
	weicht := map[int32][]int32{}
	for _, fs := range je {
		for i, f := range fs {
			for _, g := range fs[i+1:] {
				if p.Fahrten[f].Linie == p.Fahrten[g].Linie || p.Linien[p.Fahrten[f].Linie].agencyName() == p.Linien[p.Fahrten[g].Linie].agencyName() {
					continue
				}
				k := paar{p.Start[f], p.Start[g], p.Fahrten[f].Nummer != "" && p.Fahrten[f].Nummer == p.Fahrten[g].Nummer}
				x, ok := gleich[k]
				if !ok {
					x = p.gleicherLauf(f, g, k.nummer, float64(meter))
					gleich[k] = x
				}
				if !x {
					continue
				}
				if vor(f, g) < 0 {
					weicht[g] = append(weicht[g], f)
				} else {
					weicht[f] = append(weicht[f], g)
				}
			}
		}
	}
	p.weicht = weicht
	p.mu.Lock()
	p.aktiv, p.bits, p.doppelt, p.ende, p.aktivReihe = nil, nil, nil, nil, nil // Tage, die schon ohne die Suche entstanden
	p.mu.Unlock()
}

// Zwei Unternehmen geben denselben Bahnhof mit bis zu gut zwei Kilometern Abstand an (Fangschleuse: alter und neuer
// Bahnhof, 2.008 m) und die Zeit eine Minute verschieden. Weiter weg liegt ein anderer Halt, auch wenn er genauso heißt: „Bahnhof“
// gibt es in vielen Orten.
const (
	zwischenhaltMeter = 2100
	zwischenhaltZeit  = 60 // Sekunden
)

// zwischenhaltPasst meldet, ob zwei Fahrten mit derselben Nummer, demselben Anfang und demselben Ende an den Stellen i und j
// ihrer Positionen denselben Halt meinen: derselbe Ort oder in der Nähe derselbe Name, dann ist auch die Zeit gleichgültig
// (Pufferzeiten stehen oft nur in einem der Fahrpläne; versatzAm rechnet sie um), oder ein nahes Gleis eines Zugs zur selben Zeit. Ohne die Prüfung wich ein Flügelzug
// Hanau–Kassel dem anderen über Frankfurt.
func (p *Fahrplan) zwischenhaltPasst(f int32, i, j int32, meter float64) bool {
	h, k := p.HaltIdx[i], p.HaltIdx[j]
	d := p.abstand(h, k)
	if d <= meter {
		return true
	}
	if d > zwischenhaltMeter {
		return false
	}
	if p.Halte[ort(p, h)].Name == p.Halte[ort(p, k)].Name {
		return true
	}
	klasse := Verkehrsklasse(p.Linien[p.Fahrten[f].Linie].Typ)
	return (klasse == "zug" || klasse == "sbahn") &&
		abs64(int64(p.An[i]-p.An[j])) <= zwischenhaltZeit && abs64(int64(p.Ab[i]-p.Ab[j])) <= zwischenhaltZeit
}

// gleicherLauf vergleicht Orte und Zeiten zweier Fahrten mit gleich vielen Halten.
func (p *Fahrplan) gleicherLauf(f, g int32, gleicheNummer bool, meter float64) bool {
	a, e := p.Positionen(f)
	b, _ := p.Positionen(g)
	n := e - a
	for i := int32(0); i < n; i++ {
		if gleicheNummer && i > 0 && i < n-1 {
			if !p.zwischenhaltPasst(f, a+i, b+i, meter) {
				return false
			}
			continue
		}
		if !gleicheNummer && (p.An[a+i] != p.An[b+i] || p.Ab[a+i] != p.Ab[b+i]) {
			return false
		}
		if p.abstand(p.HaltIdx[a+i], p.HaltIdx[b+i]) > meter {
			return false
		}
	}
	return true
}

// ohneDoppelte entfernt aus den Fahrten eines Tages (aufsteigend) die, die einer anderen Fahrt dieses Tages weichen, und
// liefert dazu je behaltener Fahrt die entfernten. Eine Fahrt weicht nur einer, die selbst bleibt und mit ihr verglichen ist: Liegt
// ein Halt bei A, B und C je knapp zwei Kilometer weiter, weicht B der Fahrt A, aber C ist von A zu weit weg und bleibt.
func (p *Fahrplan) ohneDoppelte(aktiv []int32) ([]int32, map[int32][]int32) {
	if len(p.weicht) == 0 {
		return aktiv, nil
	}
	heute := func(f int32) bool { _, ok := slices.BinarySearch(aktiv, f); return ok }
	ersatz := map[int32]int32{} // je Fahrt, die andere vor sich hat, die, der sie weicht; -1: Sie bleibt
	var weicht func(f int32) int32
	weicht = func(f int32) int32 {
		if len(p.weicht[f]) == 0 {
			return -1
		}
		if g, ok := ersatz[f]; ok {
			return g
		}
		fuer := int32(-1)
		for _, g := range p.weicht[f] { // der Vorrang ordnet alle Fahrten, im Kreis geht es nie
			if heute(g) && (fuer < 0 || g < fuer) && weicht(g) < 0 {
				fuer = g
			}
		}
		ersatz[f] = fuer
		return fuer
	}
	rest := make([]int32, 0, len(aktiv))
	zu := map[int32][]int32{}
	for _, f := range aktiv {
		if g := weicht(f); g < 0 {
			rest = append(rest, f)
		} else {
			zu[g] = append(zu[g], f)
		}
	}
	if len(zu) == 0 {
		return aktiv, nil
	}
	return rest, zu
}

// halteVersatz ist je Halt, um wie viele Sekunden Ankunft und Abfahrt einer Fahrt nach dem Soll einer anderen liegen.
type halteVersatz [][2]int32

// versatzVon vergleicht die Sollzeiten zweier Fahrten mit gleich vielen Halten; nil: überall gleich.
func (p *Fahrplan) versatzVon(g, f int32) halteVersatz {
	a, e := p.Positionen(g)
	b, _ := p.Positionen(f)
	if a == b || slices.Equal(p.An[a:e], p.An[b:b+e-a]) && slices.Equal(p.Ab[a:e], p.Ab[b:b+e-a]) {
		return nil
	}
	v := make(halteVersatz, e-a)
	for i := range v {
		v[i] = [2]int32{p.An[a+int32(i)] - p.An[b+int32(i)], p.Ab[a+int32(i)] - p.Ab[b+int32(i)]}
	}
	return v
}

// doppelteAm liefert je Fahrt des Betriebstags d die doppelten Fahrten, die Aktiv ihretwegen weglässt.
func (p *Fahrplan) doppelteAm(d Datum) map[int32][]int32 {
	p.Aktiv(d)
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.doppelt[d]
}
