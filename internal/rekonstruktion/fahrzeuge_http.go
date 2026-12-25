package rekonstruktion

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/frische"
	"github.com/oepnvnet/server/internal/gleise"
)

// Antworten der Fahrzeugkarte. Zeiten als Unix-Sekunden: die Seite rechnet mit ihnen die Lage zwischen zwei Ständen.

type fzHaltAus struct {
	Name string  `json:"name"`
	Lon  float64 `json:"lon"`
	Lat  float64 `json:"lat"`
}

type fzWegAus struct {
	Punkte string `json:"punkte"` // Polyline (Google, Genauigkeit 1e-5, Breite zuerst), in Fahrtrichtung
	Art    string `json:"art"`    // gleis, strasse, luftlinie, gemischt
	// Tempo in Fahrtrichtung: Meter und km/h im Wechsel; fehlt, wenn ein Stück keines hat (Luftlinie, alte Datei)
	Tempo []int `json:"tempo,omitempty"`
}

type fzBeinAus struct {
	Von    string `json:"von"`
	Nach   string `json:"nach"`
	AbSoll int64  `json:"ab_soll"`
	Ab     int64  `json:"ab"`
	AnSoll int64  `json:"an_soll"`
	An     int64  `json:"an"`
	Weg    string `json:"weg"`
	// Steht: von … bis stand das Fahrzeug vermutlich, davor und danach fährt es gleichmäßig; fehlt meistens
	Steht []int64 `json:"steht,omitempty"`
}

type fzAus struct {
	ID          string      `json:"id"`
	Linie       string      `json:"linie"`
	Nummer      string      `json:"nummer,omitempty"`
	Zug         string      `json:"zug,omitempty"` // nur, wenn er anders heißt als die Linie: „ICE 556“
	Art         string      `json:"art"`
	Klasse      string      `json:"klasse"`
	Ziel        string      `json:"ziel"`
	Betreiber   string      `json:"betreiber"`
	LinieSeite  string      `json:"linie_seite"` // Name für /linie/<Name>
	Echtzeit    bool        `json:"echtzeit"`
	Verspaetung *int32      `json:"verspaetung"`
	Lon         float64     `json:"lon"`
	Lat         float64     `json:"lat"`
	Ende        bool        `json:"ende"`
	Beine       []fzBeinAus `json:"beine"`
}

type fzZelleAus struct {
	Lon     float64          `json:"lon"`
	Lat     float64          `json:"lat"`
	N       int32            `json:"n"`
	Klassen map[string]int32 `json:"klassen"`
}

type fzKachelAus struct {
	Stand     int64                `json:"stand"`
	Naechster int64                `json:"naechster"`
	Takt      int64                `json:"takt_s"`
	Kachel    [3]int               `json:"kachel"`
	Fahrzeuge []fzAus              `json:"fahrzeuge"`
	Zellen    []fzZelleAus         `json:"zellen"`
	Halte     map[string]fzHaltAus `json:"halte"`
	Wege      map[string]fzWegAus  `json:"wege"`
}

func rund5(v float64) float64 { return math.Round(v*1e5) / 1e5 }

// art liefert die Gattung einer Linie (ICE, RE, S-Bahn, Bus …) nach auskunft.gattungen.
func (a *Auskunft) art(l Linie) string {
	g, _ := a.gattungen.Bestimme(l.Name, int(l.Typ))
	return g
}

// fahrzeugAus schreibt ein Fahrzeug eines Stands mit seinen Abschnitten; halte und wege sammeln, was es nennt.
func (a *Auskunft) fahrzeugAus(x *fahrzeugStand, f *fahrzeug, stufe int, halte map[string]fzHaltAus, wege map[string]fzWegAus) fzAus {
	p := x.p
	ft := p.Fahrten[f.fahrt]
	l := p.Linien[ft.Linie]
	aus := fzAus{ID: p.fahrzeugID(f.tag, f.fahrt), Linie: l.Name, Nummer: ZugNummer(ft.Nummer), Art: a.art(l), Klasse: einstellungen.FahrzeugKlassen[f.klasse],
		Ziel: ft.Ziel, Betreiber: betreiberAnzeige(l.Betreiber), LinieSeite: linieSeite(l), Echtzeit: f.echtzeit, Lon: rund5(f.lon), Lat: rund5(f.lat), Ende: f.ende, Beine: make([]fzBeinAus, 0, len(f.beine))}
	if z := a.zugname(p, f.fahrt); z != l.Name {
		aus.Zug = z
	}
	if f.echtzeit {
		v := f.verspaetung
		aus.Verspaetung = &v
	}
	s := p.Start[f.fahrt]
	for _, b := range f.beine {
		von, nach := ort(p, p.HaltIdx[s+b.von]), ort(p, p.HaltIdx[s+b.nach])
		for _, h := range []int32{von, nach} {
			hh := p.Halte[h]
			if _, ok := halte[hh.ID]; !ok {
				halte[hh.ID] = fzHaltAus{hh.Name, rund5(hh.Lon), rund5(hh.Lat)}
			}
		}
		v, art, name := x.verlaufPunkte(f, b, stufe)
		if _, ok := wege[name]; !ok {
			wege[name] = fzWegAus{gleise.Kodiere(v), art, x.wege.tempo(kette(p, f.fahrt, b.von, b.nach), einstellungen.FahrzeugKlassen[f.klasse])}
		}
		bein := fzBeinAus{Von: p.Halte[von].ID, Nach: p.Halte[nach].ID, AbSoll: b.abSoll, Ab: b.ab, AnSoll: b.anSoll, An: b.an, Weg: name}
		if b.faehrt > b.steht {
			bein.Steht = []int64{b.steht, b.faehrt}
		}
		aus.Beine = append(aus.Beine, bein)
	}
	return aus
}

