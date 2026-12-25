package datenbank

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

var (
	abfrageTestOffen = Benenne("test_offen")
	jedeAnweisung    = flag.Bool("jede-anweisung", false, "die Abbruchtests brechen vor jeder Anweisung ab, nicht nur an den wichtigen (rund zwei Minuten)")
)

// Läuft nur mit einem echten Server: FS_TEST_CLICKHOUSE=host:port, FS_TEST_CLICKHOUSE_PASSWORT.
// Der Leser des Editors sieht in <tabelle>_aktuell immer einen ganzen Tag aus endgültigen und vorläufigen Zeilen; er wechselt erst
// mit dem Tausch, ankunft bleibt davon unberührt; eine neue Spalte in ankunft kommt auch dort an.
func TestOffeneFakten(t *testing.T) {
	adresse := os.Getenv("FS_TEST_CLICKHOUSE")
	if adresse == "" {
		t.Skip("FS_TEST_CLICKHOUSE nicht gesetzt")
	}
	ctx := context.Background()
	e := einstellungen.Vorgaben().ClickHouse
	e.Adresse, e.Datenbank = adresse, "fahrtenschreiber_test_offen" // eigene Datenbank: der Test ändert den Aufbau
	c, err := Verbinde(ctx, e, os.Getenv("FS_TEST_CLICKHOUSE_PASSWORT"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Schliesse()
	defer c.conn.Exec(ctx, abfrageTestOffen, "DROP DATABASE "+e.Datenbank+" SYNC")
	// Verarbeiter und Auskunft starten zugleich gegen eine Datenbank ohne diese Tabellen
	for range 3 {
		for _, t0 := range faktenTabellen() {
			for _, x := range []string{Aktuell(t0)} {
				if err := c.conn.Exec(ctx, abfrageTestOffen, "DROP TABLE IF EXISTS "+x+" SYNC"); err != nil {
					t.Fatal(err)
				}
			}
		}
		fehler := make(chan error, 6)
		for range cap(fehler) {
			go func() { fehler <- c.legeAktuelleAn(ctx) }()
		}
		for range cap(fehler) {
			if err := <-fehler; err != nil {
				t.Fatalf("gleichzeitiger Start: %v", err)
			}
		}
	}
	tag := time.Date(2030, 2, 4, 0, 0, 0, 0, time.UTC)
	zeilen := func(fahrt string, halte int) [][]any {
		var z [][]any
		for pos := range halte {
			soll := tag.Add(8*time.Hour + time.Duration(pos)*time.Minute)
			z = append(z, []any{tag, fahrt, uint16(pos), soll, &soll, int32(0), "gefahren", uint8(1), (*int32)(nil),
				uint8(8), uint16(480 + pos), uint8(1), "L1", "", "Ziel", "bus", uint16(3), "B", "S1", "Halt 1", "Halt 1", float32(50), float32(8), "Hessen",
				"test", tag, "test", "rt", "unterwegs", "Kreis", "Gemeinde", "06000000", "Werktag", "", "", "keine", ""})
		}
		return z
	}
	const passwort = "nur-fuer-tests-leser"
	if err := c.RichteLeserEin(ctx, e.Datenbank, "editor_test_offen", passwort, 20*time.Second, 1<<30); err != nil {
		t.Fatal(err)
	}
	leser, err := VerbindeLeser(ctx, e, "editor_test_offen", passwort)
	if err != nil {
		t.Fatal(err)
	}
	defer leser.Schliesse()
	pruefe := func(wann string, halte, fahrten, endgueltig int) {
		t.Helper()
		x, err := leser.AlsText(ctx, abfrageTestOffen, "SELECT assumeNotNull((SELECT count() FROM ankunft_aktuell WHERE tag = '2030-02-04')), assumeNotNull((SELECT sum(halte) FROM ankunft_linie_aktuell WHERE tag = '2030-02-04')),"+
			" assumeNotNull((SELECT sum(halte) FROM ankunft_bahnhof_aktuell WHERE tag = '2030-02-04')), assumeNotNull((SELECT sum(fahrten) FROM ankunft_tag_aktuell WHERE tag = '2030-02-04')), assumeNotNull((SELECT count() FROM ankunft WHERE tag = '2030-02-04'))")
		if err != nil {
			t.Fatalf("%s: %v", wann, err)
		}
		if g, w := strings.Join(x[1], " "), fmt.Sprintf("%d %d %d %d %d", halte, halte, halte, fahrten, endgueltig); g != w {
			t.Fatalf("%s: Halte (roh, Linie, Bahnhof), Fahrten, endgültige Halte = %s, erwartet %s", wann, g, w)
		}
	}
	offen := func(z ...[][]any) {
		t.Helper()
		if err := c.BeginneOffene(ctx, tag); err != nil {
			t.Fatal(err)
		}
		for _, x := range z {
			if err := c.SchreibeOffene(ctx, tag, x); err != nil {
				t.Fatal(err)
			}
		}
		if err := c.TauscheOffene(ctx, tag, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.SetzeAnkunftStand(ctx, tag, "test", tag.Add(9*time.Hour), false, 0); err != nil { // ein offener Tag
		t.Fatal(err)
	}
	offen(zeilen("a", 3), zeilen("b", 1))
	pruefe("beide unterwegs", 4, 2, 0)
	if err := c.Schreibe(ctx, "ankunft", zeilen("a", 5)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.VerdichteRunde(ctx, tag, tag, false, false, 2); err != nil {
		t.Fatal(err)
	}
	pruefe("a endgültig, noch nicht getauscht", 4, 2, 5)
	offen(zeilen("b", 2))
	pruefe("a endgültig, b unterwegs", 7, 2, 5)
	offen()
	pruefe("nichts mehr unterwegs", 5, 1, 5)

	// Start nach einem Umzug mit neuer Spalte: vorläufige Zeilen entstehen mit dem neuen Aufbau neu
	if err := c.conn.Exec(ctx, abfrageTestOffen, "ALTER TABLE ankunft ADD COLUMN neu UInt8"); err != nil {
		t.Fatal(err)
	}
	if err := c.legeAktuelleAn(ctx); err != nil {
		t.Fatal(err)
	}
	offen(zeilen("b", 4))
	if _, err := leser.AlsText(ctx, abfrageTestOffen, "SELECT sum(neu) FROM ankunft_aktuell"); err != nil {
		t.Fatalf("neue Spalte: %v", err)
	}
	pruefe("nach neuer Spalte", 9, 2, 5)

	if err := c.LoescheAnkunftTag(ctx, tag); err != nil {
		t.Fatal(err)
	}
	pruefe("Tag gelöscht", 0, 0, 0)
	if n, err := c.AlsText(ctx, abfrageTestOffen, "SELECT count() FROM system.tables WHERE database = currentDatabase() AND name LIKE '%bau%'"); err != nil || n[1][0] != "0" {
		t.Fatalf("Bautabellen übrig: %v %v", n, err)
	}
}

// Der Neuaufbau tauscht Datenbanken durch Umbenennen. Eine Merge-Sicht behält dabei den alten Namen der Datenbank; der
// nächste Start muss sie auf die eigene stellen, sonst liest jede Auswertung aus der falschen oder scheitert.
func TestOffeneFaktenNachUmbenennen(t *testing.T) {
	adresse := os.Getenv("FS_TEST_CLICKHOUSE")
	if adresse == "" {
		t.Skip("FS_TEST_CLICKHOUSE nicht gesetzt")
	}
	ctx := context.Background()
	passwort := os.Getenv("FS_TEST_CLICKHOUSE_PASSWORT")
	e := einstellungen.Vorgaben().ClickHouse
	e.Adresse, e.Datenbank = adresse, "fahrtenschreiber_test_vorher"
	alt, err := Verbinde(ctx, e, passwort)
	if err != nil {
		t.Fatal(err)
	}
	defer alt.Schliesse()
	const nachher = "fahrtenschreiber_test_nachher"
	defer func() {
		for _, d := range []string{e.Datenbank, nachher} {
			alt.conn.Exec(ctx, abfrageTestOffen, "DROP DATABASE IF EXISTS "+d+" SYNC")
		}
	}()
	if err := alt.RichteAktuelleEin(ctx); err != nil { // die Hälfte ist schon umgestellt, die andere noch eine Sicht
		t.Fatal(err)
	}
	for _, x := range faktenTabellen()[:2] {
		if err := alt.conn.Exec(ctx, abfrageTestOffen, "CREATE OR REPLACE TABLE "+Aktuell(x)+" AS "+x+" ENGINE = Merge(currentDatabase(), '^"+x+"(_offen)?$')"); err != nil {
			t.Fatal(err)
		}
	}
	if err := alt.conn.Exec(ctx, abfrageTestOffen, "DROP DATABASE IF EXISTS "+nachher+" SYNC"); err != nil {
		t.Fatal(err)
	}
	if err := alt.conn.Exec(ctx, abfrageTestOffen, "RENAME DATABASE "+e.Datenbank+" TO "+nachher); err != nil {
		t.Fatal(err)
	}
	e.Datenbank = nachher
	neu, err := Verbinde(ctx, e, passwort)
	if err != nil {
		t.Fatal(err)
	}
	defer neu.Schliesse()
	for _, x := range faktenTabellen() {
		var n uint64
		if err := neu.conn.QueryRow(ctx, abfrageTestOffen, "SELECT count() FROM "+Aktuell(x)).Scan(&n); err != nil {
			t.Errorf("%s nach dem Umbenennen: %v", Aktuell(x), err)
		}
	}
}

// tauschDatenbank legt eine eigene Datenbank an und liefert, wie viele Halte jede aktuelle Tabelle am Tag nennt.
func tauschDatenbank(t *testing.T) (context.Context, *ClickHouse, func() string) {
	t.Helper()
	ctx, c := nachfuellDatenbank(t)
	halte := func() string {
		t.Helper()
		teile := []string{"(SELECT count() FROM ankunft_aktuell)", "(SELECT uniqExact(tag, fahrt, pos) FROM ankunft_aktuell)", "(SELECT count() FROM ankunft FINAL)"}
		for _, v := range Verdichtungen {
			teile = append(teile, "(SELECT sum(halte) FROM "+Aktuell(v.Tabelle)+")", "(SELECT sum(halte) FROM "+v.Tabelle+")")
		}
		for i := range teile {
			teile[i] = "assumeNotNull(" + teile[i] + ")"
		}
		x, err := c.AlsText(ctx, abfrageTestOffen, "SELECT "+strings.Join(teile, ", "))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(x[1], " ")
	}
	return ctx, c, halte
}

// leser und endgueltig: Halte, wie halte sie nennt, wenn alle aktuellen Tabellen und alle endgültigen dieselben haben.
func halteText(leser, endgueltig int) string {
	s := fmt.Sprintf("%d %d %d", leser, leser, endgueltig)
	for range Verdichtungen {
		s += fmt.Sprintf(" %d %d", leser, endgueltig)
	}
	return s
}

func testHalte(tag time.Time, fahrt string, n int) (z [][]any) {
	for pos := range n {
		soll := tag.Add(8*time.Hour + time.Duration(pos)*time.Minute)
		z = append(z, []any{tag, fahrt, uint16(pos), soll, &soll, int32(0), "gefahren", uint8(1), (*int32)(nil),
			uint8(8), uint16(480 + pos), uint8(1), "L" + fahrt, "", "Ziel", "bus", uint16(3), "B", "S1", "Halt 1", "Halt 1", float32(50), float32(8), "Hessen",
			"test", tag, "test", "rt", "unterwegs", "Kreis", "Gemeinde", "06000000", "Werktag", "", "", "keine", ""})
	}
	return z
}

// Eine Runde mit neuem Fahrplan, abgebrochen nach jeder einzelnen Anweisung (sechste Prüfung vom 25.12.2026, Befunde 67 bis 69):
// Leser sehen in jeder Tabelle den alten Tag (9 Halte) oder den neuen (8), nie beide und nie einen halben. Nach einem Neustart
// holt dieselbe Runde alles nach, und es bleibt nichts liegen.
func TestTauschAbbruchUeberallEcht(t *testing.T) {
	t.Parallel()
	ctx, c, halte := tauschDatenbank(t)
	tag := time.Date(2030, 2, 4, 0, 0, 0, 0, time.UTC)
	runde := func(fahrplan string, fest, offen [][]any) error {
		for _, schritt := range []func() error{
			func() error { return c.BeginneFeste(ctx, tag) },
			func() error { return c.SchreibeFeste(ctx, tag, fest) },
			func() error { return c.TauscheFeste(ctx, tag, fahrplan, true) },
			func() error { return c.BeginneOffene(ctx, tag) },
			func() error { return c.SchreibeOffene(ctx, tag, offen) },
			func() error { return c.TauscheOffene(ctx, tag, true) },
			func() error { // zuletzt, wie der Faktenschreiber
				return c.SetzeAnkunftStand(ctx, tag, fahrplan, tag.Add(9*time.Hour), false, uint64(len(fest)))
			},
		} {
			if err := schritt(); err != nil {
				return err
			}
		}
		return nil
	}
	alt := func() {
		t.Helper()
		if err := runde("a", testHalte(tag, "a", 5), testHalte(tag, "b", 4)); err != nil {
			t.Fatal(err)
		}
		if g := halte(); g != halteText(9, 5) {
			t.Fatalf("vorher: %s", g)
		}
	}
	if err := c.RichteAktuelleEin(ctx); err != nil {
		t.Fatal(err)
	}
	alt()
	var anweisungen []string
	c.abbruch = func(s string) error { anweisungen = append(anweisungen, s); return nil }
	if err := runde("b", testHalte(tag, "c", 6), testHalte(tag, "d", 2)); err != nil {
		t.Fatal(err)
	}
	c.abbruch = nil
	stellen := 0
	tausch := func(k int) bool { return strings.Contains(anweisungen[k], "REPLACE PARTITION") }
	for k := range anweisungen { // vor dem ersten, nach dem letzten Tausch eines Blocks und vor jeder zwölften; -jede-anweisung: überall
		if !*jedeAnweisung && k%12 != 0 && (k == 0 || tausch(k) == tausch(k-1)) {
			continue
		}
		stellen++
		alt()
		n := 0
		c.abbruch = func(string) error {
			if n++; n > k {
				return errors.New("Strom weg")
			}
			return nil
		}
		err := runde("b", testHalte(tag, "c", 6), testHalte(tag, "d", 2))
		c.abbruch = nil
		if err == nil {
			t.Fatalf("Anweisung %d: kein Abbruch", k)
		}
		// Eine ältere Version hängt bei null an: Dann darf keine endgültige Zeile da sein
		if x, err := c.AlsText(ctx, abfrageTestOffen, "SELECT toString(toUInt8(argMax(bis, geschrieben) = toDateTime(0, 'UTC') AND assumeNotNull((SELECT count() FROM ankunft)) > 0)), argMax(fahrplan, geschrieben), assumeNotNull((SELECT arrayStringConcat(groupUniqArray(fahrt)) FROM ankunft)) FROM ankunft_lauf"); err != nil || x[1][0] != "0" ||
			x[1][1] == "a" && x[1][2] != "a" || x[1][1] == "b" && x[1][2] != "c" {
			t.Fatalf("Abbruch bei Anweisung %d: Der Stand passt nicht zu den endgültigen Zeilen: %v %v", k, x, err)
		}
		for _, wann := range []string{"danach", "nach dem Neustart"} {
			w := strings.Fields(halte())
			for i, x := range w {
				leser := i < 2 || i >= 3 && i%2 == 1
				if leser && x != "9" && x != "8" {
					t.Fatalf("Abbruch bei Anweisung %d, %s: %v", k, wann, w)
				}
			}
			if err := c.RichteAktuelleEin(ctx); err != nil {
				t.Fatal(err)
			}
		}
		// Weg zurück an dieser Stelle: Eine ältere Version sieht mindestens einen der beiden Tage ganz
		aeltereVersion(t, c)
		if x, err := c.AlsText(ctx, abfrageTestOffen, "SELECT toString(greatest(uniqExactIf((fahrt, pos), fahrt IN ('a', 'b')) = 9, uniqExactIf((fahrt, pos), fahrt IN ('c', 'd')) = 8)) FROM ankunft_aktuell"); err != nil || x[1][0] != "1" {
			t.Fatalf("Abbruch bei Anweisung %d, Weg zurück: %v %v", k, x, err)
		}
		if err := runde("b", testHalte(tag, "c", 6), testHalte(tag, "d", 2)); err != nil {
			t.Fatal(err)
		}
		if g := halte(); g != halteText(8, 6) {
			t.Fatalf("Abbruch bei Anweisung %d, nachgeholt: %s", k, g)
		}
	}
	if stellen < 8 {
		t.Fatalf("nur %d Stellen", stellen)
	}
	if x, err := c.AlsText(ctx, abfrageTestOffen, "SELECT count() FROM system.tables WHERE database = currentDatabase() AND name LIKE '%bau%'"); err != nil || x[1][0] != "0" {
		t.Fatalf("Reste: %v %v", x, err)
	}
}

// Bricht eine Runde zwischen zwei Tauschen ab, nennen die aktuellen Tabellen nach dem nächsten Start wieder dieselben Fahrten, auch wenn
// der Tag davor und danach gleich viele Halte hat (Befund 83). Passen sie schon, baut der Start nichts neu.
func TestOffeneTageGleichViele(t *testing.T) {
	t.Parallel()
	ctx, c, _ := tauschDatenbank(t)
	tag := time.Date(2030, 2, 4, 0, 0, 0, 0, time.UTC)
	runde := func(fest, offen string, verspaetung int32) error {
		zeilen := func(fahrt string, n int) [][]any {
			z := testHalte(tag, fahrt, n)
			for i, y := range z {
				v := verspaetung * int32(i-1) // auch zu früh
				y[slices.Index(Spalten["ankunft"], "echtzeit")], y[slices.Index(Spalten["ankunft"], "verspaetung_s")] = uint8(1), &v
			}
			return z
		}
		for _, schritt := range []func() error{
			func() error { return c.BeginneFeste(ctx, tag) },
			func() error { return c.SchreibeFeste(ctx, tag, zeilen(fest, 5)) },
			func() error { return c.TauscheFeste(ctx, tag, "q", true) },
			func() error { return c.BeginneOffene(ctx, tag) },
			func() error { return c.SchreibeOffene(ctx, tag, zeilen(offen, 4)) },
			func() error { return c.TauscheOffene(ctx, tag, true) },
			func() error { return c.SetzeAnkunftStand(ctx, tag, "q", tag.Add(9*time.Hour), false, 5) },
		} {
			if err := schritt(); err != nil {
				return err
			}
		}
		return nil
	}
	starte := func() (gebaut int) {
		t.Helper()
		c.abbruch = func(s string) error {
			if strings.HasPrefix(s, "INSERT") {
				gebaut++
			}
			return nil
		}
		defer func() { c.abbruch = nil }()
		if err := c.RichteAktuelleEin(ctx); err != nil {
			t.Fatal(err)
		}
		return gebaut
	}
	starte()
	for k := 1; k <= len(Verdichtungen); k++ { // so viele Tabellen sind schon getauscht
		if err := runde("a", "b", 60); err != nil {
			t.Fatal(err)
		}
		if n := starte(); n != 0 {
			t.Fatalf("%d Tabellen neu gebaut, obwohl alle passen", n)
		}
		n := 0
		c.abbruch = func(s string) error {
			if strings.Contains(s, "_aktuell REPLACE PARTITION") {
				if n++; n > k {
					return errors.New("Strom weg")
				}
			}
			return nil
		}
		if err := runde("c", "d", 90); err == nil {
			t.Fatal("kein Abbruch")
		}
		starte()
		roh, err := c.AlsText(ctx, abfrageTestOffen, "SELECT toString(sum(verspaetung_s)), arrayStringConcat(arraySort(groupUniqArray(toString(linie)))) FROM ankunft_aktuell")
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range Verdichtungen {
			linien := "'" + roh[1][1] + "'"
			if strings.Contains(v.Gruppen, "linie") {
				linien = "arrayStringConcat(arraySort(groupUniqArray(toString(linie))))"
			}
			x, err := c.AlsText(ctx, abfrageTestOffen, "SELECT toString(sum(verspaetung_summe)), "+linien+" FROM "+Aktuell(v.Tabelle))
			if err != nil || !slices.Equal(x[1], roh[1]) {
				t.Fatalf("nach %d Tauschen: %s nennt %v, ankunft_aktuell %v (%v)", k, v.Tabelle, x, roh, err)
			}
		}
	}
}

// Zwei Fassungen eines Tages mit gleichen Summen (Befund 90): Verspätungen von 0 und 600 statt zweimal 300 Sekunden, und zwei Halte ohne
// Bedienung an einer Fahrt statt an zweien. Nach einem Abbruch beim Tausch passt ankunft_tag nach dem Start wieder zu den Zeilen.
func TestOffeneTageGleicheSummen(t *testing.T) {
	t.Parallel()
	ctx, c, _ := tauschDatenbank(t)
	tag := time.Date(2030, 2, 4, 0, 0, 0, 0, time.UTC)
	type fassung struct {
		verspaetung [2]int32 // der ersten Halte von a
		aus         [2][2]int
	}
	vorher := fassung{[2]int32{0, 600}, [2][2]int{{0, 2}, {0, 3}}}
	runde := func(x fassung) error {
		fahrten := [][][]any{testHalte(tag, "a", 4), testHalte(tag, "b", 4)}
		for f, z := range fahrten {
			for i, y := range z {
				v := int32(0)
				if f == 0 && i < 2 {
					v = x.verspaetung[i]
				}
				y[slices.Index(Spalten["ankunft"], "echtzeit")], y[slices.Index(Spalten["ankunft"], "verspaetung_s")] = uint8(1), v
				if x.aus[0] == [2]int{f, i} || x.aus[1] == [2]int{f, i} {
					y[slices.Index(Spalten["ankunft"], "status")] = "ausgelassen"
				}
			}
		}
		for _, schritt := range []func() error{
			func() error { return c.BeginneOffene(ctx, tag) },
			func() error { return c.SchreibeOffene(ctx, tag, slices.Concat(fahrten...)) },
			func() error { return c.TauscheOffene(ctx, tag, true) },
			func() error { return c.SetzeAnkunftStand(ctx, tag, "q", time.Unix(0, 0), false, 0) },
		} {
			if err := schritt(); err != nil {
				return err
			}
		}
		return nil
	}
	bild := func() string {
		t.Helper()
		x, err := c.AlsText(ctx, abfrageTestOffen, "SELECT toString(sumForEach(verteilung)), toString(sum(fahrten_ausgefallen)), toString(sum(verspaetung_summe)) FROM ankunft_tag_aktuell")
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(x[1], " ")
	}
	if err := c.RichteAktuelleEin(ctx); err != nil {
		t.Fatal(err)
	}
	for _, neu := range []fassung{{[2]int32{300, 300}, vorher.aus}, {vorher.verspaetung, [2][2]int{{0, 2}, {1, 3}}}} {
		if err := runde(vorher); err != nil {
			t.Fatal(err)
		}
		soll, n := bild(), 0
		c.abbruch = func(s string) error {
			if strings.Contains(s, "_aktuell REPLACE PARTITION") {
				if n++; n > 1 { // ankunft_tag ist schon neu
					return errors.New("Strom weg")
				}
			}
			return nil
		}
		err := runde(neu)
		c.abbruch = nil
		if err == nil || bild() == soll {
			t.Fatalf("Abbruch nach dem ersten Tausch erwartet: %v, %s", err, bild())
		}
		if err := c.RichteAktuelleEin(ctx); err != nil {
			t.Fatal(err)
		}
		if ist := bild(); ist != soll {
			t.Fatalf("nach dem Start: %s statt %s", ist, soll)
		}
	}
}

// BereinigeTag legt Zeilen zusammen, die eine abgebrochene Runde schon schrieb (Befund 87).
func TestBereinigeTagEcht(t *testing.T) {
	t.Parallel()
	ctx, c, _ := tauschDatenbank(t)
	tag := time.Date(2030, 2, 4, 0, 0, 0, 0, time.UTC)
	for _, n := range []int{2, 5} {
		if err := c.schreibeNach(ctx, "ankunft", "ankunft", testHalte(tag, "a", n)); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := c.BereinigeTag(ctx, tag); err != nil {
			t.Fatal(err)
		}
		if x, err := c.AlsText(ctx, abfrageTestOffen, "SELECT toString(count()) FROM ankunft"); err != nil || x[1][0] != "5" {
			t.Fatalf("%v statt 5 Zeilen (%v)", x, err)
		}
	}
}

// aeltereVersion macht aus den aktuellen Tabellen wieder Sichten, mit denselben Anweisungen wie Version 0.18.18 beim Start.
func aeltereVersion(t *testing.T, c *ClickHouse) {
	t.Helper()
	for _, x := range faktenTabellen() {
		if o, err := c.aufbauVon(context.Background(), x, Offen(x)); err != nil || !o.passt() {
			t.Fatalf("Version 0.18.18 ersetzte %s durch eine leere: %+v %v", Offen(x), o, err)
		}
		if err := c.conn.Exec(context.Background(), abfrageTestOffen, "CREATE OR REPLACE TABLE "+Aktuell(x)+" AS "+x+" ENGINE = Merge(currentDatabase(), '^"+x+"(_offen)?$')"); err != nil {
			t.Fatal(err)
		}
	}
}

// Umzug von Version 0.18.18 in jedem Zustand, den sie hinterlassen kann, abgebrochen vor jeder einzelnen Anweisung, zurück und noch
// einmal vor (siebte Prüfung vom 25.12.2026, Befunde 72, 73 und 78): Leser sehen jeden Tag mit denselben Zeilen wie davor.
func TestAktuelleUmstellenEcht(t *testing.T) {
	t.Parallel()
	ctx, c, _ := tauschDatenbank(t)
	exec := func(sql string) {
		t.Helper()
		if err := c.conn.Exec(ctx, abfrageTestOffen, sql); err != nil {
			t.Fatal(err)
		}
	}
	const n = 6
	type zeilen = map[string]int // Fahrt → Halte
	erster := time.Date(2030, 2, 1, 0, 0, 0, 0, time.UTC)
	tage := []struct {
		was           string
		fest, offen   zeilen
		plan          string // im Stand
		bis           int    // Stunde, 0: null
		zu            bool
		danach, zeile string // Fahrplan im Stand nach der Umstellung, Fahrplan der Zeilen
	}{
		{"abgeschlossen", zeilen{"a": n}, nil, "q a", 9, true, "q a", "q a"},
		{"abgeschlossen, mit Resten", zeilen{"a": n}, zeilen{"a": n}, "q a", 9, true, "q a", "q a"},
		{"offen", zeilen{"a": n}, zeilen{"b": 2}, "q a", 9, false, "q a", "q a"},
		{"offen, noch nichts endgültig", nil, zeilen{"b": 2}, "q a", 0, false, "q a", "q a"},
		{"nach einem Fahrplanwechsel", nil, zeilen{"a": n, "b": 1}, "", 0, false, "q b", "q b"},
		{"danach abgebrochen", zeilen{"a": 3}, zeilen{"a": n, "b": 1}, "", 0, false, "q b" + NeuMarke, "q b"},
		{"beim Ersetzen abgebrochen", zeilen{"alt": n}, zeilen{"a": n, "b": 1}, "q a", 9, false, "q a", "q b"},
		{"endgültige halb geschrieben", zeilen{"a": n, "c": 2}, zeilen{"b": 1}, "q a", 9, false, "q a", "q a"},
		{"nie geschrieben", nil, nil, "", 0, false, "", ""},
	}
	staende := func() {
		t.Helper()
		exec("TRUNCATE TABLE ankunft_lauf")
		for i, x := range tage {
			if err := c.SetzeAnkunftStand(ctx, erster.AddDate(0, 0, i), x.plan, time.Unix(0, 0).Add(time.Duration(min(x.bis, 1))*time.Duration(erster.AddDate(0, 0, i).Unix()+int64(x.bis)*3600)*time.Second), x.zu, 0); err != nil {
				t.Fatal(err)
			}
		}
	}
	for i, x := range tage {
		tag := erster.AddDate(0, 0, i)
		for j, m := range []zeilen{x.fest, x.offen} {
			ziel := []func(string) string{func(t string) string { return t }, Offen}[j]
			for fahrt, k := range m {
				z := testHalte(tag, fahrt, k)
				for _, y := range z {
					y[slices.Index(Spalten["ankunft"], "fahrplan")] = x.zeile
				}
				if err := c.schreibeNach(ctx, "ankunft", ziel("ankunft"), z); err != nil {
					t.Fatal(err)
				}
			}
			for _, v := range Verdichtungen {
				for _, sql := range v.verdichteNach(ziel(v.Tabelle), ziel("ankunft"), tag) {
					exec(sql)
				}
			}
		}
	}
	// bild nennt je Tag, was Leser sehen: Zeilen und Inhalt in ankunft, Halte je verdichteter Tabelle
	bild := func() []string {
		t.Helper()
		x, err := c.AlsText(ctx, abfrageTestOffen, "SELECT toString(tag), toString(count()), toString(sum(cityHash64(fahrt, pos, verspaetung_s))) FROM ankunft_aktuell GROUP BY tag ORDER BY tag")
		if err != nil {
			t.Fatal(err)
		}
		var aus []string
		for _, z := range x[1:] {
			s := strings.Join(z, " ")
			for _, v := range Verdichtungen {
				h, err := c.AlsText(ctx, abfrageTestOffen, "SELECT toString(sum(halte)) FROM "+Aktuell(v.Tabelle)+" WHERE tag = '"+z[0]+"'")
				if err != nil {
					t.Fatal(err)
				}
				s += " " + h[1][0]
			}
			aus = append(aus, s)
		}
		return aus
	}
	aeltereVersion(t, c)
	staende()
	soll := bild()
	if len(soll) != len(tage)-1 {
		t.Fatalf("Ausgangslage: %v", soll)
	}
	mitResten := slices.Clone(soll) // Reste an abgeschlossenen Tagen zählte 0.18.18 doppelt; das endet mit der Umstellung
	mitResten[1] = tagText(erster.AddDate(0, 0, 1)) + strings.TrimPrefix(soll[0], tagText(erster))
	pruefe := func(wann string, soll []string) {
		t.Helper()
		ist := bild()
		for i := range soll {
			if i >= len(ist) || ist[i] != soll[i] {
				t.Fatalf("%s, Tag „%s“:\n%v\nerwartet\n%v", wann, tage[i].was, ist, soll)
			}
		}
	}
	if err := c.legeAktuelleAn(ctx); err != nil {
		t.Fatal(err)
	}
	if a, err := c.aufbauVon(ctx, "ankunft", Aktuell("ankunft")); err != nil || a.eigeneDaten {
		t.Fatalf("Ein Dienst, der nicht schreibt, hat umgestellt: %+v %v", a, err)
	}
	stand := func(wann string) {
		t.Helper()
		for i, x := range tage {
			var plan string
			var nulls, fest uint64
			tag := tagText(erster.AddDate(0, 0, i))
			if err := c.conn.QueryRow(ctx, abfrageTestOffen, "SELECT argMax(fahrplan, geschrieben), toUInt64(argMax(bis, geschrieben) = toDateTime(0, 'UTC')), assumeNotNull((SELECT count() FROM ankunft WHERE tag = '"+tag+"')) FROM ankunft_lauf WHERE tag = '"+tag+"'").Scan(&plan, &nulls, &fest); err != nil {
				t.Fatal(err)
			}
			if plan != x.danach || nulls == 1 && fest > 0 {
				t.Fatalf("%s, Tag „%s“: Stand %q, auf null %d, endgültige Zeilen %d", wann, x.was, plan, nulls, fest)
			}
		}
	}
	var anweisungen []string
	c.abbruch = func(s string) error { anweisungen = append(anweisungen, s); return nil }
	if err := c.RichteAktuelleEin(ctx); err != nil {
		t.Fatal(err)
	}
	c.abbruch = nil
	pruefe("umgestellt", mitResten)
	stand("umgestellt")
	if len(anweisungen) < 40 {
		t.Fatalf("nur %d Anweisungen", len(anweisungen))
	}
	for k := range anweisungen {
		if !*jedeAnweisung && k%20 != 0 && (k == 0 || !strings.Contains(anweisungen[k-1], "EXCHANGE")) {
			continue
		}
		aeltereVersion(t, c)
		staende()
		i := 0
		c.abbruch = func(string) error {
			if i++; i > k {
				return errors.New("Strom weg")
			}
			return nil
		}
		err := c.RichteAktuelleEin(ctx)
		c.abbruch = nil
		if err == nil {
			t.Fatalf("Anweisung %d: kein Abbruch", k)
		}
		if k%2 == 0 { // zurück und noch einmal vor
			aeltereVersion(t, c)
			pruefe(fmt.Sprintf("Abbruch bei %d, zurück", k), soll)
		}
		if err := c.RichteAktuelleEin(ctx); err != nil {
			t.Fatal(err)
		}
		pruefe(fmt.Sprintf("Abbruch bei %d, neu gestartet", k), mitResten)
	}
	stand("nach Abbrüchen")

	// Neue Spalte: Auch vorläufige Zeilen bleiben, die kein Fahrplan mehr neu schreibt
	exec("ALTER TABLE ankunft ADD COLUMN neu UInt8")
	if err := c.legeAktuelleAn(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.RichteAktuelleEin(ctx); err != nil {
		t.Fatal(err)
	}
	pruefe("neue Spalte", mitResten)

	// Abgeschlossene Tage folgen ihrer Faktentabelle, aber nie zu weniger Halten; offene setzt nur die Runde neu ein
	zu, offen := erster, erster.AddDate(0, 0, 2)
	exec("ALTER TABLE ankunft DROP PARTITION '" + tagText(zu) + "'")
	exec("ALTER TABLE ankunft_linie DROP PARTITION '" + tagText(zu) + "'")
	exec("ALTER TABLE ankunft DROP PARTITION '" + tagText(offen) + "'")
	if err := c.GleicheAktuelleAb(ctx); err != nil {
		t.Fatal(err)
	}
	pruefe("endgültige Zeilen verschwunden", mitResten)
	if err := c.Schreibe(ctx, "ankunft", testHalte(zu, "c", n+2)); err != nil {
		t.Fatal(err)
	}
	if b, err := c.PruefeVerdichtung(ctx, zu, false, false, 2); err != nil || len(b.NeuGebaut) != len(Verdichtungen) { // wie der Abgleich nach einem Start
		t.Fatal(b, err)
	}
	if g := strings.Fields(bild()[0]); g[1] != fmt.Sprint(n+2) || g[3] != g[1] || g[len(g)-1] != g[1] {
		t.Fatalf("mehr endgültige Halte: %v", g)
	}

	// Bricht ein Dienst zwischen den Tauschen ab, zählen nach dem Start alle Tabellen dieselben Halte (Befund 79)
	exec("ALTER TABLE ankunft_linie_aktuell DROP PARTITION '" + tagText(offen) + "'")
	if err := c.RichteAktuelleEin(ctx); err != nil {
		t.Fatal(err)
	}
	if g := bild()[2]; g != mitResten[2] {
		t.Fatalf("offener Tag nach dem Start: %s, erwartet %s", g, mitResten[2])
	}
}
