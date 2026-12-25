package umwelt

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
)

// Pollengebiet ist eines der 27 Gebiete der Pollenvorhersage des DWD (Tabelle pollengebiete). Lat und Lon liegen innerhalb.
type Pollengebiet struct {
	Kennung, Name string
	Lat, Lon      float64
	umrisse       [][][2]float64 // je Punkt Länge, Breite
}

// Pollengebiete liefert die eingebaute Tabelle in ihrer Reihenfolge.
var Pollengebiete = sync.OnceValues(func() ([]Pollengebiet, error) {
	t, err := LeseTabelle("", "pollengebiete", "gebiet", "name", "lat", "lon", "umriss")
	if err != nil {
		return nil, err
	}
	var g []Pollengebiet
	for _, z := range t.Zeilen {
		if n := len(g); n == 0 || g[n-1].Kennung != z["gebiet"] {
			lat, e1 := strconv.ParseFloat(z["lat"], 64)
			lon, e2 := strconv.ParseFloat(z["lon"], 64)
			if e1 != nil || e2 != nil {
				return nil, fmt.Errorf("Pollengebiet %s hat keinen Ort", z["gebiet"])
			}
			g = append(g, Pollengebiet{Kennung: z["gebiet"], Name: z["name"], Lat: lat, Lon: lon})
		}
		f := strings.Fields(z["umriss"])
		u := make([][2]float64, 0, len(f)/2)
		for i := 0; i+1 < len(f); i += 2 {
			lon, e1 := strconv.ParseFloat(f[i], 64)
			lat, e2 := strconv.ParseFloat(f[i+1], 64)
			if e1 != nil || e2 != nil {
				return nil, fmt.Errorf("Umriss des Pollengebiets %s ist unlesbar bei %q", z["gebiet"], f[i])
			}
			u = append(u, [2]float64{lon, lat})
		}
		l := &g[len(g)-1]
		l.umrisse = append(l.umrisse, u)
	}
	return g, nil
})

// ImPollengebiet liefert das Gebiet, in dem der Ort liegt, sonst das nächste höchstens umkreis Meter entfernte: Die Umrisse
// sind vereinfacht, an Küsten und Grenzen liegen Orte knapp daneben.
func ImPollengebiet(gebiete []Pollengebiet, lat, lon, umkreis float64) (kennung string, abstand float64, ok bool) {
	abstand = math.Inf(1)
	for _, g := range gebiete {
		for _, u := range g.umrisse {
			d := zumUmriss(u, lat, lon)
			if d == 0 {
				return g.Kennung, 0, true
			}
			if d < abstand {
				kennung, abstand = g.Kennung, d
			}
		}
	}
	return kennung, abstand, abstand <= umkreis
}

// zumUmriss liefert 0 für einen Ort im Umriss, sonst die Entfernung zur nächsten Kante in Metern (ebene Näherung am Ort).
func zumUmriss(u [][2]float64, lat, lon float64) float64 {
	const grad = 111195 // Meter je Grad Breite auf der Kugel von Abstand
	kx := grad * math.Cos(lat*math.Pi/180)
	innen, best := false, math.Inf(1)
	for i, j := 0, len(u)-1; i < len(u); j, i = i, i+1 {
		ax, ay := (u[j][0]-lon)*kx, (u[j][1]-lat)*grad
		bx, by := (u[i][0]-lon)*kx, (u[i][1]-lat)*grad
		if (ay > 0) != (by > 0) && ax+(bx-ax)*(-ay)/(by-ay) > 0 {
			innen = !innen
		}
		t := 0.0
		if l := (bx-ax)*(bx-ax) + (by-ay)*(by-ay); l > 0 {
			t = math.Max(0, math.Min(1, -(ax*(bx-ax)+ay*(by-ay))/l))
		}
		best = math.Min(best, math.Hypot(ax+t*(bx-ax), ay+t*(by-ay)))
	}
	if innen {
		return 0
	}
	return best
}
