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

// Ortssuche mit echten Namen: Anfang und gängige Kurzformen großer Orte vor kleinen, die nur gleich anfangen. Die Zahl
// der Halte steht für die Größe (Köln 400, Kölleda 6). Läuft nur mit FS_TEST_CLICKHOUSE und FS_TEST_CLICKHOUSE_PASSWORT.
func TestOrtssucheReihenfolgeEcht(t *testing.T) {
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
	tag := time.Date(2031, 4, 2, 0, 0, 0, 0, time.UTC) // ein Tag, den kein anderer Test nutzt
	if err := ch.LoescheAnkunftTag(ctx, tag); err != nil {
		t.Fatal(err)
	}
	orte := []struct {
		gemeinde  string
		halte     int
		bahnhoefe []string
	}{
		{"Köln", 400, []string{"Köln Hbf", "Köln Messe/Deutz", "Köln-Ehrenfeld"}},
		{"Köln", 300, []string{"Köln Heumarkt"}}, // mehr Halte als jeder Bahnhof der Stadt
		{"Kölleda", 6, []string{"Kölleda Bahnhof"}},
		{"Hamburg", 500, []string{"Hamburg Hbf", "Hamburg-Altona"}},
		{"Hameln", 20, []string{"Hameln Bahnhof"}},
		{"Hamm", 60, []string{"Hamm (Westf) Hbf"}},
		{"Berlin", 600, []string{"Berlin Hbf", "S+U Berlin Hauptbahnhof"}},
		{"Bernau bei Berlin", 15, []string{"Bernau (b Berlin) Bahnhof"}},
		{"Frankfurt am Main", 350, []string{"Frankfurt (Main) Hbf"}},
		{"Frankfurt (Oder)", 30, []string{"Frankfurt (Oder) Bahnhof"}},
		{"München", 450, []string{"München Hbf"}},
		{"Münster", 120, []string{"Münster (Westf) Hbf"}},
		{"Stuttgart", 300, []string{"Stuttgart Hbf"}},
		{"Stutensee", 8, []string{"Stutensee-Blankenloch"}},
		{"Titisee-Neustadt", 12, []string{"Titisee Bahnhof"}},
		{"Mühldorf a.Inn", 10, []string{"Mühldorf"}},
	}
	var zeilen [][]any
	soll := tag.Add(8 * time.Hour)
	for _, o := range orte {
		for i := range o.halte {
			b := o.bahnhoefe[i%len(o.bahnhoefe)]
			zeilen = append(zeilen, []any{tag, fmt.Sprint(o.bahnhoefe[0], i), uint16(0), soll, &soll, int32(0), "gefahren", uint8(1), (*int32)(nil),
				uint8(8), uint16(480), uint8(tag.Weekday()), "RE1", "", "Ziel", "zug", uint16(2), "DB", b, b, b, float32(50), float32(8),
				"Land", "test", soll, "test", "delfi_original_rt", "", "Kreis", o.gemeinde, "", "", "", "", "", ""})
		}
	}
	if err := ch.Schreibe(ctx, "ankunft", zeilen); err != nil {
		t.Fatal(err)
	}
	if err := ch.VerdichteAnkunft(ctx, tag); err != nil { // die Suche liest ankunft_bahnhof
		t.Fatal(err)
	}
	if err := ch.GleicheAktuelleAb(ctx); err != nil { // Auswertungen lesen die aktuellen Tabellen
		t.Fatal(err)
	}
	e := einstellungen.Vorgaben().Editor
	v, err := LadeVerzeichnis(e, vorgabeGattungen)
	if err != nil {
		t.Fatal(err)
	}
	d := NeuerDienst(v, ch, e)
	frage := Frage{Von: "2031-04-02", Bis: "2031-04-02"}
	for _, f := range []struct{ dimension, suche, erster string }{
		{"gemeinde", "Kölle", "Köln"}, // Kurzform, vorher Kölleda
		{"gemeinde", "Köl", "Köln"},
		{"gemeinde", "Kölleda", "Kölleda"},
		{"gemeinde", "Ham", "Hamburg"},
		{"gemeinde", "Hamm", "Hamm"},
		{"gemeinde", "Ber", "Berlin"},
		{"gemeinde", "Frankfurt", "Frankfurt am Main"},
		{"gemeinde", "FFM", "Frankfurt am Main"},
		{"gemeinde", "Mün", "München"},
		{"gemeinde", "Münster", "Münster"},
		{"gemeinde", "Stu", "Stuttgart"},
		{"bahnhof", "Kölle", "Köln Hbf"},
		{"bahnhof", "Köln", "Köln Hbf"},
		{"bahnhof", "Hamburg", "Hamburg Hbf"},
		{"bahnhof", "Berlin Hauptbahnhof", "Berlin Hbf"},
		{"bahnhof", "Stuttgart", "Stuttgart Hbf"},
		{"gemeinde", "koeln", "Köln"}, // ohne Umlaute getippt
		{"gemeinde", "MUENCHEN", "München"},
		{"bahnhof", "koeln hbf", "Köln Hbf"},
		{"bahnhof", "koeln h", "Köln Hbf"}, // der Hauptbahnhof vor dem belebteren Heumarkt
		{"bahnhof", "berlin haupt", "S+U Berlin Hauptbahnhof"},
		{"bahnhof", "Köln Heu", "Köln Heumarkt"},
	} {
		w, err := d.Werte(ctx, WerteFrage{Dimension: f.dimension, Suche: f.suche, Frage: frage})
		if err != nil {
			t.Fatalf("%s %q: %v", f.dimension, f.suche, err)
		}
		if len(w) == 0 || w[0].Wert != f.erster {
			var namen []string
			for _, x := range w {
				namen = append(namen, x.Wert)
			}
			t.Errorf("%s %q: %v, erwartet zuerst %q", f.dimension, f.suche, namen, f.erster)
		}
	}
	// Namen, unter denen es keinen Ort gibt: Vorschläge vom Vortag
	d.jetzt = func() time.Time { return tag.Add(36 * time.Hour) }
	for _, f := range []struct{ name, erster string }{
		{"Titisee", "Titisee-Neustadt"},
		{"Muehldorf (Oberbay)", "Mühldorf a.Inn"},
		{"Münchne", "München"},
		{"Frankfurt", "Frankfurt am Main"},
		{"Xyzzy", ""},
	} {
		o, err := d.AehnlicheOrte(ctx, f.name)
		if err != nil {
			t.Fatalf("ähnlich %q: %v", f.name, err)
		}
		if erster := append(o, AehnlicherOrt{})[0].Name; erster != f.erster || len(o) > e.AehnlichAnzahl {
			t.Errorf("ähnlich %q: %+v, erwartet zuerst %q", f.name, o, f.erster)
		}
	}
}
