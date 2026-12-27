package rekonstruktion

import (
	"fmt"
	"slices"
	"strings"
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

// Dritte Prüfung vom 25.12.2026, Befunde 29, 32, 34 und 35, an F1 (8:00, 8:10, 8:30).
func TestAnkunftBleibtBelegt(t *testing.T) {
	const delfi = "delfi_original_rt"
	p := testPlan(t)
	basis := testTag.Basis(p.Zone)
	um := func(h, m int) uint32 { return uint32(zeit(p, h, m)) }
	neu := func() *Zeitleiste {
		z := NeueZeitleiste(testTag)
		z.SetzeVorrang([]string{delfi, "iris"})
		return z
	}
	var l Lage
	aus := func(z *Zeitleiste, h, m int) {
		z.fuegeFahrtStatus(p, delfi, map[int32][]statusWechsel{0: {{um(h, m), fahrtFaelltAus}}}, nil, nil)
	}

	// 29: IRIS nennt um 8:11 die Ankunft in B, um 8:12 eine Abfahrt um 8:20; um 8:13 fällt die Fahrt aus. In B war sie.
	z := neu()
	b := zeit(p, 8, 10)
	z.fuege(p, "iris", 0, []int32{1, 1}, []uint32{um(8, 11), um(8, 12)}, []int64{b, 0}, []int64{0, b + 600}, []uint8{0, 0}, []uint8{0, 0}, true)
	aus(z, 8, 13)
	z.Lage(p, 0, basis, Ist, &l)
	if l.Ausgefallen || !l.Bedient[0] || !l.Bedient[1] || l.AnAus[1] || !l.AbAus[1] || l.Bedient[2] {
		t.Errorf("29: %+v", l)
	}

	// 32: DELFI hat zu B keine Daten mehr; die ältere Prognose aus IRIS gilt damit nicht weiter
	z = neu()
	irisMeldung{"iris", 7, 0, 1, 20, false}.in(z, p, 0)
	z.fuege(p, delfi, 0, []int32{1}, []uint32{um(7, 30)}, []int64{0}, []int64{0}, []uint8{2}, []uint8{0}, false)
	if s := lageText(z, p, 0); s != "+0 +0 +0 ausgefallen=false" {
		t.Errorf("32: %s", s)
	}
	irisMeldung{"iris", 8, 40, 1, 12, false}.in(z, p, 0) // danach nennt IRIS sie wieder
	if s := lageText(z, p, 0); s != "+0 +12 +12 ausgefallen=false" {
		t.Errorf("32, danach: %s", s)
	}

	// 34: Ein zurückgenommener Ausfall aus IRIS widerspricht dem späteren der ganzen Fahrt nicht
	z = neu()
	irisMeldung{"iris", 7, 0, 1, 0, true}.in(z, p, 0)
	irisMeldung{"iris", 7, 10, 1, 0, false}.in(z, p, 0)
	aus(z, 7, 30)
	if s := lageText(z, p, 0); s != "- - - ausgefallen=true" {
		t.Errorf("34: %s", s)
	}

	// 35: Die Prognose, B zwei Minuten zu früh, kündigt die fünf Minuten Verspätung nicht an
	z = neu()
	irisMeldung{"iris", 7, 0, 1, -2, false}.in(z, p, 0)
	irisMeldung{delfi, 7, 40, 1, 5, false}.in(z, p, 0)
	z.Lage(p, 0, basis, Ist, &l)
	if t0, ok := l.ErsteAbweichung(1, 60); !ok || t0 != um(7, 40) {
		t.Errorf("35: angekündigt %s", time.Unix(int64(t0), 0).In(p.Zone).Format("15:04"))
	}

	// 50: DELFI nennt erst nur die Abfahrt fünf Minuten später. Die kleinere Prognose von IRIS zur Ankunft weicht ihr und kündigt
	// nichts an; das tut erst DELFI mit der Ankunft.
	z = neu()
	delfiHalt := func(m int, an, ab int64) {
		soll := func(d int64) int64 {
			if d < 0 {
				return 0
			}
			return zeit(p, 8, 10) + d*60
		}
		z.FuegePositionen(p, delfi, 0, []int32{1}, []uint32{um(7, m)}, []int64{soll(an)}, []int64{soll(ab)}, []uint8{0}, []uint8{0})
	}
	delfiHalt(0, -1, 5)
	irisMeldung{"iris", 7, 10, 1, 2, false}.in(z, p, 0)
	delfiHalt(40, 5, 5)
	z.Lage(p, 0, basis, Ist, &l)
	if t0, ok := l.ErsteAbweichung(1, 60); !ok || t0 != um(7, 40) {
		t.Errorf("50: angekündigt %s", time.Unix(int64(t0), 0).In(p.Zone).Format("15:04"))
	}
}

// Fällt eine Fahrt aus und fährt im selben Abruf eine andere an ihrer Stelle, erfährt niemand am Bahnsteig von einem Ausfall
// (Befund 33). Kommt der Ersatz erst später, war sie bis dahin ausgefallen; fällt auch er aus, ist sie es ab dann (Befund 49).
func TestBekanntAbMitErsatz(t *testing.T) {
	p := testPlan(t)
	basis := testTag.Basis(p.Zone)
	a, e := p.Positionen(0)
	for _, f := range []struct {
		ersatz  int // Minute nach 7 Uhr
		faellt  int // auch der Ersatz fällt aus, 0: nicht
		bekannt int // ab dann weiß es, wer am Bahnsteig wartet, 0: nie
		amEnde  string
	}{{30, 0, 0, "+0 +0 +0 ausgefallen=false"}, {40, 0, 30, "+0 +0 +0 ausgefallen=false"}, {30, 45, 45, "- - - ausgefallen=true"}} {
		z := NeueZeitleiste(testTag)
		um := func(m int) uint32 { return uint32(zeit(p, 7, m)) }
		var halte []zusatzMeldung
		for i := a; i < e; i++ {
			halte = append(halte, zusatzMeldung{"neu", zusatzHalt{uint32(i - a), stationsTeil(p.Halte[p.HaltIdx[i]].ID)}, zusatzSoll{um(f.ersatz), (basis + int64(p.Ab[i])) / 60}})
		}
		ersatz := []statusWechsel{{um(f.ersatz), fahrtZusaetzlich}}
		if f.faellt > 0 {
			ersatz = append(ersatz, statusWechsel{um(f.faellt), fahrtFaelltAus})
		}
		z.fuegeFahrtStatus(p, "rt", map[int32][]statusWechsel{0: {{um(30), fahrtFaelltAus}}}, map[string][]statusWechsel{"neu": ersatz}, halte)
		t0, ok := z.BekanntAb(p, 0, basis, 1, um(29), Ist, new(Lage))
		if ok != (f.bekannt > 0) || ok && t0 != um(f.bekannt) {
			t.Errorf("Ersatz um 7:%d: Ausfall bekannt %v ab %d", f.ersatz, ok, t0)
		}
		if s := lageText(z, p, 0); s != f.amEnde {
			t.Errorf("Ersatz um 7:%d: %s", f.ersatz, s)
		}
	}
}

// Eine nachgeladene frühere Meldung legt den Halt der zusätzlichen Fahrt auf eine andere Zeit: Sie ersetzt die ausgefallene nicht mehr.
// Damit fällt der Vermerk weg, und Antworten im Speicher müssen das merken. Dieselbe Meldung noch einmal ändert nichts.
func TestVermerkDesErsatzesFaelltWeg(t *testing.T) {
	p := testPlan(t)
	z := NeueZeitleiste(testTag)
	basis := testTag.Basis(p.Zone)
	a, e := p.Positionen(0)
	melde := func(minute, spaeter int) {
		um := uint32(zeit(p, 7, minute))
		var halte []zusatzMeldung
		for i := a; i < e; i++ {
			halte = append(halte, zusatzMeldung{"neu", zusatzHalt{uint32(i - a), stationsTeil(p.Halte[p.HaltIdx[i]].ID)}, zusatzSoll{um, (basis+int64(p.Ab[i]))/60 + int64(spaeter)}})
		}
		z.fuegeFahrtStatus(p, "rt", map[int32][]statusWechsel{0: {{uint32(zeit(p, 7, 30)), fahrtFaelltAus}}}, map[string][]statusWechsel{"neu": {{uint32(zeit(p, 7, 30)), fahrtZusaetzlich}}}, halte)
	}
	melde(30, 0)
	vorher := z.fassung.Load()
	if s := lageText(z, p, 0); !strings.HasSuffix(s, "ausgefallen=false") {
		t.Fatalf("mit Ersatz: %s", s)
	}
	if melde(30, 0); z.fassung.Load() != vorher {
		t.Error("dieselbe Meldung zählt als Änderung")
	}
	melde(20, 120)
	if s := lageText(z, p, 0); !strings.HasSuffix(s, "ausgefallen=true") || z.fassung.Load() == vorher {
		t.Errorf("ohne Ersatz: %s, Fassung %d nach %d", s, z.fassung.Load(), vorher)
	}
}

// Nur IRIS meldet zum Zug: A 0:43 mit +24, B an 1:17, ab 1:45 (28 Minuten Halt), C 2:29, D 3:00. Am langen Halt holt er auf, und
// die kleinere Abfahrt aus IRIS gilt für alles danach. An einem kurzen Halt gilt eine kleinere Prognose nur, wenn sie jünger ist
// und deutlich weniger nennt; eine andere Quelle geht vor.
func TestIRISVerspaetungAufgeholt(t *testing.T) {
	zone, _ := time.LoadLocation("Europe/Berlin")
	for _, f := range []struct {
		name     string
		halt     int32 // geplante Minuten in B
		quelle   string
		anB, abB int // Verspätung in B laut IRIS, Minuten
		um       int // Minute des Abrufs für B, der für A war um 0:50
		soll     string
	}{
		{"langer Halt, gleicher Abruf", 28, "iris", 19, 8, 50, "+24 +24/+8 +8 +8"},
		{"langer Halt, älterer Abruf", 28, "iris", 19, 8, 20, "+24 +24/+8 +8 +8"},
		{"kurzer Halt, gleicher Abruf", 2, "iris", 8, 8, 50, "+24 +24/+24 +24 +24"},
		{"kurzer Halt, jünger, deutlich weniger", 2, "iris", 8, 8, 55, "+24 +8/+8 +8 +8"},
		{"kurzer Halt, jünger, wenig Unterschied", 2, "iris", 19, 19, 55, "+24 +24/+24 +24 +24"},
		{"langer Halt, die Verspätung kommt aus DELFI", 28, "delfi_original_rt", 19, 8, 55, "+24 +24/+24 +24 +24"},
	} {
		p := &Fahrplan{Quelle: "delfi_original_gtfs", Version: "test", Zone: zone}
		p.Halte = []Halt{{ID: "A", Name: "A", Station: -1}, {ID: "B", Name: "B", Station: -1}, {ID: "C", Name: "C", Station: -1}, {ID: "D", Name: "D", Station: -1}}
		p.Linien = []Linie{{ID: "L1", Name: "NJ", Typ: 105}}
		p.Kalender = []Kalender{{ID: "immer", Tage: 0x7f, Von: testTag - 30, Bis: testTag + 30}}
		an, ab := []int32{uhr(0, 43), uhr(1, 17), uhr(2, 29), uhr(3, 0)}, []int32{uhr(0, 43), uhr(1, 17) + f.halt*60, uhr(2, 31), uhr(3, 0)}
		p.FuegeFahrt(Fahrt{ID: "F", Nummer: "403"}, []int32{0, 1, 2, 3}, []uint32{1, 2, 3, 4}, an, ab)
		p.Indexe([]uint64{1})
		z := NeueZeitleiste(testTag)
		z.SetzeVorrang([]string{"delfi_original_rt", "iris"})
		basis := testTag.Basis(p.Zone)
		melde := func(quelle string, pos int32, m int, anPlus, abPlus int) {
			seite := func(soll int32, plus int) int64 { return basis + int64(soll) + int64(plus)*60 }
			z.fuege(p, quelle, 0, []int32{pos}, []uint32{uint32(zeit(p, 0, m))}, []int64{seite(an[pos], anPlus)}, []int64{seite(ab[pos], abPlus)}, []uint8{0}, []uint8{0}, quelle == "iris")
		}
		if f.um < 50 { // Meldungen kommen in der Reihenfolge ihres Abrufs
			melde("iris", 1, f.um, f.anB, f.abB)
			melde(f.quelle, 0, 50, 24, 24)
		} else {
			melde(f.quelle, 0, 50, 24, 24)
			melde("iris", 1, f.um, f.anB, f.abB)
		}
		var l Lage
		z.Lage(p, 0, basis, uint32(zeit(p, 1, 0)), &l)
		plus := func(ist int64, soll int32) int64 { return (ist - basis - int64(soll)) / 60 }
		ist := fmt.Sprintf("%+d %+d/%+d %+d %+d", plus(l.Ab[0], ab[0]), plus(l.An[1], an[1]), plus(l.Ab[1], ab[1]), plus(l.An[2], an[2]), plus(l.An[3], an[3]))
		if ist != f.soll {
			t.Errorf("%s: %s, erwartet %s", f.name, ist, f.soll)
		}
	}
}
