package zusammenhang

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
)

// Von den Fakten bis zur Antwort, mit bekannter Wirkung: In Kassel regnet es jeden dritten Tag, dann sind 30 statt 10 % der
// Busse zu spät. In Wuppertal ist jeden fünften Tag ein Heimspiel, in der Stunde davor sind 40 statt 20 % zu spät. Läuft nur mit
// FS_TEST_CLICKHOUSE und FS_TEST_CLICKHOUSE_PASSWORT.
func TestZusammenhaengeEcht(t *testing.T) {
	adresse := os.Getenv("FS_TEST_CLICKHOUSE")
	if adresse == "" {
		t.Skip("FS_TEST_CLICKHOUSE nicht gesetzt")
	}
	ctx := context.Background()
	e := einstellungen.Vorgaben()
	e.ClickHouse.Adresse, e.ClickHouse.Datenbank = adresse, "fahrtenschreiber_test_zusammenhang"
	ch, err := datenbank.Verbinde(ctx, e.ClickHouse, os.Getenv("FS_TEST_CLICKHOUSE_PASSWORT"))
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Schliesse()
	schreibe := func(tabelle string, zeilen [][]any) {
		t.Helper()
		if err := ch.Schreibe(ctx, tabelle, zeilen); err != nil {
			t.Fatal(err)
		}
	}
	for _, tabelle := range []string{"ankunft", "ankunft_lauf", "umwelt_punkt", "umwelt_bezug", "umwelt_ereignis", "umwelt_quelle", "zusammenhang_tag", "zusammenhang_lauf", "zusammenhang_aussage"} {
		if err := ch.Loesche(ctx, tabelle, "1 = 1"); err != nil {
			t.Fatal(err)
		}
	}

	const tage = 60
	erster := time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC)
	jetzt := time.Now().UTC().Truncate(time.Second)
	berlin, _ := time.LoadLocation("Europe/Berlin")
	var fakten, laeufe, wetter, spiele [][]any
	for i := range tage {
		tag := erster.AddDate(0, 0, i)
		regnet, spielt := i%3 == 0, i%5 == 0
		tagesart := "Werktag, Schulzeit"
		switch tag.Weekday() {
		case time.Saturday:
			tagesart = "Samstag"
		case time.Sunday:
			tagesart = "Sonntag"
		}
		for n := range 100 { // 25 Haltestellen je Stadt, vier Busse je Haltestelle
			for _, stadt := range []struct {
				ags      string
				lat, lon float32
				spaet    bool
			}{
				{"06611000", 51.3183, 9.4893, n%10 < 1 || regnet && n%10 < 3},
				{"05124000", 51.2360, 7.1360, n%10 < 2 || spielt && n%10 < 4},
			} {
				soll := time.Date(tag.Year(), tag.Month(), tag.Day(), 16, 10, 0, 0, berlin).UTC()
				verspaetung := int32(300) // genau die Toleranz ist noch pünktlich
				if stadt.spaet {
					verspaetung = 301
				}
				station := fmt.Sprint(stadt.ags, n%25)
				fakten = append(fakten, []any{tag, fmt.Sprint(stadt.ags, n), uint16(0), soll, &soll, verspaetung, "gefahren", uint8(1), (*int32)(nil),
					uint8(16), uint16(970), uint8(tag.Weekday()), "1", "", "Ziel", "bus", uint16(3), "B", station, station, station, stadt.lat, stadt.lon,
					"Land", "test", jetzt, "test", "rt", "", "Kreis", "Ort", stadt.ags, tagesart, "", "", "", ""})
			}
		}
		laeufe = append(laeufe, []any{tag, "test", tag, uint8(1), uint64(200), jetzt})
		if spielt {
			anstoss := time.Date(tag.Year(), tag.Month(), tag.Day(), 17, 30, 0, 0, berlin).UTC()
			lat, lon := float32(51.2370), float32(7.1370)
			spiele = append(spiele, []any{"openligadb", "spiel", fmt.Sprint(i), "Heim – Gast", anstoss, anstoss.Add(2 * time.Hour), &lat, &lon, uint32(0), "", (*float32)(nil), "",
				map[string]string{"stadion": "Stadion am Zoo"}, jetzt})
		}
	}
	for i := range tage + 1 { // ohne den Tag nach dem letzten gälte der letzte als unvollständig
		for h := range 24 {
			for zehner := range 6 {
				zeit := erster.AddDate(0, 0, i).Add(time.Duration(h)*time.Hour + time.Duration(zehner)*10*time.Minute)
				regen := float32(0)
				if i%3 == 0 {
					regen = 0.25 // 1,5 mm je Stunde
				}
				wetter = append(wetter, []any{"dwd_zehn_tu", "temperatur_c", "1", zeit, uint32(600), float32(8), jetzt},
					[]any{"dwd_zehn_rr", "niederschlag_mm", "2", zeit, uint32(600), regen, jetzt}, []any{"dwd_zehn_fx", "boe_ms", "3", zeit, uint32(600), float32(4), jetzt})
			}
		}
	}
	schreibe("ankunft", fakten)
	schreibe("ankunft_lauf", laeufe)
	schreibe("umwelt_punkt", wetter)
	schreibe("umwelt_punkt", wetter[:3000]) // Nachtrag und laufender Abruf überlappen
	schreibe("umwelt_ereignis", spiele)
	schreibe("umwelt_bezug", [][]any{{"dwd_zehn_tu", "06611000", "1", uint32(1), jetzt}, {"dwd_zehn_rr", "06611000", "2", uint32(1), jetzt}, {"dwd_zehn_fx", "06611000", "3", uint32(1), jetzt}})
	quelle := func(name, nennung string, oeffentlich uint8) []any {
		return []any{name, name, "Lizenz", nennung, "https://example.org/", oeffentlich, jetzt}
	}
	schreibe("umwelt_quelle", [][]any{quelle("dwd_zehn_tu", "Deutscher Wetterdienst", 1), quelle("dwd_zehn_rr", "Deutscher Wetterdienst", 1),
		quelle("dwd_zehn_fx", "Deutscher Wetterdienst", 1), quelle("openligadb", "OpenLigaDB (ODbL)", 1)})

	l := NeuerLauf(e, ch, slog.New(slog.NewTextHandler(io.Discard, nil)))
	uhr := jetzt
	l.jetzt = func() time.Time { return uhr }
	for q := range l.netze {
		l.netze[q] = 1
	}
	// alle Tage nur für Regen und Spiel; von den übrigen Fragen einer, damit ihre Abfragen einmal laufen
	var alle []frage
	for _, f := range l.fragen {
		if f.name == "regen" || f.name == "spiel" {
			alle = append(alle, f)
		} else if err := l.rechneTag(ctx, f, erster, jetzt, false); err != nil {
			t.Fatal(err)
		}
	}
	l.fragen = alle
	rechne := func() map[string]Aussage {
		t.Helper()
		if err := l.Runde(ctx); err != nil {
			t.Fatal(err)
		}
		a, err := Neueste(ctx, ch)
		if err != nil || a == nil {
			t.Fatal(a, err)
		}
		if a.Von != "2026-10-06" || a.Bis != "2026-12-04" || a.ToleranzMin != 5 {
			t.Fatalf("Zeitraum: %+v", a)
		}
		m := map[string]Aussage{}
		for _, x := range a.Aussagen {
			m[x.Frage+"/"+x.Art] = x
		}
		return m
	}
	m := rechne()
	if len(m) != 2 {
		t.Fatalf("%d Aussagen, erwartet Regen und Spiel: %+v", len(m), m)
	}
	regen, spiel := m["regen/bus"], m["spiel/bus"]
	// 40 trockene Tage, davon fünf ohne einen Regentag gleicher Art im selben Abschnitt
	if regen.Mit != 30 || regen.Ohne != 10 || regen.Unterschied != 20 || regen.Tage != 20 || regen.Vergleichstage != 35 || len(regen.Haelften) != 2 || len(regen.Quellen) != 1 {
		t.Fatalf("Regen: %+v", regen)
	}
	if s := regen.Teile["staerke"]; len(s) != 1 || s[0].Wert != 3 || s[0].Mit != 30 {
		t.Fatalf("Stärke: %+v", s)
	}
	if spiel.Mit != 40 || spiel.Ohne != 20 || spiel.Tage != 11 || spiel.Quellen[0].Name != "OpenLigaDB (ODbL)" {
		t.Fatalf("Spiel: %+v", spiel)
	}
	if s := spiel.Teile["stunde"]; len(s) != 1 || s[0].Wert != -1 || math.Abs(s[0].Unterschied-20) > 0.01 {
		t.Fatalf("Stunde vor dem Anstoß: %+v", s)
	}
	if s := spiel.Teile["entfernung"]; len(s) != 1 || s[0].Wert != 0 {
		t.Fatalf("Entfernung: %+v", s)
	}

	// neu geschriebene Fakten eines Tages: Er rechnet neu, ohne doppelt zu zählen
	schreibe("ankunft_lauf", [][]any{{erster, "test", erster, uint8(1), uint64(200), jetzt.Add(time.Minute)}})
	schreibe("umwelt_quelle", [][]any{{"openligadb", "openligadb", "Lizenz", "OpenLigaDB (ODbL)", "", uint8(0), jetzt.Add(time.Minute)}})
	uhr = jetzt.Add(2 * time.Minute)
	m = rechne()
	if m["regen/bus"].Mit != 30 || m["regen/bus"].Tage != 20 {
		t.Fatalf("nach dem Neuschreiben: %+v", m["regen/bus"])
	}
	if _, da := m["spiel/bus"]; da {
		t.Fatal("Aussage aus einer nicht öffentlichen Quelle ausgeliefert")
	}
	text, err := ch.AlsText(ctx, abfrageStand, "SELECT count() FROM zusammenhang_tag WHERE frage = 'regen' AND tag = '2026-10-06'")
	if err != nil || text[1][0] != "1" {
		t.Fatalf("Zeilen des neu gerechneten Tages: %v %v", text, err)
	}
}
