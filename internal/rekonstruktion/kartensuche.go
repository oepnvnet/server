package rekonstruktion

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strings"
)

// Suche der Karte (GET /karte/suche?text=): Halte und Linien in ganz Deutschland mit ihrer Lage, damit die Karte dorthin
// springen kann, auch wenn dort noch nichts geladen ist. Orte sucht die Seite selbst.

// KartenHalt ist ein gefundener Halt (Station; Steige zählen zu ihr).
type KartenHalt struct {
	ID   string  `json:"id"`
	Name string  `json:"name"`          // wie in den Fakten, für /ort/<Name> und /karte/tafel: „Marienplatz (München)“
	Ort  string  `json:"ort,omitempty"` // Gemeinde, sobald die Grenzen geladen sind
	Lon  float64 `json:"lon"`
	Lat  float64 `json:"lat"`
}

// KartenLinie ist eine gefundene Linie mit dem Rahmen um ihre Halte und einem Fahrzeug, das gerade fährt.
type KartenLinie struct {
	Linie      string      `json:"linie"`
	Betreiber  string      `json:"betreiber"`
	LinieSeite string      `json:"linie_seite"` // Name für /linie/<Name>
	Art        string      `json:"art"`         // Gattung: ICE, RE, S-Bahn, Bus …
	Klasse     string      `json:"klasse"`
	Lon        float64     `json:"lon"` // eine Stelle an der Linie: das Fahrzeug, sonst ein Halt
	Lat        float64     `json:"lat"`
	Rahmen     [4]float64  `json:"rahmen"`    // w, s, o, n um die Halte der Linie
	Unterwegs  int         `json:"unterwegs"` // so viele Fahrzeuge fahren gerade
	Fahrzeug   *KartenZiel `json:"fahrzeug"`  // eines davon; null, wenn keines fährt
}

// KartenZiel ist ein Fahrzeug, zu dem die Karte springen kann.
type KartenZiel struct {
	ID  string  `json:"id"`
	Lon float64 `json:"lon"`
	Lat float64 `json:"lat"`
}

// KartenTreffer ist die Antwort der Suche, die besten Treffer zuerst.
type KartenTreffer struct {
	Halte  []KartenHalt  `json:"halte"`
	Linien []KartenLinie `json:"linien"`
}

// linieSeite ist der Wert der Dimension linie: So heißt die Seite /linie/<Name>.
func linieSeite(l Linie) string { return l.Name + " · " + l.Betreiber }

// Kartensuche findet Halte und Linien, in denen jedes Wort von text am Anfang eines Wortes steht: bei Halten im Namen oder
// in der Gemeinde, bei Linien im Namen, im Betreiber oder in der Gattung („Bus 154“). Höchstens auskunft.karte_suche_anzahl
// je Gruppe.
func (a *Auskunft) Kartensuche(ctx context.Context, text string) (*KartenTreffer, error) {
	a.mu.RLock()
	p, n := a.p, a.n
	a.mu.RUnlock()
	if p == nil {
		return nil, ErrNichtBereit
	}
	aus := &KartenTreffer{Halte: []KartenHalt{}, Linien: []KartenLinie{}}
	q := frageWoerter(text)
	if len(q) == 0 || len(text) > 200 || len([]rune(strings.Join(q, ""))) < 2 {
		return aus, nil
	}
	a.sucheKartenHalte(p, n, q, aus, a.e.KarteSucheAnzahl)
	return aus, a.sucheKartenLinien(ctx, p, q, aus)
}

func (a *Auskunft) sucheKartenHalte(p *Fahrplan, n *Netz, q []string, aus *KartenTreffer, anzahl int) {
	type treffer struct {
		h    int32
		wert float64
	}
	var alle []treffer
	for i := range p.Halte {
		h := int32(i)
		if ort(p, h) != h || n.fahrten[h] == 0 {
			continue
		}
		nw, wert, fehlt := n.namen.woerter[i], 0.0, 0
		for _, w := range q {
			if x := wortTreffer(nw, w, 3, 2); x > 0 {
				wert += x
			} else {
				fehlt++
			}
		}
		if fehlt == len(q) {
			continue // die Gemeinde allein genügt nicht: sonst fände „Köln“ jeden Halt der Stadt, den die Seite als Ort hat
		}
		if fehlt > 0 {
			gw := n.gemeindeWoerter(h)
			if slices.ContainsFunc(q, func(w string) bool { return wortTreffer(nw, w, 1, 1) == 0 && wortTreffer(gw, w, 1, 1) == 0 }) {
				continue
			}
			wert += float64(fehlt)
		}
		if strings.HasPrefix(nw[0], q[0]) {
			wert++
		}
		if fehlt == 0 && n.namen.art[i]&mitHauptbahnhof != 0 {
			wert += 2 // „Köln H“: der Hauptbahnhof vor dem Heumarkt, den mehr Bahnen anfahren
		}
		// viele Fahrten: der Hauptbahnhof vor der Bushaltestelle daneben; kürzere Namen passen genauer
		alle = append(alle, treffer{h, wert + 0.3*math.Log2(1+float64(n.fahrten[h])) - 0.3*float64(len(nw)-len(q))})
	}
	slices.SortFunc(alle, func(x, y treffer) int { return cmp.Or(cmp.Compare(y.wert, x.wert), cmp.Compare(x.h, y.h)) })
	gesehen := map[[2]string]bool{} // gleicher Name im selben Ort: die Seiten einer Straße
	for _, t := range alle {
		if len(aus.Halte) >= anzahl {
			return
		}
		h := p.Halte[t.h]
		g, _ := a.gemeindeAn(h.Lat, h.Lon)
		name := a.stationen.Load().von(p, t.h)
		if k := [2]string{name, g}; !gesehen[k] {
			gesehen[k] = true
			aus.Halte = append(aus.Halte, KartenHalt{ID: h.ID, Name: name, Ort: g, Lon: rund5(h.Lon), Lat: rund5(h.Lat)})
		}
	}
}

