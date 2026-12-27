package frische

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/gzip"
	"github.com/klauspost/compress/zstd"
)

var testDauern = Lebensdauern{Laufend: 10 * time.Second, LaufendVeraltet: 30 * time.Second, Abgeschlossen: 24 * time.Hour,
	AbgeschlossenAlt: 7 * 24 * time.Hour, GepacktSpeicherMB: 1}

func frage(t *testing.T, h http.Handler, methode, pfad string, kopf map[string]string) *http.Response {
	t.Helper()
	r := httptest.NewRequest(methode, pfad, nil)
	for k, v := range kopf {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Result()
}

func json(n int) string { return `{"x":"` + strings.Repeat("a", n) + `"}` }

func TestRouteOhneKlasseLaesstSichNichtAnmelden(t *testing.T) {
	m := NeuerMux(testDauern)
	defer func() {
		if recover() == nil {
			t.Fatal("eine Route ohne Klasse muss die Anmeldung abbrechen")
		}
	}()
	m.HandleFunc("GET /neu", 0, func(http.ResponseWriter, *http.Request) {})
}

func TestKlassenSetzenCacheControl(t *testing.T) {
	m := NeuerMux(testDauern)
	antwort := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("tag") == "alt" {
			Tag(w, true)
		}
		w.Header().Set("Cache-Control", "vom Handler")
		w.Write([]byte("ok"))
	}
	for _, x := range []struct {
		muster string
		k      Klasse
	}{{"GET /nie", Nie}, {"GET /privat", Privat}, {"GET /laufend", Laufend}, {"GET /tag", NachTag}, {"GET /datei", Datei}, {"GET /seite", Seite}, {"GET /stunde", Stunde}} {
		m.HandleFunc(x.muster, x.k, antwort)
	}
	m.HandleFunc("GET /fehler", Abgeschlossen, func(w http.ResponseWriter, r *http.Request) { http.Error(w, "kaputt", 500) })
	for pfad, soll := range map[string]string{
		"/nie": "no-store", "/privat": "private, no-store", "/laufend": "public, max-age=10, stale-while-revalidate=30",
		"/tag": "public, max-age=10, stale-while-revalidate=30", "/tag?tag=alt": "public, max-age=86400, stale-while-revalidate=604800",
		"/datei": "public, max-age=31536000, immutable", "/seite": "no-cache", "/stunde": "public, max-age=3600, stale-while-revalidate=3600",
		"/fehler": "no-store", "/gibtsnicht": "no-store",
	} {
		if r := frage(t, m, "GET", pfad, nil); r.Header.Get("Cache-Control") != soll {
			t.Errorf("%s: Cache-Control %q, soll %q", pfad, r.Header.Get("Cache-Control"), soll)
		}
	}
}

func TestETagUnd304(t *testing.T) {
	m := NeuerMux(testDauern)
	inhalt := json(10)
	m.HandleFunc("GET /a", Laufend, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(inhalt))
	})
	r := frage(t, m, "GET", "/a", nil)
	etag := r.Header.Get("ETag")
	if !strings.HasPrefix(etag, `"`) || strings.HasPrefix(etag, "W/") {
		t.Fatalf("starker ETag erwartet: %q", etag)
	}
	r = frage(t, m, "GET", "/a", map[string]string{"If-None-Match": etag})
	if r.StatusCode != 304 || r.Header.Get("ETag") != etag || r.Header.Get("Cache-Control") == "" {
		t.Fatalf("gleicher Stand: %d %q %q", r.StatusCode, r.Header.Get("ETag"), r.Header.Get("Cache-Control"))
	}
	if b, _ := io.ReadAll(r.Body); len(b) != 0 {
		t.Fatalf("304 ohne Inhalt: %q", b)
	}
	inhalt = json(11)
	if r = frage(t, m, "GET", "/a", map[string]string{"If-None-Match": etag}); r.StatusCode != 200 || r.Header.Get("ETag") == etag {
		t.Fatalf("neuer Stand: %d %q", r.StatusCode, r.Header.Get("ETag"))
	}
}

