package rekonstruktion

import (
	"cmp"
	"math"
	"slices"
)

// Doppelte Fahrten: Der DELFI-Fahrplan enthält manche Fahrt zweimal, einmal je Verkehrsunternehmen oder Verbund, das sie
// liefert, mit eigener trip_id, eigenen Haltestellen-IDs und eigenem agency_name (15.12.2026: rund 4.400 Paare, etwa der
// RE1 der ODEG oder die Linie 1901 unter „Stadtbus Weiden“ und „PVU-1000er-Linien“). An einem Tag, an dem beide
// verkehren, zählt nur eine davon: Aktiv lässt die andere weg, und damit Tafel, Karte, Suche und Fakten. Hat die
// behaltene Fahrt keine Echtzeit, gilt die der anderen (Zeitleiste.traeger).

// sucheDoppelte findet alle Paare und merkt sich je Fahrt die Fahrten, denen sie weicht. Zwei Fahrten sind dieselbe, wenn
// Linienname, Verkehrsmittel und Zahl der Halte gleich sind, die Betreiber verschieden, und wenn sie an jedem Halt zur selben
// Zeit höchstens meter voneinander halten; bei gleicher Fahrtnummer genügen erster und letzter Halt. meter 0: keine Suche.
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

// gleicherLauf vergleicht Orte und Zeiten zweier Fahrten mit gleich vielen Halten.
func (p *Fahrplan) gleicherLauf(f, g int32, nurEnden bool, meter float64) bool {
	a, e := p.Positionen(f)
	b, _ := p.Positionen(g)
	n := e - a
	for i := int32(0); i < n; i++ {
		if nurEnden && i > 0 && i < n-1 {
			continue
		}
		if !nurEnden && (p.An[a+i] != p.An[b+i] || p.Ab[a+i] != p.Ab[b+i]) {
			return false
		}
		x, y := p.Halte[p.HaltIdx[a+i]], p.Halte[p.HaltIdx[b+i]]
		grad := 111_320.0 // Meter je Breitengrad
		if math.Hypot((x.Lon-y.Lon)*grad*math.Cos(x.Lat*math.Pi/180), (x.Lat-y.Lat)*grad) > meter {
			return false
		}
	}
	return true
}

// ohneDoppelte entfernt aus den Fahrten eines Tages (aufsteigend) die, die einer anderen Fahrt dieses Tages weichen, und
// liefert dazu je behaltener Fahrt die entfernten.
func (p *Fahrplan) ohneDoppelte(aktiv []int32) ([]int32, map[int32][]int32) {
	if len(p.weicht) == 0 {
		return aktiv, nil
	}
	heute := func(f int32) bool { _, ok := slices.BinarySearch(aktiv, f); return ok }
	ersatz := map[int32]int32{}
	for f, vor := range p.weicht {
		if !heute(f) {
			continue
		}
		for _, g := range vor {
			if heute(g) {
				if alt, ok := ersatz[f]; !ok || g < alt {
					ersatz[f] = g
				}
			}
		}
	}
	if len(ersatz) == 0 {
		return aktiv, nil
	}
	rest := make([]int32, 0, len(aktiv)-len(ersatz))
	for _, f := range aktiv {
		if _, weg := ersatz[f]; !weg {
			rest = append(rest, f)
		}
	}
	zu := map[int32][]int32{}
	for f, g := range ersatz {
		for { // eine Fahrt dreier Unternehmen: bis zu der, die bleibt
			h, weg := ersatz[g]
			if !weg {
				break
			}
			g = h
		}
		zu[g] = append(zu[g], f)
	}
	for _, l := range zu {
		slices.Sort(l)
	}
	return rest, zu
}

// doppelteAm liefert je Fahrt des Betriebstags d die doppelten Fahrten, die Aktiv ihretwegen weglässt.
func (p *Fahrplan) doppelteAm(d Datum) map[int32][]int32 {
	p.Aktiv(d)
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.doppelt[d]
}
