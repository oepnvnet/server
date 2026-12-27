package rekonstruktion

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/frische"
)

// Halte der Karte (GET /karte/halte/{z}/{x}/{y}): jede Station einmal, unter dem Namen, den Tafel und Ortsseite kennen.
// Weit draußen nur Bahnhöfe, näher auch Stadtbahnen, dann alle. Sie hängen nur am Fahrplan; die Antwort gilt eine Stunde.

// haltStufen: ab diesem Zoom der Karte die Halte dieser Klassen in Kacheln dieser Zoomstufe. Bushaltestellen liegen in
// Städten rund 300 m auseinander, ab Zoom 13 sind das gut 50 Bildpunkte.
var haltStufen = []einstellungen.FahrzeugStufe{
	{AbZoom: 10, KachelZoom: 8, Klassen: []string{"zug", "sbahn"}},
	{AbZoom: 12, KachelZoom: 10, Klassen: []string{"zug", "sbahn", "stadtbahn", "faehre"}},
	{AbZoom: 13, KachelZoom: 12, Klassen: []string{"zug", "sbahn", "stadtbahn", "bus", "faehre", "sonst"}},
}

// ausfallKachel: Ausfälle kommen in Kacheln dieser Zoomstufe, ab dem Zoom, ab dem es Halte gibt.
const ausfallKachel = 8

// kartenPunkt ist ein Halt der Karte: die Station, an der sein Punkt sitzt, und die Klassen aller Stationen seines Namens.
type kartenPunkt struct {
	station int32
	klassen uint8
}

// kartenHalte sind die Halte zu einem Fahrplan. Je Stufe stehen die Punkte nach Kachel geordnet, so liegt eine Kachel am
// Stück (rund 8 Byte je Halt und Stufe statt einer Map).
type kartenHalte struct {
	p      *Fahrplan
	namen  *stationsnamen
	punkte []kartenPunkt
	punkt  map[int32]int32 // Station → Station, an der ihr Punkt sitzt; nur wo es eine andere ist
	stufen [][]kachelPunkt
}

type kachelPunkt struct {
	kachel uint64
	punkt  int32
}

type kartenHalteSpeicher struct {
	mu sync.Mutex
	h  *kartenHalte
}

// kartenHalteVon liefert die Halte zu p; sie entstehen beim ersten Aufruf und neu, sobald die Namen der Stationen da sind.
func (a *Auskunft) kartenHalteVon(p *Fahrplan) *kartenHalte {
	n := a.stationen.Load()
	if n != nil && n.p != p {
		n = nil
	}
	a.halte.mu.Lock()
	defer a.halte.mu.Unlock()
	if h := a.halte.h; h != nil && h.p == p && h.namen == n {
		return h
	}
	h := baueKartenHalte(p, n)
	if a.istGeltend(p) {
		a.halte.h = h
	}
	return h
}

