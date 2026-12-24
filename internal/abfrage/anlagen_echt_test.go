package abfrage

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
)

// /muster/anlagen nennt für Anlagen, die am Ende des Zeitraums aus sind, den Beginn des laufenden Ausfalls, auch wenn er
// vor dem Zeitraum lag; ein Ausfall seit der ersten Meldung trägt seit_beginn. Läuft nur mit FS_TEST_CLICKHOUSE.
func TestAnlagenSeitEcht(t *testing.T) {
	adresse := os.Getenv("FS_TEST_CLICKHOUSE")
	if adresse == "" {
		t.Skip("FS_TEST_CLICKHOUSE nicht gesetzt")
	}
	ctx := context.Background()
	ce := einstellungen.Vorgaben().ClickHouse
	ce.Adresse, ce.Datenbank = adresse, "fahrtenschreiber_test_abfrage"
	ch, err := datenbank.Verbinde(ctx, ce, os.Getenv("FS_TEST_CLICKHOUSE_PASSWORT"))
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Schliesse()
	if err := ch.Loesche(ctx, "anlage_status", "anlage_id LIKE 'seit-%'"); err != nil {
		t.Fatal(err)
	}
	um := func(tag, h int) time.Time { return time.Date(2031, 5, tag, h, 0, 0, 0, time.UTC) }
	zeilen := [][]any{
		// seit-1: an, am 1. um 8 aus, um 9 wieder aus gemeldet, am 3. um 10 an, am 4. um 6 aus (läuft)
		{"fasta", "seit-1", um(1, 6), uint8(1), "ACTIVE", ""}, {"fasta", "seit-1", um(1, 8), uint8(1), "INACTIVE", ""},
		{"fasta", "seit-1", um(1, 9), uint8(1), "INACTIVE", ""}, {"fasta", "seit-1", um(3, 10), uint8(1), "ACTIVE", ""},
		{"fasta", "seit-1", um(4, 6), uint8(1), "INACTIVE", ""}, {"fasta", "seit-1", um(4, 7), uint8(1), "INACTIVE", ""},
		// seit-2: aus seit der ersten Meldung am 1. (vor dem Zeitraum)
		{"fasta", "seit-2", um(1, 5), uint8(1), "INACTIVE", ""}, {"fasta", "seit-2", um(4, 5), uint8(1), "INACTIVE", ""},
		// seit-3: am Ende an
		{"fasta", "seit-3", um(2, 5), uint8(1), "INACTIVE", ""}, {"fasta", "seit-3", um(4, 9), uint8(1), "ACTIVE", ""},
	}
	if err := ch.Schreibe(ctx, "anlage_status", zeilen); err != nil {
		t.Fatal(err)
	}
	e := einstellungen.Vorgaben().Editor
	v, _ := LadeVerzeichnis(e, vorgabeGattungen)
	d := NeuerDienst(v, ch, e)
	stamm := map[string]*Anlage{"seit-1": {ID: "seit-1"}, "seit-2": {ID: "seit-2"}, "seit-3": {ID: "seit-3"}}
	if err := d.anlagenVerlauf(ctx, stamm, um(4, 0), um(5, 0)); err != nil {
		t.Fatal(err)
	}
	if a := stamm["seit-1"]; a.Zuletzt != "aus" || a.Seit != "2031-05-04T06:00:00Z" || a.SeitBeginn {
		t.Errorf("seit-1: %+v", a)
	}
	if a := stamm["seit-2"]; a.Zuletzt != "aus" || a.Seit != "2031-05-01T05:00:00Z" || !a.SeitBeginn {
		t.Errorf("seit-2: %+v", a)
	}
	if a := stamm["seit-3"]; a.Zuletzt != "an" || a.Seit != "" {
		t.Errorf("seit-3: %+v", a)
	}
}
