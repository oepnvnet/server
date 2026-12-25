package rekonstruktion

import (
	"context"
	"errors"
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

// Fragt niemand mehr nach einer Rechnung, endet sie nach auskunft.reise_zeiten_verlassen und gibt ihren Platz frei; die
// nächste Anfrage rechnet neu. Solange jemand wartet, läuft sie weiter.
func TestReiseAuftragVerlassen(t *testing.T) {
	a, q, _ := langsameAuskunft(t, time.Minute)
	go func() {
		for range q.begonnen {
		}
	}()
	a.geo = NeueGeo("http://127.0.0.1:1", "", "test", time.Second)
	a.jetzt = func() time.Time { return testTag.Zeit().Add(5 * 24 * time.Hour) }
	a.e.ReiseZeitenVerlassen, a.e.ReiseZeitenAbschnitt = einstellungen.Dauer(60*time.Millisecond), einstellungen.Dauer(150*time.Millisecond)
	frage := func() string {
		w := httptest.NewRecorder()
		a.OeffentlicherHandler().ServeHTTP(w, httptest.NewRequest("GET", "/reise/zeiten?von=halt:A&nach=halt:D&von_h=8&bis_h=9&fortschritt=1", nil))
		return w.Body.String()
	}
	auftrag := func() *reiseAuftrag {
		a.auftraege.mu.Lock()
		defer a.auftraege.mu.Unlock()
		return a.auftraege.m["halt:a|halt:d|8|9|alle"]
	}
	// ein Abschnitt, länger als die Frist: die Quelle lädt noch, und wer wartet, bekommt keinen Fehler
	if s := frage(); strings.Contains(s, `"fehler"`) {
		t.Fatalf("die Rechnung endete, obwohl noch jemand wartete: %s", s)
	}
	x := auftrag()
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	if _, err := x.warte(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("die verlassene Rechnung soll abgebrochen enden: %v", err)
	}
	if n := len(a.plaetze.tage); n != 0 {
		t.Fatalf("%d Rechenplätze sind noch belegt", n)
	}
	close(q.frei)
	a.e.ReiseZeitenVerlassen = einstellungen.Dauer(time.Minute) // sonst gälte auf einem ausgelasteten Rechner auch die zweite Rechnung als verlassen
	frage()
	if y := auftrag(); y == x {
		t.Fatal("die nächste Anfrage soll neu rechnen")
	} else if ant, err := y.warte(ctx); err != nil || len(ant.Abfahrten) == 0 {
		t.Fatalf("neue Rechnung: %v %v", ant, err)
	}
}

// Eine einzelne Reise, deren Anfrage endet, hört auf zu suchen: Sie liefert keine Antwort und lässt den Platz frei.
func TestReiseEndetMitDerAnfrage(t *testing.T) {
	a := testAuskunft(t)
	ab := time.Unix(zeit(a.p, 8, 0), 0)
	a.plaetze.einzeln <- struct{}{} // eine andere Reise rechnet
	ctx, stop := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer stop()
	if ant, err := a.Reise(ctx, "halt:A", "halt:D", ab); ant != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("wartend beendet: %v %v", ant, err)
	}
	<-a.plaetze.einzeln
	r := NeuerRouter(a.p, a.n, a.e)
	s := sucheAb(a.p, 8, 0, "A", "D", nil, Soll)
	if s.Kontext = context.Background(); !r.Suche(s).Gefunden {
		t.Fatal("laufende Anfrage: die Verbindung fehlt")
	}
	if s.Kontext = ctx; r.Suche(s).Gefunden {
		t.Fatal("die Suche einer beendeten Anfrage lief weiter")
	}
}
