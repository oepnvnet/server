package rekonstruktion

import (
	"context"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
)

func TestOrdneFahrt(t *testing.T) {
	halte := map[uint64]int32{11: 0, 12: 1, 13: 2, 14: 3}
	h, s, an, ab, ok := ordneFahrt([]uint32{3, 1, 2, 2, 4}, []uint64{13, 11, 12, 12, 14},
		[]int32{ohneZeit, 100, ohneZeit, ohneZeit, 400}, []int32{ohneZeit, 110, ohneZeit, ohneZeit, 400}, halte)
	if !ok || !slices.Equal(h, []int32{0, 1, 2, 3}) || !slices.Equal(s, []uint32{1, 2, 3, 4}) {
		t.Fatalf("sortiert und ohne Doppel: %v %v %v", h, s, ok)
	}
	if an[1] != 206 || an[2] != 303 || ab[2] != 303 || ab[0] != 110 {
		t.Fatalf("aufgefüllte Zeiten: %v %v", an, ab)
	}
	if _, _, _, _, ok := ordneFahrt([]uint32{1, 2}, []uint64{11, 99}, []int32{1, 2}, []int32{1, 2}, halte); ok {
		t.Fatal("unbekannter Halt verwirft die Fahrt")
	}
	if _, _, _, _, ok := ordneFahrt([]uint32{1, 2}, []uint64{11, 12}, []int32{1, ohneZeit}, []int32{1, ohneZeit}, halte); ok {
		t.Fatal("ohne Zeit am letzten Halt wird verworfen")
	}
}

