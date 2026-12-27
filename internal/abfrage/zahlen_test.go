package abfrage

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/frische"
)

// Die Sicht „Zahlen“: je Gattung, Stufen der Verspätung, größte Verspätung, Verlauf und Anlagen; Grenzen und
// Stufen aus editor.zahlen_* (hier andere Werte als die Vorgabe).
func TestZahlen(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.ZahlenTage, e.ZahlenKlassenMin, e.ZahlenSpitzeMaxMin, e.ZahlenDauerStunden, e.ZahlenBahnhoefe = 3, []int{10, 20}, 300, []int{2, 12}, 1
	p := func(v float64) *float64 { return &v }
	jetzt := time.Date(2026, 10, 8, 11, 0, 0, 0, time.UTC).Unix() // wie anlagenDienst
	verteilung := make([]uint64, datenbank.VerteilungBis+2)       // Minute 0 bis 60 und mehr
	verteilung[0], verteilung[5], verteilung[6], verteilung[20], verteilung[21], verteilung[61] = 70, 10, 3, 4, 1, 1
	d, l := anlagenDienst(t, e,
		regel{"GROUP BY g", [][]any{
			{"RE", "Regionalverkehr", uint64(9000), uint64(8000), p(91.5), p(1.2), uint64(400)},
			{"ICE", "Fernverkehr", uint64(300), uint64(290), p(62.0), p(6.5), uint64(110)}}},
		regel{"(SELECT cityHash64(fahrt) AS k", [][]any{{uint64(1), "ICE", uint64(9), uint64(9), uint64(8), uint64(0)}, {uint64(2), "ICE", uint64(9), uint64(9), uint64(8), uint64(1)}, {uint64(3), "RE", uint64(5), uint64(0), uint64(0), uint64(0)}}},
		regel{"SELECT sumForEach(verteilung) FROM ankunft_tag", [][]any{{verteilung}}},
		regel{"SELECT (SELECT sum(ausfaelle)", [][]any{{uint64(7), uint64(120), uint64(30)}}},
		regel{"max(verspaetung_s)", [][]any{{int64(5400), "ICE", "Köln Hbf", "08:15"}}},
		regel{"GROUP BY tag ORDER BY tag", [][]any{{"2026-10-07", uint64(100), uint64(900), uint64(800), p(90.0), p(1.5), uint64(2)}}},
		regel{"count() FROM (SELECT anlage_id", [][]any{{"ELEVATOR", "Köln Hbf", uint64(6)}, {"ELEVATOR", "", uint64(4)}, {"ESCALATOR", "Köln Hbf", uint64(2)}, {"ESCALATOR", "Berlin Hbf", uint64(2)}}},
		regel{"countIf(verspaetung_s < -@frueh)", [][]any{{"delfi_original_rt", uint64(900), uint64(3), uint64(1)}, {"iris", uint64(50), uint64(0), uint64(0)}}},
		regel{"GROUP BY quelle, h", [][]any{{"delfi_original_rt", uint8(8), uint64(120)}, {"delfi_original_rt", uint8(9), uint64(80)}, {"iris", uint8(8), uint64(5)}}},
		regel{"leadInFrame", [][]any{
			{"a1", "ELEVATOR", "Köln Hbf", "zu Gleis 1", "under maintenance", jetzt - 2*3600, int64(0), uint8(0), false},       // seit 2 h aus
			{"a2", "ELEVATOR", "Köln Hbf", "zu Gleis 4/5", "not available", jetzt - 30*3600, jetzt - 25*3600, uint8(1), false}, // 5 h, beendet
			{"a2", "ELEVATOR", "Köln Hbf", "zu Gleis 4/5", "not available", jetzt - 9*3600, jetzt - 8*3600, uint8(1), false},   // 1 h, beendet
			{"r1", "ESCALATOR", "Berlin Hbf", "zu Gleis 2/3", "", jetzt - 50*3600, int64(0), uint8(0), true}}},                 // stand schon zu Beginn
	)
	z, err := d.Zahlen(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if z.Tag != "2026-10-08" || len(z.Gattungen) != 2 || z.Bahnhoefe != 120 || z.Linien != 30 || z.Ausgelassen != 7 {
		t.Fatalf("Tag: %+v", z)
	}
	if ice, re := z.Gattungen[0], z.Gattungen[1]; ice.Gattung != "ICE" || ice.Fahrten != 2 || ice.Ausgefallen != 1 || ice.Verspaetet != 110 || re.Fahrten != 1 {
		t.Fatalf("Gattungen: %+v", z.Gattungen)
	}
	if z.Groesste == nil || z.Groesste.Minuten != 90 || z.Groesste.Halt != "Köln Hbf" || z.Groesste.Zeit != "08:15" {
		t.Fatalf("größte Verspätung: %+v", z.Groesste)
	}
	tol := z.ToleranzMin
	if len(z.Klassen) != 4 || z.Klassen[0] != (ZahlenKlasse{0, tol, 80}) || z.Klassen[1] != (ZahlenKlasse{tol, 10, 3}) || z.Klassen[2] != (ZahlenKlasse{10, 20, 4}) || z.Klassen[3] != (ZahlenKlasse{20, -1, 2}) {
		t.Fatalf("Klassen: %+v", z.Klassen)
	}
	if len(z.Tage) != 1 || *z.Tage[0].Puenktlichkeit != 90 {
		t.Fatalf("Tage: %+v", z.Tage)
	}
	sql, par := strings.Join(l.sqls, "\n"), fmt.Sprint(l.par)
	for _, teil := range []string{"FROM ankunft_linie_aktuell WHERE tag = @tag GROUP BY g", "@spitze_max", "@zahlen_tage"} {
		if !strings.Contains(sql, teil) {
			t.Fatalf("SQL ohne %q:\n%s", teil, sql)
		}
	}
	for _, teil := range []string{"{spitze_max 18000}", "{zahlen_tage 3}"} {
		if !strings.Contains(par, teil) {
			t.Fatalf("Parameter ohne %s: %s", teil, par)
		}
	}

	if len(z.Quellen) != 2 || z.Quellen[0].Quelle != "delfi_original_rt" || z.Quellen[0].Frueh != 3 || z.Quellen[0].Stunden[8] != 120 || z.Quellen[0].Luecken != 11 { // heute 13 Uhr Ortszeit: nur Stunden 0–12 zählen
		t.Fatalf("Quellen: %+v", z.Quellen)
	}
	a := z.Anlagen
	if len(a.Typen) != 2 || a.Typen[0].Gesamt != 10 || a.Typen[0].Aus != 1 || a.Typen[1].Mehrzahl != "Rolltreppen" || a.Typen[1].Aus != 1 {
		t.Fatalf("Typen: %+v", a.Typen)
	}
	if a.SeitBeginn != 1 || len(a.SeitStufen) != 3 || a.SeitStufen[0] != (ZahlenStufe{2, 1}) || a.SeitStufen[2] != (ZahlenStufe{0, 0}) {
		t.Fatalf("seit wann: %+v / %d", a.SeitStufen, a.SeitBeginn)
	}
	if a.Beendet != 2 || a.DauerStufen[0] != (ZahlenStufe{2, 1}) || a.DauerStufen[1] != (ZahlenStufe{12, 1}) || *a.DauerMitte != 5 || *a.DauerViertel != 5 {
		t.Fatalf("Dauer: %+v", a)
	}
	if a.Ausfaelle != 4 || a.AnlagenMitAus != 3 || len(a.Bahnhoefe) != 1 || a.Bahnhoefe[0] != (ZahlenOrt{"Köln Hbf", 3, 2, 1, 8}) {
		t.Fatalf("Bahnhöfe: %+v", a.Bahnhoefe)
	}

	if _, err := d.Zahlen(context.Background(), "gestern"); err == nil || !strings.Contains(err.Error(), "2026-10-09") {
		t.Fatalf("kein Datum: %v", err)
	}
}

func TestQuantil(t *testing.T) {
	if quantil(nil, .5) != nil {
		t.Fatal("ohne Werte nil")
	}
	if v := quantil([]float64{4, 1, 3, 2}, .5); *v != 3 {
		t.Fatalf("Hälfte: %v", *v)
	}
	if v := quantil([]float64{4, 1, 3, 2}, .75); *v != 4 {
		t.Fatalf("drei Viertel: %v", *v)
	}
}

// Der Verlauf liest mit editor.verdichten die Tageswerte aus ankunft_tag. Die Abfrage über ankunft brauchte für 60 Tage
// mehr Speicher als editor.max_speicher (MEMORY_LIMIT_EXCEEDED); ohne die verdichteten Tabellen bleibt sie der Rückweg.
func TestZahlenVerlaufQuelle(t *testing.T) {
	p := func(v float64) *float64 { return &v }
	for _, verdichten := range []bool{true, false} {
		e := einstellungen.Vorgaben().Editor
		e.ZahlenTage, e.Verdichten = 7, verdichten
		d, l := anlagenDienst(t, e,
			regel{"GROUP BY tag ORDER BY tag", [][]any{{"2026-10-07", uint64(100), uint64(900), uint64(800), p(90.0), p(1.5), uint64(2)}}},
		)
		if _, err := d.Zahlen(context.Background(), ""); err != nil {
			t.Fatal(err)
		}
		var verlauf string
		for _, s := range l.sqls {
			if strings.Contains(s, "GROUP BY tag ORDER BY tag") {
				verlauf = s
			}
		}
		if verlauf == "" {
			t.Fatalf("verdichten=%v: keine Abfrage für den Verlauf in %v", verdichten, l.sqls)
		}
		if verdichten && (!strings.Contains(verlauf, "FROM ankunft_tag_aktuell") || strings.Contains(verlauf, "uniqExact(fahrt)") || !strings.Contains(verlauf, "sum(fahrten_ausgefallen)")) {
			t.Fatalf("verdichtet: Verlauf soll aus ankunft_tag kommen:\n%s", verlauf)
		}
		if !verdichten && (!strings.Contains(verlauf, "FROM ankunft_aktuell WHERE") || !strings.Contains(verlauf, "uniqExact(fahrt)")) {
			t.Fatalf("unverdichtet: Verlauf soll aus ankunft kommen:\n%s", verlauf)
		}
		if !strings.Contains(fmt.Sprint(l.par), "{zahlen_tage 7}") {
			t.Fatalf("Parameter: %v", l.par)
		}
	}
}

// Die Aufzüge in den Zahlen sind von jetzt, auch zu einem alten Tag: Die Antwort gilt kurz, und repariert jemand einen, steht er nicht
// weiter als kaputt da, nur weil die Zahlen des Tages aus dem Speicher kommen.
func TestZahlenAnlagenSindVonJetzt(t *testing.T) {
	jetzt := time.Date(2026, 10, 9, 11, 0, 0, 0, time.UTC)
	kaputt := []any{"a1", "ELEVATOR", "Köln Hbf", "zu Gleis 1", "not available", jetzt.Unix() - 7200, int64(0), uint8(0), false}
	e := einstellungen.Vorgaben().Editor
	e.ZahlenTage = 1
	d, l := anlagenDienst(t, e,
		regel{"argMax(abgeschlossen", [][]any{{"2026-10-06", time.Date(2026, 10, 8, 0, 5, 0, 0, time.UTC), uint8(1), uint8(1)}}},
		regel{"SELECT sumForEach(verteilung) FROM ankunft_tag", [][]any{{make([]uint64, datenbank.VerteilungBis+2)}}},
		regel{"SELECT (SELECT sum(ausfaelle)", [][]any{{uint64(7), uint64(120), uint64(30)}}},
		regel{"count() FROM (SELECT anlage_id", [][]any{{"ELEVATOR", "Köln Hbf", uint64(6)}}},
		regel{"leadInFrame", [][]any{kaputt}})
	d.jetzt = func() time.Time { return jetzt }
	mux := frische.NeuerMux(frische.Lebensdauern{Abgeschlossen: time.Hour, AbgeschlossenAlt: time.Hour, Laufend: 5 * time.Second})
	d.Routen(mux)
	aus := func() int {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/muster/zahlen?tag=2026-10-06", nil))
		var z Zahlen
		if err := json.Unmarshal(w.Body.Bytes(), &z); err != nil || w.Code != 200 || z.Anlagen == nil || len(z.Anlagen.Bahnhoefe) > 0 && z.Bahnhoefe != 120 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		if cc := w.Header().Get("Cache-Control"); !strings.HasPrefix(cc, "public, max-age=5") {
			t.Errorf("Lebensdauer: %s", cc)
		}
		n := 0
		for _, o := range z.Anlagen.Bahnhoefe {
			n += o.Aus
		}
		return n
	}
	if n := aus(); n != 1 {
		t.Fatalf("%d Aufzüge außer Betrieb statt 1", n)
	}
	l.regeln[4].zeilen = nil // repariert
	jetzt = jetzt.Add(11 * time.Minute)
	abfragen := len(l.sqls)
	if n := aus(); n != 0 {
		t.Errorf("%d Aufzüge außer Betrieb, nachdem er wieder fährt", n)
	}
	if n := len(l.sqls) - abfragen; n > 4 { // der Stand der Tage und die Abfragen zu den Anlagen
		t.Errorf("%d Abfragen: Auch die Zahlen des Tages entstanden neu", n)
	}
}
