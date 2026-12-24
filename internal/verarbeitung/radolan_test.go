package verarbeitung

import (
	"context"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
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
	a := verarbeite(t, p, antwort("dwd_radolan", "x", testZeit, testdatei(t, "radolan_rw_2612170800.gz")))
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

	// nur Zellen mit Haltestelle: eine nasse Zelle und Kassel Hbf
	z, _ := strconv.Atoi(nass[2].(string))
	kassel, ok := umwelt.RadolanZelle(51.3183, 9.4893)
	if !ok {
		t.Fatal("Kassel liegt nicht im Raster")
	}
	p = NeuRadolan()
	p.setzeUmwelt(UmweltKontext{Zellen: func(context.Context) (map[int]struct{}, error) {
		return map[int]struct{}{z: {}, kassel: {}}, nil
	}})
	a = verarbeite(t, p, antwort("dwd_radolan", "x", testZeit, testdatei(t, "radolan_rw_2612170800.gz")))
	werte, mitNass := 0, false
	for _, r := range a.z["umwelt_punkt"] {
		if r[2] != "gesamt" {
			werte++
			mitNass = mitNass || r[2] == nass[2]
		}
	}
	if !mitNass || werte > 2 || len(a.z["umwelt_punkt"]) != werte+2 {
		t.Fatalf("Zeilen nur für Haltestellen-Zellen erwartet: %v", a.z["umwelt_punkt"])
	}
	for _, r := range a.z["umwelt_punkt"] {
		if r[2] == "gesamt" && r[1] == "zellen_gemessen" && r[5] != float32(2) {
			t.Fatalf("gemessen: %v", r)
		}
	}
}

// halteZiel ist ein Speicher, dessen Halte erst später bekannt sind (Neuaufbau in eine leere Datenbank).
type halteZiel struct {
	*datenbank.Speicher
	fragen atomic.Int32
	zellen map[int]struct{}
}

func (h *halteZiel) RadolanZellen(context.Context, int) (map[int]struct{}, error) {
	if h.fragen.Add(1) < 3 {
		return map[int]struct{}{}, nil
	}
	return h.zellen, nil
}

// In einer leeren Datenbank schrieb die Quelle alle Zellen Deutschlands statt der mit Halt.
func TestRadolanWartetAufHalte(t *testing.T) {
	e := testEinstellungen(t)
	e.Verarbeiter.Warten = einstellungen.Dauer(time.Millisecond)
	s := schreiberFuer(t, e, "dwd_radolan", "keiner")
	if _, err := s.Schreibe(antwort("dwd_radolan", "x", testZeit, testdatei(t, "radolan_rw_2612170800.gz")).Datensatz); err != nil {
		t.Fatal(err)
	}
	kassel, _ := umwelt.RadolanZelle(51.3183, 9.4893)
	ziel := &halteZiel{Speicher: datenbank.NeuerSpeicher(), zellen: map[int]struct{}{kassel: {}}}
	c, stop := context.WithTimeout(ctx, 20*time.Second)
	fertig := make(chan struct{})
	v := verarbeiter(t, e, ziel)
	go func() { v.folge(c, "dwd_radolan"); close(fertig) }()
	for c.Err() == nil {
		if _, _, ok, _ := ziel.Stand(ctx, "dwd_radolan"); ok {
			break
		}
		time.Sleep(time.Millisecond)
	}
	stop()
	<-fertig
	if n := ziel.Anzahl("umwelt_punkt"); n < 2 || n > 3 {
		t.Fatalf("%d Zeilen, erwartet zwei Summen und höchstens die Zelle mit Halt", n)
	}
}
