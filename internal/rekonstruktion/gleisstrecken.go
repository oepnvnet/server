package rekonstruktion

import (
	"context"
	"os"
	"time"

	"github.com/oepnvnet/server/internal/gleise"
)

// gleisStrecken hält die Verläufe der Abschnitte auf den Gleisen (Streckendatei des Dienstes gleise, ODbL)
// für einen Fahrplan: je Paar von Stationen (kleinere zuerst) die Stufen, in Richtung von der kleineren.
type gleisStrecken struct {
	p         *Fahrplan
	je        map[[2]int32][][][2]float64
	osmStand  time.Time
	geaendert time.Time // Zeitstempel der gelesenen Datei
	geprueft  time.Time
}

// gleisVerlauf liefert den Verlauf von → nach in Stufe stufe (0: am feinsten), sonst nil.
func (g *gleisStrecken) gleisVerlauf(von, nach int32, stufe int) [][2]float64 {
	if g == nil {
		return nil
	}
	s, ok := g.je[[2]int32{min(von, nach), max(von, nach)}]
	if !ok || len(s) == 0 {
		return nil
	}
	stufe = max(0, min(stufe, len(s)-1))
	v := s[stufe]
	if von < nach {
		return v
	}
	r := make([][2]float64, len(v))
	for i, x := range v {
		r[len(v)-1-i] = x
	}
	return r
}

// gleisStreckenVon liefert die Strecken zum Fahrplan p; die Datei wird höchstens alle karte_gleise_pruefen
// auf Änderungen geprüft und bei Bedarf neu gelesen. Eine Anfrage liest, die übrigen warten, bis sie fertig ist oder ctx endet. Fehlt
// die Datei, bleiben die Abschnitte bei den Bahnhöfen.
func (a *Auskunft) gleisStreckenVon(ctx context.Context, p *Fahrplan) *gleisStrecken {
	pfad := a.e.KarteStreckenDatei
	if pfad == "" {
		return nil
	}
	g, frisch := a.gemerkteGleise(p)
	if frisch {
		return g
	}
	mitSperre(ctx, &a.karte.gleisLesen, gleiseWarten, func() { g = a.liesGleisStrecken(p, pfad) })
	return g
}

// gleiseWarten: So lange wartet eine Anfrage höchstens, bis eine andere die Streckendatei gelesen hat (einige Sekunden).
const gleiseWarten = time.Minute

// gemerkteGleise liefert die Strecken zu p aus dem Speicher, nil ohne; frisch: Die Datei ist noch nicht wieder zu prüfen.
func (a *Auskunft) gemerkteGleise(p *Fahrplan) (g *gleisStrecken, frisch bool) {
	a.karte.mu.Lock()
	defer a.karte.mu.Unlock()
	if g = a.karte.gleis; g == nil || g.p != p {
		return nil, false
	}
	return g, time.Since(g.geprueft) < a.e.KarteGleisePruefen.D()
}

// liesGleisStrecken prüft die Streckendatei und liest sie bei Bedarf (Aufruf mit gehaltenem a.karte.gleisLesen).
func (a *Auskunft) liesGleisStrecken(p *Fahrplan, pfad string) *gleisStrecken {
	g, frisch := a.gemerkteGleise(p) // vielleicht las sie gerade jemand
	if frisch {
		return g
	}
	info, err := os.Stat(pfad)
	if err != nil {
		return g
	}
	if g != nil && info.ModTime().Equal(g.geaendert) {
		a.karte.mu.Lock()
		g.geprueft = time.Now()
		a.karte.mu.Unlock()
		return g
	}
	stand := dateiStand{info.ModTime(), info.Size()}
	if stand == a.karte.kaputt && time.Since(a.karte.kaputtUm) < a.e.KarteGleisePruefen.D() {
		return g
	}
	d, err := gleise.LiesDateiStrecken(pfad)
	if err != nil {
		a.log.Warn("Streckendatei nicht lesbar; Abschnitte folgen den Bahnhöfen", "datei", pfad, "fehler", err)
		a.karte.kaputt, a.karte.kaputtUm = stand, time.Now()
		return g
	}
	neu := &gleisStrecken{p: p, je: map[[2]int32][][][2]float64{}, osmStand: d.OSMStand, geaendert: info.ModTime(), geprueft: time.Now()}
	for _, s := range d.Strecken {
		x, okX := p.HaltNach[s.Von]
		y, okY := p.HaltNach[s.Nach]
		if !okX || !okY {
			continue
		}
		x, y = ort(p, x), ort(p, y)
		if x == y {
			continue
		}
		var stufen [][][2]float64
		for _, kodiert := range s.Stufen {
			punkte, err := gleise.Dekodiere(kodiert)
			if err != nil || len(punkte) < 2 {
				stufen = nil
				break
			}
			v := make([][2]float64, len(punkte))
			for i, q := range punkte {
				v[i] = [2]float64{q[1], q[0]} // GeoJSON: Länge, Breite
			}
			if x > y { // gespeichert in Richtung von der kleineren Station
				for i, j := 0, len(v)-1; i < j; i, j = i+1, j-1 {
					v[i], v[j] = v[j], v[i]
				}
			}
			stufen = append(stufen, v)
		}
		if stufen != nil {
			neu.je[[2]int32{min(x, y), max(x, y)}] = stufen
		}
	}
	a.log.Info("Streckendatei gelesen", "datei", pfad, "strecken", len(neu.je), "von", len(d.Strecken), "osm_stand", d.OSMStand, "fahrplan", d.Fahrplan)
	a.karte.mu.Lock()
	gilt := a.istGeltend(p)
	if gilt {
		a.karte.gleis = neu
	}
	a.karte.mu.Unlock()
	if gilt {
		a.BeiwerkNeu()
	}
	return neu
}

// gleisStufe wählt die Stufe der Vereinfachung zur Zoomstufe: karte_gleise_ab_zoom nennt je Stufe die
// kleinste Zoomstufe (fein zuerst); darunter gilt die gröbste.
func (a *Auskunft) gleisStufe(zoom float64) int {
	for i, z := range a.e.KarteGleiseAbZoom {
		if zoom >= float64(z) {
			return i
		}
	}
	return len(a.e.KarteGleiseAbZoom)
}

// SetzeTypen führt die Linien aus liste mit ihrem neuen route_type (Busse, die der Fahrplan als
// Straßenbahn führt). Liefert die Zahl geänderter Linien.
func (p *Fahrplan) SetzeTypen(liste []gleise.LinieOhneGleis) int {
	neu := map[string]uint16{}
	for _, l := range liste {
		neu[l.RouteID] = l.NeuerTyp
	}
	n := 0
	for i := range p.Linien {
		if t, ok := neu[p.Linien[i].ID]; ok && p.Linien[i].Typ != t {
			p.Linien[i].Typ = t
			n++
		}
	}
	return n
}
