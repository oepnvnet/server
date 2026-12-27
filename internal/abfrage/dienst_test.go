package abfrage

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
)

type testZeilen struct {
	daten [][]any
	i     int
	summe []any
}

func setze(ziel []any, werte []any) {
	for j, z := range ziel {
		reflect.ValueOf(z).Elem().Set(reflect.ValueOf(werte[j]))
	}
}

func (r *testZeilen) Next() bool                       { r.i++; return r.i <= len(r.daten) }
func (r *testZeilen) Scan(ziel ...any) error           { setze(ziel, r.daten[r.i-1]); return nil }
func (r *testZeilen) Totals(ziel ...any) error         { setze(ziel, r.summe); return nil }
func (r *testZeilen) ScanStruct(any) error             { return nil }
func (r *testZeilen) ColumnTypes() []driver.ColumnType { return nil }
func (r *testZeilen) Columns() []string                { return nil }
func (r *testZeilen) Close() error                     { return nil }
func (r *testZeilen) Err() error                       { return nil }
func (r *testZeilen) HasData() bool                    { return len(r.daten) > 0 }

type testLeser struct {
	zeilen *testZeilen
	sql    string
	n      atomic.Int32
	warte  chan struct{}
}

func (l *testLeser) Zeilen(_ context.Context, _ *datenbank.Abfrage, sql string, _ ...any) (driver.Rows, error) {
	if strings.Contains(sql, "argMax(abgeschlossen") { // Stand der Tage (Zwischenspeicher): keiner, zählt nicht mit
		return &testZeilen{}, nil
	}
	l.n.Add(1)
	l.sql = sql
	if l.warte != nil {
		<-l.warte
	}
	z := *l.zeilen
	return &z, nil
}

func f64(x float64) *float64 { return &x }

