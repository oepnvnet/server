package rekonstruktion

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/oberflaeche"

	"github.com/oepnvnet/server/internal/frische"
)

// mitTestOberflaeche legt eine kleine gebaute Oberfläche in einen eigenen Ordner und setzt sie in die Auskunft.
func mitTestOberflaeche(t *testing.T, a *Auskunft) {
	t.Helper()
	ordner := t.TempDir()
	os.MkdirAll(filepath.Join(ordner, "assets"), 0o755)
	for name, inhalt := range map[string]string{"index.html": "<title>%%TITEL%%</title><div id=\"seite\"></div>", "favicon.svg": "<svg/>", "assets/index-ab12.js": "1"} {
		if err := os.WriteFile(filepath.Join(ordner, name), []byte(inhalt), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	a.MitOberflaeche(oberflaeche.Neu(ordner, einstellungen.Vorgaben().Editor))
}

func TestOeffentlicherHandler(t *testing.T) {
	a := testAuskunft(t)
	a.e.OeffentlichCSP = "default-src 'self'"
	mitTestOberflaeche(t, a)
	srv := httptest.NewServer(a.OeffentlicherHandler())
	defer srv.Close()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	hole := func(pfad string) *http.Response {
		r, err := client.Get(srv.URL + pfad)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		return r
	}
	for _, pfad := range []string{"/reise?von=a&nach=b&ab=2026-10-06%2008:00", "/metrics", "/health", "/irgendwas", "/ort", "/ort/a/b", "/index.html"} {
		if r := hole(pfad); r.StatusCode != 404 {
			t.Fatalf("%s öffentlich: %d, erwartet 404", pfad, r.StatusCode)
		}
	}
	// die Seiten der Oberfläche, ihre Dateien und die Daten, mit Sicherheitsköpfen
	for pfad, status := range map[string]int{"/": 200, "/ort/K%C3%B6ln%20Hbf": 200, "/verbindung?von=a": 200, "/zahlen": 200, "/favicon.svg": 200, "/assets/index-ab12.js": 200,
		"/karte/konfig": 200, "/karte/lage?zeit=2026-10-06%2008:15": 200} {
		r := hole(pfad)
		if r.StatusCode != status || r.Header.Get("Content-Security-Policy") != "default-src 'self'" || r.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("%s: %d %v", pfad, r.StatusCode, r.Header)
		}
	}
	// frühere Seiten führen auf die Startseite
	for pfad, status := range map[string]int{"/editor": 302, "/entwurf/alt": 301} {
		if r := hole(pfad); r.StatusCode != status || r.Header.Get("Location") != "/" {
			t.Fatalf("%s: %d %q, erwartet %d nach /", pfad, r.StatusCode, r.Header.Get("Location"), status)
		}
	}
	// /erkunden und /karte sind Seiten der Oberfläche, keine Weiterleitungen; /erkunden/… und /karte/… bleiben die
	// Schnittstellen (oben)
	for _, pfad := range []string{"/erkunden", "/karte", "/karte?ansicht=erkunden&e=x"} {
		if r := hole(pfad); r.StatusCode == 302 || r.Header.Get("Location") != "" {
			t.Fatalf("%s leitet noch weiter: %d", pfad, r.StatusCode)
		}
	}
	// Fehlermeldung verständlich
	r, _ := client.Get(srv.URL + "/reise")
	var f map[string]any
	json.NewDecoder(r.Body).Decode(&f)
	r.Body.Close()
	if s, _ := f["fehler"].(string); !strings.Contains(s, "/ort/<Name>") || !strings.Contains(s, "/verbindung") || strings.Contains(s, "/karte") {
		t.Fatalf("404-Meldung soll die Seiten der Oberfläche nennen: %v", f)
	}
}

// Intern wie öffentlich: dieselben Seiten; am internen Port bleibt /reise die Reise als JSON.
func TestOberflaecheIntern(t *testing.T) {
	a := testAuskunft(t)
	mitTestOberflaeche(t, a)
	h := a.Handler()
	for pfad, typ := range map[string]string{"/": "text/html", "/ort/Hamburg": "text/html", "/verbindung": "text/html", "/zahlen": "text/html", "/favicon.svg": "image/svg+xml", "/reise": "application/json"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", pfad, nil))
		if !strings.HasPrefix(w.Header().Get("Content-Type"), typ) {
			t.Errorf("%s: %d %q, erwartet %s", pfad, w.Code, w.Header().Get("Content-Type"), typ)
		}
	}
	// ohne Ordner: die Auskunft antwortet, die Seiten mit 503 und einem Satz
	a.MitOberflaeche(oberflaeche.Neu(filepath.Join(t.TempDir(), "fehlt"), einstellungen.Vorgaben().Editor))
	for _, h := range []http.Handler{a.Handler(), a.OeffentlicherHandler()} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/zahlen", nil))
		if w.Code != 503 || !strings.Contains(w.Body.String(), "Die Oberfläche fehlt") {
			t.Errorf("ohne Ordner: %d %q", w.Code, w.Body.String())
		}
	}
}

type zeitraumQuelle struct {
	*testQuelle
	erster time.Time
	abrufe int
	fehler error
}

func (q *zeitraumQuelle) Aufzeichnungsbeginn(context.Context, []string) (time.Time, error) {
	q.abrufe++
	return q.erster, q.fehler
}

