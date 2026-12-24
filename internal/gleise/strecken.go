package gleise

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// Lizenz und Quellen der Streckendatei: OSM-Geometrie unter ODbL, Haltestellen-Kennungen von DELFI unter CC BY 4.0.
const (
	Lizenz      = "Open Database License (ODbL) 1.0, https://opendatacommons.org/licenses/odbl/1-0/"
	QuelleOSM   = "© OpenStreetMap-Mitwirkende, https://www.openstreetmap.org/copyright"
	QuelleDELFI = "Haltestellen-Kennungen: DELFI e.V., Deutschlandweite Sollfahrplandaten (GTFS), CC BY 4.0"
)

// Abschnitt ist ein Paar aufeinanderfolgender Halte (Stationen) mit den Koordinaten der Bahnsteige.
type Abschnitt struct {
	Von, Nach         string   // Kennung der Station (parent_station, sonst stop_id)
	VonP, NachP       Punkt    // Bahnsteig, an dem gefangen wird
	VonName, NachName string   // nur für den Bericht der Fehlschläge
	Typen             []uint16 // route_type der Fahrten, nur für den Bericht
}

// Fehlschlag ist ein Abschnitt ohne Strecke: Grund und Abstand der Bahnsteige zum nächsten Gleis
// (bis Regeln.Suche Meter, sonst -1).
type Fehlschlag struct {
	Abschnitt
	Grund               string // ohne_gleis, ohne_weg
	GleisVon, GleisNach float64
	Luftlinie           float64
}

// Strecke ist der Verlauf eines Abschnitts auf den Gleisen, je Stufe vereinfacht und als Polyline kodiert.
type Strecke struct {
	Von    string   `json:"von"`
	Nach   string   `json:"nach"`
	Meter  int      `json:"meter"`
	Stufen []string `json:"stufen"` // Polyline (Genauigkeit 1e-5) je Toleranz aus Datei.Toleranzen
	// Tempo in Fahrtrichtung von → nach: Meter und km/h im Wechsel, gleiche Geschwindigkeiten zusammengefasst, Stücke
	// unter 50 m im Nachbarn aufgegangen (siehe TempoVon)
	Tempo []int `json:"tempo,omitempty"`
}

// Datei ist die Streckendatei: eine abgeleitete Datenbank nach ODbL.
type Datei struct {
	Fassung    int       `json:"fassung"` // siehe Fassung; 0: Datei ohne Tempo
	Lizenz     string    `json:"lizenz"`
	Quellen    []string  `json:"quellen"`
	OSMStand   time.Time `json:"osm_stand"`
	OSMDateien int       `json:"osm_dateien"` // Zahl der gelesenen Auszüge
	Fahrplan   string    `json:"fahrplan"`    // Quelle und Version
	Erstellt   time.Time `json:"erstellt"`
	Toleranzen []float64 `json:"toleranzen_m"`
	Hinweis    string    `json:"hinweis"`
	Strecken   []Strecke `json:"strecken"`
	// Linien mit einem Typ für Schienenverkehr, deren Halte meist fern jedes passenden Gleises liegen
	// (Fehler im Fahrplan, etwa Busse als Straßenbahn); die Auskunft führt sie mit NeuerTyp
	LinienOhneGleis []LinieOhneGleis `json:"linien_ohne_gleis,omitempty"`
}

// LinieOhneGleis ist eine Linie, die nach ihren Halten nicht auf Gleisen fährt.
type LinieOhneGleis struct {
	RouteID   string `json:"route_id"`
	Name      string `json:"name"`
	Betreiber string `json:"betreiber"`
	Typ       uint16 `json:"route_type"`
	Halte     int    `json:"halte"`
	MitGleis  int    `json:"mit_gleis"`
	NeuerTyp  uint16 `json:"neuer_route_type"`
}

// HalteAnArt zählt die Halte mit einem Gleis der Art art im Umkreis abstand.
func (n *Netz) HalteAnArt(halte []Punkt, abstand float64, art string) (mit int) {
	return n.PruefeLinie(halte, abstand, []string{art})
}

// PruefeLinie zählt die Halte mit einem Gleis der Arten im Umkreis abstand.
func (n *Netz) PruefeLinie(halte []Punkt, abstand float64, arten []string) (mit int) {
	for _, h := range halte {
		if n.AbstandZuArt(h, abstand, arten) >= 0 {
			mit++
		}
	}
	return mit
}

// Regeln steuern das Anlegen der Abschnitte auf die Gleise.
type Regeln struct {
	Fang        float64   // Meter: Gleise in diesem Umkreis um den Bahnsteig kommen in Frage
	Kandidaten  int       // so viele nächste Gleise je Bahnsteig
	Umweg       float64   // Faktor: Weg auf dem Gleis höchstens so viel länger als die Luftlinie (plus Fang)
	FangGewicht float64   // Abstand Bahnsteig–Gleis zählt so viel mal wie Weg auf dem Gleis
	Toleranzen  []float64 // Meter je Stufe, fein zuerst
	Kerne       int
	Suche       float64     // Meter: so weit sucht der Bericht der Fehlschläge das nächste Gleis
	Kurven      KurvenRegel // engere Kurven begrenzen das Tempo (leer: keine)
}

