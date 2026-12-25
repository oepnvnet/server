package abruf

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestZustandUeberlebtNeustart(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") == `"v7"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v7"`)
		w.Write(make([]byte, 5000))
	}))
	defer srv.Close()
	a := Anfrage{Strom: "feed", URL: srv.URL}

	c1 := client(1 << 20)
	if _, err := c1.Hole(ctx, a); err != nil {
		t.Fatal(err)
	}
	z := c1.Zustand()
	if z["feed"].ETag != `"v7"` || z["feed"].Groesse != 5000 || z["feed"].LetzterErfolg.IsZero() {
		t.Fatalf("Zustand nach erstem Abruf: %+v", z["feed"])
	}

	pfad := filepath.Join(t.TempDir(), "zustand", "abruf.json")
	if err := SichereZustand(pfad, z); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pfad + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("Zwischendatei blieb liegen")
	}
	geladen, err := LadeZustand(pfad)
	if err != nil {
		t.Fatal(err)
	}

	c2 := client(1 << 20)
	c2.SetzeZustand(geladen)
	e, err := c2.Hole(ctx, a)
	if err != nil || !e.Unveraendert {
		t.Fatalf("nach Neustart erwartet 304 dank gespeichertem ETag, bekam %+v, %v", e, err)
	}
	if !c2.Zustand()["feed"].LetzterErfolg.After(z["feed"].LetzterErfolg) && !c2.Zustand()["feed"].LetzterErfolg.Equal(z["feed"].LetzterErfolg) {
		t.Fatal("304 soll den Zeitpunkt des letzten Erfolgs fortschreiben")
	}
}

func TestGleicherInhaltUeberNeustart(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("fahrplan")) }))
	defer srv.Close()
	a := Anfrage{Strom: "zip", URL: srv.URL}
	c1 := client(1 << 20)
	e, _ := c1.Hole(ctx, a)
	if c1.GleicherInhalt("zip", e.Inhalt) || !c1.GleicherInhalt("zip", e.Inhalt) || c1.GleicherInhalt("anderer", e.Inhalt) {
		t.Fatal("erste Antwort neu, zweite gleich, anderer Strom neu erwartet")
	}
	pfad := filepath.Join(t.TempDir(), "abruf.json")
	if err := SichereZustand(pfad, c1.Zustand()); err != nil {
		t.Fatal(err)
	}
	geladen, _ := LadeZustand(pfad)
	c2 := client(1 << 20)
	c2.SetzeZustand(geladen)
	e, _ = c2.Hole(ctx, a) // ein neuer Abruf behält den gemerkten Inhalt
	if !c2.GleicherInhalt("zip", e.Inhalt) || c2.GleicherInhalt("zip", []byte("neu")) {
		t.Fatal("nach Neustart: gleicher Inhalt erkannt, geänderter Inhalt neu erwartet")
	}
}

func TestLadeZustandOhneDatei(t *testing.T) {
	z, err := LadeZustand(filepath.Join(t.TempDir(), "fehlt.json"))
	if err != nil || len(z) != 0 {
		t.Fatalf("fehlende Datei soll leeren Zustand ohne Fehler liefern: %v", err)
	}
}

func TestKaputteZustandsdatei(t *testing.T) {
	pfad := filepath.Join(t.TempDir(), "abruf.json")
	os.WriteFile(pfad, []byte("{kaputt"), 0o644)
	if _, err := LadeZustand(pfad); err == nil {
		t.Fatal("kaputte Datei soll einen verständlichen Fehler liefern")
	}
}

func TestUnbedingtFragtOhneETag(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") != "" {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"x"`)
		w.Write([]byte("voll"))
	}))
	defer srv.Close()
	c := client(1 << 20)
	c.SetzeZustand(map[string]StromZustand{"s": {ETag: `"x"`}})
	e, err := c.Hole(ctx, Anfrage{Strom: "s", URL: srv.URL, Unbedingt: true})
	if err != nil || e.Unveraendert || string(e.Inhalt) != "voll" {
		t.Fatalf("Unbedingt soll den vollen Inhalt holen: %+v, %v", e, err)
	}
}

func TestLetzterVersuchAuchBeiFehler(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	c := client(1 << 20)
	if !c.LetzterVersuch("x").IsZero() {
		t.Fatal("ohne Abruf erwartet Nullzeit")
	}
	c.Hole(ctx, Anfrage{Strom: "x", URL: srv.URL})
	if c.LetzterVersuch("x").IsZero() || c.Erfolgreich("x") {
		t.Fatal("ein 404 soll den Versuch vermerken, aber keinen Erfolg")
	}
}

func TestMerkeUeberlebtNeustart(t *testing.T) {
	alt, erfolg := time.Now().Add(-100*time.Hour), time.Date(2026, 12, 22, 5, 0, 0, 0, time.UTC)
	c1 := client(1 << 20)
	c1.SetzeZustand(map[string]StromZustand{"vergessen": {LetzterErfolg: alt, LetzterVersuch: alt}, "gemerkt": {LetzterErfolg: alt, LetzterVersuch: alt}})
	c1.Merke("gemerkt", erfolg)
	c1.BeschneideZustand(time.Now().Add(-48 * time.Hour))
	pfad := filepath.Join(t.TempDir(), "abruf.json")
	if err := SichereZustand(pfad, c1.Zustand()); err != nil {
		t.Fatal(err)
	}
	geladen, _ := LadeZustand(pfad)
	c2 := client(1 << 20)
	c2.SetzeZustand(geladen)
	if !c2.Strom("gemerkt").LetzterErfolg.Equal(erfolg) || !c2.Strom("vergessen").LetzterErfolg.IsZero() {
		t.Fatalf("%+v", geladen)
	}
}
