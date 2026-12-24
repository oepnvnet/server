package abfrage

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
)

// Vor dem Beginn der Aufzeichnung stehen Tage nur mit Fahrplan in der Tabelle. Datenstand und der Zeitraum der Zahlen
// beginnen am ersten Tag mit Echtzeit. Läuft nur mit FS_TEST_CLICKHOUSE und FS_TEST_CLICKHOUSE_PASSWORT.
func TestErsterTagMitEchtzeitEcht(t *testing.T) {
	adresse := os.Getenv("FS_TEST_CLICKHOUSE")
	if adresse == "" {
		t.Skip("FS_TEST_CLICKHOUSE nicht gesetzt")
	}
	ctx := context.Background()
	ce := einstellungen.Vorgaben().ClickHouse
	ce.Adresse, ce.Datenbank = adresse, "fahrtenschreiber_test"
	ch, err := datenbank.Verbinde(ctx, ce, os.Getenv("FS_TEST_CLICKHOUSE_PASSWORT"))
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Schliesse()
	// Tage vor allen anderen Tests, danach wieder leer: der erste Tag gilt für die ganze Tabelle
	for i, echtzeit := range []int{0, 1, 80} { // Halte mit Echtzeit von 100
		tag := time.Date(2020, 3, 1+i, 0, 0, 0, 0, time.UTC)
		if err := ch.LoescheAnkunftTag(ctx, tag); err != nil {
			t.Fatal(err)
		}
		defer ch.LoescheAnkunftTag(ctx, tag)
		var zeilen [][]any
		soll := tag.Add(8 * time.Hour)
		for n := range 100 {
			mit := uint8(0)
			if n < echtzeit {
				mit = 1
			}
			zeilen = append(zeilen, []any{tag, fmt.Sprint(n), uint16(0), soll, &soll, int32(0), "gefahren", mit, (*int32)(nil),
				uint8(8), uint16(480), uint8(tag.Weekday()), "RE1", "", "Ziel", "zug", uint16(2), "DB", "A", "A", "A", float32(50), float32(8),
				"Land", "test", soll, "test", "delfi_original_rt", "", "Kreis", "Ort", "", "Werktag", "", "", "", ""})
		}
		if err := ch.Schreibe(ctx, "ankunft", zeilen); err != nil {
			t.Fatal(err)
		}
		if err := ch.VerdichteAnkunft(ctx, tag); err != nil {
			t.Fatal(err)
		}
		if err := ch.Schreibe(ctx, "ankunft_lauf", [][]any{{tag, "test", soll, uint8(1), uint64(100), time.Now().UTC().Add(2 * time.Second)}}); err != nil {
			t.Fatal(err)
		}
	}
	e := einstellungen.Vorgaben().Editor
	v, err := LadeVerzeichnis(e, vorgabeGattungen)
	if err != nil {
		t.Fatal(err)
	}
	d := NeuerDienst(v, ch, e)
	if von, _, err := d.Datenstand(ctx); err != nil || von != "2020-03-03" {
		t.Errorf("Datenstand ab %q (%v), erwartet den ersten Tag mit Echtzeit 2020-03-03", von, err)
	}
	if z, err := d.Zusammenhang(ctx, "2020-03-04"); err != nil || z.Von != "2020-03-03" || z.Bis != "2020-03-04" {
		t.Errorf("Zusammenhang: %+v %v", z, err)
	}
	// liegt der ganze Zeitraum davor, bleibt er, wie er gefragt war
	if von, err := d.abErstemTag(ctx, "2020-02-01", "2020-03-01"); err != nil || von != "2020-02-01" {
		t.Errorf("Zeitraum vor der Aufzeichnung: %q %v", von, err)
	}
}
