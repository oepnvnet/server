package rekonstruktion

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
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
			[3]int{0, 0, 0}, [3]bool{}, delfi},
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

// abgebrochen liefert Zeilen und danach einen Fehler, wie eine Abfrage, deren Kontext endet.
type abgebrochen struct {
	zeilen [][]any
	err    error
}

func (a *abgebrochen) Next() bool { return len(a.zeilen) > 0 }
func (a *abgebrochen) Err() error { return a.err }
func (a *abgebrochen) Scan(ziele ...any) error {
	for i, x := range a.zeilen[0] {
		reflect.ValueOf(ziele[i]).Elem().Set(reflect.ValueOf(x))
	}
	a.zeilen = a.zeilen[1:]
	return nil
}

// Bricht die Abfrage zwischen einem Ausfall und seiner Rücknahme ab, zählt der Ausfall nicht: Vielleicht läuft gleich danach die
// Frist des Tages ab, und er schließt mit dem, was er hat.
func TestIRISAbgebrochen(t *testing.T) {
	p := irisPlan(t)
	basis := testTag.Basis(p.Zone)
	soll := basis + int64(p.Ab[p.Start[0]]) // ICE 100 ab A
	ausfall := []any{"100", soll, int64(0), uint32(soll - 1800), true, true}
	zurueck := []any{"100", soll, int64(0), uint32(soll - 900), true, false}
	for _, x := range []struct {
		was    string
		zeilen [][]any
		err    error
		aus    bool
	}{
		{"nur der Ausfall", [][]any{ausfall}, nil, true},
		{"abgebrochen", [][]any{ausfall}, context.Canceled, false},
		{"mit Rücknahme", [][]any{ausfall, zurueck}, nil, false},
	} {
		z := NeueZeitleiste(testTag)
		_, _, err := leseIRIS(&abgebrochen{x.zeilen, x.err}, 0, func(zeilen []irisZeile) {
			z.fuegeIRIS(p, "iris", irisIndex(p, testTag, []string{"zug"}), zeilen)
		})
		var l Lage
		if z.Lage(p, 0, basis, Ist, &l); !errors.Is(err, x.err) || l.AbAus[0] != x.aus {
			t.Errorf("%s: %v, ausgefallen %v", x.was, err, l.AbAus[0])
		}
	}
}

