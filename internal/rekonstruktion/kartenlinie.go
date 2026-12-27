package rekonstruktion

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/oepnvnet/server/internal/frische"
	"github.com/oepnvnet/server/internal/gleise"
	"github.com/oepnvnet/server/internal/zwischenspeicher"
)

// Eine Linie auf der Karte: GET /karte/linie nennt ihren ganzen Weg und ihre Halte, GET /karte/linie/fahrzeuge alles, was
// gerade auf ihr fährt. Der Name ist der Wert der Dimension linie („RE5 · National Express“). Denselben Namen gibt es
// manchmal in mehreren Städten („1 · DB Regio Bus Bayern“): Was nicht über gemeinsame Halte zusammenhängt, ist eine eigene
// Linie, und bei=Breite,Länge wählt die nächste.

var errLinieUnbekannt = errors.New("Linie unbekannt")

// linienNetz ist eine Linie an einem Tag: die Fahrten eines Namens, die über Halte zusammenhängen.
type linienNetz struct {
	linie     Linie
	stationen map[int32]int32    // Station → Halte aller Fahrten dort
	paare     map[[2]int32]int32 // aufeinanderfolgende Stationen (Richtung egal: kleinere zuerst) → Fahrten
	enden     map[[2]int32]int32 // erste und letzte Station → Fahrten
	fahrten   int32
}

// linieSchluessel: Netze je Name und Tag im Zwischenspeicher.
type linieSchluessel struct {
	plan    string // Fahrplan.kennung
	beiwerk uint64
	tag     Datum
	name    string
}

// linienSpeicherMB begrenzt die Netze der zuletzt gefragten Linien.
const linienSpeicherMB = 8

var speicherLinien = zwischenspeicher.Neu("karte_linien")

func (a *Auskunft) linienSpeicher() *zwischenspeicher.Speicher[linieSchluessel, []*linienNetz] {
	a.linienEinmal.Do(func() {
		a.linien = zwischenspeicher.NeuerSpeicher[linieSchluessel, []*linienNetz](speicherLinien, linienSpeicherMB<<20)
	})
	return a.linien
}

// linienNetze liefert die Netze der Linie name am Tag tag, das mit den meisten Fahrten zuerst. Fährt sie an dem Tag nicht,
// gelten alle ihre Fahrten im Fahrplan.
func (a *Auskunft) linienNetze(p *Fahrplan, tag Datum, name string) []*linienNetz {
	linien := a.linienSpeicher()
	sch := linieSchluessel{p.kennung(), a.beiwerk.Load(), tag, name}
	if n, ok := linien.Hole(sch); ok {
		return n
	}
	n := baueLinienNetze(p, p.aktivBits(tag), name)
	if len(n) == 0 {
		n = baueLinienNetze(p, nil, name)
	}
	bytes := int64(64)
	for _, x := range n {
		bytes += 200 + 40*int64(len(x.stationen)+len(x.paare)+len(x.enden))
	}
	a.legeFuer(p, func() { linien.Lege(sch, n, bytes) })
	return n
}

func baueLinienNetze(p *Fahrplan, aktiv bitListe, name string) []*linienNetz {
	ist := map[int32]bool{}
	for i, l := range p.Linien {
		if linieSeite(l) == name {
			ist[int32(i)] = true
		}
	}
	if len(ist) == 0 {
		return nil
	}
	// Stationen einer Fahrt gehören zusammen (Vereinigung über die erste)
	eltern := map[int32]int32{}
	var wurzel func(int32) int32
	wurzel = func(s int32) int32 {
		e, ok := eltern[s]
		if !ok {
			eltern[s] = s
			return s
		}
		if e == s {
			return s
		}
		w := wurzel(e)
		eltern[s] = w
		return w
	}
	var fahrten []int32
	for f := range p.Fahrten {
		if !ist[p.Fahrten[f].Linie] || aktiv != nil && !aktiv.hat(int32(f)) {
			continue
		}
		fahrten = append(fahrten, int32(f))
		s, e := p.Positionen(int32(f))
		erste := ort(p, p.HaltIdx[s])
		for _, h := range p.HaltIdx[s+1 : e] {
			eltern[wurzel(ort(p, h))] = wurzel(erste)
		}
	}
	je := map[int32]*linienNetz{}
	for _, f := range fahrten {
		s, e := p.Positionen(f)
		w := wurzel(ort(p, p.HaltIdx[s]))
		n := je[w]
		if n == nil {
			n = &linienNetz{linie: p.Linien[p.Fahrten[f].Linie], stationen: map[int32]int32{}, paare: map[[2]int32]int32{}, enden: map[[2]int32]int32{}}
			je[w] = n
		}
		n.fahrten++
		n.enden[[2]int32{ort(p, p.HaltIdx[s]), ort(p, p.HaltIdx[e-1])}]++
		vor := int32(-1)
		for _, h := range p.HaltIdx[s:e] {
			o := ort(p, h)
			if o == vor {
				continue
			}
			n.stationen[o]++
			if vor >= 0 {
				n.paare[[2]int32{min(vor, o), max(vor, o)}]++
			}
			vor = o
		}
	}
	aus := make([]*linienNetz, 0, len(je))
	for _, n := range je {
		aus = append(aus, n)
	}
	slices.SortFunc(aus, func(a, b *linienNetz) int {
		return cmp.Or(cmp.Compare(b.fahrten, a.fahrten), cmp.Compare(a.kleinste(), b.kleinste()))
	})
	return aus
}

