package rekonstruktion

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestKalenderUndBasis(t *testing.T) {
	p := testPlan(t)
	k := Kalender{Tage: 1 << 1, Von: testTag - 7, Bis: testTag + 7, Plus: []Datum{testTag + 2}, Minus: []Datum{testTag}} // nur dienstags
	if k.Aktiv(testTag) || !k.Aktiv(testTag+7) || !k.Aktiv(testTag+2) || k.Aktiv(testTag+1) {
		t.Fatal("Kalender: 06.10.2026 ist ein Dienstag, aber gestrichen; 08.10. zusätzlich; 13.10. regulär")
	}
	// Zeitumstellung am 25.10.2026: Mittag minus 12 h liegt um 01:00 Ortszeit des Vortags-Bezugs
	zone := p.Zone
	d := DatumAus(time.Date(2026, 10, 25, 0, 0, 0, 0, time.UTC))
	if got := time.Unix(d.Basis(zone)+int64(uhr(12, 0)), 0).In(zone); got.Hour() != 12 {
		t.Fatalf("12:00 am Tag der Zeitumstellung ergibt %s", got)
	}
	if len(p.Aktiv(testTag)) != 7 || p.Gueltig(testTag) != nil || p.Gueltig(testTag+60) == nil {
		t.Fatal("aktive Fahrten oder Gültigkeit")
	}
}

func TestZeitleisteStandUndIst(t *testing.T) {
	p := testPlan(t)
	z := NeueZeitleiste(testTag)
	basis := testTag.Basis(p.Zone)
	t1, t2 := uint32(zeit(p, 7, 50)), uint32(zeit(p, 8, 5))
	// t1: F1 an B1 (seq 2) +5 min; t2: C (seq 3) ausgelassen
	z.Fuege(p, "rt", 0, []uint32{2, 3}, []uint32{t1, t2}, []int64{zeit(p, 8, 15), 0}, []int64{zeit(p, 8, 15), 0}, []uint8{0, 1}, []uint8{0, 0})
	var l Lage
	z.Lage(p, 0, basis, t1-1, &l)
	if l.Echtzeit || l.An[1] != zeit(p, 8, 10) {
		t.Fatalf("vor der ersten Angabe Soll: %v", l.An)
	}
	z.Lage(p, 0, basis, t1, &l)
	if !l.Echtzeit || l.An[1] != zeit(p, 8, 15) || l.An[2] != zeit(p, 8, 35) || !l.Bedient[2] || l.Ab[0] != zeit(p, 8, 0) {
		t.Fatalf("Verspätung ab B1 und weitergereicht nach C: %v %v", l.An, l.Bedient)
	}
	z.Lage(p, 0, basis, Ist, &l)
	if l.Bedient[2] || !l.Bedient[1] {
		t.Fatalf("C ausgelassen im Ist: %v", l.Bedient)
	}
	if k, ok := z.BekanntAb(p, 0, basis, 2, t1, Ist, &l); !ok || k != t2 {
		t.Fatalf("Auslassung bekannt ab %d, erwartet %d", k, t2)
	}
	if _, ok := z.BekanntAb(p, 0, basis, 1, 0, Ist, &l); ok {
		t.Fatal("B1 war nie ausgelassen")
	}
	// erneutes Laden derselben Zeilen verdoppelt nichts; Ausfall der ganzen Fahrt
	z.Fuege(p, "rt", 0, []uint32{2}, []uint32{t1}, []int64{zeit(p, 8, 15)}, []int64{zeit(p, 8, 15)}, []uint8{0}, []uint8{0})
	z.Fuege(p, "rt", 0, []uint32{1, 99}, []uint32{t2 + 60, t2 + 60}, []int64{0, 0}, []int64{0, 0}, []uint8{0, 0}, []uint8{3, 3})
	if n, unpassend := z.Umfang(); n != 3 || unpassend != 1 {
		t.Fatalf("%d Änderungen, %d unpassend; erwartet 3 und 1", n, unpassend)
	}
	z.Lage(p, 0, basis, Ist, &l)
	if !l.Ausgefallen || l.Bedient[0] {
		t.Fatal("Fahrt ausgefallen")
	}
	if z.Stand("rt") != t2+60 {
		t.Fatalf("Stand der Quelle: %d", z.Stand("rt"))
	}
	var s Lage
	(*Zeitleiste)(nil).Lage(p, 0, basis, Ist, &s)
	if s.Echtzeit || s.An[2] != zeit(p, 8, 30) {
		t.Fatal("ohne Zeitleiste gilt das Soll")
	}
}

