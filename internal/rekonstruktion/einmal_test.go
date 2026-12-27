package rekonstruktion

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/gleise"
)

// Fehlt eine Lage im Speicher, rechnen gleiche Fragen zur selben Zeit sie einmal (#213).
func TestGleicheLageRechnetEinmal(t *testing.T) {
	a := testAuskunft(t)
	mitEchtzeitF1(t, a)
	jetzt := a.jetzt()
	const fragen = 24
	lagen := make([]*Kartenlage, fragen)
	var wg sync.WaitGroup
	a.karte.mu.Lock() // jede Rechnung holt hier das Streckennetz
	for i := range fragen {
		wg.Go(func() {
			k, err := a.KartenlageIm(context.Background(), jetzt, true, verkehrAus(""), nil)
			if err != nil {
				t.Error(err)
			}
			lagen[i] = k
		})
	}
	time.Sleep(100 * time.Millisecond) // alle sind da
	a.karte.mu.Unlock()
	wg.Wait()
	verschiedene := map[*Kartenlage]bool{}
	for _, k := range lagen {
		verschiedene[k] = true
	}
	if len(verschiedene) != 1 || len(a.karte.gleiche.m) != 0 {
		t.Fatalf("%d Rechnungen für %d gleiche Fragen, %d laufen noch", len(verschiedene), fragen, len(a.karte.gleiche.m))
	}
}

// merkeProbe fragt über merke nach einem Wert, den kein Speicher behält.
type merkeProbe struct {
	b          *betrieb
	gleiche    rechnungen[string, int32]
	rechnungen atomic.Int32
	rechne     func(ctx context.Context, nr int32) error
}

func (m *merkeProbe) frage(ctx context.Context) (int32, tagHerkunft, error) {
	ctx, s := m.b.a.mitHerkunft(ctx)
	n, err := merke(ctx, m.b.a, m.b.a.p, &m.gleiche, "k", false, func() (gemerkt[int32], bool) { return gemerkt[int32]{}, false }, func(gemerkt[int32]) {},
		func(ctx context.Context) (int32, error) {
			nr := m.rechnungen.Add(1)
			if _, err := m.b.a.tag(ctx, m.b.a.p, testTag); err != nil {
				return 0, err
			}
			return nr, m.rechne(ctx, nr)
		})
	return n, s.herkunft(), err
}

// Wer auf die Rechnung eines anderen wartet, bekommt nichts Schlechteres als eine eigene: ihre Herkunft, ihren Fehler, aber nicht das
// Ende einer fremden Anfrage, keinen Stand von vor einer Änderung und auch nach einem Absturz eine Antwort.
func TestWartenAufGleicheRechnung(t *testing.T) {
	for _, x := range []struct {
		was        string
		tu         func(b *betrieb, stop context.CancelFunc) error // während die erste Rechnung läuft und andere warten
		wert       int32
		rechnungen int32
		fehler     bool
	}{
		{"nichts", func(*betrieb, context.CancelFunc) error { return nil }, 1, 1, false},
		{"Fehler", func(*betrieb, context.CancelFunc) error { return errStoerung }, 0, 1, true},
		{"Absturz", func(*betrieb, context.CancelFunc) error { panic("kaputt") }, 0, 1, true},
		{"die erste Anfrage endet", func(_ *betrieb, stop context.CancelFunc) error { stop(); return context.Canceled }, 2, 2, false},
		{"ein Tag ändert sich", func(b *betrieb, _ context.CancelFunc) error { b.a.tage[testTag].fassung.Add(1); return nil }, 2, 2, false},
		{"Beiwerk ändert sich", func(b *betrieb, _ context.CancelFunc) error { b.a.BeiwerkNeu(); return nil }, 2, 2, false},
	} {
		t.Run(x.was, func(t *testing.T) {
			_, b := herkunftBetrieb(t, true) // der Testtag bleibt offen
			if _, err := b.a.tag(context.Background(), b.a.p, testTag); err != nil {
				t.Fatal(err)
			}
			laeuft, weiter := make(chan struct{}), make(chan struct{})
			ctx, stop := context.WithCancel(context.Background())
			defer stop()
			m := &merkeProbe{b: b, rechne: func(_ context.Context, nr int32) error {
				if nr > 1 {
					time.Sleep(20 * time.Millisecond)
					return nil
				}
				close(laeuft)
				<-weiter
				return x.tu(b, stop)
			}}
			go func() {
				defer func() { recover() }() // wie der Webserver
				m.frage(ctx)
			}()
			<-laeuft
			var wg sync.WaitGroup
			for range 8 {
				wg.Go(func() {
					frist, ende := context.WithTimeout(context.Background(), 5*time.Second)
					defer ende()
					n, h, err := m.frage(frist)
					if n != x.wert || (err != nil) != x.fehler || errors.Is(err, context.DeadlineExceeded) {
						t.Errorf("%d, %v", n, err)
					}
					if !x.fehler && (h.tage != 1 || len(h.offen) != 1) {
						t.Errorf("Herkunft %+v", h)
					}
				})
			}
			time.Sleep(50 * time.Millisecond)
			close(weiter)
			wg.Wait()
			if n := m.rechnungen.Load(); n != x.rechnungen {
				t.Errorf("%d Rechnungen statt %d", n, x.rechnungen)
			}
		})
	}
	// Wer nicht mehr warten will, geht
	_, b := herkunftBetrieb(t, true)
	laeuft, weiter := make(chan struct{}), make(chan struct{})
	m := &merkeProbe{b: b, rechne: func(context.Context, int32) error { close(laeuft); <-weiter; return nil }}
	go m.frage(context.Background())
	<-laeuft
	ctx, stop := context.WithCancel(context.Background())
	stop()
	if _, _, err := m.frage(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("wartet trotz Abbruch: %v", err)
	}
	close(weiter)
}