func (n *linienNetz) kleinste() int32 {
	k := int32(math.MaxInt32)
	for s := range n.stationen {
		k = min(k, s)
	}
	return k
}

// linieBei wählt aus den Netzen das, dessen Halt der Stelle am nächsten liegt; ohne Stelle das mit den meisten Fahrten.
func linieBei(p *Fahrplan, netze []*linienNetz, bei *[2]float64) *linienNetz {
	best, nah := netze[0], math.Inf(1)
	if bei == nil || len(netze) == 1 {
		return best
	}
	for _, n := range netze {
		for s := range n.stationen {
			if d := entfernung(bei[0], bei[1], p.Halte[s].Lat, p.Halte[s].Lon); d < nah {
				best, nah = n, d
			}
		}
	}
	return best
}

// LinieAufKarte ist die Antwort von /karte/linie.
type LinieAufKarte struct {
	Linie      string       `json:"linie"`
	LinieSeite string       `json:"linie_seite"`
	Betreiber  string       `json:"betreiber"`
	Art        string       `json:"art"`
	Klasse     string       `json:"klasse"`
	Enden      [2]string    `json:"enden"`    // die zwei Endhalte der häufigsten Fahrt
	Mehrfach   bool         `json:"mehrfach"` // den Namen gibt es an mehreren Orten; bei= sagt, welcher gemeint ist
	Rahmen     [4]float64   `json:"rahmen"`   // w, s, o, n
	Halte      []KachelHalt `json:"halte"`    // alle Halte, ohne Reihenfolge
	Wege       []fzWegAus   `json:"wege"`     // je Paar aufeinanderfolgender Halte ein Stück
	Mitte      [2]float64   `json:"mitte"`    // Breite, Länge eines Halts der Linie, für bei=
}

// seltenerWeg: Stücke, die weniger als dieser Anteil der Fahrten des häufigsten Stücks nutzt und deren Verlauf niemand
// kennt, fehlen auf der Karte. Es sind einzelne Fahrten, die Halte auslassen; als gerade Striche zerschnitten sie das Bild.
const seltenerWeg = 0.1

func (a *Auskunft) linieAufKarte(p *Fahrplan, n *linienNetz, mehrfach bool, stufe int) *LinieAufKarte {
	wege, h := a.fahrzeugWegeVon(p), a.kartenHalteVon(p)
	klasse := Verkehrsklasse(n.linie.Typ)
	aus := &LinieAufKarte{Linie: n.linie.Name, LinieSeite: linieSeite(n.linie), Betreiber: betreiberAnzeige(n.linie.Betreiber), Art: a.art(n.linie), Klasse: klasse,
		Mehrfach: mehrfach, Rahmen: [4]float64{math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)}, Halte: []KachelHalt{}, Wege: []fzWegAus{}}
	var beste, bestes int32 = -1, 0
	gesehen := map[string]bool{}
	for _, s := range sortiert(n.stationen) {
		q := p.Halte[s]
		r := &aus.Rahmen
		r[0], r[1], r[2], r[3] = min(r[0], rund5(q.Lon)), min(r[1], rund5(q.Lat)), max(r[2], rund5(q.Lon)), max(r[3], rund5(q.Lat))
		if n.stationen[s] > bestes {
			beste, bestes = s, n.stationen[s]
		}
		// die Stelle der Linie, nicht der Punkt der Station: Sonst läge der Halt neben ihrem Weg
		if name := h.namen.von(p, s); !gesehen[name] {
			gesehen[name] = true
			aus.Halte = append(aus.Halte, KachelHalt{Name: name, Lon: rund5(q.Lon), Lat: rund5(q.Lat), K: 1 << klassenIndex(klasse)})
		}
	}
	aus.Mitte = [2]float64{rund5(p.Halte[beste].Lat), rund5(p.Halte[beste].Lon)}
	enden, meiste := [2]int32{}, int32(0)
	for e, k := range n.enden {
		if e[0] != e[1] && (k > meiste || k == meiste && (e[0] < enden[0] || e[0] == enden[0] && e[1] < enden[1])) {
			enden, meiste = e, k
		}
	}
	if meiste > 0 {
		aus.Enden = [2]string{h.namen.von(p, enden[0]), h.namen.von(p, enden[1])}
	}
	paare := make([][2]int32, 0, len(n.paare))
	haeufig := int32(0)
	for k, z := range n.paare {
		paare = append(paare, k)
		haeufig = max(haeufig, z)
	}
	slices.SortFunc(paare, func(a, b [2]int32) int { return cmp.Or(cmp.Compare(a[0], b[0]), cmp.Compare(a[1], b[1])) })
	for _, k := range paare {
		v, art := wege.verlauf(p, k[:], klasse, stufe)
		if art == wegLuftlinie && float64(n.paare[k]) < seltenerWeg*float64(haeufig) {
			continue
		}
		aus.Wege = append(aus.Wege, fzWegAus{Punkte: gleise.Kodiere(v), Art: art})
	}
	return aus
}

