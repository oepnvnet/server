package planer

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/abruf"
	"github.com/oepnvnet/server/internal/einstellungen"
)

func TestNaechsterTaktNachUhrzeitWochentagUndMonat(t *testing.T) {
	q := einstellungen.NeueQuelleVorlage()
	if _, ok := NaechsterTakt(q, time.Now()); ok {
		t.Fatal("ohne uhrzeiten gibt es keinen Zeitplan")
	}
	q.Uhrzeiten = []string{"23:45", "11:50", "00:35"}
	jetzt := time.Date(2026, 12, 17, 11, 50, 0, 0, time.UTC) // genau zur Uhrzeit: der nächste Takt kommt danach
	for _, erwartet := range []time.Time{
		time.Date(2026, 12, 17, 23, 45, 0, 0, time.UTC),
		time.Date(2026, 12, 18, 0, 35, 0, 0, time.UTC),
		time.Date(2026, 12, 18, 11, 50, 0, 0, time.UTC),
	} {
		n, ok := NaechsterTakt(q, jetzt)
		if !ok || !n.Equal(erwartet) {
			t.Fatalf("nach %s: %s, erwartet %s", jetzt, n, erwartet)
		}
		jetzt = n
	}
	// montags im Winterhalbjahr: Donnerstag, 17.12.2026 → Montag, 21.12.; im Mai nach dem letzten Montag → Oktober
	q.Uhrzeiten, q.Wochentage, q.Monate = []string{"11:00"}, []string{"mo"}, []int{10, 11, 12, 1, 2, 3, 4, 5}
	if n, _ := NaechsterTakt(q, time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)); !n.Equal(time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC)) {
		t.Fatalf("Montag: %s", n)
	}
	if n, _ := NaechsterTakt(q, time.Date(2027, 5, 31, 12, 0, 0, 0, time.UTC)); !n.Equal(time.Date(2027, 10, 4, 11, 0, 0, 0, time.UTC)) {
		t.Fatalf("nach dem Winter: %s", n)
	}
	if l := LaengsteLuecke(q, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)); l < 120*24*time.Hour {
		t.Fatalf("längste Lücke %s, erwartet die Sommerpause", l)
	}
}

// ErwartetAb: Eine Quelle darf so lange still sein wie ihr Abstand oder Zeitplan, nicht länger.
func TestErwartetAb(t *testing.T) {
	jetzt := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC) // ein Freitag
	mit := func(f func(*einstellungen.Quelle)) einstellungen.Quelle {
		q := einstellungen.NeueQuelleVorlage()
		f(&q)
		return q
	}
	std := func(h float64) einstellungen.Dauer { return einstellungen.Dauer(h * float64(time.Hour)) }
	winter := func(q *einstellungen.Quelle) {
		q.Uhrzeiten, q.Wochentage, q.Monate = []string{"11:00"}, []string{"mo"}, []int{10, 11, 12, 1, 2, 3, 4, 5}
	}
	for name, f := range map[string]struct {
		q     einstellungen.Quelle
		jetzt time.Time
		soll  time.Time
	}{
		"alle 10 Sekunden":           {mit(func(q *einstellungen.Quelle) { q.Intervall = einstellungen.Dauer(10 * time.Second) }), jetzt, jetzt.Add(-10*time.Minute - 15*time.Second)},
		"täglich im Abstand":         {mit(func(q *einstellungen.Quelle) { q.Intervall = std(24) }), jetzt, jetzt.Add(-36*time.Hour - 10*time.Minute)},
		"stündliche Dateien":         {mit(func(q *einstellungen.Quelle) { q.Art, q.Schritt = "zeitreihe", std(1) }), jetzt, jetzt.Add(-3*time.Hour - 10*time.Minute)},
		"Takt läuft vielleicht noch": {mit(func(q *einstellungen.Quelle) { q.Uhrzeiten = []string{"07:00"} }), jetzt, time.Date(2026, 12, 24, 7, 0, 0, 0, time.UTC)},
		"Takt ist lange vorbei":      {mit(func(q *einstellungen.Quelle) { q.Uhrzeiten = []string{"04:10"} }), jetzt, time.Date(2026, 12, 25, 4, 10, 0, 0, time.UTC)},
		"wöchentlich":                {mit(winter), jetzt, time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC)},
		"Sommerpause":                {mit(winter), time.Date(2027, 8, 10, 12, 0, 0, 0, time.UTC), time.Date(2027, 5, 31, 11, 0, 0, 0, time.UTC)},
	} {
		if ist := ErwartetAb(f.q, f.jetzt); !ist.Equal(f.soll) {
			t.Errorf("%s: %s, erwartet %s", name, ist, f.soll)
		}
	}
}

// zaehlQuelle hält fest, wann der Planer nach Abrufen fragt, und beendet den Lauf nach n Takten.
type zaehlQuelle struct {
	u     *testUhr
	zeit  []time.Time
	n     int
	stopp context.CancelFunc
}

func (q *zaehlQuelle) Anfragen(context.Context, time.Time) ([]abruf.Anfrage, error) {
	q.zeit = append(q.zeit, q.u.Jetzt())
	if len(q.zeit) >= q.n {
		q.stopp()
	}
	return nil, nil
}

func TestLaufMitZeitplanWartetAufDieUhrzeit(t *testing.T) {
	u := &testUhr{t: time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)}
	e := einstellungen.NeueQuelleVorlage()
	e.Intervall = einstellungen.Dauer(5 * time.Minute)
	e.Uhrzeiten = []string{"01:30"}
	ctx, stopp := context.WithCancel(context.Background())
	q := &zaehlQuelle{u: u, n: 2, stopp: stopp}
	p := Neu(&testHoler{antworten: []antwort{ok}}, &testBeob{}, u, slog.New(slog.NewTextHandler(io.Discard, nil)))
	p.lauf(ctx, Lauf{Name: "q", Quelle: q, E: e, Speicher: &testSpeicher{}})
	if len(q.zeit) != 2 || !q.zeit[0].Equal(time.Date(2026, 12, 18, 1, 30, 0, 0, time.UTC)) || !q.zeit[1].Equal(time.Date(2026, 12, 19, 1, 30, 0, 0, time.UTC)) {
		t.Fatalf("Takte %v, erwartet 18.12. und 19.12. um 01:30 statt alle 5 Minuten ab dem Start", q.zeit)
	}
}
