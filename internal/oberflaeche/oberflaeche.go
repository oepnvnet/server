// Package oberflaeche liefert die Oberfläche aus: die gebauten Dateien von github.com/oepnvnet/frontend aus einem Ordner
// auf der Platte (auskunft.oberflaeche_ordner). Die Seiten (Seiten) bekommen index.html
// mit gesetzten Platzhaltern, /assets/ und die Dateien der obersten Ebene kommen unverändert. Die Schnittstellen stehen
// in den Paketen abfrage und rekonstruktion.
package oberflaeche

import (
	"encoding/json"
	"fmt"
	"html"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/frische"
)

// OhneNamen sind die Adressen der Seiten, die für sich stehen; auch die Sitemap nennt sie (/zusammenhaenge erst mit einer Aussage). Eine neue Seite der Oberfläche
// kommt hierher und in seitenPfad (adresse.go), Titel und Beschreibung in meta.go.
var OhneNamen = []string{"/", "/verbindung", "/zahlen", "/zusammenhaenge", "/karte", "/lage", "/aufzuege", "/erkunden", "/abfrage", "/api"}

// Seiten sind die Routen der Oberfläche; jede bekommt index.html, die Oberfläche liest die Adresse selbst.
var Seiten = func() []string {
	r := []string{"GET /{$}", "GET /ort/{name}", "GET /zug/{name}", "GET /linie/{name}"}
	for _, p := range OhneNamen[1:] {
		r = append(r, "GET "+p)
	}
	return r
}()

// IstSeite meldet, ob pfad eine der Seiten ist (für die Zählung der Aufrufe).
func IstSeite(pfad string) bool {
	if slices.Contains(OhneNamen, pfad) {
		return true
	}
	for _, vorn := range []string{"/ort/", "/zug/", "/linie/"} {
		if name, ok := strings.CutPrefix(pfad, vorn); ok {
			return name != "" && !strings.Contains(name, "/")
		}
	}
	return false
}

// Oberflaeche liest index.html und die Dateien bei jeder Anfrage aus dem Ordner. index.html wird nur neu gelesen und
// gefüllt, wenn sich die Datei geändert hat; ein neu entpackter Stand gilt so ohne Neustart.
type Oberflaeche struct {
	ordner string
	e      einstellungen.Editor

	mu    sync.Mutex
	stand os.FileInfo // index.html, aus der seite entstand
	seite []byte      // mit den festen Platzhaltern; Titel, Beschreibung, Kanon und Bild setzt jede Anfrage (meta.go)

	kenntnis Kenntnis
	ortSatz  OrtSatz
}

// Neu liefert die Oberfläche aus ordner. Name, Titel, Beschreibung, Adresse und Quellcode in index.html kommen aus
// editor.ansicht_name, editor.seo_* und editor.quellcode_url.
func Neu(ordner string, e einstellungen.Editor) *Oberflaeche {
	return &Oberflaeche{ordner: ordner, e: e}
}

// Pruefe meldet, wenn index.html im Ordner fehlt. Der Text ist derselbe wie in der Antwort 503 der Seiten.
func (o *Oberflaeche) Pruefe() error {
	_, err := o.lies()
	return err
}

// Routen setzt die Seiten, /assets/ und die Dateien der obersten Ebene. nichtGefunden antwortet, wenn es eine Datei
// nicht gibt.
func (o *Oberflaeche) Routen(mux *frische.Mux, nichtGefunden http.Handler) {
	for _, s := range Seiten {
		mux.HandleFunc(s, frische.Seite, o.seiteHTTP)
	}
	// Namen unter /assets/ tragen einen Hash ihres Inhalts und ändern sich mit ihm
	mux.Handle("GET /assets/", frische.Datei, o.dateien(nichtGefunden))
	mux.Handle("GET /{datei}", frische.Seite, o.dateien(nichtGefunden))
}

