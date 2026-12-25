package umwelt

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
)

// Eine Zeile, die aus einer Tabelle verschwindet, verschwindet auch aus der Datenbank: Die ISPO stand für München in der
// Tabelle und fand in Amsterdam statt. Ereignisse anderer Quellen bleiben.
func TestGestricheneZeileVerschwindet(t *testing.T) {
	adresse := os.Getenv("FS_TEST_CLICKHOUSE")
	if adresse == "" {
		t.Skip("FS_TEST_CLICKHOUSE nicht gesetzt")
	}
	ctx := context.Background()
	e := einstellungen.Vorgaben()
	e.ClickHouse.Adresse, e.ClickHouse.Datenbank = adresse, "fahrtenschreiber_test_umwelt"
	e.Umwelt.Tabellen = t.TempDir()
	ch, err := datenbank.Verbinde(ctx, e.ClickHouse, os.Getenv("FS_TEST_CLICKHOUSE_PASSWORT"))
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Schliesse()
	if err := ch.Loesche(ctx, "umwelt_ereignis", "1 = 1"); err != nil {
		t.Fatal(err)
	}
	const messe = "2026-10-20,2026-10-23,glasstec,Messe Düsseldorf,51.26,6.75,27000,2026,https://x.test,https://x.test\n"
	tabelle := func(name, zeilen string) {
		kopf := ""
		for i, s := range Handtabellen[name] {
			if i > 0 {
				kopf += ","
			}
			kopf += s
		}
		if err := os.WriteFile(filepath.Join(e.Umwelt.Tabellen, name+".csv"), []byte(kopf+"\n"+zeilen), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name := range Handtabellen {
		tabelle(name, "")
	}
	tabelle("messen", messe+"2026-11-03,2026-11-05,ISPO Munich,Messe München,48.14,11.70,,,,https://x.test\n")
	l, err := NeuerLauf(e, ch, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	if err != nil {
		t.Fatal(err)
	}
	jetzt := time.Now().UTC().Truncate(time.Second)
	spiel := Ereignis{Quelle: "openligadb", Art: "spiel", Kennung: "1", Beginn: jetzt, Ende: jetzt, Daten: map[string]string{}}
	if err := ch.Schreibe(ctx, "umwelt_ereignis", [][]any{spiel.Zeile(jetzt.Add(-time.Hour))}); err != nil {
		t.Fatal(err)
	}
	if n, err := l.hand(ctx, jetzt); err != nil || n != 2 {
		t.Fatalf("%d Zeilen, %v", n, err)
	}
	tabelle("messen", messe)
	if _, err := l.hand(ctx, jetzt.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	text, err := ch.AlsText(ctx, abfrageHand, "SELECT arrayStringConcat(arraySort(groupArray(if(name = '', kennung, name))), ' ') FROM umwelt_ereignis FINAL")
	if err != nil || text[1][0] != "1 glasstec" {
		t.Fatalf("Ereignisse: %v %v, erwartet das Spiel und die glasstec", text, err)
	}
}
