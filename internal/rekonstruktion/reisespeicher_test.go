package rekonstruktion

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

// speicherQuelle ist die Testquelle mit einem Reisespeicher im Speicher.
type speicherQuelle struct {
	*testQuelle
	mu       sync.Mutex // Rechnung und Schreiben laufen in mehreren Goroutinen
	zeiten   map[string][]ReiseFahrt
	anfragen []Reiseanfrage
	geraeumt []time.Time
	gelesen  int
	stand    int
}

func (q *speicherQuelle) schluessel(k Reiseschluessel, d Datum) string {
	return strings.Join([]string{k.Von, k.Nach, d.String()}, "|") + "|" + string(rune('0'+k.Stand))
}
func (q *speicherQuelle) LiesReisezeiten(_ context.Context, k Reiseschluessel, tage []Datum) (map[Datum][]ReiseFahrt, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.gelesen++
	aus := map[Datum][]ReiseFahrt{}
	for _, d := range tage {
		if f, ok := q.zeiten[q.schluessel(k, d)]; ok {
			aus[d] = f
		}
	}
	return aus, nil
}
func (q *speicherQuelle) SchreibeReisezeiten(_ context.Context, k Reiseschluessel, d Datum, f []ReiseFahrt) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.zeiten[q.schluessel(k, d)] = f
	return nil
}
func (q *speicherQuelle) MerkeReiseanfrage(_ context.Context, r Reiseanfrage) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.anfragen = append(q.anfragen, r)
	return nil
}
func (q *speicherQuelle) GefragteReisen(_ context.Context, seit time.Time) ([]Reiseanfrage, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	var aus []Reiseanfrage
	for _, r := range q.anfragen {
		if !r.Gefragt.Before(seit) {
			aus = append(aus, r)
		}
	}
	return aus, nil
}
func (q *speicherQuelle) RaeumeReisenAuf(_ context.Context, stand int, vor time.Time) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.geraeumt, q.stand = append(q.geraeumt, vor), stand
	return nil
}

// absturzQuelle stürzt beim Lesen (vor den Tagen) oder beim Schreiben (in der Goroutine eines Tages) ab.
type absturzQuelle struct {
	*speicherQuelle
	beimLesen bool
}

func (q *absturzQuelle) LiesReisezeiten(ctx context.Context, k Reiseschluessel, tage []Datum) (map[Datum][]ReiseFahrt, error) {
	if q.beimLesen {
		panic("Absturz beim Lesen")
	}
	return q.speicherQuelle.LiesReisezeiten(ctx, k, tage)
}
func (q *absturzQuelle) SchreibeReisezeiten(context.Context, Reiseschluessel, Datum, []ReiseFahrt) error {
	panic("Absturz beim Schreiben")
}

// sicheresLog darf man lesen, während ein Tag im Hintergrund noch lädt und schreibt.
type sicheresLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *sicheresLog) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(b)
}