// Laden viele Anfragen zugleich die Gleise, liest eine die Datei, und der Zähler des Beiwerks steigt einmal. Eine unlesbare versucht
// nicht jede noch einmal (#213).
func TestGleiseLiestEineAnfrage(t *testing.T) {
	a := testAuskunft(t)
	log := &sicheresLog{}
	a.log = slog.New(slog.NewTextHandler(log, nil))
	pfad := filepath.Join(t.TempDir(), "strecken.json.gz")
	a.e.KarteStreckenDatei, a.e.KarteGleisePruefen = pfad, einstellungen.Dauer(time.Minute)
	lies := func(p *Fahrplan) (verschiedene map[*gleisStrecken]bool) {
		var mu sync.Mutex
		var wg sync.WaitGroup
		verschiedene = map[*gleisStrecken]bool{}
		los := make(chan struct{})
		for range 8 {
			wg.Go(func() {
				<-los
				g := a.gleisStreckenVon(context.Background(), p)
				mu.Lock()
				defer mu.Unlock()
				verschiedene[g] = true
			})
		}
		close(los)
		wg.Wait()
		return verschiedene
	}
	if err := os.WriteFile(pfad, []byte("halb kopiert"), 0o644); err != nil {
		t.Fatal(err)
	}
	vorher := a.Beiwerk()
	if g := lies(a.p); !g[nil] || len(g) != 1 || strings.Count(log.String(), "nicht lesbar") != 1 || a.Beiwerk() != vorher {
		t.Fatalf("unlesbar: %v, Zähler %+d\n%s", g, a.Beiwerk()-vorher, log)
	}
	verlauf := gleise.Kodiere([]gleise.Punkt{{52.1, 13}, {52.15, 13.01}, {52.2, 13}})
	if err := gleise.Schreibe(pfad, &gleise.Datei{Strecken: []gleise.Strecke{{Von: "B", Nach: "C", Meter: 11000, Stufen: []string{verlauf}}}}); err != nil {
		t.Fatal(err)
	}
	if g := lies(a.p); g[nil] || len(g) != 1 || a.Beiwerk() != vorher+1 {
		t.Fatalf("%d verschiedene, Zähler %+d", len(g), a.Beiwerk()-vorher)
	}
}

