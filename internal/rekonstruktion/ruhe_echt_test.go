package rekonstruktion

import (
	"context"
	"log/slog"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

// ruheTag ist ein Tag in ClickHouse mit zwei Zügen um 9:00 und 9:10 von Anfang nach Christusplatz und einem über Mitternacht, dem
// geltenden Fahrplan „v“ und dem „alt“ des Tages, in dem der zweite Zug anders hieß, und einer fremden Quelle mit eigenen Halten.
func ruheTag(t *testing.T, name string) *zufallsTag {
	z := neuerZufallstag(t, name, 0, rand.New(rand.NewPCG(1, 1)))
	p := testPlan(t)
	p.Quelle, p.Version = "q", "v"
	for i, ab := range []int32{uhr(9, 0), uhr(9, 10)} {
		p.FuegeFahrt(Fahrt{ID: []string{"Z1", "Z2"}[i], Linie: 0, Ziel: "Christusplatz", Nummer: []string{"901", "902"}[i]}, []int32{0, 3}, []uint32{1, 2}, []int32{ab, ab + 1800}, []int32{ab, ab + 1800})
	}
	p.FuegeFahrt(Fahrt{ID: "Z3", Linie: 0, Ziel: "Dorf", Nummer: "903"}, []int32{0, 4}, []uint32{1, 2}, []int32{uhr(23, 30), uhr(24, 30)}, []int32{uhr(23, 30), uhr(24, 30)})
	z.p = p
	z.indexiere()
	um := func(h int) time.Time { return time.Unix(testTag.Basis(p.Zone)+int64(uhr(h, 0)), 0).UTC() }
	z.schreibe("gtfs_version", "q", "url", "alt", um(-72), "", uint64(1))
	z.schreibe("gtfs_version", "q", "url", "v", um(30), "", uint64(1))
	for _, v := range []string{"alt", "v"} {
		z.schreibe("gtfs_linie", "q", v, "L1", "", "RE1", "", uint16(2))
		z.schreibe("gtfs_fahrt", "q", v, map[string]string{"alt": "Z2alt", "v": "Z2"}[v], "L1", "immer", "", "902", uint8(0), uint64(2))
	}
	z.schreibe("gtfs_version", "fq", "url", "f", um(-72), "", uint64(1))
	z.schreibe("gtfs_linie", "fq", "f", "r", "", "RE1", "", uint16(2))
	z.schreibe("gtfs_haltestelle", "fq", "f", "fa", "Anfang", 52.0, 13.0, uint8(0), "", "")
	z.schreibe("gtfs_haltestelle", "fq", "f", "fc", "Christusplatz", 52.2, 13.0, uint8(0), "", "")
	z.schreibe("gtfs_fahrt", "fq", "f", "mitSoll", "r", "x", "", "", uint8(0), uint64(9))
	for i, s := range []int32{uhr(9, 10), uhr(9, 40)} {
		z.schreibe("gtfs_fahrtinhalt", "fq", uint64(1), uint64(9), uint32(i+1), []string{"fa", "fc"}[i], &s, &s)
	}
	z.trageEin()
	return z
}

// zeile ist eine Meldung um abruf: Prognose für den Halt seq mit der Kennung halt, plus: Verspätung in Minuten, 0: nicht genannt.
func (z *zufallsTag) zeile(quelle, trip string, seq uint32, halt string, abruf, prognose int32, plus int32) {
	basis := testTag.Basis(z.p.Zone)
	t, ist := time.Unix(basis+int64(abruf), 0).UTC(), time.Unix(basis+int64(prognose), 0).UTC()
	var v *int32
	if plus != 0 {
		plus *= 60
		v = &plus
	}
	z.schreibe("echtzeit_aenderung", quelle, t, t, testTag.Zeit(), trip, "r", seq, halt, &ist, v, &ist, v, uint8(0), uint8(0))
}

// Was ankommt, während ein Tag nach seinem Ende am Stück lädt, ergibt dieselben Fakten wie ein Laden danach, auch wenn es ändert, zu
// welcher Fahrt eine fremde Kennung gehört, wo sie hält, oder welche alten Kennungen es gibt.
func TestSchliesstInRuheEcht(t *testing.T) {
	z := ruheTag(t, "fahrtenschreiber_test_ruhe")
	ctx, p := context.Background(), z.p
	regeln, err := vorgabeRegeln()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []struct {
		name           string
		vorher, danach func()
	}{
		{"die Berichtigung gehört zur anderen Fahrt", func() {
			z.zeile("fremd", "ohneSoll", 1, "fa", uhr(8, 0), uhr(9, 3), 0)
			z.zeile("fremd", "ohneSoll", 2, "fc", uhr(8, 0), uhr(9, 33), 0)
		}, func() {
			z.zeile("fremd", "ohneSoll", 1, "fa", uhr(8, 0)+30, uhr(9, 19), 9)
			z.zeile("fremd", "ohneSoll", 2, "fc", uhr(8, 0)+30, uhr(9, 49), 9)
		}},
		{"ein Halt außerhalb des Katalogs", func() { z.zeile("fremd", "mitSoll", 1, "fa", uhr(8, 0), uhr(9, 12), 2) },
			func() { z.zeile("fremd", "mitSoll", 2, "nirgends", uhr(8, 0)+30, uhr(9, 49), 9) }},
		{"die erste Meldung unter der alten Kennung", func() { z.zeile("direkt", "Z1", 2, "C", uhr(8, 0), uhr(9, 32), 2) },
			func() { z.zeile("direkt", "Z2alt", 2, "C", uhr(8, 0)+30, uhr(9, 49), 9) }},
		{"der Fahrplan der fremden Quelle", func() {
			if err := z.ch.Loesche(ctx, "gtfs_version", "quelle = 'fq'"); err != nil {
				t.Fatal(err)
			}
			z.zeile("fremd", "mitSoll", 1, "fa", uhr(8, 0), uhr(9, 19), 9)
			z.zeile("fremd", "mitSoll", 2, "fc", uhr(8, 0), uhr(9, 49), 9)
		}, func() {
			z.schreibe("gtfs_version", "fq", "url", "f", time.Unix(testTag.Basis(p.Zone)-86400, 0).UTC(), "", uint64(1))
		}},
	} {
		if err := z.ch.Loesche(ctx, "echtzeit_aenderung", "quelle != ''"); err != nil {
			t.Fatal(err)
		}
		f.vorher()
		z.trageEin()
		jetzt := time.Unix(testTag.Basis(p.Zone)+int64(uhr(60, 0)), 0)
		var waehrend func()
		fakten := func() map[string]string {
			es := testEinstellungen()
			es.FahrplanQuelle = "q"
			a, err := NeueAuskunft(es, zufallsQuelle{CHQuelle{CH: z.ch}, p, &waehrend}, NeueGeo("http://127.0.0.1:1", "", "test", time.Second), slog.New(slog.DiscardHandler))
			if err != nil {
				t.Fatal(err)
			}
			a.echtzeit = Echtzeitplan{Quellen: []Echtzeitquelle{{Name: "direkt", Direkt: true}, {Name: "fremd", Halte: "fq", Fahrten: "fq"}}, Regeln: regeln}
			a.jetzt = func() time.Time { return jetzt }
			e := einstellungen.Vorgaben().Editor
			e.AbTag, e.BisTag = testTag.String(), testTag.String()
			ziel := &faktenSpeicher{stand: map[Datum][2]int64{}}
			fs := NeuerFaktenschreiber(a, ziel, e, nil, nil)
			for range 3 {
				if err := a.Aktualisiere(ctx); err != nil {
					t.Fatal(err)
				}
				if err := rundeGanz(fs); err != nil {
					t.Fatal(err)
				}
				jetzt = jetzt.Add(time.Minute)
			}
			if ziel.stand[testTag][1] != 1 {
				t.Fatalf("%s: Der Tag schließt nicht: %v", f.name, ziel.stand)
			}
			return faktenText(ziel)
		}
		gekommen := false
		waehrend = func() {
			if !gekommen {
				gekommen = true
				f.danach()
				z.trageEin()
			}
		}
		betrieb := fakten()
		waehrend = nil
		frisch := fakten()
		if s := frisch[testTag.String()+" Z2 1"]; !gekommen || !strings.Contains(s, " 540 ") {
			t.Errorf("%s: Der frische Dienst kennt die Berichtigung nicht, der Test prüft nichts: %q", f.name, s)
		}
		for k, soll := range frisch {
			if betrieb[k] != soll {
				t.Errorf("%s, %s: Betrieb %q, frisch %q", f.name, k, betrieb[k], soll)
			}
		}
	}
}

// Der Umfang ändert sich mit jeder Zeile, die der Tag liest, und nicht mit denen des Folgetags: Dessen Züge melden noch, wenn der Tag
// schließen soll. Auch das Zusammenlegen alter Zeilen in iris_plan zählt nicht.
func TestEchtzeitUmfangEcht(t *testing.T) {
	z := ruheTag(t, "fahrtenschreiber_test_umfang")
	ctx, basis := context.Background(), testTag.Basis(z.p.Zone)
	plan := Echtzeitplan{Quellen: []Echtzeitquelle{{Name: "direkt", Direkt: true}, {Name: "fremd", Halte: "fq", Fahrten: "fq"}, {Name: "iris", IRIS: true, Klassen: []string{"zug"}}}}
	um := func(h, m int) time.Time { return time.Unix(basis+int64(uhr(h, m)), 0).UTC() }
	lauf := func(tag Datum, h, m int) string {
		return "-77-" + time.Unix(tag.Basis(z.p.Zone)+int64(uhr(h, m)), 0).In(z.p.Zone).Format("0601021504") + "-3"
	}
	iris := func(tag Datum, id string, t time.Time) {
		z.schreibe("iris_aenderung", tag.Zeit(), uint32(1), id, t, "ar", &t, "", "", (*time.Time)(nil), "", "")
	}
	soll := um(9, 30)
	irisPlan := func(tag Datum, id string, t time.Time) {
		z.schreibe("iris_plan", tag.Zeit(), uint32(1), id, t, "RE", "901", "", "", "", "", &soll, &soll, "", "", "", "")
	}
	irisPlan(testTag, lauf(testTag, 9, 0), um(7, 0))
	umfang := func() string {
		z.trageEin()
		s, err := (CHQuelle{CH: z.ch}).EchtzeitUmfang(ctx, z.p, testTag, plan)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	vorher := umfang()
	for _, x := range []struct {
		name   string
		tu     func()
		zaehlt bool
	}{
		{"nichts", func() {}, false},
		{"Halt einer direkten Quelle", func() { z.zeile("direkt", "Z1", 2, "C", uhr(8, 0), uhr(9, 32), 2) }, true},
		{"Halt einer fremden Quelle", func() { z.zeile("fremd", "x", 2, "fc", uhr(8, 0), uhr(9, 32), 2) }, true},
		{"eine Quelle, die niemand liest", func() { z.zeile("andere", "x", 2, "fc", uhr(8, 0), uhr(9, 32), 2) }, false},
		{"Status einer Fahrt", func() { z.schreibe("echtzeit_fahrt_aenderung", "direkt", um(8, 0), testTag.Zeit(), "Z1", uint8(3)) }, true},
		{"IRIS", func() { iris(testTag, lauf(testTag, 9, 0), um(8, 0)) }, true},
		{"IRIS, Zug des Tages nach Mitternacht", func() { iris(testTag+1, lauf(testTag+1, 0, 10), um(25, 0)) }, true},
		{"IRIS, Zug des Folgetags", func() { iris(testTag+1, lauf(testTag+1, 20, 0), um(49, 0)) }, false},
		{"Plan aus IRIS", func() { irisPlan(testTag, lauf(testTag, 8, 0), um(7, 0)) }, true},
		{"Plan aus IRIS, Zug des Folgetags", func() { irisPlan(testTag+1, lauf(testTag+1, 20, 0), um(30, 0)) }, false},
		{"Fahrplan der fremden Quelle", func() { z.schreibe("gtfs_version", "fq", "url", "f2", um(-24, 0), "", uint64(1)) }, true},
		{"ein späterer Fahrplan der fremden Quelle", func() { z.schreibe("gtfs_version", "fq", "url", "f3", um(24, 0), "", uint64(1)) }, false},
		{"Fahrplan des Tages", func() { z.schreibe("gtfs_version", "q", "url", "alt2", um(-24, 0), "", uint64(1)) }, true},
		{"derselbe Halt neu geplant", func() { irisPlan(testTag, lauf(testTag, 9, 0), um(7, 30)) }, true},
	} {
		x.tu()
		nachher := umfang()
		if (nachher != vorher) != x.zaehlt {
			t.Errorf("%s: %s\nstatt\n%s", x.name, nachher, vorher)
		}
		vorher = nachher
	}
}
