package rekonstruktion

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

// Die API nennt je Abfahrt eine Kennung, unter der /fahrt dieselbe Fahrt mit allen Halten liefert.
func TestAPIAbfahrtUndFahrt(t *testing.T) {
	a := testAuskunft(t) // 8:15; F4 (Bus 4, E 8:16 → D 8:35) fällt aus
	a.p.Fahrten[3].Nummer = "0044"
	ctx := context.Background()
	ab, _, err := a.APIAbfahrten(ctx, "Ecke", time.Unix(zeit(a.p, 8, 10), 0), time.Hour, false, "")
	if err != nil || len(ab) != 2 || ab[0].Status != "faellt_aus" || ab[1].Status != "unbekannt" || ab[1].Tatsaechlich != nil {
		t.Fatalf("Abfahrten an der Ecke: %+v %v", ab, err)
	}
	if z, _, _ := a.APIAbfahrten(ctx, "Ecke", time.Unix(zeit(a.p, 8, 10), 0), time.Hour, false, "zug"); len(z) != 0 {
		t.Errorf("verkehrsmittel=zug nennt Busse: %+v", z)
	}
	f, err := a.APIFahrt(ctx, ab[0].Fahrt, "", "")
	if err != nil || f == nil || !f.FaelltAus || f.Von != "Ecke" || f.Nach != "Dorf" || len(f.Halte) != 2 {
		t.Fatalf("Fahrt %s: %+v %v", ab[0].Fahrt, f, err)
	}
	if h := f.Halte; h[0].Ankunft != nil || h[1].Abfahrt != nil || !h[0].HaeltNicht || !h[0].Abfahrt.Entfaellt || h[0].Abfahrt.Geplant.Unix() != zeit(a.p, 8, 16) || h[0].Abfahrt.Tatsaechlich != nil {
		t.Errorf("Halte: %+v %+v", h[0], h[1])
	}
	tag := testTag.Zeit().Format(time.DateOnly)
	for _, zug := range []string{"Bus 4 44", "bus4 44", "44"} { // Linie und Nummer, ohne Leerzeichen, nur die Nummer
		if g, err := a.APIFahrt(ctx, "", zug, tag); err != nil || g == nil || g.Fahrt != ab[0].Fahrt {
			t.Errorf("%q: %+v %v", zug, g, err)
		}
	}
	for _, zug := range []string{"Bus 6 44", "Bus 4", "4"} {
		if g, err := a.APIFahrt(ctx, "", zug, tag); g != nil || err != nil {
			t.Errorf("%q ist kein Zug: %+v %v", zug, g, err)
		}
	}
	// F6 (Plan 8:30) fährt 20 min später: Ab 8:40 steht er noch da, ab 8:55 nicht mehr
	fuegeEchtzeit(t, a, 5, 1200, 1200, 0)
	for minute, n := range map[int]int{40: 1, 55: 0} {
		if z, _, err := a.APIAbfahrten(ctx, "Ecke", time.Unix(zeit(a.p, 8, minute), 0), 10*time.Minute, false, ""); err != nil || len(z) != n || n == 1 && (*z[0].VerspaetungMin != 20 || z[0].Status != "faehrt") {
			t.Errorf("ab 8:%d: %+v %v", minute, z, err)
		}
	}
	// Tage außerhalb des Fahrplans sind ein eigener Fehler, der den Zeitraum nennt
	var ohne ErrOhneFahrplan
	if _, _, err := a.APIAbfahrten(ctx, "Ecke", time.Unix(zeit(a.p, 8, 10), 0).AddDate(1, 0, 0), time.Hour, false, ""); !errors.As(err, &ohne) {
		t.Errorf("in einem Jahr: %v", err)
	}
}

// Beginnt auf der Seite eine Reise, bricht der laufende Tag der API ab, wartet bis zum Ende der Seite und beginnt von vorn.
func TestVorfahrtDerSeite(t *testing.T) {
	var v vorfahrt
	begonnen := make(chan int, 10)
	n := 0
	fertig := make(chan []ReiseFahrt)
	go func() {
		f, err := v.mitNachrang(mitNachrang(context.Background(), &nachrang{}), func(ctx context.Context) ([]ReiseFahrt, error) {
			n++
			begonnen <- n
			if n == 1 {
				<-ctx.Done()
				return []ReiseFahrt{{Tag: "halb"}}, nil // abgebrochen, aber ohne Fehler: darf nicht gelten
			}
			return []ReiseFahrt{{Tag: "ganz"}}, nil
		})
		if err != nil {
			t.Error(err)
		}
		fertig <- f
	}()
	<-begonnen
	ende := v.seite()
	select {
	case <-begonnen:
		t.Fatal("die API rechnet neben der Seite")
	case <-time.After(30 * time.Millisecond):
	}
	ende()
	if f := <-fertig; len(f) != 1 || f[0].Tag != "ganz" {
		t.Errorf("Ergebnis: %+v", f)
	}
}

