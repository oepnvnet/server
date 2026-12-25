package main

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/oepnvnet/server/internal/einstellungen"
)

// Ist die Adresse der Grenzen beim nächsten Start nicht erreichbar, gelten die abgelegten; ohne sie nennt ladeGebiete, was
// fehlt, und der Neuaufbau bricht ab, statt Tage ohne Orte abzuschließen (Prüfung vom 24.12.2026, Befund 17).
func TestGrenzenAusDerAblage(t *testing.T) {
	da := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !da {
			http.Error(w, "weg", http.StatusBadGateway)
			return
		}
		w.Write([]byte(`{"type":"FeatureCollection","features":[{"type":"Feature","properties":{"GEN":"Testdorf","AGS":"01234567"},
			"geometry":{"type":"Polygon","coordinates":[[[9,50],[11,50],[11,52],[9,52],[9,50]]]}}]}`))
	}))
	defer srv.Close()
	e := einstellungen.Vorgaben().Editor
	e.GrenzenURL, e.GemeindenURL, e.KreiseURL, e.GrenzenVersuche = srv.URL+"/l", srv.URL+"/g", "", 1
	log, ordner := slog.New(slog.DiscardHandler), t.TempDir()
	if _, fehlt := ladeGebiete(context.Background(), e, "", ordner, log); fehlt != nil {
		t.Fatalf("fehlt: %v", fehlt)
	}
	da = false
	if g, fehlt := ladeGebiete(context.Background(), e, "", ordner, log); fehlt != nil || g.Bestimme(51, 10).Gemeinde != "Testdorf" {
		t.Fatalf("aus der Ablage: fehlt %v, %+v", fehlt, g.Bestimme(51, 10))
	}
	if _, fehlt := ladeGebiete(context.Background(), e, "", t.TempDir(), log); !slices.Equal(fehlt, []string{"Landesgrenzen", "Gemeinden"}) {
		t.Fatalf("fehlt: %v", fehlt)
	}
}

// Niemand schreibt Fakten ohne Grenzen, auch nicht der letzte Lauf des Neuaufbaus, der ohne editor.bis_tag startet (zweite
// Prüfung vom 24.12.2026, Rest von Befund 17): Er wartet, bis sie da sind. Mit editor.bis_tag endet er mit einem Fehler.
func TestWarteAufGebiete(t *testing.T) {
	var abrufe atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if abrufe.Add(1) < 3 {
			http.Error(w, "weg", http.StatusBadGateway)
			return
		}
		w.Write([]byte(`{"type":"FeatureCollection","features":[{"type":"Feature","properties":{"GEN":"Testdorf","AGS":"01234567"},
			"geometry":{"type":"Polygon","coordinates":[[[9,50],[11,50],[11,52],[9,52],[9,50]]]}}]}`))
	}))
	defer srv.Close()
	e := einstellungen.Vorgaben().Editor
	e.GrenzenURL, e.GemeindenURL, e.KreiseURL, e.GrenzenVersuche, e.GrenzenPause = "", srv.URL, "", 1, 0
	log := slog.New(slog.DiscardHandler)
	e.BisTag = "2026-12-01"
	if _, err := warteAufGebiete(context.Background(), e, "", "", log); err == nil {
		t.Fatal("Neuaufbau ohne Grenzen: Fehler erwartet")
	}
	e.BisTag = ""
	g, err := warteAufGebiete(context.Background(), e, "", "", log)
	if err != nil || g.Bestimme(51, 10).Gemeinde != "Testdorf" || abrufe.Load() != 3 {
		t.Fatalf("nach %d Abrufen: %+v %v", abrufe.Load(), g.Bestimme(51, 10), err)
	}
}

// Ohne eigene Ziele misst die Auskunft auch Quellen, die ein anderer Sammler abruft (zweiter Stapel); mit Zielen meldet sie wie
// bisher nur aktive.
func TestStillstandswaechterMisstAuchFremdeQuellen(t *testing.T) {
	e := einstellungen.Vorgaben()
	e.Benachrichtigung.StillstandQuellen = []string{"iris", "fasta"}
	for ziel, soll := range map[string][]string{"": {"iris", "fasta"}, "ntfy:https://ntfy.example.org/x": {"iris"}} {
		if ziel != "" {
			e.Benachrichtigung.Ziele = []string{ziel}
		} else {
			e.Benachrichtigung.Ziele = nil
		}
		w, err := stillstandswaechter(e, func(string) string { return "" }, slog.New(slog.DiscardHandler), nil)
		if err != nil || !slices.Equal(w.Quellen, soll) {
			t.Errorf("Ziel %q: %v %v, erwartet %v", ziel, w.Quellen, err, soll)
		}
	}
}
