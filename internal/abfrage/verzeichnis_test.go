package abfrage

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/oepnvnet/server/internal/einstellungen"
)

func TestVerzeichnis(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.Tageszeiten = []string{"Tag|6-22", "Nacht|22-6"}
	v, err := LadeVerzeichnis(e, vorgabeGattungen)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := v.Kennzahl("puenktlichkeit"); !ok {
		t.Fatal("Kennzahl puenktlichkeit fehlt")
	}
	d, ok := v.Dimension("tageszeit")
	if !ok || !strings.Contains(d.Ausdruck, "'Nacht'") || !strings.Contains(d.Ausdruck, "(stunde >= 22 OR stunde < 6)") || len(d.Stufen) != 2 {
		t.Fatalf("Tageszeit aus Einstellungen: %+v", d)
	}
	if len(v.Vorlagen) != 6 || len(v.Kennzahlen) != 6 || len(v.Dimensionen) != 31 {
		t.Fatalf("Umfang: %d Vorlagen, %d Kennzahlen, %d Dimensionen", len(v.Vorlagen), len(v.Kennzahlen), len(v.Dimensionen))
	}
}

// Verbund und Betreiber kommen aus den Einstellungen: ein Kreis gehört zum ersten Verbund, der ihn nennt; Betreiber
// tragen ihren Anzeigenamen.
func TestGebiete(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.Verbuende = []string{"AB|Verbund A|Landkreis Eins;Landkreis Zwei", "CD|Verbund C|Landkreis Zwei", "EF|Verbund E|Landkreis Drei"} // andere Werte als die Vorgabe
	e.BetreiberNamen = []string{"Kreis X|Bus X"}
	v, err := LadeVerzeichnis(e, vorgabeGattungen)
	if err != nil {
		t.Fatal(err)
	}
	d, _ := v.Dimension("verbund")
	if strings.Join(d.Stufen, "|") != "Verbund A (AB)|Verbund E (EF)" || d.Ausdruck != "multiIf(landkreis IN ('Landkreis Eins', 'Landkreis Zwei'), 'Verbund A (AB)', landkreis IN ('Landkreis Drei'), 'Verbund E (EF)', '')" {
		t.Fatalf("Verbund: %v %s", d.Stufen, d.Ausdruck)
	}
	b, _ := v.Dimension("betreiber")
	if b.Ausdruck != "if(startsWith(toString(betreiber), 'unbekannt ('), 'unbekannt', transform(toString(betreiber), ['Kreis X'], ['Bus X'], toString(betreiber)))" {
		t.Fatalf("Betreiber: %s", b.Ausdruck)
	}
	e.Verbuende, e.BetreiberNamen = nil, nil
	v, _ = LadeVerzeichnis(e, vorgabeGattungen)
	if d, _ = v.Dimension("verbund"); d.Ausdruck != "''" || len(d.Stufen) != 0 {
		t.Fatalf("ohne Verbünde: %s", d.Ausdruck)
	}
	if b, _ = v.Dimension("betreiber"); b.Ausdruck != "if(startsWith(toString(betreiber), 'unbekannt ('), 'unbekannt', betreiber)" {
		t.Fatalf("ohne Namen: %s", b.Ausdruck)
	}
}

func TestKlassen(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.Verspaetungsklassen = []int{3, 10} // andere Werte als die Vorgabe
	e.Vorlaufklassen = []int{20}
	v, err := LadeVerzeichnis(e, vorgabeGattungen)
	if err != nil {
		t.Fatal(err)
	}
	d, _ := v.Dimension("verspaetungsklasse")
	if strings.Join(d.Stufen, "|") != "zu früh|bis 3 min|3–10 min|über 10 min|Ausfall|ohne Echtzeit" {
		t.Fatalf("Stufen: %v", d.Stufen)
	}
	for _, teil := range []string{"echtzeit = 0, 'ohne Echtzeit'", "verspaetung_s <= 180, 'bis 3 min'", "verspaetung_s <= 600, '3–10 min', 'über 10 min')"} {
		if !strings.Contains(d.Ausdruck, teil) {
			t.Fatalf("fehlt %q in %s", teil, d.Ausdruck)
		}
	}
	d, _ = v.Dimension("vorlaufklasse")
	if strings.Join(d.Stufen, "|") != "erst danach gemeldet|bis 20 min vorher|über 20 min vorher|keine Abweichung gemeldet|ohne Echtzeit" {
		t.Fatalf("Stufen: %v", d.Stufen)
	}
	if !strings.Contains(d.Ausdruck, "vorlauf_s IS NULL, 'keine Abweichung gemeldet'") || !strings.Contains(d.Ausdruck, "vorlauf_s <= 1200") {
		t.Fatalf("Ausdruck: %s", d.Ausdruck)
	}
}

