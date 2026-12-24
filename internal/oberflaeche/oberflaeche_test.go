package oberflaeche

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/frische"
)

// seite ist ein gekürztes dist/index.html aus github.com/oepnvnet/frontend.
const seite = `<!doctype html>
<title>%%TITEL%%</title>
<meta name="description" content="%%BESCHREIBUNG%%">
<meta name="application-name" content="%%NAME%%">
<link rel="canonical" href="%%ADRESSE%%/">
<script type="application/ld+json">%%STRUKTUR%%</script>
<meta name="quellcode" content="%%QUELLCODE%%">
<script type="module" crossorigin src="/assets/index-Bj_hydkr.js"></script>
<div id="seite"></div>
`

func schreibe(t *testing.T, ordner, name, inhalt string) {
	t.Helper()
	pfad := filepath.Join(ordner, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(pfad), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pfad, []byte(inhalt), 0o644); err != nil {
		t.Fatal(err)
	}
}

// testOberflaeche legt einen gebauten Stand an und liefert den Verteiler mit allen Routen und den Ordner.
func testOberflaeche(t *testing.T, e einstellungen.Editor) (*frische.Mux, string) {
	t.Helper()
	ordner := t.TempDir()
	schreibe(t, ordner, "index.html", seite)
	schreibe(t, ordner, "favicon.svg", "<svg/>")
	schreibe(t, ordner, "assets/index-Bj_hydkr.js", "console.log(1)")
	schreibe(t, ordner, "assets/poppins-400-cpxAROuN.woff2", "wOF2")
	schreibe(t, ordner, "assets/unter/x.js", "2")
	schreibe(t, ordner, "assets/kartenschrift-1/Poppins-Regular/0-255.pbf", "glyphen")
	schreibe(t, ordner, ".geheim", "nein")
	mux := frische.NeuerMux(frische.Lebensdauern{})
	Neu(ordner, e).Routen(mux, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "nicht gefunden", http.StatusNotFound) }))
	return mux, ordner
}

func hole(h http.Handler, pfad string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", pfad, nil))
	return w
}

// Alle vier Adressen bekommen index.html mit gesetzten, für HTML maskierten Platzhaltern.
func TestSeiten(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.AnsichtName, e.SeoAdresse = "Verkehrs<schreiber>", "https://fahrtenschreiber.test" // andere Werte als die Vorgaben
	e.SeoBeschreibung, e.QuellcodeURL = `Pünktlich "immer"`, "https://git.example.org/fork?a=1&b=2"
	mux, _ := testOberflaeche(t, e)
	var erste, ersteOhne string
	for _, pfad := range []string{"/", "/ort/K%C3%B6ln%20Hbf", "/zug/S19%2032005", "/linie/RE4%20%C2%B7%20DB%20Regio%20NRW", "/verbindung?von=Kiel&nach=Ulm", "/zahlen", "/zusammenhaenge", "/karte", "/lage?zeit=08:30", "/aufzuege", "/erkunden", "/abfrage", "/api"} {
		w := hole(mux, pfad)
		if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") || w.Header().Get("Cache-Control") != "no-cache" {
			t.Fatalf("%s: %d %v", pfad, w.Code, w.Header())
		}
		// gleich bis auf Titel, Beschreibung und Kanon der Seite (TestMetaJeSeite)
		ohneMeta := regexp.MustCompile(`(?m)^.*(<title>|name="description"|rel="canonical").*$`).ReplaceAllString(w.Body.String(), "")
		if erste == "" {
			erste = w.Body.String()
			ersteOhne = ohneMeta
		} else if ohneMeta != ersteOhne {
			t.Fatalf("%s liefert eine andere Seite als /", pfad)
		}
	}
	for _, teil := range []string{`<title>Verkehrs&lt;schreiber&gt;: Bus und Bahn`, `<link rel="canonical" href="https://fahrtenschreiber.test/">`,
		`content="Pünktlich &#34;immer&#34;"`, `name="application-name" content="Verkehrs&lt;schreiber&gt;"`,
		`content="https://git.example.org/fork?a=1&amp;b=2"`, `"name":"Verkehrs\u003cschreiber\u003e"`} {
		if !strings.Contains(erste, teil) {
			t.Errorf("Seite ohne %q:\n%s", teil, erste)
		}
	}
	if strings.Contains(erste, "%%") {
		t.Errorf("Platzhalter übrig:\n%s", erste)
	}
	ld := regexp.MustCompile(`(?s)<script type="application/ld\+json">(.*?)</script>`).FindStringSubmatch(erste)
	var struktur map[string]any
	if ld == nil || json.Unmarshal([]byte(ld[1]), &struktur) != nil || struktur["url"] != "https://fahrtenschreiber.test/" {
		t.Errorf("strukturierte Daten: %v", ld)
	}
	for _, pfad := range []string{"/ort", "/ort/", "/ort/a/b", "/zug/", "/zug/a/b", "/linie/", "/verbindung/x", "/index.html"} {
		if w := hole(mux, pfad); w.Code != 404 && w.Code != 301 {
			t.Errorf("%s: %d, keine Seite erwartet", pfad, w.Code)
		}
	}
}

