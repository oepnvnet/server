package rekonstruktion

import (
	"testing"
	"time"
)

// irisPlan: ICE 100 A 8:00 → B 9:00/9:02 → C 10:00, ICE 200 A 8:00 → C 9:30, Bus 100 A 9:00 → D 9:20 (andere
// Klasse, gleiche Nummer), RE 300 zweimal mit gleicher Nummer und Zeit (mehrdeutig).
func irisPlan(t *testing.T) *Fahrplan {
	t.Helper()
	zone, _ := time.LoadLocation("Europe/Berlin")
	p := &Fahrplan{Quelle: "delfi_original_gtfs", Version: "test", Zone: zone}
	p.Halte = []Halt{{ID: "A", Name: "A", Station: -1}, {ID: "B", Name: "B", Station: -1}, {ID: "C", Name: "C", Station: -1}, {ID: "D", Name: "D", Station: -1}}
	p.Linien = []Linie{{ID: "L1", Name: "ICE 1", Typ: 101}, {ID: "L2", Name: "Bus", Typ: 3}, {ID: "L3", Name: "RE3", Typ: 106}}
	p.Kalender = []Kalender{{ID: "immer", Tage: 0x7f, Von: testTag - 30, Bis: testTag + 30}}
	fahrt := func(id, nummer string, linie int32, halte []int32, an, ab []int32) {
		seq := make([]uint32, len(halte))
		for i := range seq {
			seq[i] = uint32(i + 1)
		}
		p.FuegeFahrt(Fahrt{ID: id, Nummer: nummer, Linie: linie, Kalender: 0}, halte, seq, an, ab)
	}
	fahrt("F1", "100", 0, []int32{0, 1, 2}, []int32{uhr(8, 0), uhr(9, 0), uhr(10, 0)}, []int32{uhr(8, 0), uhr(9, 2), uhr(10, 0)})
	fahrt("F2", "200", 0, []int32{0, 2}, []int32{uhr(8, 0), uhr(9, 30)}, []int32{uhr(8, 0), uhr(9, 30)})
	fahrt("F3", "100", 1, []int32{0, 3}, []int32{uhr(9, 0), uhr(9, 20)}, []int32{uhr(9, 0), uhr(9, 20)})
	fahrt("F4", "300", 2, []int32{0, 3}, []int32{uhr(7, 0), uhr(7, 30)}, []int32{uhr(7, 0), uhr(7, 30)})
	fahrt("F5", "300", 2, []int32{0, 3}, []int32{uhr(7, 0), uhr(7, 30)}, []int32{uhr(7, 0), uhr(7, 30)})
	hashes := make([]uint64, len(p.Fahrten))
	for i := range hashes {
		hashes[i] = uint64(2000 + i)
	}
	p.Indexe(hashes)
	return p
}

