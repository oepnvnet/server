package datenbank

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

var abfrageTestOffen = Benenne("test_offen")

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
	ctx, c, halte := tauschDatenbank(t)
	tag := time.Date(2030, 2, 4, 0, 0, 0, 0, time.UTC)
	runde := func(fahrplan string, fest, offen [][]any) error {
		for _, schritt := range []func() error{
			func() error { return c.BeginneFeste(ctx, tag) },
			func() error { return c.SchreibeFeste(ctx, tag, fest) },
			func() error { return c.TauscheFeste(ctx, tag, fahrplan, true) },
			func() error {
				return c.SetzeAnkunftStand(ctx, tag, fahrplan, tag.Add(9*time.Hour), false, uint64(len(fest)))
			},
			func() error { return c.BeginneOffene(ctx, tag) },
			func() error { return c.SchreibeOffene(ctx, tag, offen) },
			func() error { return c.TauscheOffene(ctx, tag, true) },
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
	for k, s := range anweisungen { // vor und nach jedem Tausch, beim Bauen genügt jede zehnte
		if k%10 != 0 && !strings.Contains(s, "REPLACE PARTITION") && !strings.Contains(anweisungen[k-1], "REPLACE PARTITION") {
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
		if err := runde("b", testHalte(tag, "c", 6), testHalte(tag, "d", 2)); err != nil {
			t.Fatal(err)
		}
		if g := halte(); g != halteText(8, 6) {
			t.Fatalf("Abbruch bei Anweisung %d, nachgeholt: %s", k, g)
		}
	}
	if stellen < 12 {
		t.Fatalf("nur %d Stellen", stellen)
	}
	if x, err := c.AlsText(ctx, abfrageTestOffen, "SELECT count() FROM system.tables WHERE database = currentDatabase() AND (name LIKE '%bau%' OR name LIKE '%offen%')"); err != nil || x[1][0] != "0" {
		t.Fatalf("Reste: %v %v", x, err)
	}
}

// Umzug von einer Version, in der <tabelle>_aktuell eine Sicht auf ankunft und ankunft_offen war, und der Weg zurück: Vorläufige Zeilen
// offener Tage kommen mit, Reste an abgeschlossenen nicht, und wer nicht schreibt, stellt nichts um.
func TestAktuelleUmstellenEcht(t *testing.T) {
	ctx, c, halte := tauschDatenbank(t)
	exec := func(sql string) {
		t.Helper()
		if err := c.conn.Exec(ctx, abfrageTestOffen, sql); err != nil {
			t.Fatal(err)
		}
	}
	zu, offen := time.Date(2030, 2, 3, 0, 0, 0, 0, time.UTC), time.Date(2030, 2, 4, 0, 0, 0, 0, time.UTC)
	for _, x := range faktenTabellen() {
		exec("CREATE TABLE " + Offen(x) + " AS " + x)
	}
	for _, x := range []struct {
		tag  time.Time
		n    int
		wohl bool
	}{{zu, 5, true}, {offen, 3, false}} {
		for i, ziel := range []string{"ankunft", Offen("ankunft")} { // am abgeschlossenen Tag liegen dieselben Fahrten noch vorläufig da
			fahrt := []string{"a", map[bool]string{true: "a", false: "b"}[x.wohl]}[i]
			if err := c.schreibeNach(ctx, "ankunft", ziel, testHalte(x.tag, fahrt, x.n)); err != nil {
				t.Fatal(err)
			}
			for _, v := range Verdichtungen {
				bau := map[bool]string{true: v.Tabelle, false: Offen(v.Tabelle)}[i == 0]
				for _, sql := range v.verdichteNach(bau, ziel, x.tag) {
					exec(sql)
				}
			}
		}
		if err := c.SetzeAnkunftStand(ctx, x.tag, "a", x.tag.Add(9*time.Hour), x.wohl, uint64(x.n)); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.legeAktuelleAn(ctx); err != nil {
		t.Fatal(err)
	}
	if a, err := c.aufbauVon(ctx, "ankunft"); err != nil || a.eigeneDaten {
		t.Fatalf("Ein Dienst, der nicht schreibt, hat umgestellt: %+v %v", a, err)
	}
	if err := c.RichteAktuelleEin(ctx); err != nil {
		t.Fatal(err)
	}
	if g := halte(); g != halteText(11, 8) { // 5 am ersten Tag, 3 + 3 am zweiten
		t.Fatalf("umgestellt: %s", g)
	}
	if x, err := c.AlsText(ctx, abfrageTestOffen, "SELECT count() FROM system.tables WHERE database = currentDatabase() AND name LIKE '%offen%'"); err != nil || x[1][0] != "0" {
		t.Fatalf("Tabellen übrig: %v %v", x, err)
	}
	// Abgeschlossene Tage folgen ihrer Faktentabelle, offene nicht
	for _, x := range []time.Time{zu, offen} {
		if err := c.Schreibe(ctx, "ankunft", testHalte(x, "c", 2)); err != nil {
			t.Fatal(err)
		}
		if err := c.VerdichteAnkunft(ctx, x); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.GleicheAktuelleAb(ctx); err != nil {
		t.Fatal(err)
	}
	if g := halte(); g != halteText(13, 12) {
		t.Fatalf("abgeglichen: %s", g)
	}
	// Baut der Abgleich nach einem Start einen abgeschlossenen Tag neu, sehen Leser ihn sofort
	exec("ALTER TABLE ankunft_linie DROP PARTITION '" + tagText(zu) + "'")
	exec("ALTER TABLE ankunft_linie_aktuell DROP PARTITION '" + tagText(zu) + "'")
	if b, err := c.PruefeVerdichtung(ctx, zu, false, false, 2); err != nil || !slices.Contains(b.NeuGebaut, "ankunft_linie") {
		t.Fatal(b, err)
	}
	if g := halte(); g != halteText(13, 12) {
		t.Fatalf("nach dem Abgleich: %s", g)
	}
	// Ein Dienst mit älterer Version macht wieder Sichten daraus; die nächste Runde stellt sie um
	for _, x := range faktenTabellen() {
		exec("CREATE OR REPLACE TABLE " + Aktuell(x) + " AS " + x + " ENGINE = Merge(currentDatabase(), '^" + x + "(_offen)?$')")
	}
	if err := c.BeginneOffene(ctx, offen); err != nil {
		t.Fatal(err)
	}
	if err := c.SchreibeOffene(ctx, offen, testHalte(offen, "b", 4)); err != nil {
		t.Fatal(err)
	}
	if err := c.TauscheOffene(ctx, offen, true); err != nil {
		t.Fatal(err)
	}
	if g := halte(); g != halteText(16, 12) {
		t.Fatalf("nach dem Weg zurück: %s", g)
	}
}
