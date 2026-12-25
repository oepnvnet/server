package api

import (
	"context"
	"errors"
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

// Eine Reise gilt, bis ihr Ende gemeldet ist, auch weit über ihre Frist und wenn viele andere Besucher Konten brauchen. Erst dann
// beginnt die Pause.
func TestReiseLaeuftBisZumEnde(t *testing.T) {
	z := neuerZaehler(testGrenzen())
	jetzt := time.Unix(1_800_000_000, 0)
	z.reiseBeginnt(1, jetzt, 5*time.Minute)
	jetzt = jetzt.Add(time.Hour)
	for i := range 5000 {
		z.nimm(besucher(i+2), klasseAlle, jetzt)
	}
	if p := z.reisePause(1, jetzt); p != reisePauseMindestens || len(z.konten) > 100 {
		t.Errorf("während sie rechnet: noch %v, %d Konten", p, len(z.konten))
	}
	z.reiseEndet(1, jetzt, 90*time.Second)
	if p, danach := z.reisePause(1, jetzt), z.reisePause(1, jetzt.Add(90*time.Second)); p != 90*time.Second || danach != 0 {
		t.Errorf("nach dem Ende: noch %v, später %v", p, danach)
	}
}

// Wer seine Anfrage schon abgebrochen hat, verliert keine Marke und bekommt keinen Platz.
func TestAbgebrochenKostetNichts(t *testing.T) {
	a := Neu(testGrenzen(), "", &testFahrplan{}, &testZahlen{}, slog.New(slog.DiscardHandler)) // 6 je Minute, davon 2 teuer, 1 Reise, je ein Platz
	weg, abbruch := context.WithCancel(context.Background())
	abbruch()
	for range 10 {
		if x := a.Frage(weg, 1, vertrag.Finde("daten"), nil); x.Status == 200 {
			t.Fatalf("beantwortet: %s", x.Roh)
		}
		if _, err := a.teuer(weg, 1); !errors.Is(err, context.Canceled) {
			t.Fatalf("teuer: %v", err)
		}
		if _, ok := a.alle.belege(weg, 0); ok {
			t.Fatal("ein Platz für niemanden")
		}
		if err := a.zahle(weg, 1, klasseReise); !errors.Is(err, context.Canceled) {
			t.Fatalf("Reise: %v", err)
		}
	}
	for klasse, soll := range map[int]int{klasseAlle: 6, klasseTeuer: 2, klasseReise: 1} {
		n := 0
		for ; a.zahle(context.Background(), 1, klasse) == nil; n++ {
		}
		if n != soll {
			t.Errorf("Klasse %d: noch %d Marken statt %d", klasse, n, soll)
		}
	}
}

// brichtAb gilt erst als abgebrochen, wenn ihn zum zweiten Mal jemand fragt: nach dem Warten.
type brichtAb struct {
	context.Context
	gefragt int
}

func (c *brichtAb) Err() error {
	if c.gefragt++; c.gefragt > 1 {
		return context.Canceled
	}
	return nil
}

// Wird ein Platz im selben Augenblick frei, in dem die Anfrage endet, bekommt ihn der Nächste.
func TestPlatzZurueckBeimAbbruch(t *testing.T) {
	reihe := make(chan struct{}, 1)
	reihe <- struct{}{}
	time.AfterFunc(10*time.Millisecond, func() { <-reihe })
	if stelleAn(&brichtAb{Context: context.Background()}, reihe, 5*time.Second) || len(reihe) != 0 {
		t.Errorf("belegt für eine beendete Anfrage: %d", len(reihe))
	}
}

func TestPlaetze(t *testing.T) {
	p := neuePlaetze(1)
	x, ok := p.belege(context.Background(), 0)
	if !ok {
		t.Fatal("der erste Platz ist frei")
	}
	if _, ok := p.belege(context.Background(), 5*time.Millisecond); ok {
		t.Error("zwei auf einem Platz")
	}
	x.gibFrei(func() {})
	if _, ok := p.belege(context.Background(), time.Second); !ok {
		t.Error("der Platz blieb belegt")
	}
}

// Fragt einer ohne Pause teuer, kommt ein anderer, der auf Retry-After hört, trotzdem dran, und niemand verliert Marken für
// Fragen, zu denen kein Platz frei war.
func TestTeureFragenGerecht(t *testing.T) {
	for _, rechnet := range []time.Duration{5 * time.Second, 20 * time.Second} { // 20 s darf eine Abfrage höchstens rechnen
		synctest.Test(t, func(t *testing.T) {
			e := testGrenzen()
			e.TeuerJeMinute, e.Warten = 1000, einstellungen.Vorgaben().API.Warten
			a := Neu(e, "", &testFahrplan{}, &testZahlen{}, slog.New(slog.DiscardHandler))
			ctx, ende := context.WithTimeout(context.Background(), 30*time.Minute)
			defer ende()
			var beantwortet, abgewiesen [2]int
			var wg sync.WaitGroup
			frage := func(b besucher, pause func(*vertrag.Fehler) time.Duration) {
				for ctx.Err() == nil {
					frei, err := a.teuer(ctx, b)
					var f *vertrag.Fehler
					if errors.As(err, &f) {
						abgewiesen[b]++
						time.Sleep(pause(f))
						continue
					}
					if err != nil { // der Test ist um
						return
					}
					time.Sleep(rechnet)
					frei()
					beantwortet[b]++
				}
			}
			wg.Go(func() { frage(0, func(*vertrag.Fehler) time.Duration { return time.Millisecond }) })
			wg.Go(func() {
				time.Sleep(100 * time.Millisecond) // er kommt sonst genau dann wieder, wenn der Platz frei wird, statt kurz danach
				frage(1, func(f *vertrag.Fehler) time.Duration { return time.Duration(f.Warten) * time.Second })
			})
			wg.Wait()
			if beantwortet[1] < beantwortet[0]/2 || beantwortet[1] < 10 || rechnet == 5*time.Second && abgewiesen[1] > 1 { // die letzte endet mit dem Test
				t.Errorf("Abfragen von %v: %d Antworten ohne Pause, %d mit, davon %d-mal abgewiesen", rechnet, beantwortet[0], beantwortet[1], abgewiesen[1])
			}
			time.Sleep(time.Minute)
			a.eigene.mu.Lock()
			defer a.eigene.mu.Unlock()
			if len(a.eigene.m) != 0 || len(a.teure.da) != 0 {
				t.Errorf("%d Besucher und %d Plätze bleiben belegt", len(a.eigene.m), len(a.teure.da))
			}
		})
	}
}

// Ein Platz ruht so lange, wie er gerechnet hat. Wer allein eine Frage nach der anderen stellt, wartet die Ruhe ab und bekommt nie
// 429, auch nach einer Frage, die länger rechnet als jede Abfrage darf.
func TestPlatzRuht(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := testGrenzen()
		e.TeuerJeMinute, e.Warten = 1000, einstellungen.Vorgaben().API.Warten
		a := Neu(e, "", &testFahrplan{}, &testZahlen{}, slog.New(slog.DiscardHandler))
		for _, rechnet := range []time.Duration{5 * time.Second, 20 * time.Second, 2 * time.Minute, time.Second} {
			beginn := time.Now()
			frei, err := a.teuer(context.Background(), 1)
			if err != nil {
				t.Fatalf("allein, nach %v: %v", rechnet, err)
			}
			if w := time.Since(beginn); rechnet == 20*time.Second && w != 5*time.Second {
				t.Errorf("nach 5 s Rechnung ruhte der Platz %v", w)
			}
			time.Sleep(rechnet)
			frei()
		}
		time.Sleep(time.Minute)
	})
}