// Dateien unter /assets/ bleiben ein Jahr im Browser, die übrigen fragen jedes Mal nach; Ordner, versteckte Dateien und
// Wege aus dem Ordner heraus gibt es nicht.
func TestDateien(t *testing.T) {
	mux, ordner := testOberflaeche(t, einstellungen.Vorgaben().Editor)
	for pfad, soll := range map[string][3]string{
		"/assets/index-Bj_hydkr.js":                         {"console.log(1)", "text/javascript", "public, max-age=31536000, immutable"},
		"/assets/poppins-400-cpxAROuN.woff2":                {"wOF2", "font/woff2", "public, max-age=31536000, immutable"},
		"/assets/unter/x.js":                                {"2", "text/javascript", "public, max-age=31536000, immutable"},
		"/assets/kartenschrift-1/Poppins-Regular/0-255.pbf": {"glyphen", "application/x-protobuf", "public, max-age=31536000, immutable"},
		"/favicon.svg":                                      {"<svg/>", "image/svg+xml", "no-cache"},
	} {
		w := hole(mux, pfad)
		if w.Code != 200 || w.Body.String() != soll[0] || !strings.HasPrefix(w.Header().Get("Content-Type"), soll[1]) || w.Header().Get("Cache-Control") != soll[2] {
			t.Errorf("%s: %d %q %v", pfad, w.Code, w.Body.String(), w.Header())
		}
	}
	// außerhalb des Ordners
	draussen := filepath.Join(filepath.Dir(ordner), "draussen.txt")
	if err := os.WriteFile(draussen, []byte("geheim"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(draussen) })
	verweis := os.Symlink(draussen, filepath.Join(ordner, "verweis.txt")) == nil
	h := Neu(ordner, einstellungen.Vorgaben().Editor).dateien(http.NotFoundHandler())
	for _, pfad := range []string{"/assets/", "/assets/unter", "/assets/fehlt.js", "/.geheim", "/assets/../.geheim", "/../draussen.txt", "/assets/../../draussen.txt",
		"/..%2fdraussen.txt", `/..\draussen.txt`, "/verweis.txt", "/index.html"} {
		// am Verteiler vorbei, damit die Pfade ungeglättet ankommen
		r := httptest.NewRequest("GET", "/", nil)
		r.URL.Path = pfad
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 404 || strings.Contains(w.Body.String(), "geheim") || strings.Contains(w.Body.String(), "nein") {
			t.Errorf("%s: %d %q, erwartet 404", pfad, w.Code, w.Body.String())
		}
		if w := hole(mux, pfad); w.Code == 200 {
			t.Errorf("%s über den Verteiler: %d %q", pfad, w.Code, w.Body.String())
		}
	}
	if !verweis {
		t.Log("Verweise lassen sich hier nicht anlegen; /verweis.txt prüft nur eine fehlende Datei")
	}
}