// Meldet der Feed nach dem Ende einer Fahrt die Zeiten des nächsten Laufs unter derselben Fahrt, zählen sie nicht:
// Die Fahrt war am Halt C schon vorbei, Anfang und Bahnhof können nicht später liegen (SWU Ulm, Dezember 2026).
// Auch spätere Abrufe gehören dann zum anderen Lauf. Eine wachsende Verspätung auf dem Weg bleibt.
func TestLageOhneFremdenLauf(t *testing.T) {
	p := testPlan(t)
	basis := testTag.Basis(p.Zone)
	z := NeueZeitleiste(testTag)
	// F1: A 8:00, B1 8:10, C 8:30. Um 8:06 A +5, um 8:20 B1 +10 (Prognose für jetzt), um 8:47 C +11 (vorbei)
	z.Fuege(p, "rt", 0, []uint32{1}, []uint32{uint32(zeit(p, 8, 6))}, []int64{0}, []int64{zeit(p, 8, 5)}, []uint8{0}, []uint8{0})
	z.Fuege(p, "rt", 0, []uint32{2}, []uint32{uint32(zeit(p, 8, 20))}, []int64{zeit(p, 8, 20)}, []int64{zeit(p, 8, 20)}, []uint8{0}, []uint8{0})
	z.Fuege(p, "rt", 0, []uint32{3}, []uint32{uint32(zeit(p, 8, 47))}, []int64{zeit(p, 8, 41)}, []int64{0}, []uint8{0}, []uint8{0})
	// um 9:15 der nächste Lauf: A 9:00, B1 9:10; um 9:35 dessen Ankunft in C (ein späterer Halt, für sich unauffällig)
	z.Fuege(p, "rt", 0, []uint32{1, 2}, []uint32{uint32(zeit(p, 9, 15)), uint32(zeit(p, 9, 15))}, []int64{0, zeit(p, 9, 10)}, []int64{zeit(p, 9, 0), zeit(p, 9, 10)}, []uint8{0, 0}, []uint8{0, 0})
	z.Fuege(p, "rt", 0, []uint32{3}, []uint32{uint32(zeit(p, 9, 35))}, []int64{zeit(p, 9, 30)}, []int64{0}, []uint8{0}, []uint8{0})
	var l Lage
	z.Lage(p, 0, basis, Ist, &l)
	if l.Ab[0] != zeit(p, 8, 5) || l.An[1] != zeit(p, 8, 20) || l.An[2] != zeit(p, 8, 41) {
		t.Fatalf("Ist: A ab %s, B an %s, C an %s", um(p, l.Ab[0]), um(p, l.An[1]), um(p, l.An[2]))
	}
	fremdeLaeufeErlaubt = true
	defer func() { fremdeLaeufeErlaubt = false }()
	z.Lage(p, 0, basis, Ist, &l)
	if l.An[2] == zeit(p, 8, 41) {
		t.Fatal("Gegenprobe: ohne die Regel müsste der fremde Lauf C verschieben")
	}
}

