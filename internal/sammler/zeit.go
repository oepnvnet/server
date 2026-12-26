package sammler

import (
	"time"

	"github.com/oepnvnet/server/internal/abruf"
	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/planer"
)

// verzoegerung liefert, wie lange eine einfache Quelle nach einem Neustart bis zum ersten Abruf
// wartet: bis das Intervall abläuft, das mit dem letzten Erfolg begonnen hat. Eine nie abgerufene
// URL und die IRIS-Rotation beginnen sofort.
func verzoegerung(q einstellungen.Quelle, zst map[string]abruf.StromZustand, jetzt time.Time) time.Duration {
	if q.Art != "einfach" || len(q.URLs) == 0 || len(q.Uhrzeiten) > 0 {
		return 0
	}
	warte := q.Intervall.D()
	for _, u := range q.URLs {
		z, ok := zst[u]
		if !ok || z.LetzterErfolg.IsZero() {
			return 0
		}
		warte = min(warte, max(q.Intervall.D()-jetzt.Sub(z.LetzterErfolg), 0))
	}
	return warte
}

// naechsterLauf liefert den nächsten Zeitpunkt nach jetzt mit der Uhrzeit HH:MM (UTC).
func naechsterLauf(jetzt time.Time, uhrzeit string) time.Time {
	u, err := time.Parse("15:04", uhrzeit)
	if err != nil {
		u = time.Time{}
	}
	jetzt = jetzt.UTC()
	t := time.Date(jetzt.Year(), jetzt.Month(), jetzt.Day(), u.Hour(), u.Minute(), 0, 0, time.UTC)
	if !t.After(jetzt) {
		t = t.AddDate(0, 0, 1)
	}
	return t
}

// gesundheitsIntervall ist das Intervall, an dem /health eine Quelle misst. Mit Minutengrenze
// wartet eine Quelle planmäßig bis zur nächsten Minute; die Frist ist dann mindestens eine Minute.
// Eine Zeitreihe fragt öfter nach, als es neue Dateien gibt; bei ihr zählt der Abstand der Dateien.
func gesundheitsIntervall(q einstellungen.Quelle) time.Duration {
	if len(q.Uhrzeiten) > 0 {
		return planer.LaengsteLuecke(q, time.Now())
	}
	d := q.Intervall.D()
	if q.Art == "zeitreihe" {
		d = max(d, q.Schritt.D())
	}
	if q.MaxProMinute > 0 {
		d = max(d, time.Minute)
	}
	return d
}