func TestPackenNachAcceptEncoding(t *testing.T) {
	m := NeuerMux(testDauern)
	inhalt := json(5000)
	m.HandleFunc("GET /a", Laufend, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Write([]byte(inhalt))
	})
	m.HandleFunc("GET /bild", Laufend, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write([]byte(inhalt))
	})
	auspacken := func(r *http.Response) string {
		var rd io.Reader = r.Body
		switch r.Header.Get("Content-Encoding") {
		case "gzip":
			g, err := gzip.NewReader(r.Body)
			if err != nil {
				t.Fatal(err)
			}
			rd = g
		case "zstd":
			z, err := zstd.NewReader(r.Body)
			if err != nil {
				t.Fatal(err)
			}
			defer z.Close()
			rd = z
		}
		b, _ := io.ReadAll(rd)
		return string(b)
	}
	etags := map[string]string{}
	for _, x := range []struct{ annahme, verfahren string }{{"gzip, deflate, br, zstd", "zstd"}, {"gzip", "gzip"}, {"", ""}, {"zstd;q=0, gzip", "gzip"}} {
		r := frage(t, m, "GET", "/a", map[string]string{"Accept-Encoding": x.annahme})
		if r.Header.Get("Content-Encoding") != x.verfahren || !strings.Contains(r.Header.Get("Vary"), "Accept-Encoding") {
			t.Fatalf("%q: Content-Encoding %q, Vary %q", x.annahme, r.Header.Get("Content-Encoding"), r.Header.Get("Vary"))
		}
		if auspacken(r) != inhalt {
			t.Fatalf("%q: Inhalt verändert", x.annahme)
		}
		etags[x.verfahren] = r.Header.Get("ETag")
	}
	if etags["gzip"] == etags["zstd"] || etags["gzip"] == etags[""] {
		t.Fatalf("jede gepackte Form braucht einen eigenen starken ETag: %v", etags)
	}
	// ein ETag der gzip-Form passt auch, wenn der Browser jetzt zstd annimmt
	if r := frage(t, m, "GET", "/a", map[string]string{"Accept-Encoding": "zstd", "If-None-Match": etags["gzip"]}); r.StatusCode != 304 {
		t.Fatalf("304 über alle Formen: %d", r.StatusCode)
	}
	if r := frage(t, m, "GET", "/bild", map[string]string{"Accept-Encoding": "gzip"}); r.Header.Get("Content-Encoding") != "" {
		t.Fatal("Bilder bleiben ungepackt")
	}
	// Die Glyphen der Karte (.pbf) kommen gepackt
	m.HandleFunc("GET /glyphen", Laufend, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.Write([]byte(inhalt))
	})
	if r := frage(t, m, "GET", "/glyphen", map[string]string{"Accept-Encoding": "gzip"}); r.Header.Get("Content-Encoding") != "gzip" || auspacken(r) != inhalt {
		t.Fatalf("Glyphen ungepackt: %q", r.Header.Get("Content-Encoding"))
	}
}

func TestVorabSpartDenHandler(t *testing.T) {
	m := NeuerMux(testDauern)
	gebaut, jetzt := 0, time.Unix(1_800_000_000, 0)
	m.HandleFunc("GET /tafel", NachTag, func(w http.ResponseWriter, r *http.Request) {
		if Vorab(w, r, "fahrplan 1, tag 7", jetzt) {
			return
		}
		gebaut++
		if r.URL.Query().Get("a") != "offen" {
			Fertig(w, jetzt)
		}
		w.Write([]byte(json(2000)))
	})
	r := frage(t, m, "GET", "/tafel?b=1&a=2", map[string]string{"Accept-Encoding": "gzip"})
	etag := r.Header.Get("ETag")
	if r.StatusCode != 200 || gebaut != 1 || !strings.HasPrefix(etag, `"v`) {
		t.Fatalf("erste Antwort: %d, gebaut %d, ETag %q", r.StatusCode, gebaut, etag)
	}
	r = frage(t, m, "GET", "/tafel?a=2&b=1", map[string]string{"Accept-Encoding": "gzip", "If-None-Match": etag})
	if r.StatusCode != 304 || gebaut != 1 || r.Header.Get("Cache-Control") != "public, max-age=86400, stale-while-revalidate=604800" {
		t.Fatalf("Stand bekannt: %d, gebaut %d, %q", r.StatusCode, gebaut, r.Header.Get("Cache-Control"))
	}
	if r = frage(t, m, "GET", "/tafel?a=3", map[string]string{"If-None-Match": etag}); r.StatusCode != 200 || gebaut != 2 {
		t.Fatalf("andere Frage: %d, gebaut %d", r.StatusCode, gebaut)
	}
	r = frage(t, m, "GET", "/tafel?a=offen", nil)
	if e, c := r.Header.Get("ETag"), r.Header.Get("Cache-Control"); strings.HasPrefix(e, `"v`) || e == "" || c != "public, max-age=10, stale-while-revalidate=30" {
		t.Fatalf("offener Tag: ETag %q, %q", e, c)
	}
	// „*“ passt auf jede Antwort. Ob sie endgültig ist, sagt erst die Rechnung
	r = frage(t, m, "GET", "/tafel?a=offen", map[string]string{"If-None-Match": "*"})
	if c := r.Header.Get("Cache-Control"); r.StatusCode != 304 || gebaut != 4 || c != "public, max-age=10, stale-while-revalidate=30" || r.Header.Get("ETag") == "*" {
		t.Fatalf("Stern: %d, gebaut %d, %q, ETag %q", r.StatusCode, gebaut, c, r.Header.Get("ETag"))
	}
	r = frage(t, m, "GET", "/tafel?a=2&b=1", map[string]string{"If-None-Match": `"fremd", ` + etag})
	if r.StatusCode != 304 || gebaut != 4 || r.Header.Get("ETag") != etag {
		t.Fatalf("mehrere bekannt: %d, gebaut %d, ETag %q statt %q", r.StatusCode, gebaut, r.Header.Get("ETag"), etag)
	}
}

