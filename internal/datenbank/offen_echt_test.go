package datenbank

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

var abfrageTestOffen = Benenne("test_offen")

// Läuft nur mit einem echten Server: FS_TEST_CLICKHOUSE=host:port, FS_TEST_CLICKHOUSE_PASSWORT.
// Der Leser des Editors sieht über <tabelle>_aktuell endgültige und vorläufige Zeilen zusammen; ein Tausch ersetzt nur
// die vorläufigen, ankunft bleibt unberührt; eine neue Spalte in ankunft kommt auch in den vorläufigen Zeilen an.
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
			for _, x := range []string{Offen(t0), Aktuell(t0)} {
				if err := c.conn.Exec(ctx, abfrageTestOffen, "DROP TABLE IF EXISTS "+x+" SYNC"); err != nil {
					t.Fatal(err)
				}
			}
		}
		fehler := make(chan error, 6)
		for range cap(fehler) {
			go func() { fehler <- c.legeOffeneAn(ctx) }()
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
	offen(zeilen("a", 3), zeilen("b", 1))
	pruefe("beide unterwegs", 4, 2, 0)
	offen(zeilen("b", 2))
	if err := c.Schreibe(ctx, "ankunft", zeilen("a", 5)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.VerdichteRunde(ctx, tag, tag, false, false, 2); err != nil {
		t.Fatal(err)
	}
	pruefe("a endgültig, b unterwegs", 7, 2, 5)

	// Start nach einem Umzug mit neuer Spalte: vorläufige Zeilen entstehen mit dem neuen Aufbau neu
	if err := c.conn.Exec(ctx, abfrageTestOffen, "ALTER TABLE ankunft ADD COLUMN neu UInt8"); err != nil {
		t.Fatal(err)
	}
	if err := c.legeOffeneAn(ctx); err != nil {
		t.Fatal(err)
	}
	offen(zeilen("b", 4))
	if _, err := leser.AlsText(ctx, abfrageTestOffen, "SELECT sum(neu) FROM ankunft_aktuell"); err != nil {
		t.Fatalf("neue Spalte: %v", err)
	}
	pruefe("nach neuer Spalte", 9, 2, 5)

	// Neuer Fahrplan: Der ganze Tag entsteht daneben neu. Bis er fertig ist, und wenn das Ersetzen scheitert, bleibt der alte
	bereite := func() {
		t.Helper()
		if err := c.BeginneOffene(ctx, tag); err != nil {
			t.Fatal(err)
		}
		if err := c.SchreibeOffene(ctx, tag, zeilen("neu", 6)); err != nil {
			t.Fatal(err)
		}
	}
	bereite()
	pruefe("vorbereitet", 9, 2, 5)
	if err := c.conn.Exec(ctx, abfrageTestOffen, "DROP TABLE "+offenBau("ankunft", tag)+" SYNC"); err != nil {
		t.Fatal(err)
	}
	if err := c.ErsetzeAnkunftTag(ctx, tag, true); err == nil {
		t.Fatal("Fehler ohne vorbereitete Zeilen erwartet")
	}
	pruefe("Ersetzen gescheitert", 9, 2, 5)
	bereite()
	if err := c.ErsetzeAnkunftTag(ctx, tag, true); err != nil {
		t.Fatal(err)
	}
	pruefe("ersetzt", 6, 1, 0)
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