// Was zu einem Fahrplan entsteht, der nicht gilt, lässt den Zähler stehen: Sonst rechnete danach alles umsonst neu (#213).
func TestBeiwerkZaehltNurGeltendes(t *testing.T) {
	a, _ := wechselAuskunft(t)
	alt := testPlan(t) // etwa der frühere Fahrplan, der einen alten Tag schließt
	vorher := a.Beiwerk()
	if a.benenneStationen(alt) == nil || a.gleisStreckenVon(context.Background(), alt) == nil {
		t.Fatal("nichts entstanden")
	}
	a.rechneFahrtStrecken(alt)
	a.wegeNeu(nil, a.liesFahrzeugWege(alt, nil))
	if a.Beiwerk() != vorher {
		t.Fatalf("Zähler %+d", a.Beiwerk()-vorher)
	}
	a.rechneFahrtStrecken(a.p)
	if a.Beiwerk() != vorher+1 {
		t.Fatalf("Geltendes zählt nicht: %+d", a.Beiwerk()-vorher)
	}
}

// haltendeGleise lässt die erste Suche nach Gleisen hängen, bis ihre Anfrage endet.
type haltendeGleise struct {
	Quelle
	n    atomic.Int32
	erst chan struct{}
}

func (q *haltendeGleise) TafelGleise(ctx context.Context, _, _ Datum, _ []string) (map[irisSchluessel][2]string, error) {
	if q.n.Add(1) == 1 {
		close(q.erst)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return map[irisSchluessel][2]string{}, nil
}

// Geht ein Besucher, während seine Reise noch eine Adresse oder die Gleise sucht, bekommt ein anderer mit derselben Frage trotzdem die
// ganze Antwort: Er rechnet neu, statt das abgebrochene Ergebnis zu erben.
func TestWarteterErbtKeinenAbbruch(t *testing.T) {
	for _, was := range []string{"Adresse", "Gleise"} {
		t.Run(was, func(t *testing.T) {
			_, b := herkunftBetrieb(t, false)
			for i := range b.a.p.Fahrten {
				b.a.p.Fahrten[i].Nummer = "101" // nur Züge haben Gleise
			}
			erst, nach := make(chan struct{}), "halt:C"
			if was == "Gleise" {
				b.a.q = &haltendeGleise{Quelle: b.a.q, erst: erst}
			} else {
				nach = "Christusplatz 1, Stadt"
				var n atomic.Int32
				photon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if n.Add(1) == 1 {
						close(erst)
						<-r.Context().Done()
						return
					}
					h := b.a.p.Halte[b.a.p.HaltNach["C"]]
					fmt.Fprintf(w, `{"features":[{"geometry":{"coordinates":[%f,%f]},"properties":{"name":"Christusplatz","city":"Stadt","countrycode":"DE"}}]}`, h.Lon, h.Lat)
				}))
				defer photon.Close()
				b.a.geo.URL, b.a.geo.Client = photon.URL, photon.Client()
			}
			ab := time.Unix(testTag.Basis(b.a.p.Zone)+int64(uhr(8, 0)), 0)
			geht, stop := context.WithCancel(context.Background())
			defer stop()
			weg := make(chan error, 1)
			go func() { _, err := b.a.Reise(geht, "halt:A", nach, ab); weg <- err }()
			<-erst
			type ergebnis struct {
				ant *Antwort
				err error
			}
			bleibt := make(chan ergebnis, 1)
			go func() { ant, err := b.a.Reise(context.Background(), "halt:A", nach, ab); bleibt <- ergebnis{ant, err} }()
			time.Sleep(50 * time.Millisecond) // er wartet
			stop()
			if err := <-weg; !errors.Is(err, context.Canceled) {
				t.Errorf("wer ging: %v", err)
			}
			x := <-bleibt
			if x.err != nil {
				t.Fatalf("wer wartete: %v", x.err)
			}
			if !x.ant.Realistisch.Erreicht || len(x.ant.Hinweise) > 0 {
				t.Fatalf("erreicht %v, Hinweise %q", x.ant.Realistisch.Erreicht, x.ant.Hinweise)
			}
		})
	}
}

// Wer geht, wartet nicht weiter auf die Streckendatei, die ein anderer liest.
func TestGleiseWartenEndetMitDerAnfrage(t *testing.T) {
	a := testAuskunft(t)
	a.e.KarteStreckenDatei = "strecken.json.gz"
	a.karte.gleisLesen.Lock()
	defer a.karte.gleisLesen.Unlock()
	ctx, stop := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer stop()
	beginn := time.Now()
	if a.gleisStreckenVon(ctx, a.p); time.Since(beginn) > 5*time.Second {
		t.Error("wartet weiter")
	}
}