// Ohne Ordner startet alles, die Seiten antworten mit 503 und einem Satz; ein danach entpackter Stand gilt sofort.
func TestOhneOrdner(t *testing.T) {
	ordner := filepath.Join(t.TempDir(), "aktuell")
	o := Neu(ordner, einstellungen.Vorgaben().Editor)
	mux := frische.NeuerMux(frische.Lebensdauern{})
	o.Routen(mux, http.NotFoundHandler())
	if err := o.Pruefe(); err == nil || !strings.Contains(err.Error(), ordner) {
		t.Fatalf("Pruefe: %v", err)
	}
	for _, pfad := range []string{"/", "/ort/Kiel", "/verbindung", "/zahlen"} {
		w := hole(mux, pfad)
		if w.Code != 503 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") ||
			!strings.Contains(w.Body.String(), "Die Oberfläche fehlt: In "+ordner+" liegt keine index.html.") || !strings.Contains(w.Body.String(), "deploy/oberflaeche.sh") {
			t.Fatalf("%s: %d %q", pfad, w.Code, w.Body.String())
		}
	}
	if w := hole(mux, "/favicon.svg"); w.Code != 404 {
		t.Fatalf("Datei ohne Ordner: %d", w.Code)
	}
	schreibe(t, ordner, "index.html", seite)
	if w := hole(mux, "/"); w.Code != 200 || o.Pruefe() != nil {
		t.Fatalf("nach dem Entpacken: %d %v", w.Code, o.Pruefe())
	}
}

// Ein neuer Stand gilt ohne Neustart: in derselben Datei überschrieben oder als neue Datei an ihre Stelle gelegt, auch
// mit gleicher Größe und Zeit (die Namen unter /assets/ sind gleich lang, Archive setzen oft feste Zeiten).
func TestNeuerStand(t *testing.T) {
	mux, ordner := testOberflaeche(t, einstellungen.Vorgaben().Editor)
	index := filepath.Join(ordner, "index.html")
	if !strings.Contains(hole(mux, "/").Body.String(), "index-Bj_hydkr.js") {
		t.Fatal("erster Stand fehlt")
	}
	// überschrieben, mit späterer Zeit
	schreibe(t, ordner, "index.html", strings.Replace(seite, "index-Bj_hydkr.js", "index-zweiter-Stand.js", 1))
	spaeter := time.Now().Add(time.Minute)
	os.Chtimes(index, spaeter, spaeter)
	if s := hole(mux, "/zahlen").Body.String(); !strings.Contains(s, "index-zweiter-Stand.js") {
		t.Fatalf("überschriebene index.html nicht gelesen:\n%s", s)
	}
	// neue Datei, gleiche Größe und Zeit
	info, _ := os.Stat(index)
	neu := filepath.Join(ordner, "neu.html")
	schreibe(t, ordner, "neu.html", strings.Replace(seite, "index-Bj_hydkr.js", "index-dritter-Stand.js", 1)[:info.Size()])
	os.Chtimes(neu, info.ModTime(), info.ModTime())
	if err := os.Rename(neu, index); err != nil {
		t.Fatal(err)
	}
	if s := hole(mux, "/").Body.String(); !strings.Contains(s, "index-dritter-Stand") {
		t.Fatalf("ersetzte index.html mit gleicher Größe und Zeit nicht gelesen:\n%s", s)
	}
}

