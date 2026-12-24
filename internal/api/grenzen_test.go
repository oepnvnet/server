package api

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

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