func sortiert[V any](m map[int32]V) []int32 {
	l := make([]int32, 0, len(m))
	for k := range m {
		l = append(l, k)
	}
	slices.Sort(l)
	return l
}

// linieFrage liest name= und bei= und liefert den Stand und das gemeinte Netz.
func (a *Auskunft) linieFrage(ctx context.Context, r *http.Request) (x *fahrzeugStand, n *linienNetz, mehrfach bool, err error) {
	q := r.URL.Query()
	name := q.Get("name")
	if name == "" || len(name) > 300 {
		return nil, nil, false, EingabeFehler{errors.New("Welche Linie? name angeben, etwa /karte/linie?name=RE5%20%C2%B7%20National%20Express.")}
	}
	var bei *[2]float64
	if s := q.Get("bei"); s != "" {
		lat, lon, ok := strings.Cut(s, ",")
		b, e1 := strconv.ParseFloat(strings.TrimSpace(lat), 64)
		l, e2 := strconv.ParseFloat(strings.TrimSpace(lon), 64)
		if !ok || e1 != nil || e2 != nil {
			return nil, nil, false, EingabeFehler{fmt.Errorf("bei = %q ist keine Stelle. Breite und Länge angeben, etwa bei=50.94,6.96.", s)}
		}
		bei = &[2]float64{b, l}
	}
	t, err := a.kartenZeit(r.URL.Query().Get("zeit"))
	if err != nil {
		return nil, nil, false, err
	}
	if x, err = a.fahrzeugStand(ctx, t); err != nil {
		return nil, nil, false, err
	}
	netze := a.linienNetze(x.p, DatumAus(t.In(a.zone)), name)
	if len(netze) == 0 {
		return nil, nil, false, errLinieUnbekannt
	}
	return x, linieBei(x.p, netze, bei), len(netze) > 1, nil
}

func (a *Auskunft) linieFehler(w http.ResponseWriter, err error) {
	if err == errLinieUnbekannt {
		schreibeJSON(w, http.StatusNotFound, fehlerAntwort{"Diese Linie steht gerade in keinem Fahrplan.", "nicht_gefunden"})
		return
	}
	a.kartenFehler(w, err)
}

func (a *Auskunft) linieRouten(mux *frische.Mux) {
	mux.HandleFunc("GET /karte/linie", frische.Stunde, func(w http.ResponseWriter, r *http.Request) {
		x, n, mehrfach, err := a.linieFrage(r.Context(), r)
		if err != nil {
			a.linieFehler(w, err)
			return
		}
		if _, err := a.neueFahrzeugWege(r.Context(), x.p); err != nil {
			a.linieFehler(w, err)
			return
		}
		zoom, _ := strconv.ParseFloat(r.URL.Query().Get("zoom"), 64)
		schreibeKompakt(w, r, http.StatusOK, a.linieAufKarte(x.p, n, mehrfach, gleiseStufe(stufeZumZoom(x.stufen, zoom), len(x.stufen))))
	})
	// dieselbe Form wie eine Kachel von /karte/fahrzeuge, ohne kachel und zellen
	mux.HandleFunc("GET /karte/linie/fahrzeuge", frische.NachTag, func(w http.ResponseWriter, r *http.Request) {
		if t, err := a.kartenZeit(r.URL.Query().Get("zeit")); err == nil && a.kenntFertiges(w, r, t) { // einen Fehler meldet linieFrage
			return
		}
		ctx, s := a.mitHerkunft(r.Context())
		x, n, _, err := a.linieFrage(ctx, r)
		if err != nil {
			a.linieFehler(w, err)
			return
		}
		zoom, _ := strconv.ParseFloat(r.URL.Query().Get("zoom"), 64)
		aus := fzKachelAus{Stand: x.stand, Naechster: x.stand + x.takt, Takt: x.takt, Fahrzeuge: []fzAus{}, Zellen: []fzZelleAus{}, Halte: map[string]fzHaltAus{}, Wege: map[string]fzWegAus{}}
		name, stufe := linieSeite(n.linie), stufeZumZoom(x.stufen, zoom)
		for i := range x.fz {
			f := &x.fz[i]
			if linieSeite(x.p.Linien[x.p.Fahrten[f.fahrt].Linie]) != name {
				continue
			}
			if s, _ := x.p.Positionen(f.fahrt); n.stationen[ort(x.p, x.p.HaltIdx[s])] > 0 {
				aus.Fahrzeuge = append(aus.Fahrzeuge, a.fahrzeugAus(x, f, stufe, aus.Halte, aus.Wege))
			}
		}
		a.standKopf(w, x, s)
		schreibeKompakt(w, r, http.StatusOK, aus)
	})
}
