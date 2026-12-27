package sperre

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func still() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func optionen(t *testing.T, mod func(*Optionen)) *Sperre {
	t.Helper()
	o := Optionen{Laender: []string{"xx"}, Auffrischen: time.Hour, Wiederholen: time.Minute, Zeitlimit: 2 * time.Second, MaxBytes: 1 << 20,
		IPKopf: "X-Test-Ip", Text: "Gesperrt aus {land}."}
	if mod != nil {
		mod(&o)
	}
	s, err := Neu(o, still())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func setze(s *Sperre, land, fam, text string) {
	netze, err := leseListe(strings.NewReader(text), s.o.MaxBytes)
	if err != nil {
		panic(err)
	}
	s.mu.Lock()
	s.listen[land+"/"+fam] = &liste{netze: netze, stand: time.Now()}
	s.baue()
	s.mu.Unlock()
}

// Netze in IPv4 und IPv6 treffen an den Grenzen, daneben nicht; zugeordnete IPv4-Adressen zählen als IPv4.
func TestGesperrtGrenzen(t *testing.T) {
	s := optionen(t, nil)
	setze(s, "xx", "4", "# Kopf\n1.0.1.0/24\n1.0.2.0/23\n9.9.9.9\n\n8.8.8.0/24\n")
	setze(s, "xx", "6", "2001:250::/32\n")
	for adresse, soll := range map[string]bool{
		"1.0.1.0": true, "1.0.1.255": true, "1.0.0.255": false, "1.0.2.0": true, "1.0.3.255": true, "1.0.4.0": false,
		"9.9.9.9": true, "9.9.9.10": false, "8.8.8.200": true, "::ffff:1.0.1.7": true,
		"2001:250::1": true, "2001:250:ffff::": true, "2001:251::": false, "2001:24f:ffff:ffff::": false,
		"": false, "kein": false,
	} {
		if _, ok := s.Gesperrt(adresse); ok != soll {
			t.Errorf("%q: gesperrt %v, soll %v", adresse, ok, soll)
		}
	}
	if land, _ := s.Gesperrt("1.0.1.1"); land != "xx" {
		t.Fatalf("Land: %q", land)
	}
}

// Überlappende und aneinanderstoßende Netze werden zusammengelegt; ein Netz über den ganzen Bereich stört nicht.
func TestZusammenlegen(t *testing.T) {
	s := optionen(t, nil)
	setze(s, "xx", "4", "10.0.0.0/8\n10.1.0.0/16\n11.0.0.0/8\n0.0.0.0/1\n200.0.0.0/8\n")
	for a, soll := range map[string]bool{"10.5.5.5": true, "11.255.255.255": true, "12.0.0.0": true, "127.255.255.255": true, "128.0.0.0": false, "200.1.1.1": true, "199.1.1.1": false} {
		if _, ok := s.Gesperrt(a); ok != soll {
			t.Errorf("%s: %v", a, ok)
		}
	}
}

func TestAusnahmen(t *testing.T) {
	s := optionen(t, func(o *Optionen) { o.Ausnahmen = []string{"1.0.1.5", "1.0.2.0/25", "2001:250::7"} })
	setze(s, "xx", "4", "1.0.0.0/16\n")
	setze(s, "xx", "6", "2001:250::/32\n")
	for a, soll := range map[string]bool{"1.0.1.5": false, "1.0.1.6": true, "1.0.2.100": false, "1.0.2.200": true, "2001:250::7": false, "2001:250::8": true} {
		if _, ok := s.Gesperrt(a); ok != soll {
			t.Errorf("%s: %v", a, ok)
		}
	}
	if _, err := Neu(Optionen{Laender: []string{"xx"}, Ausnahmen: []string{"keine Adresse"}}, still()); err == nil || !strings.Contains(err.Error(), "auskunft.sperr_ausnahmen") {
		t.Fatalf("Ausnahme ungültig: %v", err)
	}
}

func TestListeLesen(t *testing.T) {
	if _, err := leseListe(strings.NewReader("<html><body>Fehler</body></html>\nnoch eine Zeile\n"), 1<<20); err == nil {
		t.Fatal("eine Fehlerseite ist keine Liste")
	}
	if _, err := leseListe(strings.NewReader("\n# leer\n"), 1<<20); err == nil {
		t.Fatal("leere Liste")
	}
	if _, err := leseListe(strings.NewReader(strings.Repeat("1.2.3.0/24\n", 100)), 200); err == nil || !strings.Contains(err.Error(), "größer") {
		t.Fatalf("zu groß: %v", err)
	}
	n, err := leseListe(strings.NewReader("1.2.3.0/24\n1.2.4.0/24\nkaputt\n"+strings.Repeat("5.5.5.0/24\n", 40)), 1<<20)
	if err != nil || len(n) != 42 {
		t.Fatalf("vereinzelte schlechte Zeilen sind erlaubt: %d %v", len(n), err)
	}
}

// Gesperrte Adressen bekommen 403 mit dem Text und dem Land, andere gehen durch; ohne Kopf zählt die Verbindung.
func TestHandler(t *testing.T) {
	s := optionen(t, func(o *Optionen) { o.Text = "Von hier ({land}) gesperrt." })
	setze(s, "xx", "4", "7.7.7.0/24\n")
	drin := 0
	h := s.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { drin++; io.WriteString(w, "ok") }))
	anfrage := func(kopf, verbindung, methode string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(methode, "/karte", nil)
		r.RemoteAddr = verbindung
		if kopf != "" {
			r.Header.Set("X-Test-Ip", kopf)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := anfrage("7.7.7.9, 3.3.3.3", "10.0.0.1:5000", "GET"); w.Code != 403 || w.Body.String() != "Von hier (XX) gesperrt." || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("gesperrt: %d %q %v", w.Code, w.Body.String(), w.Header())
	}
	if w := anfrage("7.7.7.9", "10.0.0.1:5000", "HEAD"); w.Code != 403 || w.Body.Len() != 0 {
		t.Fatalf("HEAD: %d %q", w.Code, w.Body.String())
	}
	if w := anfrage("3.3.3.3", "7.7.7.9:5000", "GET"); w.Code != 200 || w.Body.String() != "ok" {
		t.Fatalf("der Kopf gilt vor der Verbindung: %d", w.Code)
	}
	if w := anfrage("", "7.7.7.9:5000", "GET"); w.Code != 403 {
		t.Fatalf("Verbindung ohne Kopf: %d", w.Code)
	}
	if drin != 1 {
		t.Fatalf("durchgelassen: %d", drin)
	}
	s2 := optionen(t, func(o *Optionen) { o.IPKopf = "" })
	setze(s2, "xx", "4", "7.7.7.0/24\n")
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "7.7.7.1:1"
	r.Header.Set("X-Test-Ip", "3.3.3.3")
	if a := s2.Adresse(r); a != "7.7.7.1" {
		t.Fatalf("ohne Kopfname: %q", a)
	}
}