func baueKartenHalte(p *Fahrplan, namen *stationsnamen) *kartenHalte {
	x := &kartenHalte{p: p, namen: namen, punkt: map[int32]int32{}}
	klassen, fahrten := make([]uint8, len(p.Halte)), make([]int32, len(p.Halte))
	jeLinie := make([]uint8, len(p.Linien))
	for i, l := range p.Linien {
		jeLinie[i] = 1 << klassenIndex(Verkehrsklasse(l.Typ))
	}
	for f := range p.Fahrten {
		if f > 0 && p.Start[f] == p.Start[f-1] && p.Fahrten[f].Linie == p.Fahrten[f-1].Linie {
			continue // dieselben Halte wie die Fahrt davor
		}
		s, e := p.Positionen(int32(f))
		for _, h := range p.HaltIdx[s:e] {
			o := ort(p, h)
			klassen[o] |= jeLinie[p.Fahrten[f].Linie]
			fahrten[o]++
		}
	}
	// Verbünde führen denselben Halt mehrfach: ein Punkt je Name und Ort, an der Station mit den meisten Fahrten
	var alle []int32
	for s, k := range klassen {
		if k != 0 && p.Halte[s].Name != "" && (p.Halte[s].Lat != 0 || p.Halte[s].Lon != 0) {
			alle = append(alle, int32(s))
		}
	}
	name := make([]string, len(p.Halte)) // einmal nachschlagen statt bei jedem Vergleich
	for _, s := range alle {
		name[s] = namen.von(p, s)
	}
	slices.SortFunc(alle, func(a, b int32) int {
		return cmp.Or(strings.Compare(name[a], name[b]), cmp.Compare(fahrten[b], fahrten[a]), cmp.Compare(a, b))
	})
	erster := 0 // erster Punkt des laufenden Namens
	for i, s := range alle {
		if i == 0 || name[alle[i-1]] != name[s] {
			erster = len(x.punkte)
		}
		j := slices.IndexFunc(x.punkte[erster:], func(k kartenPunkt) bool { return p.abstand(k.station, s) <= gleicherOrtMeter })
		if j < 0 {
			x.punkte = append(x.punkte, kartenPunkt{s, klassen[s]})
			continue
		}
		x.punkte[erster+j].klassen |= klassen[s]
		x.punkt[s] = x.punkte[erster+j].station
	}
	x.punkte = slices.Clip(x.punkte)
	for _, st := range haltStufen {
		var bits uint8
		for _, k := range st.Klassen {
			bits |= 1 << klassenIndex(k)
		}
		var l []kachelPunkt
		for i, k := range x.punkte {
			if k.klassen&bits != 0 {
				h := p.Halte[k.station]
				l = append(l, kachelPunkt{kachelVon(st.KachelZoom, h.Lat, h.Lon), int32(i)})
			}
		}
		slices.SortFunc(l, func(a, b kachelPunkt) int {
			return cmp.Or(cmp.Compare(a.kachel, b.kachel), cmp.Compare(a.punkt, b.punkt))
		})
		x.stufen = append(x.stufen, slices.Clip(l))
	}
	return x
}

// punktVon liefert die Station, an der der Punkt zu s sitzt.
func (x *kartenHalte) punktVon(s int32) int32 {
	if o, ok := x.punkt[s]; ok {
		return o
	}
	return s
}

// KachelHalt ist ein Halt in einer Kachel.
type KachelHalt struct {
	Name string  `json:"name"` // für /karte/tafel und /ort/<Name>
	Lon  float64 `json:"lon"`
	Lat  float64 `json:"lat"`
	K    uint8   `json:"k"` // Klassen als Bits in der Reihenfolge von „klassen“ in /karte/konfig
}

func (x *kartenHalte) kachel(stufe int, k uint64) []KachelHalt {
	l := x.stufen[stufe]
	aus := []KachelHalt{}
	for i := sort.Search(len(l), func(i int) bool { return l[i].kachel >= k }); i < len(l) && l[i].kachel == k; i++ {
		q := x.punkte[l[i].punkt]
		h := x.p.Halte[q.station]
		aus = append(aus, KachelHalt{Name: x.namen.von(x.p, q.station), Lon: rund5(h.Lon), Lat: rund5(h.Lat), K: q.klassen})
	}
	return aus
}

// ausfallZaehler sammelt beim Rechnen eines Stands die Abfahrten, die ausfallen: je Station.
type ausfallZaehler map[int32]int32

// ausfallVoraus: so weit nach vorn zählt die Karte ausgefallene Abfahrten, in Sekunden.
const ausfallVoraus = 3600

// zaehle nimmt die Halte der Fahrt auf, an denen sie laut Fahrplan zwischen stand und stand+ausfallVoraus abfährt und
// nicht hält.
func (z ausfallZaehler) zaehle(p *Fahrplan, fahrt int32, basis int64, l *Lage, stand int64) {
	s, e := p.Positionen(fahrt)
	for i := range e - s - 1 { // am letzten Halt fährt nichts ab
		if ab := basis + int64(p.Ab[s+i]); ab >= stand && ab <= stand+ausfallVoraus && (l.Ausgefallen || l.AbAus[i] || !l.Bedient[i]) {
			z[ort(p, p.HaltIdx[s+i])]++
		}
	}
}