// Bericht zählt das Ergebnis.
type Bericht struct {
	Abschnitte, Gelegt, OhneGleis, OhneWeg int
	// Gegenrichtung: Paare mit eigenem Verlauf je Richtung; Gleich: Rückrichtungen, die dem umgedrehten Verlauf der
	// Hinrichtung folgen und darum nicht gespeichert werden; Ohne Richtung: nur gegen eine Einbahnstraße gefunden
	Gegenrichtung, Gleich, OhneRichtung int
}

// Lege legt die Abschnitte auf die Gleise. alt (Schlüssel Von|Nach) übernimmt fertige Strecken unverändert,
// etwa aus der letzten Datei mit demselben OSM-Stand.
func (n *Netz) Lege(ab []Abschnitt, r Regeln, alt map[string]Strecke) ([]Strecke, Bericht, []Fehlschlag) {
	var b Bericht
	var fehl []Fehlschlag
	naechstes := func(p Punkt) float64 {
		if f := n.Fange(p, r.Suche, 1); len(f) > 0 {
			return f[0].Abstand
		}
		return -1
	}
	b.Abschnitte = len(ab)
	aus := make([]*Strecke, len(ab))
	var mu sync.Mutex
	arbeit := make(chan int)
	var wg sync.WaitGroup
	for range max(1, r.Kerne) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range arbeit {
				a := ab[i]
				if s, ok := alt[a.Von+"|"+a.Nach]; ok {
					aus[i] = &s
					continue
				}
				start, ziel := n.Fange(a.VonP, r.Fang, r.Kandidaten), n.Fange(a.NachP, r.Fang, r.Kandidaten)
				if len(start) == 0 || len(ziel) == 0 {
					f := Fehlschlag{Abschnitt: a, Grund: "ohne_gleis", GleisVon: naechstes(a.VonP), GleisNach: naechstes(a.NachP), Luftlinie: Meter(a.VonP, a.NachP)}
					mu.Lock()
					b.OhneGleis++
					fehl = append(fehl, f)
					mu.Unlock()
					continue
				}
				grenze := r.Umweg*Meter(a.VonP, a.NachP) + 2*r.Fang
				weg, laenge, laeufe, ok := n.weg(start, ziel, grenze, r.FangGewicht, true)
				if !ok { // Fehler im Netz (Einbahnstraße falsch erfasst): lieber gegen die Richtung als gar nicht
					if weg, laenge, laeufe, ok = n.weg(start, ziel, grenze, r.FangGewicht, false); ok {
						mu.Lock()
						b.OhneRichtung++
						mu.Unlock()
					}
				}
				if !ok {
					f := Fehlschlag{Abschnitt: a, Grund: "ohne_weg", GleisVon: start[0].Abstand, GleisNach: ziel[0].Abstand, Luftlinie: Meter(a.VonP, a.NachP)}
					mu.Lock()
					b.OhneWeg++
					fehl = append(fehl, f)
					mu.Unlock()
					continue
				}
				s := Strecke{Von: a.Von, Nach: a.Nach, Meter: int(laenge), Tempo: TempoListe(Ueberlagere(FasseLaeufe(laeufe, mindestLauf), r.Kurven.Kurven(weg)))}
				for _, t := range r.Toleranzen {
					s.Stufen = append(s.Stufen, Kodiere(Vereinfache(weg, t)))
				}
				aus[i] = &s
			}
		}()
	}
	for i := range ab {
		arbeit <- i
	}
	close(arbeit)
	wg.Wait()
	var liste []Strecke
	for _, s := range aus {
		if s != nil {
			liste = append(liste, *s)
		}
	}
	liste, b.Gegenrichtung, b.Gleich = nurAbweichendeRueckwege(liste)
	b.Gelegt = len(liste)
	return liste, b, fehl
}

// nurAbweichendeRueckwege behält von zwei Strecken desselben Paars in beiden Richtungen die Rückrichtung nur, wenn sie
// mehr als richtungAbweichung Meter vom umgedrehten Verlauf der Hinrichtung abweicht (Einbahnstraßen, getrennte
// Fahrbahnen, Halte auf verschiedenen Seiten). Sonst nimmt die Auskunft für sie die Hinrichtung umgedreht. Hinrichtung
// ist die mit der kleineren Kennung vorn. Liefert die Liste, die Zahl der behaltenen und der weggelassenen Rückwege.
func nurAbweichendeRueckwege(l []Strecke) ([]Strecke, int, int) {
	index := make(map[[2]string]int, len(l))
	for i, s := range l {
		index[[2]string{s.Von, s.Nach}] = i
	}
	weg := make([]bool, len(l))
	behalten, gleich := 0, 0
	for _, s := range l {
		if s.Von > s.Nach {
			continue
		}
		j, ok := index[[2]string{s.Nach, s.Von}]
		if !ok || len(s.Stufen) == 0 || len(l[j].Stufen) == 0 {
			continue
		}
		hin, err1 := Dekodiere(s.Stufen[0])
		rueck, err2 := Dekodiere(l[j].Stufen[0])
		if err1 == nil && err2 == nil {
			slices.Reverse(rueck)
			if !WeichtAb(hin, rueck, richtungAbweichung) {
				weg[j] = true
				gleich++
				continue
			}
		}
		behalten++
	}
	aus := l[:0]
	for i, s := range l {
		if !weg[i] {
			aus = append(aus, s)
		}
	}
	return aus, behalten, gleich
}