// Echtzeit zweier Züge vom 18.12.2026 aus echtzeit_aenderung (delfi_original_rt): Abrufzeit, stop_sequence, Ankunft,
// Abfahrt (UTC, „-“ ohne Angabe), Halt-Status. Der Feed wechselt zwischen einem frischen und einem veralteten Stand.
// Beide Züge waren nur verspätet; die Regel gegen einen anderen Lauf darf nichts verwerfen (#100).
func TestLageVerspaeteterZugBleibt(t *testing.T) {
	zone, _ := time.LoadLocation("Europe/Berlin")
	tag := DatumAus(time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC))
	basis := tag.Basis(zone)
	utc := func(s string) int64 {
		if s == "-" {
			return 0
		}
		if len(s) == 5 {
			s += ":00"
		}
		u, err := time.Parse("15:04:05", s)
		if err != nil {
			t.Fatal(err)
		}
		return time.Date(2026, 12, 18, u.Hour(), u.Minute(), u.Second(), 0, time.UTC).Unix()
	}
	for _, f := range []struct {
		name           string
		sollAn, sollAb []string // je stop_sequence ab 0
		zeilen         string
		pruefe         func(l *Lage) string
	}{
		{name: "RE1 26857 (Fahrt 3522506391)",
			sollAn: []string{"05:41", "05:45", "05:50", "05:59", "06:01", "06:07", "06:10", "06:16", "06:28", "06:46", "06:51", "06:58"},
			sollAb: []string{"05:41", "05:45", "05:50", "05:59", "06:02", "06:07", "06:10", "06:17", "06:28", "06:46", "06:56", "06:58"},
			zeilen: `05:14:03 0 - 05:41 0 | 05:40:03 0 - - 2 | 05:45:03 0 - 05:41 0 | 05:50:03 0 - 05:44 0 | 05:50:03 10 - 06:56 0
				05:53:03 0 - 05:45 0 | 05:53:03 10 - 06:57 0 | 05:55:03 0 - 05:41 0 | 05:55:03 1 05:49 05:50 0 | 05:55:03 10 - 06:58 0
				06:00:03 2 05:54 - 0 | 06:00:03 10 - 06:57 0 | 06:03:03 3 06:02 - 0 | 06:03:03 10 - 06:56 0 | 06:05:03 3 06:01 - 0
				06:08:03 3 06:02 - 0 | 06:10:03 10 - 06:57 0 | 06:15:03 4 06:06 06:06 0 | 06:20:03 5 - 06:14 0 | 06:20:03 10 - 07:00 0
				06:25:03 5 - 06:18 0 | 06:25:03 10 - 07:04 0 | 06:30:03 5 - 06:20 0 | 06:30:03 6 06:25 - 0 | 06:30:03 10 - 07:08 0
				06:35:03 6 06:26 - 0 | 06:35:03 7 06:33 - 0 | 06:35:03 10 - 07:10 0 | 06:40:03 7 06:33 06:33 0 | 06:40:03 8 06:45 - 0
				06:50:03 8 06:50 - 0 | 06:50:03 10 - 07:15 0 | 07:00:03 8 06:51 - 0 | 07:00:03 10 - 07:16 0 | 07:05:03 9 07:08 - 0
				07:05:03 10 - 07:15 0 | 07:10:03 9 07:11 - 0 | 07:10:03 10 - 07:18 0 | 07:15:03 9 07:16 - 0 | 07:15:03 10 - 07:23 0
				07:20:04 10 - 07:16 0 | 07:23:03 9 07:22 - 0 | 07:23:03 10 - 07:29 0 | 07:25:04 10 - 07:16 0 | 07:28:03 9 07:23 - 0
				07:28:03 10 - 07:30 0 | 07:30:03 9 07:24 - 0 | 07:30:03 10 - 07:31 0 | 07:33:04 10 - 07:16 0 | 07:38:03 10 07:31 07:33 0
				07:40:03 10 07:34 07:36 0 | 07:45:04 10 - 07:16 0 | 07:55:03 10 07:34 07:36 0 | 07:55:03 11 07:40 - 0 | 07:57:04 10 - 07:16 0`,
			// Ankunft in Köln Hbf, wie der laufende Stapel sie ohne die Regel hat
			pruefe: func(l *Lage) string {
				if l.An[10] != utc("07:34") {
					return "Köln Hbf an " + time.Unix(l.An[10], 0).UTC().Format("15:04") + ", erwartet 07:34"
				}
				return ""
			}},
		{name: "S12 32226 (Fahrt 3522449954)",
			sollAn: []string{"06:29", "06:33", "06:35", "06:37", "06:40", "06:44", "06:48", "06:50", "06:53", "06:56", "07:00", "07:02", "07:04", "07:07", "07:10", "07:18", "07:20", "07:23", "07:26", "07:28"},
			sollAb: []string{"06:29", "06:33", "06:35", "06:37", "06:41", "06:44", "06:48", "06:51", "06:53", "06:56", "07:00", "07:02", "07:04", "07:07", "07:10", "07:18", "07:20", "07:23", "07:26", "07:28"},
			zeilen: `04:34:02 0 - 06:29 0 | 05:40:03 0 - - 2 | 05:45:03 0 - 06:29 0 | 05:55:03 0 - - 2 | 06:00:03 0 - 06:29 0
				06:05:03 7 06:52 - 0 | 06:15:03 2 - 06:36 0 | 06:15:03 3 06:37 06:38 0 | 06:15:03 4 06:40 - 0 | 06:50:03 0 - 06:34 0
				06:50:03 1 - 06:37 0 | 06:50:03 2 - 06:40 0 | 06:50:03 3 06:41 06:42 0 | 06:50:03 4 - 06:45 0 | 07:00:03 0 - 06:45 0
				07:00:03 1 - 06:48 0 | 07:00:03 2 - 06:51 0 | 07:00:03 3 06:52 - 0 | 07:00:03 4 - - 2 | 07:05:03 8 - - 2
				07:20:04 4 - 06:55 0 | 07:20:04 6 - 07:03 0 | 07:20:04 7 - 07:07 0 | 07:20:04 9 07:11 07:12 0 | 07:20:04 10 - 07:15 0
				07:20:04 11 - 07:18 0 | 07:20:04 12 07:19 07:20 0 | 07:20:04 13 07:22 - 0 | 07:20:04 14 - 07:26 0 | 07:20:04 15 - 07:31 0
				07:20:04 16 - 07:34 0 | 07:20:04 19 07:41 - 0 | 07:23:03 4 - - 2 | 07:23:03 7 06:52 - 0 | 07:25:04 4 - 06:55 0
				07:25:04 7 - 07:07 0 | 07:28:03 4 - - 2 | 07:28:03 7 06:52 - 0 | 07:33:04 4 - 06:55 0 | 07:33:04 7 - 07:07 0
				07:33:04 13 - 07:23 0 | 07:33:04 14 - 07:27 0 | 07:33:04 15 - 07:32 0 | 07:33:04 16 - 07:35 0 | 07:38:03 4 - - 2
				07:38:03 7 06:52 - 0 | 07:45:04 4 - 06:55 0 | 07:45:04 7 - 07:07 0 | 07:55:03 4 - - 2 | 07:55:03 7 06:52 - 0
				07:57:04 4 - 06:55 0 | 07:57:04 7 - 07:07 0`,
			// ab 07:00 hielt die Regel alles für einen anderen Lauf und blieb bei der Verspätung von 06:50
			pruefe: func(l *Lage) string {
				if l.Ab[16] != utc("07:35") {
					return "Halt 16 ab " + time.Unix(l.Ab[16], 0).UTC().Format("15:04") + ", erwartet 07:35"
				}
				return ""
			}},
	} {
		t.Run(f.name, func(t *testing.T) {
			p := &Fahrplan{Quelle: "delfi_gtfs", Version: "test", Zone: zone}
			halte := make([]int32, len(f.sollAn))
			seq := make([]uint32, len(f.sollAn))
			an, ab := make([]int32, len(f.sollAn)), make([]int32, len(f.sollAn))
			for i := range f.sollAn {
				p.Halte = append(p.Halte, Halt{ID: fmt.Sprint(i), Station: -1})
				halte[i], seq[i] = int32(i), uint32(i)
				an[i], ab[i] = int32(utc(f.sollAn[i])-basis), int32(utc(f.sollAb[i])-basis)
			}
			p.Linien = []Linie{{ID: "L", Name: f.name, Typ: 2}}
			p.Kalender = []Kalender{{ID: "immer", Tage: 0x7f, Von: tag - 1, Bis: tag + 1}}
			p.FuegeFahrt(Fahrt{ID: "F", Linie: 0, Kalender: 0}, halte, seq, an, ab)
			p.Indexe([]uint64{1})
			z := NeueZeitleiste(tag)
			for _, zeile := range strings.FieldsFunc(f.zeilen, func(r rune) bool { return r == '|' || r == '\n' }) {
				w := strings.Fields(zeile)
				if len(w) == 0 {
					continue
				}
				s, _ := strconv.ParseUint(w[1], 10, 32)
				st, _ := strconv.ParseUint(w[4], 10, 8)
				z.Fuege(p, "rt", 0, []uint32{uint32(s)}, []uint32{uint32(utc(w[0]))}, []int64{utc(w[2])}, []int64{utc(w[3])}, []uint8{uint8(st)}, []uint8{0})
			}
			var mit, ohne Lage
			z.Lage(p, 0, basis, Ist, &mit)
			fremdeLaeufeErlaubt = true
			z.Lage(p, 0, basis, Ist, &ohne)
			fremdeLaeufeErlaubt = false
			if !slices.Equal(mit.An, ohne.An) || !slices.Equal(mit.Ab, ohne.Ab) {
				t.Fatalf("Regel verwirft Echtzeit:\nmit  %v\nohne %v", mit.An, ohne.An)
			}
			if m := f.pruefe(&mit); m != "" {
				t.Fatal(m)
			}
		})
	}
}

