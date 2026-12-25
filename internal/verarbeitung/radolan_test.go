package verarbeitung

import (
	"context"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/umwelt"
)

// Echte Datei des DWD: RW für die Stunde bis 17.12.2026 08:00 UTC.
func TestRadolan(t *testing.T) {
	b, err := LeseRadolan(testdatei(t, "radolan_rw_2612170800.gz"))
	if err != nil {
		t.Fatal(err)
	}
	if b.Produkt != "RW" || !b.Ende.Equal(time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC)) || b.Dauer != time.Hour || b.Faktor != 0.1 {
		t.Fatalf("Kopf: %s %s %s %g", b.Produkt, b.Ende, b.Dauer, b.Faktor)
	}
	p := NeuRadolan()
	a := verarbeite(t, p, antwort("dwd_radolan", "x", umweltZeit, testdatei(t, "radolan_rw_2612170800.gz")))
	alle := a.z["umwelt_punkt"]
	var nass []any
	summe := map[string]float32{}
	for _, z := range alle {
		if z[2] == "gesamt" {
			summe[z[1].(string)] = z[5].(float32)
		} else if nass == nil {
			nass = z
		}
	}
	if nass == nil || summe["zellen_gemessen"] < 500000 || int(summe["zellen_mit_niederschlag"]) != len(alle)-2 {
		t.Fatalf("%d Zeilen, Summen %v", len(alle), summe)
	}
	if nass[1] != "niederschlag_mm" || !nass[3].(time.Time).Equal(time.Date(2026, 12, 17, 7, 0, 0, 0, time.UTC)) || nass[4] != uint32(3600) || nass[5].(float32) <= 0 {
		t.Fatalf("Zeile: %v", nass)
	}
}

// halteZiel kennt erst die Halte eines Verbunds, wie eine leere Datenbank kurz nach Beginn eines Neuaufbaus.
type halteZiel struct {
	*datenbank.Speicher
	zellen map[int]struct{}
}

func (h *halteZiel) RadolanZellen(context.Context, int) (map[int]struct{}, error) {
	return h.zellen, nil
}

// Regen an Orten, deren Fahrplan später kommt, darf nicht verloren gehen: Die Rohdaten liest der Verarbeiter nur einmal.
func TestRadolanBrauchtKeinenFahrplan(t *testing.T) {
	e := testEinstellungen(t)
	s := schreiberFuer(t, e, "dwd_radolan", "keiner")
	if _, err := s.Schreibe(antwort("dwd_radolan", "x", umweltZeit, testdatei(t, "radolan_rw_2612170800.gz")).Datensatz); err != nil {
		t.Fatal(err)
	}
	b, err := LeseRadolan(testdatei(t, "radolan_rw_2612170800.gz"))
	if err != nil {
		t.Fatal(err)
	}
	nass := 0
	for z := range b.Werte {
		if w, ok := b.Wert(z); ok && w > 0 {
			nass++
		}
	}
	kassel, _ := umwelt.RadolanZelle(51.3183, 9.4893)
	ziel := &halteZiel{Speicher: datenbank.NeuerSpeicher(), zellen: map[int]struct{}{kassel: {}}}
	if err := verarbeiter(t, e, ziel).Durchlauf(ctx, "dwd_radolan"); err != nil {
		t.Fatal(err)
	}
	if n := ziel.Anzahl("umwelt_punkt"); n != nass+2 {
		t.Fatalf("%d Zeilen, erwartet %d nasse Zellen und zwei Summen", n, nass)
	}
}
