package zusammenhang

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
)

// welt ist eine eigene Datenbank mit erfundenen Fakten, Wetter und Spielen, in der eine Prüfung den ganzen Weg von den
// Fakten bis zur Antwort geht. Läuft nur mit FS_TEST_CLICKHOUSE und FS_TEST_CLICKHOUSE_PASSWORT.
type welt struct {
	t      *testing.T
	ch     *datenbank.ClickHouse
	l      *Lauf
	uhr    time.Time // Zeit der nächsten Runde
	fakten [][]any
	laeufe [][]any
}

var berlin = func() *time.Location {
	z, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		panic(err)
	}
	return z
}()

func neueWelt(t *testing.T, fragenNamen ...string) *welt {
	t.Helper()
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
	t.Cleanup(func() { ch.Schliesse() })
	for _, tabelle := range []string{"ankunft", "ankunft_lauf", "umwelt_punkt", "umwelt_bezug", "umwelt_ereignis", "umwelt_quelle", "zusammenhang_tag", "zusammenhang_lauf", "zusammenhang_aussage"} {
		if err := ch.Loesche(ctx, tabelle, "1 = 1"); err != nil {
			t.Fatal(err)
		}
	}
	w := &welt{t: t, ch: ch, l: NeuerLauf(e, ch, slog.New(slog.NewTextHandler(io.Discard, nil))), uhr: time.Now().UTC().Truncate(time.Second)}
	w.l.jetzt = func() time.Time { return w.uhr }
	for q := range w.l.netze {
		w.l.netze[q] = 1
	}
	var f []frage
	for _, x := range w.l.fragen {
		for _, n := range fragenNamen {
			if x.name == n {
				f = append(f, x)
			}
		}
	}
	w.l.fragen = f
	return w
}

func (w *welt) schreibe(tabelle string, zeilen ...[]any) {
	w.t.Helper()
	if err := w.ch.Schreibe(context.Background(), tabelle, zeilen); err != nil {
		w.t.Fatal(err)
	}
}

var (
	erster  = time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC) // Montag, erster Tag eines Abschnitts von vier Wochen
	kassel  = [2]float32{51.3183, 9.4893}
	stadion = [2]float32{51.2370, 7.1370}
)

// halt fügt n Busse an einer Haltestelle hinzu, davon spaet zu spät; stunde in Ortszeit des Betriebstags.
func (w *welt) halt(tag time.Time, stunde int, ags, station string, ort [2]float32, n, spaet int) {
	tagesart := "Werktag, Schulzeit"
	switch tag.Weekday() {
	case time.Saturday:
		tagesart = "Samstag"
	case time.Sunday:
		tagesart = "Sonntag"
	}
	soll := time.Date(tag.Year(), tag.Month(), tag.Day(), stunde, 10, 0, 0, berlin).UTC()
	for i := range n {
		verspaetung := int32(300) // genau die Toleranz ist noch pünktlich
		if i < spaet {
			verspaetung = 301
		}
		w.fakten = append(w.fakten, []any{tag, fmt.Sprint(station, stunde, "-", i), uint16(0), soll, &soll, verspaetung, "gefahren", uint8(1), (*int32)(nil),
			uint8(stunde), uint16(stunde*60 + 10), uint8(tag.Weekday()), "1", "", "Ziel", "bus", uint16(3), "B", station, station, station, ort[0], ort[1],
			"Land", "test", w.uhr, "test", "rt", "", "Kreis", "Ort", ags, tagesart, "", "", "", ""})
	}
}

// schliesse schreibt die gesammelten Halte und schließt die Tage ab.
func (w *welt) schliesse(tage ...time.Time) {
	w.schreibe("ankunft", w.fakten...)
	w.fakten = nil
	for _, t := range tage {
		w.laeufe = append(w.laeufe, []any{t, "test", t, uint8(1), uint64(1), w.uhr})
	}
	w.schreibe("ankunft_lauf", w.laeufe...)
	w.laeufe = nil
}