// Retry-After nennt den Rest der Ruhe.
func TestRetryAfterNenntRest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := Neu(testGrenzen(), "", &testFahrplan{}, &testZahlen{}, slog.New(slog.DiscardHandler)) // wartet nicht
		warten := func(b besucher) int {
			var f *vertrag.Fehler
			_, err := a.teuer(context.Background(), b)
			errors.As(err, &f)
			return f.Warten
		}
		frei, _ := a.teuer(context.Background(), 1)
		time.Sleep(12 * time.Second)
		frei()
		time.Sleep(3 * time.Second)
		if eigen, fremd := warten(1), warten(2); eigen != 9 || fremd != 9 {
			t.Errorf("nach 3 von 12 s Ruhe: %d s und %d s, erwartet 9", eigen, fremd)
		}
		time.Sleep(time.Minute)
	})
}

// Fehlte nur ein Platz, bleibt die Zahl der freien Fragen, wie sie war.
func TestOhnePlatzKeineMarke(t *testing.T) {
	e := testGrenzen() // 6 je Minute, davon 2 teuer, je ein Platz
	a := Neu(e, "", &testFahrplan{}, &testZahlen{}, slog.New(slog.DiscardHandler))
	p, _ := a.teure.belege(context.Background(), 0)
	for range 5 {
		if _, err := a.teuer(context.Background(), 1); err == nil || !strings.Contains(err.Error(), "viele Programme") {
			t.Fatalf("ohne freien Platz: %v", err)
		}
	}
	p.gibFrei(func() {})
	if _, err := a.teuer(context.Background(), 1); err != nil {
		t.Errorf("danach: %v", err)
	}
	a.alle.belege(context.Background(), 0)
	for range 10 {
		if x := a.Frage(context.Background(), 2, vertrag.Finde("daten"), nil); !strings.Contains(string(x.Roh), "viele Programme") {
			t.Fatalf("ohne freien Platz: %s", x.Roh)
		}
	}
}
