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

var abfrageTestAbdeckung = datenbank.Benenne("test_abdeckung_entfernen")

// Die Meldungen je Stunde zählen Abrufe des Tages zu Fahrten vom Tag davor, vom selben und vom nächsten. Ältere Fahrten liest die
// Abfrage nicht, sonst ginge sie durch die ganze Geschichte. Läuft nur mit FS_TEST_CLICKHOUSE und FS_TEST_CLICKHOUSE_PASSWORT.
func TestAbdeckungStundenLiestNurNachbartageEcht(t *testing.T) {
	adresse := os.Getenv("FS_TEST_CLICKHOUSE")
	if adresse == "" {
		t.Skip("FS_TEST_CLICKHOUSE nicht gesetzt")
	}
	ctx := context.Background()
	ce := einstellungen.Vorgaben().ClickHouse
	ce.Adresse, ce.Datenbank = adresse, fmt.Sprintf("fahrtenschreiber_test_abdeckung_%d", time.Now().UnixNano())
	ch, err := datenbank.Verbinde(ctx, ce, os.Getenv("FS_TEST_CLICKHOUSE_PASSWORT"))
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Schliesse()
	defer ch.Zeilen(ctx, abfrageTestAbdeckung, "DROP DATABASE "+ce.Datenbank+" SYNC") // liefert keine Zeilen, der Fehler EOF zählt nicht
	tag := time.Date(2031, 6, 10, 0, 0, 0, 0, time.UTC)
	var zeilen [][]any
	for i, x := range []struct{ fahrtTag, abrufStunde int }{{-1, 1}, {0, 12}, {0, 12}, {1, 23}, {-30, 12}, {0, 30}} { // die letzte ruft erst am Tag darauf ab
		abruf := tag.Add(time.Duration(x.abrufStunde)*time.Hour - 2*time.Hour + time.Minute) // Sommerzeit: Ortszeit − 2 h
		zeilen = append(zeilen, []any{"rt", abruf, abruf, tag.AddDate(0, 0, x.fahrtTag), fmt.Sprint("t", i), "r", uint32(1), "s", (*time.Time)(nil), (*int32)(nil), (*time.Time)(nil), (*int32)(nil), uint8(0), uint8(0)})
	}
	if err := ch.Schreibe(ctx, "echtzeit_aenderung", zeilen); err != nil {
		t.Fatal(err)
	}
	e := einstellungen.Vorgaben().Editor
	v, _ := LadeVerzeichnis(e, vorgabeGattungen)
	z := &Zahlen{Tag: "2031-06-10"}
	if err := NeuerDienst(v, ch, e).zahlenQuellen(ctx, z); err != nil {
		t.Fatal(err)
	}
	soll := [24]uint64{1: 1, 12: 2, 23: 1}
	if len(z.Quellen) != 1 || z.Quellen[0].Stunden != soll {
		t.Fatalf("Meldungen je Stunde: %+v, erwartet %v", z.Quellen, soll)
	}
}
