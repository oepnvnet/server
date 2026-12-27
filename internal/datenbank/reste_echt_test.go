package datenbank

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

var abfrageTestReste = Benenne("test_reste")

func testStatus(anlage, status string, um time.Time) []any {
	return []any{"fasta", anlage, um, uint8(1), status, ""}
}

// Eine Quelle und ihr Nachtrag vergleichen vielleicht zugleich, in derselben Tabelle und unter demselben Namen: Keiner verliert dabei
// Zeilen. Läuft nur mit FS_TEST_CLICKHOUSE.
func TestVergleicheNebeneinanderEcht(t *testing.T) {
	ctx, c := nachfuellDatenbank(t)
	beginn, um := time.Now(), time.Date(2026, 12, 27, 8, 0, 0, 0, time.UTC)
	const schreiber, runden, je = 4, 6, 5
	if err := c.Schreibe(ctx, "anlage_status", [][]any{testStatus("schon da", "ACTIVE", um)}); err != nil { // sonst gäbe es nichts zu vergleichen
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for s := range schreiber {
		wg.Go(func() {
			for r := range runden {
				zeilen, nr := [][]any{testStatus("schon da", "ACTIVE", um)}, []uint32{1}
				for i := range je {
					zeilen, nr = append(zeilen, testStatus(fmt.Sprint(s, ".", r, ".", i), "ACTIVE", um)), append(nr, 1)
				}
				if n, err := c.SchreibeNeue(ctx, "anlage_status", zeilen, nr, beginn); err != nil || n != 1 {
					t.Errorf("%d standen schon da, %v", n, err)
				}
			}
		})
	}
	wg.Wait()
	x, err := c.AlsText(ctx, abfrageTestReste, "SELECT toString(count()), toString(uniqExact(anlage_id)) FROM anlage_status")
	if soll := fmt.Sprint(schreiber*runden*je + 1); err != nil || x[1][0] != soll || x[1][1] != soll {
		t.Fatalf("%v statt %s Zeilen, %v", x, soll, err)
	}
	if x, err := c.AlsText(ctx, abfrageTestReste, "SELECT name FROM system.tables WHERE database = currentDatabase() AND name LIKE '%neustart%'"); err != nil || len(x) > 1 {
		t.Fatalf("Reste: %v, %v", x, err)
	}
}

// Eine Vergleichstabelle, die ein abgeschossener Verarbeiter liegen ließ, räumt der nächste Start weg, andere Tabellen nicht.
func TestVergleichstabellenAufraeumenEcht(t *testing.T) {
	ctx, c := nachfuellDatenbank(t)
	fremd := []string{"anlage_status_neustart_0123456789abcdef_alt", "anlage_status_neustart_20261227", "anlage_status_neustart_sicherung",
		"eigene_neustart_0123456789abcdef", "x_anlage_status_neustart_0123456789abcdef"}
	eigen := "anlage_status_neustart_0123456789abcdef"
	for _, n := range append([]string{eigen}, fremd...) {
		if err := c.conn.Exec(ctx, abfrageTestReste, "CREATE TABLE "+n+" AS anlage_status"); err != nil {
			t.Fatal(err)
		}
	}
	uebrig := func() string {
		t.Helper()
		x, err := c.AlsText(ctx, abfrageTestReste, "SELECT arrayStringConcat(arraySort(groupArray(name)), ' ') FROM system.tables WHERE database = currentDatabase() AND name LIKE '%neustart%'")
		if err != nil {
			t.Fatal(err)
		}
		return x[1][0]
	}
	if _, err := c.Reste(ctx, "fasta", "fasta", "fasta"); err != nil {
		t.Fatal(err)
	}
	if s := uebrig(); s != eigen+" "+strings.Join(fremd, " ") {
		t.Fatalf("eine, die vielleicht gerade jemand benutzt, ist weg: %s", s)
	}
	alt := nebenAlter
	nebenAlter = 0
	defer func() { nebenAlter = alt }()
	c.vergleicheEinmal = sync.Once{} // der nächste Start
	if _, err := c.Reste(ctx, "fasta", "fasta", "fasta"); err != nil {
		t.Fatal(err)
	}
	if s := uebrig(); s != strings.Join(fremd, " ") {
		t.Fatalf("übrig: %s; bleiben sollen %v", s, fremd)
	}
}