// KachelAusfall ist ein Halt, an dem Abfahrten ausfallen.
type KachelAusfall struct {
	Name string  `json:"name"`
	Lon  float64 `json:"lon"`
	Lat  float64 `json:"lat"`
	N    int32   `json:"n"`   // ausgefallene Abfahrten in der nächsten Stunde
	Von  int32   `json:"von"` // so viele waren geplant
}

func (a *Auskunft) ausfaelle(x *fahrzeugStand, k uint64) []KachelAusfall {
	h := a.kartenHalteVon(x.p)
	je := map[int32]int32{}
	stationen := map[int32]bool{} // Punkte der Kachel mit Ausfällen
	for s, n := range x.ausfaelle {
		o := h.punktVon(s)
		if q := x.p.Halte[o]; kachelVon(ausfallKachel, q.Lat, q.Lon) == k {
			je[o] += n
			stationen[o] = true
		}
	}
	geplant := a.geplanteAbfahrten(x, h, stationen)
	aus := make([]KachelAusfall, 0, len(je))
	for s, n := range je {
		q := x.p.Halte[s]
		aus = append(aus, KachelAusfall{Name: h.namen.von(x.p, s), Lon: rund5(q.Lon), Lat: rund5(q.Lat), N: n, Von: max(n, geplant[s])})
	}
	slices.SortFunc(aus, func(a, b KachelAusfall) int {
		return cmp.Or(cmp.Compare(b.N, a.N), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Lon, b.Lon))
	})
	return aus
}

// geplanteAbfahrten zählt je Punkt die Abfahrten laut Fahrplan in dem Fenster, in dem zaehle die Ausfälle zählt. Ob 2 von 3
// oder 2 von 200 Abfahrten ausfallen, ist für die Karte der Unterschied. Der Stand selbst kennt nicht alle: Fahrten ohne
// Echtzeit, die erst später beginnen, rechnet er nicht.
func (a *Auskunft) geplanteAbfahrten(x *fahrzeugStand, h *kartenHalte, punkte map[int32]bool) map[int32]int32 {
	p := x.p
	aus := make(map[int32]int32, len(punkte))
	idx := p.index()
	if idx == nil || len(punkte) == 0 {
		return aus
	}
	// die Stationen, die zu einem dieser Punkte gehören
	var orte []int32
	for s := range punkte {
		orte = append(orte, s)
	}
	for s, o := range h.punkt {
		if punkte[o] {
			orte = append(orte, s)
		}
	}
	for _, tag := range a.kartenTage(p, time.Unix(x.stand, 0)) {
		if p.Gueltig(tag) != nil {
			continue
		}
		basis, aktiv := tag.Basis(p.Zone), p.aktivBits(tag)
		for _, b := range orte {
			for e := idx.ortStart[b]; e < idx.ortStart[b+1]; e++ {
				m, stelle := idx.ortMuster[e], int32(idx.ortStelle[e])
				if idx.kopf[m]+stelle == idx.kopfEnde[m]-1 {
					continue // am letzten Halt fährt nichts ab
				}
				for _, f := range idx.fahrtenAb(m, x.stand-basis-int64(idx.nach[m]), x.stand+ausfallVoraus-basis-int64(idx.vor[m])) {
					if ab := basis + int64(p.Ab[p.Start[f]+stelle]); ab >= x.stand && ab <= x.stand+ausfallVoraus && aktiv.hat(f) && !p.Fahrten[f].OhneSollzeiten {
						aus[h.punktVon(b)]++
					}
				}
			}
		}
	}
	return aus
}

