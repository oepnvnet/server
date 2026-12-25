package planer

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/abruf"
	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/rohspeicher"
)

var ctx = context.Background()

type testUhr struct{ t time.Time }

func (u *testUhr) Jetzt() time.Time { return u.t }
func (u *testUhr) Schlafe(ctx context.Context, d time.Duration) error {
	if d > 0 {
		u.t = u.t.Add(d)
	}
	return ctx.Err()
}

type testQuelle struct{ anfragen []abruf.Anfrage }

func (q testQuelle) Anfragen(context.Context, time.Time) ([]abruf.Anfrage, error) {
	return q.anfragen, nil
}

type antwort func() (abruf.Ergebnis, error)

type testHoler struct {
	antworten []antwort
	aufrufe   int
	grenze    int64 // der letzten Anfrage
}

func (h *testHoler) Hole(_ context.Context, a abruf.Anfrage) (abruf.Ergebnis, error) {
	h.grenze = a.MaxGroesse
	i := min(h.aufrufe, len(h.antworten)-1)
	h.aufrufe++
	return h.antworten[i]()
}

type testSpeicher struct{ d []rohspeicher.Datensatz }

func (s *testSpeicher) Schreibe(d rohspeicher.Datensatz) (rohspeicher.Statistik, error) {
	s.d = append(s.d, d)
	return rohspeicher.Statistik{RohBytes: len(d.Inhalt)}, nil
}

func (s *testSpeicher) arten() string {
	var a []string
	for _, d := range s.d {
		if d.Art == rohspeicher.ArtBetrieb {
			a = append(a, d.Meta["ereignis"])
		} else {
			a = append(a, fmt.Sprint(d.Art))
		}
	}
	return strings.Join(a, ",")
}

type testBeob struct {
	erfolge, fehler int
	luecken         []string
}

func (b *testBeob) Abruf(_ string, _ rohspeicher.Statistik, erfolg bool, _ string, _ time.Time) {
	if erfolg {
		b.erfolge++
	} else {
		b.fehler++
	}
}
func (b *testBeob) Luecke(_ string, offen bool, grund string, _ time.Time) {
	b.luecken = append(b.luecken, fmt.Sprintf("%v:%s", offen, grund))
}
func (b *testBeob) Budget(string, int) {}

var (
	ok     antwort = func() (abruf.Ergebnis, error) { return abruf.Ergebnis{Status: 200, Inhalt: []byte("x")}, nil }
	gleich antwort = func() (abruf.Ergebnis, error) { return abruf.Ergebnis{Status: 304, Unveraendert: true}, nil }
	netz   antwort = func() (abruf.Ergebnis, error) {
		return abruf.Ergebnis{}, &abruf.Fehler{Art: abruf.FehlerNetz, Meldung: "Netz weg"}
	}
	server antwort = func() (abruf.Ergebnis, error) {
		return abruf.Ergebnis{}, &abruf.Fehler{Art: abruf.FehlerServer, Status: 503, Meldung: "Wartung"}
	}
	anfrage antwort = func() (abruf.Ergebnis, error) {
		return abruf.Ergebnis{}, &abruf.Fehler{Art: abruf.FehlerAnfrage, Status: 404, Meldung: "fehlt"}
	}
)

type aufbau struct {
	p *Planer
	l Lauf
	z *LaufZustand
	h *testHoler
	s *testSpeicher
	b *testBeob
	u *testUhr
}

func baue(anzahl int, mod func(*einstellungen.Quelle), antworten ...antwort) *aufbau {
	e := einstellungen.NeueQuelleVorlage()
	e.URLs = []string{"https://x.test"}
	e.Wiederholungen = 0
	e.WiederholungsPause = einstellungen.Dauer(time.Second)
	if mod != nil {
		mod(&e)
	}
	var a []abruf.Anfrage
	for i := 0; i < anzahl; i++ {
		a = append(a, abruf.Anfrage{Strom: fmt.Sprintf("s%d", i), URL: "https://x.test"})
	}
	x := &aufbau{h: &testHoler{antworten: antworten}, s: &testSpeicher{}, b: &testBeob{}, u: &testUhr{t: time.Date(2026, 10, 5, 10, 0, 30, 0, time.UTC)}}
	x.p = Neu(x.h, x.b, x.u, slog.New(slog.NewTextHandler(io.Discard, nil)))
	x.l = Lauf{Name: "q", Quelle: testQuelle{anfragen: a}, E: e, Speicher: x.s}
	x.z = NeuerLaufZustand()
	return x
}

