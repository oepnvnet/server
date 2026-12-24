// Package grenzen ordnet Koordinaten einer Fläche zu (Bundesländer, Kreise und Gemeinden aus GeoJSON, etwa BKG VG2500 und VG250).
package grenzen

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

type ring [][2]float64 // Länge, Breite

type flaeche struct {
	Flaeche
	polygone   [][]ring // je Polygon: Außenring, dann Löcher
	w, s, o, n float64  // Rahmen
}

// Flaeche ist eine benannte Fläche mit Schlüssel (etwa dem Gemeindeschlüssel) und weiteren Feldern.
type Flaeche struct {
	Name       string
	Schluessel string
	Zusatz     []string // Werte der Felder aus Felder.Zusatz, in derselben Reihenfolge
}

// Felder nennt, aus welchen Eigenschaften des GeoJSON Name, Schlüssel und Zusatz kommen; je Angabe gilt das erste vorhandene Feld.
type Felder struct {
	Name       []string
	Schluessel []string
	Zusatz     []string
}

// Grenzen hält Flächen mit Namen und ein Raster für die schnelle Suche.
type Grenzen struct {
	flaechen []flaeche
	zelle    float64              // Kantenlänge einer Rasterzelle in Grad
	raster   map[[2]int32][]int32 // Zelle → Flächen, deren Rahmen sie berühren
}

// zusatz entfernt Angaben in Klammern am Ende, etwa „Bayern (Bodensee)“ → „Bayern“.
var zusatz = regexp.MustCompile(`\s*\([^)]*\)\s*$`)

func text(p map[string]any, felder []string) string {
	for _, k := range felder {
		switch v := p[k].(type) {
		case string:
			if v != "" {
				return v
			}
		case float64:
			return fmt.Sprint(v)
		}
	}
	return ""
}

// Lies liest eine GeoJSON-FeatureCollection; der Name steht im ersten vorhandenen Feld aus namensfeld.
func Lies(r io.Reader, namensfeld []string) (*Grenzen, error) {
	return LiesMit(r, Felder{Name: namensfeld})
}

// LiesMit liest eine GeoJSON-FeatureCollection mit Name, Schlüssel und Zusatz aus den Feldern f.
func LiesMit(r io.Reader, f Felder) (*Grenzen, error) {
	var fc struct {
		Features []struct {
			Properties map[string]any `json:"properties"`
			Geometry   struct {
				Type        string          `json:"type"`
				Coordinates json.RawMessage `json:"coordinates"`
			} `json:"geometry"`
		} `json:"features"`
	}
	if err := json.NewDecoder(r).Decode(&fc); err != nil {
		return nil, fmt.Errorf("Die Grenzen sind kein lesbares GeoJSON: %w", err)
	}
	g := &Grenzen{}
	for _, ft := range fc.Features {
		fl := flaeche{Flaeche: Flaeche{Name: strings.TrimSpace(zusatz.ReplaceAllString(text(ft.Properties, f.Name), "")),
			Schluessel: text(ft.Properties, f.Schluessel)}, w: 1e9, s: 1e9, o: -1e9, n: -1e9}
		for _, z := range f.Zusatz {
			fl.Zusatz = append(fl.Zusatz, text(ft.Properties, []string{z}))
		}
		switch ft.Geometry.Type {
		case "Polygon":
			var p []ring
			if err := json.Unmarshal(ft.Geometry.Coordinates, &p); err != nil {
				return nil, fmt.Errorf("Fläche %q ist nicht lesbar: %w", fl.Name, err)
			}
			fl.polygone = [][]ring{p}
		case "MultiPolygon":
			if err := json.Unmarshal(ft.Geometry.Coordinates, &fl.polygone); err != nil {
				return nil, fmt.Errorf("Fläche %q ist nicht lesbar: %w", fl.Name, err)
			}
		default:
			continue
		}
		for _, p := range fl.polygone {
			if len(p) == 0 {
				continue
			}
			for _, pt := range p[0] {
				fl.w, fl.o = min(fl.w, pt[0]), max(fl.o, pt[0])
				fl.s, fl.n = min(fl.s, pt[1]), max(fl.n, pt[1])
			}
		}
		g.flaechen = append(g.flaechen, fl)
	}
	if len(g.flaechen) == 0 {
		return nil, fmt.Errorf("Die Grenzen enthalten keine Fläche. Die Adresse in den Einstellungen (editor.grenzen_url, editor.gemeinden_url, editor.kreise_url) prüfen.")
	}
	g.baueRaster()
	return g, nil
}

// baueRaster legt ein Raster mit der mittleren Größe der Flächen an: so prüft eine Suche nur wenige Flächen.
func (g *Grenzen) baueRaster() {
	groessen := make([]float64, 0, len(g.flaechen))
	for _, f := range g.flaechen {
		if f.o >= f.w {
			groessen = append(groessen, max(f.o-f.w, f.n-f.s))
		}
	}
	if len(groessen) == 0 {
		return
	}
	slices.Sort(groessen)
	g.zelle = max(groessen[len(groessen)/2], 1e-3)
	g.raster = map[[2]int32][]int32{}
	for i, f := range g.flaechen {
		if f.o < f.w {
			continue
		}
		for x := g.index(f.w); x <= g.index(f.o); x++ {
			for y := g.index(f.s); y <= g.index(f.n); y++ {
				g.raster[[2]int32{x, y}] = append(g.raster[[2]int32{x, y}], int32(i))
			}
		}
	}
}

