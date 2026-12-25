package status

import (
	"context"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/rohspeicher"
)

var start = time.Date(2026, 10, 5, 10, 0, 0, 0, time.UTC)

type meldung struct {
	titel, text string
	dringend    bool
}

func neu(t *testing.T, sperre time.Duration) (*Zustand, *[]meldung, *prometheus.Registry) {
	t.Helper()
	var m []meldung
	reg := prometheus.NewRegistry()
	z := NeuerZustand(start, map[string]time.Duration{"a": 10 * time.Second}, func(titel, text string, dringend bool) {
		m = append(m, meldung{titel, text, dringend})
	}, sperre, reg)
	return z, &m, reg
}

func TestGesundheit(t *testing.T) {
	z, _, _ := neu(t, time.Hour)
	if ok, p := z.Gesund(start.Add(20*time.Second), 3); !ok {
		t.Fatalf("kurz nach dem Start gesund erwartet: %v", p)
	}
	ok, p := z.Gesund(start.Add(31*time.Second), 3)
	if ok || len(p) != 1 || !strings.Contains(p[0], "a:") || !strings.Contains(p[0], "kein erfolgreicher Abruf") {
		t.Fatalf("ohne Erfolg ungesund erwartet: %v", p)
	}
	z.Abruf("a", rohspeicher.Statistik{}, true, "", start.Add(40*time.Second))
	if ok, p := z.Gesund(start.Add(50*time.Second), 3); !ok {
		t.Fatalf("nach Erfolg gesund erwartet: %v", p)
	}
	z.Luecke("a", true, "Netz weg", start.Add(55*time.Second))
	if ok, p := z.Gesund(start.Add(56*time.Second), 3); ok || !strings.Contains(strings.Join(p, " "), "Lücke") {
		t.Fatalf("offene Lücke soll ungesund sein: %v", p)
	}
	if ok, _ := z.Gesund(start.Add(56*time.Second), 10); ok {
		t.Fatal("offene Lücke bleibt auch mit größerem Faktor ungesund")
	}
}

func TestMeldungenMitSperre(t *testing.T) {
	z, m, _ := neu(t, time.Hour)
	z.Luecke("a", true, "Netz weg", start)
	z.Luecke("a", false, "", start.Add(time.Minute))
	z.Luecke("a", true, "Netz weg", start.Add(2*time.Minute))
	z.Luecke("a", false, "", start.Add(3*time.Minute))
	z.Luecke("a", true, "Netz weg", start.Add(2*time.Hour))
	if len(*m) != 3 {
		t.Fatalf("erwartet 3 Meldungen (Sperre 1h), bekam %d: %+v", len(*m), *m)
	}
	if !strings.Contains((*m)[0].titel, "Lücke bei a") || !strings.Contains((*m)[1].titel, "a läuft wieder") {
		t.Fatalf("Titel: %+v", *m)
	}
}

func TestSpeicherStufen(t *testing.T) {
	for _, f := range []struct {
		p    float64
		want int
	}{{69.9, 0}, {70, 1}, {79.9, 1}, {80, 2}} {
		if got := Stufe(f.p, 70, 80); got != f.want {
			t.Errorf("Stufe(%.1f, 70, 80) = %d, erwartet %d", f.p, got, f.want)
		}
	}
	z, m, _ := neu(t, time.Hour)
	z.Speicher(72, 1, start)
	z.Speicher(73, 1, start.Add(time.Minute))
	z.Speicher(91, 2, start.Add(2*time.Minute))
	if len(*m) != 2 || (*m)[0].dringend || !(*m)[1].dringend || !strings.Contains((*m)[1].text, "91.0 %") {
		t.Fatalf("Meldungen: %+v", *m)
	}
}

func TestHealthUndMetriken(t *testing.T) {
	z, _, reg := neu(t, time.Hour)
	jetzt := start.Add(time.Hour)
	h := Handler(z, 3, func() time.Time { return jetzt }, reg, false)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/health", nil))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "a:") {
		t.Fatalf("/health ohne Erfolg: %d %s", rec.Code, rec.Body)
	}

	z.Abruf("a", rohspeicher.Statistik{RohBytes: 100, GespeichertBytes: 10}, true, "", jetzt)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/health nach Erfolg: %d %s", rec.Code, rec.Body)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	for _, s := range []string{`fahrtenschreiber_abrufe_gesamt{ergebnis="erfolg",quelle="a"} 1`, `fahrtenschreiber_bytes_roh_gesamt{quelle="a"} 100`} {
		if !strings.Contains(rec.Body.String(), s) {
			t.Errorf("/metrics enthält %q nicht", s)
		}
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<td>a</td>") {
		t.Fatalf("Statusseite: %d", rec.Code)
	}
}

func TestNtfy(t *testing.T) {
	var titel, prio, text string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		titel, _ = new(mime.WordDecoder).DecodeHeader(r.Header.Get("Title"))
		prio = r.Header.Get("Priority")
		b, _ := io.ReadAll(r.Body)
		text = string(b)
	}))
	defer srv.Close()
	m, err := BaueMelder(einstellungen.Benachrichtigung{Ziele: []string{"ntfy:" + srv.URL + "/thema"}}, func(string) string { return "" }, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Melde(context.Background(), "Lücke bei a", "Netz weg", true); err != nil {
		t.Fatal(err)
	}
	if titel != "Lücke bei a" || prio != "high" || text != "Netz weg" {
		t.Fatalf("Titel %q, Priorität %q, Text %q", titel, prio, text)
	}
}

func TestBaueMelderUnbekanntesZiel(t *testing.T) {
	_, err := BaueMelder(einstellungen.Benachrichtigung{Ziele: []string{"telegram:1"}}, func(string) string { return "" }, http.DefaultClient)
	if err == nil || !strings.Contains(err.Error(), "Erlaubt sind") {
		t.Fatalf("erwartet verständlichen Fehler, bekam %v", err)
	}
}

// /debug/pprof/ gibt es nur mit status.profil; ohne antwortet die Statusseite dort 404.
func TestProfilNurEingeschaltet(t *testing.T) {
	z, _, reg := neu(t, time.Hour)
	jetzt := func() time.Time { return start }
	for _, profil := range []bool{false, true} {
		h := Handler(z, 3, jetzt, reg, profil)
		for _, pfad := range []string{"/debug/pprof/", "/debug/pprof/heap", "/debug/pprof/goroutine?debug=1"} {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest("GET", pfad, nil))
			if erwartet := map[bool]int{false: http.StatusNotFound, true: http.StatusOK}[profil]; rec.Code != erwartet {
				t.Fatalf("profil = %v, %s: %d, erwartet %d", profil, pfad, rec.Code, erwartet)
			}
		}
	}
}

// Ein Mailserver, der annimmt und dann schweigt, darf den Meldenden nicht festhalten.
func TestMailGibtAuf(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ctx, stop := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer stop()
	fertig := make(chan error, 1)
	go func() {
		fertig <- Mail{Server: l.Addr().String(), Absender: "a@example.org", An: "b@example.org"}.Melde(ctx, "t", "x", false)
	}()
	select {
	case err := <-fertig:
		if err == nil {
			t.Fatal("ohne Antwort des Servers gilt die Mail als verschickt")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("wartet auf einen Server, der schweigt")
	}
}