func TestErfolgSchreibtAntwort(t *testing.T) {
	x := baue(1, nil, ok)
	x.p.Takt(ctx, x.l, x.z)
	if len(x.s.d) != 1 || x.s.d[0].Art != rohspeicher.ArtAntwort || x.s.d[0].Strom != "s0" || x.b.erfolge != 1 {
		t.Fatalf("%+v, Beobachter %+v", x.s.d, x.b)
	}
}

func TestUnveraendertWirdGespeichert(t *testing.T) {
	x := baue(1, nil, gleich)
	x.p.Takt(ctx, x.l, x.z)
	if len(x.s.d) != 1 || x.s.d[0].Art != rohspeicher.ArtUnveraendert {
		t.Fatalf("%+v", x.s.d)
	}
}

func TestGleicherInhaltWirdUnveraendert(t *testing.T) {
	anders := func() (abruf.Ergebnis, error) { return abruf.Ergebnis{Status: 200, Inhalt: []byte("y")}, nil }
	x := baue(1, nil, ok, ok, anders, ok)
	c := abruf.NeuerClient(time.Second, 1<<20, "test", nil)
	x.p.SetzeInhaltsvergleich(c.GleicherInhalt)
	for range 4 {
		x.p.Takt(ctx, x.l, x.z)
		x.u.t = x.u.t.Add(time.Hour)
	}
	if got := x.s.arten(); got != "1,2,1,1" || x.s.d[1].Meta["gleich"] != "inhalt" || x.s.d[1].Inhalt != nil || x.b.erfolge != 4 {
		t.Fatalf("Arten %s, Meta %v", got, x.s.d[1].Meta)
	}
	// ohne Inhaltsvergleich bleibt jede Antwort vollständig
	y := baue(1, nil, ok, ok)
	y.p.Takt(ctx, y.l, y.z)
	y.u.t = y.u.t.Add(time.Hour)
	y.p.Takt(ctx, y.l, y.z)
	if got := y.s.arten(); got != "1,1" {
		t.Fatalf("ohne Vergleich: %s", got)
	}
}

func TestWiederholungBeiServerfehler(t *testing.T) {
	x := baue(1, func(e *einstellungen.Quelle) { e.Wiederholungen = 3 }, server, server, ok)
	start := x.u.t
	x.p.Takt(ctx, x.l, x.z)
	if x.h.aufrufe != 3 || x.s.arten() != "1" {
		t.Fatalf("Aufrufe %d, gespeichert %s", x.h.aufrufe, x.s.arten())
	}
	if x.u.t.Sub(start) != 3*time.Second {
		t.Fatalf("Pausen ergeben %s, erwartet 1s + 2s", x.u.t.Sub(start))
	}
}

func TestSchutzschalterOeffnetUndSchliesst(t *testing.T) {
	x := baue(1, func(e *einstellungen.Quelle) {
		e.SchutzschalterNach = 2
		e.SchutzschalterPause = einstellungen.Dauer(7 * time.Minute)
	}, netz, netz, ok)
	x.p.Takt(ctx, x.l, x.z)
	if x.z.LueckeOffen() {
		t.Fatal("nach einem Fehlschlag noch keine Lücke erwartet")
	}
	x.p.Takt(ctx, x.l, x.z)
	if !x.z.LueckeOffen() || !x.z.PausiertBis().Equal(x.u.t.Add(7*time.Minute)) {
		t.Fatalf("Schutzschalter: Lücke %v, pausiert bis %s", x.z.LueckeOffen(), x.z.PausiertBis())
	}
	x.p.Takt(ctx, x.l, x.z)
	if x.h.aufrufe != 2 {
		t.Fatalf("während der Pause kein Abruf erwartet, %d Aufrufe", x.h.aufrufe)
	}
	x.u.t = x.u.t.Add(7 * time.Minute)
	x.p.Takt(ctx, x.l, x.z)
	if x.z.LueckeOffen() || strings.Join(x.b.luecken, ";") != "true:schutzschalter;false:" {
		t.Fatalf("Lücken: %v", x.b.luecken)
	}
	if got := x.s.arten(); got != "3,3,luecke_beginn,1,luecke_ende" {
		t.Fatalf("gespeichert: %s", got)
	}
}