// So rollt deploy/oberflaeche.sh aus: jeder Stand in einem eigenen Ordner, der Verweis aktuell wird in einem Schritt
// umgehängt. Seite und Dateien kommen danach aus dem neuen Stand, Dateien des vorigen liegen nicht mehr unter aktuell.
func TestStandWechselUeberVerweis(t *testing.T) {
	wurzel := t.TempDir()
	schreibe(t, wurzel, "stand-1/index.html", strings.Replace(seite, "index-Bj_hydkr.js", "index-eins.js", 1))
	schreibe(t, wurzel, "stand-1/assets/index-eins.js", "1")
	schreibe(t, wurzel, "stand-2/index.html", strings.Replace(seite, "index-Bj_hydkr.js", "index-zwei.js", 1))
	schreibe(t, wurzel, "stand-2/assets/index-zwei.js", "2")
	if err := os.Symlink("stand-1", filepath.Join(wurzel, "aktuell")); err != nil {
		t.Skip("Verweise lassen sich hier nicht anlegen:", err)
	}
	mux := frische.NeuerMux(frische.Lebensdauern{})
	Neu(filepath.Join(wurzel, "aktuell"), einstellungen.Vorgaben().Editor).Routen(mux, http.NotFoundHandler())
	if s := hole(mux, "/").Body.String(); !strings.Contains(s, "index-eins.js") || hole(mux, "/assets/index-eins.js").Code != 200 {
		t.Fatalf("erster Stand: %s", s)
	}
	if err := os.Symlink("stand-2", filepath.Join(wurzel, ".aktuell-neu")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(wurzel, ".aktuell-neu"), filepath.Join(wurzel, "aktuell")); err != nil {
		t.Skip("Verweis lässt sich hier nicht ersetzen:", err)
	}
	if s := hole(mux, "/ort/Kiel").Body.String(); !strings.Contains(s, "index-zwei.js") {
		t.Fatalf("neuer Stand nicht gelesen: %s", s)
	}
	if hole(mux, "/assets/index-zwei.js").Code != 200 || hole(mux, "/assets/index-eins.js").Code != 404 {
		t.Fatal("Dateien kommen nicht aus dem neuen Stand")
	}
}