// Der ETag aus dem Stand der Daten bestätigt eine Antwort höchstens eine Stunde nach ihrer Rechnung, gleich wie oft jemand fragt, und
// nicht jede Frage wechselt zur selben Zeit. Was älter ist als die laufende Stunde, bekommt den ETag aus dem Inhalt.
func TestVorabGiltEineStunde(t *testing.T) {
	beginn := time.Unix(1_800_000_000, 0)
	jetzt, seit := beginn, time.Duration(0)
	m := NeuerMux(testDauern)
	m.HandleFunc("GET /tafel", NachTag, func(w http.ResponseWriter, r *http.Request) {
		if !Vorab(w, r, "1", jetzt) {
			Fertig(w, jetzt.Add(-seit))
			w.Write([]byte("x"))
		}
	})
	wechsel := map[time.Duration]bool{}
	for i := range 20 {
		pfad := fmt.Sprint("/tafel?a=", i)
		jetzt = beginn
		etag := frage(t, m, "GET", pfad, nil).Header.Get("ETag")
		for jetzt.Sub(beginn) <= 2*time.Hour && frage(t, m, "GET", pfad, map[string]string{"If-None-Match": etag}).StatusCode == 304 {
			jetzt = jetzt.Add(time.Minute)
		}
		if wechsel[jetzt.Sub(beginn)] = true; jetzt.Sub(beginn) > time.Hour {
			t.Errorf("%s: bestätigt noch nach %v", pfad, jetzt.Sub(beginn)-time.Minute)
		}
	}
	if len(wechsel) < 10 {
		t.Errorf("20 Fragen wechseln zu nur %d Zeiten", len(wechsel))
	}
	seit = time.Hour
	if r := frage(t, m, "GET", "/tafel?a=1", nil); strings.HasPrefix(r.Header.Get("ETag"), `"v`) || !strings.Contains(r.Header.Get("Cache-Control"), "max-age=86400") {
		t.Errorf("ältere Rechnung: %s, %s", r.Header.Get("ETag"), r.Header.Get("Cache-Control"))
	}
}

func TestAbschnitteGehenDurch(t *testing.T) {
	m := NeuerMux(testDauern)
	m.HandleFunc("GET /fortschritt", Stunde, func(w http.ResponseWriter, r *http.Request) {
		Setze(w, Nie)
		w.Write([]byte("{\"schritt\":1}\n"))
		w.(http.Flusher).Flush()
		w.Write([]byte(json(3000)))
	})
	srv := httptest.NewServer(m)
	defer srv.Close()
	r, err := srv.Client().Get(srv.URL + "/fortschritt")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r.Body)
	if r.Header.Get("Cache-Control") != "no-store" || r.Header.Get("ETag") != "" || !bytes.HasPrefix(b, []byte("{\"schritt\":1}\n")) || len(b) < 3000 {
		t.Fatalf("Abschnitte: %q %q %d", r.Header.Get("Cache-Control"), r.Header.Get("ETag"), len(b))
	}
}

func TestPOSTOhneETag(t *testing.T) {
	m := NeuerMux(testDauern)
	m.HandleFunc("POST /frage", Minute, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(json(3000))) })
	r := frage(t, m, "POST", "/frage", map[string]string{"Accept-Encoding": "gzip"})
	if r.Header.Get("ETag") != "" || r.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("POST: ETag %q, Content-Encoding %q", r.Header.Get("ETag"), r.Header.Get("Content-Encoding"))
	}
}

func TestGepacktSpeicherBleibtInDerGrenze(t *testing.T) {
	g := neuerGepacktSpeicher(64 << 10)
	for i := range 200 {
		body := []byte(strings.Repeat(string(rune('a'+i%26)), 4000) + json(i))
		g.hole(`"`+strings.Repeat("x", i)+`"`, "gzip", body)
	}
	if g.bytes > 64<<10 || g.bytes <= 0 || g.liste.Len() != len(g.nach) {
		t.Fatalf("Speicher %d Bytes, %d Einträge, %d im Verzeichnis", g.bytes, g.liste.Len(), len(g.nach))
	}
}