// Läuft nur mit FS_TEST_CLICKHOUSE=host:port und FS_TEST_CLICKHOUSE_PASSWORT (Datenbank fahrtenschreiber_test_rekonstruktion).
func TestCHQuelleEcht(t *testing.T) {
	adresse := os.Getenv("FS_TEST_CLICKHOUSE")
	if adresse == "" {
		t.Skip("FS_TEST_CLICKHOUSE nicht gesetzt")
	}
	ctx := context.Background()
	e := einstellungen.Vorgaben().ClickHouse
	e.Adresse, e.Datenbank = adresse, "fahrtenschreiber_test_rekonstruktion"
	ch, err := datenbank.Verbinde(ctx, e, os.Getenv("FS_TEST_CLICKHOUSE_PASSWORT"))
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Schliesse()
	q, v := "rk_test", "v1"
	fq, frt := "rk_fremd_gtfs", "rk_fremd_rt" // fremde Quelle mit eigenen IDs
	for _, tab := range []string{"gtfs_haltestelle", "gtfs_linie", "gtfs_kalender", "gtfs_kalender_ausnahme", "gtfs_fahrt", "gtfs_fahrtinhalt", "gtfs_version", "echtzeit_aenderung", "meldung"} {
		if err := ch.Loesche(ctx, tab, "quelle IN (?)", []string{q, fq, frt}); err != nil {
			t.Fatal(err)
		}
	}
	tag := time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC)
	z := datenbank.Zeilen{}
	z.Fuege("gtfs_haltestelle", q, v, "S", "Station", 52.0, 13.0, uint8(1), "", "")
	z.Fuege("gtfs_haltestelle", q, v, "A", "Anfang", 52.0, 13.0, uint8(0), "S", "1")
	z.Fuege("gtfs_haltestelle", q, v, "B", "Ende", 52.1, 13.0, uint8(0), "", "")
	z.Fuege("gtfs_linie", q, v, "L", "ag", "RE9", "", uint16(2))
	z.Fuege("gtfs_kalender", q, v, "werktags", uint8(0x1f), tag.AddDate(0, 0, -7), tag.AddDate(0, 0, 7))
	z.Fuege("gtfs_kalender_ausnahme", q, v, "nur", tag, uint8(1))
	// T1 und T3 teilen einen Inhalt
	z.Fuege("gtfs_fahrt", q, v, "T1", "L", "werktags", "Ende", "4711", uint8(0), uint64(11))
	z.Fuege("gtfs_fahrt", q, v, "T2", "L", "nur", "Ende", "", uint8(0), uint64(22))
	z.Fuege("gtfs_fahrt", q, v, "T3", "L", "werktags", "Ende", "", uint8(0), uint64(11))
	an, ab := int32(8*3600), int32(8*3600+60)
	z.Fuege("gtfs_fahrtinhalt", q, uint64(7), uint64(11), uint32(1), "A", &an, &ab)
	z.Fuege("gtfs_fahrtinhalt", q, uint64(7), uint64(11), uint32(1), "A", &an, &ab) // doppelt vor dem Zusammenführen
	an2 := int32(8*3600 + 600)
	z.Fuege("gtfs_fahrtinhalt", q, uint64(7), uint64(11), uint32(2), "B", &an2, (*int32)(nil))
	z.Fuege("gtfs_fahrtinhalt", q, uint64(7), uint64(22), uint32(1), "A", &an, &ab)
	z.Fuege("gtfs_fahrtinhalt", q, uint64(7), uint64(22), uint32(2), "B", &an2, &an2)
	z.Fuege("gtfs_fahrtinhalt", q, uint64(7), uint64(33), uint32(1), "A", &an, &ab) // Inhalt einer anderen Version
	// T4 eine Stunde später; die fremde Quelle kennt sie als F1 mit Halten X1, X2 (55 m versetzt)
	z.Fuege("gtfs_fahrt", q, v, "T4", "L", "werktags", "Ende", "", uint8(0), uint64(44))
	an4, ab4, an42 := an+3600, ab+3600, an2+3600
	z.Fuege("gtfs_fahrtinhalt", q, uint64(7), uint64(44), uint32(1), "A", &an4, &ab4)
	z.Fuege("gtfs_fahrtinhalt", q, uint64(7), uint64(44), uint32(2), "B", &an42, &an42)
	z.Fuege("gtfs_haltestelle", fq, "f1", "X1", "Anfang", 52.0005, 13.0, uint8(0), "", "")
	z.Fuege("gtfs_haltestelle", fq, "f1", "X2", "Ende", 52.1005, 13.0, uint8(0), "", "")
	z.Fuege("gtfs_linie", fq, "f1", "FL", "fa", "RE 9", "", uint16(2))
	z.Fuege("gtfs_fahrt", fq, "f1", "F1", "FL", "x", "", "", uint8(0), uint64(99))
	z.Fuege("gtfs_fahrtinhalt", fq, uint64(9), uint64(99), uint32(10), "X1", &an4, &ab4)
	z.Fuege("gtfs_fahrtinhalt", fq, uint64(9), uint64(99), uint32(20), "X2", &an42, &an42)
	z.Fuege("gtfs_version", fq, "https://fremd.example/gtfs.zip", "f1", tag, "", uint64(1))
	z.Fuege("gtfs_version", q, "url", v, tag, "", uint64(1))
	zone, _ := time.LoadLocation("Europe/Berlin")
	basis := DatumAus(tag).Basis(zone)
	abgerufen := time.Unix(basis+7*3600, 0).UTC()
	ist := time.Unix(basis+int64(an2)+180, 0).UTC()
	feed := abgerufen
	z.Fuege("echtzeit_aenderung", q, abgerufen, feed, tag, "T1", "L", uint32(2), "B", &ist, (*int32)(nil), (*time.Time)(nil), (*int32)(nil), uint8(0), uint8(0))
	ist4, verspaetung4 := time.Unix(basis+int64(an42)+120, 0).UTC(), int32(120)
	z.Fuege("echtzeit_aenderung", frt, abgerufen, feed, tag, "F1", "FL", uint32(20), "X2", &ist4, &verspaetung4, (*time.Time)(nil), (*int32)(nil), uint8(0), uint8(0))
	z.Fuege("meldung", q, "m1", abgerufen, &abgerufen, (*time.Time)(nil), uint16(1), uint16(2), "Bauarbeiten", "Text", []string{"L"}, []string{}, []string{})
	for tab, zeilen := range z {
		if err := ch.Schreibe(ctx, tab, zeilen); err != nil {
			t.Fatalf("%s: %v", tab, err)
		}
	}
	quelle := CHQuelle{CH: ch}
	if ver, err := quelle.NeuesteVersion(ctx, q); err != nil || ver != v {
		t.Fatalf("Version: %q %v", ver, err)
	}
	// Neuaufbau alter Fakten: mit FahrplanStand gilt die Version, die an diesem Tag die neueste war
	if err := ch.Schreibe(ctx, "gtfs_version", [][]any{{q, "url", "spaeter", tag.AddDate(0, 0, 7), "", uint64(1)}}); err != nil {
		t.Fatal(err)
	}
	for stand, soll := range map[time.Time]string{{}: "spaeter", tag: v, tag.AddDate(0, 0, 6): v, tag.AddDate(0, 0, 7): "spaeter"} {
		if ver, err := (CHQuelle{CH: ch, FahrplanStand: stand}).NeuesteVersion(ctx, q); err != nil || ver != soll {
			t.Fatalf("Version am %s: %q statt %q, %v", stand.Format(time.DateOnly), ver, soll, err)
		}
	}
	if _, err := (CHQuelle{CH: ch, FahrplanStand: tag.AddDate(0, 0, -1)}).NeuesteVersion(ctx, q); err == nil {
		t.Fatal("vor der ersten Version muss ein Fehler kommen")
	}
	p, err := quelle.LadeFahrplan(ctx, q, v, zone)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Fahrten) != 4 || len(p.Halte) != 3 || p.Halte[p.HaltNach["A"]].Station != p.HaltNach["S"] || len(p.Aktiv(DatumAus(tag))) != 4 || len(p.Aktiv(DatumAus(tag.AddDate(0, 0, 1)))) != 3 {
		t.Fatalf("Fahrplan: %d Fahrten, %d Halte, aktiv %d", len(p.Fahrten), len(p.Halte), len(p.Aktiv(DatumAus(tag))))
	}
	zl := NeueZeitleiste(DatumAus(tag))
	plan := Echtzeitplan{Quellen: []Echtzeitquelle{{Name: q, Direkt: true}, {Name: frt, Halte: fq, Fahrten: fq}}}
	if plan.Regeln, err = vorgabeRegeln(); err != nil {
		t.Fatal(err)
	}
	if err := quelle.LadeEchtzeit(ctx, p, zl, plan); err != nil {
		t.Fatal(err)
	}
	f := int32(slices.IndexFunc(p.Fahrten, func(x Fahrt) bool { return x.ID == "T1" }))
	var l Lage
	zl.Lage(p, f, basis, Ist, &l)
	if !l.Echtzeit || l.An[1] != basis+int64(an2)+180 {
		t.Fatalf("Echtzeit T1: %v %v", l.Echtzeit, l.An)
	}
	if err := quelle.LadeEchtzeit(ctx, p, zl, plan); err != nil {
		t.Fatal(err)
	}
	sf, err := quelle.SollFahrten(ctx, fq, []string{"RE 9"}, func(f *FremdeFahrt) bool { return erstesAb(f) == ab4 })
	if err != nil || len(sf) != 1 || len(sf[0].Halte) != 2 || sf[0].Halte[1].StopID != "X2" || sf[0].Linie != "RE 9" {
		t.Fatalf("Sollfahrten: %+v %v", sf, err)
	}
	// ein Stand vor der ersten Fassung nimmt die früheste, wie bei den Halten (FremdeHalte)
	if sf, err := (CHQuelle{CH: ch, FahrplanStand: tag.AddDate(0, 0, -60)}).SollFahrten(ctx, fq, []string{"RE 9"}, func(*FremdeFahrt) bool { return true }); err != nil || len(sf) == 0 {
		t.Fatalf("Sollfahrten vor der ersten Fassung: %+v %v", sf, err)
	}
	if n, _ := zl.Umfang(); n != 2 {
		t.Fatalf("Nachladen verdoppelt: %d", n)
	}
	f4 := int32(slices.IndexFunc(p.Fahrten, func(x Fahrt) bool { return x.ID == "T4" }))
	zl.Lage(p, f4, basis, Ist, &l)
	if zl.QuelleVon(f4) != frt || !l.Echtzeit || l.An[1] != basis+int64(an42)+120 || zl.Zuordnung()[frt].Zugeordnet != 1 {
		t.Fatalf("fremde Echtzeit T4: Quelle %q, %v %v, Zuordnung %+v", zl.QuelleVon(f4), l.Echtzeit, l.An, zl.Zuordnung())
	}
	// zwei Stände in derselben Sekunde: der spätere gilt
	for _, fertig := range []bool{false, true} {
		if err := quelle.SetzeFaktenStand(ctx, DatumAus(tag), "q v1", 1000, fertig, 7); err != nil {
			t.Fatal(err)
		}
	}
	if s, err := quelle.FaktenStand(ctx, DatumAus(tag)); err != nil || s != (FaktenStand{1000, true, "q v1", 7, 0}) {
		t.Fatalf("Stand der Fakten: %+v %v", s, err)
	}
	m, err := quelle.Meldungen(ctx, []string{q}, []string{"T1"}, []string{"L"}, abgerufen, abgerufen.Add(time.Hour))
	if err != nil || len(m) != 1 || m[0].Kopf != "Bauarbeiten" {
		t.Fatalf("Meldungen: %v %v", m, err)
	}
	// Neuaufbau: Halte der Ersatzfahrten kommen aus der Fassung, aus der auch die Fahrten kommen; X2 liegt später woanders
	for tab, zeile := range map[string][]any{"gtfs_haltestelle": {fq, "f2", "X2", "Ende", 48.0, 11.0, uint8(0), "", ""},
		"gtfs_version": {fq, "https://fremd.example/gtfs.zip", "f2", tag.AddDate(0, 0, 7), "", uint64(1)}} {
		if err := ch.Schreibe(ctx, tab, [][]any{zeile}); err != nil {
			t.Fatal(err)
		}
	}
	for stand, soll := range map[time.Time]float64{{}: 48, tag: 52.1005} {
		h, err := (CHQuelle{CH: ch, FahrplanStand: stand}).FremdeHalte(ctx, fq, []string{"X2"}, time.Time{})
		if err != nil || len(h) != 1 || h[0].Lat != soll {
			t.Fatalf("Halt X2 mit Fahrplan vom %s: %+v %v, Breite %v erwartet", stand.Format(time.DateOnly), h, err, soll)
		}
	}
}

