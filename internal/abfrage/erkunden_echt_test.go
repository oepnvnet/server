package abfrage

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
)

// Läuft nur mit FS_TEST_CLICKHOUSE=host:port und FS_TEST_CLICKHOUSE_PASSWORT (Datenbank fahrtenschreiber_test_abfrage).
func TestErkundenEcht(t *testing.T) {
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
	// Tag 1 und 2; ICE 1 (Berlin Hbf, Hamburg Hbf) meist spät, RE1 (Berlin Hbf) pünktlich
	var zeilen [][]any
	tage := []time.Time{time.Date(2026, 10, 5, 0, 0, 0, 0, time.UTC), time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC)}
	for _, tag := range tage {
		if err := ch.LoescheAnkunftTag(ctx, tag); err != nil {
			t.Fatal(err)
		}
	}
	// zwei Runden des Faktenschreibers: erst die ICE, dann die RE (Wert von geschrieben)
	runden := []time.Time{time.Date(2026, 10, 7, 10, 0, 0, 0, time.UTC), time.Date(2026, 10, 7, 10, 10, 0, 0, time.UTC)}
	geschrieben := runden[0]
	fuege := func(tag time.Time, fahrt, linie string, rt uint16, station, name, land string, verspaetung int32, stunde uint8, quelle string) {
		soll := tag.Add(time.Duration(stunde) * time.Hour)
		lage := map[uint8]string{8: "start", 9: "ziel"}[stunde]
		kreis, gemeinde, ags := "Kreisfreie Stadt "+land, land, map[string]string{"Berlin": "11000000", "Hamburg": "02000000"}[land]
		ist := soll.Add(time.Duration(verspaetung) * time.Second)
		zeilen = append(zeilen, []any{tag, fahrt, uint16(stunde), soll, &ist, verspaetung, "gefahren", uint8(1), (*int32)(nil),
			stunde, uint16(stunde) * 60, uint8(tag.Weekday()), linie, "", "Ziel", "zug", rt, "DB", station, name, name, float32(52.5), float32(13.4),
			land, "erkunden_test", geschrieben, "test", quelle, lage, kreis, gemeinde, ags, map[bool]string{true: "Werktag, Schulferien", false: "Werktag, Schulzeit"}[land == "Hamburg"], "", map[bool]string{true: "Herbstferien"}[land == "Hamburg"],
			map[bool]string{true: "Moderate", false: "keine"}[land == "Hamburg"], map[bool]string{true: "STARKES GEWITTER"}[land == "Hamburg"]})
	}
	// je Tag und Runde schreiben und gleich einrechnen, wie der Faktenschreiber; Faktor 100: die zweite Runde bleibt als
	// Teilsumme neben der ersten stehen, die Leser der verdichteten Tabellen summieren beide
	runde := func(tag, r time.Time) {
		t.Helper()
		if err := ch.Schreibe(ctx, "ankunft", zeilen); err != nil {
			t.Fatal(err)
		}
		zeilen = nil
		if b, err := ch.VerdichteRunde(ctx, tag, r, false, false, 100); err != nil || len(b.NeuGebaut) > 0 {
			t.Fatalf("Runde %s am %s: %+v %v", r, tag, b, err)
		}
	}
	for _, tag := range tage {
		geschrieben = runden[0]
		for i := range 300 {
			fuege(tag, fmt.Sprint("ice", i), "ICE 1", 101, "S1", "Berlin Hbf", "Berlin", int32(600+i), 8, "delfi_original_rt")
			fuege(tag, fmt.Sprint("ice", i), "ICE 1", 101, "S2", "Hamburg Hbf", "Hamburg", int32(400+i), 9, "gtfsde_rt")
		}
		runde(tag, runden[0])
		geschrieben = runden[1]
		for i := range 300 {
			fuege(tag, fmt.Sprint("re", i), "RE1", 2, "S1", "Berlin Hbf", "Berlin", int32(i%120), 8, "vbb_rt")
		}
		runde(tag, runden[1])
	}
	if err := ch.GleicheAktuelleAb(ctx); err != nil { // Auswertungen lesen die aktuellen Tabellen
		t.Fatal(err)
	}
	e := einstellungen.Vorgaben().Editor
	e.Mindestfahrten, e.VerlaufStundenTage, e.ListeAnzahl, e.Zwischenspeicher, e.Verdichten = 10, 1, 5, 0, false
	v, err := LadeVerzeichnis(e, vorgabeGattungen)
	if err != nil {
		t.Fatal(err)
	}
	d := NeuerDienst(v, ch, e)
	d.jetzt = func() time.Time { return time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC) }
	nurTest := Filter{Dimension: "betreiber", Operator: "ist", Werte: []string{"DB"}}

	a, err := d.Erkunde(ctx, Erkundung{Kennzahl: "puenktlichkeit", Von: "2026-10-05", Bis: "2026-10-06", Verlauf: true,
		Kacheln: []string{"mittel", "halte"}, Filter: []Filter{nurTest, {Dimension: "linie", Operator: "ist", Werte: []string{"RE1 · DB"}}},
		Listen: []Liste{{Dimension: "linie"}, {Dimension: "gattung"}, {Dimension: "bahnhof", Reihenfolge: "meiste"}}})
	if err != nil {
		t.Fatal(err)
	}
	if a.Halte != 600 || a.Kacheln[0].Kennzahl != "puenktlichkeit" || a.Kacheln[0].Wert == nil || *a.Kacheln[0].Wert != 100 {
		t.Fatalf("Kacheln mit Filter RE1: %d Halte, %+v", a.Halte, a.Kacheln)
	}
	if a.VerlaufStufe != "tag" || len(a.Verlauf) != 2 {
		t.Fatalf("Verlauf über 2 Tage bei verlauf_stunden_tage = 1: %s %d", a.VerlaufStufe, len(a.Verlauf))
	}
	linien := a.Listen[0]
	if len(linien.Eintraege) != 2 || linien.Werte != 2 || linien.Eintraege[0].Wert != "ICE 1 · DB" {
		t.Fatalf("Liste der Linien ignoriert den eigenen Filter, schlechteste zuerst: %+v", linien)
	}
	if g := a.Listen[1]; len(g.Eintraege) != 1 || g.Eintraege[0].Wert != "RE" {
		t.Fatalf("Gattung mit Filter RE1: %+v", g)
	}
	if !strings.Contains(a.Kernsatz, "100 % der Halte höchstens 5 min verspätet") {
		t.Fatalf("Kernsatz: %s", a.Kernsatz)
	}

	// ohne Linienfilter, mit Suche und je Stunde
	a, err = d.Erkunde(ctx, Erkundung{Kennzahl: "mittel", Von: "2026-10-06", Bis: "2026-10-06", Verlauf: true, Filter: []Filter{nurTest},
		Listen: []Liste{{Dimension: "bahnhof", Suche: "hamb"}, {Dimension: "echtzeitquelle", Reihenfolge: "beste"}}})
	if err != nil {
		t.Fatal(err)
	}
	if a.VerlaufStufe != "stunde" || len(a.Verlauf) != 2 || a.Listen[0].Werte != 1 || a.Listen[0].Eintraege[0].Wert != "Hamburg Hbf" {
		t.Fatalf("Stunden und Suche: %s %+v %+v", a.VerlaufStufe, a.Verlauf, a.Listen[0])
	}
	if q := a.Listen[1].Eintraege; len(q) != 3 || q[0].Wert != "vbb_rt" {
		t.Fatalf("Echtzeitquellen, beste zuerst: %+v", q)
	}
	if !strings.Contains(a.Kernsatz, "Am schlechtesten: delfi_original_rt (12,5 min)") {
		t.Fatalf("Kernsatz nennt das Schlechteste: %s", a.Kernsatz)
	}

	b, err := d.Karte(ctx, Kartenfrage{Kennzahl: "puenktlichkeit", Von: "2026-10-05", Bis: "2026-10-06", Filter: []Filter{nurTest}})
	if err != nil || len(b) != 2 || b[0].Name != "Berlin Hbf" || b[0].Halte != 1200 {
		t.Fatalf("Karte: %+v %v", b, err)
	}

	var puffer bytes.Buffer
	if err := d.Pivot(ctx, Kartenfrage{Von: "2026-10-05", Bis: "2026-10-06", Filter: []Filter{nurTest}, Dimensionen: []string{"tag", "linie"}}, &puffer); err != nil {
		t.Fatal(err)
	}
	csvZeilen, _ := csv.NewReader(&puffer).ReadAll()
	if len(csvZeilen) != 5 || csvZeilen[0][0] != "Tag" || csvZeilen[0][len(csvZeilen[0])-3] != "Pünktlichkeit %" {
		t.Fatalf("Pivot: %v", csvZeilen)
	}
	d.e.PivotMaxZeilen = 3
	if err := d.Pivot(ctx, Kartenfrage{Von: "2026-10-05", Bis: "2026-10-06", Filter: []Filter{nurTest}, Dimensionen: []string{"tag", "linie"}}, &puffer); err == nil || !strings.Contains(err.Error(), "mehr als 3 Zeilen") {
		t.Fatalf("Grenze des Pivots: %v", err)
	}
	d.e.PivotDimensionen = []string{"tag", "linie"} // anderer Wert als die Vorgabe
	if err := d.Pivot(ctx, Kartenfrage{Dimensionen: []string{"uhrzeit"}}, &puffer); err == nil {
		t.Fatal("Dimension außerhalb von pivot_dimensionen soll abgelehnt werden")
	}
	d.e.PivotMaxZeilen, d.e.PivotDimensionen = e.PivotMaxZeilen, e.PivotDimensionen
	// neue Dimensionen aus vorhandenen Daten, Filter auf die Lage im Laufweg
	puffer.Reset()
	if err := d.Pivot(ctx, Kartenfrage{Von: "2026-10-05", Bis: "2026-10-06", Filter: []Filter{nurTest, {Dimension: "lage", Operator: "ist", Werte: []string{"Ziel"}}},
		Dimensionen: []string{"kalenderwoche", "lage", "verspaetungsklasse"}}, &puffer); err != nil {
		t.Fatal(err)
	}
	csvZeilen, _ = csv.NewReader(&puffer).ReadAll()
	// Hamburg Hbf (Ziel): Verspätung 400 bis 699 s, also 5–10 min und 10–15 min
	if len(csvZeilen) != 3 || csvZeilen[1][0] != "2026 KW 41" || csvZeilen[1][1] != "Ziel" {
		t.Fatalf("Pivot nach Kalenderwoche, Lage, Verspätungsklasse: %v", csvZeilen)
	}
	klassen := []string{csvZeilen[1][2], csvZeilen[2][2]}
	slices.Sort(klassen)
	if klassen[0] != "10–15 min" || klassen[1] != "5–10 min" {
		t.Fatalf("Verspätungsklassen: %v", klassen)
	}

	// verdichtete Tabellen (oben Runde für Runde eingerechnet): gleiche Antworten wie aus ankunft. Kein AbweichendeTage
	// hier: es löscht alle Bautabellen der Datenbank, auch die eines Tests aus internal/datenbank, der gleichzeitig läuft
	for _, er := range []Erkundung{
		{Kennzahl: "puenktlichkeit", ToleranzMin: 7, Von: "2026-10-05", Bis: "2026-10-06", Verlauf: true, Kacheln: []string{"mittel", "ausfall", "echtzeitanteil", "halte"},
			Filter: []Filter{nurTest}, Listen: []Liste{{Dimension: "linie"}, {Dimension: "gattung"}, {Dimension: "bundesland"}, {Dimension: "echtzeitquelle"}, {Dimension: "bahnhof"},
				{Dimension: "landkreis"}, {Dimension: "gemeinde"}}},
		{Kennzahl: "ausfall", Von: "2026-10-05", Bis: "2026-10-06", Filter: []Filter{nurTest, {Dimension: "landkreis", Operator: "ist", Werte: []string{"Kreisfreie Stadt Hamburg"}}},
			Listen: []Liste{{Dimension: "gemeinde"}, {Dimension: "linie"}, {Dimension: "tagesart"}, {Dimension: "ferien"}, {Dimension: "wetter"}, {Dimension: "wetter_ereignis"}}},
		{Kennzahl: "mittel", Von: "2026-10-06", Bis: "2026-10-06", Verlauf: true, Filter: []Filter{nurTest, {Dimension: "bahnhof", Operator: "ist", Werte: []string{"Berlin Hbf"}}},
			Listen: []Liste{{Dimension: "linie"}, {Dimension: "tageszeit"}}},
	} {
		d.e.Verdichten = false
		roh, err := d.Erkunde(ctx, er)
		if err != nil {
			t.Fatal(err)
		}
		d.e.Verdichten = true
		verdichtet, err := d.Erkunde(ctx, er)
		if err != nil {
			t.Fatal(err)
		}
		r, v := fmt.Sprintf("%v %v", roh.Halte, roh.Kernsatz), fmt.Sprintf("%v %v", verdichtet.Halte, verdichtet.Kernsatz)
		for i := range roh.Kacheln {
			r += fmt.Sprintf(" %s=%v", roh.Kacheln[i].Kennzahl, *roh.Kacheln[i].Wert)
			v += fmt.Sprintf(" %s=%v", verdichtet.Kacheln[i].Kennzahl, *verdichtet.Kacheln[i].Wert)
		}
		for _, l := range [][]ListeErgebnis{roh.Listen, verdichtet.Listen} {
			s := ""
			for _, x := range l {
				for _, y := range x.Eintraege {
					s += fmt.Sprintf(" %s:%s=%v/%d", x.Dimension, y.Wert, *y.Kennzahl, y.Halte)
				}
			}
			if &l[0] == &roh.Listen[0] {
				r += s
			} else {
				v += s
			}
		}
		for _, x := range roh.Verlauf {
			r += fmt.Sprintf(" %s=%v", x.Wert, *x.Kennzahl)
		}
		for _, x := range verdichtet.Verlauf {
			v += fmt.Sprintf(" %s=%v", x.Wert, *x.Kennzahl)
		}
		if r != v {
			t.Fatalf("ankunft und verdichtet weichen ab:\n%s\n%s", r, v)
		}
	}
	var rohCSV, verdichtetCSV bytes.Buffer
	pf := Kartenfrage{ToleranzMin: 7, Von: "2026-10-05", Bis: "2026-10-06", Filter: []Filter{nurTest}, Dimensionen: []string{"tag", "gattung", "bundesland", "landkreis", "tagesart", "ferien", "wetter", "wetter_ereignis"}}
	d.e.Verdichten = false
	if err := d.Pivot(ctx, pf, &rohCSV); err != nil {
		t.Fatal(err)
	}
	d.e.Verdichten = true
	if err := d.Pivot(ctx, pf, &verdichtetCSV); err != nil {
		t.Fatal(err)
	}
	sortiert := func(b bytes.Buffer) string {
		z := strings.Split(b.String(), "\n")
		slices.Sort(z)
		return strings.Join(z, "\n")
	}
	if sortiert(rohCSV) != sortiert(verdichtetCSV) {
		t.Fatalf("Pivot weicht ab:\n%s\n%s", rohCSV.String(), verdichtetCSV.String())
	}
	b2, err := d.Karte(ctx, Kartenfrage{Kennzahl: "puenktlichkeit", Von: "2026-10-05", Bis: "2026-10-06", Filter: []Filter{nurTest}})
	if err != nil || len(b2) != 2 || b2[0].Name != "Berlin Hbf" || b2[0].Halte != 1200 || *b2[0].Kennzahl != *b[0].Kennzahl {
		t.Fatalf("Karte verdichtet: %+v %v", b2, err)
	}

	// Lage eines Bahnhofs mit zwei Stationen: je Schlüssel einmal gezählt, auch wenn ein offener Tag für Station A
	// zwei Teilsummen hat (Runden) und für Station B eine. Mittel 51, nicht 50,67.
	lageTag := time.Date(2026, 10, 4, 0, 0, 0, 0, time.UTC)
	if err := ch.LoescheAnkunftTag(ctx, lageTag); err != nil {
		t.Fatal(err)
	}
	for i, r := range []struct {
		station, linie string
		lat            float32
		runde          time.Time
	}{{"A", "X", 50, runden[0]}, {"B", "Y", 52, runden[0]}, {"A", "X", 50, runden[1]}} {
		soll := lageTag.Add(8 * time.Hour)
		zeilen = append(zeilen, []any{lageTag, fmt.Sprint("lage", i), uint16(0), soll, &soll, int32(0), "gefahren", uint8(1), (*int32)(nil), uint8(8), uint16(480), uint8(7),
			r.linie, "", "Ziel", "zug", uint16(2), "DB", r.station, "Teststadt Hbf", "Teststadt Hbf", r.lat, float32(9), "Hessen", "erkunden_test", r.runde,
			"test", "rt", "start", "Kreis", "Teststadt", "06000000", "Werktag", "", "", "keine", ""})
		if i != 0 {
			runde(lageTag, r.runde)
		}
	}
	if err := ch.GleicheAktuelleAb(ctx); err != nil {
		t.Fatal(err)
	}
	if lat, _, err := d.bahnhofLage(ctx, "Teststadt Hbf", "2026-10-04", "2026-10-04"); err != nil || lat != 51 {
		t.Fatalf("Lage von Teststadt Hbf: %v %v, erwartet 51", lat, err)
	}
	if err := ch.LoescheAnkunftTag(ctx, lageTag); err != nil {
		t.Fatal(err)
	}
}