// Meldungen aus IRIS finden ihre Fahrt über Zugnummer und Soll-Minute: Ankunft und Abfahrt getrennt, Ausfall eines
// Halts als ausgelassen, mehrdeutige Schlüssel und andere Verkehrsklassen bleiben ohne Fahrt. Neben
// einer anderen Quelle gilt je Halt die jüngste Meldung.
func TestIRISEchtzeit(t *testing.T) {
	p := irisPlan(t)
	idx := irisIndex(p, testTag, []string{"zug"})
	z := NeueZeitleiste(testTag)
	z.SetzeVorrang([]string{"delfi_original_rt", "iris"})
	abruf := uint32(zeit(p, 9, 30))
	zeilen := []irisZeile{
		{zug: "100", soll: zeit(p, 9, 0), ist: zeit(p, 9, 7), t: abruf},                // F1 Ankunft B +7
		{zug: "100", soll: zeit(p, 9, 2), ist: zeit(p, 9, 9), t: abruf, abfahrt: true}, // F1 Abfahrt B +7
		{zug: "100", soll: zeit(p, 10, 0), t: abruf, ausfall: true},                    // F1 C fällt aus
		{zug: "200", soll: zeit(p, 9, 30), ist: zeit(p, 9, 45), t: abruf},              // F2 Ankunft C +15
		{zug: "300", soll: zeit(p, 7, 30), ist: zeit(p, 7, 35), t: abruf},              // mehrdeutig
		{zug: "999", soll: zeit(p, 9, 0), ist: zeit(p, 9, 1), t: abruf},                // unbekannt
	}
	// F2 hat schon DELFI-Echtzeit aus demselben Abruf: IRIS ergänzt
	z.FuegePositionen(p, "delfi_original_rt", 1, []int32{1}, []uint32{abruf}, []int64{zeit(p, 9, 33)}, []int64{0}, []uint8{0}, []uint8{0})
	e := z.fuegeIRIS(p, "iris", idx, zeilen)
	if e.Zugeordnet != 4 || e.Mehrdeutig != 1 || e.OhneFahrt != 1 {
		t.Fatalf("Ergebnis: %+v", e)
	}
	var l Lage
	basis := testTag.Basis(p.Zone)
	z.Lage(p, 0, basis, Ist, &l)
	if z.QuelleVon(0) != "iris" || !l.Echtzeit || l.An[1] != zeit(p, 9, 7) || l.Ab[1] != zeit(p, 9, 9) || l.Bedient[2] {
		t.Fatalf("F1: Quelle %q, %+v", z.QuelleVon(0), l)
	}
	z.Lage(p, 1, basis, Ist, &l)
	if z.QuelleVon(1) != "delfi_original_rt" || l.An[1] != zeit(p, 9, 45) {
		t.Fatalf("F2 mit beiden Quellen: Quelle %q, %+v", z.QuelleVon(1), l)
	}
	if z.HatEchtzeit(2) || z.HatEchtzeit(3) || z.HatEchtzeit(4) {
		t.Fatal("Bus und mehrdeutige Fahrten ohne Echtzeit")
	}
	// mit Bussen als Klasse findet der Bus seine Meldung (gleiche Nummer, andere Minute als der ICE)
	if idx := irisIndex(p, testTag, []string{"zug", "bus"}); len(idx) == 0 {
		t.Fatal("Index leer")
	} else if ziel, _ := idx.finde("100", zeit(p, 9, 20)/60); ziel.f != 2 {
		t.Fatalf("Bus im Index: %+v", ziel)
	}
}

