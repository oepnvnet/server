package verarbeitung

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
)

// Schreibt die Zeilen aller Kontext-Parser in eine Testdatenbank und prüft so, dass die Go-Typen
// zu den Spalten passen. Läuft nur mit FS_TEST_CLICKHOUSE=host:port und FS_TEST_CLICKHOUSE_PASSWORT.
func TestKontextZeilenPassenZuClickHouse(t *testing.T) {
	adresse := os.Getenv("FS_TEST_CLICKHOUSE")
	if adresse == "" {
		t.Skip("FS_TEST_CLICKHOUSE nicht gesetzt")
	}
	aus := &sammler{}
	for _, f := range []struct {
		p             Parser
		quelle, strom string
		datei         string
	}{
		{NeuGBFS(), "callabike", cabSystem + "/vehicle_status", "gbfs3_vehicle_status.json"},
		{NeuGBFS(), "callabike", cabSystem + "/station_status", "gbfs3_station_status.json"},
		{NeuGBFS(), "callabike", cabSystem + "/station_information", "gbfs3_station_information.json"},
		{NeuAutobahn(), "autobahn", autobahnAPI + "A7/services/roadworks", "autobahn_roadworks.json"},
		{NeuAutobahn(), "autobahn", autobahnAPI + "A7/services/parking_lorry", "autobahn_parking_lorry.json"},
		{NeuDWD(), "dwd_warnungen", dwdStrom, "dwd_cap.zip"},
		{NeuSIRIFM(), "openstation_siri", siriStrom, "siri_fm.xml"},
		{NeuFaSta(), "fasta", "fasta", "fasta.json"},
		{NeuNeTEx(), "openstation_netex", netexStrom, "netex.xml"},
		{NeuDokument(), "stada", "stada", "fasta.json"},
	} {
		if err := f.p.Verarbeite(antwort(f.quelle, f.strom, testZeit, testdatei(t, f.datei)), aus); err != nil {
			t.Fatal(err)
		}
	}
	// Wegfall-Zeilen mit leeren Werten
	if err := NeuAutobahn().Verarbeite(antwort("autobahn", autobahnAPI+"A1/services/warning", testZeit, []byte(`{"warning":[]}`)), aus); err != nil {
		t.Fatal(err)
	}
	g := NeuGBFS()
	g.Verarbeite(antwort("callabike", cabSystem+"/vehicle_status", testZeit, testdatei(t, "gbfs3_vehicle_status.json")), &sammler{})
	g.Verarbeite(antwort("callabike", cabSystem+"/vehicle_status", testZeit, []byte(`{"data":{"vehicles":[]}}`)), aus)

	ctx := context.Background()
	e := einstellungen.Vorgaben().ClickHouse
	e.Adresse = adresse
	e.Datenbank = "fahrtenschreiber_test_verarbeitung"
	c, err := datenbank.Verbinde(ctx, e, os.Getenv("FS_TEST_CLICKHOUSE_PASSWORT"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Schliesse()
	beginn := time.Now()
	for tab, zeilen := range aus.z {
		if err := c.Schreibe(ctx, tab, zeilen); err != nil {
			t.Errorf("%s: %v", tab, err)
		}
		// noch einmal, wie nach einem Neustart: In Tabellen, die alles behalten, kommt keine dazu
		je := map[any][][]any{} // nach Quelle: Ein Bündel hat nur eine
		for _, z := range zeilen {
			je[z[0]] = append(je[z[0]], z)
		}
		for quelle, zeilen := range je {
			if n, err := c.SchreibeNeue(ctx, tab, zeilen, (&buendel{}).wievielte(tab, zeilen), beginn); err != nil || (tab != "dwd_warnung") != (n == uint64(len(zeilen))) {
				t.Errorf("%s: %d von %d Zeilen von %v standen schon da, %v", tab, n, len(zeilen), quelle, err)
			}
		}
	}
	for _, tab := range []string{"gbfs_fahrzeug", "gbfs_station_status", "gbfs_station", "autobahn_ereignis", "dwd_warnung", "anlage_status", "anlage", "netex_bahnhof", "dokument"} {
		if len(aus.z[tab]) == 0 {
			t.Errorf("keine Zeilen für %s", tab)
		}
	}
}
