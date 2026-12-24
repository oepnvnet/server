package rekonstruktion

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Ort ist Start oder Ziel einer Reise.
type Ort struct {
	Eingabe  string  `json:"eingabe"`
	Name     string  `json:"name"`
	Lat      float64 `json:"lat"`
	Lon      float64 `json:"lon"`
	Halt     int32   `json:"-"`                  // Halt aus halt:<stop_id>, sonst -1
	Herkunft string  `json:"herkunft"`           // halt, haltestelle, koordinate oder photon
	Gemeinde string  `json:"gemeinde,omitempty"` // Gemeinde der Stelle, sobald die Grenzen geladen sind
	// Auch nennt Bahnhöfe anderer Städte, die die Eingabe ebenso meinen kann (nur bei Namen, die mehrere Städte tragen)
	Auch []OrtWahl `json:"auch,omitempty"`
}

// OrtWahl ist eine andere Deutung einer mehrdeutigen Eingabe; Eingabe führt eindeutig dorthin.
type OrtWahl struct {
	Eingabe  string `json:"eingabe"` // halt:<stop_id>
	Name     string `json:"name"`
	Gemeinde string `json:"gemeinde"`
}

// geoStoerung: Die Adresssuche ist gestört. Besucher lesen einen einfachen Satz, die Ursache kommt ins Log.
type geoStoerung struct{ ursache error }

func (geoStoerung) Error() string {
	return "Die Suche nach Adressen antwortet gerade nicht. Wähl einen Halt oder versuch es gleich noch einmal."
}
func (g geoStoerung) Unwrap() error { return g.ursache }

// Geo löst Orte auf: halt:<stop_id>, Koordinate lat,lon oder Adresse über Photon.
type Geo struct {
	URL         string
	Parameter   string
	Nutzeragent string
	Laender     []string // Namen ohne Hausnummer oder Komma nur in diesen Ländern (auskunft.photon_laender); leer: überall
	Client      *http.Client
}

func NeueGeo(photonURL, parameter, nutzeragent string, zeitlimit time.Duration) *Geo {
	return &Geo{URL: photonURL, Parameter: parameter, Nutzeragent: nutzeragent, Client: &http.Client{Timeout: zeitlimit}}
}

var koordinate = regexp.MustCompile(`^\s*(-?\d{1,3}(?:\.\d+)?)\s*,\s*(-?\d{1,3}(?:\.\d+)?)\s*$`)

var adressMerkmal = regexp.MustCompile(`[0-9,]`)

// Finde löst einen Ort auf. Namen ohne Ziffern und Komma sucht zuerst unter den Haltestellen
// (suche), Adressen über Photon. Mit Ziffer oder Komma gilt ein Halt nur, wenn er genau so heißt („Düren, Bf“). Fehler nennen die Ursache und was zu tun ist.
func (g *Geo) Finde(ctx context.Context, text string, p *Fahrplan, suche func(string) (int32, bool)) (Ort, error) {
	text = strings.TrimSpace(text)
	o := Ort{Eingabe: text, Halt: -1}
	if text == "" {
		return o, fmt.Errorf("Ort fehlt. Gib einen Halt oder eine Adresse an.")
	}
	if id, ok := strings.CutPrefix(text, "halt:"); ok {
		h, gefunden := p.HaltNach[id]
		if !gefunden {
			return o, fmt.Errorf("Den Halt „%s“ kennen wir nicht. Such ihn mit seinem Namen.", id)
		}
		o.Halt, o.Name, o.Lat, o.Lon, o.Herkunft = h, p.Halte[h].Name, p.Halte[h].Lat, p.Halte[h].Lon, "halt"
		return o, nil
	}
	if m := koordinate.FindStringSubmatch(text); m != nil {
		lat, _ := strconv.ParseFloat(m[1], 64)
		lon, _ := strconv.ParseFloat(m[2], 64)
		if lat < -90 || lat > 90 || lon < -180 || lon > 180 {
			return o, fmt.Errorf("Koordinate %q liegt außerhalb der Erde. Form: Breite,Länge, etwa 51.3184,9.4891.", text)
		}
		o.Name, o.Lat, o.Lon, o.Herkunft = text, lat, lon, "koordinate"
		return o, nil
	}
	if suche != nil {
		if h, ok := suche(text); ok && (!adressMerkmal.MatchString(text) || slices.Equal(woerter(p.Halte[h].Name), woerter(text))) {
			o.Halt, o.Name, o.Lat, o.Lon, o.Herkunft = h, p.Halte[h].Name, p.Halte[h].Lat, p.Halte[h].Lon, "haltestelle"
			return o, nil
		}
	}
	return g.photon(ctx, o)
}

