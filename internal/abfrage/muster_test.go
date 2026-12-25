package abfrage

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

func TestUrsachenKatalog(t *testing.T) {
	u, err := LadeUrsachen()
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range u.Gruppen {
		for _, c := range g.Codes {
			if g.Satz == "" {
				t.Errorf("Gruppe %s ohne Satz", g.Schluessel)
			}
			if u.text[c] == "" {
				t.Errorf("Code %d der Gruppe %s hat keinen Text", c, g.Schluessel)
			}
		}
	}
}

// Ursachen: Codes werden zu Gruppen addiert, unbekannte landen unter „Sonstige Gründe“, Anteile summieren sich auf 100.
func TestUrsachen(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	v, _ := LadeVerzeichnis(e, vorgabeGattungen)
	l := &sqlLeser{regeln: []struct {
		teil   string
		zeilen [][]any
	}{{"iris_meldung", [][]any{{uint16(43), uint64(70)}, {uint16(45), uint64(10)}, {uint16(31), uint64(15)}, {uint16(999), uint64(5)}}}}}
	d := NeuerDienst(v, l, e)
	a, err := d.Ursachen(context.Background(), Musterfrage{Von: "2026-10-07"})
	if err != nil {
		t.Fatal(err)
	}
	if a.Nennung != 100 || len(a.Gruppen) != 3 || a.Gruppen[0].Schluessel != "andere_zuege" || a.Gruppen[0].Zuege != 80 || a.Gruppen[0].Anteil != 80 {
		t.Fatalf("Gruppen: %+v", a.Gruppen)
	}
	if last := a.Gruppen[2]; last.Schluessel != "sonstige" || last.Codes[0].Text != "Code 999" {
		t.Fatalf("Sonstige: %+v", last)
	}
	if !strings.Contains(l.sqls[0], "@zone") || strings.Contains(l.sqls[0], "2026") {
		t.Fatalf("SQL: %s", l.sqls[0])
	}
}

// Zeitraum: Form, Reihenfolge und Grenze editor.max_zeitraum_tage (anderer Wert als die Vorgabe).
func TestMusterZeitraum(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.MaxZeitraumTage = 3
	d := &Dienst{e: e}
	for _, f := range []Musterfrage{{Von: "gestern"}, {Von: "2026-10-07", Bis: "2026-10-01"}, {Von: "2026-10-01", Bis: "2026-10-07"}} {
		if _, _, err := d.musterZeitraum(f); err == nil {
			t.Errorf("%+v: Fehler erwartet", f)
		}
	}
	if von, bis, err := d.musterZeitraum(Musterfrage{Von: "2026-10-05", Bis: "2026-10-07"}); err != nil || von != "2026-10-05" || bis != "2026-10-07" {
		t.Fatalf("%s %s %v", von, bis, err)
	}
}

// Puffer: Minuten aus Sekunden, Prozent aus editor.puffer_prozent; ohne Bahnhof und ohne Daten eine Meldung mit nächstem Schritt.
func TestPufferAm(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.PufferProzent = 90
	v, _ := LadeVerzeichnis(e, vorgabeGattungen)
	l := &sqlLeser{regeln: []struct {
		teil   string
		zeilen [][]any
	}{{"quantilesExactIf", [][]any{{uint64(200), []float64{60, 300, 900}, uint64(4)}}}}}
	d := NeuerDienst(v, l, e)
	d.jetzt = func() time.Time { return time.Date(2026, 10, 8, 9, 0, 0, 0, time.UTC) }
	p, err := d.PufferAm(context.Background(), Musterfrage{Von: "2026-10-07", Bahnhof: "Köln Hbf"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Mitte != 1 || p.Puffer != 5 || p.Selten != 15 || p.Prozent != 90 || p.Ausfaelle != 4 {
		t.Fatalf("Puffer: %+v", p)
	}
	if _, err := d.PufferAm(context.Background(), Musterfrage{Von: "2026-10-07"}); err == nil || !strings.Contains(err.Error(), "Bahnhof fehlt") {
		t.Fatalf("ohne Bahnhof: %v", err)
	}
	l.regeln[0].zeilen = [][]any{{uint64(0), []float64{0, 0, 0}, uint64(0)}}
	if _, err := d.PufferAm(context.Background(), Musterfrage{Von: "2026-10-07", Bahnhof: "Nirgendwo"}); err == nil || !strings.Contains(err.Error(), "anderen Bahnhof") {
		t.Fatalf("ohne Daten: %v", err)
	}
}

// Mit Linie grenzt die Entstehung auf genau diese Linie ein (Ausdruck aus dem Verzeichnis), jedes Verkehrsmittel.
func TestEntstehungEinerLinie(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.MusterAnzahl = 4
	d, l := anlagenDienst(t, e, regel{"lagInFrame", [][]any{{"Köln Hbf", "Köln Messe/Deutz", 40.0, uint64(12), float32(6.95), float32(50.94), float32(6.97), float32(50.94)}}})
	a, err := d.Entstehung(context.Background(), Musterfrage{Von: "2026-10-07", Linie: "RE4 · DB Regio NRW"})
	if err != nil || len(a) != 1 || a[0].Nach != "Köln Messe/Deutz" {
		t.Fatalf("Entstehung: %v %+v", err, a)
	}
	if !strings.Contains(l.sqls[0], "(concat(linie, ' · ', betreiber)) = @linie") || strings.Contains(l.sqls[0], "verkehrsmittel IN") {
		t.Fatalf("SQL der Linie:\n%s", l.sqls[0])
	}
	if _, err := d.Entstehung(context.Background(), Musterfrage{Von: "2026-10-07"}); err != nil || !strings.Contains(l.sqls[len(l.sqls)-1], "verkehrsmittel IN (@vm)") {
		t.Fatalf("ohne Linie bleibt editor.muster_verkehrsmittel: %v", err)
	}
}

// Stürzt eine von mehreren Abfragen nebeneinander ab, bekommt die Anfrage einen Fehler, der Dienst läuft weiter, und alle Plätze sind frei.
func TestAbsturzNebeneinander(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	d := &Dienst{e: e, platz: make(chan struct{}, e.Gleichzeitig)}
	gut := func(context.Context) error { return nil }
	if err := d.nebeneinander(context.Background(), []func(context.Context) error{gut, func(context.Context) error { panic("kaputt") }, gut}); err == nil {
		t.Error("kein Fehler")
	}
	if len(d.platz) != 0 {
		t.Errorf("%d Plätze bleiben belegt", len(d.platz))
	}
}
