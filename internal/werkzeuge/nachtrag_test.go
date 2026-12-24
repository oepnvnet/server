package werkzeuge

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/abruf"
	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/rohspeicher"
)

func zipMit(t *testing.T, dateien map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for n, inhalt := range dateien {
		w, _ := z.Create(n)
		w.Write([]byte(inhalt))
	}
	z.Close()
	return b.Bytes()
}

func TestKuerzeCSVBehaeltKopfUndNeueZeilen(t *testing.T) {
	roh := zipMit(t, map[string]string{
		"produkt_zehn_min_tu_20250614_20261216_00044.txt": "STATIONS_ID;MESS_DATUM;  QN;TT_10;eor\n" +
			"         44;202610052350;    3;   7.9;eor\n         44;202610060000;    3;   8.0;eor\n         44;202612161350;    3;   2.0;eor\n",
		"Metadaten_Geographie_00044.txt": "nicht gebraucht",
	})
	k, err := KuerzeCSV(roh, time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC), 1, "produkt")
	if err != nil {
		t.Fatal(err)
	}
	if string(k) != "STATIONS_ID;MESS_DATUM;  QN;TT_10;eor\n         44;202610060000;    3;   8.0;eor\n         44;202612161350;    3;   2.0;eor\n" {
		t.Fatalf("gekürzt:\n%s", k)
	}
}

// zaehlHoler antwortet auf jede Adresse; die erste Antwort auf zweimal429 ist eine Abrufgrenze.
type zaehlHoler struct {
	aufrufe []string
	grenze  bool
}

func (h *zaehlHoler) Hole(_ context.Context, a abruf.Anfrage) (abruf.Ergebnis, error) {
	h.aufrufe = append(h.aufrufe, a.URL)
	if strings.Contains(a.URL, "2610060100") && !h.grenze {
		h.grenze = true
		return abruf.Ergebnis{}, &abruf.Fehler{Art: abruf.FehlerKontingent, Status: 429, WiederholenNach: 30 * time.Second, Meldung: "zu viele"}
	}
	return abruf.Ergebnis{Status: 200, Inhalt: []byte("gz:" + a.URL), Meta: map[string]string{"url": a.URL}}, nil
}