func (l *sicheresLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// Ein Absturz in einer Rechnung beendet nur sie: Wer wartet, bekommt einen Fehler, der Stapel steht im Log, und der Platz ist frei.
func TestReiseAbsturz(t *testing.T) {
	for _, beimLesen := range []bool{true, false} {
		p := testPlan(t)
		q := &absturzQuelle{&speicherQuelle{testQuelle: &testQuelle{p: p}, zeiten: map[string][]ReiseFahrt{}}, beimLesen}
		var log sicheresLog
		a, _ := NeueAuskunft(testEinstellungen(), q, NeueGeo("http://127.0.0.1:1", "", "test", time.Second), slog.New(slog.NewTextHandler(&log, nil)))
		a.jetzt = func() time.Time { return time.Unix(zeit(p, 12, 0)+86400, 0) }
		if err := a.Aktualisiere(context.Background()); err != nil {
			t.Fatal(err)
		}
		x, _, err := a.reiseAuftragFuer("halt:A", "halt:D", 7, 8, "alle", "", "")
		if err != nil {
			t.Fatal(err)
		}
		ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if _, err := x.warte(ctx); err == nil || ctx.Err() != nil {
			t.Errorf("beim Lesen %v: Fehler %v", beimLesen, err)
		}
		if n := len(a.plaetze.tage); n != 0 {
			t.Errorf("beim Lesen %v: %d Rechenplätze sind noch belegt", beimLesen, n)
		}
		if !strings.Contains(log.String(), "abgestürzt") || !strings.Contains(log.String(), "reisespeicher_test.go") {
			t.Errorf("beim Lesen %v: Log ohne Stapel: %s", beimLesen, log.String())
		}
	}
}

// Gerechnete Tage landen im Reisespeicher und überstehen einen Neustart: eine neue Auskunft liest sie, statt
// zu rechnen. Ein anderer Stand der Rechenweise rechnet neu. Der nächtliche Lauf räumt mit Stand und
// Aufbewahrung ab und ergänzt gefragte Strecken, ohne sie erneut zu merken.
func TestReisespeicher(t *testing.T) {
	p := testPlan(t)
	q := &speicherQuelle{testQuelle: &testQuelle{p: p}, zeiten: map[string][]ReiseFahrt{}}
	e := testEinstellungen()
	e.ReiseZeitenRasterMin, e.ReiseZeitenMaxTage = 30, 3 // gestern ist noch offen, sein Ergebnis bleibt nicht
	neu := func() *Auskunft {
		a, _ := NeueAuskunft(e, q, NeueGeo("http://127.0.0.1:1", "", "test", time.Second), slog.New(slog.NewTextHandler(io.Discard, nil)))
		a.jetzt = func() time.Time { return time.Unix(zeit(p, 12, 0)+86400, 0) }
		if err := a.Aktualisiere(context.Background()); err != nil {
			t.Fatal(err)
		}
		return a
	}
	schritte := func(a *Auskunft) string {
		var s []string
		if _, err := a.Reisezeiten(context.Background(), "halt:A", "halt:D", 7, 9, "alle", func(x ReiseSchritt) { s = append(s, x.Text) }); err != nil {
			t.Fatal(err)
		}
		return strings.Join(s, "\n")
	}
	if s := schritte(neu()); !strings.Contains(s, "Verbindungen laut Plan") || len(q.zeiten) != 2 || len(q.anfragen) != 1 || q.anfragen[0].Von != "halt:A" {
		t.Fatalf("erste Rechnung: %d gespeichert, %d Anfragen\n%s", len(q.zeiten), len(q.anfragen), s)
	}
	if s := schritte(neu()); strings.Count(s, "aus der Datenbank") != 2 {
		t.Fatalf("nach Neustart aus der Datenbank erwartet:\n%s", s)
	}
	e.ReiseZeitenStand++ // neue Rechenweise
	if s := schritte(neu()); !strings.Contains(s, "Verbindungen laut Plan") || len(q.zeiten) != 4 {
		t.Fatalf("neuer Stand rechnet neu: %d gespeichert\n%s", len(q.zeiten), s)
	}
	a := neu()
	vorher := len(q.anfragen)
	a.reiseNachrechnen(context.Background())
	if len(q.geraeumt) != 1 || q.stand != e.ReiseZeitenStand || !q.geraeumt[0].Equal(a.jetzt().Add(-e.ReiseZeitenAufbewahrung.D())) || len(q.anfragen) != vorher {
		t.Fatalf("nächtlicher Lauf: geräumt %v Stand %d, Anfragen %d → %d", q.geraeumt, q.stand, vorher, len(q.anfragen))
	}
}

// Gestern kann sich noch ändern: Sein Ergebnis gilt nur kurz und kommt nicht in die Datenbank, und nachts rechnet ihn niemand. Erst
// wenn er geschlossen ist, bleibt es (bis 0.18.27 stand gestern für immer so da, wie er am nächsten Morgen aussah).
func TestReiseOffenerTagBleibtNicht(t *testing.T) {
	p, bq := einfacheQuelle(t)
	bq.meldungen = []betriebsMeldung{melde(p, testTag, 0, 2, uhr(8, 0), uhr(8, 0), 0), melde(p, testTag, 4, 1, uhr(8, 0), uhr(8, 0), 0)}
	b := neuerBetrieb(t, bq, testTag, 32, testTag, func(e *einstellungen.Auskunft) { e.ReiseZeitenRasterMin, e.ReiseZeitenMaxTage = 60, 1 })
	q := &speicherQuelle{zeiten: map[string][]ReiseFahrt{}}
	b.a.q = struct {
		*betriebsQuelle
		*reiseTabelle
	}{bq, (*reiseTabelle)(q)}
	b.schritt(0)
	ankunft := func() int {
		x, err := b.a.Reisezeiten(context.Background(), "halt:A", "halt:C", 8, 9, "alle", nil)
		if err != nil {
			t.Fatal(err)
		}
		return *x.Abfahrten[0].Fahrten[0].IstMin
	}
	vorher := ankunft()
	// um 8:20 am Tag darauf kommt eine Berichtigung: Beide Züge nach C waren 30 Minuten später da
	bq.meldungen = append(bq.meldungen, melde(p, testTag, 0, 2, uhr(32, 20), uhr(8, 20), 30), melde(p, testTag, 4, 1, uhr(32, 20), uhr(8, 15), 30))
	for range 4 {
		b.schritt(10 * time.Minute)
	}
	if n := ankunft(); n != vorher+30 || len(q.zeiten) != 0 {
		t.Fatalf("nach der Berichtigung %d Minuten statt %d, %d Ergebnisse gespeichert", n, vorher+30, len(q.zeiten))
	}
	b.vor(time.Hour)
	b.a.reise = reiseSpeicher{}
	b.a.reiseNachrechnen(context.Background())
	if len(b.a.reise.m) != 0 || len(q.zeiten) != 0 {
		t.Errorf("nachts gerechnet, obwohl es nicht bleiben kann: %d", len(b.a.reise.m))
	}
	for !b.a.tage[testTag].Abgeschlossen() {
		b.schritt(30 * time.Minute)
	}
	b.a.e.ReiseZeitenMaxTage = 3
	b.a.reiseNachrechnen(context.Background())
	if f := q.zeiten[q.schluessel(Reiseschluessel{Stand: b.a.e.ReiseZeitenStand, Von: "Anfang", Nach: "Christusplatz"}, testTag)]; len(f) != 1 || *f[0].IstMin != vorher+30 {
		t.Errorf("abgeschlossen und nicht gespeichert: %+v", q.zeiten)
	}
}

// Das Ergebnis eines offenen Tages gilt auskunft.reise_zeiten_nachlauf ab seiner Rechnung, auch wenn eine spätere Rechnung es
// übernimmt: So lange gilt deren Antwort. Danach bekommt sie eine Minute lang nur noch, wer auf genau diese Rechnung wartete.
func TestReiseGiltAbIhrerRechnung(t *testing.T) {
	api := &apiReise{hoechstens: 1, darf: func() error { return nil }, frist: time.Minute, fertig: func(time.Duration) {}}
	for name, f := range map[string]struct {
		api     *apiReise
		auftrag string        // „seiner“: die Nummer der Rechnung
		nach    time.Duration // so lange nach dem Ablauf fragt er wieder; die Rechnung endete 30 s davor
		neu     bool
	}{
		"gilt noch":                  {nil, "", -time.Second, false},
		"neue Frage":                 {nil, "", 0, true},
		"fremder Auftrag":            {nil, "fremd", 0, true},
		"holt ab":                    {nil, "seiner", 0, false},
		"zu spät":                    {nil, "seiner", 30 * time.Second, true},
		"Programm fragt weiter":      {api, "", 0, false},
		"Programm kommt später dazu": {api, "", 30 * time.Second, true},
		"seiner, gilt noch":          {nil, "seiner", -time.Second, false},
		"fremder Auftrag, gilt noch": {nil, "fremd", -time.Second, false},
	} {
		t.Run(name, func(t *testing.T) {
			a := testAuskunft(t)
			jetzt := time.Unix(zeit(a.p, 12, 0)+86400, 0)
			a.jetzt = func() time.Time { return jetzt }
			a.e.ReiseZeitenMaxTage = 1
			frage := func(art, auftrag string) (*reiseAuftrag, time.Time) {
				x, geh, err := a.reiseAuftragMit("halt:A", "halt:D", 7, 9, art, auftrag, "", f.api)
				if err != nil {
					t.Fatal(err)
				}
				defer geh()
				ant, err := x.warte(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				return x, ant.bis
			}
			soll := jetzt.Add(a.e.ReiseZeitenNachlauf.D())
			if _, bis := frage("alle", ""); !bis.Equal(soll) {
				t.Fatalf("gerechnet: gilt bis %v statt %v", bis, soll)
			}
			jetzt = soll.Add(-30 * time.Second)
			x, bis := frage("werktag", "") // derselbe Tag, aus dem Arbeitsspeicher
			if !bis.Equal(soll) {
				t.Fatalf("übernommen: gilt bis %v statt %v", bis, soll)
			}
			jetzt = soll.Add(f.nach)
			if f.auftrag == "seiner" {
				f.auftrag = x.id
			}
			y, bis := frage("werktag", f.auftrag)
			if y != x != f.neu {
				t.Errorf("neue Rechnung: %v", y != x)
			}
			if f.neu && !bis.Equal(jetzt.Add(a.e.ReiseZeitenNachlauf.D())) {
				t.Errorf("die neue gilt bis %v", bis)
			}
		})
	}
}

// Eine Reise gilt nicht länger als der Beginn der Aufzeichnung, aus dem sie ihre Tage nahm: Ein früherer brächte weitere.
func TestReiseGiltSoLangeWieDerBeginn(t *testing.T) {
	a := testAuskunft(t)
	jetzt := time.Unix(zeit(a.p, 12, 0)+86400, 0)
	a.jetzt = func() time.Time { return jetzt }
	a.q = &zeitraumQuelle{testQuelle: a.q.(*testQuelle), erster: testTag.Zeit()}
	gelesen := jetzt
	a.aufzeichnungsbeginn(context.Background())
	jetzt = jetzt.Add(50 * time.Minute)
	ant, err := a.Reisezeiten(context.Background(), "halt:A", "halt:D", 7, 9, "alle", nil)
	if err != nil || !ant.bis.Equal(gelesen.Add(time.Hour)) {
		t.Fatalf("gilt bis %v statt %v, %v", ant.bis, gelesen.Add(time.Hour), err)
	}
}

// Hat der Fahrplan an einem Tag mitten in seinem Zeitraum keine Fahrt, bleibt weder das Ergebnis dieses Tages noch das des nächsten, der
// ihn als Vortag braucht. Beantwortet wird die Frage trotzdem.
func TestReiseNebenLueckeImFahrplan(t *testing.T) {
	p := testPlan(t)
	p.Kalender[0].Minus = []Datum{testTag}
	q := &speicherQuelle{testQuelle: &testQuelle{p: p}, zeiten: map[string][]ReiseFahrt{}}
	e := testEinstellungen()
	e.ReiseZeitenMaxTage = 4 // testTag-1 bis testTag+2
	a, _ := NeueAuskunft(e, q, NeueGeo("http://127.0.0.1:1", "", "test", time.Second), slog.New(slog.DiscardHandler))
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 12, 0), 0).AddDate(0, 0, 3) }
	if err := a.Aktualisiere(context.Background()); err != nil {
		t.Fatal(err)
	}
	// der jüngste Tag, testTag+2, ist noch offen; testTag+1 wäre es nicht mehr
	x, err := a.Reisezeiten(context.Background(), "halt:A", "halt:D", 7, 9, "alle", nil)
	if err != nil || len(x.Tage) != 4 {
		t.Fatalf("%+v %v", x, err)
	}
	k := Reiseschluessel{Stand: e.ReiseZeitenStand, Von: x.Von.Name, Nach: x.Nach.Name}
	for d, soll := range map[Datum]bool{testTag - 1: true, testTag: false, testTag + 1: false, testTag + 2: false} {
		if _, da := q.zeiten[q.schluessel(k, d)]; da != soll {
			t.Errorf("%s gespeichert: %v", d, da)
		}
	}
}

// reiseTabelle ist speicherQuelle ohne Fahrplan und Echtzeit.
type reiseTabelle speicherQuelle

func (q *reiseTabelle) LiesReisezeiten(ctx context.Context, k Reiseschluessel, tage []Datum) (map[Datum][]ReiseFahrt, error) {
	return (*speicherQuelle)(q).LiesReisezeiten(ctx, k, tage)
}
func (q *reiseTabelle) SchreibeReisezeiten(ctx context.Context, k Reiseschluessel, d Datum, f []ReiseFahrt) error {
	return (*speicherQuelle)(q).SchreibeReisezeiten(ctx, k, d, f)
}
func (q *reiseTabelle) MerkeReiseanfrage(ctx context.Context, r Reiseanfrage) error {
	return (*speicherQuelle)(q).MerkeReiseanfrage(ctx, r)
}
func (q *reiseTabelle) GefragteReisen(ctx context.Context, seit time.Time) ([]Reiseanfrage, error) {
	return (*speicherQuelle)(q).GefragteReisen(ctx, seit)
}
func (q *reiseTabelle) RaeumeReisenAuf(ctx context.Context, stand int, vor time.Time) error {
	return (*speicherQuelle)(q).RaeumeReisenAuf(ctx, stand, vor)
}
