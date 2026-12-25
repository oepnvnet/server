package abfrage

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/frische"
)

// GET /zug und /linie: je Tag die Pünktlichkeit, je Halt in der Reihenfolge der Fahrt Mittel, Zuwachs und Ausfälle.
// RE7 1001 fährt Kassel → Göttingen → Hannover (Göttingen als zweiter Halt, auch wenn eine Fahrt erst dort beginnt);
// die Linie RE7 fährt zweimal hin und einmal zurück. Läuft nur mit FS_TEST_CLICKHOUSE und FS_TEST_CLICKHOUSE_PASSWORT.
func TestZugUndLinieEcht(t *testing.T) {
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
	tage := []time.Time{time.Date(2031, 6, 2, 0, 0, 0, 0, time.UTC), time.Date(2031, 6, 3, 0, 0, 0, 0, time.UTC)}
	for _, tabelle := range []string{"ankunft", "ankunft_lauf"} { // kein LoescheAnkunftTag: es schreibt selbst einen Stand
		if err := ch.Loesche(ctx, tabelle, "tag IN ('2031-06-02', '2031-06-03')"); err != nil {
			t.Fatal(err)
		}
	}
	var zeilen [][]any
	halt := func(tag time.Time, fahrt, nummer string, pos int, name string, sollMin int, v int32, status string, echtzeit uint8) {
		soll := tag.Add(6*time.Hour + time.Duration(sollMin)*time.Minute) // 6 Uhr UTC = 8 Uhr Ortszeit im Juni
		ist := soll.Add(time.Duration(v) * time.Second)
		zeilen = append(zeilen, []any{tag, fahrt, uint16(pos), soll, &ist, v, status, echtzeit, (*int32)(nil),
			uint8(8), uint16(480 + sollMin), uint8(tag.Weekday()), "RE7", nummer, "Hannover Hbf", "zug", uint16(2), "Bahn Nord",
			name, name, name, float32(51), float32(9.5), "Niedersachsen", "test", tag.Add(20 * time.Hour), "test", "delfi_original_rt", "", "", "", "", "", "", "", "", ""})
	}
	// Tag 1: Kassel pünktlich, Göttingen +4, Hannover +10. Tag 2: Kassel +2, Göttingen fällt aus, Hannover +6.
	halt(tage[0], "a1", "1001", 0, "Kassel Hbf", 0, 0, "gefahren", 1)
	halt(tage[0], "a1", "1001", 1, "Göttingen", 30, 240, "gefahren", 1)
	halt(tage[0], "a1", "1001", 2, "Hannover Hbf", 90, 600, "gefahren", 1)
	halt(tage[1], "a2", "1001", 0, "Kassel Hbf", 0, 120, "gefahren", 1)
	halt(tage[1], "a2", "1001", 1, "Göttingen", 30, 0, "ausgefallen", 1)
	halt(tage[1], "a2", "1001", 2, "Hannover Hbf", 90, 360, "gefahren", 1)
	// weitere Fahrten der Linie: 1003 ab Göttingen nach Hannover (Tag 1), 1002 zurück nach Kassel (Tag 1, ohne Echtzeit)
	halt(tage[0], "b1", "1003", 0, "Göttingen", 120, 0, "gefahren", 1)
	halt(tage[0], "b1", "1003", 1, "Hannover Hbf", 180, 60, "gefahren", 1)
	for i, n := range []string{"Hannover Hbf", "Göttingen", "Kassel Hbf"} {
		halt(tage[0], "c1", "1002", i, n, 200+40*i, 0, "gefahren", 0)
	}
	if err := ch.Schreibe(ctx, "ankunft", zeilen); err != nil {
		t.Fatal(err)
	}
	for _, tag := range tage { // beide Tage abgeschlossen, wie nach dem Faktenschreiber
		if err := ch.Schreibe(ctx, "ankunft_lauf", [][]any{{tag, "test", tag.Add(30 * time.Hour), uint8(1), uint64(3), tag.Add(31 * time.Hour)}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := ch.GleicheAktuelleAb(ctx); err != nil { // Suche und Karte lesen die aktuellen Tabellen
		t.Fatal(err)
	}
	e := einstellungen.Vorgaben().Editor
	e.Zwischenspeicher = 0
	v, _ := LadeVerzeichnis(e, vorgabeGattungen)
	d := NeuerDienst(v, ch, e)
	d.jetzt = func() time.Time { return time.Date(2031, 6, 10, 12, 0, 0, 0, time.UTC) }

	z, err := d.Zug(ctx, Zugfrage{Name: "RE7 1001", Von: "2031-06-02", Bis: "2031-06-03"})
	if err != nil {
		t.Fatal(err)
	}
	if z.Linie != "RE7" || z.Betreiber != "Bahn Nord" || z.Richtung != "Hannover Hbf" || len(z.Tage) != 2 || len(z.Halte) != 3 {
		t.Fatalf("Zug: %+v", z)
	}
	t1, t2 := z.Tage[0], z.Tage[1]
	if t1.Tag != "2031-06-02" || *t1.PuenktlichAnteil != 66.7 || *t1.VerspaetungZielMin != 10 || t1.Ausfaelle != 0 ||
		*t2.PuenktlichAnteil != 33.3 || t2.Ausfaelle != 1 || *t2.VerspaetungZielMin != 6 {
		t.Errorf("Tage: %s", zeige(z.Tage))
	}
	k, g, h := z.Halte[0], z.Halte[1], z.Halte[2]
	if k.Name != "Kassel Hbf" || g.Name != "Göttingen" || h.Name != "Hannover Hbf" || h.Folge != 2 || k.SollAn != "08:00" || g.SollAn != "08:30" {
		t.Fatalf("Reihenfolge: %s", zeige(z.Halte))
	}
	if *k.MittelAnMin != 1 || k.ZuwachsMin != nil || *g.MittelAnMin != 4 || *g.ZuwachsMin != 3 || g.Ausfaelle != 1 || *g.PuenktlichAnteil != 50 ||
		*h.MittelAnMin != 8 || *h.ZuwachsMin != 4 || h.Fahrten != 2 {
		t.Errorf("Halte: %s", zeige(z.Halte))
	}

	l, err := d.Linie(ctx, Zugfrage{Name: "RE7 · Bahn Nord", Von: "2031-06-02", Bis: "2031-06-03"})
	if err != nil {
		t.Fatal(err)
	}
	if l.Richtung != "Hannover Hbf" || len(l.Halte) != 3 || l.Halte[1].Name != "Göttingen" || l.Halte[1].Fahrten != 3 || l.Tage[0].Fahrten != 3 || l.Tage[0].FahrtenOhneEchtzeit != 1 {
		t.Fatalf("Linie: %s", zeige(l))
	}

	// Suche nach Zügen: ein Wort muss im Zug selbst stehen, ein Halt grenzt nur ein
	for _, f := range []struct {
		suche string
		zuege []string
	}{
		{"1001", []string{"RE7 1001"}},
		{"RE7 Kassel", []string{"RE7 1001", "RE7 1002"}}, // 1003 beginnt in Göttingen
		{"Kassel Hbf", nil},
		{"Göttingen", nil},
	} {
		werte, err := d.Werte(ctx, WerteFrage{Dimension: "zugnummer", Suche: f.suche, Frage: Frage{Von: "2031-06-02", Bis: "2031-06-03"}})
		if err != nil {
			t.Fatal(err)
		}
		var zuege []string
		for _, w := range werte {
			zuege = append(zuege, w.Wert)
		}
		if slices.Sort(zuege); !slices.Equal(zuege, f.zuege) {
			t.Errorf("Suche %q nach Zügen: %v, erwartet %v", f.suche, zuege, f.zuege)
		}
	}
	// die Linien eines Halts ohne Laufwege
	vb, err := d.Verbindungen(ctx, Kartenfrage{Von: "2031-06-02", Bis: "2031-06-03", NurLinien: true, Filter: []Filter{{"bahnhof", "ist", []string{"Göttingen"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(vb.Linien) != 1 || vb.Linien[0].Linie != "RE7 · Bahn Nord" || vb.Linien[0].Fahrten != 4 || *vb.Linien[0].Puenktlichkeit != 66.7 || len(vb.Kanten) != 0 {
		t.Errorf("Linien am Halt: %s", zeige(vb))
	}

	// über HTTP: Zeitraum vergangen → Klasse abgeschlossen; unbekannter Zug 404
	mux := frische.NeuerMux(frische.Lebensdauern{Abgeschlossen: time.Hour, AbgeschlossenAlt: time.Hour})
	d.Routen(mux)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/zug?name=RE7%201001&von=2031-06-02&bis=2031-06-03", nil))
	if w.Code != 200 || !strings.Contains(w.Header().Get("Cache-Control"), "max-age=3600") || !strings.Contains(w.Body.String(), `"zuwachs_min":3`) {
		t.Fatalf("HTTP: %d %v %s", w.Code, w.Header(), w.Body.String())
	}
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/zug?name=RE7%209999&von=2031-06-02&bis=2031-06-03", nil))
	if w.Code != 404 || !strings.Contains(w.Body.String(), "keine Fahrten") {
		t.Fatalf("unbekannter Zug: %d %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/zug?name=RE7", nil))
	if w.Code != 400 {
		t.Fatalf("ohne Nummer: %d %s", w.Code, w.Body.String())
	}
}

func zeige(x any) string {
	b, _ := json.Marshal(x)
	return fmt.Sprint(string(b))
}