// Fragen der API nach vielen alten Tagen verdrängen nicht die Tage, mit denen die Seite arbeitet.
func TestAPIVerdraengtKeineTageDerSeite(t *testing.T) {
	a := testAuskunft(t)
	a.jetzt = func() time.Time { return time.Unix(zeit(a.p, 12, 0), 0).AddDate(0, 0, 20) }
	a.e.TageImSpeicher = 5
	seite, api := context.Background(), mitNachrang(context.Background(), &nachrang{})
	lade := func(ctx context.Context, d Datum) {
		t.Helper()
		if _, err := a.tag(ctx, a.p, d); err != nil {
			t.Fatal(err)
		}
	}
	a.tage, a.genutzt = map[Datum]*Zeitleiste{}, map[Datum]time.Time{}
	for d := testTag + 1; d <= testTag+3; d++ {
		lade(seite, d)
	}
	lade(api, testTag+10)
	lade(seite, testTag+10) // die Seite braucht ihn jetzt auch
	for d := testTag + 11; d <= testTag+17; d++ {
		lade(api, d)
	}
	for _, d := range []Datum{testTag + 1, testTag + 2, testTag + 3, testTag + 10} {
		if a.tage[d] == nil {
			t.Errorf("%s fehlt, im Speicher: %v", d, len(a.tage))
		}
	}
	if len(a.tage) > 5 {
		t.Errorf("%d Tage im Speicher", len(a.tage))
	}
}

// Fragt die Seite nach einer Reise, die gerade für die API rechnet, wartet sie nicht hinter anderen Reisen der Seite.
func TestVorfahrtGehoben(t *testing.T) {
	var v vorfahrt
	defer v.seite()()
	n := &nachrang{}
	fertig := make(chan bool)
	go func() {
		v.mitNachrang(mitNachrang(context.Background(), n), func(context.Context) ([]ReiseFahrt, error) { return nil, nil })
		close(fertig)
	}()
	select {
	case <-fertig:
		t.Fatal("rechnet, obwohl die Seite rechnet")
	case <-time.After(20 * time.Millisecond):
	}
	v.hebe(n)
	select {
	case <-fertig:
	case <-time.After(2 * time.Second):
		t.Fatal("gehoben und wartet trotzdem")
	}
}

// Dieselben Regeln wie die Seite: Verbindung über die Tage, Tage ohne Echtzeit zählen nicht, ein verpasster Anschluss
// steht hinten.
func TestFasseZusammen(t *testing.T) {
	m := func(i int) *int { return &i }
	direkt := func(tag, ab string, soll, ist int) ReiseFahrt {
		return ReiseFahrt{Tag: tag, ZugAb: ab, Linie: "RE5", Zug: "RE5", SollMin: m(soll), IstMin: m(ist), Abschnitte: []ReiseAbschnitt{{Linie: "RE5", Zug: "RE5"}}}
	}
	mitUmstieg := func(tag string, ist *int, riss string) ReiseFahrt {
		return ReiseFahrt{Tag: tag, ZugAb: "07:10", Linie: "ICE 19", SollMin: m(30), IstMin: ist, Gerissen: riss != "", Riss: riss, Umstiege: 1,
			Abschnitte: []ReiseAbschnitt{{Linie: "ICE 19", Zug: "ICE 556", Nach: "Siegburg"}, {Linie: "S12", Zug: "S12"}}}
	}
	ohne := direkt("2026-12-16", "07:06", 20, 0)
	ohne.IstMin, ohne.OhneEchtzeit = nil, true
	aus := fasseZusammen([]ReiseAbfahrt{
		{Ab: "07:00", Fahrten: []ReiseFahrt{direkt("2026-12-14", "07:05", 25, 27), direkt("2026-12-15", "07:06", 26, 40), ohne}},
		{Ab: "07:05", Fahrten: []ReiseFahrt{mitUmstieg("2026-12-14", m(30), ""), mitUmstieg("2026-12-15", nil, "Siegburg"), {Tag: "2026-12-16"}}},
	})
	if len(aus) != 2 {
		t.Fatalf("%d Verbindungen: %+v", len(aus), aus)
	}
	re, ice := aus[0], aus[1]
	if re.Ab != "07:06" && re.Ab != "07:05" || !reflect.DeepEqual(re.Zuege, []string{"RE5"}) || re.Tage != 2 || re.PuenktlichTage != 1 || re.DauerGeplantMin != 20 || *re.DauerMeistMin != 28 || *re.DauerHoechstensMin != 34 || re.Rang != 1 {
		t.Errorf("RE5: %+v, meist %d, höchstens %d", re, *re.DauerMeistMin, *re.DauerHoechstensMin)
	}
	if ice.Ab != "07:10" || !reflect.DeepEqual(ice.Zuege, []string{"ICE 556", "S12"}) || !reflect.DeepEqual(ice.UmstiegIn, []string{"Siegburg"}) || ice.AnschlussVerpasstTage != 1 || ice.NichtAngekommenTage != 1 || ice.Rang != 2 {
		t.Errorf("mit Umstieg: %+v", ice)
	}
}

