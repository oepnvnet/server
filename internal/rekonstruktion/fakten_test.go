package rekonstruktion

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/grenzen"
)

func TestErsteAbweichung(t *testing.T) {
	p := testPlan(t)
	z := NeueZeitleiste(testTag)
	basis := testTag.Basis(p.Zone)
	a, _ := p.Positionen(0)
	sollB := basis + int64(p.An[a+1])
	// 7:00 noch pünktlich (+30 s), 7:10 +4 min, 7:20 +6 min
	z.Fuege(p, "rt", 0, []uint32{2, 2, 2}, []uint32{uint32(zeit(p, 7, 0)), uint32(zeit(p, 7, 10)), uint32(zeit(p, 7, 20))},
		[]int64{sollB + 30, sollB + 240, sollB + 360}, []int64{0, 0, 0}, []uint8{0, 0, 0}, []uint8{0, 0, 0})
	var l Lage
	z.Lage(p, 0, basis, Ist, &l)
	if t0, ok := l.ErsteAbweichung(1, 60); !ok || t0 != uint32(zeit(p, 7, 10)) {
		t.Fatalf("erste Abweichung ab 1 min: %d %v", t0, ok)
	}
	if t0, ok := l.ErsteAbweichung(1, 300); !ok || t0 != uint32(zeit(p, 7, 20)) {
		t.Fatalf("Schwelle 5 min: %d %v", t0, ok)
	}
	if _, ok := l.ErsteAbweichung(1, 600); ok {
		t.Fatal("10 min nie erreicht")
	}
}

// Der Vorlauf rechnet nur mit Meldungen, aus denen die Lage entstand (Prüfung vom 24.12.2026, Befund 12): Eine kleinere Prognose
// aus IRIS weicht der anderen Quelle und ist keine erste Abweichung. Einen Halt, der mit den anderen ausfällt, ohne dass
// ihn jemand nennt, kündigt die erste Streichung an.
func TestErsteAbweichungNurAusGeltenden(t *testing.T) {
	p := testPlan(t)
	z := NeueZeitleiste(testTag)
	for _, m := range []irisMeldung{{"rt", 6, 50, 1, 0, false}, {"iris", 7, 0, 1, -2, false}, {"rt", 7, 40, 1, 5, false}} {
		m.in(z, p, 0)
	}
	var l Lage
	z.Lage(p, 0, testTag.Basis(p.Zone), Ist, &l)
	if t0, ok := l.ErsteAbweichung(1, 60); !ok || t0 != uint32(zeit(p, 7, 40)) {
		t.Fatalf("erste Abweichung %s", time.Unix(int64(t0), 0).In(p.Zone))
	}
	z.fuegeFahrtStatus(p, "rt", map[int32][]statusWechsel{0: {{uint32(zeit(p, 7, 50)), fahrtFaelltAus}}}, nil, nil)
	z.Lage(p, 0, testTag.Basis(p.Zone), Ist, &l)
	if t0, ok := l.ErsteAbweichung(2, 60); !ok || t0 != uint32(zeit(p, 7, 50)) {
		t.Fatalf("Ausfall an C: %s", time.Unix(int64(t0), 0).In(p.Zone))
	}
}

func TestFaktenZeilen(t *testing.T) {
	a := testAuskunft(t)
	p := a.p
	z, err := a.tag(context.Background(), p, testTag)
	if err != nil {
		t.Fatal(err)
	}
	k := &faktenKontext{p: p, z: z, tag: testTag, zone: a.zone, ort: func(int32) grenzen.Gebiet {
		return grenzen.Gebiet{Land: "Testland", Kreis: "Testkreis", Gemeinde: "Testdorf", AGS: "01234567"}
	}, schwelle: 60, jetzt: time.Unix(zeit(p, 23, 0), 0), quelle: "test",
		kalender: func(ags string) [3]string { return [3]string{"Feiertag", "Testtag " + ags[:2], ""} }}
	var l Lage
	basis := testTag.Basis(p.Zone)
	sp := datenbank.Spalten["ankunft"]
	wert := func(z []any, name string) any { return z[slices.Index(sp, name)] }
	// F4 (Index 3) fällt laut testQuelle aus
	z.Lage(p, 3, basis, Ist, &l)
	zs := k.zeilen(3, &l)
	a3, e3 := p.Positionen(3)
	if len(zs) != int(e3-a3) {
		t.Fatalf("eine Zeile je Halt: %d", len(zs))
	}
	if wert(zs[0], "status") != "ausgefallen" || wert(zs[0], "ist_an") != (*time.Time)(nil) || wert(zs[0], "echtzeit") != uint8(1) || wert(zs[0], "bundesland") != "Testland" ||
		wert(zs[0], "landkreis") != "Testkreis" || wert(zs[0], "gemeinde") != "Testdorf" || wert(zs[0], "ags") != "01234567" ||
		wert(zs[0], "tagesart") != "Feiertag" || wert(zs[0], "feiertag") != "Testtag 01" || wert(zs[0], "ferien") != "" ||
		wert(zs[0], "wetter") != "" || wert(zs[0], "wetter_ereignis") != "" {
		t.Fatalf("Ausfall: %v", zs[0])
	}
	if wert(zs[0], "vorlauf_s") == (*int32)(nil) {
		t.Fatal("Vorlauf des Ausfalls fehlt")
	}
	// F1 (Index 0) ohne Echtzeit, Station statt Bahnsteig
	z.Lage(p, 0, basis, Ist, &l)
	zs = k.zeilen(0, &l)
	if wert(zs[0], "status") != "ohne_echtzeit" || wert(zs[0], "echtzeit") != uint8(0) || wert(zs[0], "linie") != "RE1" || wert(zs[0], "verkehrsmittel") != "zug" {
		t.Fatalf("ohne Echtzeit: %v", zs[0])
	}
	if wert(zs[1], "station") != "B" || wert(zs[1], "halt") != "Bahnhof Gleis 1" || wert(zs[1], "minute") != uint16(8*60+10) {
		t.Fatalf("Station und Minute: %v", zs[1])
	}
	if wert(zs[0], "lage") != "start" || wert(zs[len(zs)-1], "lage") != "ziel" || (len(zs) > 2 && wert(zs[1], "lage") != "unterwegs") {
		t.Fatalf("Lage im Laufweg: %v … %v", zs[0], zs[len(zs)-1])
	}
	for _, z := range zs {
		if len(z) != len(sp) {
			t.Fatalf("Spaltenzahl %d statt %d", len(z), len(sp))
		}
	}
}