func TestDienstFrage(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.Mindestfahrten = 100 // anderer Wert als die Vorgabe
	v, _ := LadeVerzeichnis(e, vorgabeGattungen)
	l := &testLeser{zeilen: &testZeilen{
		daten: [][]any{{"Werktag", f64(80.0), uint64(5000), uint64(4500)}, {"Wochenende", f64(95.0), uint64(50), uint64(50)}},
		summe: []any{"", f64(81.0), uint64(5050), uint64(4550)},
	}}
	d := NeuerDienst(v, l, e)
	d.jetzt = func() time.Time { return time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC) }
	a, err := d.Frage(context.Background(), Frage{Kennzahl: "puenktlichkeit", Dimensionen: []string{"werktag"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Zellen) != 2 || !a.Zellen[1].WenigDaten || a.Zellen[0].WenigDaten || a.Gesamt == nil || *a.Gesamt.Wert != 81 {
		t.Fatalf("Zellen: %+v Gesamt %+v", a.Zellen, a.Gesamt)
	}
	if !strings.Contains(a.Kernsatz, "81 % der Halte höchstens 5 min verspätet") || strings.Contains(a.Kernsatz, "Wochenende") || !strings.Contains(a.Kernsatz, "5.050 Halte") {
		t.Fatalf("Kernsatz: %q", a.Kernsatz)
	}
	if len(a.Hinweise) != 1 || !strings.Contains(a.Hinweise[0], "weniger als 100") {
		t.Fatalf("Hinweise: %v", a.Hinweise)
	}
	d.Frage(context.Background(), Frage{Kennzahl: "puenktlichkeit", Dimensionen: []string{"werktag"}})
	if l.n.Load() != 1 {
		t.Fatalf("zweite gleiche Frage aus dem Zwischenspeicher, Abfragen: %d", l.n.Load())
	}
}

func TestDienstOhneDaten(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	v, _ := LadeVerzeichnis(e, vorgabeGattungen)
	d := NeuerDienst(v, &testLeser{zeilen: &testZeilen{daten: [][]any{{(*float64)(nil), uint64(0), uint64(0)}}}}, e)
	a, err := d.Frage(context.Background(), Frage{Kennzahl: "mittel"})
	if err != nil || !strings.Contains(a.Kernsatz, "keine Halte") {
		t.Fatalf("ohne Daten: %v %+v", err, a)
	}
}

func TestDienstBelegt(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.Gleichzeitig, e.Zwischenspeicher, e.Warten = 1, 0, einstellungen.Dauer(50*time.Millisecond) // nach editor.warten: belegt
	v, _ := LadeVerzeichnis(e, vorgabeGattungen)
	l := &testLeser{zeilen: &testZeilen{daten: [][]any{{f64(1), uint64(1), uint64(1)}}}, warte: make(chan struct{})}
	d := NeuerDienst(v, l, e)
	go d.Frage(context.Background(), Frage{Kennzahl: "mittel"})
	for l.n.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	_, err := d.Frage(context.Background(), Frage{Kennzahl: "halte"})
	close(l.warte)
	if err != ErrBelegt {
		t.Fatalf("zweite Abfrage bei gleichzeitig = 1: %v", err)
	}
}

func TestWerteStufen(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	v, _ := LadeVerzeichnis(e, vorgabeGattungen)
	d := NeuerDienst(v, &testLeser{zeilen: &testZeilen{}}, e)
	w, err := d.Werte(context.Background(), WerteFrage{Dimension: "wochentag", Suche: "tag"})
	if err != nil || len(w) != 6 { // alle außer Mittwoch
		t.Fatalf("Stufen mit „tag“: %v %v", w, err)
	}
	if _, err := d.Werte(context.Background(), WerteFrage{Dimension: "geheim"}); err == nil {
		t.Fatal("unbekannte Dimension")
	}
}

func TestDienstNaNUndLeer(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	v, _ := LadeVerzeichnis(e, vorgabeGattungen)
	nan := math.NaN()
	d := NeuerDienst(v, &testLeser{zeilen: &testZeilen{
		daten: [][]any{{"Hessen", &nan, uint64(10), uint64(0)}, {"Bayern", f64(4), uint64(500), uint64(500)}},
		summe: []any{"", f64(4), uint64(510), uint64(500)},
	}}, e)
	a, err := d.Frage(context.Background(), Frage{Kennzahl: "p90", Dimensionen: []string{"bundesland"}})
	if err != nil || a.Zellen[0].Wert != nil {
		t.Fatalf("NaN wird zu leer: %v %+v", err, a)
	}
	if _, err := json.Marshal(a); err != nil {
		t.Fatalf("Antwort muss als JSON gehen: %v", err)
	}
	leer := NeuerDienst(v, &testLeser{zeilen: &testZeilen{daten: [][]any{{(*float64)(nil), uint64(0), uint64(0)}}}}, e)
	a, _ = leer.Frage(context.Background(), Frage{Kennzahl: "echtzeitanteil"})
	if !strings.Contains(a.Kernsatz, "keine Halte") || !strings.Contains(strings.Join(a.Hinweise, " "), "Schreibweise") {
		t.Fatalf("ohne Halte: %q %v", a.Kernsatz, a.Hinweise)
	}
	if d, _ := v.Dimension("stunde"); !strings.Contains(d.Ausdruck, "' Uhr'") {
		t.Fatalf("Stunde mit Uhr: %s", d.Ausdruck)
	}
}

func TestKernsatzDeutsch(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	v, _ := LadeVerzeichnis(e, vorgabeGattungen)
	d := NeuerDienst(v, &testLeser{zeilen: &testZeilen{
		daten: [][]any{{"Werktag", f64(80.0), uint64(5000), uint64(4500)}, {"Wochenende", f64(95.0), uint64(50), uint64(50)}},
		summe: []any{"", f64(81.0), uint64(5050), uint64(4550)},
	}}, e)
	a, _ := d.Frage(context.Background(), Frage{Kennzahl: "puenktlichkeit", Dimensionen: []string{"werktag"}, Von: "2026-10-06", Bis: "2026-10-06"})
	if !strings.Contains(a.Kernsatz, "am 06.10.2026") || !strings.Contains(a.Hinweise[0], "1 Zelle hat") {
		t.Fatalf("deutsch: %q %v", a.Kernsatz, a.Hinweise)
	}
	a, _ = d.Frage(context.Background(), Frage{Kennzahl: "puenktlichkeit", Dimensionen: []string{"werktag"}, Von: "2026-10-01", Bis: "2026-10-06"})
	if !strings.Contains(a.Kernsatz, "vom 01.10.2026 bis 06.10.2026") {
		t.Fatalf("Zeitraum: %q", a.Kernsatz)
	}
}

func TestWerteMitBedingungenUndZusatz(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	v, _ := LadeVerzeichnis(e, vorgabeGattungen)
	l := &sqlLeser{regeln: []struct {
		teil   string
		zeilen [][]any
	}{{"IN (@gezeigt)", [][]any{{"Kassel Hauptbahnhof", "Hessen · 3 Linien"}}}, {" AS n FROM", [][]any{{"Kassel Hauptbahnhof", uint64(120)}}}}}
	d := NeuerDienst(v, l, e)
	d.jetzt = func() time.Time { return time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC) }
	w, err := d.Werte(context.Background(), WerteFrage{Dimension: "bahnhof", Suche: "Kassel",
		Frage: Frage{Filter: []Filter{{Dimension: "linie", Operator: "ist", Werte: []string{"RE4 · DB Regio NRW"}}}, Von: "2026-10-06", Bis: "2026-10-06"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(w) != 1 || w[0].Zusatz != "Hessen · 3 Linien" {
		t.Fatalf("Werte: %+v", w)
	}
	alle := strings.Join(l.sqls, " | ")
	for _, teil := range []string{"tag BETWEEN @von AND @bis", "IN (@f0)", "multiSearchFirstPositionCaseInsensitiveUTF8(w, @formen_0)", "AS z", "IN (@gezeigt)"} {
		if !strings.Contains(alle, teil) {
			t.Fatalf("fehlt %q in %s", teil, alle)
		}
	}
	if strings.Contains(l.sqls[0], "AS z") {
		t.Fatal("Zusatz gehört in die zweite Abfrage, nur für die gezeigten Werte")
	}
	if strings.Contains(alle, "RE4") {
		t.Fatal("Wert im SQL-Text")
	}
	// Bahnhof mit Linienfilter: alle Spalten (auch Gemeinde und Bundesland des Zusatzes) stehen in ankunft_bahnhof
	if !strings.Contains(l.sqls[0], "sum(halte) AS n FROM ankunft_bahnhof_aktuell") || !strings.Contains(l.sqls[len(l.sqls)-1], "FROM ankunft_bahnhof_aktuell") {
		t.Fatalf("verdichtete Tabelle erwartet: %s", alle)
	}
	// ohne Verdichtung (editor.verdichten = false) bleibt ankunft
	e.Verdichten = false
	l.sqls = nil
	if _, err := NeuerDienst(v, l, e).Werte(context.Background(), WerteFrage{Dimension: "bahnhof", Suche: "Kassel", Frage: Frage{Von: "2026-10-06", Bis: "2026-10-06"}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(l.sqls[0], "count() AS n FROM ankunft_aktuell WHERE") {
		t.Fatalf("ohne Verdichtung: %s", l.sqls[0])
	}
	if dim, _ := v.Dimension("linie"); !strings.Contains(dim.Ausdruck, "betreiber") || dim.Zusatz == "" {
		t.Fatalf("Linie mit Betreiber und Zusatz: %+v", dim)
	}
}

// sqlLeser liefert je Abfrage andere Zeilen: die erste passende Regel (Teil des SQL) gewinnt.
type sqlLeser struct {
	regeln []struct {
		teil   string
		zeilen [][]any
	}
	mu   sync.Mutex // Abfragen laufen nebeneinander (Dienst.nebeneinander)
	sqls []string
	par  [][]any // Parameter je Abfrage
}

func (l *sqlLeser) Zeilen(_ context.Context, _ *datenbank.Abfrage, sql string, par ...any) (driver.Rows, error) {
	l.mu.Lock()
	l.sqls = append(l.sqls, sql)
	l.par = append(l.par, par)
	l.mu.Unlock()
	for _, r := range l.regeln {
		if strings.Contains(sql, r.teil) {
			return &testZeilen{daten: r.zeilen}, nil
		}
	}
	return &testZeilen{}, nil
}

// Linien lassen sich über Halt und Gemeinde finden; jedes Wort muss passen; Grenze editor.suche_max_woerter.
func TestWerteSucheUeberHalte(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.SucheMaxWoerter = 2 // anderer Wert als die Vorgabe
	v, _ := LadeVerzeichnis(e, vorgabeGattungen)
	l := &sqlLeser{regeln: []struct {
		teil   string
		zeilen [][]any
	}{
		{"arraySort(x -> (-x.1, x.2)", [][]any{{"RE9 · cantus", "Kassel Hbf, Kassel-Wilhelmshöhe"}}}, // meistbefahrene Halte, bei Gleichstand nach Namen
		{" AS n FROM", [][]any{{"RE9 · cantus", uint64(900), "Hessen"}, {"RE Kassel-Express · DB", uint64(50), "Hessen"}}},
	}}
	d := NeuerDienst(v, l, e)
	d.jetzt = func() time.Time { return time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC) }
	w, err := d.Werte(context.Background(), WerteFrage{Dimension: "linie", Suche: "RE Kassel", Frage: Frage{Von: "2026-10-06", Bis: "2026-10-06"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(w) != 2 || w[0].Treffer != "Kassel Hbf, Kassel-Wilhelmshöhe" || w[1].Treffer != "" {
		t.Fatalf("Werte: %+v", w)
	}
	for _, teil := range []string{"@formen_0", "@formen_1", "@ort_1", "w IN (SELECT DISTINCT", "station_name", "gemeinde", "HAVING", "countIf(match(toString(gemeinde), @ort_1))", "DESC, n DESC"} {
		if !strings.Contains(l.sqls[0], teil) {
			t.Fatalf("fehlt %q in %s", teil, l.sqls[0])
		}
	}
	if strings.Contains(l.sqls[0], "Kassel") {
		t.Fatal("Suchtext im SQL-Text")
	}
	// Linie mit Suche über Halt und Gemeinde: ankunft_bahnhof; der Zusatz liest die Richtung und bleibt bei ankunft
	if !strings.Contains(l.sqls[0], "FROM ankunft_bahnhof_aktuell") || !strings.Contains(l.sqls[0], "SELECT DISTINCT toString(concat(linie, ' · ', betreiber)) FROM ankunft_bahnhof_aktuell") {
		t.Fatalf("verdichtete Tabelle erwartet: %s", l.sqls[0])
	}
	// Werte, dann Halte für den über einen Halt gefundenen Wert, dann der Zusatz der gezeigten Werte
	if len(l.sqls) != 3 {
		t.Fatalf("%d Abfragen", len(l.sqls))
	}
	if _, err := d.Werte(context.Background(), WerteFrage{Dimension: "linie", Suche: "RE Kassel Hbf"}); err == nil || !strings.Contains(err.Error(), "höchstens 2") {
		t.Fatalf("drei Wörter bei Grenze 2: %v", err)
	}
	// Bahnhöfe auch über die Gemeinde (seit 08.10.2026: „Stuttgart“ findet „Hauptbahnhof (tief)“), nie über Halte
	l.sqls = nil
	if _, err := d.Werte(context.Background(), WerteFrage{Dimension: "bahnhof", Suche: "Kassel Hbf", Frage: Frage{Von: "2026-10-06", Bis: "2026-10-06"}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(l.sqls[0], "match(toString(gemeinde), @ort_0)") || strings.Contains(l.sqls[0], "match(toString(station_name), @ort_") {
		t.Fatalf("Bahnhof sucht im Namen und in der Gemeinde: %s", l.sqls[0])
	}
}

// Halte zählen nur am Wortanfang.
func TestOrtMuster(t *testing.T) {
	m := regexp.MustCompile(ortMuster("kassel"))
	for text, soll := range map[string]bool{"Kassel Hbf": true, "Bad Wilhelmshöhe/Kassel": true, "Niederkassel Kirche": false, "KASSEL-Wilhelmshöhe": true} {
		if m.MatchString(text) != soll {
			t.Errorf("%q: %v", text, !soll)
		}
	}
	if regexp.MustCompile(ortMuster("re")).MatchString("Bonn Bundesrechnungshof") {
		t.Error("RE trifft Wortinneres")
	}
	if !regexp.MustCompile(ortMuster("a.b")).MatchString("x a.b") || regexp.MustCompile(ortMuster("a.b")).MatchString("axb") {
		t.Error("Sonderzeichen nicht maskiert")
	}
}

// ORDER BY darf keine Konstante enthalten: ClickHouse liest „0“ als Spaltennummer (08.10.2026: leere Suche nach Linie).
func TestWerteOhneKonstanteImOrderBy(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	v, _ := LadeVerzeichnis(e, vorgabeGattungen)
	l := &sqlLeser{}
	d := NeuerDienst(v, l, e)
	konstante := regexp.MustCompile(`(ORDER BY|,)\s*\(?[0-9]+\)?\s*(DESC|ASC|,|LIMIT)`)
	for _, wf := range []WerteFrage{{Dimension: "linie"}, {Dimension: "linie", Suche: "RE"}, {Dimension: "bahnhof"}, {Dimension: "bahnhof", Suche: "Köln"}} {
		wf.Frage = Frage{Von: "2026-10-06", Bis: "2026-10-06"}
		l.sqls = nil
		if _, err := d.Werte(context.Background(), wf); err != nil {
			t.Fatal(err)
		}
		i := strings.Index(l.sqls[0], "ORDER BY")
		if i < 0 || konstante.MatchString(l.sqls[0][i:]) {
			t.Fatalf("%+v: %s", wf, l.sqls[0])
		}
	}
}

// Wertung der Suche: ganzer Name ohne Leerzeichen zuerst, dann Namensanfang mit Vorrang, Wörter nur am Wortanfang.
func TestSucheWertung(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	v, _ := LadeVerzeichnis(e, vorgabeGattungen)
	d := NeuerDienst(v, &sqlLeser{}, e)
	s, _ := d.neueSuche(v.dimension["linie"], "RE 5")
	if s.kompakt() != "RE5" {
		t.Fatalf("kompakt: %q", s.kompakt())
	}
	w := s.namensWertung()
	for _, teil := range []string{"match(replaceAll(w, ' ', ''), @kompakt_genau) * 16", "@kompakt_anfang) * 8", "match(w, @vorrang) * 12", "match(w, @ort_1)"} {
		if !strings.Contains(w, teil) {
			t.Fatalf("Wertung ohne %q: %s", teil, w)
		}
	}
	if strings.Contains(w, "> 0)") {
		t.Fatalf("Wörter zählen nur am Wortanfang: %s", w)
	}
	s, _ = d.neueSuche(v.dimension["bahnhof"], "Stuttgart")
	if !strings.Contains(s.vorrangOrt(), "(match(w, @vorrang_ort) AND (countIf(match(toString(gemeinde), @ort_0)) > 0)) * 12") || !strings.Contains(s.reihenfolge("n DESC"), "@vorrang_ort") {
		t.Fatalf("Vorrang über den Ort fehlt: %s", s.reihenfolge("n DESC"))
	}
	e.SucheVorrang = "" // andere Einstellung: ohne Vorrang
	d = NeuerDienst(v, &sqlLeser{}, e)
	s, _ = d.neueSuche(v.dimension["bahnhof"], "Köln")
	if strings.Contains(s.namensWertung(), "@vorrang") {
		t.Fatal("leerer editor.suche_vorrang darf nicht werten")
	}
}

// Vorrang: Suchwort plus Zusatz, mit erlaubtem Vorsatz; der Ausdruck passt auf „S+U Berlin Hauptbahnhof“, nicht auf Haltestellen.
func TestSucheVorrangMuster(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	v, _ := LadeVerzeichnis(e, vorgabeGattungen)
	d := NeuerDienst(v, &sqlLeser{}, e)
	s, _ := d.neueSuche(v.dimension["bahnhof"], "Berlin")
	_, par := s.bedingung([]string{"1"}, "ankunft")
	muster := ""
	for _, p := range par {
		if n, ok := p.(driver.NamedValue); ok && n.Name == "vorrang" {
			muster = n.Value.(string)
		}
	}
	re := regexp.MustCompile(muster)
	for wert, soll := range map[string]bool{"S+U Berlin Hauptbahnhof": true, "Berlin Hbf": true, "Berlin, Prerower Platz": false, "Köln Breslauer Platz/Hbf": false} {
		if re.MatchString(wert) != soll {
			t.Errorf("%q mit %s: %v", wert, muster, !soll)
		}
	}
}

// Gleichwertige Schreibweisen: „Kassel Hbf“ findet „Kassel Hauptbahnhof“; die Liste kommt aus editor.suche_gleich.
func TestSucheGleich(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.SucheGleich = []string{"Hbf|Hauptbahnhof|Hauptbf"} // anderer Wert als die Vorgabe
	v, _ := LadeVerzeichnis(e, vorgabeGattungen)
	d := NeuerDienst(v, &sqlLeser{}, e)
	s, _ := d.neueSuche(v.dimension["bahnhof"], "Kassel hbf")
	if len(s.formen[1]) != 3 || s.formen[1][0] != "hbf" || !s.imNamen("Kassel Hauptbahnhof") || s.imNamen("Kassel Am Stern") {
		t.Fatalf("Formen: %v", s.formen)
	}
	bed, par := s.bedingung([]string{"1"}, "ankunft")
	if !strings.Contains(bed, "multiSearchAnyCaseInsensitiveUTF8(w, @formen_1)") {
		t.Fatalf("Bedingung: %s", bed)
	}
	for _, p := range par {
		if n, ok := p.(driver.NamedValue); ok && n.Name == "ort_1" && !regexp.MustCompile(n.Value.(string)).MatchString("Kassel Hauptbahnhof") {
			t.Fatalf("Ortsmuster ohne Formen: %s", n.Value)
		}
	}
	// Vorgabe: in kleineren Städten heißt der Hauptbahnhof „<Ort> Bahnhof“
	d = NeuerDienst(v, &sqlLeser{}, einstellungen.Vorgaben().Editor)
	s, _ = d.neueSuche(v.dimension["bahnhof"], "hbf Wismar")
	if !s.imNamen("Wismar Bahnhof") || s.imNamen("Wismar Lohberg") {
		t.Fatalf("Vorgabe, Formen: %v", s.formen)
	}
}

// Kürzel aus editor.such_kuerzel: „bv“ findet die BVG, der Wert steht vorn und trägt das Kürzel als Zusatz.
func TestWerteKuerzel(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.SuchKuerzel = []string{"betreiber|BVG|Berliner Verkehrsbetriebe", "verbund|Hauptstadt|Verkehrsverbund Berlin-Brandenburg (VBB)"}
	v, err := LadeVerzeichnis(e, vorgabeGattungen)
	if err != nil {
		t.Fatal(err)
	}
	l := &sqlLeser{regeln: []struct {
		teil   string
		zeilen [][]any
	}{{" AS n FROM", [][]any{{"Berliner Verkehrsbetriebe", uint64(900)}}}}}
	d := NeuerDienst(v, l, e)
	d.jetzt = func() time.Time { return time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC) }
	w, err := d.Werte(context.Background(), WerteFrage{Dimension: "betreiber", Suche: "bv", Frage: Frage{Von: "2026-10-06", Bis: "2026-10-06"}})
	if err != nil || len(w) != 1 || w[0].Zusatz != "BVG" {
		t.Fatalf("%v %+v", err, w)
	}
	if !strings.Contains(l.sqls[0], "OR w IN (@kuerzel_werte)") || !strings.Contains(l.sqls[0], "ORDER BY w IN (@kuerzel_werte) DESC") {
		t.Fatalf("Kürzel fehlt im SQL: %s", l.sqls[0])
	}
	// ohne passendes Kürzel bleibt das SQL wie vorher
	l.sqls = nil
	if _, err := d.Werte(context.Background(), WerteFrage{Dimension: "betreiber", Suche: "Rostock", Frage: Frage{Von: "2026-10-06", Bis: "2026-10-06"}}); err != nil || strings.Contains(l.sqls[0], "kuerzel") {
		t.Fatalf("%v %s", err, l.sqls[0])
	}
	// Stufen (Verbund): das Kürzel findet die Stufe
	w, err = d.Werte(context.Background(), WerteFrage{Dimension: "verbund", Suche: "Haupt"})
	if err != nil || len(w) != 1 || w[0].Wert != "Verkehrsverbund Berlin-Brandenburg (VBB)" || w[0].Zusatz != "Hauptstadt" {
		t.Fatalf("Verbund über Kürzel: %v %+v", err, w)
	}
	// unbekannte Dimension: verständlicher Fehler beim Laden
	e.SuchKuerzel = []string{"gibtsnicht|X|Y"}
	if _, err := LadeVerzeichnis(e, vorgabeGattungen); err == nil || !strings.Contains(err.Error(), "gibtsnicht") {
		t.Fatalf("unbekannte Dimension: %v", err)
	}
}

// stationenTest kennt den Marienplatz in zwei Städten.
type stationenTest struct{}

func (stationenTest) NamenZu(n string) []string {
	if n == "Marienplatz" {
		return []string{"Marienplatz", "Marienplatz (München)", "Marienplatz (Stuttgart)"}
	}
	return []string{n}
}

func (stationenTest) Beiwerk() uint64        { return 0 }
func (stationenTest) NamenStehen() bool      { return true }
func (stationenTest) MitLuecken(string) bool { return false }
func (stationenTest) StationenZu(n string) ([]string, []string) {
	if n == "Marienplatz (München)" {
		return []string{"Marienplatz"}, []string{"de:09162:2"}
	}
	return []string{n}, nil
}

// Ein Filter auf einen Halt nimmt die Namen aus den Fakten (#69): „Marienplatz“ aus einem alten Link meint alle Städte,
// der Name mit Stadt nur diese; im Fahrplan gilt der Name ohne Stadt und die Station.
func TestFilterGleichnamigeHalte(t *testing.T) {
	d, l := anlagenDienst(t, einstellungen.Vorgaben().Editor, regel{"SELECT version", [][]any{{"v1"}}})
	d.MitStationen(stationenTest{})
	for wert, w := range map[string]string{"Marienplatz": "[Marienplatz Marienplatz (München) Marienplatz (Stuttgart)]", "Marienplatz (München)": "[Marienplatz (München)]"} {
		_, par, _, _, err := d.v.bedingungen(Frage{Filter: []Filter{{"bahnhof", "ist", []string{wert}}}}, d.e, d.jetzt())
		if err != nil || !strings.Contains(fmt.Sprint(par), "{f0 "+w) {
			t.Errorf("Filter %s: %v %v, erwartet %s", wert, par, err, w)
		}
	}
	d.Verbindungen(context.Background(), Kartenfrage{Von: "2026-10-06", Bis: "2026-10-06", Filter: []Filter{{"bahnhof", "ist", []string{"Marienplatz (München)"}}}})
	for i, sql := range l.sqls {
		if strings.Contains(sql, "@halt_ids") {
			if par := fmt.Sprint(l.par[i]); !strings.Contains(par, "{halt_namen [Marienplatz]") || !strings.Contains(par, "{halt_ids [de:09162:2]") {
				t.Fatalf("Verbindungen: %s", par)
			}
			return
		}
	}
	t.Fatalf("Verbindungen ohne Abfrage der Halte im Fahrplan: %v", l.sqls)
}
