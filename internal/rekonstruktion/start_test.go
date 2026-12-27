package rekonstruktion

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/gattung"
)

type statistikQuelle struct {
	*testQuelle
	abrufe int
	tage   int
	fehler error
}

func (q *statistikQuelle) Statistik(_ context.Context, tage int, toleranz time.Duration, _ []string, _ gattung.Regeln) (*Startzahlen, error) {
	q.abrufe++
	q.tage = tage
	if q.fehler != nil {
		return nil, q.fehler
	}
	return &Startzahlen{
		Tabellen: []TabellenZahl{{Name: "echtzeit_aenderung", Zeilen: 1000, Bytes: 2000}, {Name: "ankunft", Zeilen: 10, Bytes: 20}},
		Tage:     []Tageszahl{{Tag: "2026-10-06", Halte: 100, MitEchtzeit: 80, Puenktlich: 90, MittelMin: 1.5, Ausfaelle: 2}},
		Autobahn: map[string]uint64{"roadworks": 3, "closure": 1},
	}, nil
}

func TestStartzahlen(t *testing.T) {
	a := testAuskunft(t)
	sq := &statistikQuelle{testQuelle: a.q.(*testQuelle)}
	a.q = sq
	a.e.StartseiteTage = 3 // anderer Wert als die Vorgabe
	z, err := a.Startzahlen(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if z.ZeilenGesamt != 1010 || z.BytesGesamt != 2020 || z.Fahrplan.Fahrten == 0 || sq.tage != 3 {
		t.Fatalf("Summen und Fahrplan: %+v", z)
	}
	a.Startzahlen(context.Background())
	if sq.abrufe != 1 {
		t.Fatalf("innerhalb auskunft.startseite_takt aus dem Zwischenspeicher: %d Abrufe", sq.abrufe)
	}
	mitTestOberflaeche(t, a)
	srv := httptest.NewServer(a.OeffentlicherHandler())
	defer srv.Close()
	r, _ := srv.Client().Get(srv.URL + "/start/zahlen")
	var j map[string]any
	json.NewDecoder(r.Body).Decode(&j)
	r.Body.Close()
	if r.StatusCode != 200 || j["zeilen_gesamt"].(float64) != 1010 {
		t.Fatalf("/start/zahlen: %d %v", r.StatusCode, j)
	}
	r, _ = srv.Client().Get(srv.URL + "/")
	var b strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := r.Body.Read(buf)
		b.Write(buf[:n])
		if err != nil {
			break
		}
	}
	r.Body.Close()
	if r.StatusCode != 200 || !strings.Contains(b.String(), `<div id="seite">`) {
		t.Fatalf("Startseite: %d", r.StatusCode)
	}
}

type langsameStatistik struct {
	statistikQuelle
	frei chan struct{}
}

func (q *langsameStatistik) Statistik(ctx context.Context, tage int, toleranz time.Duration, dienste []string, g gattung.Regeln) (*Startzahlen, error) {
	z, err := q.statistikQuelle.Statistik(ctx, tage, toleranz, dienste, g)
	<-q.frei
	return z, err
}

// Nach dem Start fragen mehrere zugleich: Sie warten auf eine gemeinsame Rechnung.
func TestStartzahlenEinmalNachDemStart(t *testing.T) {
	a := testAuskunft(t)
	q := &langsameStatistik{statistikQuelle{testQuelle: a.q.(*testQuelle)}, make(chan struct{})}
	a.q = q
	ergebnis := make(chan error, 5)
	for range 5 {
		go func() {
			z, err := a.Startzahlen(context.Background())
			if err == nil && z.ZeilenGesamt != 1010 {
				err = errors.New("falsche Summe")
			}
			ergebnis <- err
		}()
	}
	time.Sleep(50 * time.Millisecond)
	close(q.frei)
	for range 5 {
		if err := <-ergebnis; err != nil {
			t.Fatal(err)
		}
	}
	if q.abrufe != 1 {
		t.Fatalf("%d-mal gezählt, erwartet einmal", q.abrufe)
	}
}

