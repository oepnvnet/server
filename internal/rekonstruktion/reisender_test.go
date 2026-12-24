package rekonstruktion

import (
	"context"
	"strings"
	"testing"
	"time"
)

func reise(t *testing.T, p *Fahrplan, z *Zeitleiste, von, nach string, h, m int) Verlauf {
	t.Helper()
	e := testEinstellungen()
	n := NeuesNetz(p, e)
	r := NeuerRouter(p, n, e)
	ab := zeit(p, h, m)
	ziel := p.Halte[p.HaltNach[nach]]
	return NeuerReisender(r, []Tag{{testTag, z}}, n.Zugang(ziel.Lat, ziel.Lon)).Reise(ab, []Startpunkt{{Halt: p.HaltNach[von], Bereit: ab}}, -1, Weg{})
}

func arten(v Verlauf) string {
	var a []string
	for _, e := range v.Ereignisse {
		a = append(a, e.Art)
	}
	return strings.Join(a, " ")
}

func um(p *Fahrplan, t int64) string { return time.Unix(t, 0).In(p.Zone).Format("15:04:05") }

func TestReisenderOhneEchtzeit(t *testing.T) {
	p := testPlan(t)
	v := reise(t, p, nil, "A", "D", 8, 0)
	if !v.Erreicht || v.Ankunft != zeit(p, 8, 35) || v.Neuplanungen != 0 || arten(v) != "geplant eingestiegen ausgestiegen eingestiegen ausgestiegen angekommen" {
		t.Fatalf("%v um %s: %s", v.Erreicht, um(p, v.Ankunft), arten(v))
	}
}

func TestReisenderVerspaetungErstUnterwegsBekannt(t *testing.T) {
	p := testPlan(t)
	z := NeueZeitleiste(testTag)
	// F1 +4 min an B1, bekannt erst um 8:05 (nach der Abfahrt)
	z.Fuege(p, "rt", 0, []uint32{2}, []uint32{uint32(zeit(p, 8, 5))}, []int64{zeit(p, 8, 14)}, []int64{zeit(p, 8, 14)}, []uint8{0}, []uint8{0})
	v := reise(t, p, z, "A", "D", 8, 0)
	if !v.Erreicht || v.Ankunft != zeit(p, 8, 55) || v.Neuplanungen != 1 || !strings.Contains(arten(v), "anschluss_unerreichbar neu_geplant") {
		t.Fatalf("Ankunft %s, %d Neuplanungen: %s", um(p, v.Ankunft), v.Neuplanungen, arten(v))
	}
}

func TestReisenderAusfallWaehrendDesWartens(t *testing.T) {
	p := testPlan(t)
	z := NeueZeitleiste(testTag)
	// Ankunft an E um 8:15:34; F4 wird um 8:15:50 als ausgefallen gemeldet
	z.Fuege(p, "rt", 3, []uint32{1}, []uint32{uint32(zeit(p, 8, 15) + 50)}, []int64{0}, []int64{0}, []uint8{0}, []uint8{3})
	v := reise(t, p, z, "A", "D", 8, 0)
	if !v.Erreicht || v.Ankunft != zeit(p, 8, 55) || !strings.Contains(arten(v), "ausfall_gemeldet neu_geplant") {
		t.Fatalf("Ankunft %s: %s", um(p, v.Ankunft), arten(v))
	}
	// rückblickend wäre F2 über B2 um 8:40 gegangen
	e := testEinstellungen()
	r := NeuerRouter(p, NeuesNetz(p, e), e)
	if w := r.Suche(sucheAb(p, 8, 0, "A", "D", z, Ist)); w.Ankunft != zeit(p, 8, 40) {
		t.Fatalf("rückblickend: %s", um(p, w.Ankunft))
	}
}

func TestReisenderZielhaltAusgelassen(t *testing.T) {
	p := testPlan(t)
	z := NeueZeitleiste(testTag)
	// F1 lässt B1 aus, bekannt ab 8:05: Ausstieg erst in C, zurück mit F7 nach B2, zu Fuß nach E
	z.Fuege(p, "rt", 0, []uint32{2}, []uint32{uint32(zeit(p, 8, 5))}, []int64{0}, []int64{0}, []uint8{1}, []uint8{0})
	v := reise(t, p, z, "A", "E", 8, 0)
	if !v.Erreicht || !strings.Contains(arten(v), "halt_ausgelassen neu_geplant") || v.Ankunft < zeit(p, 8, 45) {
		t.Fatalf("Ankunft %s: %s", um(p, v.Ankunft), arten(v))
	}
	if v.Abschnitte[0].Nach != p.HaltNach["C"] {
		t.Fatalf("Ausstieg in C erwartet: %v", v.Abschnitte[0])
	}
}

