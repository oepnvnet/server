package api

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/oepnvnet/server/internal/api/vertrag"
	"github.com/oepnvnet/server/internal/einstellungen"
)

func testGrenzen() einstellungen.API {
	e := einstellungen.Vorgaben().API
	e.JeMinute, e.TeuerJeMinute, e.ReisenJeStunde, e.Besucher = 6, 2, 1, 100
	e.Gleichzeitig, e.TeuerGleichzeitig, e.Warten = 1, 1, 0
	return e
}

// Der Topf eines Besuchers leert sich, füllt sich gleichmäßig nach und lässt den anderen Besucher in Ruhe.
func TestZaehlerJeBesucher(t *testing.T) {
	z := neuerZaehler(testGrenzen())
	jetzt := time.Unix(1_800_000_000, 0)
	for i := range 6 {
		if _, ok := z.nimm(1, klasseAlle, jetzt); !ok {
			t.Fatalf("Frage %d abgewiesen", i+1)
		}
	}
	if warte, ok := z.nimm(1, klasseAlle, jetzt); ok || warte != 10*time.Second {
		t.Errorf("siebte Frage: %v %v, erwartet 10 s warten", warte, ok)
	}
	if _, ok := z.nimm(2, klasseAlle, jetzt); !ok {
		t.Error("der zweite Besucher zahlt für den ersten")
	}
	if _, ok := z.nimm(1, klasseAlle, jetzt.Add(10*time.Second)); !ok {
		t.Error("nach der genannten Zeit weiter abgewiesen")
	}
	if _, ok := z.nimm(1, klasseAlle, jetzt.Add(10*time.Second)); ok {
		t.Error("nach 10 s ist nur eine Frage frei")
	}
}

// Es zählt die erste Adresse aus X-Forwarded-For; ein Anschluss mit IPv6 ist ein Besucher, gleich welche Adresse er nimmt.
func TestBesucherAusKopfzeile(t *testing.T) {
	z := neuerZaehler(testGrenzen())
	von := func(kopf, verbindung string) besucher {
		r := httptest.NewRequest("GET", "/api/v1/daten", nil)
		r.RemoteAddr = verbindung
		if kopf != "" {
			r.Header.Set("X-Forwarded-For", kopf)
		}
		return z.besucher(r)
	}
	if von("203.0.113.7, 10.0.0.1", "10.0.0.2:1") != von("203.0.113.7", "10.0.0.3:9") {
		t.Error("gleiche erste Adresse, verschiedene Besucher")
	}
	if von("203.0.113.7", "10.0.0.2:1") == von("203.0.113.8", "10.0.0.2:1") {
		t.Error("verschiedene Adressen hinter demselben Proxy, ein Besucher")
	}
	if von("2001:db8:1:2::1", "x") != von("2001:db8:1:2:ffff::9", "x") || von("2001:db8:1:2::1", "x") == von("2001:db8:1:3::1", "x") {
		t.Error("IPv6 zählt je Netz /64")
	}
	if von("", "203.0.113.7:1") != von("", "203.0.113.7:2") {
		t.Error("ohne Kopfzeile zählt die Adresse der Verbindung ohne Port")
	}
}

// Wechselt jemand ständig die Adresse, bleibt der Speicher begrenzt.
func TestZaehlerBleibtKlein(t *testing.T) {
	z := neuerZaehler(testGrenzen())
	jetzt := time.Unix(1_800_000_000, 0)
	for i := range 5000 {
		z.nimm(besucher(i), klasseAlle, jetzt)
	}
	if n := len(z.konten); n > 100 || n == 0 {
		t.Errorf("%d Konten, höchstens 100", n)
	}
}

func TestPlaetze(t *testing.T) {
	p := make(plaetze, 1)
	frei, ok := p.belege(context.Background(), 0)
	if !ok {
		t.Fatal("der erste Platz ist frei")
	}
	if _, ok := p.belege(context.Background(), 5*time.Millisecond); ok {
		t.Error("zwei auf einem Platz")
	}
	frei()
	if _, ok := p.belege(context.Background(), 0); !ok {
		t.Error("der Platz blieb belegt")
	}
}

// Fragt einer ohne Pause teuer, kommt ein anderer, der auf Retry-After hört, trotzdem dran, und niemand verliert Marken für
// Fragen, zu denen kein Platz frei war.
func TestTeureFragenGerecht(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := testGrenzen()
		e.TeuerJeMinute, e.Warten = 1000, einstellungen.Dauer(3*time.Second)
		a := Neu(e, "", &testFahrplan{}, &testZahlen{}, slog.New(slog.DiscardHandler))
		ctx, ende := context.WithTimeout(context.Background(), 10*time.Minute)
		defer ende()
		var beantwortet [2]int
		var wg sync.WaitGroup
		frage := func(b besucher, pause time.Duration) {
			for ctx.Err() == nil {
				frei, err := a.teuer(ctx, b)
				if err != nil {
					time.Sleep(pause)
					continue
				}
				time.Sleep(5 * time.Second) // so lange rechnet die Datenbank
				frei()
				beantwortet[b]++
			}
		}
		wg.Go(func() { frage(0, time.Millisecond) })
		wg.Go(func() { time.Sleep(time.Second); frage(1, 5*time.Second) })
		wg.Wait()
		if beantwortet[1] < beantwortet[0]/2 || beantwortet[1] < 10 {
			t.Errorf("Antworten: %d ohne Pause, %d mit", beantwortet[0], beantwortet[1])
		}
		time.Sleep(time.Minute)
		a.eigene.mu.Lock()
		defer a.eigene.mu.Unlock()
		if len(a.eigene.m) != 0 || len(a.teure) != 0 {
			t.Errorf("%d Besucher und %d Plätze bleiben belegt", len(a.eigene.m), len(a.teure))
		}
	})
}

// Ein Platz ruht so lange, wie er gerechnet hat, auch nach einer langen Abfrage.
func TestPlatzRuht(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := make(plaetze, 1)
		frei, _ := p.belege(context.Background(), 0)
		r := ruhend(frei)
		time.Sleep(15 * time.Second)
		r()
		if _, ok := p.belege(context.Background(), 14*time.Second); ok {
			t.Error("nach 15 s Rechnung ruhte der Platz keine 14 s")
		}
		if _, ok := p.belege(context.Background(), 2*time.Second); !ok {
			t.Error("nach 15 s Ruhe ist der Platz nicht frei")
		}
	})
}

// Fehlte nur ein Platz, bleibt die Zahl der freien Fragen, wie sie war.
func TestOhnePlatzKeineMarke(t *testing.T) {
	e := testGrenzen() // 6 je Minute, davon 2 teuer, je ein Platz
	a := Neu(e, "", &testFahrplan{}, &testZahlen{}, slog.New(slog.DiscardHandler))
	a.teure <- struct{}{}
	for range 5 {
		if _, err := a.teuer(context.Background(), 1); err == nil || !strings.Contains(err.Error(), "viele Programme") {
			t.Fatalf("ohne freien Platz: %v", err)
		}
	}
	<-a.teure
	if _, err := a.teuer(context.Background(), 1); err != nil {
		t.Errorf("danach: %v", err)
	}
	a.alle <- struct{}{}
	for range 10 {
		if x := a.Frage(context.Background(), 2, vertrag.Finde("daten"), nil); !strings.Contains(string(x.Roh), "viele Programme") {
			t.Fatalf("ohne freien Platz: %s", x.Roh)
		}
	}
}
