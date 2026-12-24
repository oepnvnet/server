package rekonstruktion

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/grenzen"
)

// irisMeldung ist eine Angabe einer Quelle zu einem Halt; plus ist die Verspätung in Minuten.
type irisMeldung struct {
	quelle  string
	h, m    int // Abrufzeit
	halt    int32
	plus    int
	ausfall bool
}

func (m irisMeldung) in(z *Zeitleiste, p *Fahrplan, f int32) {
	a, _ := p.Positionen(f)
	ist, st := z.Datum.Basis(p.Zone)+int64(p.An[a+m.halt])+int64(m.plus)*60, uint8(0)
	if m.ausfall {
		ist, st = 0, 1
	}
	z.fuege(p, m.quelle, f, []int32{m.halt}, []uint32{uint32(zeit(p, m.h, m.m))}, []int64{ist}, []int64{ist}, []uint8{st}, []uint8{0}, m.quelle == "iris")
}

// lageText nennt je Halt die Verspätung in Minuten, „-“ für einen Halt, der ausfällt.
func lageText(z *Zeitleiste, p *Fahrplan, f int32) string {
	var l Lage
	basis := z.Datum.Basis(p.Zone)
	z.Lage(p, f, basis, Ist, &l)
	a, _ := p.Positionen(f)
	s := ""
	for i := range l.An {
		if !l.Bedient[i] {
			s += "- "
			continue
		}
		s += fmt.Sprintf("%+d ", (l.An[i]-basis-int64(p.An[a+int32(i)]))/60)
	}
	return fmt.Sprintf("%sausgefallen=%v", s, l.Ausgefallen)
}

// Prüfung vom 24.12.2026, Befunde 3, 4, 5 und 10. F1 fährt 8:00, 8:10, 8:30.
func TestIRISAusfallGenau(t *testing.T) {
	const delfi, iris, vbb = "delfi_original_rt", "iris", "vbb_rt"
	for _, f := range []struct {
		name string
		m    []irisMeldung
		w    string
	}{
		{"nur ein Halt fällt aus, der Zug fährt", []irisMeldung{{delfi, 7, 0, 0, 0, false}, {delfi, 7, 0, 2, 0, false}, {iris, 7, 5, 1, 0, true}}, "+0 - +0 ausgefallen=false"},
		{"Rücknahme mit kleinerer Prognose", []irisMeldung{{delfi, 7, 0, 1, 15, false}, {iris, 7, 5, 1, 0, true}, {iris, 7, 30, 1, 5, false}}, "+0 +15 +15 ausgefallen=false"},
	} {
		for _, zu := range []bool{false, true} {
			p := testPlan(t)
			z := NeueZeitleiste(testTag)
			z.SetzeVorrang([]string{delfi, vbb, iris})
			for _, m := range f.m {
				m.in(z, p, 0)
			}
			if zu {
				z.Abschliessen()
			}
			if s := lageText(z, p, 0); s != f.w {
				t.Errorf("%s (abgeschlossen %v): %s, erwartet %s", f.name, zu, s, f.w)
			}
		}
	}
}

// Befund 4: Zwei Unternehmen nennen dieselbe Fahrt. IRIS meldet unter der behaltenen den Ausfall, DELFI unter der
// weggelassenen Pünktlichkeit; der Ausfall gilt.
func TestIRISAusfallBeiDoppelterFahrt(t *testing.T) {
	for _, zu := range []bool{false, true} {
		p := testPlan(t)
		z8 := []int32{uhr(8, 0), uhr(8, 10), uhr(8, 30)}
		p.FuegeFahrt(Fahrt{ID: "doppelt", Linie: 0}, []int32{0, 1, 3}, []uint32{1, 2, 3}, z8, z8)
		d := int32(len(p.Fahrten) - 1)
		z := NeueZeitleiste(testTag)
		z.SetzeVorrang([]string{"delfi_original_rt", "iris"})
		z.setzeDoppelte(p, map[int32][]int32{0: {d}})
		for k := range int32(3) {
			irisMeldung{"iris", 7, 0, k, 0, true}.in(z, p, 0)
		}
		irisMeldung{"delfi_original_rt", 7, 10, 0, 0, false}.in(z, p, d)
		if zu {
			z.Abschliessen()
		}
		if s := lageText(z, p, 0); s != "- - - ausgefallen=true" {
			t.Errorf("abgeschlossen %v: %s", zu, s)
		}
		if q := z.QuelleVon(0); q != "delfi_original_rt" {
			t.Errorf("Quelle %q", q)
		}
	}
}

