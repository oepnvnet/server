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

var abfrageTestGleis = datenbank.Benenne("test_gleis_entfernen")

// Aus gleis_tag kommen dieselben Gleiswechsel wie aus den Angaben je Halt, bundesweit und am Bahnhof. Neue Zeilen bauen nur
// ihren Tag neu, und ein Tag, den gleis_tag nicht kennt, fehlt nicht in der Antwort. Läuft nur mit FS_TEST_CLICKHOUSE und
// FS_TEST_CLICKHOUSE_PASSWORT.
func TestGleiswechselAusTageswertenEcht(t *testing.T) {
	adresse := os.Getenv("FS_TEST_CLICKHOUSE")
	if adresse == "" {
		t.Skip("FS_TEST_CLICKHOUSE nicht gesetzt")
	}
	ctx := context.Background()
	ce := einstellungen.Vorgaben().ClickHouse
	ce.Adresse, ce.Datenbank = adresse, fmt.Sprintf("fahrtenschreiber_test_gleis_%d", time.Now().UnixNano())
	ch, err := datenbank.Verbinde(ctx, ce, os.Getenv("FS_TEST_CLICKHOUSE_PASSWORT"))
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Schliesse()
	defer ch.Zeilen(ctx, abfrageTestGleis, "DROP DATABASE "+ce.Datenbank+" SYNC") // liefert keine Zeilen, der Fehler EOF zählt nicht
	erster := time.Date(2031, 5, 5, 0, 0, 0, 0, time.UTC)
	zufall := rand.New(rand.NewPCG(7, 8))
	halte := func(tag time.Time, teil string, n int) (plan, aenderung [][]any) {
		for i := range n {
			eva, id, abruf := uint32(8000001+i%3), fmt.Sprintf("%s-%s-%d", tag.Format("0601021504"), teil, i), tag.Add(5*time.Hour)
			soll := tag.Add(time.Duration(zufall.IntN(24*60)) * time.Minute)
			ab := &soll
			if i%17 == 0 {
				ab = nil // IRIS nennt keine Zeit
			}
			gleis := fmt.Sprint(1 + i%4)
			if i%11 == 0 {
				gleis = "" // ohne Gleis zählt der Halt nicht
			}
			plan = append(plan, []any{tag, eva, id, abruf, "RE", fmt.Sprint(i), "Test", "", "", "RE5", (*time.Time)(nil), ab, "", gleis, "", ""})
			for k := range zufall.IntN(3) { // die jüngste Angabe gilt, eine leere nicht
				ist := []string{"", gleis, "9"}[zufall.IntN(3)]
				aenderung = append(aenderung, []any{tag, eva, id, abruf.Add(time.Duration(k+1) * time.Hour), "dp", (*time.Time)(nil), ist, "", (*time.Time)(nil), "", ""})
			}
		}
		return plan, aenderung
	}
	schreibe := func(tag time.Time, teil string, n int) {
		t.Helper()
		p, a := halte(tag, teil, n)
		for tab, z := range map[string][][]any{"iris_plan": p, "iris_aenderung": a} {
			if err := ch.Schreibe(ctx, tab, z); err != nil {
				t.Fatal(err)
			}
		}
	}
	var namen [][]any
	for i, n := range []string{"Adorf Hbf", "Bdorf Hbf", "Cdorf Hbf"} {
		eva := uint32(8000001 + i)
		z := make([]any, len(datenbank.Spalten["netex_bahnhof"]))
		for j, s := range datenbank.Spalten["netex_bahnhof"] {
			switch s {
			case "abgerufen":
				z[j] = erster
			case "vorhanden":
				z[j] = uint8(1)
			case "name":
				z[j] = n
			case "eva":
				z[j] = &eva
			case "lat", "lon":
				z[j] = (*float64)(nil)
			case "steige":
				z[j] = []string{}
			default:
				z[j] = fmt.Sprint(n, s)
			}
		}
		namen = append(namen, z)
	}
	if err := ch.Schreibe(ctx, "netex_bahnhof", namen); err != nil {
		t.Fatal(err)
	}
	// die Lage des Bahnhofs kommt aus den Ankünften
	soll := erster.Add(8 * time.Hour)
	if err := ch.Schreibe(ctx, "ankunft", [][]any{{erster, "f", uint16(1), soll, &soll, int32(0), "gefahren", uint8(1), (*int32)(nil), uint8(10), uint16(600), uint8(1), "RE5", "", "Ziel", "zug", uint16(2), "Test",
		"S", "Bdorf Hbf", "Bdorf Hbf", float32(50), float32(9), "Hessen", "test", soll, "test", "delfi_original_rt", "", "", "", "", "", "", "", "", ""}}); err != nil {
		t.Fatal(err)
	}
	if err := ch.VerdichteAnkunft(ctx, erster); err != nil {
		t.Fatal(err)
	}
	e := einstellungen.Vorgaben().Editor
	e.GleiswechselMinHalte = 1
	dienst := func() *Dienst {
		v, _ := LadeVerzeichnis(e, vorgabeGattungen)
		d := NeuerDienst(v, ch, e)
		d.jetzt = func() time.Time { return erster.AddDate(0, 0, 30) }
		return d
	}
	fragen := func(d *Dienst, bis int, bahnhof string) string {
		t.Helper()
		g, err := d.GleiswechselIm(ctx, Musterfrage{Von: "2031-05-05", Bis: erster.AddDate(0, 0, bis).Format(time.DateOnly), Bahnhof: bahnhof})
		if err != nil {
			t.Fatal(err)
		}
		if !g.Gefunden || g.Wechsel == 0 || bahnhof == "" && len(g.Bahnhoefe) != 3 {
			t.Fatalf("Testdaten geben nichts her: %+v", g)
		}
		b, _ := json.Marshal(g)
		return string(b)
	}
	frage := func(bis int, bahnhof string) string { t.Helper(); return fragen(dienst(), bis, bahnhof) } // neu: ohne Zwischenspeicher
	fuelleGleise := func() (tage []time.Time, err error) {
		_, err = ch.FuelleNach(ctx, e.Zeitzone, true, func(s datenbank.Nachschritt) error {
			if s.Tabelle == "gleis_tag" {
				tage = append(tage, s.Tag)
			}
			return nil
		})
		return tage, err
	}
	for i := range 3 {
		schreibe(erster.AddDate(0, 0, i), "a", 300)
	}
	roh, rohOrt := frage(2, ""), frage(2, "Bdorf Hbf")
	tage, err := fuelleGleise()
	if err != nil || len(tage) != 3 || !tage[0].Equal(erster.AddDate(0, 0, 2)) {
		t.Fatalf("erster Lauf: %v %v", tage, err)
	}
	if s := frage(2, ""); s != roh {
		t.Errorf("bundesweit:\nroh      %s\nverdichtet %s", roh, s)
	}
	if s := frage(2, "Bdorf Hbf"); s != rohOrt {
		t.Errorf("am Bahnhof:\nroh      %s\nverdichtet %s", rohOrt, s)
	}
	if tage, err = fuelleGleise(); err != nil || len(tage) != 0 {
		t.Fatalf("ohne neue Zeilen: %v %v", tage, err)
	}
	// ein Tag kommt dazu und einer bekommt neue Zeilen; die Antwort kennt den neuen Tag schon vorher
	schreibe(erster.AddDate(0, 0, 3), "a", 300)
	roh = frage(3, "")
	schreibe(erster, "b", 50)
	if tage, err = fuelleGleise(); err != nil || len(tage) != 2 || !tage[1].Equal(erster) {
		t.Fatalf("zweiter Lauf: %v %v", tage, err)
	}
	if s := frage(3, ""); s == roh {
		t.Error("die neuen Zeilen des ersten Tags fehlen")
	}
	// Derselbe Dienst merkt sich seine Antwort, bis sich ein Tag des Zeitraums neu füllt
	d := dienst()
	for _, ort := range []string{"", "Bdorf Hbf"} {
		vorher := fragen(d, 3, ort)
		schreibe(erster, "nach "+ort, 60)
		if s := fragen(d, 3, ort); s != vorher {
			t.Errorf("%q: vor dem Füllen gilt die gemerkte Antwort", ort)
		}
		if _, err := fuelleGleise(); err != nil {
			t.Fatal(err)
		}
		if s, neu := fragen(d, 3, ort), frage(3, ort); s != neu || s == vorher {
			t.Errorf("%q nach dem Füllen:\ngemerkt %s\nneu     %s", ort, s, neu)
		}
	}
}