// IRIS und eine andere Quelle zu derselben Fahrt (Prüfung vom 24.12.2026): Ausfälle kommen aus IRIS und bleiben, bis IRIS
// sie zurücknimmt; Zeiten aus IRIS gelten, wenn der Zug schon da war, sonst nichts bekannt ist oder sie später sind.
func TestIRISNebenDELFI(t *testing.T) {
	const delfi, iris = "delfi_original_rt", "iris"
	type meldung struct {
		quelle  string
		h, m    int // Abrufzeit
		halt    int32
		plus    int // Verspätung in Minuten
		ausfall bool
	}
	p := testPlan(t)
	basis := testTag.Basis(p.Zone)
	for _, f := range []struct {
		name      string
		meldungen []meldung
		plus      [3]int
		faehrt    [3]bool
		quelle    string
	}{
		// F1 fährt 8:00, 8:10, 8:30
		{"Ausfall kennt nur IRIS", []meldung{{delfi, 7, 0, 0, 0, false}, {iris, 7, 5, 0, 0, true}, {iris, 7, 5, 1, 0, true}, {iris, 7, 5, 2, 0, true}, {delfi, 7, 40, 0, 0, false}, {delfi, 7, 40, 1, 2, false}},
			[3]int{0, 2, 2}, [3]bool{}, delfi},
		{"Ausfall zurückgenommen", []meldung{{iris, 7, 5, 1, 0, true}, {iris, 7, 30, 1, 3, false}, {delfi, 7, 40, 0, 0, false}}, [3]int{0, 3, 3}, [3]bool{true, true, true}, delfi},
		{"Ausfall auf einem Teil der Strecke", []meldung{{delfi, 7, 0, 0, 0, false}, {iris, 7, 5, 0, 0, false}, {iris, 7, 5, 2, 0, true}}, [3]int{0, 0, 0}, [3]bool{true, true, false}, delfi},
		{"Halt ohne Angabe zwischen Ausfällen", []meldung{{iris, 7, 5, 0, 0, true}, {iris, 7, 5, 2, 0, true}}, [3]int{0, 0, 0}, [3]bool{}, iris},
		{"IRIS nennt mehr Verspätung", []meldung{{delfi, 7, 50, 1, 0, false}, {iris, 7, 51, 1, 23, false}}, [3]int{0, 23, 23}, [3]bool{true, true, true}, delfi},
		{"ältere, kleinere Prognose aus IRIS", []meldung{{delfi, 7, 50, 1, 15, false}, {iris, 7, 51, 1, 5, false}}, [3]int{0, 15, 15}, [3]bool{true, true, true}, delfi},
		{"IRIS nach der Abfahrt", []meldung{{delfi, 7, 50, 1, 15, false}, {iris, 8, 16, 1, 5, false}}, [3]int{0, 5, 5}, [3]bool{true, true, true}, delfi},
		{"DELFI danach neuer", []meldung{{iris, 7, 50, 1, 5, false}, {delfi, 7, 55, 1, 9, false}}, [3]int{0, 9, 9}, [3]bool{true, true, true}, delfi},
	} {
		for _, abgeschlossen := range []bool{false, true} {
			z := NeueZeitleiste(testTag)
			z.SetzeVorrang([]string{delfi, "vbb_rt", iris})
			for _, m := range f.meldungen {
				st := uint8(0)
				ist := basis + int64(p.An[m.halt]) + int64(m.plus)*60
				if m.ausfall {
					st, ist = 1, 0
				}
				z.fuege(p, m.quelle, 0, []int32{m.halt}, []uint32{uint32(zeit(p, m.h, m.m))}, []int64{ist}, []int64{ist}, []uint8{st}, []uint8{0}, m.quelle == iris)
			}
			if abgeschlossen {
				z.Abschliessen()
			}
			var l Lage
			z.Lage(p, 0, basis, Ist, &l)
			var plus [3]int
			for i := range plus {
				plus[i] = int(l.An[i]-basis-int64(p.An[i])) / 60
			}
			if plus != f.plus || [3]bool(l.Bedient) != f.faehrt || z.QuelleVon(0) != f.quelle || !l.Echtzeit {
				t.Errorf("%s (abgeschlossen %v): %+v min, fährt %v, Quelle %q; erwartet %+v, %v, %q", f.name, abgeschlossen, plus, l.Bedient, z.QuelleVon(0), f.plus, f.faehrt, f.quelle)
			}
		}
	}
	// eine Quelle mit höherem Rang verdrängt die andere, die Angaben aus IRIS bleiben
	z := NeueZeitleiste(testTag)
	z.SetzeVorrang([]string{delfi, "vbb_rt", iris})
	melde := func(quelle string, halt int32, plus int64) {
		z.fuege(p, quelle, 0, []int32{halt}, []uint32{uint32(zeit(p, 7, 50))}, []int64{0}, []int64{basis + int64(p.Ab[halt]) + plus*60}, []uint8{0}, []uint8{0}, quelle == iris)
	}
	melde("vbb_rt", 0, 30)
	melde(iris, 2, 40)
	melde(delfi, 1, 6)
	melde("vbb_rt", 0, 31)
	var l Lage
	z.Lage(p, 0, basis, Ist, &l)
	if l.Ab[0] != zeit(p, 8, 0) || l.Ab[1] != zeit(p, 8, 16) || l.Ab[2] != zeit(p, 9, 10) || z.QuelleVon(0) != delfi || z.Verdraengt()["vbb_rt"] != 2 {
		t.Fatalf("Rang: %v, Quelle %q, verdrängt %v", l.Ab, z.QuelleVon(0), z.Verdraengt())
	}
}
