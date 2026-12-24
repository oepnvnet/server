package sammler

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/abruf"
	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/rohspeicher"
	"github.com/oepnvnet/server/internal/werkzeuge"
	dto "github.com/prometheus/client_model/go"
)

func TestSammlerZeichnetAuf(t *testing.T) {
	var n atomic.Int32
	var beenden context.CancelFunc
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nr := n.Add(1)
		fmt.Fprintf(w, "antwort %d", nr)
		if nr == 3 {
			beenden()
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	e := einstellungen.Vorgaben()
	e.Rohspeicher.Pfad = filepath.Join(dir, "roh")
	e.Rohspeicher.WoerterbuchPfad = filepath.Join(dir, "wb")
	e.Rohspeicher.ZstdStufe = 3
	e.Rohspeicher.ZustandPfad = filepath.Join(dir, "zustand")
	e.Status.Adresse = "127.0.0.1:0"
	q := einstellungen.NeueQuelleVorlage()
	q.URLs = []string{srv.URL + "/feed"}
	q.Intervall = einstellungen.Dauer(time.Second)
	e.Quellen = map[string]einstellungen.Quelle{"test": q}

	s, err := Baue(e, func(string) string { return "" }, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	// Bis zum dritten Abruf: Dann ist der zweite sicher gespeichert. Ein festes Fenster reichte unter Last nicht immer
	ctx, stop := context.WithTimeout(context.Background(), 30*time.Second)
	defer stop()
	beenden = stop
	if err := s.Lauf(ctx); err != nil {
		t.Fatal(err)
	}
	if n.Load() < 3 {
		t.Fatalf("erwartet mindestens 3 Abrufe in 30 s, bekam %d", n.Load())
	}
	var aus bytes.Buffer
	if err := werkzeuge.Rohauszug(&aus, e.Rohspeicher, "test", time.Now().UTC(), srv.URL+"/feed", time.Time{}); err != nil {
		t.Fatal(err)
	}
	// Ein Abruf, der beim Beenden noch lief, zählt am Server mit und endet als Fehler-Datensatz.
	// Deshalb reicht: letzte gespeicherte Antwort ist eine echte Serverantwort aus diesem Lauf.
	var nr int32
	if _, err := fmt.Sscanf(aus.String(), "antwort %d", &nr); err != nil || nr < 2 || nr > n.Load() {
		t.Fatalf("Rohauszug %q passt nicht zu %d Serverabrufen", aus.String(), n.Load())
	}
	aus.Reset()
	werkzeuge.Rohauszug(&aus, e.Rohspeicher, "test", time.Now().UTC(), "", time.Time{})
	if !strings.Contains(aus.String(), "_betrieb") {
		t.Fatalf("Start- und Stopp-Datensätze fehlen:\n%s", aus.String())
	}
}

func TestOhneAktiveQuelle(t *testing.T) {
	e := einstellungen.Vorgaben()
	e.Rohspeicher.Pfad = t.TempDir()
	e.Rohspeicher.ZustandPfad = t.TempDir()
	for n, q := range e.Quellen {
		q.Aktiv = false
		e.Quellen[n] = q
	}
	_, err := Baue(e, func(string) string { return "" }, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err == nil || !strings.Contains(err.Error(), "aktiv = true") {
		t.Fatalf("erwartet Hinweis auf aktive Quelle, bekam %v", err)
	}
}

func TestZustandWirdGesichert(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"e1"`)
		fmt.Fprint(w, "inhalt")
	}))
	defer srv.Close()
	dir := t.TempDir()
	e := einstellungen.Vorgaben()
	e.Rohspeicher.Pfad = filepath.Join(dir, "roh")
	e.Rohspeicher.WoerterbuchPfad = filepath.Join(dir, "wb")
	e.Rohspeicher.ZustandPfad = filepath.Join(dir, "zustand")
	e.Status.Adresse = "127.0.0.1:0"
	q := einstellungen.NeueQuelleVorlage()
	q.URLs = []string{srv.URL + "/a"}
	e.Quellen = map[string]einstellungen.Quelle{"test": q}
	s, err := Baue(e, func(string) string { return "" }, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer stop()
	if err := s.Lauf(ctx); err != nil {
		t.Fatal(err)
	}
	z, err := abruf.LadeZustand(filepath.Join(e.Rohspeicher.ZustandPfad, "abruf.json"))
	if err != nil || z[srv.URL+"/a"].ETag != `"e1"` {
		t.Fatalf("Zustand nach dem Lauf: %+v, %v", z, err)
	}
	s2, err := Baue(e, func(string) string { return "" }, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if d := s2.laeufe[0].Verzoegerung; d <= 0 || d > time.Minute {
		t.Fatalf("nach Neustart erwartet Wartezeit bis zum Ende des Intervalls, bekam %s", d)
	}
}

// Beim Laden und Sichern fallen Einträge heraus, die länger als rohspeicher.zustand_behalten keinen Abruf hatten.
func TestZustandWirdBeschnitten(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "inhalt") }))
	defer srv.Close()
	dir := t.TempDir()
	e := einstellungen.Vorgaben()
	e.Rohspeicher.Pfad = filepath.Join(dir, "roh")
	e.Rohspeicher.WoerterbuchPfad = filepath.Join(dir, "wb")
	e.Rohspeicher.ZustandPfad = filepath.Join(dir, "zustand")
	e.Rohspeicher.ZustandBehalten = einstellungen.Dauer(6 * time.Hour) // anderer Wert als die Vorgabe
	e.Status.Adresse = "127.0.0.1:0"
	q := einstellungen.NeueQuelleVorlage()
	q.URLs = []string{srv.URL + "/a"}
	e.Quellen = map[string]einstellungen.Quelle{"test": q}
	jetzt := time.Now().UTC()
	vorher := map[string]abruf.StromZustand{
		"plan/1/261010/05": {LetzterVersuch: jetzt.Add(-7 * time.Hour), Inhalt: "alt"},
		"plan/1/261014/23": {LetzterVersuch: jetzt.Add(-5 * time.Hour), Inhalt: "frisch"},
	}
	if err := abruf.SichereZustand(filepath.Join(e.Rohspeicher.ZustandPfad, "abruf.json"), vorher); err != nil {
		t.Fatal(err)
	}
	s, err := Baue(e, func(string) string { return "" }, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer stop()
	if err := s.Lauf(ctx); err != nil {
		t.Fatal(err)
	}
	z, err := abruf.LadeZustand(filepath.Join(e.Rohspeicher.ZustandPfad, "abruf.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, da := z["plan/1/261010/05"]; da || z["plan/1/261014/23"].Inhalt != "frisch" || z[srv.URL+"/a"].LetzterVersuch.IsZero() {
		t.Fatalf("Zustand nach dem Lauf: %v", z)
	}
}

// Der nächtliche Lauf packt ein Segment nur neu, wenn die Probe genug spart, meldet je Quelle Ergebnis, Zeit und
// gesparte Bytes und endet an rohspeicher.nachtlauf_hoechstens, ohne das Segment zu verändern.
func TestNachtlauf(t *testing.T) {
	baue := func(t *testing.T, mindestens int, hoechstens time.Duration) (*Sammler, string) {
		dir := t.TempDir()
		e := einstellungen.Vorgaben()
		e.Rohspeicher.Pfad = filepath.Join(dir, "roh")
		e.Rohspeicher.WoerterbuchPfad = filepath.Join(dir, "wb")
		e.Rohspeicher.ZustandPfad = filepath.Join(dir, "zustand")
		e.Rohspeicher.NachverdichtenMindestensProzent = mindestens
		e.Rohspeicher.NachtlaufHoechstens = einstellungen.Dauer(hoechstens)
		e.Status.Adresse = "127.0.0.1:0"
		q := einstellungen.NeueQuelleVorlage()
		q.URLs = []string{"http://127.0.0.1:1/feed"}
		e.Quellen = map[string]einstellungen.Quelle{"test": q}
		s, err := Baue(e, func(string) string { return "" }, slog.New(slog.NewTextHandler(io.Discard, nil)))
		if err != nil {
			t.Fatal(err)
		}
		k, _ := rohspeicher.NeuerKompressor(1, nil)
		w, err := rohspeicher.NeuerSchreiber(rohspeicher.SchreiberOptionen{Wurzel: e.Rohspeicher.Pfad, Quelle: "test", Zerlegung: "keiner", VollstandAbstand: time.Hour, Kompressor: k})
		if err != nil {
			t.Fatal(err)
		}
		gestern := time.Now().UTC().AddDate(0, 0, -1)
		zufall := rand.New(rand.NewPCG(1, 2))
		for i := range 200 {
			var b strings.Builder // wie eine Echtzeit-Antwort: gleiche Form, andere Werte; daran spart eine höhere Stufe
			for range 100 {
				fmt.Fprintf(&b, "Fahrt %d Halt %d Gleis %d plus %d; ", zufall.IntN(5000), zufall.IntN(300), zufall.IntN(9), zufall.IntN(60))
			}
			inhalt := b.String()
			if _, err := w.Schreibe(rohspeicher.Datensatz{Zeit: gestern.Add(time.Duration(i) * time.Second), Strom: fmt.Sprint("s", i%5), Art: rohspeicher.ArtAntwort, Status: 200, Inhalt: []byte(inhalt)}); err != nil {
				t.Fatal(err)
			}
		}
		w.Schliesse()
		return s, rohspeicher.SegmentPfad(e.Rohspeicher.Pfad, "test", gestern)
	}
	wert := func(s *Sammler, name string, labels ...string) float64 {
		t.Helper()
		mfs, _ := s.reg.Gather()
		for _, mf := range mfs {
			if mf.GetName() != name {
				continue
			}
		metrik:
			for _, m := range mf.GetMetric() {
				for i := 0; i+1 < len(labels); i += 2 {
					if !slices.ContainsFunc(m.GetLabel(), func(l *dto.LabelPair) bool { return l.GetName() == labels[i] && l.GetValue() == labels[i+1] }) {
						continue metrik
					}
				}
				if m.Counter != nil {
					return m.Counter.GetValue()
				}
				return m.Gauge.GetValue()
			}
		}
		return -1
	}
	kopf := func(pfad string) string {
		b, _ := os.ReadFile(pfad)
		return string(b[:8])
	}

	// mindestens 0: immer neu packen (Stufe 19 statt 1), gesparte Bytes je Quelle
	s, pfad := baue(t, 0, time.Hour)
	vorher, _ := os.Stat(pfad)
	s.verdichteAlle(context.Background())
	nachher, _ := os.Stat(pfad)
	if kopf(pfad) != "FSRV0001" || nachher.Size() >= vorher.Size() || wert(s, "fahrtenschreiber_nachtlauf_segmente_gesamt", "quelle", "test", "ergebnis", "abgelegt") != 1 ||
		wert(s, "fahrtenschreiber_nachtlauf_bytes_gespart_gesamt", "quelle", "test") != float64(vorher.Size()-nachher.Size()) ||
		wert(s, "fahrtenschreiber_nachtlauf_abgebrochen") != 0 || wert(s, "fahrtenschreiber_nachtlauf_ende_sekunden") <= 0 {
		t.Fatalf("mindestens 0: Kopf %s, %d → %d Byte", kopf(pfad), vorher.Size(), nachher.Size())
	}

	// mindestens 100: keine Probe spart so viel, das Segment bleibt wie aufgezeichnet und gilt als erledigt
	s, pfad = baue(t, 100, time.Hour)
	vorher, _ = os.Stat(pfad)
	s.verdichteAlle(context.Background())
	nachher, _ = os.Stat(pfad)
	if kopf(pfad) != "FSRV0001" || nachher.Size() != vorher.Size() || wert(s, "fahrtenschreiber_nachtlauf_segmente_gesamt", "quelle", "test", "ergebnis", "belassen") != 1 {
		t.Fatalf("mindestens 100: Kopf %s, %d → %d Byte", kopf(pfad), vorher.Size(), nachher.Size())
	}

	// Grenze erreicht: Lauf endet, Segment unverändert, Metrik zeigt den Abbruch
	s, pfad = baue(t, 0, time.Nanosecond)
	roh, _ := os.ReadFile(pfad)
	s.verdichteAlle(context.Background())
	if danach, _ := os.ReadFile(pfad); !bytes.Equal(roh, danach) || wert(s, "fahrtenschreiber_nachtlauf_abgebrochen") != 1 {
		t.Fatalf("nach der Grenze: Segment verändert %v, abgebrochen %v", !bytes.Equal(roh, danach), wert(s, "fahrtenschreiber_nachtlauf_abgebrochen"))
	}
}
