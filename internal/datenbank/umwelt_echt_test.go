package datenbank_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/umwelt"
)

var abfrageTestZelle = datenbank.Benenne("test_radolan_zelle")

// Die Rasterzelle in SQL (Abfragen über Halte) und in Go (Verarbeiter, Tests) muss für jeden Ort dieselbe sein.
func TestRadolanZelleSQLGleichGo(t *testing.T) {
	adresse := os.Getenv("FS_TEST_CLICKHOUSE")
	if adresse == "" {
		t.Skip("FS_TEST_CLICKHOUSE nicht gesetzt")
	}
	e := einstellungen.Vorgaben().ClickHouse
	e.Adresse, e.Datenbank = adresse, "fahrtenschreiber_test_datenbank"
	c, err := datenbank.Verbinde(context.Background(), e, os.Getenv("FS_TEST_CLICKHOUSE_PASSWORT"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Schliesse()
	orte := [][2]float64{{51.3183, 9.4893}, {48.1402, 11.5600}, {53.5530, 10.0069}, {47.4210, 10.9850}, {54.9080, 8.3100}, {50.9413, 6.9583}, {40, 10}}
	var werte []string
	for _, o := range orte {
		werte = append(werte, fmt.Sprintf("(%g, %g)", o[0], o[1]))
	}
	sql := "SELECT toUInt32(" + datenbank.RadolanZelleSQL + ") FROM values('lat Float64, lon Float64', " + strings.Join(werte, ", ") + ")"
	rows, err := c.Zeilen(context.Background(), abfrageTestZelle, sql)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for i := 0; rows.Next(); i++ {
		var z uint32
		if err := rows.Scan(&z); err != nil {
			t.Fatal(err)
		}
		g, ok := umwelt.RadolanZelle(orte[i][0], orte[i][1])
		if !ok {
			g = 4294967295
		}
		if int(z) != g {
			t.Errorf("%v: SQL %d, Go %d", orte[i], z, g)
		}
	}
}
