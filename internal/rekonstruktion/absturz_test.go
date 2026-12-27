package rekonstruktion

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/gattung"
	"github.com/oepnvnet/server/internal/gleise"
)

// absturzLog stürzt ab, solange bei gesetzt ist und eine Meldung so beginnt. So bricht auch Code ab, der sonst nie abstürzt.
type absturzLog struct {
	slog.Handler
	text *sicheresLog
	bei  *atomic.Pointer[string]
}

func neuesAbsturzLog() absturzLog {
	text := &sicheresLog{}
	return absturzLog{slog.NewTextHandler(text, nil), text, &atomic.Pointer[string]{}}
}

func (l absturzLog) Handle(ctx context.Context, r slog.Record) error {
	if s := l.bei.Load(); s != nil && strings.HasPrefix(r.Message, *s) {
		panic("mitten in „" + r.Message + "“")
	}
	return l.Handler.Handle(ctx, r)
}

// gemeldet prüft, dass so viele Abstürze mit Stapel im Log stehen.
func (l absturzLog) gemeldet(t *testing.T, n int) {
	t.Helper()
	if s := l.text.String(); strings.Count(s, "abgestürzt") != n || strings.Count(s, "goroutine ") < n {
		t.Fatalf("%d Abstürze mit Stapel erwartet:\n%s", n, s)
	}
}

func warteBis(t *testing.T, was string, ja func() bool) {
	t.Helper()
	for ende := time.Now().Add(5 * time.Second); !ja(); time.Sleep(time.Millisecond) {
		if time.Now().After(ende) {
			t.Fatal(was)
		}
	}
}

// Stürzt das Rechnen der Längen ab, bleibt kein halbes Ergebnis, und nicht jede Frage beginnt es von vorn (#205).
func TestAbsturzLaengen(t *testing.T) {
	a := testAuskunft(t)
	l := neuesAbsturzLog()
	a.log = slog.New(l)
	halte := a.p.HaltIdx
	a.p.HaltIdx = slices.Clone(halte)
	a.p.HaltIdx[len(halte)-1] = 1 << 30
	a.StreckenBereit()
	warteBis(t, "der Absturz fehlt", func() bool { return a.streckenErst.Load() > 0 && !a.streckenLaufen.Load() })
	for range 3 {
		if a.StreckenBereit() || a.strecken.Load() != nil || a.streckenLaufen.Load() {
			t.Fatal("halbes Ergebnis, oder die Rechnung beginnt sofort noch einmal")
		}
	}
	l.gemeldet(t, 1)
	a.p.HaltIdx = halte
	a.streckenErst.Store(0)
	warteBis(t, "danach nicht bereit", a.StreckenBereit)
}

