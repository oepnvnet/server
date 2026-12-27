package datenbank

import (
	"context"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

var abfrageTestNachfuellen = Benenne("test_nachfuellen")

func nachfuellDatenbank(t *testing.T) (context.Context, *ClickHouse) {
	t.Helper()
	adresse := os.Getenv("FS_TEST_CLICKHOUSE")
	if adresse == "" {
		t.Skip("FS_TEST_CLICKHOUSE nicht gesetzt")
	}
	ctx := context.Background()
	e := einstellungen.Vorgaben().ClickHouse
	e.Adresse, e.Datenbank = adresse, fmt.Sprintf("fahrtenschreiber_test_nachfuellen_%d", time.Now().UnixNano())
	c, err := Verbinde(ctx, e, os.Getenv("FS_TEST_CLICKHOUSE_PASSWORT"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c.conn.Exec(ctx, abfrageTestNachfuellen, "DROP DATABASE "+e.Datenbank+" SYNC")
		c.Schliesse()
	})
	return ctx, c
}

// Eine Version ohne ankunft_drittel lief zwischendurch (Rückweg): Sie macht vorläufige Fahrten endgültig, schließt den Tag und
// schreibt einen anderen neu, kennt ankunft_drittel aber nicht. Das Nachfüllen findet die Reste, baut nur ankunft_drittel und
// lässt die übrigen Tabellen in Ruhe; der Abgleich beim Start meldet solche Tage nicht. Läuft nur mit FS_TEST_CLICKHOUSE.
func TestNachfuellenNachAeltererVersionEcht(t *testing.T) {
	ctx, c := nachfuellDatenbank(t)
	exec := func(sql string) {
		t.Helper()
		if err := c.conn.Exec(ctx, abfrageTestNachfuellen, sql); err != nil {
			t.Fatal(err)
		}
	}
	text := func(sql string) string {
		t.Helper()
		z, err := c.AlsText(ctx, abfrageTestNachfuellen, sql)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprint(z[1:])
	}
	fahrt := func(tag time.Time, id string, verspaetung int32) (zeilen [][]any) {
		for pos := range 3 {
			soll := tag.Add(time.Duration(8*60+pos*10) * time.Minute)
			ist := soll.Add(time.Duration(verspaetung) * time.Second)
			zeilen = append(zeilen, []any{tag, id, uint16(pos), soll, &ist, verspaetung, "gefahren", uint8(1), (*int32)(nil), uint8(10), uint16(600), uint8(1), "RE5", "", "Ziel", "zug", uint16(2), "Test",
				"S", "Halt", "Halt", float32(50), float32(9), "Hessen", "test", tag.Add(30 * time.Hour), "test", "rt", "", "", "", "", "", "", "", "", ""})
		}
		return zeilen
	}
	// ältere rechnet wie die Version vor ankunft_drittel: Zeilen nach ankunft und in die Tabellen, die sie kennt
	aeltere := slices.DeleteFunc(slices.Clone(Verdichtungen), func(v Verdichtung) bool { return v.Tabelle == "ankunft_drittel" })
	schreibeAlt := func(tag time.Time, zeilen [][]any) {
		t.Helper()
		if err := c.Schreibe(ctx, "ankunft", zeilen); err != nil {
			t.Fatal(err)
		}
		for _, v := range aeltere {
			if err := c.verdichteTabelle(ctx, tag, v); err != nil {
				t.Fatal(err)
			}
		}
	}
	tag, neu := time.Date(2031, 6, 1, 0, 0, 0, 0, time.UTC), time.Date(2031, 6, 2, 0, 0, 0, 0, time.UTC)

	// diese Version: F1 endgültig, F2 vorläufig; am zweiten Tag eine Fahrt
	for _, x := range []struct {
		tag time.Time
		id  string
	}{{tag, "F1"}, {neu, "F3"}} {
		if err := c.Schreibe(ctx, "ankunft", fahrt(x.tag, x.id, 0)); err != nil {
			t.Fatal(err)
		}
		if err := c.VerdichteAnkunft(ctx, x.tag); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.BeginneOffene(ctx, tag); err != nil {
		t.Fatal(err)
	}
	if err := c.SchreibeOffene(ctx, tag, fahrt(tag, "F2", 60)); err != nil {
		t.Fatal(err)
	}
	if err := c.TauscheOffene(ctx, tag, true); err != nil {
		t.Fatal(err)
	}
	var schritte []string
	fuelle := func() {
		t.Helper()
		schritte = nil
		if _, err := c.FuelleNach(ctx, "Europe/Berlin", true, func(s Nachschritt) error {
			schritte = append(schritte, s.Tabelle+" "+tagText(s.Tag))
			if v := "SELECT sum(halte), sum(verspaetung_summe) FROM %s WHERE tag = '" + tagText(s.Tag) + "'"; s.Tabelle != "gleis_tag" && text(fmt.Sprintf(v, s.Tabelle)) != text(fmt.Sprintf(v, Aktuell(s.Tabelle))) {
				t.Errorf("%s am %s: Leser sehen den nachgefüllten Tag nicht", s.Tabelle, tagText(s.Tag))
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if fuelle(); len(schritte) != 0 {
		t.Fatalf("alles passt, es gibt nichts nachzufüllen: %v", schritte)
	}

	// ältere Version: F2 wird endgültig, der zweite Tag entsteht neu, mit gleich vielen Halten und anderer Verspätung
	schreibeAlt(tag, fahrt(tag, "F2", 60))
	exec("ALTER TABLE ankunft DROP PARTITION '" + tagText(neu) + "'")
	schreibeAlt(neu, fahrt(neu, "F3", 1800))

	if tage, err := c.AbweichendeTage(ctx); err != nil || len(tage) != 0 {
		t.Fatalf("nur ankunft_drittel weicht ab, das ist keine Arbeit vor den laufenden Fakten: %v %v", tage, err)
	}
	teile := "SELECT table, name FROM system.parts WHERE database = currentDatabase() AND active AND table IN ('ankunft_tag', 'ankunft_linie', 'ankunft_bahnhof') ORDER BY ALL"
	vorher := text(teile)
	fuelle()
	if soll := []string{"ankunft_drittel 2031-06-02", "ankunft_drittel 2031-06-01"}; !slices.Equal(schritte, soll) {
		t.Errorf("nachgefüllt %v, erwartet %v", schritte, soll)
	}
	const werte = "sum(halte), sum(gefahren), sum(verspaetung_summe)"
	ist := text("SELECT toString(tag), drittel, " + werte + " FROM ankunft_drittel_aktuell GROUP BY tag, drittel ORDER BY ALL")
	soll := text("SELECT toString(tag), drittel, " + werte + " FROM (" + Verdichtungen[slices.IndexFunc(Verdichtungen, func(v Verdichtung) bool { return v.Tabelle == "ankunft_drittel" })].auswahl("ankunft_aktuell WHERE 1") + ") AS x (tag, drittel, halte, mit, gefahren, verspaetung_summe, ausfaelle, verteilung) GROUP BY tag, drittel ORDER BY ALL")
	if ist != soll {
		t.Errorf("ankunft_drittel nach dem Nachfüllen:\n%s\nerwartet\n%s", ist, soll)
	}
	if nachher := text(teile); nachher != vorher {
		t.Errorf("das Nachfüllen hat andere Tabellen neu geschrieben:\n%s\n%s", vorher, nachher)
	}
	if fuelle(); len(schritte) != 0 {
		t.Errorf("zweiter Lauf: %v", schritte)
	}
}

// Geplant war Gleis 1, gemeldet Gleis 2; dann nennt auch der Plan Gleis 2. Hat ClickHouse die beiden Fassungen des Plans schon
// zusammengelegt, bleibt die Zahl der Zeilen gleich. Der Tag zählt trotzdem neu, und es ist kein Wechsel mehr. Läuft nur mit
// FS_TEST_CLICKHOUSE.
func TestGleistagFolgtBerichtigtemPlanEcht(t *testing.T) {
	ctx, c := nachfuellDatenbank(t)
	heute := time.Now().UTC().Truncate(24 * time.Hour)
	for _, f := range []struct {
		tag  time.Time
		ganz bool // ein alter Tag fällt erst beim ganzen Lauf auf
	}{{heute, false}, {heute.AddDate(0, 0, -30), true}} {
		plan := func(gleis string, nach time.Duration) {
			t.Helper()
			soll := f.tag.Add(12 * time.Hour)
			if err := c.Schreibe(ctx, "iris_plan", [][]any{{f.tag, uint32(8000001), "id-1", f.tag.Add(nach), "RE", "1", "Test", "", "", "RE5", (*time.Time)(nil), &soll, "", gleis, "", ""}}); err != nil {
				t.Fatal(err)
			}
		}
		wechsel := func() string {
			t.Helper()
			if _, err := c.FuelleNach(ctx, "Europe/Berlin", f.ganz, func(Nachschritt) error { return nil }); err != nil {
				t.Fatal(err)
			}
			z, err := c.AlsText(ctx, abfrageTestNachfuellen, "SELECT sum(halte), sum(wechsel) FROM gleis_tag WHERE tag = '"+tagText(f.tag)+"'")
			if err != nil {
				t.Fatal(err)
			}
			return fmt.Sprint(z[1])
		}
		plan("1", time.Hour)
		if err := c.Schreibe(ctx, "iris_aenderung", [][]any{{f.tag, uint32(8000001), "id-1", f.tag.Add(2 * time.Hour), "dp", (*time.Time)(nil), "2", "", (*time.Time)(nil), "", ""}}); err != nil {
			t.Fatal(err)
		}
		if s := wechsel(); s != "[1 1]" {
			t.Fatalf("%s: Halte und Wechsel %s, erwartet [1 1]", tagText(f.tag), s)
		}
		plan("2", 3*time.Hour)
		if err := c.conn.Exec(ctx, abfrageTestNachfuellen, "OPTIMIZE TABLE iris_plan FINAL"); err != nil {
			t.Fatal(err)
		}
		if s := wechsel(); s != "[1 0]" {
			t.Errorf("%s: nach dem berichtigten Plan %s, erwartet [1 0]", tagText(f.tag), s)
		}
	}
}

// Ein Absturz beim Nachfüllen gibt die Sperre frei, auf die der Faktenschreiber sonst für immer wartete.
func TestAlleinNachAbsturz(t *testing.T) {
	c := &ClickHouse{}
	func() {
		defer func() { recover() }()
		c.allein(func() error { panic("kaputt") })
	}()
	if !c.bauMu.TryLock() {
		t.Fatal("die Sperre bleibt")
	}
}