func TestKontingentPausiertNachRetryAfter(t *testing.T) {
	x := baue(2, nil, func() (abruf.Ergebnis, error) {
		return abruf.Ergebnis{}, &abruf.Fehler{Art: abruf.FehlerKontingent, Status: 429, WiederholenNach: 2 * time.Minute, Meldung: "429"}
	})
	x.p.Takt(ctx, x.l, x.z)
	if !x.z.PausiertBis().Equal(x.u.t.Add(2*time.Minute)) || x.h.aufrufe != 1 || strings.Join(x.b.luecken, ";") != "true:kontingent" {
		t.Fatalf("pausiert bis %s, Aufrufe %d, Lücken %v", x.z.PausiertBis(), x.h.aufrufe, x.b.luecken)
	}
}

// hostHoler antwortet je Host der Adresse mit einer eigenen Folge von Antworten.
type hostHoler struct {
	antworten map[string][]antwort
	aufrufe   map[string]int
}

func (h *hostHoler) Hole(_ context.Context, a abruf.Anfrage) (abruf.Ergebnis, error) {
	host := hostVon(a.URL)
	f := h.antworten[host]
	i := min(h.aufrufe[host], len(f)-1)
	h.aufrufe[host]++
	return f[i]()
}

func grenze(nach time.Duration) antwort {
	return func() (abruf.Ergebnis, error) {
		return abruf.Ergebnis{}, &abruf.Fehler{Art: abruf.FehlerKontingent, Status: 429, WiederholenNach: nach, Meldung: "429"}
	}
}

// baueHosts: je Adresse eine Anfrage, Antworten je Host.
func baueHosts(mod func(*einstellungen.Quelle), urls []string, antworten map[string][]antwort) (*aufbau, *hostHoler) {
	x := baue(0, mod)
	h := &hostHoler{antworten: antworten, aufrufe: map[string]int{}}
	x.p = Neu(h, x.b, x.u, slog.New(slog.NewTextHandler(io.Discard, nil)))
	var a []abruf.Anfrage
	for i, u := range urls {
		a = append(a, abruf.Anfrage{Strom: fmt.Sprintf("s%d", i), URL: u})
	}
	x.l.Quelle = testQuelle{anfragen: a}
	return x, h
}

func TestKontingentPausiertNurDenHost(t *testing.T) {
	urls := []string{"https://a.test/1", "https://b.test/1", "https://a.test/2", "https://b.test/2"}
	x, h := baueHosts(nil, urls, map[string][]antwort{"a.test": {grenze(2 * time.Minute), ok}, "b.test": {ok}})
	start := x.u.t
	x.p.Takt(ctx, x.l, x.z)
	if x.z.LueckeOffen() || len(x.b.luecken) != 0 || !x.z.PausiertBis().IsZero() {
		t.Fatalf("eine Abrufgrenze bei a.test soll die Quelle nicht anhalten: Lücken %v, pausiert bis %s", x.b.luecken, x.z.PausiertBis())
	}
	if h.aufrufe["a.test"] != 1 || h.aufrufe["b.test"] != 2 || !x.z.HostPausiertBis("a.test").Equal(start.Add(2*time.Minute)) {
		t.Fatalf("Aufrufe %v, a.test pausiert bis %s", h.aufrufe, x.z.HostPausiertBis("a.test"))
	}
	if got := x.s.arten(); got != "3,1,1" || x.s.d[0].Status != 429 {
		t.Fatalf("gespeichert: %s (Fehler-Datensatz von a.test, Antworten von b.test erwartet)", got)
	}
	// während der Pause von a.test läuft b.test weiter
	x.u.t = start.Add(time.Minute)
	x.p.Takt(ctx, x.l, x.z)
	if h.aufrufe["a.test"] != 1 || h.aufrufe["b.test"] != 4 {
		t.Fatalf("in der Pause von a.test: Aufrufe %v", h.aufrufe)
	}
	// nach der Pause fragt der Planer a.test wieder ab und vergisst die Pause
	x.u.t = start.Add(2 * time.Minute)
	x.p.Takt(ctx, x.l, x.z)
	if h.aufrufe["a.test"] != 3 || !x.z.HostPausiertBis("a.test").IsZero() || len(x.b.luecken) != 0 {
		t.Fatalf("nach der Pause: Aufrufe %v, a.test pausiert bis %s, Lücken %v", h.aufrufe, x.z.HostPausiertBis("a.test"), x.b.luecken)
	}
}

