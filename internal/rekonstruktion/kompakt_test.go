package rekonstruktion

import (
	"slices"
	"testing"
	"unsafe"
)

// Eine Echtzeitangabe belegt 8 Byte; die Abrufzeit liegt auf dem Raster der Zeitleiste (Vorgabe 3 s, hier auch 7 s).
func TestKompakteAenderung(t *testing.T) {
	if n := unsafe.Sizeof(aenderung{}); n != 8 {
		t.Fatalf("aenderung belegt %d Byte, erwartet 8", n)
	}
	p := testPlan(t)
	basis := testTag.Basis(p.Zone)
	a, _ := p.Positionen(0)
	soll := func(k int) int64 { return basis + int64(p.An[a+int32(k)]) }
	for _, raster := range []int{3, 7} {
		z := NeueZeitleisteMit(testTag, raster)
		t1, t2 := uint32(zeit(p, 7, 0)), uint32(zeit(p, 7, 30))
		// Abruf 07:00 und 07:30: Halt 1 erst +2 min, dann +5 min; dazu eine Angabe an einer Position jenseits des Formats
		z.FuegePositionen(p, "q", 0, []int32{1, maxPos + 1}, []uint32{t1, t1}, []int64{soll(1) + 120, 0}, []int64{0, 0}, []uint8{0, 0}, []uint8{0, 0})
		z.FuegePositionen(p, "q", 0, []int32{1}, []uint32{t2}, []int64{soll(1) + 300}, []int64{0}, []uint8{0}, []uint8{0})
		var l Lage
		z.Lage(p, 0, basis, t1, &l)
		if l.An[1] != soll(1)+120 {
			t.Fatalf("Raster %d: Stand 07:00 An %d, erwartet %d", raster, l.An[1]-soll(1), 120)
		}
		z.Lage(p, 0, basis, t2-uint32(raster), &l)
		if l.An[1] != soll(1)+120 {
			t.Fatalf("Raster %d: kurz vor 07:30 schon der neue Wert", raster)
		}
		z.Lage(p, 0, basis, Ist, &l)
		if l.An[1] != soll(1)+300 {
			t.Fatalf("Raster %d: Ist An %d", raster, l.An[1]-soll(1))
		}
		if tt, ok := z.ErsteAbweichung(0, 1, 60); !ok || tt > t1 || t1-tt >= uint32(raster) {
			t.Fatalf("Raster %d: erste Abweichung %d, erwartet höchstens %d s vor %d", raster, tt, raster, t1)
		}
		if zeilen, unpassend := z.Umfang(); zeilen != 2 || unpassend != 1 {
			t.Fatalf("Raster %d: %d Zeilen, %d unpassend", raster, zeilen, unpassend)
		}
		// Ränder des Fensters: davor Schritt 0, danach der letzte; Ist umfasst alles
		if z.schritt(z.t0-1) != 0 || z.schritt(z.t0+uint32(raster)*70000) != 65535 || z.bisSchritt(Ist) != 65535 {
			t.Fatalf("Raster %d: Ränder falsch", raster)
		}
		if fenster := int64(raster) * 65535; fenster < 2*86400 {
			t.Fatalf("Raster %d: Fenster %d s deckt keine zwei Tage", raster, fenster)
		}
	}
}

// Abschliessen gibt Zuordnung und IRIS-Index frei; die Zähler bleiben, Lage und Umfang ändern sich nicht.
func TestAbschliessen(t *testing.T) {
	p := testPlan(t)
	z := NeueZeitleiste(testTag)
	z.FuegePositionen(p, "q", 0, []int32{1}, []uint32{uint32(zeit(p, 7, 0))}, []int64{0}, []int64{0}, []uint8{0}, []uint8{0})
	s := neuerFremdStand()
	s.verworfen = 5
	z.fremd["fremd"] = s
	z.irisIdx = irisVerzeichnis{{}}
	z.Abschliessen()
	if !z.Abgeschlossen() || len(z.fremd) != 0 || z.irisIdx != nil {
		t.Fatalf("nicht freigegeben: abgeschlossen %v, fremd %d, iris %v", z.Abgeschlossen(), len(z.fremd), z.irisIdx)
	}
	if st := z.Zuordnung()["fremd"]; st.Verworfen != 5 {
		t.Fatalf("Zähler der Zuordnung verloren: %+v", st)
	}
	if zeilen, _ := z.Umfang(); zeilen != 1 {
		t.Fatalf("Änderungen verloren: %d", zeilen)
	}
	z.Abschliessen() // ein zweites Mal ändert nichts
	if st := z.Zuordnung()["fremd"]; st.Verworfen != 5 {
		t.Fatalf("zweites Abschliessen: %+v", st)
	}
}