// Eine Bedingung auf einen Zug oder eine Linie nennt auch die Spalte linie, nach der ankunft sortiert ist; bei „ohne
// Nummer“ und Ausschlüssen nicht, sie gelten für jede Linie.
func TestFilterGrenztLinieEin(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	v, _ := LadeVerzeichnis(e, vorgabeGattungen)
	for _, f := range []struct {
		dimension, operator, wert string
		linien                    []string
	}{
		{"zugnummer", "ist", "ICE 42 618", []string{"ICE", "ICE 42"}},
		{"linie", "ist", "RE4 · DB Regio NRW", []string{"RE4"}},
		{"zugnummer", "ist", "ohne Nummer", nil},
		{"zugnummer", "ist_nicht", "ICE 42 618", nil},
		{"bahnhof", "ist", "Köln Hbf", nil},
	} {
		wo, par, _, _, err := v.bedingungen(Frage{Von: "2026-10-06", Bis: "2026-10-07", Filter: []Filter{{f.dimension, f.operator, []string{f.wert}}}}, e, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		var linien []string
		for _, p := range par {
			if n := p.(driver.NamedValue); n.Name == "f0_linie" {
				linien = n.Value.([]string)
			}
		}
		if !slices.Equal(linien, f.linien) || strings.Contains(strings.Join(wo, " "), "linie IN (@f0_linie)") != (f.linien != nil) {
			t.Errorf("%s %s %q: %v, erwartet %v (%v)", f.dimension, f.operator, f.wert, linien, f.linien, wo)
		}
	}
}

// Ein Zug heißt in Vorschlägen und Listen auch so, wie er auf der Anzeige steht; der Wert bleibt der Schlüssel.
func TestZugAnzeige(t *testing.T) {
	v, err := LadeVerzeichnis(einstellungen.Vorgaben().Editor, vorgabeGattungen)
	if err != nil {
		t.Fatal(err)
	}
	for wert, soll := range map[string]string{"ICE 42 618": "ICE 618", "ICE 146": "", "RB6 5431": "", "16 90458": "", "ohne Nummer": ""} {
		if a := v.zugAnzeige(wert); a != soll {
			t.Errorf("%q: %q, erwartet %q", wert, a, soll)
		}
	}
}

func TestBaue(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	v, _ := LadeVerzeichnis(e, vorgabeGattungen)
	heute := time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)
	g, err := v.Baue(Frage{Kennzahl: "puenktlichkeit", ToleranzMin: 3, Dimensionen: []string{"stunde", "wochentag"},
		Filter: []Filter{{Dimension: "linie", Operator: "ist", Werte: []string{"RE4'; DROP TABLE ankunft; --"}}}, Von: "2026-10-06", Bis: "2026-10-07"}, e, heute)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(g.SQL, "DROP") || strings.Contains(g.SQL, "RE4") {
		t.Fatalf("Nutzerwert im SQL-Text: %s", g.SQL)
	}
	for _, teil := range []string{"FROM ankunft_aktuell", "tag BETWEEN @von AND @bis", "IN (@f0)", "toString(concat(leftPad(toString(stunde), 2, '0'), ' Uhr')) AS d0", "GROUP BY d0, d1 WITH TOTALS", "LIMIT @grenze", "@toleranz"} {
		if !strings.Contains(g.SQL, teil) {
			t.Fatalf("fehlt %q in %s", teil, g.SQL)
		}
	}
	if len(g.Parameter) != 5 {
		t.Fatalf("Parameter: %d", len(g.Parameter))
	}
	fehler := func(f Frage, teil string) {
		t.Helper()
		_, err := v.Baue(f, e, heute)
		var fe *Fehler
		if !errors.As(err, &fe) || !strings.Contains(fe.Text, teil) || fe.Art != "eingabe" {
			t.Fatalf("erwartet Fehler mit %q, bekam %v", teil, err)
		}
	}
	fehler(Frage{Kennzahl: "geheim"}, "Kennzahl")
	fehler(Frage{Kennzahl: "mittel", Dimensionen: []string{"tag", "stunde", "linie", "bahnhof", "gattung", "status"}}, "höchstens 5")
	e.MaxDimensionen = 6 // anderer Wert als die Vorgabe
	if _, err := v.Baue(Frage{Kennzahl: "mittel", Dimensionen: []string{"tag", "stunde", "linie", "bahnhof", "gattung", "status"}}, e, heute); err != nil {
		t.Fatalf("mit 6 Dimensionen erlaubt: %v", err)
	}
	fehler(Frage{Kennzahl: "mittel", Dimensionen: []string{"tag", "tag"}}, "zweimal")
	fehler(Frage{Kennzahl: "mittel", Dimensionen: []string{"passwort"}}, "Dimension")
	fehler(Frage{Kennzahl: "mittel", Filter: []Filter{{Dimension: "linie", Operator: "LIKE", Werte: []string{"x"}}}}, "Operator")
	fehler(Frage{Kennzahl: "mittel", Von: "2025-01-01", Bis: "2026-10-07"}, "Zeitraum")
	fehler(Frage{Kennzahl: "mittel", Von: "2026-10-07", Bis: "2026-10-01"}, "vor dem Anfangsdatum")
	e.MaxZeitraumTage = 1000 // anderer Wert als die Vorgabe
	if _, err := v.Baue(Frage{Kennzahl: "mittel", Von: "2025-01-01", Bis: "2026-10-07"}, e, heute); err != nil {
		t.Fatalf("mit 1000 Tagen erlaubt: %v", err)
	}
	// jede Vorlage baut
	for _, vl := range v.Vorlagen {
		if _, err := v.Baue(vl.Frage, e, heute); err != nil {
			t.Fatalf("Vorlage %s: %v", vl.Schluessel, err)
		}
	}
}
