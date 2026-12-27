package verarbeitung

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/rohspeicher"
)

var abfrageNeustart = datenbank.Benenne("test_neustart")

// abbruchZiel bricht beim Schreiben Nummer bei ab: davor wie ein Neustart (stop), danach wie eine Antwort, die nicht ankam.
type abbruchZiel struct {
	*datenbank.ClickHouse
	n, bei int
	danach bool
	stop   context.CancelFunc // nil: nur dieses eine Schreiben scheitert
	kam    bool
}

var errStromWeg = errors.New("Strom weg")

func (a *abbruchZiel) breche(schreibe func() error) error {
	if a.n++; a.n != a.bei {
		return schreibe()
	}
	a.kam = true
	if a.danach {
		if err := schreibe(); err != nil {
			return err
		}
	}
	if a.stop != nil {
		a.stop()
	}
	return errStromWeg
}

func (a *abbruchZiel) Schreibe(ctx context.Context, tabelle string, zeilen [][]any) error {
	return a.breche(func() error { return a.ClickHouse.Schreibe(ctx, tabelle, zeilen) })
}

func (a *abbruchZiel) SetzeStand(ctx context.Context, quelle string, tag time.Time, nr uint64, letzte time.Time) error {
	return a.breche(func() error { return a.ClickHouse.SetzeStand(ctx, quelle, tag, nr, letzte) })
}

// Endet der Verarbeiter an irgendeiner Stelle eines Bündels, stehen nach dem Neustart dieselben Zeilen da wie ohne ihn, keine doppelt
// (#212). Dasselbe gilt, wenn ein Schreiben ankam, aber einen Fehler meldete. Läuft nur mit FS_TEST_CLICKHOUSE.
func TestNeustartMittenImBuendelEcht(t *testing.T) {
	adresse := os.Getenv("FS_TEST_CLICKHOUSE")
	if adresse == "" {
		t.Skip("FS_TEST_CLICKHOUSE nicht gesetzt")
	}
	t0 := time.Date(2026, 10, 6, 5, 0, 0, 0, time.UTC)
	for _, x := range []struct {
		name     string
		quelle   string
		buendel  int
		tabellen []string
		schreibe func(*rohspeicher.Schreiber)
	}{
		{"IRIS", "iris", 200, []string{"iris_aenderung"}, func(s *rohspeicher.Schreiber) {
			for i := range 3 { // eine andere Zugnummer je Runde: jedes Mal neue Zeilen in iris_plan und iris_aenderung
				um := t0.Add(time.Duration(i) * 24 * time.Minute)
				for j, strom := range []string{"plan/8000128/261006/05", "fchg/8000128"} {
					inhalt := lese(t, []string{"iris_plan.xml", "iris_fchg.xml"}[j])
					s.Schreibe(rohspeicher.Datensatz{Zeit: um.Add(time.Duration(j) * time.Second), Strom: fmt.Sprintf("%s%d", strom[:5], i) + strom[6:], Art: rohspeicher.ArtAntwort, Inhalt: inhalt})
				}
			}
		}},
		{"GTFS-RT", "vbb_rt", 12, []string{"echtzeit_aenderung", "echtzeit_fahrt_aenderung"}, func(s *rohspeicher.Schreiber) {
			for i := range 8 {
				um := t0.Add(time.Duration(i) * 700 * time.Millisecond) // mehrere in einer Sekunde
				s.Schreibe(rohspeicher.Datensatz{Zeit: um, Strom: "https://x/rt", Art: rohspeicher.ArtAntwort,
					Inhalt: gtfsrtFeed(t, t0, map[string]int32{"T1": int32(60 * i), "T2": 0, fmt.Sprint("N", i): 30})})
			}
		}},
		// eine Antwort nennt T1 mit 60, 120 und wieder 60 Sekunden, weit genug auseinander für mehrere Bündel
		{"wiederholt", "vbb_rt", 16, []string{"echtzeit_aenderung", "echtzeit_fahrt_aenderung"}, func(s *rohspeicher.Schreiber) {
			for i := range 2 {
				var inhalt []byte // aneinandergehängte Feeds sind einer
				for j, v := range []int32{60, 120, 60, 120, 60} {
					fahrten := map[string]int32{"T1": v + int32(i)}
					for n := range 7 {
						fahrten[fmt.Sprintf("U%d.%d.%d", i, j, n)] = 30
					}
					inhalt = append(inhalt, gtfsrtFeed(t, t0, fahrten)...)
				}
				s.Schreibe(rohspeicher.Datensatz{Zeit: t0.Add(time.Duration(i) * time.Minute), Strom: "https://x/rt", Art: rohspeicher.ArtAntwort, Inhalt: inhalt})
			}
		}},
	} {
		t.Run(x.name, func(t *testing.T) {
			t.Parallel()
			db := einstellungen.Vorgaben().ClickHouse
			db.Adresse, db.Datenbank = adresse, "fahrtenschreiber_test_neustart_"+strings.ToLower(strings.ReplaceAll(x.name, "-", ""))
			c, err := datenbank.Verbinde(ctx, db, os.Getenv("FS_TEST_CLICKHOUSE_PASSWORT"))
			if err != nil {
				t.Fatal(err)
			}
			defer c.Schliesse()
			e := testEinstellungen(t)
			e.Verarbeiter.Warten, e.Verarbeiter.Buendelgroesse = einstellungen.Dauer(time.Millisecond), x.buendel
			e.Verarbeiter.GedaechtnisAbstand = 0 // nach jedem Bündel
			s := schreiberFuer(t, e, x.quelle, "keiner")
			x.schreibe(s)
			zeilen := func() (aus []string) {
				t.Helper()
				for _, tab := range x.tabellen {
					z, err := c.AlsText(ctx, abfrageNeustart, "SELECT toString(tuple(*)) AS z FROM "+tab+" ORDER BY z")
					if err != nil {
						t.Fatal(err)
					}
					for _, y := range z[1:] {
						aus = append(aus, tab+" "+y[0])
					}
				}
				return aus
			}
			leere := func() {
				t.Helper()
				e.Verarbeiter.GedaechtnisPfad = t.TempDir()
				for _, tab := range append([]string{"verarbeitung_stand", "iris_plan"}, x.tabellen...) {
					if rows, err := c.Zeilen(ctx, abfrageNeustart, "TRUNCATE TABLE "+tab); err == nil {
						rows.Close()
					} else if !errors.Is(err, io.EOF) { // so endet eine Anweisung ohne Ergebnis
						t.Fatal(err)
					}
				}
			}
			leere()
			if err := verarbeiter(t, e, c).Durchlauf(ctx, x.quelle); err != nil {
				t.Fatal(err)
			}
			soll := zeilen()
			if len(soll) < 10 {
				t.Fatalf("nur %d Zeilen", len(soll))
			}
			for _, art := range []string{"Neustart", "Fehler danach"} {
				for bei := 1; ; bei++ {
					leere()
					lauf, stop := context.WithCancel(ctx)
					ziel := &abbruchZiel{ClickHouse: c, bei: bei, danach: art != "Neustart", stop: stop}
					if art == "Fehler danach" {
						ziel.stop = nil
					}
					err := verarbeiter(t, e, ziel).Durchlauf(lauf, x.quelle)
					stop()
					if !ziel.kam {
						if t.Logf("%s: %d Schreibvorgänge", art, bei-1); bei < 6 {
							t.Fatalf("%s: nur %d Schreibvorgänge", art, bei-1)
						}
						break
					}
					if (err != nil) != (ziel.stop != nil) {
						t.Fatalf("%s, Schreiben %d: %v", art, bei, err)
					}
					if err := verarbeiter(t, e, c).Durchlauf(ctx, x.quelle); err != nil {
						t.Fatal(err)
					}
					if ist := zeilen(); !slices.Equal(ist, soll) {
						mehr := slices.Clone(ist)
						for _, z := range soll {
							if i := slices.Index(mehr, z); i >= 0 {
								mehr = slices.Delete(mehr, i, i+1)
							}
						}
						t.Fatalf("%s, Schreiben %d: %d Zeilen statt %d, zu viel etwa %q", art, bei, len(ist), len(soll), mehr[:min(len(mehr), 3)])
					}
				}
			}
			if z, err := c.AlsText(ctx, abfrageNeustart, "SELECT name FROM system.tables WHERE database = currentDatabase() AND name LIKE '%neustart%'"); err != nil || len(z) > 1 {
				t.Errorf("Reste: %v, %v", z, err)
			}
		})
	}
}