// Befund 10: Eine Meldung ohne passenden Halt verdrängt die Echtzeit einer anderen Quelle nicht, in keiner Reihenfolge.
func TestUnpassendeMeldungVerdraengtNicht(t *testing.T) {
	p := testPlan(t)
	for _, zuerst := range []string{"vbb_rt", "delfi_original_rt"} {
		z := NeueZeitleiste(testTag)
		z.SetzeVorrang([]string{"delfi_original_rt", "vbb_rt", "iris"})
		gut := func() { irisMeldung{"vbb_rt", 7, 0, 1, 6, false}.in(z, p, 0) }
		if zuerst == "vbb_rt" {
			gut()
		}
		z.Fuege(p, "delfi_original_rt", 0, []uint32{99}, []uint32{uint32(zeit(p, 7, 5))}, []int64{zeit(p, 8, 0)}, []int64{0}, []uint8{0}, []uint8{0})
		if zuerst != "vbb_rt" {
			gut()
		}
		if s := lageText(z, p, 0); s != "+0 +6 +6 ausgefallen=false" || z.QuelleVon(0) != "vbb_rt" {
			t.Errorf("zuerst %s: %s, Quelle %q", zuerst, s, z.QuelleVon(0))
		}
	}
}

// IRIS meldet Ankunft und Abfahrt getrennt: Fällt nur die Abfahrt in B aus, endet der Zug dort und kam an. C fällt aus.
func TestIRISZugEndetVorzeitig(t *testing.T) {
	p := testPlan(t)
	z := NeueZeitleiste(testTag)
	basis := testTag.Basis(p.Zone)
	p.Fahrten[0].Nummer = "101"
	idx := irisIndex(p, testTag, []string{Verkehrsklasse(p.Linien[p.Fahrten[0].Linie].Typ)})
	b, c := basis+int64(uhr(8, 10)), basis+int64(uhr(8, 30))
	z.fuegeIRIS(p, "iris", idx, []irisZeile{{zug: "101", soll: b, t: uint32(zeit(p, 7, 0)), abfahrt: true, ausfall: true}, {zug: "101", soll: c, t: uint32(zeit(p, 7, 0)), ausfall: true}})
	z.fuegeIRISGeplant("iris", idx, []irisGeplantZeile{{zug: "101", an: b, ab: b}, {zug: "101", an: c}})
	var l Lage
	z.Lage(p, 0, basis, Ist, &l)
	if l.Ausgefallen || !l.Bedient[1] || l.AnAus[1] || !l.AbAus[1] || l.Bedient[2] || l.EndetNach(0) != 1 {
		t.Fatalf("%+v", l)
	}
	k := &faktenKontext{p: p, z: z, tag: testTag, zone: p.Zone, ort: func(int32) grenzen.Gebiet { return grenzen.Gebiet{} }, schwelle: 60, jetzt: time.Unix(zeit(p, 23, 0), 0)}
	status := slices.Index(datenbank.Spalten["ankunft"], "status")
	if zs := k.zeilen(0, &l); zs[1][status] != "gefahren" || zs[2][status] != "ausgelassen" {
		t.Errorf("Fakten: %v, %v", zs[1][status], zs[2][status])
	}
}