// Eine Reise über die API kommt ganz durch die echte Rechnung; Adressen lehnt sie ab, statt die Adresssuche zu fragen, und
// merkt nichts für das nächtliche Ergänzen.
func TestAPIReise(t *testing.T) {
	a := testAuskunft(t)
	a.jetzt = func() time.Time { return time.Unix(zeit(a.p, 12, 0)+86400, 0) }
	darf := 0
	g := APIReisegrenzen{Hoechstens: 1, Warten: 10 * time.Second, Darf: func() error { darf++; return nil }, Wartet: func() {}, Frist: time.Minute, Fertig: func(time.Duration) {}}
	r, err := a.APIReise(context.Background(), "Anfang", "Christusplatz", 7, 9, "alle", g)
	if err != nil || !r.Fertig || r.Von != "Anfang" || r.Nach != "Christusplatz" || len(r.Tage) == 0 {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := a.APIReise(context.Background(), "Anfang", "Christusplatz", 7, 9, "alle", g); err != nil || darf != 1 {
		t.Errorf("die zweite gleiche Frage rechnet neu: %d %v", darf, err)
	}
	var u UnbekannterHalt
	if _, err := a.APIReise(context.Background(), "Anfang", "Hauptstraße 5, Berlin", 7, 9, "alle", g); !errors.As(err, &u) || u.Rolle != "Ziel" {
		t.Errorf("Adresse: %v", err)
	}
	g.Darf = func() error { return errors.New("genug") }
	if _, err := a.APIReise(context.Background(), "Anfang", "Dorf", 7, 9, "alle", g); err == nil || err.Error() != "genug" {
		t.Errorf("ohne Erlaubnis gerechnet: %v", err)
	}
}

// fristAuskunft rechnet Reisen, die nie fertig werden, bis die Quelle frei ist. Ein Besucher der Seite gilt 60 ms nach seiner letzten
// Anfrage als gegangen.
func fristAuskunft(t *testing.T) (*Auskunft, *langsameQuelle) {
	a, q, _ := langsameAuskunft(t, time.Minute)
	a.geo = NeueGeo("http://127.0.0.1:1", "", "test", time.Second)
	a.jetzt = func() time.Time { return testTag.Zeit().Add(5 * 24 * time.Hour) }
	a.e.ReiseZeitenVerlassen, a.e.ReiseZeitenAuftraege = einstellungen.Dauer(60*time.Millisecond), 1000
	go func() {
		for range q.begonnen {
		}
	}()
	return a, q
}

// Eine Reise der API endet nach ihrer Frist, und die nächste Frage rechnet weiter.
func TestAPIReiseFrist(t *testing.T) {
	a, q := fristAuskunft(t)
	darf, fertig := 0, make(chan time.Duration, 10)
	g := APIReisegrenzen{Hoechstens: 1, Warten: 10 * time.Second, Frist: 60 * time.Millisecond, Darf: func() error { darf++; return nil },
		Wartet: func() {}, Fertig: func(d time.Duration) { fertig <- d }}
	for i := range 2 {
		if _, err := a.APIReise(context.Background(), "Anfang", "Christusplatz", 7, 8, "alle", g); !errors.Is(err, ErrReiseFrist) {
			t.Fatalf("nach der Frist: %v", err)
		}
		if d := <-fertig; d < g.Frist || darf != i+1 {
			t.Errorf("Rechnung %d: %v, %d-mal gefragt", i+1, d, darf)
		}
	}
	close(q.frei)
	g.Frist = time.Minute
	if r, err := a.APIReise(context.Background(), "Anfang", "Christusplatz", 7, 8, "alle", g); err != nil || !r.Fertig {
		t.Errorf("danach: %+v %v", r, err)
	}
}

// Solange ein Besucher der Seite auf eine Reise der API wartet, gilt deren Frist nicht. Geht er, gilt sie wieder: Sie endet, wenn
// sie um ist, oder gleich, wenn sie es schon ist. Zwischen zwei Abschnitten der Seite ist er nicht weg.
func TestSeiteBeiReiseDerAPI(t *testing.T) {
	const frist, ms = 300 * time.Millisecond, time.Millisecond
	for name, f := range map[string]struct {
		seite [][2]time.Duration // von, bis: So lange wartet der Besucher der Seite
		ende  time.Duration
	}{
		"ohne":                    {nil, frist},
		"geht vor der Frist":      {[][2]time.Duration{{50 * ms, 100 * ms}}, frist},
		"geht nach der Frist":     {[][2]time.Duration{{50 * ms, 500 * ms}}, 560 * ms},
		"kommt gleich wieder":     {[][2]time.Duration{{50 * ms, 400 * ms}, {420 * ms, 700 * ms}}, 760 * ms},
		"kommt vor der Frist weg": {[][2]time.Duration{{50 * ms, 100 * ms}, {200 * ms, 600 * ms}}, 660 * ms},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, _ := fristAuskunft(t)
			api := &apiReise{hoechstens: 1, darf: func() error { return nil }, frist: frist, fertig: func(time.Duration) {}}
			beginn := time.Now()
			x, geh, err := a.reiseAuftragMit("halt:A", "halt:C", 7, 8, "alle", true, "", api)
			if err != nil {
				t.Fatal(err)
			}
			defer geh() // das Programm fragt die ganze Zeit weiter
			var seite sync.WaitGroup
			defer seite.Wait()
			seite.Go(func() {
				for _, s := range f.seite {
					time.Sleep(time.Until(beginn.Add(s[0])))
					y, geh, err := a.reiseAuftragFuer("halt:A", "halt:C", 7, 8, "alle", false, "")
					if err != nil || y != x || !x.nachrang.gehoben.Load() {
						t.Errorf("die Seite soll dieselbe Rechnung mit Vorrang bekommen: %v", err)
					}
					time.Sleep(time.Until(beginn.Add(s[1])))
					geh()
				}
			})
			ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
			defer stop()
			_, err = x.warte(ctx)
			if d := time.Since(beginn); !errors.Is(err, ErrReiseFrist) || d < f.ende-10*ms || d > f.ende+150*ms {
				t.Errorf("endete nach %v mit %v, erwartet %v", d, err, f.ende)
			}
			if x.nachrang.gehoben.Load() {
				t.Error("sie hat noch den Vorrang der Seite")
			}
		})
	}
}