// Echtzeit eines Tages, an dem ein älterer Fahrplan galt (#19): Die Fahrten heißen im neuen anders und finden ihre
// Nachfolgerin über denselben Inhalt; verschiedene Fahrten gleichen Inhalts trennt die Nummer, andere Linien bleiben fremd.
func TestNachfolgerEcht(t *testing.T) {
	adresse := os.Getenv("FS_TEST_CLICKHOUSE")
	if adresse == "" {
		t.Skip("FS_TEST_CLICKHOUSE nicht gesetzt")
	}
	ctx := context.Background()
	e := einstellungen.Vorgaben().ClickHouse
	e.Adresse, e.Datenbank = adresse, "fahrtenschreiber_test_nachfolger" // eigene Datenbank
	ch, err := datenbank.Verbinde(ctx, e, os.Getenv("FS_TEST_CLICKHOUSE_PASSWORT"))
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Schliesse()
	const q, rt = "plan", "plan_rt"
	for _, tab := range []string{"gtfs_haltestelle", "gtfs_linie", "gtfs_kalender", "gtfs_fahrt", "gtfs_fahrtinhalt", "gtfs_version", "echtzeit_aenderung"} {
		if err := ch.Loesche(ctx, tab, "quelle IN (?)", []string{q, rt}); err != nil {
			t.Fatal(err)
		}
	}
	tag := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	an := []int32{8 * 3600, 8*3600 + 600, 9 * 3600, 9*3600 + 600}
	z := datenbank.Zeilen{}
	z.Fuege("gtfs_version", q, "url", "alt", tag.AddDate(0, 0, -5), "", uint64(1))
	z.Fuege("gtfs_version", q, "url", "neu", tag.AddDate(0, 0, 2), "", uint64(1))
	for _, v := range []string{"alt", "neu"} {
		z.Fuege("gtfs_haltestelle", q, v, "A", "Anfang", 52.0, 13.0, uint8(0), "", "")
		z.Fuege("gtfs_haltestelle", q, v, "B", "Ende", 52.1, 13.0, uint8(0), "", "")
		z.Fuege("gtfs_linie", q, v, "L", "ag", "19", "", uint16(2))
		z.Fuege("gtfs_linie", q, v, "M", "ag", "7", "", uint16(2))
		z.Fuege("gtfs_kalender", q, v, "k", uint8(0x7f), tag.AddDate(0, 0, -7), tag.AddDate(0, 0, 30))
		z.Fuege("gtfs_kalender", q, v, "spaeter", uint8(0x7f), tag.AddDate(0, 0, 5), tag.AddDate(0, 0, 30))
	}
	for i, inhalt := range []uint64{11, 22} {
		z.Fuege("gtfs_fahrtinhalt", q, uint64(1), inhalt, uint32(1), "A", &an[2*i], &an[2*i])
		z.Fuege("gtfs_fahrtinhalt", q, uint64(1), inhalt, uint32(2), "B", &an[2*i+1], &an[2*i+1])
	}
	fahrt := func(v, id, linie, kalender, nummer string, inhalt uint64) {
		z.Fuege("gtfs_fahrt", q, v, id, linie, kalender, "Ende", nummer, uint8(0), inhalt)
	}
	fahrt("alt", "bleibt", "L", "k", "1", 22)
	fahrt("alt", "a556", "L", "k", "556", 11)
	fahrt("alt", "a558", "L", "k", "558", 11)
	fahrt("alt", "a7", "M", "k", "7", 22)
	fahrt("alt", "a9 entfallen", "L", "k", "9", 22) // gleicher Inhalt wie „bleibt“, die im neuen Fahrplan ihre ID behält
	fahrt("alt", "still", "M", "k", "3", 22)
	fahrt("neu", "still", "M", "k", "3", 22) // ohne Echtzeit: Die von a7 gehört ihr nicht
	fahrt("neu", "bleibt", "L", "k", "1", 22)
	fahrt("neu", "n558", "L", "k", "558", 11)
	fahrt("neu", "n556", "L", "k", "556", 11)
	fahrt("neu", "n556 ab Weihnachten", "L", "spaeter", "556", 11)
	abgerufen := time.Date(2026, 12, 18, 7, 0, 0, 0, time.UTC)
	basis := DatumAus(tag).Basis(time.UTC)
	for i, id := range []string{"bleibt", "a556", "a558", "a7", "a9 entfallen"} {
		ist := time.Unix(basis+int64(an[1])+int64(i+1)*60, 0).UTC()
		if id == "bleibt" || id == "a7" || id == "a9 entfallen" {
			ist = time.Unix(basis+int64(an[3])+int64(i+1)*60, 0).UTC()
		}
		z.Fuege("echtzeit_aenderung", rt, abgerufen, abgerufen, tag, id, "L", uint32(2), "B", &ist, (*int32)(nil), (*time.Time)(nil), (*int32)(nil), uint8(0), uint8(0))
	}
	for tab, zeilen := range z {
		if err := ch.Schreibe(ctx, tab, zeilen); err != nil {
			t.Fatalf("%s: %v", tab, err)
		}
	}
	quelle := CHQuelle{CH: ch}
	lade := func(version string, d time.Time) string {
		p, err := quelle.LadeFahrplan(ctx, q, version, time.UTC)
		if err != nil {
			t.Fatal(err)
		}
		p.BenenneNachGattung(map[string][]gattungTage{"556": {{Gattung: "ICE"}}}) // Linie 19 heißt im geladenen Fahrplan „ICE 19“
		zl := NeueZeitleiste(DatumAus(d))
		if err := quelle.LadeEchtzeit(ctx, p, zl, Echtzeitplan{Quellen: []Echtzeitquelle{{Name: rt, Direkt: true}}}); err != nil {
			t.Fatal(err)
		}
		plus := map[string]int64{}
		var l Lage
		for f := range p.Fahrten {
			if zl.Lage(p, int32(f), zl.Datum.Basis(p.Zone), Ist, &l); l.Echtzeit {
				plus[p.Fahrten[f].ID] = (l.An[1] - zl.Datum.Basis(p.Zone) - int64(p.An[p.Start[f]+1])) / 60
			}
		}
		_, unpassend := zl.Umfang()
		return fmt.Sprint(plus, " unpassend ", unpassend)
	}
	if s := lade("neu", tag); s != "map[bleibt:1 n556:2 n558:3] unpassend 2" {
		t.Errorf("alter Tag, neuer Fahrplan: %s", s)
	}
	if s := lade("alt", tag); s != "map[a556:2 a558:3 a7:4 a9 entfallen:5 bleibt:1] unpassend 0" {
		t.Errorf("Fahrplan des Tages: %s", s)
	}
}

