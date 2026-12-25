package umwelt

import "math"

// Punkt ist ein Ort mit Kennung.
type Punkt struct {
	Kennung  string
	Lat, Lon float64
}

// Abstand liefert die Entfernung zweier Orte in Metern (Großkreis, Kugel mit 6.371 km).
func Abstand(lat1, lon1, lat2, lon2 float64) float64 {
	const r = 6371000
	p1, p2 := lat1*math.Pi/180, lat2*math.Pi/180
	dp, dl := p2-p1, (lon2-lon1)*math.Pi/180
	a := math.Sin(dp/2)*math.Sin(dp/2) + math.Cos(p1)*math.Cos(p2)*math.Sin(dl/2)*math.Sin(dl/2)
	return 2 * r * math.Asin(math.Sqrt(a))
}

// wechselAb: So viele Meter näher muss ein anderer Messort liegen, damit eine Gemeinde zu ihm wechselt.
const wechselAb = 2000

// Zuordnung ist Naechster mit Gedächtnis: Eine Gemeinde behält ihren bisherigen Ort (bisher: Kennung der Mitte → Ort), solange
// er zu orte gehört, im Umkreis liegt und kein anderer mehr als wechselAb näher ist. Die Mitte einer Gemeinde folgt den Halten
// der letzten Tage; ohne das wechselten Gemeinden zwischen zwei Stationen von Tag zu Tag die Seite.
func Zuordnung(mitten, orte []Punkt, umkreis float64, bisher map[string]string) map[string]struct {
	Ort     string
	Abstand float64
} {
	aus := Naechster(mitten, orte, umkreis)
	lage := make(map[string]Punkt, len(orte))
	for _, o := range orte {
		lage[o.Kennung] = o
	}
	for _, m := range mitten {
		o, da := lage[bisher[m.Kennung]]
		if !da {
			continue
		}
		n, ok := aus[m.Kennung]
		if d := Abstand(m.Lat, m.Lon, o.Lat, o.Lon); ok && d <= umkreis && d <= n.Abstand+wechselAb {
			n.Ort, n.Abstand = o.Kennung, d
			aus[m.Kennung] = n
		}
	}
	return aus
}

// Naechster liefert je Mitte den nächsten Ort höchstens umkreis Meter entfernt (Kennung der Mitte → Ort, Abstand).
func Naechster(mitten, orte []Punkt, umkreis float64) map[string]struct {
	Ort     string
	Abstand float64
} {
	aus := map[string]struct {
		Ort     string
		Abstand float64
	}{}
	for _, m := range mitten {
		best, bestD := "", math.Inf(1)
		for _, o := range orte {
			// schnelle Vorauswahl über Breite: ein Grad sind rund 111 km
			if math.Abs(o.Lat-m.Lat)*111000 > math.Min(bestD, umkreis) {
				continue
			}
			if d := Abstand(m.Lat, m.Lon, o.Lat, o.Lon); d < bestD {
				best, bestD = o.Kennung, d
			}
		}
		if best != "" && bestD <= umkreis {
			aus[m.Kennung] = struct {
				Ort     string
				Abstand float64
			}{best, bestD}
		}
	}
	return aus
}