func TestKontingentAllerHostsPausiertDieQuelle(t *testing.T) {
	urls := []string{"https://a.test/1", "https://b.test/1"}
	x, h := baueHosts(nil, urls, map[string][]antwort{"a.test": {grenze(3 * time.Minute)}, "b.test": {grenze(time.Minute), ok}})
	start := x.u.t
	x.p.Takt(ctx, x.l, x.z)
	// beide Hosts pausieren: die Quelle pausiert bis zum Ende der frühesten Hostpause, mit Lücke
	if !x.z.LueckeOffen() || !x.z.PausiertBis().Equal(start.Add(time.Minute)) || strings.Join(x.b.luecken, ";") != "true:kontingent" {
		t.Fatalf("Lücke %v, pausiert bis %s, Lücken %v", x.z.LueckeOffen(), x.z.PausiertBis(), x.b.luecken)
	}
	x.u.t = start.Add(time.Minute)
	x.p.Takt(ctx, x.l, x.z)
	if h.aufrufe["a.test"] != 1 || h.aufrufe["b.test"] != 2 || x.z.LueckeOffen() || strings.Join(x.b.luecken, ";") != "true:kontingent;false:" {
		t.Fatalf("nach der Pause von b.test: Aufrufe %v, Lücken %v", h.aufrufe, x.b.luecken)
	}
}

func TestKontingentJeHostAusPausiertDieQuelle(t *testing.T) {
	urls := []string{"https://a.test/1", "https://b.test/1"}
	x, h := baueHosts(func(e *einstellungen.Quelle) { e.KontingentJeHost = false }, urls,
		map[string][]antwort{"a.test": {grenze(2 * time.Minute)}, "b.test": {ok}})
	x.p.Takt(ctx, x.l, x.z)
	if h.aufrufe["b.test"] != 0 || !x.z.PausiertBis().Equal(x.u.t.Add(2*time.Minute)) || strings.Join(x.b.luecken, ";") != "true:kontingent" {
		t.Fatalf("kontingent_je_host = false: Aufrufe %v, pausiert bis %s, Lücken %v", h.aufrufe, x.z.PausiertBis(), x.b.luecken)
	}
}

func TestTagesbudget(t *testing.T) {
	x := baue(5, func(e *einstellungen.Quelle) { e.BudgetProTag = 3 }, ok)
	x.p.Takt(ctx, x.l, x.z)
	mitternacht := time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC)
	if x.h.aufrufe != 3 || !x.z.PausiertBis().Equal(mitternacht) || strings.Join(x.b.luecken, ";") != "true:budget" {
		t.Fatalf("Aufrufe %d, pausiert bis %s, Lücken %v", x.h.aufrufe, x.z.PausiertBis(), x.b.luecken)
	}
	x.u.t = mitternacht.Add(time.Second)
	x.p.Takt(ctx, x.l, x.z)
	if x.h.aufrufe != 6 || strings.Join(x.b.luecken, ";") != "true:budget;false:;true:budget" {
		t.Fatalf("neuer Tag: Aufrufe %d, Lücken %v", x.h.aufrufe, x.b.luecken)
	}
}

func TestMaxProMinute(t *testing.T) {
	x := baue(3, func(e *einstellungen.Quelle) { e.MaxProMinute = 2 }, ok)
	x.p.Takt(ctx, x.l, x.z)
	if x.h.aufrufe != 3 || x.u.t.Before(time.Date(2026, 10, 5, 10, 1, 0, 0, time.UTC)) {
		t.Fatalf("Aufrufe %d, Uhr %s (dritter Abruf erst in der nächsten Minute erwartet)", x.h.aufrufe, x.u.t)
	}
}

