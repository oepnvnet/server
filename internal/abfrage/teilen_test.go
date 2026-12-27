package abfrage

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/frische"
)

func teilZ(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func teilDienst(t *testing.T, e einstellungen.Editor) (*Dienst, *sqlLeser) {
	t.Helper()
	v, _ := LadeVerzeichnis(e, vorgabeGattungen)
	l := &sqlLeser{regeln: []struct {
		teil   string
		zeilen [][]any
	}{
		{"argMax(abgeschlossen", [][]any{{"2026-10-05", time.Date(2026, 10, 7, 0, 5, 0, 0, time.UTC), uint8(1), uint8(1)}}}, // Stand der Tage
		{"FROM zusammenhang_aussage", nil}, // Zusammenhänge: noch keine
		{"argMax(name", [][]any{{"Hamburg", "Hamburg Hbf", float32(53.55), float32(10.0)}, {"Köln", "Köln Hbf", float32(50.94), float32(6.96)}, {"München", "München Hbf", float32(48.14), float32(11.56)}}},
		{"GROUP BY g ORDER BY anz_halte DESC", [][]any{
			{"Hamburg", f64(96.5), f64(0.9), f64(0.5), uint64(90000), uint64(85000)},
			{"Köln", f64(74.0), f64(3.1), f64(2.0), uint64(70000), uint64(66000)},
			{"München", f64(88.0), f64(1.4), f64(1.0), uint64(60000), uint64(59000)}}},
		{"", [][]any{{f64(93.4), uint64(5000), uint64(4800)}}}, // Pünktlichkeit der Ansicht
	}}
	e.AbTag = "2026-10-05"
	d := NeuerDienst(v, l, e)
	d.jetzt = func() time.Time { return time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC) }
	return d, l
}

// Der Link trägt Ansicht und eigenen Text; der Text wird bereinigt und gekürzt, fehlende Tage ergänzt wie in der
// Anwendung (ab editor.ansicht_heute_ab_stunde der laufende Tag).
func TestLiesTeilen(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.TeilenTextMax, e.TeilenMaxLaenge, e.AnsichtHeuteAbStunde = 12, 300, 20 // andere Werte als die Vorgaben
	d, _ := teilDienst(t, e)
	z := teilZ(t, map[string]any{"s": "ueberblick", "v": "2026-10-05", "b": "2026-10-06", "t": 3, "f": []Filter{{Dimension: "bahnhof", Operator: "ist", Werte: []string{"Köln Hbf"}}},
		"n": "  Morgens\n\tist es knapp, sagt Anna  "})
	a, err := d.liesTeilen(z)
	if err != nil {
		t.Fatal(err)
	}
	if a.Text != "Morgens ist…" || a.Tol != 3 || a.Von != "2026-10-05" || a.Bis != "2026-10-06" || a.Ziel != "/ort/K%C3%B6ln%20Hbf" {
		t.Fatalf("gelesen: %+v", a)
	}
	// ohne Tage: vor 20 Uhr der Vortag
	a, _ = d.liesTeilen(teilZ(t, map[string]any{}))
	if a.Von != "2026-10-06" || a.Bis != "2026-10-06" || a.Tol != int(e.ToleranzVorgabe.D()/time.Minute) {
		t.Fatalf("Vortag: %+v", a)
	}
	d.e.AnsichtHeuteAbStunde = 10
	if a, _ = d.liesTeilen(teilZ(t, map[string]any{})); a.Von != "2026-10-07" {
		t.Fatalf("laufender Tag ab 10 Uhr: %+v", a)
	}
	if _, err := d.liesTeilen("%%%"); err == nil || !strings.Contains(err.Error(), "unvollständig") {
		t.Fatalf("kaputter Link: %v", err)
	}
	if _, err := d.liesTeilen(strings.Repeat("e", 301)); err == nil || !strings.Contains(err.Error(), "300 Zeichen") {
		t.Fatalf("zu lang: %v", err)
	}
}