// kachel schreibt die Kachel z/x/y eines Stands als JSON (zwischengespeichert je Stand).
func (a *Auskunft) kachel(x *fahrzeugStand, z, kx, ky int) ([]byte, error) {
	i := -1
	for j, s := range x.stufen {
		if s.KachelZoom == z {
			i = j
		}
	}
	if i < 0 {
		var erlaubt []string
		for _, s := range x.stufen {
			erlaubt = append(erlaubt, strconv.Itoa(s.KachelZoom))
		}
		return nil, EingabeFehler{fmt.Errorf("Kacheln der Fahrzeugkarte gibt es in den Zoomstufen %v (karte_fahrzeuge_stufen in /karte/konfig), nicht in %d.", erlaubt, z)}
	}
	if kx < 0 || ky < 0 || kx >= 1<<z || ky >= 1<<z {
		return nil, EingabeFehler{fmt.Errorf("Kachel %d/%d/%d gibt es nicht: x und y liegen in Zoomstufe %d zwischen 0 und %d.", z, kx, ky, z, 1<<z-1)}
	}
	sch := kachelSchluessel{x.p.kennung(), x.stand, z, kx, ky}
	if b, ok := a.fahrzeuge.kacheln.Hole(sch); ok {
		return b, nil
	}
	st := x.stufen[i]
	k := kachelSchl(z, kx, ky)
	aus := fzKachelAus{Stand: x.stand, Naechster: x.stand + x.takt, Takt: x.takt, Kachel: [3]int{z, kx, ky},
		Fahrzeuge: []fzAus{}, Zellen: []fzZelleAus{}, Halte: map[string]fzHaltAus{}, Wege: map[string]fzWegAus{}}
	for _, n := range st.kacheln[k] {
		aus.Fahrzeuge = append(aus.Fahrzeuge, a.fahrzeugAus(x, &x.fz[n], i, aus.Halte, aus.Wege))
	}
	zellen := st.zellen[k]
	schl := make([]uint64, 0, len(zellen))
	for s := range zellen {
		schl = append(schl, s)
	}
	slices.Sort(schl)
	for _, s := range schl {
		c := zellen[s]
		je := map[string]int32{}
		for ki, n := range c.je {
			if n > 0 {
				je[einstellungen.FahrzeugKlassen[ki]] = n
			}
		}
		aus.Zellen = append(aus.Zellen, fzZelleAus{Lon: rund5(c.sLon / float64(c.n)), Lat: rund5(c.sLat / float64(c.n)), N: c.n, Klassen: je})
	}
	b, err := json.Marshal(aus)
	if err != nil {
		return nil, err
	}
	b = append(b, '\n')
	a.legeAus(x.p, x.aus, func() { a.fahrzeuge.kacheln.Lege(sch, b, int64(len(b))) })
	return b, nil
}

// fahrzeugZeit liest zeit= (leer: jetzt) und meldet, ob der Stand nur abgeschlossene Tage betrifft.
func (a *Auskunft) fahrzeugZeit(r *http.Request) (time.Time, bool, error) {
	t, err := a.kartenZeit(r.URL.Query().Get("zeit"))
	if err != nil {
		return t, false, err
	}
	return t, r.URL.Query().Get("zeit") != "" && a.LageAbgeschlossen(t), nil
}