func TestReisenderVerpasstUndAbbruch(t *testing.T) {
	p := testPlan(t)
	z := NeueZeitleiste(testTag)
	// F4 fährt laut Ist schon um 8:14 (zu früh, nie angekündigt), F6 fällt aus: D ist nicht mehr erreichbar
	z.Fuege(p, "rt", 3, []uint32{1}, []uint32{uint32(zeit(p, 8, 40))}, []int64{zeit(p, 8, 14)}, []int64{zeit(p, 8, 14)}, []uint8{0}, []uint8{0})
	z.Fuege(p, "rt", 5, []uint32{1}, []uint32{uint32(zeit(p, 8, 0))}, []int64{0}, []int64{0}, []uint8{0}, []uint8{3})
	v := reise(t, p, z, "A", "D", 8, 0)
	if v.Erreicht || v.Verpasst != 1 || !strings.HasSuffix(arten(v), "verpasst nicht_erreicht") || p.Halte[v.Halt].ID != "E" {
		t.Fatalf("%v, verpasst %d, Halt %d: %s", v.Erreicht, v.Verpasst, v.Halt, arten(v))
	}
}

// RE1 fährt um 8:00 ab. Wer dann am Gleis steht, bekommt ihn mit „07:59“ aus einer Quelle mit ganzen Minuten, nicht aber zwei
// Minuten oder sekundengenau zu früh. Am Umstieg um 8:15 gilt das nicht: Die Fahrt kommt 8:13 an, 2 Minuten Umstieg, RB2 fährt 8:14.
func TestErsterZugEineMinuteZuFrueh(t *testing.T) {
	for _, f := range []struct {
		name     string
		frueh    int64 // RE1 in Anfang, Sekunden vor Plan
		umstieg  bool
		gemeldet int    // Stunde der Meldung: vor oder nach der Abfahrt
		ankunft  string // "" kommt nicht an: nach RE1 führt an dem Morgen nichts mehr zum Ziel
		riss     string // wo der Plan nach Fahrplan riss; Bus 4 fällt in den Testdaten immer aus
	}{
		{"ganze Minute, vorher bekannt", 60, false, 7, "08:40", "Bahnhof"},
		{"ganze Minute, erst danach bekannt", 60, false, 9, "08:40", "Bahnhof"},
		{"zwei Minuten", 120, false, 7, "", "Anfang"},
		{"sekundengenau", 45, false, 7, "", "Anfang"},
		{"Umstieg", 0, true, 9, "08:55", "Bahnhof"},
	} {
		a := fahrzeugAuskunft(t, "", 12, 0)
		a.jetzt = func() time.Time { return testTag.Zeit().Add(5 * 24 * time.Hour) }
		z, err := a.tag(context.Background(), a.p, testTag)
		if err != nil {
			t.Fatal(err)
		}
		um := uint32(zeit(a.p, f.gemeldet, 0))
		ab, an := zeit(a.p, 8, 0)-f.frueh, zeit(a.p, 8, 10)
		if f.umstieg {
			an = zeit(a.p, 8, 13)
			z.Fuege(a.p, "rt", 1, []uint32{1, 2}, []uint32{um, um}, []int64{zeit(a.p, 8, 14), zeit(a.p, 8, 40)}, []int64{zeit(a.p, 8, 14), zeit(a.p, 8, 40)}, make([]uint8, 2), make([]uint8, 2))
			z.Fuege(a.p, "rt", 2, []uint32{1}, []uint32{um}, []int64{0}, []int64{0}, []uint8{0}, []uint8{3}) // S3 fällt aus, sonst führe der Reisende mit ihr weiter
		}
		z.Fuege(a.p, "rt", 0, []uint32{1, 2, 3}, []uint32{um, um, um}, []int64{ab, an, zeit(a.p, 8, 30)}, []int64{ab, an, zeit(a.p, 8, 30)}, make([]uint8, 3), make([]uint8, 3))
		ant, err := a.Reise(context.Background(), "halt:A", "halt:D", time.Unix(zeit(a.p, 8, 0), 0))
		if err != nil {
			t.Fatal(err)
		}
		ankunft := ""
		if ant.Realistisch.Erreicht {
			ankunft = uhrMin(a.p, ant.Realistisch.ankunft)
		}
		if ankunft != f.ankunft {
			t.Errorf("%s: /reise/einzeln an %q, erwartet %q, Verlauf %+v", f.name, ankunft, f.ankunft, ant.Realistisch.Ereignisse)
		}
		if ant.Realistisch.Erreicht && (!ant.Rueckblickend.Erreicht || ant.Rueckblickend.ankunft > ant.Realistisch.ankunft) {
			t.Errorf("%s: im Rückblick geht es nicht langsamer als wirklich", f.name)
		}
		zeiten, err := a.Reisezeiten(context.Background(), "halt:A", "halt:D", 8, 9, "alle", nil)
		if err != nil {
			t.Fatal(err)
		}
		var da bool
		for _, x := range zeiten.Abfahrten[0].Fahrten {
			if x.Tag == testTag.String() {
				if da = true; x.Riss != f.riss {
					t.Errorf("%s: /reise/zeiten riss in %q (%s), erwartet %q", f.name, x.Riss, x.Grund, f.riss)
				}
			}
		}
		if !da {
			t.Fatal("der Testtag fehlt")
		}
	}
}