// Der DELFI-Feed meldet für SWU Ulm unter einer trip_id auch den vorigen und den nächsten Lauf (#108), nachgestellt nach
// der Linie 5 vom 14.12.2026: Takt 20 Minuten, Halte alle 4 Minuten.
func TestLageAndererLauf(t *testing.T) {
	zone, _ := time.LoadLocation("Europe/Berlin")
	p := &Fahrplan{Quelle: "delfi_gtfs", Version: "test", Zone: zone}
	const halte = 8
	idx, seq := make([]int32, halte), make([]uint32, halte)
	for i := range idx {
		p.Halte = append(p.Halte, Halt{ID: fmt.Sprint(i), Station: -1})
		idx[i], seq[i] = int32(i), uint32(i)
	}
	p.Linien = []Linie{{ID: "5", Name: "5", Typ: 0}, {ID: "9", Name: "9", Typ: 0}}
	p.Kalender = []Kalender{{ID: "immer", Tage: 0x7f, Von: testTag, Bis: testTag}, {ID: "morgen", Tage: 0x7f, Von: testTag + 1, Bis: testTag + 1}}
	fahrt := func(linie, kalender, ab int32) {
		z := make([]int32, halte)
		for i := range z {
			z[i] = ab + int32(i)*240
		}
		p.FuegeFahrt(Fahrt{ID: fmt.Sprint(len(p.Fahrten)), Linie: linie, Kalender: kalender}, idx, seq, z, z)
	}
	fahrt(0, 0, uhr(7, 0)) // die Fahrt, um die es geht: 7:00 bis 7:28
	fahrt(0, 0, uhr(7, 20))
	fahrt(1, 0, uhr(7, 12)) // andere Linie auf demselben Weg
	fahrt(0, 1, uhr(7, 12)) // dieselbe Linie, fährt erst morgen
	p.Indexe([]uint64{1, 2, 3, 4})
	basis := testTag.Basis(zone)
	type abruf struct {
		h, m     int // Abrufzeit
		von, bis int // Halte
		plus     int // Verspätung in Minuten
	}
	for _, f := range []struct {
		name     string
		abrufe   []abruf
		echtzeit bool
		plus     int // Verspätung am vorletzten Halt
		zweiter  int // und am zweiten
	}{
		{"nur voriger und nächster Lauf", []abruf{{7, 6, 0, 6, -18}, {7, 39, 0, 7, 20}}, false, 0, 0},
		{"voriger Lauf vor dem eigenen", []abruf{{6, 44, 0, 3, -36}, {6, 50, 0, 7, 20}, {6, 51, 0, 7, 0}}, true, 0, 0},
		{"nächster Lauf nach dem eigenen", []abruf{{6, 50, 0, 7, 1}, {7, 18, 4, 4, 1}, {7, 23, 5, 5, 1}, {7, 33, 0, 0, 20}}, true, 1, 1},
		// 12 Minuten später fährt keine Bahn dieser Linie an diesem Tag: eine berichtigte Verspätung
		{"berichtigte Verspätung", []abruf{{6, 50, 0, 7, 1}, {7, 18, 4, 4, 1}, {7, 34, 0, 3, 12}}, true, 1, 12},
		{"verspätet von Anfang an", []abruf{{6, 50, 0, 7, 20}, {7, 30, 2, 7, 20}}, true, 20, 20},
		{"am Ziel zu früh", []abruf{{7, 10, 7, 7, -9}}, true, 0, 0},
	} {
		t.Run(f.name, func(t *testing.T) {
			z := NeueZeitleiste(testTag)
			for _, x := range f.abrufe {
				for k := x.von; k <= x.bis; k++ {
					ist := basis + int64(p.An[k]) + int64(x.plus)*60
					z.Fuege(p, "rt", 0, []uint32{uint32(k)}, []uint32{uint32(zeit(p, x.h, x.m))}, []int64{ist}, []int64{ist}, []uint8{0}, []uint8{0})
				}
			}
			var l Lage
			z.Lage(p, 0, basis, Ist, &l)
			plus := func(k int) int { return int(l.Ab[k]-basis-int64(p.Ab[k])) / 60 }
			if l.Echtzeit != f.echtzeit || plus(halte-2) != f.plus || plus(1) != f.zweiter {
				t.Fatalf("Echtzeit %v, vorletzter Halt %+d min, zweiter %+d min; erwartet %v, %+d, %+d", l.Echtzeit, plus(halte-2), plus(1), f.echtzeit, f.plus, f.zweiter)
			}
		})
	}
}