// Beginnt der Zug erst in B, verschiebt die letzte Prognose der ausgefallenen Ankunft dort seine Abfahrt nicht (S9 9347 am
// 14.12.2026: 50 Minuten zu spät statt pünktlich).
func TestIRISZugBeginntSpaeter(t *testing.T) {
	p := testPlan(t)
	z := NeueZeitleiste(testTag)
	basis := testTag.Basis(p.Zone)
	b := basis + int64(uhr(8, 10))
	z.FuegePositionen(p, "delfi_original_rt", 0, []int32{1, 1}, []uint32{uint32(zeit(p, 7, 0)), uint32(zeit(p, 7, 10))}, []int64{b + 3000, 0}, []int64{b + 3000, b + 60}, []uint8{0, 0}, []uint8{0, 0})
	z.fuege(p, "iris", 0, []int32{0, 1}, []uint32{uint32(zeit(p, 7, 5)), uint32(zeit(p, 7, 5))}, []int64{0, 0}, []int64{0, 0}, []uint8{irisAbAus, irisAnAus}, []uint8{0, 0}, true)
	z.nimm("iris", 0, []aenderung{{ps: 1 | irisGeplant<<12 | irisPs, an: keinWert, ab: 1}}, true)
	var l Lage
	z.Lage(p, 0, basis, Ist, &l)
	if l.Bedient[0] || !l.AnAus[1] || l.AbAus[1] || l.Ab[1] != b+60 || l.An[2] != basis+int64(uhr(8, 31)) {
		t.Fatalf("%+v", l)
	}
}

// Lässt die andere Quelle A und B nach einer großen Prognose aus und meldet IRIS die Abfahrt in B, gilt deren Zeit und nicht
// die alte Prognose (RE10a 19251 am 14.12.2026: 60 Minuten statt pünktlich).
func TestIRISNachAusgelassenemHalt(t *testing.T) {
	p := testPlan(t)
	z := NeueZeitleiste(testTag)
	for _, m := range []irisMeldung{{"rt", 7, 0, 0, 60, false}, {"rt", 7, 0, 1, 60, false}, {"rt", 7, 5, 0, 0, true}, {"rt", 7, 5, 1, 0, true}, {"iris", 7, 30, 1, 2, false}} {
		m.in(z, p, 0)
	}
	if s := lageText(z, p, 0); s != "- +2 +2 ausgefallen=false" {
		t.Error(s)
	}
}

// Halte, die IRIS nicht führt (0), fallen nur neben genügend ausgefallenen (2) mit aus.
func TestAusfaelleAufUnbekannteHalte(t *testing.T) {
	for _, f := range []struct{ iris, w string }{
		{"020", "020"}, {"00220", "22222"}, {"22000", "22000"}, {"22200", "22222"}, {"0022", "2222"},
		{"2002", "2222"}, {"20002", "20002"}, {"1202", "1222"}, {"2100", "2100"}, {"000", "000"},
	} {
		n := len(f.iris)
		iris, an, ab := make([][2]uint8, n), make([]bool, n), make([]bool, n)
		for i, c := range f.iris {
			iris[i] = [2]uint8{uint8(c - '0'), uint8(c - '0')}
		}
		ausfaelleAusIRIS(iris, an, ab)
		s := ""
		for i, c := range f.iris {
			if an[i] && ab[i] {
				c = '2'
			}
			s += string(c)
		}
		if s != f.w {
			t.Errorf("%s: %s, erwartet %s", f.iris, s, f.w)
		}
	}
}

// Ein Tag nennt nach dem Abschließen dieselben Zeiten wie vorher: Wiederholt IRIS seine Zeit, nachdem der Zug da war, zählt
// sie erst durch die Wiederholung (Befund 6). F1 soll 8:10 in B sein.
func TestAbschliessenBehaeltWiederholungAusIRIS(t *testing.T) {
	p := testPlan(t)
	z := NeueZeitleiste(testTag)
	for _, m := range []irisMeldung{{"rt", 8, 5, 1, 15, false}, {"iris", 8, 10, 1, 5, false}, {"iris", 8, 16, 1, 5, false}} {
		m.in(z, p, 0)
	}
	offen := lageText(z, p, 0)
	z.Abschliessen()
	if zu := lageText(z, p, 0); offen != "+0 +5 +5 ausgefallen=false" || zu != offen {
		t.Fatalf("offen %s, abgeschlossen %s", offen, zu)
	}
}