// kachelAus liest z, x und y einer Kacheladresse; erlaubt sind nur die Zoomstufen stufen.
func kachelAus(r *http.Request, stufen ...int) (z, x, y int, err error) {
	z, e1 := strconv.Atoi(r.PathValue("z"))
	x, e2 := strconv.Atoi(r.PathValue("x"))
	y, e3 := strconv.Atoi(r.PathValue("y"))
	if e1 != nil || e2 != nil || e3 != nil || !slices.Contains(stufen, z) || x < 0 || y < 0 || x >= 1<<z || y >= 1<<z {
		return 0, 0, 0, EingabeFehler{fmt.Errorf("Die Kachel %s/%s/%s gibt es nicht. Zoomstufen: %v, siehe ebenen in /karte/konfig.", r.PathValue("z"), r.PathValue("x"), r.PathValue("y"), stufen)}
	}
	return z, x, y, nil
}

// ebenenKonfig nennt der Seite, welche Ebenen dieser Server hat und in welchen Kacheln sie kommen (in /karte/konfig).
func (a *Auskunft) ebenenKonfig() map[string]any {
	k := map[string]any{
		"halte":      haltStufen,
		"linie":      true,
		"ausfaelle":  map[string]int{"ab_zoom": haltStufen[0].AbZoom, "kachel_zoom": ausfallKachel},
		"warnungen":  true,
		"baustellen": map[string]int{"kachel_zoom": baustellenKachel},
	}
	maps.Copy(k, a.ebenen)
	return k
}

// MitEbenen nennt Ebenen, die andere Dienste liefern (Aufzüge, Leihfahrzeuge). Vor dem Start aufrufen.
func (a *Auskunft) MitEbenen(e map[string]any) { a.ebenen = e }

func (a *Auskunft) halteRouten(mux *frische.Mux) {
	mux.HandleFunc("GET /karte/halte/{z}/{x}/{y}", frische.Stunde, func(w http.ResponseWriter, r *http.Request) {
		var stufen []int
		for _, s := range haltStufen {
			stufen = append(stufen, s.KachelZoom)
		}
		z, kx, ky, err := kachelAus(r, stufen...)
		if err != nil {
			a.kartenFehler(w, err)
			return
		}
		a.mu.RLock()
		p := a.p
		a.mu.RUnlock()
		if p == nil {
			a.kartenFehler(w, ErrNichtBereit)
			return
		}
		schreibeKompakt(w, r, http.StatusOK, map[string]any{"halte": a.kartenHalteVon(p).kachel(slices.Index(stufen, z), kachelSchl(z, kx, ky))})
	})
	mux.HandleFunc("GET /karte/ausfaelle/{z}/{x}/{y}", frische.NachTag, func(w http.ResponseWriter, r *http.Request) {
		z, kx, ky, err := kachelAus(r, ausfallKachel)
		if err != nil {
			a.kartenFehler(w, err)
			return
		}
		t, err := a.kartenZeit(r.URL.Query().Get("zeit"))
		if err != nil {
			a.kartenFehler(w, err)
			return
		}
		if a.kenntFertiges(w, r) {
			return
		}
		ctx, s := a.mitHerkunft(r.Context())
		x, err := a.fahrzeugStand(ctx, t)
		if err != nil {
			a.kartenFehler(w, err)
			return
		}
		a.standKopf(w, x, s)
		// im Speicher der Fahrzeugkacheln, mit negativer Zoomstufe: Alle Besucher eines Stands teilen sich eine Rechnung
		sch := kachelSchluessel{x.p.kennung(), a.beiwerk.Load(), x.stand, x.nr, -z, kx, ky}
		b, ok := a.fahrzeuge.kacheln.Hole(sch)
		if !ok {
			if b, err = json.Marshal(map[string]any{"stand": x.stand, "bis": time.Unix(x.stand+ausfallVoraus, 0).In(a.zone).Format(time.RFC3339),
				"halte": a.ausfaelle(x, kachelSchl(z, kx, ky))}); err != nil {
				a.kartenFehler(w, err)
				return
			}
			a.legeFuer(x.p, func() { a.fahrzeuge.kacheln.Lege(sch, b, int64(len(b))) })
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Write(b)
	})
}