func TestNachtragSetztFortUndWartetBei429(t *testing.T) {
	e := einstellungen.Vorgaben()
	e.Rohspeicher.Pfad = filepath.Join(t.TempDir(), "roh")
	e.Rohspeicher.WoerterbuchPfad = filepath.Join(t.TempDir(), "wb")
	jetzt := time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
	var pausen []time.Duration
	o := NachtragOptionen{Quelle: "dwd_radolan", Von: time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC), Bis: time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC),
		Pause: 2 * time.Second, Jetzt: func() time.Time { return jetzt },
		Schlafe: func(_ context.Context, d time.Duration) error { pausen = append(pausen, d); return nil }}
	h := &zaehlHoler{}
	o.Holer = h
	if err := Nachtrag(context.Background(), io.Discard, e, o); err != nil {
		t.Fatal(err)
	}
	// 24 Stunden des Tages, 01:00 zweimal (429, nach 30 s erneut)
	if len(h.aufrufe) != 25 || pausen[0] != 2*time.Second || !containsDauer(pausen, 30*time.Second) {
		t.Fatalf("%d Abrufe, Pausen %v", len(h.aufrufe), pausen)
	}
	var stroeme []string
	if err := jeDatensatz(e.Rohspeicher, "dwd_radolan.nachtrag", jetzt, func(d rohspeicher.Datensatz) bool {
		if d.Art == rohspeicher.ArtAntwort && d.Meta["nachtrag"] == "1" {
			stroeme = append(stroeme, d.Strom)
		}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if len(stroeme) != 24 {
		t.Fatalf("%d Antworten im Nachtrag, erwartet 24", len(stroeme))
	}
	// zweiter Lauf über zwei Tage: nur der neue Tag
	h2 := &zaehlHoler{grenze: true}
	o.Holer, o.Bis = h2, time.Date(2026, 10, 7, 0, 0, 0, 0, time.UTC)
	if err := Nachtrag(context.Background(), io.Discard, e, o); err != nil {
		t.Fatal(err)
	}
	if len(h2.aufrufe) != 24 || !strings.Contains(h2.aufrufe[0], "2610070000") {
		t.Fatalf("Fortsetzung: %d Abrufe ab %v", len(h2.aufrufe), h2.aufrufe[:1])
	}
}

func containsDauer(l []time.Duration, d time.Duration) bool {
	for _, x := range l {
		if x == d {
			return true
		}
	}
	return false
}

// Ströme ohne Zeit im Namen holt ein späterer Nachtrag wieder, wenn ihre Antwort älter als das neue Ende ist.
// kaputtHoler bekommt eine Datei nie.
type kaputtHoler struct{ zaehlHoler }

func (h *kaputtHoler) Hole(ctx context.Context, a abruf.Anfrage) (abruf.Ergebnis, error) {
	if strings.Contains(a.URL, "2610060200") {
		return abruf.Ergebnis{}, &abruf.Fehler{Art: abruf.FehlerNetz, Status: 404, Meldung: "nicht da"}
	}
	return h.zaehlHoler.Hole(ctx, a)
}

// Ein Nachtrag mit fehlgeschlagenen Abrufen darf nicht als vollständig gelten: umwelt-nachtrag.sh richtet sich nach dem Fehler.
func TestNachtragMeldetFehlendeAbrufe(t *testing.T) {
	e := einstellungen.Vorgaben()
	e.Rohspeicher.Pfad = filepath.Join(t.TempDir(), "roh")
	e.Rohspeicher.WoerterbuchPfad = filepath.Join(t.TempDir(), "wb")
	tag := time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC)
	err := Nachtrag(context.Background(), io.Discard, e, NachtragOptionen{Quelle: "dwd_radolan", Von: tag, Bis: tag, Holer: &kaputtHoler{},
		Jetzt: func() time.Time { return tag.AddDate(0, 0, 9) }, Schlafe: func(context.Context, time.Duration) error { return nil }})
	if err == nil || !strings.Contains(err.Error(), "1 von 24 Abrufen") {
		t.Fatalf("fehlender Abruf gemeldet: %v", err)
	}
}

func TestNachtragHoltDateienOhneZeitNachDemEndeWieder(t *testing.T) {
	e := einstellungen.Vorgaben()
	e.Rohspeicher.Pfad = filepath.Join(t.TempDir(), "roh")
	e.Rohspeicher.WoerterbuchPfad = filepath.Join(t.TempDir(), "wb")
	q := e.Quellen["rki"]
	q.URLs = q.URLs[:1]
	e.Quellen["rki"] = q
	jetzt := time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
	o := NachtragOptionen{Quelle: "rki", Von: time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC), Bis: time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC),
		Jetzt: func() time.Time { return jetzt }, Schlafe: func(context.Context, time.Duration) error { return nil }}
	lauf := func() int {
		h := &zaehlHoler{grenze: true}
		o.Holer = h
		if err := Nachtrag(context.Background(), io.Discard, e, o); err != nil {
			t.Fatal(err)
		}
		return len(h.aufrufe)
	}
	if n := lauf(); n != 1 {
		t.Fatalf("erster Lauf: %d Abrufe", n)
	}
	if n := lauf(); n != 0 {
		t.Fatalf("Fortsetzung am selben Tag: %d Abrufe, erwartet keinen", n)
	}
	jetzt, o.Bis = time.Date(2027, 1, 5, 9, 0, 0, 0, time.UTC), time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC)
	if n := lauf(); n != 1 {
		t.Fatalf("späterer Nachtrag: %d Abrufe, erwartet die Datei erneut", n)
	}
}
