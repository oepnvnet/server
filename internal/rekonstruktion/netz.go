package rekonstruktion

import (
	"math"
	"slices"

	"github.com/oepnvnet/server/internal/einstellungen"
)

// zellMeter ist die Kantenlänge einer Gitterzelle. Sie bestimmt nur die Geschwindigkeit der Suche,
// die Ergebnisse hängen allein von den Radien in den Einstellungen ab.
const zellMeter = 500.0

// Fussweg führt zu einem Halt und dauert so viele Sekunden.
type Fussweg struct {
	Halt  int32
	Dauer int32
}

// Netz kennt die Lage der Halte, Fußwege und Umstiege eines Fahrplans.
type Netz struct {
	p       *Fahrplan
	e       einstellungen.Auskunft
	bedient []bool  // Halt hat mindestens eine Fahrt
	bahn    []bool  // Halt wird von Zügen bedient
	station []bool  // Halt ist Station mit Bahnsteigen
	fahrten []int32 // je Bahnhof (ort) die Fahrten des Fahrplans, die ihn bedienen: der große Ort vor dem kleinen
	namen   *namenIndex
	// gemeinde nennt die Gemeinde einer Stelle für die Namenssuche; nil ohne Grenzen (Auskunft.MitGemeinden)
	gemeinde Gemeindename
	zellen   map[[2]int32][]int32
	cosLat   float64

	umStart []int32 // Umstiege von Halt h: umZiel[umStart[h]:umStart[h+1]]
	umZiel  []Fussweg
}

func NeuesNetz(p *Fahrplan, e einstellungen.Auskunft) *Netz {
	n := &Netz{p: p, e: e, bedient: make([]bool, len(p.Halte)), bahn: make([]bool, len(p.Halte)), station: make([]bool, len(p.Halte)), zellen: map[[2]int32][]int32{}, fahrten: make([]int32, len(p.Halte))}
	for f := range p.Fahrten {
		vm := Verkehrsmittel(p.Linien[p.Fahrten[f].Linie].Typ)
		zug := vm == "Zug" || vm == "S-Bahn"
		a, e := p.Positionen(int32(f))
		for _, h := range p.HaltIdx[a:e] {
			n.bedient[h] = true
			n.fahrten[ort(p, h)]++
			if zug {
				n.bahn[h] = true
				if s := p.Halte[h].Station; s >= 0 {
					n.bahn[s] = true
				}
			}
		}
	}
	for _, h := range p.Halte {
		if h.Station >= 0 {
			n.station[h.Station] = true
		}
	}
	n.namen = baueNamen(p)
	var lat float64
	zahl := 0
	for i, h := range p.Halte {
		if n.bedient[i] {
			lat += h.Lat
			zahl++
		}
	}
	if zahl > 0 {
		lat /= float64(zahl)
	}
	n.cosLat = math.Cos(lat * math.Pi / 180)
	stationen := map[int32][]int32{}
	for i, h := range p.Halte {
		if !n.bedient[i] {
			continue
		}
		z := n.zelle(h.Lat, h.Lon)
		n.zellen[z] = append(n.zellen[z], int32(i))
		if h.Station >= 0 {
			stationen[h.Station] = append(stationen[h.Station], int32(i))
		}
	}
	n.umStart = make([]int32, len(p.Halte)+1)
	for i, h := range p.Halte {
		n.umStart[i] = int32(len(n.umZiel))
		if !n.bedient[i] {
			continue
		}
		gesehen := map[int32]bool{int32(i): true}
		if h.Station >= 0 {
			for _, j := range stationen[h.Station] {
				if !gesehen[j] {
					gesehen[j] = true
					d := max(int32(e.UmstiegStation.D().Seconds()), n.gehen(n.meter(h.Lat, h.Lon, p.Halte[j].Lat, p.Halte[j].Lon)))
					n.umZiel = append(n.umZiel, Fussweg{j, d})
				}
			}
		}
		for _, f := range n.umkreis(h.Lat, h.Lon, float64(e.FusswegRadius)) {
			if !gesehen[f.Halt] {
				gesehen[f.Halt] = true
				n.umZiel = append(n.umZiel, Fussweg{f.Halt, f.Dauer + int32(e.UmstiegHalt.D().Seconds())})
			}
		}
	}
	n.umStart[len(p.Halte)] = int32(len(n.umZiel))
	return n
}

func (n *Netz) zelle(lat, lon float64) [2]int32 {
	return [2]int32{int32(math.Floor(lat * 110540 / zellMeter)), int32(math.Floor(lon * 111320 * n.cosLat / zellMeter))}
}

// meter liefert die Luftlinie (Näherung für kurze Strecken).
func (n *Netz) meter(lat1, lon1, lat2, lon2 float64) float64 {
	dy := (lat2 - lat1) * 110540
	dx := (lon2 - lon1) * 111320 * n.cosLat
	return math.Hypot(dx, dy)
}

// gehen liefert die Gehzeit in Sekunden für eine Luftlinie.
func (n *Netz) gehen(meter float64) int32 {
	return int32(math.Ceil(meter * float64(n.e.Umwegfaktor) / 100 / float64(n.e.Gehgeschwindigkeit) * 60))
}

// umkreis liefert die bedienten Halte im Radius, nach Entfernung sortiert, mit Gehzeit ohne Umstieg.
func (n *Netz) umkreis(lat, lon, radius float64) []Fussweg {
	z := n.zelle(lat, lon)
	r := int32(math.Ceil(radius / zellMeter))
	type kandidat struct {
		h int32
		m float64
	}
	var k []kandidat
	for a := z[0] - r; a <= z[0]+r; a++ {
		for b := z[1] - r; b <= z[1]+r; b++ {
			for _, h := range n.zellen[[2]int32{a, b}] {
				if m := n.meter(lat, lon, n.p.Halte[h].Lat, n.p.Halte[h].Lon); m <= radius {
					k = append(k, kandidat{h, m})
				}
			}
		}
	}
	slices.SortFunc(k, func(x, y kandidat) int {
		if x.m != y.m {
			return int(math.Copysign(1, x.m-y.m))
		}
		return int(x.h - y.h)
	})
	w := make([]Fussweg, len(k))
	for i, x := range k {
		w[i] = Fussweg{x.h, n.gehen(x.m)}
	}
	return w
}

// Zugang liefert die nächsten Halte um einen Ort (höchstens zugang_max im zugang_radius).
func (n *Netz) Zugang(lat, lon float64) []Fussweg {
	w := n.umkreis(lat, lon, float64(n.e.ZugangRadius))
	if len(w) > n.e.ZugangMax {
		w = w[:n.e.ZugangMax]
	}
	return w
}

// Umstiege liefert die Fußwege von einem Halt zu anderen Halten, jeweils mit Umstiegszeit.
func (n *Netz) Umstiege(h int32) []Fussweg { return n.umZiel[n.umStart[h]:n.umStart[h+1]] }

// Direkt liefert die Gehzeit zwischen zwei Orten, wenn sie im Zugangsradius liegen.
func (n *Netz) Direkt(lat1, lon1, lat2, lon2 float64) (int32, bool) {
	m := n.meter(lat1, lon1, lat2, lon2)
	if m > float64(n.e.ZugangRadius) {
		return 0, false
	}
	return n.gehen(m), true
}
