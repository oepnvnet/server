package abfrage

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

// Wechsel am Bahnhof, die jüngsten zuerst, mit Dauer bei „wieder in Betrieb“; die erste Meldung einer Anlage ist
// kein Wechsel. Als Atom-Feed mit Titel und Text. Höchstzahl aus editor.anlagen_feed_max (hier 2).
func TestAnlagenMeldungen(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.AnlagenFeedMax = 2
	jetzt := time.Date(2026, 10, 8, 11, 0, 0, 0, time.UTC).Unix()
	h := int64(3600)
	d, _ := anlagenDienst(t, e,
		regel{"FROM ankunft_bahnhof_aktuell", [][]any{{50.943, 6.958, uint64(145)}}},
		regel{"lagInFrame", [][]any{
			{"a1", jetzt - 30*h, int8(0), int8(-1)}, {"a1", jetzt - 10*h, int8(1), int8(0)}, {"a1", jetzt - 7*h, int8(0), int8(1)},
			{"a2", jetzt - 5*h, int8(1), int8(0)}}},
		regel{"FROM anlage WHERE", [][]any{
			{"a1", "ELEVATOR", "zu Gleis 1", 50.943, 6.957, "Köln Hbf"},
			{"a2", "ESCALATOR", "zu Gleis 4/5", 50.943, 6.958, "Köln Hbf"}}},
	)
	m, err := d.AnlagenMeldungenAm(context.Background(), "Köln Hbf")
	if err != nil {
		t.Fatal(err)
	}
	if m.Anlagen != 2 || m.GeradeAus != 1 || len(m.Meldungen) != 2 || m.Meldungen[0].AnlageID != "a2" || m.Meldungen[0].Status != "aus" ||
		m.Meldungen[1].Status != "an" || m.Meldungen[1].DauerH == nil || *m.Meldungen[1].DauerH != 3 {
		t.Fatalf("%+v", m)
	}
	b, err := AnlagenAtom(m, "https://beispiel.test", "Verkehrsschreiber", time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, teil := range []string{`<feed xmlns="http://www.w3.org/2005/Atom">`, "Aufzüge und Rolltreppen: Köln Hbf", "Aufzug zu Gleis 1: wieder in Betrieb", "nach 3 h 0 min außer Betrieb", "Rolltreppe zu Gleis 4/5: außer Betrieb", `href="https://beispiel.test/ort/K%C3%B6ln%20Hbf"`, "Verkehrsschreiber"} {
		if !strings.Contains(s, teil) {
			t.Fatalf("Feed ohne %q:\n%s", teil, s)
		}
	}
	if _, err := d.AnlagenMeldungenAm(context.Background(), " "); err == nil {
		t.Fatal("ohne Bahnhof")
	}
}