// Ein Stand gilt höchstens eine Stunde, auch wenn die Datenbank nicht antwortet oder lange niemand fragte.
func TestStartzahlenHoechstensEineStunde(t *testing.T) {
	a := testAuskunft(t)
	q := &statistikQuelle{testQuelle: a.q.(*testQuelle)}
	a.q = q
	jetzt := a.jetzt()
	a.jetzt = func() time.Time { return jetzt }
	erster, err := a.Startzahlen(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	jetzt = jetzt.Add(3 * time.Hour) // niemand fragte
	z, err := a.Startzahlen(context.Background())
	if err != nil || z == erster || !z.Stand.Equal(jetzt) {
		t.Fatalf("nach drei Stunden der Stand von %v, %v", z.Stand, err)
	}
	q.fehler = errStoerung
	jetzt = jetzt.Add(59 * time.Minute)
	if x, err := a.berechneStart(context.Background()); err != nil || x != z {
		t.Errorf("Datenbank weg, Stand 59 Minuten alt: %v", err)
	}
	jetzt = jetzt.Add(time.Minute)
	for range 2 {
		if x, err := a.Startzahlen(context.Background()); err == nil {
			t.Errorf("Datenbank weg, nach einer Stunde noch der Stand von %v", x.Stand)
		}
	}
	q.fehler = nil
	if x, err := a.Startzahlen(context.Background()); err != nil || !x.Stand.Equal(jetzt) {
		t.Errorf("Datenbank wieder da: %v", err)
	}
}

func TestStartzahlenOhneStatistik(t *testing.T) {
	a := testAuskunft(t)
	z, err := a.Startzahlen(context.Background())
	if err != nil || len(z.Hinweise) == 0 {
		t.Fatalf("ohne Statistikquelle Hinweis statt Fehler: %v %+v", err, z)
	}
	if len(z.GattungOrdnung) < 3 || z.GattungOrdnung[0] != "ICE" || z.BereichOrdnung[0] != "Fernverkehr" {
		t.Fatalf("Reihenfolge der Gattungen aus den Einstellungen: %v %v", z.GattungOrdnung, z.BereichOrdnung)
	}
}

type wachsendeQuelle struct {
	*testQuelle
	n uint64
}

func (q *wachsendeQuelle) Statistik(context.Context, int, time.Duration, []string, gattung.Regeln) (*Startzahlen, error) {
	q.n++
	return &Startzahlen{Tabellen: []TabellenZahl{{Name: "echtzeit_aenderung", Zeilen: q.n * 6000, Bytes: q.n * 60000}},
		Echtzeit: []QuellenZahl{{Quelle: "gtfsde_rt", Aenderungen: q.n * 1200}}, Autobahn: map[string]uint64{}}, nil
}

func TestStartzahlenRaten(t *testing.T) {
	a := testAuskunft(t)
	a.q = &wachsendeQuelle{testQuelle: a.q.(*testQuelle)}
	t0 := a.jetzt()
	z1, _ := a.berechneStart(context.Background())
	if z1.ZeilenJeSekunde != 0 {
		t.Fatal("erste Messung ohne Rate")
	}
	a.jetzt = func() time.Time { return t0.Add(time.Minute) }
	z2, _ := a.berechneStart(context.Background())
	if z2.ZeilenJeSekunde != 100 || z2.BytesJeSekunde != 1000 || z2.Echtzeit[0].AenderungenJeSekunde != 20 {
		t.Fatalf("Raten aus zwei Messungen: %v %v %+v", z2.ZeilenJeSekunde, z2.BytesJeSekunde, z2.Echtzeit)
	}
}

// mit Tageszahlquelle: Tage vor gestern höchstens einmal je Stunde gezählt, sonst nur heute und gestern
type tageszahlQuelle struct {
	statistikQuelle
	alteAbrufe int
	von, bis   int
}

func (q *tageszahlQuelle) Tageszahlen(_ context.Context, von, bis int, _ time.Duration, _ gattung.Regeln) ([]Tageszahl, []Gattungszahl, error) {
	q.alteAbrufe++
	q.von, q.bis = von, bis
	return []Tageszahl{{Tag: "2026-10-04", Halte: 50}}, []Gattungszahl{{Tag: "2026-10-04", Bereich: "Fernverkehr", Halte: 5}}, nil
}

func TestStartzahlenAlteTageEinmalJeStunde(t *testing.T) {
	a := testAuskunft(t)
	sq := &tageszahlQuelle{statistikQuelle: statistikQuelle{testQuelle: a.q.(*testQuelle)}}
	a.q = sq
	a.e.StartseiteTage = 5 // anderer Wert als die Vorgabe
	jetzt := a.jetzt()
	for i, f := range []struct {
		vor    time.Duration
		neu    bool // der Faktenschreiber setzte einen Tag zurück
		alte   int
		frisch int
	}{{0, false, 1, 1}, {59 * time.Minute, false, 1, 1}, {time.Hour, false, 2, 1}, {61 * time.Minute, true, 3, 1}, {62 * time.Minute, false, 3, 1}, {24 * time.Hour, false, 4, 1}} {
		a.jetzt = func() time.Time { return jetzt.Add(f.vor) }
		if f.neu {
			a.BeiwerkNeu()
		}
		z, err := a.berechneStart(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if sq.alteAbrufe != f.alte || sq.tage != f.frisch || sq.von != 5 || sq.bis != 2 {
			t.Fatalf("Lauf %d: %d Abrufe der alten Tage (von %d bis %d), Statistik über %d Tage", i, sq.alteAbrufe, sq.von, sq.bis, sq.tage)
		}
		if len(z.Tage) != 2 || z.Tage[0].Tag != "2026-10-06" || z.Tage[1].Tag != "2026-10-04" || len(z.Gattungen) != 1 {
			t.Fatalf("Lauf %d: Tage %+v, Gattungen %+v", i, z.Tage, z.Gattungen)
		}
	}
}

// Ein Wert, den JSON nicht kennt (NaN), erreicht die Seite als lesbarer Fehler und nicht als leere Antwort.
func TestSchreibeKompaktMeldetUnlesbareWerte(t *testing.T) {
	for _, gzip := range []string{"", "gzip"} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/start/zahlen", nil)
		r.Header.Set("Accept-Encoding", gzip)
		schreibeKompakt(w, r, http.StatusOK, map[string]float64{"mittel": math.NaN()})
		if w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), "\"art\":\"intern\"") || w.Header().Get("Content-Encoding") != "" {
			t.Fatalf("Kodierung %q: %d %q", gzip, w.Code, w.Body.String())
		}
	}
	w := httptest.NewRecorder()
	schreibeKompakt(w, httptest.NewRequest("GET", "/x", nil), http.StatusOK, map[string]float64{"mittel": 1.5})
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"mittel":1.5}` {
		t.Fatalf("gültiger Wert: %d %q", w.Code, w.Body.String())
	}
}
