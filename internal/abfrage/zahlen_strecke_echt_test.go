package abfrage

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
)

// Strecke je Gattung, Pünktlichkeit nach Länge und nach Drittel der Fahrt. Zwei ICE zu 600 km (einer fällt ganz aus:
// zählt geplant, nicht gefahren), zwei Busse zu 4 und 6 km (der zweite ohne Echtzeit), ein Bus, den der Fahrplan
// nicht kennt (ohne Länge). Läuft nur mit FS_TEST_CLICKHOUSE und FS_TEST_CLICKHOUSE_PASSWORT.
var abfrageTestHash = datenbank.Benenne("test_hash")

func TestZahlenStreckeEcht(t *testing.T) {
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
	tag := time.Date(2031, 7, 1, 0, 0, 0, 0, time.UTC)
	if err := ch.LoescheAnkunftTag(ctx, tag); err != nil {
		t.Fatal(err)
	}
	var zeilen [][]any
	fahrt := func(id, linie string, verspaetung []int32, status string, echtzeit uint8) {
		for pos, v := range verspaetung {
			soll := tag.Add(time.Duration(8*60+pos*10) * time.Minute)
			ist := soll.Add(time.Duration(v) * time.Second)
			zeilen = append(zeilen, []any{tag, id, uint16(pos), soll, &ist, v, status, echtzeit, (*int32)(nil),
				uint8(10), uint16(600), uint8(2), linie, "", "Ziel", "zug", uint16(2), "Test", "S", "Halt", "Halt", float32(50), float32(9),
				"Hessen", "test", tag.Add(30 * time.Hour), "test", "delfi_original_rt", "", "", "", "", "", "", "", "", ""})
		}
	}
	fahrt("zs-i1", "ICE 1", []int32{0, 120, 600}, "gefahren", 1)
	fahrt("zs-i2", "ICE 1", []int32{0, 0, 0}, "ausgefallen", 1)
	fahrt("zs-b1", "Bus 7", []int32{0, 0, 0, 400}, "gefahren", 1)
	fahrt("zs-b2", "Bus 7", []int32{0, 0, 0, 0}, "ohne_echtzeit", 0)
	fahrt("zs-x1", "Bus 7", []int32{0, 0, 0, 0}, "gefahren", 1)
	if err := ch.Schreibe(ctx, "ankunft", zeilen); err != nil {
		t.Fatal(err)
	}
	// Längen wie aus der Auskunft, über den Hash der trip_id wie in ClickHouse
	laenge := map[string][3]float64{"zs-i1": {600000, 590000, 3 * 3600}, "zs-i2": {600000, 590000, 3 * 3600}, "zs-b1": {4000, 3000, 1200}, "zs-b2": {6000, 0, 1200}}
	nachHash := map[uint64][3]float64{}
	for id, l := range laenge {
		rows, err := ch.Zeilen(ctx, abfrageTestHash, fmt.Sprintf("SELECT cityHash64('%s')", id))
		if err != nil {
			t.Fatal(err)
		}
		var h uint64
		rows.Next()
		rows.Scan(&h)
		rows.Close()
		nachHash[h] = l
	}
	if err := ch.GleicheAktuelleAb(ctx); err != nil { // Auswertungen lesen die aktuellen Tabellen
		t.Fatal(err)
	}
	e := einstellungen.Vorgaben().Editor
	v, _ := LadeVerzeichnis(e, vorgabeGattungen)
	d := NeuerDienst(v, ch, e)
	d.MitStrecken(func() bool { return true }, func(h uint64) (float64, float64, int32, bool) {
		l, ok := nachHash[h]
		return l[0], l[1], int32(l[2]), ok
	})
	z := &Zahlen{Gattungen: []ZahlenGattung{{Gattung: "ICE 1"}, {Gattung: "Bus 7"}}}
	par := []any{clickhouse.Named("tag", "2031-07-01"), clickhouse.Named("toleranz", 300), clickhouse.Named("toleranz_min", 5)}
	fahrten, err := d.zahlenFahrten(ctx, &Dimension{Ausdruck: "linie", Spalten: []string{"linie"}}, par)
	if err != nil || !fahrten.vollstaendig {
		t.Fatal(fahrten, err)
	}
	fahrten.ergaenze(z)
	if z.Drittel, err = d.zahlenDrittel(ctx, par); err != nil {
		t.Fatal(err)
	}
	ice, bus := z.Gattungen[0], z.Gattungen[1]
	wert := func(x *float64) any {
		if x == nil {
			return nil
		}
		return *x
	}
	for _, f := range []struct {
		name string
		ist  any
		soll any
	}{
		{"ICE km geplant", wert(ice.KmGeplant), 1200.0}, {"ICE km gefahren", wert(ice.KmGefahren), 600.0},
		{"ICE Median", wert(ice.FahrtKmMedian), 600.0}, {"ICE Halteabstand", wert(ice.HaltAbstandKm), 300.0},
		{"ICE Tempo", wert(ice.TempoKmh), 200.0}, {"ICE Weganteil", wert(ice.KmWegAnteil), 98.3},
		{"Bus km", wert(bus.KmGeplant), 10.0}, {"Bus km gefahren", wert(bus.KmGefahren), 10.0}, {"Bus Mittel", wert(bus.FahrtKmMittel), 5.0},
		{"Bus Halteabstand", wert(bus.HaltAbstandKm), 1.67}, {"Bus Tempo", wert(bus.TempoKmh), 15.0}, {"Bus Weganteil", wert(bus.KmWegAnteil), 30.0},
		{"Bus Fahrten mit Strecke", bus.FahrtenMitStrecke, uint64(2)},
	} {
		if f.ist != f.soll {
			t.Errorf("%s: %v, erwartet %v", f.name, f.ist, f.soll)
		}
	}
	s := z.LaengenStufen
	if len(s) != 5 || s[0].Fahrten != 1 || wert(s[0].Puenktlichkeit) != 75.0 || s[1].Fahrten != 1 || s[1].Puenktlichkeit != nil ||
		s[4].Fahrten != 2 || s[4].MitEchtzeit != 6 || wert(s[4].Puenktlichkeit) != 33.3 || s[4].BisKm != nil || s[4].VonKm != 150 {
		t.Errorf("Stufen: %s", zeige(s))
	}
	dr := z.Drittel
	if len(dr) != 3 || dr[0].Drittel != "anfang" || dr[0].MitEchtzeit != 6 || wert(dr[0].Puenktlichkeit) != 83.3 ||
		wert(dr[1].Puenktlichkeit) != 75.0 || dr[2].Drittel != "ende" || wert(dr[2].Puenktlichkeit) != 25.0 {
		t.Errorf("Drittel: %s", zeige(dr))
	}
}