func (g *Grenzen) index(v float64) int32 { return int32(math.Floor(v / g.zelle)) }

// Lade holt Landesgrenzen von url (Name aus GEN, gen, name oder NAME).
func Lade(ctx context.Context, url, nutzeragent string, zeitlimit time.Duration) (*Grenzen, error) {
	return LadeMit(ctx, url, nutzeragent, zeitlimit, Felder{Name: []string{"GEN", "gen", "name", "NAME"}}, "")
}

// LadeMit holt Grenzen von url, liest sie mit den Feldern f und legt sie gepackt in datei ab (leer: nirgends), für LiesDatei.
func LadeMit(ctx context.Context, url, nutzeragent string, zeitlimit time.Duration, f Felder, datei string) (*Grenzen, error) {
	ctx, stop := context.WithTimeout(ctx, zeitlimit)
	defer stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("Die Adresse %q der Grenzen ist ungültig: %w", url, err)
	}
	if nutzeragent != "" {
		req.Header.Set("User-Agent", nutzeragent)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Grenzen von %s nicht erreichbar: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Grenzen: %s antwortet mit Status %d", url, resp.StatusCode)
	}
	if datei == "" {
		return LiesMit(resp.Body, f)
	}
	roh, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("Grenzen von %s nicht vollständig geladen: %w", url, err)
	}
	g, err := LiesMit(bytes.NewReader(roh), f)
	if err != nil {
		return nil, err
	}
	if err := legeAb(datei, roh); err != nil {
		return g, fmt.Errorf("%w: %w", ErrNichtAbgelegt, err)
	}
	return g, nil
}

// ErrNichtAbgelegt: Die Grenzen sind geladen, ließen sich aber nicht ablegen.
var ErrNichtAbgelegt = errors.New("Grenzen nicht abgelegt")

func legeAb(datei string, roh []byte) error {
	if err := os.MkdirAll(filepath.Dir(datei), 0o755); err != nil {
		return err
	}
	d, err := os.Create(datei + ".neu")
	if err != nil {
		return err
	}
	w := gzip.NewWriter(d)
	_, err = w.Write(roh)
	err = errors.Join(err, w.Close(), d.Close())
	if err == nil {
		err = os.Rename(datei+".neu", datei)
	}
	if err != nil {
		os.Remove(datei + ".neu")
	}
	return err
}

// LiesDatei liest Grenzen, die LadeMit abgelegt hat.
func LiesDatei(datei string, f Felder) (*Grenzen, error) {
	d, err := os.Open(datei)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	r, err := gzip.NewReader(d)
	if err != nil {
		return nil, fmt.Errorf("Die Grenzen in %s sind nicht lesbar: %w", datei, err)
	}
	return LiesMit(r, f)
}

func innen(r ring, x, y float64) bool {
	drin := false
	for i, j := 0, len(r)-1; i < len(r); j, i = i, i+1 {
		xi, yi, xj, yj := r[i][0], r[i][1], r[j][0], r[j][1]
		if (yi > y) != (yj > y) && x < (xj-xi)*(y-yi)/(yj-yi)+xi {
			drin = !drin
		}
	}
	return drin
}

func (f *flaeche) enthaelt(lat, lon float64) bool {
	if lon < f.w || lon > f.o || lat < f.s || lat > f.n {
		return false
	}
	for _, p := range f.polygone {
		if len(p) == 0 || !innen(p[0], lon, lat) {
			continue
		}
		loch := false
		for _, l := range p[1:] {
			if innen(l, lon, lat) {
				loch = true
				break
			}
		}
		if !loch {
			return true
		}
	}
	return false
}

// Finde liefert die Fläche, in der der Punkt liegt, sonst nil.
func (g *Grenzen) Finde(lat, lon float64) *Flaeche {
	if g == nil || g.raster == nil {
		return nil
	}
	for _, i := range g.raster[[2]int32{g.index(lon), g.index(lat)}] {
		if f := &g.flaechen[i]; f.enthaelt(lat, lon) {
			return &f.Flaeche
		}
	}
	return nil
}

// Land liefert den Namen der Fläche, in der der Punkt liegt, sonst "".
func (g *Grenzen) Land(lat, lon float64) string {
	if f := g.Finde(lat, lon); f != nil {
		return f.Name
	}
	return ""
}

// Alle liefert jede Fläche einmal, in der Reihenfolge der Datei.
func (g *Grenzen) Alle() []Flaeche {
	if g == nil {
		return nil
	}
	aus := make([]Flaeche, len(g.flaechen))
	for i, f := range g.flaechen {
		aus[i] = f.Flaeche
	}
	return aus
}
