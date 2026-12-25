package abruf

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var ctx = context.Background()

func client(max int64) *Client {
	return NeuerClient(5*time.Second, max, "test/1", ZugaengeAusUmgebung(func(k string) string {
		return map[string]string{"DB_CLIENT_ID": "id-123", "DB_API_KEY": "key-456"}[k]
	}))
}

func alsFehler(t *testing.T, err error) *Fehler {
	t.Helper()
	var f *Fehler
	if !errors.As(err, &f) {
		t.Fatalf("erwartet *Fehler, bekam %T: %v", err, err)
	}
	return f
}

func TestETagFuehrtZuUnveraendert(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		w.Write([]byte("inhalt"))
	}))
	defer srv.Close()
	c := client(1 << 20)
	a := Anfrage{Strom: "s", URL: srv.URL}
	e1, err := c.Hole(ctx, a)
	if err != nil || e1.Status != 200 || string(e1.Inhalt) != "inhalt" || e1.Meta["etag"] != `"v1"` || e1.Meta["url"] != srv.URL {
		t.Fatalf("erster Abruf: %+v, %v", e1, err)
	}
	e2, err := c.Hole(ctx, a)
	if err != nil || !e2.Unveraendert || e2.Status != 304 {
		t.Fatalf("zweiter Abruf: %+v, %v", e2, err)
	}
	e3, err := c.Hole(ctx, Anfrage{Strom: "anderer", URL: srv.URL})
	if err != nil || e3.Unveraendert {
		t.Fatalf("ETag gilt je Strom, anderer Strom bekam %+v, %v", e3, err)
	}
}

func TestZugangUndNutzeragent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("DB-Client-Id") != "id-123" || r.Header.Get("DB-Api-Key") != "key-456" || r.Header.Get("User-Agent") != "test/1" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Write([]byte("ok"))
	}))
	defer srv.Close()
	if _, err := client(1<<20).Hole(ctx, Anfrage{Strom: "s", URL: srv.URL, Zugang: "db"}); err != nil {
		t.Fatal(err)
	}
	_, err := client(1<<20).Hole(ctx, Anfrage{Strom: "s", URL: srv.URL})
	if f := alsFehler(t, err); f.Art != FehlerAbgelehnt || !strings.Contains(f.Meldung, "DB_API_KEY") || f.Wiederholbar() {
		t.Fatalf("ohne Zugang: %+v", f)
	}
	_, err = client(1<<20).Hole(ctx, Anfrage{Strom: "s", URL: srv.URL, Zugang: "vbb"})
	if f := alsFehler(t, err); f.Art != FehlerAnfrage {
		t.Fatalf("unbekannter Zugang: %+v", f)
	}
}

func TestKontingentMitRetryAfter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
		w.Write([]byte("zu viele"))
	}))
	defer srv.Close()
	_, err := client(1<<20).Hole(ctx, Anfrage{Strom: "s", URL: srv.URL})
	f := alsFehler(t, err)
	if f.Art != FehlerKontingent || f.WiederholenNach != 120*time.Second || f.Status != 429 || string(f.Inhalt) != "zu viele" {
		t.Fatalf("429: %+v", f)
	}
}

func TestServerfehlerIstWiederholbar(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }))
	defer srv.Close()
	_, err := client(1<<20).Hole(ctx, Anfrage{Strom: "s", URL: srv.URL})
	if f := alsFehler(t, err); f.Art != FehlerServer || !f.Wiederholbar() || f.Status != 503 {
		t.Fatalf("503: %+v", f)
	}
}

func TestNichtGefundenIstAnfragefehler(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	_, err := client(1<<20).Hole(ctx, Anfrage{Strom: "s", URL: srv.URL})
	if f := alsFehler(t, err); f.Art != FehlerAnfrage || f.Wiederholbar() {
		t.Fatalf("404: %+v", f)
	}
}

func TestZuGrosseAntwort(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(strings.Repeat("x", 20))) }))
	defer srv.Close()
	_, err := client(10).Hole(ctx, Anfrage{Strom: "s", URL: srv.URL})
	if f := alsFehler(t, err); f.Art != FehlerZuGross || !strings.Contains(f.Meldung, "abruf.max_antwort_groesse") {
		t.Fatalf("zu groß: %+v", f)
	}
}

// Die Grenze der Quelle geht vor, nach oben wie nach unten, mit und ohne gemeldete Länge. Meldet der Anbieter eine zu große
// Länge, liest der Abruf den Inhalt gar nicht erst.
func TestGrenzeDerQuelle(t *testing.T) {
	gemeldet := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !gemeldet {
			w.(http.Flusher).Flush() // ohne Content-Length
		}
		w.Write([]byte(strings.Repeat("x", 20)))
	}))
	defer srv.Close()
	for _, gemeldet = range []bool{true, false} {
		if e, err := client(10).Hole(ctx, Anfrage{Strom: "s", URL: srv.URL, MaxGroesse: 20}); err != nil || len(e.Inhalt) != 20 {
			t.Fatalf("genau an der Grenze der Quelle (Länge gemeldet: %v): %d Byte, %v", gemeldet, len(e.Inhalt), err)
		}
		_, err := client(1<<20).Hole(ctx, Anfrage{Strom: "s", URL: srv.URL, MaxGroesse: 19})
		if f := alsFehler(t, err); f.Art != FehlerZuGross {
			t.Fatalf("über der Grenze der Quelle (Länge gemeldet: %v): %+v", gemeldet, f)
		}
	}
	// ein bekannter Strom, der knapp unter der Grenze lag, bekommt den Puffer gleich ganz
	c := client(100)
	for range 2 {
		if e, err := c.Hole(ctx, Anfrage{Strom: "s", URL: srv.URL, MaxGroesse: 25}); err != nil || len(e.Inhalt) != 20 {
			t.Fatalf("zweiter Abruf: %d Byte, %v", len(e.Inhalt), err)
		}
	}
}

func TestNetzfehler(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	_, err := client(1<<20).Hole(ctx, Anfrage{Strom: "s", URL: url})
	if f := alsFehler(t, err); f.Art != FehlerNetz || !f.Wiederholbar() {
		t.Fatalf("Netz: %+v", f)
	}
}
