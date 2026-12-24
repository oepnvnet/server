package rekonstruktion

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"
)

// Beim Ausrollen nimmt der Eingang die Auskunft, die Verbindungen annimmt: Zu früh geöffnet, sähen Besucher Fehler.
func TestWarteOeffentlich(t *testing.T) {
	wartet := func(ab string, vorher func(*Auskunft)) bool {
		p := testPlan(t)
		e := testEinstellungen()
		e.OeffentlichAb = ab
		a, err := NeueAuskunft(e, &testQuelle{p: p}, NeueGeo("http://127.0.0.1:1", "", "test", time.Second), slog.New(slog.NewTextHandler(io.Discard, nil)))
		if err != nil {
			t.Fatal(err)
		}
		a.jetzt = func() time.Time { return time.Unix(zeit(p, 8, 15), 0) }
		vorher(a)
		ctx, stop := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer stop()
		return !a.WarteOeffentlich(ctx)
	}
	nichts := func(*Auskunft) {}
	lade := func(a *Auskunft) {
		if err := a.Aktualisiere(context.Background()); err != nil {
			t.Fatal(err)
		}
		a.vorladen(context.Background())
	}
	durchlauf := func(a *Auskunft) { lade(a); a.meldeGeladen() }
	for _, f := range []struct {
		ab     string
		vorher func(*Auskunft)
		wartet bool
	}{
		{"start", nichts, false},
		{"bereit", nichts, true},
		{"bereit", lade, false},
		{"geladen", (*Auskunft).meldeGeladen, true}, // ein Durchlauf, der nichts laden konnte
		{"geladen", lade, true},
		{"geladen", durchlauf, false},
	} {
		if ist := wartet(f.ab, f.vorher); ist != f.wartet {
			t.Errorf("oeffentlich_ab = %q: wartet %v, erwartet %v", f.ab, ist, f.wartet)
		}
	}
}