// Die Listen kommen von der Quelle, werden im Ordner abgelegt und bleiben bei einem Ausfall der Quelle gültig; nach einem
// Neustart gilt der Zwischenspeicher sofort.
func TestAktualisiereUndZwischenspeicher(t *testing.T) {
	var aus atomic.Bool
	var abrufe atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		abrufe.Add(1)
		if aus.Load() {
			http.Error(w, "kaputt", 500)
			return
		}
		switch r.URL.Path {
		case "/v4/xx.zone":
			io.WriteString(w, "4.4.0.0/16\n")
		case "/v6/xx.zone":
			io.WriteString(w, "2a00:1::/32\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	ordner := filepath.Join(t.TempDir(), "sperre")
	mod := func(o *Optionen) {
		o.Ordner, o.QuelleV4, o.QuelleV6 = ordner, srv.URL+"/v4/{land}.zone", srv.URL+"/v6/{land}.zone"
		o.Auffrischen, o.Wiederholen = 50*time.Millisecond, 30*time.Millisecond
	}
	s := optionen(t, mod)
	warte := s.Aktualisiere(context.Background())
	if _, ok := s.Gesperrt("4.4.1.1"); !ok {
		t.Fatal("IPv4 nicht geladen")
	}
	if _, ok := s.Gesperrt("2a00:1::5"); !ok {
		t.Fatal("IPv6 nicht geladen")
	}
	if warte <= 0 || warte > 50*time.Millisecond {
		t.Fatalf("Wartezeit bis zum nächsten Abruf: %v", warte)
	}
	if b, err := os.ReadFile(filepath.Join(ordner, "xx-v4.zone")); err != nil || !strings.Contains(string(b), "4.4.0.0/16") {
		t.Fatalf("Zwischenspeicher: %v %q", err, b)
	}
	// Ausfall nach Ablauf: die alte Liste gilt weiter, der nächste Versuch kommt nach der Wiederholzeit
	aus.Store(true)
	time.Sleep(70 * time.Millisecond)
	if w := s.Aktualisiere(context.Background()); w != 30*time.Millisecond {
		t.Fatalf("Wiederholzeit: %v", w)
	}
	if _, ok := s.Gesperrt("4.4.1.1"); !ok {
		t.Fatal("die alte Liste muss gelten")
	}
	// Neustart bei ausgefallener Quelle: der Zwischenspeicher sperrt sofort
	s2 := optionen(t, mod)
	s2.LadeZwischenspeicher()
	if _, ok := s2.Gesperrt("4.4.200.1"); !ok {
		t.Fatal("Zwischenspeicher nicht gelesen")
	}
	// Die Quelle liefert eine Fehlerseite: sie ersetzt die Liste nicht
	aus.Store(false)
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "<html>Wartung</html>") }))
	defer srv2.Close()
	s3 := optionen(t, func(o *Optionen) {
		mod(o)
		o.QuelleV4, o.QuelleV6 = srv2.URL+"/{land}", srv2.URL+"/{land}"
	})
	s3.LadeZwischenspeicher()
	time.Sleep(70 * time.Millisecond)
	s3.Aktualisiere(context.Background())
	if _, ok := s3.Gesperrt("4.4.200.1"); !ok {
		t.Fatal("eine Fehlerseite darf die Liste nicht ersetzen")
	}
}