func TestAnfragefehlerOeffnetKeineLuecke(t *testing.T) {
	x := baue(1, func(e *einstellungen.Quelle) { e.SchutzschalterNach = 1 }, anfrage)
	x.p.Takt(ctx, x.l, x.z)
	if x.z.LueckeOffen() || x.s.arten() != "3" || x.s.d[0].Meta["fehler"] != "fehlt" || x.s.d[0].Status != 404 {
		t.Fatalf("Lücke %v, gespeichert %s %+v", x.z.LueckeOffen(), x.s.arten(), x.s.d)
	}
}

func TestStarteSchreibtStartUndStop(t *testing.T) {
	x := baue(1, nil, ok)
	c, stop := context.WithCancel(ctx)
	stop()
	x.p.Starte(c, []Lauf{x.l})
	if got := x.s.arten(); !strings.HasPrefix(got, "start") || !strings.HasSuffix(got, "stop") {
		t.Fatalf("gespeichert: %s", got)
	}
}

func TestVerzoegerungVorErstemTakt(t *testing.T) {
	x := baue(1, nil, ok)
	u := &uhrMitPausen{}
	x.p = Neu(x.h, x.b, u, slog.New(slog.NewTextHandler(io.Discard, nil)))
	x.l.Verzoegerung = 3 * time.Hour
	x.p.Starte(ctx, []Lauf{x.l})
	if len(u.pausen) == 0 || u.pausen[0] != 3*time.Hour || x.h.aufrufe != 0 {
		t.Fatalf("erwartet zuerst 3h Pause ohne Abruf, bekam Pausen %v, Aufrufe %d", u.pausen, x.h.aufrufe)
	}
}

type uhrMitPausen struct{ pausen []time.Duration }

func (u *uhrMitPausen) Jetzt() time.Time { return time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC) }
func (u *uhrMitPausen) Schlafe(_ context.Context, d time.Duration) error {
	u.pausen = append(u.pausen, d)
	return context.Canceled
}

// Eine zu große Antwort ist ein Fehler dieser Quelle: Sie bekommt ihre eigene Grenze, wiederholt nicht und pausiert nach
// schutzschalter_nach Takten mit einer Meldung, statt das Ganze jeden Takt neu zu laden.
func TestZuGrosseAntwortPausiertDieQuelle(t *testing.T) {
	x := baue(1, func(e *einstellungen.Quelle) { e.SchutzschalterNach = 2; e.MaxAntwortGroesse = 1234 },
		func() (abruf.Ergebnis, error) {
			return abruf.Ergebnis{}, &abruf.Fehler{Art: abruf.FehlerZuGross, Status: 200, Meldung: "zu groß"}
		})
	for range 4 {
		x.p.Takt(ctx, x.l, x.z)
	}
	if x.h.aufrufe != 2 || x.h.grenze != 1234 || x.b.fehler != 2 || !x.z.LueckeOffen() {
		t.Fatalf("%d Abrufe mit Grenze %d, %d Fehler, Lücke offen: %v", x.h.aufrufe, x.h.grenze, x.b.fehler, x.z.LueckeOffen())
	}
}

type lernendeQuelle struct {
	testQuelle
	gehoert *[]string
}

func (q lernendeQuelle) Antwort(a abruf.Anfrage, erg abruf.Ergebnis, _ time.Time) {
	*q.gehoert = append(*q.gehoert, a.Strom+"="+string(erg.Inhalt))
}

func (q lernendeQuelle) Fehlschlag(a abruf.Anfrage, f *abruf.Fehler, _ time.Time) {
	*q.gehoert = append(*q.gehoert, fmt.Sprintf("%s!%d", a.Strom, f.Status))
}

// Die Quelle erfährt, was aus jedem Abruf wurde, von Wiederholungen nur das Ende.
func TestQuelleErfaehrtErgebnis(t *testing.T) {
	x := baue(3, func(e *einstellungen.Quelle) { e.Wiederholungen = 1 }, server, ok, anfrage, ok)
	var gehoert []string
	x.l.Quelle = lernendeQuelle{x.l.Quelle.(testQuelle), &gehoert}
	x.p.Takt(ctx, x.l, x.z)
	if got := strings.Join(gehoert, " "); got != "s0=x s1!404 s2=x" {
		t.Fatalf("%s", got)
	}
}