// Läuft nur mit einem echten Server: FS_TEST_CLICKHOUSE=host:port, FS_TEST_CLICKHOUSE_PASSWORT.
// Die Abfrage der Meldungen: alle Gattungen (Vorgabe) oder nur genannte, Zugnummern mit führenden Nullen, Ausfall und
// Rücknahme, und beim Nachladen nur, was seither kam.
func TestLadeIRISEcht(t *testing.T) {
	adresse := os.Getenv("FS_TEST_CLICKHOUSE")
	if adresse == "" {
		t.Skip("FS_TEST_CLICKHOUSE nicht gesetzt")
	}
	ctx := context.Background()
	e := einstellungen.Vorgaben()
	e.ClickHouse.Adresse, e.ClickHouse.Datenbank = adresse, "fahrtenschreiber_test_iris" // eigene Datenbank
	ch, err := datenbank.Verbinde(ctx, e.ClickHouse, os.Getenv("FS_TEST_CLICKHOUSE_PASSWORT"))
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Schliesse()
	p := testPlan(t)
	for f, nr := range []string{"101", "102", "103"} { // F1 und F2 Züge, F3 S-Bahn
		p.Fahrten[f].Nummer = nr
	}
	p.Indexe(p.fahrtHash)
	tag := testTag.Zeit()
	um := func(h, m int) time.Time { return time.Unix(zeit(p, h, m), 0).UTC() }
	for _, q := range []string{"iris_plan", "iris_aenderung"} {
		if err := ch.Loesche(ctx, q, "betriebstag = ?", tag); err != nil {
			t.Fatal(err)
		}
	}
	plan := func(id, kategorie, nummer string, soll time.Time) []any {
		return []any{tag, uint32(1), id, um(4, 0), kategorie, nummer, "", "", "", "", &soll, &soll, "", "", "", ""}
	}
	if err := ch.Schreibe(ctx, "iris_plan", [][]any{plan("a-1-2", "RE", "00101", um(8, 10)), plan("a-1-3", "RE", "00101", um(8, 30)), plan("b", "ICE", "102", um(8, 15)), plan("c", "S", "103", um(8, 11))}); err != nil {
		t.Fatal(err)
	}
	aenderung := func(id string, abgerufen time.Time, ist *time.Time, status string) []any {
		return []any{tag, uint32(1), id, abgerufen, "dp", ist, "", status, (*time.Time)(nil), "", ""}
	}
	spaeter := um(8, 40)
	if err := ch.Schreibe(ctx, "iris_aenderung", [][]any{aenderung("a-1-2", um(7, 0), nil, "c"), aenderung("b", um(7, 0), &spaeter, ""), aenderung("c", um(7, 0), nil, "c")}); err != nil {
		t.Fatal(err)
	}
	basis := testTag.Basis(p.Zone)
	q := CHQuelle{CH: ch}
	lage := func(z *Zeitleiste, f int32) string {
		var l Lage
		z.Lage(p, f, basis, Ist, &l)
		k := map[int32]int{0: 1, 1: 0, 2: 0}[f]
		return fmt.Sprintf("%v %v %+d", l.Echtzeit, !l.AbAus[k], (l.Ab[k]-basis-int64(p.Ab[p.Start[f]+int32(k)]))/60)
	}
	nurICE, alle := NeueZeitleiste(testTag), NeueZeitleiste(testTag)
	quelle := Echtzeitquelle{Name: "iris", IRIS: true, Kategorien: []string{"ICE"}, Klassen: e.Auskunft.IRISEchtzeitKlassen}
	if err := q.ladeIRIS(ctx, p, nurICE, quelle); err != nil {
		t.Fatal(err)
	}
	if a, b := lage(nurICE, 0), lage(nurICE, 1); a != "false true +0" || b != "true true +25" {
		t.Fatalf("nur ICE: %s, %s", a, b)
	}
	// Es zählt die Gattung, die zuletzt im Plan stand, gleich ob ClickHouse die alte Zeile schon weggeräumt hat
	b2 := plan("b", "IC", "102", um(8, 15))
	b2[3] = um(5, 0)
	if err := ch.Schreibe(ctx, "iris_plan", [][]any{b2}); err != nil {
		t.Fatal(err)
	}
	nurICE = NeueZeitleiste(testTag)
	if err := q.ladeIRIS(ctx, p, nurICE, quelle); err != nil {
		t.Fatal(err)
	}
	if s := lage(nurICE, 1); s != "false true +0" {
		t.Fatalf("aus dem ICE wurde ein IC, nur ICE: %s", s)
	}
	quelle.Kategorien = e.Auskunft.IRISEchtzeitKategorien // Vorgabe: leer
	if err := q.ladeIRIS(ctx, p, alle, quelle); err != nil {
		t.Fatal(err)
	}
	if a, b, c := lage(alle, 0), lage(alle, 1), lage(alle, 2); a != "true false +0" || b != "true true +25" || c != "true false +0" {
		t.Fatalf("alle Gattungen: %s, %s, %s", a, b, c)
	}
	// iris_plan nennt an 8:10 auch eine Ankunft und 8:30 als weiteren Halt, beide ohne Ausfall: F1 endet nicht dort
	var l Lage
	if alle.Lage(p, 0, basis, Ist, &l); l.Ausgefallen || !l.Bedient[1] || l.AnAus[1] || !l.Bedient[2] || l.iris[2] != [2]uint8{1, 1} {
		t.Fatalf("Halte ohne Ausfall: %+v", l)
	}
	// Rücknahme ohne Zeit, beim Nachladen
	if err := ch.Schreibe(ctx, "iris_aenderung", [][]any{aenderung("a-1-2", um(7, 30), nil, "p")}); err != nil {
		t.Fatal(err)
	}
	vorher := alle.IRISZuordnung().Zugeordnet
	if err := q.ladeIRIS(ctx, p, alle, quelle); err != nil {
		t.Fatal(err)
	}
	if a, n := lage(alle, 0), alle.IRISZuordnung().Zugeordnet-vorher; a != "true true +0" || n > 4 {
		t.Fatalf("nach der Rücknahme: %s, %d Meldungen nachgeladen", a, n)
	}
	// iris_plan nennt einen Halt oft erst nach den ersten Meldungen zu ihm (F2 in D, am 15.12.2026 jede vierte Meldung)
	neun := um(9, 0)
	if err := ch.Schreibe(ctx, "iris_aenderung", [][]any{aenderung("b-spaet", um(7, 0), &neun, "")}); err != nil {
		t.Fatal(err)
	}
	if err := q.ladeIRIS(ctx, p, alle, quelle); err != nil {
		t.Fatal(err)
	}
	halt := plan("b-spaet", "ICE", "102", um(8, 40))
	halt[3] = um(7, 31)
	if err := ch.Schreibe(ctx, "iris_plan", [][]any{halt}); err != nil {
		t.Fatal(err)
	}
	if err := q.ladeIRIS(ctx, p, alle, quelle); err != nil {
		t.Fatal(err)
	}
	if alle.Lage(p, 1, basis, Ist, &l); l.irisZ[1][1].d != 20*60 {
		t.Fatalf("Meldung vor dem Fahrplan des Halts fehlt: %+v", l)
	}
}

// Die Tafel zeigt einen Zug, dessen Ausfall nur IRIS kennt, als ausgefallen (Prüfung vom 24.12.2026: RE7 17430 in Köln
// Hbf stand als „planmäßig“ da, IRIS kannte den Ausfall seit fünf Stunden).
func TestTafelAusfallNurIRIS(t *testing.T) {
	a := testAuskunft(t)
	p := a.p
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 8, 5), 0) }
	z, err := a.tag(context.Background(), p, testTag)
	if err != nil {
		t.Fatal(err)
	}
	basis := testTag.Basis(p.Zone)
	melde := func(quelle string, m int, st uint8, iris bool) {
		for k := range int32(3) { // F1: Anfang, Bahnhof, Christusplatz
			ist := basis + int64(p.An[k])
			if st == 1 {
				ist = 0
			}
			z.fuege(p, quelle, 0, []int32{k}, []uint32{uint32(zeit(p, 7, m))}, []int64{ist}, []int64{ist}, []uint8{st}, []uint8{0}, iris)
		}
	}
	melde("delfi_original_rt", 0, 0, false)
	zeile := func() string {
		tafel, err := a.Bahntafel(context.Background(), "Bahnhof", time.Unix(zeit(p, 8, 5), 0), time.Time{}, "ab", "", nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range tafel.Zeilen {
			if x.Linie == "RE1" {
				return x.Status
			}
		}
		return "fehlt"
	}
	if s := zeile(); s != "planmäßig" {
		t.Fatalf("vor der Meldung: %s", s)
	}
	melde("iris", 10, 1, true)
	melde("delfi_original_rt", 30, 0, false) // DELFI meldet den Zug danach weiter als pünktlich
	if s := zeile(); s != "ausgefallen" {
		t.Fatalf("nach der Meldung aus IRIS: %s", s)
	}
}