// standZiel merkt sich, wie viele Zeilen seit dem letzten Stand hinausgingen.
type standZiel struct {
	*datenbank.Speicher
	seither, meiste, staende int
}

func (s *standZiel) Schreibe(c context.Context, tabelle string, zeilen [][]any) error {
	s.seither += len(zeilen)
	s.meiste = max(s.meiste, s.seither)
	return s.Speicher.Schreibe(c, tabelle, zeilen)
}

func (s *standZiel) SetzeStand(c context.Context, quelle string, tag time.Time, nr uint64, letzte time.Time) error {
	s.seither = 0
	s.staende++
	return s.Speicher.SetzeStand(c, quelle, tag, nr, letzte)
}

// Beim Aufholen wandert der Stand mit jedem vollen Bündel mit (#212).
func TestStandFolgtVollemBuendel(t *testing.T) {
	e := testEinstellungen(t)
	e.Verarbeiter.Buendelgroesse, e.Verarbeiter.BuendelAbstand = 40, einstellungen.Dauer(time.Hour)
	s := schreiberFuer(t, e, "vbb_rt", "keiner")
	t0 := time.Date(2026, 10, 6, 5, 0, 0, 0, time.UTC)
	for i := range 60 {
		s.Schreibe(rohspeicher.Datensatz{Zeit: t0.Add(time.Duration(i) * time.Minute), Strom: "https://x/rt", Art: rohspeicher.ArtAntwort,
			Inhalt: gtfsrtFeed(t, t0, map[string]int32{"T1": int32(i), "T2": int32(2 * i), "T3": int32(3 * i)})})
	}
	ziel := &standZiel{Speicher: datenbank.NeuerSpeicher()}
	if err := verarbeiter(t, e, ziel).Durchlauf(ctx, "vbb_rt"); err != nil {
		t.Fatal(err)
	}
	if ziel.meiste > 40 || ziel.staende < 4 {
		t.Fatalf("%d Zeilen ohne Stand, %d Stände", ziel.meiste, ziel.staende)
	}
}