// Die Verspätung eines ausgelassenen Halts gilt danach nicht weiter (zweite Prüfung vom 24.12.2026, Befund 21).
func TestAusgelassenerHaltGibtNichtsWeiter(t *testing.T) {
	p := testPlan(t)
	z := NeueZeitleiste(testTag)
	irisMeldung{"rt", 7, 0, 1, 60, false}.in(z, p, 0)
	irisMeldung{"rt", 7, 10, 1, 0, true}.in(z, p, 0)
	if s := lageText(z, p, 0); s != "+0 - +0 ausgefallen=false" {
		t.Error(s)
	}
}

// Fällt der Zug unter einer seiner beiden Kennungen aus, fällt er aus, auch wenn die andere vorher pünktlich hieß (Befund 22).
func TestAusfallUnterEinerKennung(t *testing.T) {
	p := testPlan(t)
	z8 := []int32{uhr(8, 0), uhr(8, 10), uhr(8, 30)}
	p.FuegeFahrt(Fahrt{ID: "doppelt", Linie: 0}, []int32{0, 1, 3}, []uint32{1, 2, 3}, z8, z8)
	d := int32(len(p.Fahrten) - 1)
	z := NeueZeitleiste(testTag)
	z.setzeDoppelte(p, map[int32][]int32{0: {d}})
	irisMeldung{"rt", 7, 0, 1, 0, false}.in(z, p, d)
	z.fuegeFahrtStatus(p, "rt", map[int32][]statusWechsel{0: {{uint32(zeit(p, 7, 30)), fahrtFaelltAus}}}, nil, nil)
	if s := lageText(z, p, 0); s != "- - - ausgefallen=true" {
		t.Error(s)
	}
	irisMeldung{"rt", 7, 40, 1, 3, false}.in(z, p, d) // danach meldet die andere ihn wieder fahrend
	if s := lageText(z, p, 0); s != "+0 +3 +3 ausgefallen=false" {
		t.Error(s)
	}
}

// Nimmt IRIS nur den Ausfall der Ankunft zurück, ohne Zeit, bleibt die Abfahrt gestrichen (Befund 25). Und eine gestrichene
// Abfahrt ist keine Warnung für die Ankunft, die zählt (Befund 26).
func TestIRISSeitenGetrennt(t *testing.T) {
	p := testPlan(t)
	p.Fahrten[0].Nummer = "101"
	idx := irisIndex(p, testTag, []string{Verkehrsklasse(p.Linien[p.Fahrten[0].Linie].Typ)})
	b := testTag.Basis(p.Zone) + int64(uhr(8, 10))
	um := func(m int) uint32 { return uint32(zeit(p, 7, m)) }
	z := NeueZeitleiste(testTag)
	z.fuegeIRIS(p, "iris", idx, []irisZeile{{zug: "101", soll: b, t: um(0), ausfall: true}, {zug: "101", soll: b, t: um(0), abfahrt: true, ausfall: true}, {zug: "101", soll: b, t: um(5)}})
	var l Lage
	if z.Lage(p, 0, testTag.Basis(p.Zone), Ist, &l); l.AnAus[1] || !l.AbAus[1] || !l.Bedient[1] {
		t.Errorf("Rücknahme der Ankunft: %+v", l)
	}
	z = NeueZeitleiste(testTag)
	z.fuegeIRIS(p, "iris", idx, []irisZeile{{zug: "101", soll: b, t: um(0), abfahrt: true, ausfall: true}})
	z.fuegeIRISGeplant("iris", idx, []irisGeplantZeile{{"101", b, b}})
	z.Lage(p, 0, testTag.Basis(p.Zone), Ist, &l)
	if t0, ok := l.ErsteAbweichung(1, 60); ok || l.AnAus[1] {
		t.Errorf("Warnung für eine Ankunft, die gilt: %d", t0)
	}
}