func TestFaktenAlleAusgelassenGiltAlsAusfall(t *testing.T) {
	p := testPlan(t)
	z := NeueZeitleiste(testTag)
	t0 := uint32(zeit(p, 7, 0))
	// F2 (Index 1): beide Halte ausgelassen, wie gtfs.de Ausfälle meldet
	z.Fuege(p, "rt", 1, []uint32{1, 2}, []uint32{t0, t0}, []int64{0, 0}, []int64{0, 0}, []uint8{1, 1}, []uint8{0, 0})
	// F3 (Index 2): nur der zweite Halt ausgelassen
	z.Fuege(p, "rt", 2, []uint32{2}, []uint32{t0}, []int64{0}, []int64{0}, []uint8{1}, []uint8{0})
	zone, _ := time.LoadLocation("Europe/Berlin")
	k := &faktenKontext{p: p, z: z, tag: testTag, zone: zone, ort: func(int32) grenzen.Gebiet { return grenzen.Gebiet{} }, schwelle: 60, jetzt: time.Unix(zeit(p, 23, 0), 0)}
	sp := datenbank.Spalten["ankunft"]
	st := slices.Index(sp, "status")
	var l Lage
	basis := testTag.Basis(p.Zone)
	z.Lage(p, 1, basis, Ist, &l)
	for _, r := range k.zeilen(1, &l) {
		if r[st] != "ausgefallen" {
			t.Fatalf("alle Halte ausgelassen gilt als Ausfall: %v", r[st])
		}
	}
	z.Lage(p, 2, basis, Ist, &l)
	zs := k.zeilen(2, &l)
	if zs[0][st] != "gefahren" || zs[1][st] != "ausgelassen" {
		t.Fatalf("teilweise ausgelassen: %v %v", zs[0][st], zs[1][st])
	}
}

func TestZielAusEndhalt(t *testing.T) {
	p := testPlan(t)
	p.Fahrten[0].Ziel = ""
	p.ZieleErgaenzen()
	if p.Fahrten[0].Ziel != "Christusplatz" {
		t.Fatalf("Ziel aus dem letzten Halt: %q", p.Fahrten[0].Ziel)
	}
	p.Fahrten[2].Ziel = "Eigenes Ziel"
	p.ZieleErgaenzen()
	if p.Fahrten[2].Ziel != "Eigenes Ziel" {
		t.Fatal("ein gemeldetes Ziel bleibt")
	}
}

func TestOhneSollzeiten(t *testing.T) {
	p := testPlan(t)
	// F8: drei Halte mit derselben Zeit (wie BSAG und üstra im DELFI-Fahrplan)
	p.FuegeFahrt(Fahrt{ID: "F8", Linie: 0, Kalender: 0}, []int32{0, 1, 3}, []uint32{1, 2, 3}, []int32{uhr(9, 0), uhr(9, 0), uhr(9, 0)}, []int32{uhr(9, 0), uhr(9, 0), uhr(9, 0)})
	p.Indexe([]uint64{1000, 1001, 1002, 1003, 1004, 1005, 1006, 1007})
	if n := p.MarkiereOhneSollzeiten(3); n != 1 || !p.Fahrten[7].OhneSollzeiten || p.Fahrten[0].OhneSollzeiten {
		t.Fatalf("Mindesthalte 3: %d markiert", n)
	}
	if n := p.MarkiereOhneSollzeiten(4); n != 0 || p.Fahrten[7].OhneSollzeiten {
		t.Fatalf("Mindesthalte 4: %d markiert", n)
	}
	if n := p.MarkiereOhneSollzeiten(0); n != 0 {
		t.Fatalf("abgeschaltet: %d markiert", n)
	}
	p.MarkiereOhneSollzeiten(3)
	z := NeueZeitleiste(testTag)
	z.Fuege(p, "rt", 7, []uint32{2}, []uint32{uint32(zeit(p, 9, 5))}, []int64{zeit(p, 9, 12)}, []int64{0}, []uint8{0}, []uint8{0})
	k := &faktenKontext{p: p, z: z, tag: testTag, zone: p.Zone, ort: func(int32) grenzen.Gebiet {
		return grenzen.Gebiet{Land: "Testland", Kreis: "Testkreis", Gemeinde: "Testdorf", AGS: "01234567"}
	}, schwelle: 60, jetzt: time.Unix(zeit(p, 23, 0), 0), quelle: "test"}
	var l Lage
	z.Lage(p, 7, testTag.Basis(p.Zone), Ist, &l)
	sp := datenbank.Spalten["ankunft"]
	for _, zeile := range k.zeilen(7, &l) {
		if zeile[slices.Index(sp, "status")] != "ohne_sollzeiten" || zeile[slices.Index(sp, "echtzeit")] != uint8(0) || zeile[slices.Index(sp, "verspaetung_s")] != int32(0) {
			t.Fatalf("Zeile einer Fahrt ohne Sollzeiten: %v", zeile)
		}
	}
}
