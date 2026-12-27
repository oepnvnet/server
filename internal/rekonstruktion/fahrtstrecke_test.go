package rekonstruktion

import (
	"compress/gzip"
	"context"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Die Länge einer Fahrt folgt der Streckendatei, wo sie das Paar von Stationen kennt (Bahnsteige B1 und B2 gehören
// zur Station B), sonst der Luftlinie; die Auskunft findet sie über den Hash der trip_id.
func TestFahrtStrecke(t *testing.T) {
	p := testPlan(t)
	ordner := t.TempDir()
	datei := filepath.Join(ordner, "strecken.json.gz")
	f, _ := os.Create(datei)
	g := gzip.NewWriter(f)
	io.WriteString(g, `{"lizenz":"ODbL","strecken":[{"von":"A","nach":"B","meter":15000,"stufen":["abc"]},{"von":"X","nach":"Y","meter":1}]}`)
	g.Close()
	f.Close()
	e := testEinstellungen()
	e.KarteStreckenDatei, e.KarteStrassenDatei = datei, filepath.Join(ordner, "fehlt.json.gz")
	a, _ := NeueAuskunft(e, &testQuelle{p: p}, NeueGeo("http://127.0.0.1:1", "", "test", time.Second), slog.New(slog.NewTextHandler(io.Discard, nil)))
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 12, 0), 0) }
	if err := a.Aktualisiere(context.Background()); err != nil {
		t.Fatal(err)
	}
	if a.StreckenBereit() { // die erste Frage beginnt das Rechnen im Hintergrund
		t.Fatal("bereit, bevor gerechnet ist")
	}
	for !a.StreckenBereit() {
		time.Sleep(5 * time.Millisecond)
	}
	luft := func(x, y string) float64 {
		h0, h1 := p.Halte[p.HaltNach[x]], p.Halte[p.HaltNach[y]]
		return entfernung(h0.Lat, h0.Lon, h1.Lat, h1.Lon)
	}
	// F1 (Hash 1000): A → B1 auf dem Gleis (15 km), B1 → C Luftlinie; 8:00 bis 8:30
	s, ok := a.FahrtStrecke(1000)
	if !ok || s.WegMeter != 15000 || math.Abs(s.Meter-15000-luft("B1", "C")) > 1 || s.DauerS != 30*60 {
		t.Fatalf("F1: %+v %v, Luftlinie B1–C %.0f m", s, ok, luft("B1", "C"))
	}
	// F7 (Hash 1006): C → B2 nur Luftlinie
	if s, ok := a.FahrtStrecke(1006); !ok || s.WegMeter != 0 || math.Abs(s.Meter-luft("C", "B2")) > 1 {
		t.Fatalf("F7: %+v", s)
	}
	if _, ok := a.FahrtStrecke(4711); ok {
		t.Fatal("unbekannte Fahrt hat eine Länge")
	}
}

// Die Längen gehören zu den Streckendateien, aus denen sie stammen: Kommt die erste, oder ersetzt sie eine andere, merkt das die nächste
// Frage nach ihnen, auch wenn niemand nach Fahrzeugen fragt. Eine unlesbare oder fehlende ändert nichts.
func TestLaengenFolgenDerDatei(t *testing.T) {
	a := testAuskunft(t)
	datei := filepath.Join(t.TempDir(), "strecken.json")
	a.e.KarteStreckenDatei = datei
	warte := func() float64 {
		t.Helper()
		for ende := time.Now().Add(5 * time.Second); !a.StreckenBereit(); time.Sleep(time.Millisecond) {
			if time.Now().After(ende) {
				t.Fatal("die Längen werden nicht fertig")
			}
		}
		s, _ := a.FahrtStrecke(1000)
		return s.WegMeter
	}
	if m := warte(); m != 0 {
		t.Fatalf("ohne Datei: %.0f m Weg", m)
	}
	for _, x := range []struct {
		inhalt string
		soll   float64
	}{
		{`{"strecken":[{"von":"A","nach":"B","meter":15000}]}`, 15000}, // die erste Datei
		{`{"strecken":[{"von":"A","nach":"B","meter":150000}]}`, 150000},
		{`{"strecken":[{"von":"A","nach":"B","me`, 150000}, // halb kopiert
		{`{"strecken":[{"von":"A","nach":"B","meter":1600}]}`, 1600},
	} {
		if err := os.WriteFile(datei, []byte(x.inhalt), 0o644); err != nil {
			t.Fatal(err)
		}
		vorher := a.Beiwerk()
		if a.StreckenBereit() {
			t.Errorf("%s: die alten Längen gelten weiter", x.inhalt)
		}
		if m := warte(); m != x.soll {
			t.Errorf("%s: %.0f m Weg statt %.0f", x.inhalt, m, x.soll)
		}
		if a.Beiwerk() == vorher {
			t.Errorf("%s: der Zähler steht", x.inhalt)
		}
	}
	os.Remove(datei)
	if !a.StreckenBereit() {
		t.Error("ohne die Datei gelten die letzten Längen nicht weiter")
	}
}
