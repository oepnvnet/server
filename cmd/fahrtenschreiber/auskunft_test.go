package main

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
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