// Regressionstest DOM-XSS über Teilen-Links (02.11.2026): Ein präparierter Filter im Link gelangte über die
// Teilen-Seite in die Anwendung. Weiter geht nur der geprüfte Zustand; gültige Filter bleiben erhalten.
func TestShareLinkDropsInjectedState(t *testing.T) {
	d, _ := teilDienst(t, einstellungen.Vorgaben().Editor)
	payload := `"><img src=x onerror="document.title='XSS_PROOF'">`
	z := teilZ(t, map[string]any{
		"s": "ueberblick", "v": "2026-10-05", "b": `2026-10-06"><img>`, "t": 4, "k": `k"><svg onload=1>`, "x": 1,
		"m": "<script>", "boese": "<script>alert(1)</script>",
		"f": []any{
			map[string]any{"dimension": "bahnhof", "operator": payload, "werte": []string{"Hamburg Hbf"}},
			map[string]any{"dimension": `bahnhof"><img onerror=x>`, "operator": "ist", "werte": []string{"A"}},
			map[string]any{"dimension": "bahnhof", "operator": "ist", "werte": []any{map[string]any{"x": 1}}},
			map[string]any{"dimension": "bahnhof", "operator": "ist", "werte": []string{}},
			map[string]any{"dimension": "bahnhof", "operator": "ist", "werte": []string{"Köln Hbf"}},
			map[string]any{"dimension": "stunde", "operator": "ist_nicht", "werte": []any{7, 8}},
		},
	})
	a, err := d.liesTeilen(z)
	if err != nil {
		t.Fatal(err)
	}
	if a.Ziel != "/erkunden?von=2026-10-05&bis=2026-10-05&toleranz=4&bahnhof=K%C3%B6ln+Hbf&nicht_stunde=7&nicht_stunde=8" { // zwei Filter führen nach Erkunden; der ungültige Bis-Tag fällt weg
		t.Errorf("Ziel: %q", a.Ziel)
	}
	if len(a.Filter) != 2 || a.Filter[0].Werte[0] != "Köln Hbf" || a.Filter[1].Werte[1] != "8" || a.Bis != a.Von || a.Tol != 4 {
		t.Errorf("Ansicht: %+v", a)
	}
	// die ganze Seite: kein Teil des Angriffs, weder im HTML noch im Ziel der Weiterleitung
	mux := frische.NeuerMux(frische.Lebensdauern{})
	d.teilenRouten(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/teilen/"+z, nil))
	for _, fremd := range []string{"onerror", "XSS_PROOF", "<img", "%3Cimg", "boese"} {
		if strings.Contains(rec.Body.String(), fremd) {
			t.Errorf("Teilen-Seite enthält %q", fremd)
		}
	}
	if !strings.Contains(rec.Body.String(), `href="/erkunden?von=2026-10-05&amp;bis=2026-10-05&amp;toleranz=4&amp;bahnhof=K%C3%B6ln&#43;Hbf&amp;nicht_stunde=7&amp;nicht_stunde=8"`) {
		t.Errorf("Ziel fehlt:\n%s", rec.Body.String())
	}
	// ein einzelner Bahnhof mit präpariertem Namen: im Ziel steht der Name nur maskiert im Pfad
	z = teilZ(t, map[string]any{"f": []any{map[string]any{"dimension": "bahnhof", "operator": "ist", "werte": []string{payload}}}})
	if a, _ = d.liesTeilen(z); a.Ziel != "/ort/%22%3E%3Cimg%20src%3Dx%20onerror%3D%22document.title%3D'XSS_PROOF'%22%3E" {
		t.Errorf("Ziel mit Ort: %q", a.Ziel)
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/teilen/"+z, nil))
	if strings.Contains(rec.Body.String(), "<img") {
		t.Errorf("Teilen-Seite mit Ort enthält <img:\n%s", rec.Body.String())
	}
}

// Ein Teilen-Link führt in die Seite der Oberfläche, die zur Ansicht passt: Ort, Startseite oder Erkunden.
func TestTeilenZiel(t *testing.T) {
	ort := func(dim, op string, werte ...string) []Filter {
		return []Filter{{Dimension: dim, Operator: op, Werte: werte}}
	}
	for _, f := range []struct {
		s    shareState
		ziel string
	}{
		{shareState{}, "/"},
		{shareState{Von: "2026-10-05"}, "/?tag=2026-10-05"},
		{shareState{Von: "2026-10-05", Bis: "2026-10-05"}, "/?tag=2026-10-05"},
		{shareState{Von: "2026-10-05", Bis: "2026-10-06"}, "/erkunden?von=2026-10-05&bis=2026-10-06"},
		{shareState{Filter: ort("bahnhof", "ist", "Köln Hbf")}, "/ort/K%C3%B6ln%20Hbf"},
		{shareState{Von: "2026-10-05", Filter: ort("gemeinde", "ist", "Frankfurt/Main")}, "/ort/Frankfurt%2FMain?tag=2026-10-05"},
		{shareState{Filter: ort("bahnhof", "ist_nicht", "Köln Hbf")}, "/erkunden?nicht_bahnhof=K%C3%B6ln+Hbf"},
		{shareState{Filter: ort("bahnhof", "ist", "Köln Hbf", "Bonn Hbf")}, "/erkunden?bahnhof=K%C3%B6ln+Hbf&bahnhof=Bonn+Hbf"},
		{shareState{Von: "2026-10-05", Tol: 5, Filter: ort("linie", "ist", "RE 1")}, "/erkunden?von=2026-10-05&bis=2026-10-05&linie=RE+1"},
		{shareState{Filter: append(ort("stunde", "ist", "7"), Filter{Dimension: "bahnhof", Operator: "ist", Werte: []string{"Köln Hbf"}})}, "/erkunden?stunde=7&bahnhof=K%C3%B6ln+Hbf"},
	} {
		if z := shareTarget(f.s); z != f.ziel {
			t.Errorf("%+v: %q, erwartet %q", f.s, z, f.ziel)
		}
	}
}

func TestZeitraumText(t *testing.T) {
	for _, f := range [][3]string{{"2026-10-10", "2026-10-10", "10.10.2026"}, {"2026-10-04", "2026-10-10", "4.–10.10.2026"},
		{"2026-09-28", "2026-10-04", "28.9.–4.10.2026"}, {"2025-12-30", "2026-01-02", "30.12.2025–2.1.2026"}} {
		if s := zeitraumText(f[0], f[1]); s != f[2] {
			t.Fatalf("%s bis %s: %q statt %q", f[0], f[1], s, f[2])
		}
	}
}

// Die Teilen-Seite nennt Netzwerken Titel, Beschreibung und Bild unter editor.seo_adresse und führt in die Ansicht;
// das Bild ist ein PNG in 1200 × 630, beim zweiten Abruf aus dem Speicher.
func TestTeilenSeiteUndBild(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.SeoAdresse, e.AnsichtName = "https://fahrtenschreiber.test", "Verkehrsschreiber"
	d, l := teilDienst(t, e)
	mux := frische.NeuerMux(frische.Lebensdauern{Abgeschlossen: time.Hour, AbgeschlossenAlt: time.Hour})
	d.teilenRouten(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	z := teilZ(t, map[string]any{"s": "ueberblick", "v": "2026-10-05", "b": "2026-10-05", "t": 5,
		"f": []Filter{{Dimension: "gemeinde", Operator: "ist", Werte: []string{"Köln"}}}, "n": "<b>Pendeln</b> lohnt sich"})
	hole := func(pfad string) (*http.Response, []byte) {
		r, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Get(srv.URL + pfad)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		return r, b
	}
	r, b := hole("/teilen/" + z)
	seite := string(b)
	for _, teil := range []string{`og:image" content="https://fahrtenschreiber.test/teilen/` + z + `/vorschau.png"`, `<title>Köln: 93,4 % pünktlich · 5.10.2026 · Verkehrsschreiber</title>`,
		"9 von 10 Halten waren pünktlich (93,4 % höchstens fünf Minuten nach Fahrplan). Lass die Daten sprechen.", "&lt;b&gt;Pendeln&lt;/b&gt;", `rel="canonical" href="https://fahrtenschreiber.test/teilen/`, "noindex", `href="/ort/K%C3%B6ln?tag=2026-10-05"`, `location.replace("/ort/K%C3%B6ln?tag=2026-10-05")`} {
		if !strings.Contains(seite, teil) {
			t.Fatalf("Seite ohne %q:\n%s", teil, seite)
		}
	}
	if r.StatusCode != 200 || strings.Contains(seite, "<b>Pendeln") {
		t.Fatalf("Status %d", r.StatusCode)
	}
	r, b = hole("/teilen/" + z + "/vorschau.png")
	bild, err := png.Decode(bytes.NewReader(b))
	if err != nil || r.Header.Get("Content-Type") != "image/png" || bild.Bounds().Dx() != 1200 || bild.Bounds().Dy() != 630 || r.Header.Get("Cache-Control") != "public, max-age=3600, stale-while-revalidate=3600" {
		t.Fatalf("Bild: %v %v %v", err, r.Header, bild)
	}
	if datei := os.Getenv("FS_TEILBILD"); datei != "" { // zum Ansehen: FS_TEILBILD=pfad go test -run TestTeilenSeiteUndBild
		os.WriteFile(datei, b, 0o644)
	}
	abfragen := len(l.sqls)
	if hole("/teilen/" + z + "/vorschau.png"); len(l.sqls) != abfragen {
		t.Fatalf("zweites Bild nicht aus dem Speicher: %d Abfragen statt %d", len(l.sqls), abfragen)
	}
	// zum Neuschreiben zurückgesetzt: Das Bild zeigt die alten Zahlen und entsteht neu, mit kurzer Lebensdauer
	alt := l.regeln[0].zeilen
	l.regeln[0].zeilen = nil
	d.VergissTag("2026-10-05")
	if r, _ = hole("/teilen/" + z + "/vorschau.png"); len(l.sqls) <= abfragen+1 || strings.Contains(r.Header.Get("Cache-Control"), "max-age=3600") {
		t.Fatalf("Bild nach dem Zurücksetzen: %d Abfragen statt mehr als %d, %q", len(l.sqls), abfragen+1, r.Header.Get("Cache-Control"))
	}
	l.regeln[0].zeilen = alt
	if r, _ = hole("/teilen/kaputt!"); r.StatusCode != http.StatusFound || r.Header.Get("Location") != "/" {
		t.Fatalf("kaputter Link: %d %s", r.StatusCode, r.Header.Get("Location"))
	}
	if _, b = hole("/robots.txt"); !strings.Contains(string(b), "Sitemap: https://fahrtenschreiber.test/sitemap.xml") {
		t.Fatalf("robots.txt: %s", b)
	}
	if _, b = hole("/sitemap.xml"); !strings.Contains(string(b), "<loc>https://fahrtenschreiber.test/</loc>") || !strings.Contains(string(b), "<lastmod>2026-10-07</lastmod>") {
		t.Fatalf("sitemap.xml: %s", b)
	}
	for _, loc := range []string{"/lage", "/karte", "/aufzuege", "/erkunden", "/abfrage", "/api", "/verbindung", "/zahlen", "/ort/Hamburg", "/ort/K%C3%B6ln", "/ort/M%C3%BCnchen"} {
		if !strings.Contains(string(b), "<loc>https://fahrtenschreiber.test"+loc+"</loc>") {
			t.Fatalf("sitemap.xml ohne %s: %s", loc, b)
		}
	}
	// Die Seite Zusammenhänge erst, wenn sie etwas zu sagen hat
	if strings.Contains(string(b), "/zusammenhaenge") {
		t.Fatalf("sitemap.xml mit /zusammenhaenge ohne Aussage: %s", b)
	}
	l.regeln = slices.Insert(l.regeln, 0, struct {
		teil   string
		zeilen [][]any
	}{"FROM zusammenhang_aussage", [][]any{{`{"aussagen":[{"frage":"regen","art":"bus"}]}`}}})
	if _, b = hole("/sitemap.xml"); !strings.Contains(string(b), "<loc>https://fahrtenschreiber.test/zusammenhaenge</loc>") {
		t.Fatalf("sitemap.xml ohne /zusammenhaenge: %s", b)
	}
	if r, b = hole("/vorschau.png"); r.StatusCode != 200 || len(b) < 1000 {
		t.Fatalf("Vorschau der Startseite: %d, %d Byte", r.StatusCode, len(b))
	}
}

// Mit zwei Plätzen für Abfragen (editor.gleichzeitig) entsteht das Vorschaubild trotzdem: Frage und Orte belegen
// ihre Plätze selbst, ohne dass ein äußerer Platz einen davon hält (#45).
func TestVorschauMitZweiPlaetzen(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.SeoAdresse, e.Gleichzeitig = "https://fahrtenschreiber.test", 2
	d, _ := teilDienst(t, e)
	mux := frische.NeuerMux(frische.Lebensdauern{})
	d.teilenRouten(mux)
	for i := range 20 {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", fmt.Sprintf("/vorschau.png?tag=2026-10-0%d", 1+i%5), nil))
		if w.Code != 200 {
			t.Fatalf("Versuch %d: %d %s", i, w.Code, w.Body.String())
		}
	}
}

// Ortsseiten der Oberfläche: Vorschaubild unter /vorschau/ort/<Name>.png und der Satz für ihre Beschreibung.
func TestVorschauUndSatzEinesOrts(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.SeoAdresse, e.AnsichtName = "https://fahrtenschreiber.test", "Verkehrsschreiber"
	d, _ := teilDienst(t, e)
	mux := frische.NeuerMux(frische.Lebensdauern{})
	d.teilenRouten(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	for _, pfad := range []string{"/vorschau/ort/K%C3%B6ln.png?tag=2026-10-05", "/vorschau.png?tag=2026-10-05"} {
		r, err := srv.Client().Get(srv.URL + pfad)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode != 200 || r.Header.Get("Content-Type") != "image/png" || len(b) < 1000 {
			t.Fatalf("%s: %d %q %d Byte", pfad, r.StatusCode, r.Header.Get("Content-Type"), len(b))
		}
	}
	if r, _ := srv.Client().Get(srv.URL + "/vorschau/ort/Koeln"); r.StatusCode != 404 {
		t.Fatalf("ohne .png: %d", r.StatusCode)
	}
	if s := d.OrtSatz(context.Background(), "Köln", "2026-10-05"); !strings.Contains(s, "Köln") || !strings.Contains(s, "93,4") {
		t.Fatalf("Satz zum Ort: %q", s)
	}
	k := d.Kenntnis()
	if !k.Dimension("gattung") || k.Dimension("kaputt") || !k.Kennzahl("puenktlichkeit") {
		t.Fatal("Kenntnis der Dimensionen und Kennzahlen")
	}
}

// Lässt sich nicht feststellen, ob es in einer Gemeinde dieses Namens Halte gibt, kommt kein Bild vom gleichnamigen Bahnhof.
func TestVorschauOrtNachFehler(t *testing.T) {
	d, l := teilDienst(t, einstellungen.Vorgaben().Editor)
	mux := frische.NeuerMux(frische.Lebensdauern{Abgeschlossen: time.Hour})
	d.teilenRouten(mux)
	hole := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/vorschau/ort/Bonn.png?tag=2026-10-05", nil))
		return w
	}
	d.l = gestoerterLeser{l, "gemeinde"}
	if w := hole(); w.Code != 503 || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Retry-After") == "" {
		t.Errorf("gestört: %d %v", w.Code, w.Header())
	}
	if s := d.OrtSatz(context.Background(), "Bonn", "2026-10-05"); s != "" {
		t.Errorf("Satz trotz Fehler: %q", s)
	}
	d.l = l
	if w := hole(); w.Code != 200 {
		t.Errorf("danach: %d", w.Code)
	}
}

// gestoerterLeser scheitert an Abfragen mit einer Bedingung auf dieser Dimension.
type gestoerterLeser struct {
	*sqlLeser
	dimension string
}

func (l gestoerterLeser) Zeilen(ctx context.Context, a *datenbank.Abfrage, sql string, par ...any) (driver.Rows, error) {
	if strings.Contains(sql, "toString("+l.dimension+") IN") {
		return nil, errors.New("ClickHouse antwortet nicht")
	}
	return l.sqlLeser.Zeilen(ctx, a, sql, par...)
}