// Stürzt das Lesen der Wege ab, wartet niemand für immer darauf. Es gelten die bisherigen, und die nächste Prüfung liest noch einmal (#205).
func TestAbsturzWege(t *testing.T) {
	a := testAuskunft(t)
	l := neuesAbsturzLog()
	a.log = slog.New(l)
	pfad := filepath.Join(t.TempDir(), "strecken.json.gz")
	a.e.KarteStreckenDatei, a.e.KarteGleisePruefen = pfad, 0
	schreibe := func(mitte float64, um time.Time) {
		t.Helper()
		verlauf := gleise.Kodiere([]gleise.Punkt{{52.1, 13}, {52.15, mitte}, {52.2, 13}})
		if err := gleise.Schreibe(pfad, &gleise.Datei{Strecken: []gleise.Strecke{{Von: "B", Nach: "C", Meter: 11000, Stufen: []string{verlauf}}}}); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(pfad, um, um); err != nil {
			t.Fatal(err)
		}
	}
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	wege := func(kaputt bool) *fahrzeugWege {
		t.Helper()
		if l.bei.Store(nil); kaputt {
			s := "Verläufe der Fahrzeugkarte"
			l.bei.Store(&s)
		}
		w, err := a.neueFahrzeugWege(ctx, a.p)
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	t0 := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	schreibe(13.01, t0)
	if w := wege(true); w.gleis != nil || !w.fehlen(a.e) {
		t.Fatal("halb gelesene Wege gelten")
	}
	erste := wege(false)
	if erste.gleis == nil {
		t.Fatal("die Wege fehlen nach dem Absturz weiter")
	}
	schreibe(13.02, t0.Add(time.Hour))
	if w := wege(true); w != erste {
		t.Fatal("die bisherigen Wege gelten nicht weiter")
	}
	if w := wege(false); w.gleis == nil || w.gleis == erste.gleis {
		t.Fatal("die neue Datei kommt nicht an")
	}
	l.gemeldet(t, 2)
}

type weiterleitung func(*http.Request) (*http.Response, error)

func (f weiterleitung) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Stürzt das Laden einer Fläche von NINA ab, fehlt nur diese Warnung, mit Hinweis, und beim nächsten Mal ist sie da (#205).
func TestAbsturzNina(t *testing.T) {
	var version, abrufe atomic.Int32
	version.Store(1)
	srv := ninaTestServer(t, &version, &abrufe)
	defer srv.Close()
	n := NeueNina(srv.URL+"/api", []string{"mowas"}, 10*time.Minute, 10, "test", time.Second)
	kaputt := true
	n.Client.Transport = weiterleitung(func(r *http.Request) (*http.Response, error) {
		if kaputt && strings.Contains(r.URL.Path, "/mow.1.") {
			panic("kaputt")
		}
		return http.DefaultTransport.RoundTrip(r)
	})
	t0 := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	flaechen := func(um time.Time) (int, int) {
		t.Helper()
		st, err := n.Stand(context.Background(), um)
		if err != nil {
			t.Fatal(err)
		}
		return len(st.Warnungen["features"].([]any)), len(st.Hinweise)
	}
	if f, h := flaechen(t0); f != 1 || h != 1 {
		t.Fatalf("beim Absturz: %d Flächen, %d Hinweise", f, h)
	}
	kaputt = false
	if f, h := flaechen(t0.Add(time.Hour)); f != 2 || h != 0 {
		t.Fatalf("danach: %d Flächen, %d Hinweise", f, h)
	}
}

type absturzStatistik struct {
	statistikQuelle
	kaputt atomic.Bool
}

func (q *absturzStatistik) Statistik(ctx context.Context, tage int, toleranz time.Duration, dienste []string, g gattung.Regeln) (*Startzahlen, error) {
	if q.kaputt.Load() {
		panic("kaputt")
	}
	return q.statistikQuelle.Statistik(ctx, tage, toleranz, dienste, g)
}

// Stürzt das Rechnen der Startseite ab, bekommen alle, die warten, einen Fehler; ein Stand von vorher gilt weiter, und die nächste
// Frage rechnet neu (#205).
func TestAbsturzStartseite(t *testing.T) {
	a := testAuskunft(t)
	l := neuesAbsturzLog()
	a.log = slog.New(l)
	jetzt := a.jetzt()
	a.jetzt = func() time.Time { return jetzt }
	q := &absturzStatistik{statistikQuelle: statistikQuelle{testQuelle: a.q.(*testQuelle)}}
	a.q = q
	q.kaputt.Store(true)
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	if z, err := a.Startzahlen(ctx); err == nil || ctx.Err() != nil || z != nil {
		t.Fatalf("ohne Stand: %v, %v", z, err)
	}
	q.kaputt.Store(false)
	erster, err := a.Startzahlen(ctx)
	if err != nil {
		t.Fatal(err)
	}
	laeuft := func() bool { a.start.mu.Lock(); defer a.start.mu.Unlock(); return a.start.laeuft }
	q.kaputt.Store(true)
	jetzt = jetzt.Add(a.e.StartseiteTakt.D() + time.Second)
	if z, err := a.Startzahlen(ctx); z != erster || err != nil {
		t.Fatalf("der Stand von vorher gilt nicht: %v", err)
	}
	warteBis(t, "die Rechnung läuft für immer", func() bool { return !laeuft() })
	l.gemeldet(t, 2)
	q.kaputt.Store(false)
	a.Startzahlen(ctx)
	warteBis(t, "kein neuer Stand", func() bool { z, _ := a.Startzahlen(ctx); return z != nil && z != erster })
}

type absturzFahrplan struct {
	*wechselQuelle
	kaputt bool
	suche  bool // auch die Suche nach der neuesten Version stürzt ab
}

func (q *absturzFahrplan) NeuesteVersion(ctx context.Context, quelle string) (string, error) {
	if q.suche {
		panic("kaputt")
	}
	return q.wechselQuelle.NeuesteVersion(ctx, quelle)
}

func (q *absturzFahrplan) LadeFahrplan(ctx context.Context, quelle, v string, zone *time.Location) (*Fahrplan, error) {
	if q.kaputt {
		panic("kaputt")
	}
	return q.wechselQuelle.LadeFahrplan(ctx, quelle, v, zone)
}

// Stürzt das Laden eines neuen Fahrplans ab, gilt der bisherige weiter, alle Sperren sind frei, und der nächste Versuch gelingt (#205).
func TestAbsturzFahrplan(t *testing.T) {
	a, w := wechselAuskunft(t)
	q := &absturzFahrplan{w, true, true}
	a.q = q
	l := neuesAbsturzLog()
	a.log = slog.New(l)
	alt := a.p
	w.nr = 2
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	for _, q.suche = range []bool{true, false} {
		if err := a.aktualisiereFahrplan(ctx); err == nil || a.p != alt || a.Zustand().Fehler == "" {
			t.Fatalf("beim Absturz: %v, Fehler im Zustand %q", err, a.Zustand().Fehler)
		}
	}
	l.gemeldet(t, 2)
	q.kaputt = false
	jetzt := a.jetzt()
	a.jetzt = func() time.Time { return jetzt.Add(time.Hour) }
	if err := a.aktualisiereFahrplan(ctx); err != nil || a.p.Version != "v2" {
		t.Fatalf("danach: %v, %s", err, a.p.Version)
	}
}

type absturzLive struct {
	liveFake
	kaputt  atomic.Bool
	gefragt atomic.Int32
}

func (q *absturzLive) Live(ctx context.Context) ([]TabellenZahl, map[string]uint64, error) {
	if q.gefragt.Add(1); q.kaputt.Load() {
		panic("kaputt")
	}
	return q.liveFake.Live(ctx)
}

// Stürzt eine Messung im Takt ab, misst der nächste Takt wieder (#205).
func TestAbsturzImTakt(t *testing.T) {
	a := testAuskunft(t)
	l := neuesAbsturzLog()
	a.log = slog.New(l)
	q := &absturzLive{liveFake: liveFake{testQuelle: a.q.(*testQuelle), zeilen: 1000}}
	a.q = q
	q.kaputt.Store(true)
	a.e.LiveTakt = einstellungen.Dauer(time.Millisecond)
	ctx, stop := context.WithCancel(context.Background())
	fertig := make(chan struct{})
	go func() { defer close(fertig); a.messeLive(ctx) }()
	warteBis(t, "der Takt steht", func() bool { return q.gefragt.Load() >= 3 })
	q.kaputt.Store(false)
	warteBis(t, "kein Stand", func() bool { a.live.mu.Lock(); defer a.live.mu.Unlock(); return a.live.stand != nil })
	stop()
	<-fertig
	// ein Besucher bekommt nach einem Absturz den letzten Stand, wie nach einem Fehler der Datenbank
	letzter := a.live.stand
	a.live.bis = time.Time{}
	q.kaputt.Store(true)
	if st, err := a.Live(context.Background()); err != nil || st != letzter {
		t.Fatalf("nach dem Absturz: %v, %v", st, err)
	}
}

// Stürzt das Schreiben der Fahrplandatei ab, läuft der Dienst weiter, und es bleibt keine halbe Datei liegen (#205).
func TestAbsturzFahrplandatei(t *testing.T) {
	a := testAuskunft(t)
	l := neuesAbsturzLog()
	a.log, a.e.TagDateien = slog.New(l), t.TempDir()
	a.speichereFahrplan(nil)
	a.tagDateienLaufen.Wait()
	l.gemeldet(t, 1)
	if e, err := os.ReadDir(a.e.TagDateien); err != nil || len(e) > 0 {
		t.Fatalf("Reste: %v, %v", e, err)
	}
	a.speichereFahrplan(a.p)
	a.tagDateienLaufen.Wait()
	if _, err := os.Stat(a.fahrplanDateiPfad()); errors.Is(err, os.ErrNotExist) {
		t.Fatal("danach keine Datei")
	}
}
