package rekonstruktion

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// gleisQuelle ist die Testquelle mit Gleisen aus „IRIS“.
type gleisQuelle struct {
	*testQuelle
	gleise map[irisSchluessel][2]string
	zuege  []string
}

func (q *gleisQuelle) TafelGleise(_ context.Context, _, _ Datum, zuege []string) (map[irisSchluessel][2]string, error) {
	q.zuege = zuege
	return q.gleise, nil
}

// Die Tafel des Bahnhofs B (Steige B1, B2): Abfahrten ab 8:05 nach Soll, höchstens auskunft.tafel_zeilen (hier 2,
// anders als die Vorgabe), Ankünfte mit Herkunft, Gleise über Zugnummer (ohne führende Nullen) und Soll-Minute.
func TestBahntafel(t *testing.T) {
	p := testPlan(t)
	p.Fahrten[0].Nummer = "00815" // F1
	e := testEinstellungen()
	e.TafelZeilen = 2
	q := &gleisQuelle{testQuelle: &testQuelle{p: p}, gleise: map[irisSchluessel][2]string{{"815", zeit(p, 8, 10) / 60}: {"5", "7"}}}
	a, _ := NeueAuskunft(e, q, NeueGeo("http://127.0.0.1:1", "", "test", time.Second), slog.New(slog.NewTextHandler(io.Discard, nil)))
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 12, 0), 0) }
	if err := a.Aktualisiere(context.Background()); err != nil {
		t.Fatal(err)
	}
	ab, err := a.Bahntafel(context.Background(), "Bahnhof", time.Unix(zeit(p, 8, 5), 0), "ab", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if ab.Wissen != "ist" || len(ab.Zeilen) != 2 || ab.Zeilen[0].Linie != "RE1" || ab.Zeilen[1].Linie != "S3" || ab.Zeilen[0].Richtung != "Christusplatz" {
		t.Fatalf("Abfahrten: %+v", ab)
	}
	if g := ab.Zeilen[0]; g.Gleis != "5" || g.GleisIst != "7" || !ab.Gleise || !strings.Contains(strings.Join(q.zuege, ","), "815") {
		t.Fatalf("Gleise: %+v, gefragt %v", g, q.zuege)
	}
	an, err := a.Bahntafel(context.Background(), "Bahnhof", time.Unix(zeit(p, 8, 30), 0), "an", "stand", nil)
	if err != nil {
		t.Fatal(err)
	}
	if an.Wissen != "stand" || len(an.Zeilen) == 0 || an.Zeilen[len(an.Zeilen)-1].Linie != "RB7" || an.Zeilen[len(an.Zeilen)-1].Richtung != "Christusplatz" {
		t.Fatalf("Ankünfte: %+v", an)
	}
	nurBus, err := a.Bahntafel(context.Background(), "Bahnhof", time.Unix(zeit(p, 8, 5), 0), "ab", "", map[string]bool{"bus": true})
	if err != nil || len(nurBus.Zeilen) != 0 {
		t.Fatalf("nur Bus: am Bahnhof hält kein Bus: %v %+v", err, nurBus)
	}
	for _, falsch := range []struct{ name, art, wissen, teil string }{{"Nirgendwo", "ab", "", "kennt der Fahrplan nicht"}, {"Bahnhof", "durch", "", "Art"}, {"Bahnhof", "ab", "morgen", "Wissensstand"}} {
		if _, err := a.Bahntafel(context.Background(), falsch.name, time.Unix(zeit(p, 8, 5), 0), falsch.art, falsch.wissen, nil); err == nil || !strings.Contains(err.Error(), falsch.teil) {
			t.Errorf("%+v: %v", falsch, err)
		}
	}
}

// Doppelte Züge (gleiche Minute, Linie, Richtung) erscheinen einmal, mit Echtzeit, wenn eine sie hat.
func TestTafelOhneDoppelte(t *testing.T) {
	s := time.Date(2026, 10, 9, 7, 59, 0, 0, time.UTC)
	ist := s.Add(24 * time.Minute)
	z := ohneDoppelte([]TafelZeile{{Soll: s, Linie: "ICE 20", Richtung: "Hamburg-Altona", Nummer: "60470"}, {Soll: s, Linie: "ICE 20", Richtung: "Hamburg-Altona", Nummer: "470", Ist: &ist}, {Soll: s, Linie: "S1", Richtung: "Wedel"}})
	if len(z) != 2 || z[0].Nummer != "470" || z[1].Linie != "S1" {
		t.Fatalf("%+v", z)
	}
}