// Titel, Beschreibung, Kanon und Bild je Seite: der Kanon in der Form der Oberfläche (Reihenfolge, Vorgaben weg,
// Unbekanntes weg), das Bild zur Seite.
func TestMetaJeSeite(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.SeoAdresse = "https://oepnv.example"
	ordner := t.TempDir()
	schreibe(t, ordner, "index.html", `<title>%%TITEL%%</title><meta name="description" content="%%BESCHREIBUNG%%"><link rel="canonical" href="%%KANON%%"><meta property="og:image" content="%%BILD%%">`)
	o := Neu(ordner, e)
	dims := map[string]bool{"gattung": true, "bundesland": true, "stunde": true, "linie": true}
	o.MitKenntnis(Kenntnis{Dimension: func(s string) bool { return dims[s] }, Kennzahl: func(s string) bool { return s == "puenktlichkeit" || s == "mittel" }},
		func(_ context.Context, name, tag string) string {
			return name + " am " + tag + ": 9 von 10 pünktlich."
		})
	mux := frische.NeuerMux(frische.Lebensdauern{})
	o.Routen(mux, http.NotFoundHandler())
	for _, f := range []struct{ pfad, titel, beschreibung, kanon, bild string }{
		{"/", "Bus und Bahn", "", "https://oepnv.example/", "https://oepnv.example/vorschau.png"},
		{"/?tag=2026-12-16&x=1", "Pünktlichkeit am 16. Dezember 2026", "am 16. Dezember 2026", "https://oepnv.example/?tag=2026-12-16", "https://oepnv.example/vorschau.png?tag=2026-12-16"},
		{"/ort/K%C3%B6ln%20Hbf?halt=K%C3%B6ln+Messe%2FDeutz&stunde=7&tag=2026-12-16&unbekannt=1", "Köln Hbf: wie pünktlich Bus und Bahn am 16. Dezember 2026 fuhren",
			"Köln Hbf am 2026-12-16: 9 von 10 pünktlich.", "https://oepnv.example/ort/K%C3%B6ln%20Hbf?tag=2026-12-16&amp;stunde=7&amp;halt=K%C3%B6ln+Messe%2FDeutz",
			"https://oepnv.example/vorschau/ort/K%C3%B6ln%20Hbf.png?tag=2026-12-16"},
		{"/verbindung?nach=Ulm&von=Kiel&tage=werktag&ab=7", "Von Kiel nach Ulm: wann am besten losfahren", "von Kiel nach Ulm", "https://oepnv.example/verbindung?von=Kiel&amp;nach=Ulm&amp;ab=7", "https://oepnv.example/vorschau.png"},
		{"/erkunden?gattung=ICE&gattung=IC&nicht_bundesland=Bayern&von=2026-12-01&bis=2026-12-07&toleranz=5&stunde=7&kaputt=x&kennzahl=mittel",
			"Erkunden", "", "https://oepnv.example/erkunden?von=2026-12-01&amp;bis=2026-12-07&amp;stunde=7&amp;kennzahl=mittel&amp;gattung=ICE&amp;gattung=IC&amp;nicht_bundesland=Bayern", ""},
		{"/abfrage?je=linie,stunde&je=kaputt&von=nicht-ein-tag", "Abfrage", "", "https://oepnv.example/abfrage?je=linie%2Cstunde", ""},
		{"/lage?zeit=8:30&verkehr=zug,sbahn,stadtbahn,bus&wissen=stand", "Lage", "", "https://oepnv.example/lage?wissen=stand", ""},
		{"/zahlen?tag=2026-02-30", "Zahlen", "", "https://oepnv.example/zahlen", ""},
		{"/zug/S19%2032005?tag=2026-12-16", "S19 32005: Pünktlichkeit an jedem Halt", "Wie pünktlich S19 32005 in den letzten vier Wochen", "https://oepnv.example/zug/S19%2032005", "https://oepnv.example/vorschau.png"},
		{"/linie/RE4%20%C2%B7%20DB%20Regio%20NRW", "Linie RE4 (DB Regio NRW): Pünktlichkeit an jedem Halt", "Wie pünktlich die Linie RE4", "https://oepnv.example/linie/RE4%20%C2%B7%20DB%20Regio%20NRW", ""},
		{"/api?x=1", "API: Daten zu Bus und Bahn", "Ohne Anmeldung", "https://oepnv.example/api", ""},
		{"/aufzuege?x=1", "Aufzüge und Rolltreppen", "gerade außer Betrieb", "https://oepnv.example/aufzuege", ""},
		{"/zusammenhaenge?spiel=bus", "Zusammenhänge: Regen, Heimspiele", "von 100 Bussen und Bahnen bei Regen", "https://oepnv.example/zusammenhaenge", ""},
		{"/karte?x=1", "Karte von Bus und Bahn", "auf einer Karte", "https://oepnv.example/karte", ""},
	} {
		b := hole(mux, f.pfad).Body.String()
		for _, teil := range []string{f.titel, f.beschreibung, `href="` + f.kanon + `"`, f.bild} {
			if !strings.Contains(b, teil) {
				t.Errorf("%s: %q fehlt in\n%s", f.pfad, teil, b)
			}
		}
	}
}

// IstSeite zählt die Aufrufe der Seiten, auch Zug, Linie und Karte; Schnittstellen darunter zählen nicht.
func TestIstSeite(t *testing.T) {
	for pfad, soll := range map[string]bool{"/": true, "/ort/Kassel": true, "/zug/S19 32005": true, "/linie/RE4 · DB": true, "/karte": true,
		"/lage": true, "/zug": false, "/linie": false, "/zug/": false, "/zug/a/b": false, "/karte/lage": false, "/erkunden/pivot": false} {
		if IstSeite(pfad) != soll {
			t.Errorf("%s: %v", pfad, !soll)
		}
	}
}