func (o *Oberflaeche) seiteHTTP(w http.ResponseWriter, r *http.Request) {
	seite, err := o.lies()
	if err != nil {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		fmt.Fprintln(w, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(mitMeta(seite, o.meta(r)))
}

// lies liefert die gefüllte index.html. Je Anfrage kostet das ein stat; gelesen wird nur nach einer Änderung (andere
// Datei, Größe oder Zeit).
func (o *Oberflaeche) lies() ([]byte, error) {
	pfad := filepath.Join(o.ordner, "index.html")
	info, err := os.Stat(pfad)
	if err != nil {
		return nil, o.fehlt()
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.stand != nil && os.SameFile(o.stand, info) && o.stand.Size() == info.Size() && o.stand.ModTime().Equal(info.ModTime()) {
		return o.seite, nil
	}
	roh, err := os.ReadFile(pfad)
	if err != nil {
		return nil, o.fehlt()
	}
	os.SameFile(info, info) // Windows liest die Kennung der Datei erst hier, solange der Pfad noch auf sie zeigt
	o.stand, o.seite = info, fuelle(roh, o.e)
	return o.seite, nil
}

func (o *Oberflaeche) fehlt() error {
	return fmt.Errorf("Die Oberfläche fehlt: In %s liegt keine index.html. Die Oberfläche mit deploy/oberflaeche.sh holen oder auskunft.oberflaeche_ordner auf den Ordner mit dem Inhalt von dist/ aus github.com/oepnvnet/frontend setzen.", o.ordner)
}

// fuelle setzt die festen Platzhalter %%…%%: Text maskiert für HTML, die strukturierten Daten als JSON (json.Marshal
// maskiert <, > und &, damit bleibt der Block im Skript-Element). Titel, Beschreibung, Kanon und Bild bleiben für die
// Anfrage stehen (mitMeta).
func fuelle(seite []byte, e einstellungen.Editor) []byte {
	struktur, _ := json.Marshal(map[string]any{
		"@context": "https://schema.org", "@type": "WebApplication", "name": e.AnsichtName, "url": e.SeoAdresse + "/",
		"description": e.SeoBeschreibung, "applicationCategory": "TravelApplication", "operatingSystem": "Web", "inLanguage": "de",
		"isAccessibleForFree": true, "image": e.SeoAdresse + "/vorschau.png",
	})
	return []byte(strings.NewReplacer(
		"%%NAME%%", html.EscapeString(e.AnsichtName),
		"%%ADRESSE%%", html.EscapeString(e.SeoAdresse),
		"%%QUELLCODE%%", html.EscapeString(e.QuellcodeURL),
		"%%STRUKTUR%%", string(struktur),
	).Replace(string(seite)))
}

// Dateitypen, die Go nicht von selbst kennt. .pbf: die Glyphen der Schrift auf der Karte (assets/kartenschrift-…)
var typen = map[string]string{".woff2": "font/woff2", ".woff": "font/woff", ".ico": "image/x-icon", ".txt": "text/plain; charset=utf-8", ".webmanifest": "application/manifest+json", ".pbf": "application/x-protobuf"}

// dateien liefert eine Datei aus dem Ordner. os.Root hält jeden Zugriff im Ordner, auch über Verweise; Ordner,
// versteckte Dateien und index.html (ohne Platzhalter) gibt es nicht.
func (o *Oberflaeche) dateien(nichtGefunden http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if !fs.ValidPath(name) || name == "index.html" || strings.Contains(name, `\`) || strings.HasPrefix(name, ".") || strings.Contains(name, "/.") {
			nichtGefunden.ServeHTTP(w, r)
			return
		}
		wurzel, err := os.OpenRoot(o.ordner)
		if err != nil {
			nichtGefunden.ServeHTTP(w, r)
			return
		}
		defer wurzel.Close()
		f, err := wurzel.Open(name)
		if err != nil {
			nichtGefunden.ServeHTTP(w, r)
			return
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			nichtGefunden.ServeHTTP(w, r)
			return
		}
		if t, ok := typen[path.Ext(name)]; ok {
			w.Header().Set("Content-Type", t)
		}
		http.ServeContent(w, r, name, info.ModTime(), f)
	})
}