// Zeiten, die mehr als 9 Stunden neben dem Soll liegen, sind ein Fehler im Feed und keine Verspätung. Bisher standen sie
// gekappt als −546 Minuten in der Zeitleiste (#108).
func TestVerspaetungUnmoeglich(t *testing.T) {
	soll := int64(1_800_000_000)
	for _, f := range []struct {
		zeit int64
		w    int16
	}{{0, keinWert}, {soll, 0}, {soll - 90, -90}, {soll + 8*3600, 8 * 3600}, {soll - 86400, keinWert}, {soll + 10*3600, keinWert}, {soll - 32768, keinWert}} {
		if v := verspaetung(f.zeit, soll); v != f.w {
			t.Errorf("Zeit %+d s neben dem Soll: %d, erwartet %d", f.zeit-soll, v, f.w)
		}
	}
}

// Nennt eine Antwort einen Halt mehrmals verschieden, gilt die größte Verspätung, gleich in welcher Folge und wie oft die Zeilen
// ankommen. Fakten und Statistik entstehen daraus und hängen deshalb auch nicht davon ab.
func TestGleicheAbrufzeitGroessteVerspaetungGilt(t *testing.T) {
	p := testPlan(t)
	basis := testTag.Basis(p.Zone)
	s, _ := p.Positionen(0)
	soll := basis + int64(p.An[s+1])
	for _, folge := range [][]int64{{60, 120, 60}, {60, 120}, {120, 60}, {120, 60, 60, 120}, {60, 60, 120}} {
		z := NeueZeitleiste(testTag)
		for _, v := range folge { // wie ClickHouse: in mehreren Stücken und beliebiger Folge
			z.FuegePositionen(p, "rt", 0, []int32{1}, []uint32{uint32(zeit(p, 7, 0))}, []int64{soll + v}, []int64{0}, []uint8{0}, []uint8{0})
		}
		var l Lage
		z.Lage(p, 0, basis, Ist, &l)
		if n, _ := z.Umfang(); l.An[1]-soll != 120 || n != 2 {
			t.Errorf("%v: %+d s, %d Angaben", folge, l.An[1]-soll, n)
		}
	}
}