type photonAntwort struct {
	Features []struct {
		Geometry struct {
			Coordinates []float64 `json:"coordinates"`
		} `json:"geometry"`
		Properties map[string]any `json:"properties"`
	} `json:"features"`
}

func (g *Geo) photon(ctx context.Context, o Ort) (Ort, error) {
	q, _ := url.ParseQuery(g.Parameter)
	q.Set("q", o.Eingabe)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.URL+"?"+q.Encode(), nil)
	if err != nil {
		return o, geoStoerung{fmt.Errorf("Anfrage lässt sich nicht bauen, auskunft.photon_url prüfen: %w", err)}
	}
	req.Header.Set("User-Agent", g.Nutzeragent)
	resp, err := g.Client.Do(req)
	if err != nil {
		return o, geoStoerung{fmt.Errorf("%s ist nicht erreichbar: %w", g.URL, err)}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return o, geoStoerung{fmt.Errorf("%s antwortet mit Status %d", g.URL, resp.StatusCode)}
	}
	var a photonAntwort
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&a); err != nil {
		return o, geoStoerung{fmt.Errorf("Antwort von %s nicht lesbar: %w", g.URL, err)}
	}
	if len(a.Features) == 0 || len(a.Features[0].Geometry.Coordinates) < 2 {
		return o, unbekannterOrt(o.Eingabe)
	}
	f := a.Features[0]
	if !adressMerkmal.MatchString(o.Eingabe) && !g.meintDenOrt(o.Eingabe, f.Properties) {
		return o, unbekannterOrt(o.Eingabe)
	}
	o.Lon, o.Lat, o.Herkunft = f.Geometry.Coordinates[0], f.Geometry.Coordinates[1], "photon"
	o.Name = photonName(f.Properties)
	return o, nil
}

func unbekannterOrt(text string) error {
	return fmt.Errorf("„%s“ kennen wir nicht. Schreib es anders oder gib eine Adresse mit Straße und Ort an.", text)
}

// keinOrt sind Arten von Treffern, die niemand mit einem bloßen Namen meint: Läden, Büros, Handwerker. „xyz“ war so ein
// Friseur in Belgien, und die Reise dorthin rechnete eine halbe Minute.
var keinOrt = map[string]bool{"shop": true, "office": true, "craft": true}

// meintDenOrt prüft einen Treffer zu einem Namen, der kein Halt ist: Land, Art und jedes Wort der Eingabe im Treffer. Was
// die Antwort nicht nennt, zählt nicht dagegen.
func (g *Geo) meintDenOrt(text string, p map[string]any) bool {
	land, _ := p["countrycode"].(string)
	art, _ := p["osm_key"].(string)
	if keinOrt[art] || land != "" && len(g.Laender) > 0 && !slices.Contains(g.Laender, land) {
		return false
	}
	var name []string
	for _, k := range []string{"name", "street", "locality", "district", "city", "county", "state"} {
		if v, ok := p[k].(string); ok {
			name = append(name, woerter(v)...)
		}
	}
	for _, w := range woerter(text) {
		if !bahnhofsWoerter[w] && wortTreffer(name, w, 1, 1) == 0 {
			return false
		}
	}
	return true
}

// photonName setzt einen lesbaren Namen zusammen: Name, Straße Hausnummer, PLZ Ort.
func photonName(p map[string]any) string {
	s := func(k string) string { v, _ := p[k].(string); return v }
	var teile []string
	if n := s("name"); n != "" {
		teile = append(teile, n)
	}
	if st := strings.TrimSpace(s("street") + " " + s("housenumber")); st != "" {
		teile = append(teile, st)
	}
	if ort := strings.TrimSpace(s("postcode") + " " + s("city")); ort != "" {
		teile = append(teile, ort)
	}
	return strings.Join(teile, ", ")
}
