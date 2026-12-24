package datenbank

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

var abfrageTestVerdichtung = Benenne("test_verdichtung")

// Läuft nur mit einem echten Server: FS_TEST_CLICKHOUSE=host:port, FS_TEST_CLICKHOUSE_PASSWORT.
// Die verdichteten Tabellen eines Tages, Runde für Runde eingerechnet, geben summiert dasselbe wie der Neuaufbau aus
// ankunft FINAL, ob zusammengefasst oder nicht; eine abgebrochene Runde mit doppelten Zeilen heilt die nächste.
func TestVerdichtungInRunden(t *testing.T) {
	adresse := os.Getenv("FS_TEST_CLICKHOUSE")
	if adresse == "" {
		t.Skip("FS_TEST_CLICKHOUSE nicht gesetzt")
	}
	ctx := context.Background()
	e := einstellungen.Vorgaben().ClickHouse
	e.Adresse, e.Datenbank = adresse, "fahrtenschreiber_test_datenbank"
	c, err := Verbinde(ctx, e, os.Getenv("FS_TEST_CLICKHOUSE_PASSWORT"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Schliesse()
	tag := time.Date(2030, 1, 7, 0, 0, 0, 0, time.UTC)
	if err := c.LoescheAnkunftTag(ctx, tag); err != nil {
		t.Fatal(err)
	}
	defer c.LoescheAnkunftTag(ctx, tag)

	schreibe := func(g time.Time, von, bis int) {
		t.Helper()
		var zeilen [][]any
		for i := von; i < bis; i++ {
			for pos := range 3 {
				st := (i + pos) % 5
				soll := tag.Add(time.Duration(6+i%12)*time.Hour + time.Duration(pos*7)*time.Minute)
				status, echtzeit := "gefahren", uint8(1)
				switch {
				case i%7 == 0:
					status = "ausgefallen"
				case i%11 == 0:
					status, echtzeit = "ohne_echtzeit", 0
				case i%5 == 1 && pos == 1:
					status = "ausgelassen"
				}
				verspaetung := int32((i*137+pos*61)%2400 - 90)
				ist := soll.Add(time.Duration(verspaetung) * time.Second)
				zeilen = append(zeilen, []any{tag, fmt.Sprint("f", i), uint16(pos), soll, &ist, verspaetung, status, echtzeit, (*int32)(nil),
					uint8(soll.Hour()), uint16(soll.Hour()*60 + soll.Minute()), uint8(1), fmt.Sprint("L", i%3), "", "Ziel", "bus", uint16(3), "B",
					fmt.Sprint("S", st), fmt.Sprint("Halt ", st), fmt.Sprint("Halt ", st), float32(50 + st), float32(8 + st), "Hessen",
					"test", g, "test", "rt", "unterwegs", "Kreis", "Gemeinde", "06000000", "Werktag", "", "", "keine", ""})
			}
		}
		if err := c.Schreibe(ctx, "ankunft", zeilen); err != nil {
			t.Fatal(err)
		}
	}
	// vergleiche: je Tabelle die zusammengelegten Zeilen gegen den Neuaufbau aus ankunft FINAL
	vergleiche := func(wann string) {
		t.Helper()
		d := "tag = '" + tagText(tag) + "'"
		for _, v := range Verdichtungen {
			werte := zaehlwerte
			if v.Vorwerte != "" {
				werte = v.Vorwerte + ", " + zaehlwerte
			}
			voll, err := c.AlsText(ctx, abfrageTestVerdichtung, "SELECT "+v.Schluessel+", "+werte+" FROM ankunft FINAL WHERE "+d+" GROUP BY "+v.Gruppen+" ORDER BY ALL")
			if err != nil {
				t.Fatal(err)
			}
			teile, err := c.AlsText(ctx, abfrageTestVerdichtung, "SELECT "+zusammenfassung(v.Tabelle, v.Gruppen)+" FROM "+v.Tabelle+" WHERE "+d+" GROUP BY "+v.Gruppen+" ORDER BY ALL")
			if err != nil {
				t.Fatal(err)
			}
			if len(voll) < 2 || fmt.Sprint(voll[1:]) != fmt.Sprint(teile[1:]) { // erste Zeile: Spaltennamen
				t.Fatalf("%s: %s weicht vom Neuaufbau ab:\n%v\n%v", wann, v.Tabelle, voll, teile)
			}
		}
	}
	zeilenJe := func() map[string]uint64 {
		t.Helper()
		s, err := c.verdichtungsstand(ctx, tag)
		if err != nil {
			t.Fatal(err)
		}
		return s.zeilen
	}
	alle := []string{"ankunft_tag", "ankunft_linie", "ankunft_bahnhof"}
	g := func(m int) time.Time { return time.Date(2030, 1, 7, 12, m, 0, 0, time.UTC) }

	// erste Runde: Stand nach dem Zusammenfassen unbekannt, alle Tabellen werden zusammengefasst
	schreibe(g(0), 0, 10)
	b, err := c.VerdichteRunde(ctx, tag, g(0), false, false, 100)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(b.Zusammengefasst, alle) || len(b.NeuGebaut) > 0 {
		t.Fatalf("erste Runde: %+v", b)
	}
	vergleiche("erste Runde")
	// zweite Runde mit Faktor 100: nur die neuen Zeilen kommen dazu, mehrere Zeilen je Schlüssel
	vorher := zeilenJe()
	schreibe(g(10), 10, 20)
	if b, err = c.VerdichteRunde(ctx, tag, g(10), false, false, 100); err != nil || len(b.Zusammengefasst)+len(b.NeuGebaut) > 0 || b.Doppelte {
		t.Fatalf("zweite Runde: %+v %v", b, err)
	}
	nachher := zeilenJe()
	if nachher["ankunft_tag"] != vorher["ankunft_tag"]+1 || nachher["ankunft_bahnhof"] <= vorher["ankunft_bahnhof"] {
		t.Fatalf("zweite Runde hängt nur Teilsummen an: vorher %v, nachher %v", vorher, nachher)
	}
	vergleiche("Teilsummen")
	// Faktor 1,1, aber unter der Mindestzahl von Zeilen: nichts wird zusammengefasst (sonst jede Runde ankunft_tag)
	schreibe(g(15), 50, 52)
	if b, err = c.VerdichteRunde(ctx, tag, g(15), false, false, 1.1); err != nil || len(b.Zusammengefasst)+len(b.NeuGebaut) > 0 {
		t.Fatalf("Runde unter der Mindestzahl: %+v %v", b, err)
	}
	// Faktor 1,1 ohne Mindestzahl: die gewachsenen Tabellen werden zusammengefasst
	mindestens := zusammenfassenMindestens
	zusammenfassenMindestens = 0
	defer func() { zusammenfassenMindestens = mindestens }()
	schreibe(g(20), 20, 30)
	if b, err = c.VerdichteRunde(ctx, tag, g(20), false, false, 1.1); err != nil || !slices.Contains(b.Zusammengefasst, "ankunft_tag") {
		t.Fatalf("dritte Runde mit Faktor 1,1: %+v %v", b, err)
	}
	vergleiche("Faktor 1,1")
	// abgebrochene Runde: Fahrten 30 bis 34 stehen in ankunft, ohne eingerechnet zu sein; die nächste Runde prüft den
	// Tag zuerst (der Neuaufbau zählt die Fahrten mit) und schreibt sie dann noch einmal. count() und die Summen
	// zählen sie doppelt und stimmen überein, bis ClickHouse die Zeilen zusammenlegt: nur die genaue Prüfung gegen
	// count() FINAL merkt es. (Merges angehalten, damit ClickHouse nicht vorher zusammenlegt.)
	if err := c.conn.Exec(ctx, abfrageTestVerdichtung, "SYSTEM STOP MERGES ankunft"); err != nil {
		t.Fatal(err)
	}
	defer c.conn.Exec(ctx, abfrageTestVerdichtung, "SYSTEM START MERGES ankunft")
	schreibe(g(30), 30, 35)
	if b, err = c.PruefeVerdichtung(ctx, tag, false, false, 100); err != nil || !slices.Equal(b.NeuGebaut, alle) {
		t.Fatalf("Prüfung zu Beginn der nächsten Runde: %+v %v", b, err)
	}
	schreibe(g(40), 30, 40)
	// genau merkt die doppelten Zeilen; zusammenlegen geht erst wieder mit laufenden Merges
	if _, err = c.VerdichteRunde(ctx, tag, g(40), false, true, 100); err == nil || !strings.Contains(err.Error(), "zusammenlegen") {
		t.Fatalf("genaue Prüfung mit angehaltenen Merges: Fehler beim Zusammenlegen erwartet, bekam %v", err)
	}
	if err := c.conn.Exec(ctx, abfrageTestVerdichtung, "SYSTEM START MERGES ankunft"); err != nil {
		t.Fatal(err)
	}
	if b, err = c.PruefeVerdichtung(ctx, tag, false, true, 100); err != nil || !slices.Equal(b.NeuGebaut, alle) {
		t.Fatalf("nach Abbruch, genau: %+v %v", b, err)
	}
	vergleiche("nach Abbruch")
	s, err := c.verdichtungsstand(ctx, tag)
	if err != nil || s.ankunft != 42*3 {
		t.Fatalf("ankunft nach dem Zusammenlegen: %d Zeilen, erwartet 126 (%v)", s.ankunft, err)
	}
	// Abbruch vor dem Einrechnen ohne Wiederholung: der Abgleich beim Start findet den Tag, die Prüfung heilt ihn
	schreibe(g(50), 40, 45)
	tage, err := c.AbweichendeTage(ctx)
	if err != nil || !slices.ContainsFunc(tage, tag.Equal) {
		t.Fatalf("AbweichendeTage ohne den Testtag: %v %v", tage, err)
	}
	if b, err = c.PruefeVerdichtung(ctx, tag, false, false, 100); err != nil || !slices.Equal(b.NeuGebaut, alle) || b.Doppelte {
		t.Fatalf("Prüfung nach Abbruch: %+v %v", b, err)
	}
	if tage, err = c.AbweichendeTage(ctx); err != nil || slices.ContainsFunc(tage, tag.Equal) {
		t.Fatalf("AbweichendeTage nach der Prüfung: %v %v", tage, err)
	}
	// Abschluss: eine Zeile je Schlüssel, genau wie der Neuaufbau
	schreibe(g(55), 45, 50)
	if _, err = c.VerdichteRunde(ctx, tag, g(55), false, false, 100); err != nil {
		t.Fatal(err)
	}
	if b, err = c.VerdichteRunde(ctx, tag, time.Time{}, true, false, 100); err != nil || !slices.Equal(b.Zusammengefasst, alle) {
		t.Fatalf("Abschluss: %+v %v", b, err)
	}
	vergleiche("Abschluss")
	for _, v := range Verdichtungen {
		n, err := c.AlsText(ctx, abfrageTestVerdichtung, "SELECT toString(count()), toString(assumeNotNull((SELECT count() FROM (SELECT DISTINCT "+v.Gruppen+" FROM ankunft WHERE tag = '"+tagText(tag)+"')))) FROM "+v.Tabelle+" WHERE tag = '"+tagText(tag)+"'")
		if err != nil || n[1][0] != n[1][1] {
			t.Fatalf("%s nach Abschluss: Zeilen und Schlüssel %v %v", v.Tabelle, n, err)
		}
	}
	// fakten-neu: der Tag verschwindet auch aus den verdichteten Tabellen
	if err := c.LoescheAnkunftTag(ctx, tag); err != nil {
		t.Fatal(err)
	}
	for tab, n := range zeilenJe() {
		if n != 0 {
			t.Fatalf("%s hat nach dem Löschen noch %d Zeilen", tab, n)
		}
	}
	if !strings.Contains(zusammenfassung("ankunft_bahnhof", VerdichtungsGruppen("ankunft_bahnhof")), "any(station_name)") {
		t.Fatal("Zusammenfassung von ankunft_bahnhof ohne any(station_name)")
	}
}