// Der flache Tag liefert zu jedem Zeitpunkt dieselbe Lage wie vorher; Wiederholungen entfallen, ein Wechsel des
// Ausfall-Vermerks bleibt erhalten, auch wenn der Halt selbst nur wiederholt wird.
func TestFlacherTagGleicheLage(t *testing.T) {
	p := testPlan(t)
	basis := testTag.Basis(p.Zone)
	a, e := p.Positionen(0)
	soll := func(k int) int64 { return basis + int64(p.An[a+int32(k)]) }
	t0 := uint32(zeit(p, 6, 0))
	type angabe struct {
		min      uint32
		pos      int32
		an       int64
		hst, fst uint8
	}
	folge := []angabe{
		{0, 1, 120, 0, 0}, {1, 1, 120, 0, 0}, // Wiederholung: entfällt
		{2, 2, 60, 0, 0}, {3, 1, 120, 0, 0}, // Halt 1 wiederholt, Halt 2 dazwischen: entfällt trotzdem (Ausfall gleich)
		{4, 2, 60, 0, 3}, {5, 1, 120, 0, 3}, // Fahrt fällt aus (Halt 2 neu), Halt 1 wiederholt mit Ausfall: neu, weil Ausfall gegenüber Halt 1 anders
		{6, 1, 120, 0, 0},                // Ausfall aufgehoben an Halt 1: bleibt (anders als die Angabe davor)
		{7, 2, 0, 1, 0}, {8, 2, 0, 1, 0}, // Halt 2 ausgelassen, dann wiederholt: entfällt
		{9, 0, 30, 0, 3}, {10, 1, 120, 0, 0}, // Ausfall über Halt 0, dann Halt 1 wie zuletzt: bleibt, sonst gälte der Ausfall weiter
	}
	vorher, nachher := NeueZeitleiste(testTag), NeueZeitleiste(testTag)
	for _, z := range []*Zeitleiste{vorher, nachher} {
		for _, x := range folge {
			an := int64(0)
			if x.hst == 0 {
				an = soll(int(x.pos)) + x.an
			}
			z.FuegePositionen(p, "q", 0, []int32{x.pos}, []uint32{t0 + x.min*60}, []int64{an}, []int64{0}, []uint8{x.hst}, []uint8{x.fst})
		}
	}
	vor, nach := nachher.Abschliessen()
	if vor != len(folge) || nach != len(folge)-3 {
		t.Fatalf("Änderungen %d → %d, erwartet %d → %d", vor, nach, len(folge), len(folge)-3)
	}
	var l1, l2 Lage
	for m := uint32(0); m <= 12; m++ {
		for _, bis := range []uint32{t0 + m*60, t0 + m*60 + 30} {
			vorher.Lage(p, 0, basis, bis, &l1)
			nachher.Lage(p, 0, basis, bis, &l2)
			if l1.Ausgefallen != l2.Ausgefallen || l1.Echtzeit != l2.Echtzeit || !slices.Equal(l1.An, l2.An) || !slices.Equal(l1.Bedient, l2.Bedient) {
				t.Fatalf("Lage bei Minute %d weicht ab: %+v / %+v", m, l1, l2)
			}
		}
	}
	for pos := range int(e - a) {
		x1, ok1 := vorher.ErsteAbweichung(0, pos, 60)
		x2, ok2 := nachher.ErsteAbweichung(0, pos, 60)
		y1, ok3 := vorher.BekanntAb(0, pos, t0+90, t0+600)
		y2, ok4 := nachher.BekanntAb(0, pos, t0+90, t0+600)
		if x1 != x2 || ok1 != ok2 || y1 != y2 || ok3 != ok4 {
			t.Fatalf("Halt %d: erste Abweichung %d/%v gegen %d/%v, bekannt ab %d/%v gegen %d/%v", pos, x1, ok1, x2, ok2, y1, ok3, y2, ok4)
		}
	}
	if nachher.QuelleVon(0) != "q" || nachher.QuelleVon(1) != "" || !nachher.HatEchtzeit(0) || nachher.FahrtenJeQuelle()["q"] != 1 {
		t.Fatalf("Quelle im flachen Tag: %q %v %v", nachher.QuelleVon(0), nachher.HatEchtzeit(0), nachher.FahrtenJeQuelle())
	}
	// kommt doch noch eine Angabe, wird der Tag wieder änderbar
	nachher.FuegePositionen(p, "q", 0, []int32{1}, []uint32{t0 + 20*60}, []int64{soll(1) + 600}, []int64{0}, []uint8{0}, []uint8{0})
	nachher.Lage(p, 0, basis, Ist, &l2)
	if l2.An[1] != soll(1)+600 || nachher.QuelleVon(0) != "q" {
		t.Fatalf("Nachtrag im abgeschlossenen Tag: An %d", l2.An[1]-soll(1))
	}
}