// wetter schreibt für einen Tag (und die Nacht danach) an je einer Station Temperatur, Regen in mm je Stunde und Wind.
func (w *welt) wetter(tag time.Time, regen float32, abgerufen time.Time) {
	var z [][]any
	for i := range 6 * 32 {
		zeit := tag.Add(time.Duration(i) * 10 * time.Minute)
		if i >= 144 {
			regen = 0 // der nächste Tag schreibt sein eigenes Wetter
			break
		}
		z = append(z, []any{"dwd_zehn_tu", "temperatur_c", "1", zeit, uint32(600), float32(8), abgerufen},
			[]any{"dwd_zehn_rr", "niederschlag_mm", "2", zeit, uint32(600), regen / 6, abgerufen}, []any{"dwd_zehn_fx", "boe_ms", "3", zeit, uint32(600), float32(4), abgerufen})
	}
	w.schreibe("umwelt_punkt", z...)
}

func (w *welt) stationen() {
	w.schreibe("umwelt_bezug", []any{"dwd_zehn_tu", "06611000", "1", uint32(1), w.uhr}, []any{"dwd_zehn_rr", "06611000", "2", uint32(1), w.uhr}, []any{"dwd_zehn_fx", "06611000", "3", uint32(1), w.uhr})
}

func (w *welt) quellen() {
	q := func(name, nennung string) []any {
		return []any{name, name, "Lizenz", nennung, "https://example.org/", uint8(1), w.uhr}
	}
	w.schreibe("umwelt_quelle", q("dwd_zehn_tu", "Deutscher Wetterdienst"), q("dwd_zehn_rr", "Deutscher Wetterdienst"), q("dwd_zehn_fx", "Deutscher Wetterdienst"), q("openligadb", "OpenLigaDB (ODbL)"))
}

// partie ist ein Spiel im Teststadion, Anstoß in Ortszeit.
type partie struct {
	nr      int
	tag     time.Time
	stunde  int
	beendet bool
	ort     string // Vorgabe „Stadion am Zoo“ in Wuppertal
	lage    [2]float32
	liga    string
}

// spielplan schreibt einen vollständigen Abruf aller vier Wettbewerbe: die genannten Spiele und viele ohne Stadion im Mai.
func (w *welt) spielplan(abgerufen time.Time, spiele ...partie) { w.spiele(abgerufen, 400, spiele...) }

func (w *welt) spiele(abgerufen time.Time, fueller int, spiele ...partie) {
	var z [][]any
	fuege := func(kennung string, anstoss time.Time, lat, lon *float32, daten map[string]string) {
		daten["saison"] = "2026"
		z = append(z, []any{"openligadb", "spiel", kennung, "Heim – Gast", anstoss.UTC(), anstoss.UTC().Add(2 * time.Hour), lat, lon, uint32(0), "", (*float32)(nil), "", daten, abgerufen})
	}
	for _, liga := range []string{"bl1", "bl2", "bl3", "dfb"} {
		for i := range fueller {
			fuege(liga+strconv.Itoa(i), time.Date(2027, 5, 15, 15, 30, 0, 0, berlin), nil, nil, map[string]string{"liga": liga, "beendet": "false"})
		}
	}
	for _, s := range spiele {
		if s.ort == "" {
			s.ort, s.lage = "Stadion am Zoo", stadion
		}
		if s.liga == "" {
			s.liga = "bl3"
		}
		lat, lon := s.lage[0], s.lage[1]
		fuege("m"+strconv.Itoa(s.nr), time.Date(s.tag.Year(), s.tag.Month(), s.tag.Day(), s.stunde, 30, 0, 0, berlin), &lat, &lon,
			map[string]string{"liga": s.liga, "beendet": strconv.FormatBool(s.beendet), "stadion": s.ort})
	}
	w.schreibe("umwelt_ereignis", z...)
}

func (w *welt) runde() {
	w.t.Helper()
	w.uhr = w.uhr.Add(time.Minute)
	if err := w.l.Runde(context.Background()); err != nil {
		w.t.Fatal(err)
	}
}

func (w *welt) wert(sql string) string {
	w.t.Helper()
	text, err := w.ch.AlsText(context.Background(), abfrageStand, sql)
	if err != nil {
		w.t.Fatal(err)
	}
	return text[1][0]
}
