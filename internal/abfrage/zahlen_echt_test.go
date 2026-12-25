package abfrage

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
)

var abfrageTestDrittel = datenbank.Benenne("test_drittel_leeren")

// Aus den verdichteten Tabellen kommen dieselben Zahlen wie aus ankunft, auch mit Fahrten, die noch vorläufig in den
// offenen Tabellen stehen. Läuft nur mit FS_TEST_CLICKHOUSE und FS_TEST_CLICKHOUSE_PASSWORT.
func TestZahlenVerdichtetWieRohEcht(t *testing.T) {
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
	tag := time.Date(2031, 7, 9, 0, 0, 0, 0, time.UTC)
	if err := ch.LoescheAnkunftTag(ctx, tag); err != nil {
		t.Fatal(err)
	}
	zufall := rand.New(rand.NewPCG(3, 4))
	fahrten := func(teil string, n int) (zeilen [][]any) {
		for f := range n {
			linie, typ := []string{"ICE 1", "RE 5", "Bus 7", "S1"}[f%4], []uint16{101, 106, 3, 109}[f%4]
			for pos := range 2 + zufall.IntN(9) {
				soll := tag.Add(time.Duration(8*60+pos*10) * time.Minute)
				v, status, echtzeit := int32(zufall.IntN(900)-60), "gefahren", uint8(1)
				switch zufall.IntN(12) {
				case 0:
					status = "ausgefallen"
				case 1:
					status, echtzeit, v = "ohne_echtzeit", 0, 0
				case 2:
					v = int32(zufall.IntN(40000))
				}
				ist := soll.Add(time.Duration(v) * time.Second)
				halt := fmt.Sprint("Halt ", pos)
				zeilen = append(zeilen, []any{tag, fmt.Sprint(teil, f), uint16(pos), soll, &ist, v, status, echtzeit, (*int32)(nil),
					uint8(10), uint16(600), uint8(2), linie, "", "Ziel", "zug", typ, "Test", halt, halt, halt, float32(50), float32(9),
					"Hessen", "test", tag.Add(30 * time.Hour), "test", []string{"delfi_original_rt", "vbb_rt"}[f%2], "", "", "", "", "", "", "", "", ""})
			}
		}
		return zeilen
	}
	if err := ch.Schreibe(ctx, "ankunft", fahrten("fertig", 60)); err != nil {
		t.Fatal(err)
	}
	if err := ch.VerdichteAnkunft(ctx, tag); err != nil {
		t.Fatal(err)
	}
	if err := ch.BeginneOffene(ctx, tag); err != nil {
		t.Fatal(err)
	}
	if err := ch.SchreibeOffene(ctx, tag, fahrten("unterwegs", 25)); err != nil {
		t.Fatal(err)
	}
	if err := ch.TauscheOffene(ctx, tag, true); err != nil {
		t.Fatal(err)
	}
	var texte []string
	for i, verdichten := range []bool{true, false, true} {
		if i == 2 { // nach einem Versionswechsel stehen die endgültigen Drittel schon da, die vorläufigen noch nicht
			ch.Zeilen(ctx, abfrageTestDrittel, "ALTER TABLE ankunft_drittel_offen DROP PARTITION '"+tag.Format(time.DateOnly)+"'") // liefert keine Zeilen, der Fehler EOF zählt nicht
			if z, err := ch.AlsText(ctx, abfrageTestDrittel, "SELECT count() FROM ankunft_drittel_offen WHERE tag = '"+tag.Format(time.DateOnly)+"'"); err != nil || z[1][0] != "0" {
				t.Fatal(z, err)
			}
		}
		e := einstellungen.Vorgaben().Editor
		e.Verdichten, e.ZahlenTage = verdichten, 1 // im Verlauf stünden sonst Tage anderer Tests, die nur in ankunft liegen
		v, _ := LadeVerzeichnis(e, vorgabeGattungen)
		z, err := NeuerDienst(v, ch, e).Zahlen(ctx, tag.Format(time.DateOnly))
		if err != nil {
			t.Fatal(err)
		}
		if len(z.Gattungen) < 4 || len(z.Drittel) != 3 || z.Groesste == nil || z.Bahnhoefe == 0 || z.Ausgelassen == 0 {
			t.Fatalf("verdichten=%v: unvollständig: %s", verdichten, zeige(z))
		}
		b, _ := json.Marshal(z)
		texte = append(texte, string(b))
	}
	if texte[2] != texte[1] {
		t.Errorf("mit halb gefüllten Dritteln:\n%s\nerwartet\n%s", texte[2], texte[1])
	}
	if texte[0] != texte[1] {
		t.Fatalf("verdichtet und roh weichen ab:\n%s\n%s", texte[0], texte[1])
	}
}