// Kommt ein Besucher der Seite genau dann dazu, wenn die Frist endet, bekommt er entweder diese Rechnung, und sie läuft weiter, oder
// eine neue, aber nie eine, die gerade abbricht.
func TestSeiteKommtBeimEndeDerFrist(t *testing.T) {
	a, _ := fristAuskunft(t)
	api := &apiReise{hoechstens: 1000, darf: func() error { return nil }, frist: 2 * time.Millisecond, fertig: func(time.Duration) {}}
	dieselbe, n := 0, 0
	for _, art := range []string{"alle", "werktag", "samstag", "sonntag"} {
		for von := range 14 {
			for bis := von + 1; bis < von+9; bis++ {
				x, gehAPI, err := a.reiseAuftragMit("halt:A", "halt:C", von, bis, art, true, "", api)
				if err != nil {
					t.Fatal(err)
				}
				time.Sleep(api.frist + time.Duration(n%40-20)*10*time.Microsecond)
				y, gehSeite, err := a.reiseAuftragFuer("halt:A", "halt:C", von, bis, art, false, "")
				if err != nil {
					t.Fatal(err)
				}
				if n++; y == x {
					dieselbe++
				}
				time.Sleep(2 * time.Millisecond)
				y.mu.Lock()
				if y.abgebrochen || errors.Is(y.err, ErrReiseFrist) || errors.Is(y.err, context.Canceled) {
					t.Errorf("die Seite wartet auf eine Rechnung, die abbricht (dieselbe: %v): %v", y == x, y.err)
				}
				y.mu.Unlock()
				gehSeite()
				gehAPI()
				x.abbruch()
				y.abbruch()
			}
		}
	}
	t.Logf("%d Versuche, davon %d-mal dieselbe Rechnung", n, dieselbe)
	if dieselbe == 0 || dieselbe == n {
		t.Skip("traf den Augenblick nicht: immer davor oder immer danach")
	}
}
