package rekonstruktion

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

// Reisezeiten als Auftrag: Abschnitte mit weiter/auftrag, Grenze gleichzeitiger Rechnungen, Weiterrechnen nach
// Abbruch der Verbindung (Einstellungen mit anderen Werten als die Vorgabe).
func TestReiseAuftrag(t *testing.T) {
	p := testPlan(t)
	e := testEinstellungen()
	e.ReiseZeitenMaxTage, e.ReiseZeitenAuftraege, e.ReiseZeitenAbschnitt = 2, 1, einstellungen.Dauer(20*time.Millisecond)
	a, _ := NeueAuskunft(e, &testQuelle{p: p}, NeueGeo("http://127.0.0.1:1", "", "test", time.Second), slog.New(slog.NewTextHandler(io.Discard, nil)))
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 12, 0)+86400, 0) }
	if err := a.Aktualisiere(context.Background()); err != nil {
		t.Fatal(err)
	}
	hole := func(url string) (int, string) {
		w := httptest.NewRecorder()
		a.OeffentlicherHandler().ServeHTTP(w, httptest.NewRequest("GET", url, nil))
		return w.Code, w.Body.String()
	}

	// ein laufender Auftrag, der noch nichts Fertiges hat: Abschnitt endet mit weiter
	x := &reiseAuftrag{id: "7", neu: make(chan struct{})}
	x.zeile(ReiseSchritt{Text: "eins"})
	x.zeile(ReiseSchritt{Text: "zwei"})
	a.auftraege.m = map[string]*reiseAuftrag{"halt:x|halt:y|7|9|alle": x}
	code, s := hole("/reise/zeiten?von=halt:X&nach=halt:Y&von_h=7&bis_h=9&fortschritt=1")
	if code != 200 || !strings.Contains(s, `"eins"`) || !strings.Contains(s, `"zwei"`) || !strings.HasSuffix(strings.TrimSpace(s), `{"auftrag":"7","weiter":2}`) {
		t.Fatalf("erster Abschnitt: %d %s", code, s)
	}
	code, s = hole("/reise/zeiten?von=halt:X&nach=halt:Y&von_h=7&bis_h=9&fortschritt=1&ab=2&auftrag=7")
	if strings.Contains(s, "eins") || !strings.Contains(s, `"weiter":2`) {
		t.Fatalf("Fortsetzung ohne Neues: %d %s", code, s)
	}
	// Grenze: der laufende Auftrag belegt den einzigen Platz
	code, s = hole("/reise/zeiten?von=halt:A&nach=halt:D&von_h=7&bis_h=9&fortschritt=1")
	if code != 503 || !strings.Contains(s, "ausgelastet") {
		t.Fatalf("ausgelastet: %d %s", code, s)
	}
	x.beende(&Reisezeiten{RasterMin: 15}, nil, nil, a.jetzt())
	code, s = hole("/reise/zeiten?von=halt:X&nach=halt:Y&von_h=7&bis_h=9&fortschritt=1&ab=2&auftrag=7")
	if !strings.Contains(s, `{"ergebnis":`) || strings.Contains(s, "weiter") {
		t.Fatalf("fertig: %d %s", code, s)
	}

	// Verbindung bricht sofort ab: die Rechnung läuft weiter, die nächste Anfrage bekommt das Ergebnis
	ctx, abbruch := context.WithCancel(context.Background())
	abbruch()
	w := httptest.NewRecorder()
	a.OeffentlicherHandler().ServeHTTP(w, httptest.NewRequest("GET", "/reise/zeiten?von=halt:A&nach=halt:D&von_h=7&bis_h=9&fortschritt=1", nil).WithContext(ctx))
	a.auftraege.mu.Lock()
	y := a.auftraege.m["halt:a|halt:d|7|9|alle"]
	a.auftraege.mu.Unlock()
	if y == nil {
		t.Fatal("kein Auftrag angelegt")
	}
	if ant, err := y.warte(context.Background()); err != nil || len(ant.Abfahrten) == 0 {
		t.Fatalf("nach Abbruch: %v %v", ant, err)
	}
	code, s = hole("/reise/zeiten?von=halt:A&nach=halt:D&von_h=7&bis_h=9")
	if code != 200 || !strings.Contains(s, `"abfahrten"`) {
		t.Fatalf("Ergebnis nach Abbruch: %d %s", code, s[:min(len(s), 300)])
	}
}
