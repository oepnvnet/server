package verarbeitung

import (
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/rohspeicher"
)

func irisKontext(t *testing.T, datei, strom string, zeit time.Time) Kontext {
	t.Helper()
	b, err := os.ReadFile("testdata/" + datei)
	if err != nil {
		t.Fatal(err)
	}
	zone, _ := time.LoadLocation("Europe/Berlin")
	return Kontext{Quelle: "iris", Zone: zone, Datensatz: rohspeicher.Datensatz{Zeit: zeit, Strom: strom, Art: rohspeicher.ArtAntwort, Inhalt: b}}
}

func TestIRISPlan(t *testing.T) {
	k := irisKontext(t, "iris_plan.xml", "plan/8000128/261006/05", time.Date(2026, 10, 6, 3, 0, 0, 0, time.UTC))
	aus := &sammler{}
	if err := NeuIRIS().Verarbeite(k, aus); err != nil {
		t.Fatal(err)
	}
	n := strings.Count(string(k.Datensatz.Inhalt), "<s ")
	if n == 0 || len(aus.z["iris_plan"]) != n {
		t.Fatalf("%d Plan-Zeilen, %d Halte in der Datei", len(aus.z["iris_plan"]), n)
	}
	for _, z := range aus.z["iris_plan"] {
		if z[1] != uint32(8000128) {
			t.Fatalf("EVA aus dem Strom erwartet: %v", z)
		}
		if strings.HasPrefix(z[2].(string), "1003446772902483359-2610051832") {
			// Nachtzug: Betriebstag aus der ID (Start am 05.10.), Ankunft 04:52 Ortszeit = 02:52 UTC
			if !z[0].(time.Time).Equal(time.Date(2026, 10, 5, 0, 0, 0, 0, time.UTC)) || z[5] != "470" || z[4] != "NJ" || z[6] != "85" {
				t.Fatalf("Nachtzug falsch: %v", z)
			}
			if an := z[10].(*time.Time); an == nil || !an.Equal(time.Date(2026, 10, 6, 2, 52, 0, 0, time.UTC)) {
				t.Fatalf("Soll-Ankunft falsch: %v", an)
			}
			if z[12] != "4" || !strings.HasPrefix(z[14].(string), "Zürich HB|") {
				t.Fatalf("Gleis oder Pfad falsch: %v", z)
			}
		}
	}
}

func TestIRISAenderungenUndMeldungen(t *testing.T) {
	p := NeuIRIS()
	k := irisKontext(t, "iris_fchg.xml", "fchg/8000128", time.Date(2026, 10, 6, 5, 0, 0, 0, time.UTC))
	a1 := &sammler{}
	if err := p.Verarbeite(k, a1); err != nil {
		t.Fatal(err)
	}
	ereignisse := len(regexp.MustCompile(`<(ar|dp)[ >/]`).FindAllIndex(k.Datensatz.Inhalt, -1))
	if len(a1.z["iris_aenderung"]) != ereignisse || len(a1.z["iris_stand"]) != 0 {
		t.Fatalf("%d Änderungen, %d ar/dp in der Datei", len(a1.z["iris_aenderung"]), ereignisse)
	}
	if len(a1.z["iris_meldung"]) == 0 {
		t.Fatal("Meldungen fehlen")
	}
	for _, z := range a1.z["iris_meldung"] {
		if z[0] == "r2702195" {
			if z[4] != "h" || z[6] != "Störung" || z[7] != "1" || !z[8].(*time.Time).Equal(time.Date(2026, 10, 6, 2, 30, 0, 0, time.UTC)) {
				t.Fatalf("Störungsmeldung falsch: %v", z)
			}
		}
	}
	for _, z := range a1.z["iris_aenderung"] {
		if z[4] != "ar" && z[4] != "dp" {
			t.Fatalf("Art falsch: %v", z)
		}
	}
	a2 := &sammler{}
	p.Verarbeite(k, a2)
	if len(a2.z["iris_aenderung"]) != 0 || len(a2.z["iris_meldung"]) != 0 {
		t.Fatalf("gleicher Stand erneut: %d Änderungen, %d Meldungen", len(a2.z["iris_aenderung"]), len(a2.z["iris_meldung"]))
	}
}

func TestIRISZeit(t *testing.T) {
	zone, _ := time.LoadLocation("Europe/Berlin")
	if z := irisZeit("2612241830", zone); z == nil || !z.Equal(time.Date(2026, 12, 24, 17, 30, 0, 0, time.UTC)) {
		t.Fatalf("Winterzeit: %v", z)
	}
	if irisZeit("", zone) != nil || irisZeit("kaputt", zone) != nil {
		t.Fatal("leere oder kaputte Zeit soll NULL sein")
	}
}

func TestIRISKaputt(t *testing.T) {
	k := Kontext{Quelle: "iris", Datensatz: rohspeicher.Datensatz{Strom: "fchg/1", Art: rohspeicher.ArtAntwort, Inhalt: []byte("<timetable><s id=")}}
	if err := NeuIRIS().Verarbeite(k, &sammler{}); err == nil {
		t.Fatal("kaputtes XML soll in die Quarantäne")
	}
}

// rchg nennt einen Teil von fchg in derselben Form: Neues zählt, schon Bekanntes nicht noch einmal.
func TestIRISJuengsteAenderungen(t *testing.T) {
	p := NeuIRIS()
	zeit := time.Date(2026, 10, 6, 5, 0, 0, 0, time.UTC)
	verarbeite := func(strom, inhalt string) int {
		k := Kontext{Quelle: "iris", Zone: time.UTC, Datensatz: rohspeicher.Datensatz{Zeit: zeit, Strom: strom, Art: rohspeicher.ArtAntwort, Inhalt: []byte(inhalt)}}
		aus := &sammler{}
		if err := p.Verarbeite(k, aus); err != nil {
			t.Fatal(err)
		}
		zeit = zeit.Add(time.Minute)
		if len(aus.z["iris_plan"]) != 0 {
			t.Fatalf("%s als Plan gelesen", strom)
		}
		return len(aus.z["iris_aenderung"])
	}
	halt := func(ct string) string {
		return `<timetable station="X"><s id="1-2610060500-1" eva="8000128"><dp ct="` + ct + `"/></s></timetable>`
	}
	for i, x := range []struct {
		strom, inhalt string
		neu           int
	}{
		{"fchg/8000128", halt("2610060510"), 1},
		{"rchg/8000128", halt("2610060510"), 0},
		{"rchg/8000128", `<timetable/>`, 0},
		{"rchg/8000128", halt("2610060512"), 1},
		{"fchg/8000128", halt("2610060512"), 0},
	} {
		if n := verarbeite(x.strom, x.inhalt); n != x.neu {
			t.Fatalf("Schritt %d (%s): %d neue Änderungen, erwartet %d", i, x.strom, n, x.neu)
		}
	}
}
