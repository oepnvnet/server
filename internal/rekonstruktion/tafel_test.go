package rekonstruktion

import (
	"context"
	"encoding/json"
	"fmt"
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
	ab, err := a.Bahntafel(context.Background(), "Bahnhof", time.Unix(zeit(p, 8, 5), 0), time.Time{}, "ab", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if ab.Wissen != "ist" || len(ab.Zeilen) != 2 || ab.Zeilen[0].Linie != "RE1" || ab.Zeilen[1].Linie != "S3" || ab.Zeilen[0].Richtung != "Christusplatz" {
		t.Fatalf("Abfahrten: %+v", ab)
	}
	if g := ab.Zeilen[0]; g.Gleis != "5" || g.GleisIst != "7" || !ab.Gleise || !strings.Contains(strings.Join(q.zuege, ","), "815") {
		t.Fatalf("Gleise: %+v, gefragt %v", g, q.zuege)
	}
	an, err := a.Bahntafel(context.Background(), "Bahnhof", time.Unix(zeit(p, 8, 30), 0), time.Time{}, "an", "stand", nil)
	if err != nil {
		t.Fatal(err)
	}
	if an.Wissen != "stand" || len(an.Zeilen) == 0 || an.Zeilen[len(an.Zeilen)-1].Linie != "RB7" || an.Zeilen[len(an.Zeilen)-1].Richtung != "Christusplatz" {
		t.Fatalf("Ankünfte: %+v", an)
	}
	nurBus, err := a.Bahntafel(context.Background(), "Bahnhof", time.Unix(zeit(p, 8, 5), 0), time.Time{}, "ab", "", map[string]bool{"bus": true})
	if err != nil || len(nurBus.Zeilen) != 0 {
		t.Fatalf("nur Bus: am Bahnhof hält kein Bus: %v %+v", err, nurBus)
	}
	for _, falsch := range []struct{ name, art, wissen, teil string }{{"Nirgendwo", "ab", "", "kennt der Fahrplan nicht"}, {"Bahnhof", "durch", "", "Art"}, {"Bahnhof", "ab", "morgen", "Wissensstand"}} {
		if _, err := a.Bahntafel(context.Background(), falsch.name, time.Unix(zeit(p, 8, 5), 0), time.Time{}, falsch.art, falsch.wissen, nil); err == nil || !strings.Contains(err.Error(), falsch.teil) {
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

// Am Bahnhof fahren um 8:10 RE1 (30 Minuten später), um 8:11 S3 und um 8:15 RB2. Ab 8:11 verdrängt der verspätete RE1 bei
// einer Zeile je Seite nicht die S3; mit bis zählt nur der Plan.
func TestTafelZeitraum(t *testing.T) {
	a := fahrzeugAuskunft(t, "", 12, 0)
	a.e.TafelZeilen = 1
	fuegeEchtzeit(t, a, 0, 1800, 1800, 0)
	ab := func(von, bis string) string {
		u := "/karte/tafel?bahnhof=Bahnhof&zeit=2026-10-06+" + von
		if bis != "" {
			u += "&bis=2026-10-06+" + bis
		}
		status, text := antwortStatus(a, u)
		if status != 200 {
			return fmt.Sprint(status)
		}
		var x Tafel
		if err := json.Unmarshal([]byte(text), &x); err != nil {
			t.Fatal(err)
		}
		var aus []string
		for _, z := range x.Zeilen {
			aus = append(aus, z.Linie)
		}
		return fmt.Sprint(strings.Join(aus, " "), " ", x.Gekuerzt)
	}
	for _, f := range []struct{ von, bis, soll string }{
		{"08:11", "", "RE1 S3 true"},
		{"08:15", "", "RE1 RB2 false"},
		{"08:11", "08:15", "S3 false"},         // ohne RE1 (Soll davor) und RB2 (Soll = bis)
		{"08:10", "09:00", "RE1 S3 RB2 false"}, // mehr als tafel_zeilen
		{"08:10", "08:10", "400"},
		{"08:10", "13:00", "400"}, // länger als tafel_fenster
	} {
		if ist := ab(f.von, f.bis); ist != f.soll {
			t.Errorf("ab %s bis %q: %s, erwartet %s", f.von, f.bis, ist, f.soll)
		}
	}
	// zwei Züge in der letzten Minute bleiben zusammen
	s := time.Unix(zeit(a.p, 8, 0), 0)
	z := []TafelZeile{{Soll: s.Add(-time.Hour)}, {Soll: s}, {Soll: s}, {Soll: s.Add(time.Minute)}}
	if erste, gekuerzt := ersteZeilen(z, s, 1); len(erste) != 3 || !gekuerzt {
		t.Fatalf("%d Zeilen, gekürzt %v", len(erste), gekuerzt)
	}
}

// Fällt das Ende einer Fahrt aus, nennt die Abfahrt ihren letzten Halt; fällt der Anfang aus, die Ankunft ihren ersten.
// Eine Fahrt auf ganzem Weg nennt nichts.
func TestTafelNenntTeilweg(t *testing.T) {
	zeile := func(ausgelassen int, ort, art string) TafelZeile {
		a := fahrzeugAuskunft(t, "", 12, 0)
		z, err := a.tag(context.Background(), a.p, testTag)
		if err != nil {
			t.Fatal(err)
		}
		hst := make([]uint8, 3) // F1: Anfang, Bahnhof, Christusplatz
		if ausgelassen >= 0 {
			hst[ausgelassen] = 1
		}
		um := uint32(zeit(a.p, 7, 0))
		z.Fuege(a.p, "rt", 0, []uint32{1, 2, 3}, []uint32{um, um, um}, []int64{zeit(a.p, 8, 0), zeit(a.p, 8, 10), zeit(a.p, 8, 30)}, []int64{zeit(a.p, 8, 0), zeit(a.p, 8, 10), zeit(a.p, 8, 30)}, hst, make([]uint8, 3))
		tafel, err := a.Bahntafel(context.Background(), ort, time.Unix(zeit(a.p, 8, 0), 0), time.Unix(zeit(a.p, 9, 0), 0), art, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range tafel.Zeilen {
			if x.Linie == "RE1" {
				return x
			}
		}
		t.Fatalf("RE1 fehlt: %+v", tafel.Zeilen)
		return TafelZeile{}
	}
	if x := zeile(2, "Anfang", "ab"); x.Status != "planmäßig" || x.EndetIn != "Bahnhof" || x.BeginntIn != "" || x.Richtung != "Christusplatz" {
		t.Errorf("Ziel fällt aus: %+v", x)
	}
	if x := zeile(0, "Christusplatz", "an"); x.Status != "planmäßig" || x.BeginntIn != "Bahnhof" || x.EndetIn != "" || x.Richtung != "Anfang" {
		t.Errorf("Anfang fällt aus: %+v", x)
	}
	for _, x := range []TafelZeile{zeile(-1, "Anfang", "ab"), zeile(-1, "Christusplatz", "an"), zeile(1, "Anfang", "ab")} {
		if x.EndetIn != "" || x.BeginntIn != "" {
			t.Errorf("ganzer Weg: %+v", x)
		}
	}
}
