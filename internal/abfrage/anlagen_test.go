package abfrage

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

func anlagenDienst(t *testing.T, e einstellungen.Editor, regeln ...struct {
	teil   string
	zeilen [][]any
}) (*Dienst, *sqlLeser) {
	t.Helper()
	v, _ := LadeVerzeichnis(e, vorgabeGattungen)
	l := &sqlLeser{regeln: regeln}
	d := NeuerDienst(v, l, e)
	d.jetzt = func() time.Time { return time.Date(2026, 10, 8, 11, 0, 0, 0, time.UTC) }
	return d, l
}

type regel = struct {
	teil   string
	zeilen [][]any
}

// Um einen Bahnhof: jede Anlage im Umkreis mit Ausfallzeit, die mit Ausfall zuerst; je Typ gezählt.
func TestAnlagenAmBahnhof(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.AnlagenUmkreis = 250 // anderer Wert als die Vorgabe
	d, l := anlagenDienst(t, e,
		regel{"FROM ankunft_bahnhof_aktuell", [][]any{{50.943, 6.958, uint64(145)}}},
		regel{"lagInFrame", [][]any{{"a1", 0.0, uint64(0), "ACTIVE", "", false}, {"a2", 3.5, uint64(1), "INACTIVE", "2026-10-07 05:12:00.000", false}, {"r1", 24.0, uint64(1), "UNKNOWN", "", false}}},
		regel{"FROM anlage WHERE", [][]any{
			{"a1", "ELEVATOR", "zu Gleis 1", 50.943, 6.957, "Köln Hbf"},
			{"a2", "ELEVATOR", "zu Gleis 4/5", 50.943, 6.958, "Köln Hbf"},
			{"r1", "ESCALATOR", "zu Gleis 2/3", 50.942, 6.958, "Köln Hbf"}}},
	)
	a, err := d.AnlagenIm(context.Background(), Musterfrage{Von: "2026-10-07", Bis: "2026-10-07", Bahnhof: "Köln Hbf"})
	if err != nil {
		t.Fatal(err)
	}
	if a.UmkreisM != 250 || !a.Gefunden || len(a.Anlagen) != 3 || a.Anlagen[0].ID != "r1" || a.Anlagen[1].ID != "a2" || a.Anlagen[2].Zuletzt != "an" {
		t.Fatalf("Anlagen: %+v", a)
	}
	if a.Anlagen[1].Typ != "Aufzug" || a.Anlagen[1].Zuletzt != "aus" || a.Anlagen[1].Seit != "2026-10-07T05:12:00Z" || a.Anlagen[0].Zuletzt != "unbekannt" || a.Anlagen[0].Seit != "" {
		t.Fatalf("Namen und Status aus den Einstellungen: %+v", a.Anlagen)
	}
	if len(a.Typen) != 2 || a.Typen[0].Typ != "Aufzug" || a.Typen[0].Gesamt != 2 || a.Typen[0].MitAusfall != 1 || a.Typen[0].ZuletztAus != 1 || a.Typen[1].Mehrzahl != "Rolltreppen" {
		t.Fatalf("Typen: %+v", a.Typen)
	}
	// Zeitraum in Ortszeit: 07.10. 00:00 Berlin ist 06.10. 22:00 UTC
	sql := strings.Join(l.sqls, "\n")
	for _, teil := range []string{"geoDistance", "@umkreis", "toDateTime64(@start, 3, 'UTC')", "netex_bahnhof"} {
		if !strings.Contains(sql, teil) {
			t.Fatalf("SQL ohne %q:\n%s", teil, sql)
		}
	}
}

// Ohne Bahnhof bundesweit je Typ; nur die Typen aus editor.anlagen_typen zählen.
func TestAnlagenBundesweit(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.AnlagenTypen = []string{"ELEVATOR|Lift|Lifte"}
	d, _ := anlagenDienst(t, e,
		regel{"lagInFrame", [][]any{{"a1", 2.0, uint64(1), "INACTIVE", "2026-10-07 06:00:00.000", true}}},
		regel{"FROM anlage WHERE", [][]any{{"a1", "ELEVATOR", "zu Gleis 1", 52.5, 13.4, "Berlin Hbf"}, {"a3", "ELEVATOR", "zu Gleis 3", 52.5, 13.4, "Berlin Hbf"}}},
	)
	a, err := d.AnlagenIm(context.Background(), Musterfrage{Von: "2026-10-07"})
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Typen) != 1 || a.Typen[0].Typ != "Lift" || a.Typen[0].Gesamt != 2 || a.Typen[0].MitAusfall != 1 || a.Typen[0].AusfallStunden != 2 || len(a.Anlagen) != 0 {
		t.Fatalf("bundesweit: %+v", a)
	}
}

func TestAnlagenBahnhofUnbekannt(t *testing.T) {
	d, _ := anlagenDienst(t, einstellungen.Vorgaben().Editor, regel{"FROM ankunft_bahnhof_aktuell", [][]any{{0.0, 0.0, uint64(0)}}})
	_, err := d.AnlagenIm(context.Background(), Musterfrage{Von: "2026-10-07", Bahnhof: "Nirgendwo"})
	if err == nil || !strings.Contains(err.Error(), "Nirgendwo") || !strings.Contains(err.Error(), "Suche") {
		t.Fatalf("verständlicher Fehler erwartet: %v", err)
	}
}

// Zum Zeitpunkt: nur Anlagen mit Lage, Beginn des laufenden Ausfalls, ältester zuerst.
func TestAnlagenAusZumZeitpunkt(t *testing.T) {
	d, _ := anlagenDienst(t, einstellungen.Vorgaben().Editor,
		regel{"argMax(erlaeuterung", [][]any{
			{"a2", "INACTIVE", "2026-10-08 05:55:02.441", false, "under construction"},
			{"a1", "INACTIVE", "2026-10-06 01:29:55.480", true, ""},
			{"x9", "INACTIVE", "2026-10-07 01:00:00.000", false, ""}}},
		regel{"FROM anlage WHERE", [][]any{{"a1", "ELEVATOR", "zu Gleis 1", 52.5, 13.4, "Berlin Hbf"}, {"a2", "ESCALATOR", "zu Gleis 2", 52.5, 13.4, "Berlin Hbf"}}},
	)
	aus, err := d.AnlagenAus(context.Background(), Anlagenfrage{Zeit: "2026-10-09T08:00:00Z"}) // nach „jetzt“: zählt bis jetzt
	if err != nil {
		t.Fatal(err)
	}
	if len(aus) != 2 || aus[0].ID != "a1" || !aus[0].SeitBeginn || aus[1].Seit != "2026-10-08T05:55:02Z" || aus[1].Typ != "Rolltreppe" || aus[1].Erlaeuterung != "Bauarbeiten" {
		t.Fatalf("außer Betrieb: %+v", aus)
	}
	if _, err := d.AnlagenAus(context.Background(), Anlagenfrage{Zeit: "gestern"}); err == nil || !strings.Contains(err.Error(), "Zeitpunkt") {
		t.Fatalf("Eingabefehler erwartet: %v", err)
	}
}
