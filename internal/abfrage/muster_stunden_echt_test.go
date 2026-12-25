package abfrage

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
)

// Gleiswechsel, Ursachen und Entstehung mit stunden (#48): nur Halte, Meldungen und Ankünfte ab dem Beginn der Stunde
// stunden-1 vor der laufenden (Ortszeit) zählen. Jetzt ist 10:30 Ortszeit, stunden = 3: ab 8 Uhr.
// Läuft nur mit FS_TEST_CLICKHOUSE=host:port und FS_TEST_CLICKHOUSE_PASSWORT (Datenbank fahrtenschreiber_test_abfrage).
func TestMusterLetzteStundenEcht(t *testing.T) {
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
	e := einstellungen.Vorgaben().Editor
	zone := mustZone(e.Zeitzone)
	tag := time.Date(2031, 3, 11, 0, 0, 0, 0, time.UTC) // ein Tag, den kein anderer Test nutzt
	um := func(h, m int) time.Time { return time.Date(2031, 3, 11, h, m, 0, 0, zone).UTC() }
	const eva = uint32(9_990_001)
	for _, l := range [][2]string{{"iris_plan", "eva = ?"}, {"iris_aenderung", "eva = ?"}, {"iris_meldung", "eva = ?"}} {
		if err := ch.Loesche(ctx, l[0], l[1], eva); err != nil {
			t.Fatal(err)
		}
	}
	if err := ch.LoescheAnkunftTag(ctx, tag); err != nil {
		t.Fatal(err)
	}

	// Gleise: 7:30 gewechselt (vor dem Fenster), 9:15 wie geplant, 10:40 gewechselt
	var plan, aenderung [][]any
	for _, h := range []struct {
		id         string
		soll       time.Time
		gleis, ist string
	}{{"a", um(7, 30), "1", "2"}, {"b", um(9, 15), "3", ""}, {"c", um(10, 40), "4", "5"}} {
		soll := h.soll
		plan = append(plan, []any{tag, eva, h.id, um(6, 0), "ICE", "1", "DB", "p", "F", "", (*time.Time)(nil), &soll, "", h.gleis, "", ""})
		if h.ist != "" {
			aenderung = append(aenderung, []any{tag, eva, h.id, um(6, 30), "ab", (*time.Time)(nil), h.ist, "", (*time.Time)(nil), "", ""})
		}
	}
	// Ursachen: Code 43 um 7:30 gemeldet (vor dem Fenster), Code 80 um 9:30
	code43, code80 := uint16(43), uint16(80)
	meldung := [][]any{
		{"stunden-m1", eva, "a", um(7, 30), "d", &code43, "", "", (*time.Time)(nil), (*time.Time)(nil), (*time.Time)(nil), uint8(0)},
		{"stunden-m2", eva, "b", um(9, 30), "d", &code80, "", "", (*time.Time)(nil), (*time.Time)(nil), (*time.Time)(nil), uint8(0)},
	}
	// Entstehung: X 7:00 pünktlich, Y 7:30 +10 min (vor dem Fenster), Z 9:30 +25 min (15 min dazu im Fenster)
	var ankunft [][]any
	for pos, h := range []struct {
		name string
		soll time.Time
		v    int32
	}{{"Xdorf", um(7, 0), 0}, {"Ystadt", um(7, 30), 600}, {"Zburg", um(9, 30), 1500}} {
		ist := h.soll.Add(time.Duration(h.v) * time.Second)
		lokal := h.soll.In(zone)
		ankunft = append(ankunft, []any{tag, "stunden-f1", uint16(pos), h.soll, &ist, h.v, "gefahren", uint8(1), (*int32)(nil),
			uint8(lokal.Hour()), uint16(lokal.Hour()*60 + lokal.Minute()), uint8(lokal.Weekday()), "RE9", "", "Zburg", "zug", uint16(2), "DB",
			h.name, h.name, h.name, float32(51), float32(9), "Hessen", "test", um(12, 0), "test", "delfi_original_rt", "", "", h.name, "", "", "", "", "", ""})
	}
	for _, s := range []struct {
		tabelle string
		zeilen  [][]any
	}{{"iris_plan", plan}, {"iris_aenderung", aenderung}, {"iris_meldung", meldung}, {"ankunft", ankunft}} {
		if err := ch.Schreibe(ctx, s.tabelle, s.zeilen); err != nil {
			t.Fatalf("%s: %v", s.tabelle, err)
		}
	}

	e.Zwischenspeicher = 0
	v, err := LadeVerzeichnis(e, vorgabeGattungen)
	if err != nil {
		t.Fatal(err)
	}
	if err := ch.GleicheAktuelleAb(ctx); err != nil { // Auswertungen lesen die aktuellen Tabellen
		t.Fatal(err)
	}
	d := NeuerDienst(v, ch, e)
	d.jetzt = func() time.Time { return time.Date(2031, 3, 11, 10, 30, 0, 0, zone) }
	ganz, fenster := Musterfrage{Von: "2031-03-11"}, Musterfrage{Stunden: 3}

	g, err := d.GleiswechselIm(ctx, ganz)
	if err != nil || g.Halte != 3 || g.Wechsel != 2 || len(g.Stunden) != 3 || g.Stunden[0].Tag != "" {
		t.Fatalf("Gleiswechsel des Tages: %+v %v", g, err)
	}
	g, err = d.GleiswechselIm(ctx, fenster)
	if err != nil || g.Halte != 2 || g.Wechsel != 1 || len(g.Stunden) != 2 ||
		g.Stunden[0] != (GleisStunde{Tag: "2031-03-11", Stunde: 9, Halte: 1}) || g.Stunden[1].Stunde != 10 || g.Stunden[1].Wechsel != 1 {
		t.Fatalf("Gleiswechsel der letzten 3 Stunden: %+v %v", g, err)
	}

	u, err := d.Ursachen(ctx, ganz)
	if err != nil || u.Nennung != 2 {
		t.Fatalf("Ursachen des Tages: %+v %v", u, err)
	}
	u, err = d.Ursachen(ctx, fenster)
	if err != nil || u.Nennung != 1 || u.Stunden != 3 || len(u.Gruppen) != 1 || u.Gruppen[0].Codes[0].Nr != 80 {
		t.Fatalf("Ursachen der letzten 3 Stunden: %+v %v", u, err)
	}

	f := Musterfrage{Von: "2031-03-11", Linie: "RE9 · DB"}
	a, err := d.Entstehung(ctx, f)
	if err != nil || len(a) != 2 {
		t.Fatalf("Entstehung des Tages: %+v %v", a, err)
	}
	f.Von, f.Stunden = "", 3
	a, err = d.Entstehung(ctx, f)
	if err != nil || len(a) != 1 || a[0].Von != "Ystadt" || a[0].Nach != "Zburg" || a[0].Minuten != 15 {
		t.Fatalf("Entstehung der letzten 3 Stunden: %+v %v", a, err)
	}

	if _, err := d.PufferAm(ctx, Musterfrage{Stunden: 3, Bahnhof: "Zburg"}); err == nil {
		t.Fatal("Puffer nimmt stunden an, obwohl er sie nicht kennt")
	}
}
