package sammler

import (
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/abruf"
	"github.com/oepnvnet/server/internal/einstellungen"
)

func TestVerzoegerung(t *testing.T) {
	jetzt := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)
	q := einstellungen.NeueQuelleVorlage()
	q.Intervall = einstellungen.Dauer(6 * time.Hour)
	q.URLs = []string{"https://a.test/x.zip"}
	zst := map[string]abruf.StromZustand{"https://a.test/x.zip": {LetzterErfolg: jetzt.Add(-2 * time.Hour)}}
	if d := verzoegerung(q, zst, jetzt); d != 4*time.Hour {
		t.Fatalf("erwartet 4h Wartezeit, bekam %s", d)
	}
	if d := verzoegerung(q, map[string]abruf.StromZustand{}, jetzt); d != 0 {
		t.Fatalf("ohne Zustand erwartet sofort, bekam %s", d)
	}
	zst["https://a.test/x.zip"] = abruf.StromZustand{LetzterErfolg: jetzt.Add(-7 * time.Hour)}
	if d := verzoegerung(q, zst, jetzt); d != 0 {
		t.Fatalf("abgelaufenes Intervall erwartet sofort, bekam %s", d)
	}
	q.URLs = append(q.URLs, "https://a.test/neu.zip")
	zst["https://a.test/x.zip"] = abruf.StromZustand{LetzterErfolg: jetzt.Add(-time.Hour)}
	if d := verzoegerung(q, zst, jetzt); d != 0 {
		t.Fatalf("eine nie abgerufene URL erzwingt sofort, bekam %s", d)
	}
	q.Art = "iris"
	if d := verzoegerung(q, zst, jetzt); d != 0 {
		t.Fatalf("IRIS beginnt sofort, bekam %s", d)
	}
}

func TestNaechsterLauf(t *testing.T) {
	for _, f := range []struct {
		jetzt string
		want  string
	}{
		{"2026-10-06T01:00:00Z", "2026-10-06T02:30:00Z"},
		{"2026-10-06T02:30:00Z", "2026-10-07T02:30:00Z"},
		{"2026-10-06T23:59:00Z", "2026-10-07T02:30:00Z"},
	} {
		j, _ := time.Parse(time.RFC3339, f.jetzt)
		if got := naechsterLauf(j, "02:30").Format(time.RFC3339); got != f.want {
			t.Errorf("naechsterLauf(%s) = %s, erwartet %s", f.jetzt, got, f.want)
		}
	}
	j, _ := time.Parse(time.RFC3339, "2026-10-06T21:00:00Z")
	if got := naechsterLauf(j, "21:15").Format(time.RFC3339); got != "2026-10-06T21:15:00Z" {
		t.Errorf("andere Uhrzeit: %s", got)
	}
}

func TestGesundheitsIntervall(t *testing.T) {
	q := einstellungen.NeueQuelleVorlage()
	q.Intervall = einstellungen.Dauer(time.Second)
	if d := gesundheitsIntervall(q); d != time.Second {
		t.Fatalf("ohne Minutengrenze erwartet 1s, bekam %s", d)
	}
	q.MaxProMinute = 600
	if d := gesundheitsIntervall(q); d != time.Minute {
		t.Fatalf("mit Minutengrenze erwartet 1m, bekam %s", d)
	}
	q.Intervall = einstellungen.Dauer(10 * time.Minute)
	if d := gesundheitsIntervall(q); d != 10*time.Minute {
		t.Fatalf("langes Intervall bleibt, bekam %s", d)
	}
	q.Art, q.Schritt = "zeitreihe", einstellungen.Dauer(24*time.Hour)
	if d := gesundheitsIntervall(q); d != 24*time.Hour {
		t.Fatalf("Zeitreihe mit einer Datei am Tag erwartet 24h, bekam %s", d)
	}
}