// kopfFuerStand setzt die Köpfe für eine Antwort zu einem Stand: abgeschlossene Tage wie immer, sonst gilt sie bis
// zum nächsten Stand. Liefert true, wenn der Browser oder Proxy den Stand schon hat (304 geschrieben).
func (a *Auskunft) kopfFuerStand(w http.ResponseWriter, r *http.Request, x *fahrzeugStand, abgeschlossen bool) bool {
	switch {
	case abgeschlossen:
		frische.Tag(w, true)
	case x.stand+x.takt > a.jetzt().Unix(): // laufender oder nächster Stand: gilt genau bis zum folgenden
		frische.Bis(w, time.Unix(x.stand+x.takt, 0), a.jetzt())
	}
	return frische.Vorab(w, r, x.p.Quelle+" "+x.p.Version+" "+strconv.FormatInt(x.stand, 10))
}

func (a *Auskunft) fahrzeugRouten(mux *frische.Mux) {
	mux.HandleFunc("GET /karte/fahrzeuge/{z}/{x}/{y}", frische.NachTag, func(w http.ResponseWriter, r *http.Request) {
		z, err1 := strconv.Atoi(r.PathValue("z"))
		kx, err2 := strconv.Atoi(r.PathValue("x"))
		ky, err3 := strconv.Atoi(r.PathValue("y"))
		if err1 != nil || err2 != nil || err3 != nil {
			a.kartenFehler(w, EingabeFehler{fmt.Errorf("Kachel %q/%q/%q: z, x und y als ganze Zahlen angeben, etwa /karte/fahrzeuge/10/541/331.", r.PathValue("z"), r.PathValue("x"), r.PathValue("y"))})
			return
		}
		t, abgeschlossen, err := a.fahrzeugZeit(r)
		if err != nil {
			a.kartenFehler(w, err)
			return
		}
		x, err := a.fahrzeugStand(r.Context(), t)
		if err != nil {
			a.kartenFehler(w, err)
			return
		}
		if a.kopfFuerStand(w, r, x, abgeschlossen) {
			return
		}
		b, err := a.kachel(x, z, kx, ky)
		if err != nil {
			a.kartenFehler(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Write(b)
	})
	mux.HandleFunc("GET /karte/suche", frische.Laufend, func(w http.ResponseWriter, r *http.Request) {
		t, err := a.Kartensuche(r.Context(), r.URL.Query().Get("text"))
		if err != nil {
			a.kartenFehler(w, err)
			return
		}
		schreibeKompakt(w, r, http.StatusOK, t)
	})
	mux.HandleFunc("GET /karte/fahrzeug", frische.NachTag, func(w http.ResponseWriter, r *http.Request) {
		t, abgeschlossen, err := a.fahrzeugZeit(r)
		if err != nil {
			a.kartenFehler(w, err)
			return
		}
		zoom, _ := strconv.ParseFloat(r.URL.Query().Get("zoom"), 64)
		x, err := a.fahrzeugStand(r.Context(), t)
		if err != nil {
			a.kartenFehler(w, err)
			return
		}
		if a.kopfFuerStand(w, r, x, abgeschlossen) {
			return
		}
		d, err := a.FahrzeugDetail(r.Context(), x, r.URL.Query().Get("id"), zoom)
		if err != nil {
			if err == errFahrzeugUnbekannt {
				schreibeJSON(w, http.StatusNotFound, fehlerAntwort{"Diese Fahrt gibt es im Fahrplan nicht oder nicht an diesem Tag. Die Karte neu laden; die Kennung kommt aus /karte/fahrzeuge.", "nicht_gefunden"})
				return
			}
			a.kartenFehler(w, err)
			return
		}
		schreibeKompakt(w, r, http.StatusOK, d)
	})
}

var errFahrzeugUnbekannt = fmt.Errorf("Fahrzeug unbekannt")

// FahrzeugHalt ist ein Halt der Fahrt eines Fahrzeugs; an und ab erwartet (ohne Echtzeit geplant), nil wenn er entfällt.
type FahrzeugHalt struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Lon    float64 `json:"lon"`
	Lat    float64 `json:"lat"`
	AnSoll int64   `json:"an_soll"`
	An     *int64  `json:"an"`
	AbSoll int64   `json:"ab_soll"`
	Ab     *int64  `json:"ab"`
	Status string  `json:"status"` // planmäßig, entfällt
}

// FahrzeugDetail ist eine Fahrt mit allen Halten und ihrem Verlauf.
type FahrzeugDetail struct {
	ID          string         `json:"id"`
	Stand       int64          `json:"stand"`
	Naechster   int64          `json:"naechster"`
	Linie       string         `json:"linie"`
	Nummer      string         `json:"nummer,omitempty"`
	Zug         string         `json:"zug"` // wie auf der Anzeige: „ICE 556“, im Nahverkehr die Linie
	Art         string         `json:"art"`
	Klasse      string         `json:"klasse"`
	Ziel        string         `json:"ziel"`
	ZielName    string         `json:"ziel_name"` // letzter Halt, ausgeschrieben
	Betreiber   string         `json:"betreiber"`
	LinieSeite  string         `json:"linie_seite"` // Name für /linie/<Name>
	Echtzeit    bool           `json:"echtzeit"`
	Ausgefallen bool           `json:"ausgefallen"`
	Verspaetung *int32         `json:"verspaetung"`
	Halte       []FahrzeugHalt `json:"halte"`
	Wege        []fzWegAus     `json:"wege"` // wege[i] führt von halte[i] zu halte[i+1]
}

// stufeZumZoom liefert die Stufe der Fahrzeugkarte zur Zoomstufe der Karte.
func stufeZumZoom(stufen []fzStufe, zoom float64) int {
	i := 0
	for j, s := range stufen {
		if zoom >= float64(s.AbZoom) {
			i = j
		}
	}
	return i
}

// FahrzeugDetail beschreibt die Fahrt mit der Kennung id zum Stand x.
func (a *Auskunft) FahrzeugDetail(ctx context.Context, x *fahrzeugStand, id string, zoom float64) (*FahrzeugDetail, error) {
	p := x.p
	tag, f, ok := p.fahrtAusID(id)
	// nur Fahrten der Tage, die der Stand berührt: eine Kennung von irgendwann lädt sonst einen ganzen Tag nach
	if !ok || !slices.Contains(a.kartenTage(p, time.Unix(x.stand, 0)), tag) {
		return nil, errFahrzeugUnbekannt
	}
	z, err := a.tag(ctx, p, tag)
	if err != nil {
		return nil, err
	}
	basis := tag.Basis(p.Zone)
	var l Lage
	z.Lage(p, f, basis, Ist, &l)
	ft := p.Fahrten[f]
	li := p.Linien[ft.Linie]
	klasse := Verkehrsklasse(li.Typ)
	d := &FahrzeugDetail{ID: id, Stand: x.stand, Naechster: x.stand + x.takt, Linie: li.Name, Nummer: ZugNummer(ft.Nummer), Art: a.art(li), Klasse: klasse,
		Ziel: ft.Ziel, Betreiber: betreiberAnzeige(li.Betreiber), LinieSeite: linieSeite(li), Echtzeit: l.Echtzeit, Ausgefallen: l.Ausgefallen, Halte: []FahrzeugHalt{}, Wege: []fzWegAus{}}
	s, e := p.Positionen(f)
	d.Zug, d.ZielName = a.zugname(p, f), a.zielName(p, p.HaltIdx[e-1])
	for i := range e - s {
		h := ort(p, p.HaltIdx[s+i])
		hh := p.Halte[h]
		fh := FahrzeugHalt{ID: hh.ID, Name: hh.Name, Lon: rund5(hh.Lon), Lat: rund5(hh.Lat), AnSoll: basis + int64(p.An[s+i]), AbSoll: basis + int64(p.Ab[s+i]), Status: "planmäßig"}
		if l.Bedient[i] {
			an, ab := l.An[i], l.Ab[i]
			fh.An, fh.Ab = &an, &ab
		} else {
			fh.Status = "entfällt"
		}
		d.Halte = append(d.Halte, fh)
	}
	stufe := gleiseStufe(stufeZumZoom(x.stufen, zoom), len(x.stufen))
	for i := int32(1); i < e-s; i++ {
		k := kette(p, f, i-1, i)
		v, art := x.wege.verlauf(p, k, klasse, stufe)
		d.Wege = append(d.Wege, fzWegAus{gleise.Kodiere(v), art, x.wege.tempo(k, klasse)})
	}
	if fz, ok := baueFahrzeug(p, x.wege, f, basis, &l, x.stand, x.takt, klassenIndex(klasse), nil, int64(a.e.KarteStehtAb.D().Seconds()), meldungen(&l)); ok && fz.echtzeit {
		v := fz.verspaetung
		d.Verspaetung = &v
	} else if l.Echtzeit && !l.Ausgefallen { // noch nicht los oder schon da: Verspätung am letzten bedienten Halt davor
		for i := len(l.Bedient) - 1; i >= 0; i-- {
			if l.Bedient[i] && l.An[i] <= x.stand {
				v := int32(l.An[i] - (basis + int64(p.An[s+int32(i)])))
				d.Verspaetung = &v
				break
			}
		}
	}
	return d, nil
}

// fahrzeugKonfig nennt der Seite Takt und Stufen der Fahrzeugkarte (in /karte/konfig).
func (a *Auskunft) fahrzeugKonfig() map[string]any {
	stufen, err := a.fahrzeugStufen()
	if err != nil {
		return nil
	}
	return map[string]any{"takt_s": a.fahrzeugTakt(), "stufen": stufen}
}