// linienWert wertet eine Linie gegen die Wörter einer Suche: 10 für den ganzen Namen, 0 ohne Treffer. Betreiber und Gattung
// grenzen nur ein.
func (a *Auskunft) linienWert(l Linie, q []string) float64 {
	name := woerter(l.Name)
	ganz := strings.Join(name, "")
	if ganz == strings.Join(q, "") { // „RE 5“ wie „RE5“
		return 10
	}
	mehr := append(append(woerter(a.art(l)), woerter(l.Betreiber)...), ganz)
	wert, imNamen := 0.0, false
	for _, w := range q {
		x := wortTreffer(name, w, 5, 2)
		imNamen = imNamen || x > 0
		if x = max(x, wortTreffer(mehr, w, 1, 0.5)); x == 0 {
			return 0
		}
		wert += x
	}
	if !imNamen {
		return 0
	}
	return wert
}

func (a *Auskunft) sucheKartenLinien(ctx context.Context, p *Fahrplan, q []string, aus *KartenTreffer) error {
	type treffer struct {
		linie     Linie
		wert      float64
		unterwegs int
		fahrzeug  *KartenZiel
		rahmen    [4]float64
		halt      int32 // ein Halt der Linie, für die Lage ohne Fahrzeug
	}
	je := map[string]*treffer{}
	for _, l := range p.Linien {
		k := linieSeite(l)
		if je[k] != nil {
			continue
		}
		wert := a.linienWert(l, q)
		if wert > 0 {
			je[k] = &treffer{linie: l, wert: wert, rahmen: [4]float64{math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)}}
		}
	}
	if len(je) == 0 {
		return nil
	}
	x, err := a.fahrzeugStand(ctx, a.jetzt())
	if err != nil {
		return err
	}
	for i := range x.fz {
		f := &x.fz[i]
		if t := je[linieSeite(x.p.Linien[x.p.Fahrten[f.fahrt].Linie])]; t != nil {
			t.unterwegs++
			if t.fahrzeug == nil {
				t.fahrzeug = &KartenZiel{ID: x.p.fahrzeugID(f.tag, f.fahrt), Lon: rund5(f.lon), Lat: rund5(f.lat)}
			}
		}
	}
	liste := make([]*treffer, 0, len(je))
	for _, t := range je {
		liste = append(liste, t)
	}
	slices.SortFunc(liste, func(x, y *treffer) int {
		return cmp.Or(cmp.Compare(y.wert, x.wert), cmp.Compare(y.unterwegs, x.unterwegs), strings.Compare(linieSeite(x.linie), linieSeite(y.linie)))
	})
	liste = liste[:min(len(liste), a.e.KarteSucheAnzahl)]
	gezeigt := map[int32]*treffer{} // Nummer der Linie → Treffer; ein Name kann mehrere Nummern haben
	for i, l := range p.Linien {
		if t := je[linieSeite(l)]; t != nil && slices.Contains(liste, t) {
			gezeigt[int32(i)] = t
		}
	}
	for f := range p.Fahrten {
		t := gezeigt[p.Fahrten[f].Linie]
		if t == nil || f > 0 && p.Start[f] == p.Start[f-1] && p.Fahrten[f].Linie == p.Fahrten[f-1].Linie {
			continue // dieselben Halte wie die Fahrt davor
		}
		s, e := p.Positionen(int32(f))
		t.halt = p.HaltIdx[s]
		for _, h := range p.HaltIdx[s:e] {
			o := p.Halte[h]
			r := &t.rahmen
			r[0], r[1], r[2], r[3] = min(r[0], o.Lon), min(r[1], o.Lat), max(r[2], o.Lon), max(r[3], o.Lat)
		}
	}
	for _, t := range liste {
		if math.IsInf(t.rahmen[0], 0) {
			continue // eine Linie ohne Fahrten
		}
		for i := range t.rahmen {
			t.rahmen[i] = rund5(t.rahmen[i])
		}
		lon, lat := rund5(p.Halte[t.halt].Lon), rund5(p.Halte[t.halt].Lat)
		if t.fahrzeug != nil {
			lon, lat = t.fahrzeug.Lon, t.fahrzeug.Lat
		}
		aus.Linien = append(aus.Linien, KartenLinie{Lon: lon, Lat: lat, Linie: t.linie.Name, Betreiber: betreiberAnzeige(t.linie.Betreiber), LinieSeite: linieSeite(t.linie), Art: a.art(t.linie),
			Klasse: Verkehrsklasse(t.linie.Typ), Rahmen: t.rahmen, Unterwegs: t.unterwegs, Fahrzeug: t.fahrzeug})
	}
	return nil
}