func TestAufzeichnungsbeginn(t *testing.T) {
	a := testAuskunft(t)
	heute := a.jetzt().In(a.zone)
	// ohne Zeitraumquelle: Tage im Speicher
	a.e.TageImSpeicher = 5
	if d := a.aufzeichnungsbeginn(context.Background()); d.Format("2006-01-02 15:04") != heute.AddDate(0, 0, -4).Format("2006-01-02")+" 00:00" {
		t.Fatalf("Ersatz bei 5 Tagen im Speicher: %v", d)
	}
	zq := &zeitraumQuelle{testQuelle: a.q.(*testQuelle), erster: time.Date(2026, 10, 6, 0, 9, 3, 0, time.UTC)}
	a.q = zq
	if d := a.aufzeichnungsbeginn(context.Background()); d.Format(time.RFC3339) != "2026-10-06T02:09:03+02:00" {
		t.Fatalf("erster Tag aus der Aufzeichnung: %v", d)
	}
	a.aufzeichnungsbeginn(context.Background())
	if zq.abrufe != 1 {
		t.Fatalf("Zwischenspeicher für auskunft.nachladen erwartet: %d Abrufe", zq.abrufe)
	}
	// Er gilt eine Stunde ab dem Lesen, und nur, bis der Zähler des Beiwerks steigt
	jetzt := heute
	a.jetzt = func() time.Time { return jetzt }
	frage := func(was, soll string, abrufe int, gilt time.Duration) {
		t.Helper()
		d, bis := a.aufzeichnungAb(context.Background())
		if d.Format(time.RFC3339) != soll || zq.abrufe != abrufe || !bis.Equal(jetzt.Add(gilt)) {
			t.Errorf("%s: %v, gilt noch %v, %d Abrufe", was, d, bis.Sub(jetzt), zq.abrufe)
		}
	}
	const alt, neu = "2026-10-06T02:09:03+02:00", "2026-10-05T02:09:03+02:00"
	a.BeiwerkNeu()
	frage("Zähler", alt, 2, time.Hour)
	zq.erster = zq.erster.AddDate(0, 0, -1) // ein früherer Tag kommt dazu
	jetzt = heute.Add(59 * time.Minute)
	frage("nach 59 Minuten", alt, 2, time.Minute)
	jetzt = heute.Add(time.Hour)
	frage("nach einer Stunde", neu, 3, time.Hour)
	// Lässt er sich nicht lesen, gilt der vorige weiter, aber was aus ihm entsteht, nur eine Minute. Ohne einen gilt der Ersatz.
	zq.fehler, jetzt = errStoerung, heute.AddDate(0, 0, 1)
	frage("Fehler", neu, 4, time.Minute)
	a.zeitraum.erster = time.Time{}
	if d, bis := a.aufzeichnungAb(context.Background()); d.Equal(zq.erster) || !bis.Equal(jetzt.Add(time.Minute)) {
		t.Errorf("Fehler ohne einen vorigen: %v, gilt noch %v", d, bis.Sub(jetzt))
	}
}

func TestZusatzRouten(t *testing.T) {
	a := testAuskunft(t)
	a.MitRouten(func(m *frische.Mux) {
		m.HandleFunc("GET /editor/verzeichnis", frische.Minute, func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	})
	for _, h := range []http.Handler{a.Handler(), a.OeffentlicherHandler()} {
		srv := httptest.NewServer(h)
		r, _ := srv.Client().Get(srv.URL + "/editor/verzeichnis")
		r.Body.Close()
		srv.Close()
		if r.StatusCode != 200 {
			t.Fatalf("Zusatzroute: %d", r.StatusCode)
		}
	}
}

// Besucher lesen Meldungen ohne Einstellungen, Kennungen des Fahrplans und Hinweise für Betreiber.
func TestMeldungenFuerBesucher(t *testing.T) {
	technisch := regexp.MustCompile(`auskunft\.|editor\.|/health|Log des|ClickHouse|geheim|[0-9a-f]{16}`)
	hole := func(a *Auskunft, pfad string) (int, string) {
		w := httptest.NewRecorder()
		a.OeffentlicherHandler().ServeHTTP(w, httptest.NewRequest("GET", pfad, nil))
		return w.Code, w.Body.String()
	}
	laedt, err := NeueAuskunft(testEinstellungen(), &testQuelle{}, NeueGeo("http://127.0.0.1:1", "", "test", time.Second), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	bereit := testAuskunft(t)
	bereit.p.Version = "74529bcd42807f70"
	for _, f := range []struct {
		a      *Auskunft
		pfad   string
		status int
	}{
		{laedt, "/karte/tafel?bahnhof=Bahnhof", 503},
		{laedt, "/reise/zeiten?von=halt:A&nach=halt:D", 503},
		{bereit, "/reise/einzeln?von=halt:A&nach=halt:D&ab=2030-01-01%2008:00", 400},
		{bereit, "/karte/prognosen?tag=2030-01-01", 400},
		{bereit, "/reise/zeiten?von=0,0&nach=halt:D", 400},
	} {
		status, text := hole(f.a, f.pfad)
		if status != f.status || technisch.MatchString(text) {
			t.Errorf("%s: %d %s", f.pfad, status, text)
		}
	}
	// „Zu meinem Standort“ auf der Karte: die Seite selbst darf nach dem Standort fragen, eingebettete fremde nicht
	w := httptest.NewRecorder()
	bereit.OeffentlicherHandler().ServeHTTP(w, httptest.NewRequest("GET", "/bereit", nil))
	if k := w.Header().Get("Permissions-Policy"); !strings.Contains(k, "geolocation=(self)") {
		t.Errorf("Permissions-Policy: %s", k)
	}
	if s := laedt.nichtBereit(errors.New("code 241, geheim")); technisch.MatchString(s) {
		t.Errorf("Fehler der Datenbank beim Besucher: %s", s)
	}
}
