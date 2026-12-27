package rekonstruktion

import (
	"context"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
)

func TestBenenneNachGattung(t *testing.T) {
	p := &Fahrplan{Linien: []Linie{{Name: "62", Typ: 101}, {Name: "RB47", Typ: 106}, {Name: "4", Typ: 3}}}
	p.Fahrten = []Fahrt{{Linie: 0, Nummer: "554"}, {Linie: 0, Nummer: "2065"}, {Linie: 0, Nummer: "9"}, {Linie: 1, Nummer: "1097"}, {Linie: 2, Nummer: "554"}, {Linie: 0, Nummer: "556"}}
	for i := range p.Fahrten {
		p.Start, p.Ende = append(p.Start, int32(i)), append(p.Ende, int32(i+1))
		p.An, p.Ab = append(p.An, uhr(8, 0)), append(p.Ab, uhr(8, 0))
		p.Fahrten[i].Kalender = -1
	}
	g := map[string][]gattungTage{"554": {{Gattung: "ICE"}}, "556": {{Gattung: "ICE"}}, "2065": {{Gattung: "IC"}}, "1097": {{Gattung: "ICE"}}}
	if n := p.BenenneNachGattung(g); n != 3 {
		t.Fatalf("3 Fahrten erwartet, %d", n)
	}
	name := func(i int) string { return p.Linien[p.Fahrten[i].Linie].Name }
	if name(0) != "ICE 62" || name(1) != "IC 62" || name(2) != "62" || name(3) != "RB47" || name(4) != "4" || name(5) != "ICE 62" {
		t.Fatalf("Namen: %q %q %q %q %q %q", name(0), name(1), name(2), name(3), name(4), name(5))
	}
	if len(p.Linien) != 5 || p.Fahrten[0].Linie != p.Fahrten[5].Linie {
		t.Fatalf("je Linie und Gattung eine neue Linie: %+v", p.Linien)
	}
}

// Der Name eines Zugs hängt nicht daran, ob er in den letzten Tagen fuhr: Zuerst zählen die Tage, an denen die Fahrt selbst verkehrt,
// dann die jüngste bekannte Gattung der Nummer.
func TestGattungFuer(t *testing.T) {
	freitags := &Kalender{Tage: 1 << 4, Von: testTag - 60, Bis: testTag + 60}
	var freitag Datum
	for freitag = testTag; !freitags.Aktiv(freitag); freitag++ {
	}
	for name, f := range map[string]struct {
		k       *Kalender
		versatz Datum
		bekannt []gattungTage
		soll    string
	}{
		"vor Wochen, an einem eigenen Tag": {freitags, 0, []gattungTage{{"ICE", []Datum{freitag - 21}}}, "ICE"},
		"eigene Tage vor den jüngsten":     {freitags, 0, []gattungTage{{"IC", []Datum{freitag + 1, freitag + 2}}, {"ICE", []Datum{freitag - 14}}}, "ICE"},
		"die häufigere an eigenen Tagen":   {freitags, 0, []gattungTage{{"IC", []Datum{freitag}}, {"ICE", []Datum{freitag - 14, freitag - 7}}}, "ICE"},
		"nur andere Tage: die jüngste":     {freitags, 0, []gattungTage{{"IC", []Datum{freitag - 6}}, {"ICE", []Datum{freitag - 8, freitag - 9}}}, "IC"},
		"nach 24 Uhr":                      {freitags, 1, []gattungTage{{"IC", []Datum{freitag}}, {"NJ", []Datum{freitag - 6}}}, "NJ"},
		"ohne Kalender":                    {nil, 0, []gattungTage{{"ICE", []Datum{1}}, {"IC", []Datum{2}}}, "IC"},
		"unbekannt":                        {freitags, 0, nil, ""},
	} {
		if g := gattungFuer(f.k, f.versatz, f.bekannt); g != f.soll {
			t.Errorf("%s: %q statt %q", name, g, f.soll)
		}
	}
}

// Nur mit einem echten Server (FS_TEST_CLICKHOUSE): Ein ICE, der zuletzt vor drei Wochen fuhr, behält seinen Namen, und die Suche
// findet ihn darunter.
func TestZugNachWochenEcht(t *testing.T) {
	adresse := os.Getenv("FS_TEST_CLICKHOUSE")
	if adresse == "" {
		t.Skip("FS_TEST_CLICKHOUSE nicht gesetzt")
	}
	ctx := context.Background()
	es := einstellungen.Vorgaben().ClickHouse
	es.Adresse, es.Datenbank = adresse, "fahrtenschreiber_test_gattung"
	ch, err := datenbank.Verbinde(ctx, es, os.Getenv("FS_TEST_CLICKHOUSE_PASSWORT"))
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Schliesse()
	if err := ch.Loesche(ctx, "iris_plan", "eva >= 0"); err != nil {
		t.Fatal(err)
	}
	var zeilen [][]any
	for _, x := range []struct {
		vor               int
		nummer, kategorie string
	}{{21, "01525", "ICE"}, {21, "77", "RE"}, {1, "2206", "IC"}} {
		soll := time.Unix(testTag.Basis(time.UTC), 0).UTC()
		zeilen = append(zeilen, []any{(testTag - Datum(x.vor)).Zeit(), uint32(1), x.nummer, soll, x.kategorie, x.nummer, "", "", "", "", &soll, &soll, "", "", "", ""})
	}
	if err := ch.Schreibe(ctx, "iris_plan", zeilen); err != nil {
		t.Fatal(err)
	}
	g, err := CHQuelle{CH: ch}.IRISGattungen(ctx, einstellungen.Vorgaben().Auskunft.IRISGattungen)
	if err != nil || len(g) != 2 || !slices.Equal(g["1525"][0].Tage, []Datum{testTag - 21}) {
		t.Fatalf("Gattungen: %+v %v", g, err)
	}
	p := testPlan(t)
	p.Linien[0].Name, p.Linien[0].Betreiber, p.Fahrten[0].Nummer = "91", "DB Fernverkehr AG", "1525"
	p.Indexe(p.fahrtHash)
	p.BenenneNachGattung(g)
	a, err := NeueAuskunft(testEinstellungen(), &testQuelle{p: p}, NeueGeo("http://127.0.0.1:1", "", "test", time.Second), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 12, 0), 0) }
	if err := a.Aktualisiere(ctx); err != nil {
		t.Fatal(err)
	}
	if x, err := a.SucheZuege("ICE 1525", 5); err != nil || len(x) != 1 || x[0].Name != "ICE 1525" || !strings.HasPrefix(x[0].Fakten, "ICE 91 1525") {
		t.Errorf("Suche: %+v %v", x, err)
	}
	nummer, rest, _ := zugFrage("ICE 1525") // so sucht auch /api/v1/fahrt
	if !a.istZug(a.p, 0, nummer, rest) || a.zugname(a.p, 0) != "ICE 1525" {
		t.Errorf("die Fahrt heißt %q", a.zugname(a.p, 0))
	}
}