// Schreibe speichert die Datei gzip-gepackt; erst unter einem vorläufigen Namen, dann umbenannt.
func Schreibe(pfad string, d *Datei) error {
	if err := os.MkdirAll(filepath.Dir(pfad), 0o755); err != nil {
		return err
	}
	tmp := pfad + ".neu"
	f, err := os.Create(tmp)
	if err != nil {
		return fmt.Errorf("Die Streckendatei %s lässt sich nicht anlegen: %w", tmp, err)
	}
	z := gzip.NewWriter(f)
	if err := json.NewEncoder(z).Encode(d); err != nil {
		f.Close()
		return err
	}
	if err := z.Close(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, pfad)
}

// Lies lädt eine Streckendatei.
func Lies(r io.Reader) (*Datei, error) {
	z, err := gzip.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("Die Streckendatei ist nicht gzip-gepackt: %w", err)
	}
	defer z.Close()
	var d Datei
	if err := json.NewDecoder(z).Decode(&d); err != nil {
		return nil, fmt.Errorf("Die Streckendatei ist nicht lesbar: %w", err)
	}
	return &d, nil
}

// LiesDateiStrecken lädt die Streckendatei von pfad.
func LiesDateiStrecken(pfad string) (*Datei, error) {
	f, err := os.Open(pfad)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return Lies(f)
}

// LiesDateiKopf liest die Angaben vor den Strecken (Fassung, Fahrplan, Stand, Toleranzen), ohne die Strecken zu laden:
// die Straßendatei hat rund 770.000. Strecken und LinienOhneGleis bleiben leer.
func LiesDateiKopf(pfad string) (*Datei, error) {
	f, err := os.Open(pfad)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("Die Streckendatei ist nicht gzip-gepackt: %w", err)
	}
	defer z.Close()
	unlesbar := func(err error) error { return fmt.Errorf("Die Streckendatei ist nicht lesbar: %w", err) }
	dec := json.NewDecoder(z)
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, unlesbar(fmt.Errorf("kein JSON-Objekt (%v)", err))
	}
	felder := map[string]json.RawMessage{}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, unlesbar(err)
		}
		name, _ := t.(string)
		if name == "strecken" { // steht hinter allen Angaben des Kopfs
			break
		}
		var wert json.RawMessage
		if err := dec.Decode(&wert); err != nil {
			return nil, unlesbar(err)
		}
		felder[name] = wert
	}
	b, err := json.Marshal(felder)
	if err != nil {
		return nil, unlesbar(err)
	}
	var d Datei
	if err := json.Unmarshal(b, &d); err != nil {
		return nil, unlesbar(err)
	}
	return &d, nil
}

// Kodiere schreibt Punkte im Polyline-Format (Google, Genauigkeit 1e-5 Grad, etwa 1 m).
func Kodiere(p []Punkt) string {
	var b []byte
	var la, lo int64
	zahl := func(v int64) {
		u := uint64(v << 1)
		if v < 0 {
			u = ^u
		}
		for u >= 0x20 {
			b = append(b, byte((0x20|(u&0x1f))+63))
			u >>= 5
		}
		b = append(b, byte(u+63))
	}
	for _, x := range p {
		nla, nlo := runde5(x[0]), runde5(x[1])
		zahl(nla - la)
		zahl(nlo - lo)
		la, lo = nla, nlo
	}
	return string(b)
}

func runde5(v float64) int64 {
	if v < 0 {
		return int64(v*1e5 - 0.5)
	}
	return int64(v*1e5 + 0.5)
}

// Dekodiere liest das Polyline-Format.
func Dekodiere(s string) ([]Punkt, error) {
	var aus []Punkt
	var la, lo int64
	i := 0
	zahl := func() (int64, error) {
		var u uint64
		var shift uint
		for {
			if i >= len(s) {
				return 0, fmt.Errorf("Polyline endet mitten in einer Zahl")
			}
			c := uint64(s[i]) - 63
			i++
			u |= (c & 0x1f) << shift
			shift += 5
			if c < 0x20 {
				break
			}
		}
		v := int64(u >> 1)
		if u&1 != 0 {
			v = ^v
		}
		return v, nil
	}
	for i < len(s) {
		d1, err := zahl()
		if err != nil {
			return nil, err
		}
		d2, err := zahl()
		if err != nil {
			return nil, err
		}
		la, lo = la+d1, lo+d2
		aus = append(aus, Punkt{float64(la) / 1e5, float64(lo) / 1e5})
	}
	return aus, nil
}
