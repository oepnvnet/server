package verarbeitung

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

type loeschProtokoll struct {
	tabellen []string
	stand    string
}

func (l *loeschProtokoll) Loesche(_ context.Context, tabelle, bedingung string, werte ...any) error {
	if strings.Count(bedingung, "?") != len(werte) {
		panic("Platzhalter und Werte passen nicht: " + tabelle)
	}
	l.tabellen = append(l.tabellen, tabelle)
	return nil
}

func (l *loeschProtokoll) SetzeStand(_ context.Context, quelle string, tag time.Time, nr uint64, _ time.Time) error {
	l.stand = quelle + " " + tag.Format(time.DateOnly)
	return nil
}

func TestNeuaufbauJeFormat(t *testing.T) {
	e := einstellungen.Vorgaben()
	von, bis := time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC), time.Date(2026, 10, 7, 0, 0, 0, 0, time.UTC)
	for quelle, erwartet := range map[string]string{
		"iris":       "betriebsereignis quarantaene iris_plan iris_aenderung iris_meldung",
		"gtfsde_rt":  "betriebsereignis quarantaene echtzeit_aenderung echtzeit_fahrt echtzeit_fahrt_aenderung meldung",
		"delfi_gtfs": "betriebsereignis quarantaene gtfs_betreiber gtfs_linie gtfs_haltestelle gtfs_fahrt gtfs_kalender gtfs_kalender_ausnahme gtfs_version gtfs_fahrtinhalt",
		"autobahn":   "betriebsereignis quarantaene autobahn_ereignis dokument",
		"gbfs_de":    "betriebsereignis quarantaene gbfs_fahrzeug gbfs_station_status gbfs_station dokument",
		"fasta":      "betriebsereignis quarantaene anlage_status anlage",
		"stada":      "betriebsereignis quarantaene dokument",
	} {
		l := &loeschProtokoll{}
		if err := Neuaufbau(context.Background(), e, l, quelle, von, bis); err != nil {
			t.Fatal(err)
		}
		if strings.Join(l.tabellen, " ") != erwartet || l.stand != quelle+" 2026-10-06" {
			t.Errorf("%s: %v, Stand %q", quelle, l.tabellen, l.stand)
		}
	}
	if err := Neuaufbau(context.Background(), e, &loeschProtokoll{}, "gibtsnicht", von, bis); err == nil {
		t.Fatal("unbekannte Quelle soll scheitern")
	}
	if err := Neuaufbau(context.Background(), e, &loeschProtokoll{}, "iris", bis, von); err == nil {
		t.Fatal("bis vor von soll scheitern")
	}
}