// Nach jedem Laden am Stück liest ein Tag überlappend. Die Zähler sagen danach dasselbe wie bei einem, der alles auf einmal las (#212).
// Läuft nur mit FS_TEST_CLICKHOUSE.
func TestZaehlerZaehlenEinmalEcht(t *testing.T) {
	adresse := os.Getenv("FS_TEST_CLICKHOUSE")
	if adresse == "" {
		t.Skip("FS_TEST_CLICKHOUSE nicht gesetzt")
	}
	ctx := context.Background()
	e := einstellungen.Vorgaben()
	e.ClickHouse.Adresse, e.ClickHouse.Datenbank = adresse, "fahrtenschreiber_test_zaehler"
	ch, err := datenbank.Verbinde(ctx, e.ClickHouse, os.Getenv("FS_TEST_CLICKHOUSE_PASSWORT"))
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Schliesse()
	for _, tab := range []string{"echtzeit_aenderung", "iris_plan", "iris_aenderung"} {
		if err := ch.Loesche(ctx, tab, "1"); err != nil {
			t.Fatal(err)
		}
	}
	p := testPlan(t)
	p.Fahrten[0].Nummer = "101"
	hashes := slices.Clone(p.fahrtHash)
	rows, err := ch.Zeilen(ctx, abfrageFahrtStatus, "SELECT cityHash64('F1')")
	if err != nil || !rows.Next() || rows.Scan(&hashes[0]) != nil {
		t.Fatal("Hash", err)
	}
	rows.Close()
	p.Indexe(hashes)
	tag := testTag.Zeit()
	um := func(h, m int) time.Time { return time.Unix(zeit(p, h, m), 0).UTC() }
	schreibe := func(tab string, z ...[]any) {
		t.Helper()
		if err := ch.Schreibe(ctx, tab, z); err != nil {
			t.Fatal(err)
		}
	}
	ist := um(8, 5)
	halt := func(quelle string, t time.Time, trip string, seq uint32) []any {
		return []any{quelle, t, t, tag, trip, "", seq, "", &ist, (*int32)(nil), &ist, (*int32)(nil), uint8(0), uint8(0)}
	}
	plan := func(t time.Time, id, nummer string) []any {
		soll := um(8, 0)
		return []any{tag, uint32(1), id, t, "RE", nummer, "", "", "", "", (*time.Time)(nil), &soll, "", "", "", ""}
	}
	meldung := func(t time.Time, id string) []any {
		return []any{tag, uint32(1), id, t, "dp", &ist, "", "", (*time.Time)(nil), "", ""}
	}
	plaene := Echtzeitplan{Quellen: []Echtzeitquelle{{Name: "eins", Direkt: true}, {Name: "zwei", Direkt: true}, {Name: "iris", IRIS: true, Klassen: e.Auskunft.IRISEchtzeitKlassen}}}
	quelle := CHQuelle{CH: ch}
	lade := func(z *Zeitleiste) string {
		t.Helper()
		if err := quelle.LadeEchtzeit(ctx, p, z, plaene); err != nil {
			t.Fatal(err)
		}
		_, unpassend := z.Umfang()
		return fmt.Sprint(unpassend, z.OhneHalt(), z.Verdraengt(), z.IRISZuordnung())
	}
	seq := p.Seq[p.Start[0]]
	for i, h := range []int{6, 7} {
		schreibe("echtzeit_aenderung", halt("eins", um(h, 0), "F1", seq), halt("eins", um(h, 1), "F1", 99), halt("eins", um(h, 2), "unbekannt", 1), halt("zwei", um(h, 3), "F1", seq))
		schreibe("iris_aenderung", meldung(um(h, 4), "a"), meldung(um(h, 4), "b"), meldung(um(h, 4), "spaet"))
		if i == 0 {
			schreibe("iris_plan", plan(um(5, 0), "a", "101"), plan(um(5, 0), "b", "999"))
		}
	}
	z := NeueZeitleiste(testTag)
	lade(z)
	for i := range 3 {
		if i == 1 { // Neues kommt dazu, auch ein Plan zu Meldungen, die schon da waren
			schreibe("echtzeit_aenderung", halt("eins", um(7, 31), "F1", 99), halt("zwei", um(7, 33), "F1", seq))
			schreibe("iris_plan", plan(um(7, 32), "spaet", "101"))
		}
		z.setzeZurueck(map[string]uint32{"eins": uint32(um(6, 0).Unix()), "zwei": uint32(um(6, 0).Unix()), "iris": uint32(um(6, 0).Unix())})
		if ist, soll := lade(z), lade(NeueZeitleiste(testTag)); ist != soll {
			t.Fatalf("nach %d-mal Überlappen: %s, am Stück %s", i+1, ist, soll)
		}
	}
	if s := lade(NeueZeitleiste(testTag)); s != "5 map[eins:3 iris:0 zwei:0] map[zwei:3] {4 0 2}" {
		t.Fatalf("am Stück: %s", s)
	}
}