// Mehrere Länder, eigene Netze je Land.
func TestMehrereLaender(t *testing.T) {
	s := optionen(t, func(o *Optionen) { o.Laender = []string{"aa", "bb"} })
	setze(s, "aa", "4", "1.1.0.0/16\n")
	setze(s, "bb", "4", "2.2.0.0/16\n")
	if l, _ := s.Gesperrt("2.2.2.2"); l != "bb" {
		t.Fatalf("Land: %q", l)
	}
	if l, _ := s.Gesperrt("1.1.2.2"); l != "aa" {
		t.Fatalf("Land: %q", l)
	}
	if _, err := Neu(Optionen{}, still()); err == nil {
		t.Fatal("ohne Land keine Sperre")
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Stürzt das Laden einer Liste ab, lädt der nächste Durchlauf sie, und Anfragen kommen durch.
func TestLaufNachAbsturz(t *testing.T) {
	var abrufe atomic.Int32
	s := optionen(t, func(o *Optionen) {
		o.QuelleV4, o.QuelleV6, o.Wiederholen = "http://liste.test/4", "http://liste.test/6", time.Millisecond
		o.Client = &http.Client{Transport: transport(func(*http.Request) (*http.Response, error) {
			if abrufe.Add(1) <= 2 {
				panic("kaputt")
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("1.0.1.0/24\n"))}, nil
		})}
	})
	ctx, stop := context.WithCancel(context.Background())
	fertig := make(chan struct{})
	go func() { defer close(fertig); s.Lauf(ctx) }()
	for ende := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		if _, ok := s.Gesperrt("1.0.1.7"); ok {
			break
		}
		if time.Now().After(ende) {
			t.Fatal("die Liste kommt nie an")
		}
	}
	stop()
	<-fertig
}
