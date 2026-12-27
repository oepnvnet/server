package rekonstruktion

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

type testQuelle struct {
	p      *Fahrplan
	ladung atomic.Int32 // Tage laden nebeneinander nach
}

func (q *testQuelle) NeuesteVersion(context.Context, string) (string, error) { return q.p.Version, nil }
func (q *testQuelle) LadeFahrplan(context.Context, string, string, *time.Location) (*Fahrplan, error) {
	return q.p, nil
}
func (q *testQuelle) LadeEchtzeit(_ context.Context, p *Fahrplan, z *Zeitleiste, _ Echtzeitplan) error {
	q.ladung.Add(1)
	if z.Datum == testTag && z.Stand("rt") == 0 {
		// F4 fällt aus, gemeldet um 7:00
		z.Fuege(p, "rt", 3, []uint32{1}, []uint32{uint32(zeit(p, 7, 0))}, []int64{0}, []int64{0}, []uint8{0}, []uint8{3})
	}
	return nil
}
func (q *testQuelle) EchtzeitUmfang(context.Context, *Fahrplan, Datum, Echtzeitplan) (string, error) {
	return "", nil
}
func (q *testQuelle) Meldungen(_ context.Context, _, fahrten, _ []string, _, _ time.Time) ([]Meldung, error) {
	if fahrten[0] == "F2" {
		return []Meldung{{ID: "m", Kopf: "Ersatzverkehr"}, {ID: "n", Kopf: "Bordrestaurant"}, {ID: "o", Kopf: " "}, {ID: "p", Kopf: "Ersatzverkehr"}}, nil
	}
	return nil, nil
}

func TestAuskunftUndHTTP(t *testing.T) {
	p := testPlan(t)
	q := &testQuelle{p: p}
	e := testEinstellungen()
	e.TageImSpeicher = 2
	a, err := NeueAuskunft(e, q, NeueGeo("http://127.0.0.1:1", "", "test", time.Second), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 12, 0), 0) }
	srv := httptest.NewServer(a.Handler())
	defer srv.Close()
	hole := func(pfad string) (int, map[string]any) {
		r, err := http.Get(srv.URL + pfad)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var m map[string]any
		json.NewDecoder(r.Body).Decode(&m)
		return r.StatusCode, m
	}
	if s, _ := hole("/health"); s != 503 {
		t.Fatalf("vor dem Laden: %d", s)
	}
	if s, m := hole("/reise?von=halt:A&nach=halt:D&ab=2026-10-06%2008:00"); s != 503 || m["art"] != "nicht_bereit" {
		t.Fatalf("Reise vor dem Laden: %d %v", s, m)
	}
	if err := a.Aktualisiere(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s, m := hole("/health"); s != 200 || m["fahrten"].(float64) != 7 {
		t.Fatalf("nach dem Laden: %d %v", s, m)
	}
	r, err := http.Get(srv.URL + "/reise?von=halt:A&nach=halt:D&ab=" + url.QueryEscape("2026-10-06 08:00"))
	if err != nil {
		t.Fatal(err)
	}
	var ant Antwort
	json.NewDecoder(r.Body).Decode(&ant)
	r.Body.Close()
	if r.StatusCode != 200 || ant.Soll.Ankunft == nil || ant.Soll.Ankunft.Format("15:04") != "08:35" || ant.Rueckblickend.Ankunft.Format("15:04") != "08:40" {
		t.Fatalf("%d Soll %v, rückblickend %v", r.StatusCode, ant.Soll.Ankunft, ant.Rueckblickend.Ankunft)
	}
	// Der Ausfall war um 7:00 bekannt: der realistische Reisende plant gleich über B2 und F2
	if !ant.Realistisch.Erreicht || ant.Realistisch.Ankunft.Format("15:04") != "08:40" || *ant.Realistisch.GegenSollMin != 5 || ant.Realistisch.Neuplanungen != 0 {
		t.Fatalf("realistisch: %+v", ant.Realistisch)
	}
	var f2 *AbschnittAusgabe
	for i, x := range ant.Realistisch.Abschnitte {
		if x.FahrtID == "F2" {
			f2 = &ant.Realistisch.Abschnitte[i]
		}
	}
	if f2 == nil || f2.Linie != "RB2" || f2.Verkehrsmittel != "Zug" || len(f2.Meldungen) != 2 || f2.Meldungen[0].Art != "stoerung" || f2.Meldungen[1].Art != "hinweis" || f2.SollAb.Format("15:04") != "08:15" || f2.Echtzeit {
		t.Fatalf("Abschnitt F2: %+v", f2)
	}
	if ant.OhneEchtzeitProzent != 100 || len(ant.Hinweise) != 1 || !strings.Contains(ant.Hinweise[0], "ohne Echtzeit") {
		t.Fatalf("ohne Echtzeit: %d %v", ant.OhneEchtzeitProzent, ant.Hinweise)
	}
	if s, m := hole("/health"); len(m["tage"].([]any)) != 2 || s != 200 {
		t.Fatalf("Tage im Speicher (Grenze 2): %v", m["tage"])
	}
	for pfad, teil := range map[string]string{
		"/reise?von=halt:A&nach=halt:D":                          "Parameter",
		"/reise?von=halt:A&nach=halt:D&ab=morgen":                "nicht lesbar",
		"/reise?von=halt:X&nach=halt:D&ab=2026-10-06%2008:00":    "Start",
		"/reise?von=halt:A&nach=halt:D&ab=2027-01-01%2008:00":    "keinen Fahrplan",
		"/reise?von=10.0,10.0&nach=halt:D&ab=2026-10-06%2008:00": "hält nichts",
	} {
		if s, m := hole(pfad); s != 400 || !strings.Contains(m["fehler"].(string), teil) {
			t.Errorf("%s: %d %v", pfad, s, m)
		}
	}
	// Nachladen: Tage ab gestern werden aufgefrischt
	vorher := q.ladung.Load()
	if err := a.Aktualisiere(context.Background()); err != nil || q.ladung.Load() <= vorher {
		t.Fatalf("Nachladen: %v, %d → %d", err, vorher, q.ladung.Load())
	}
}

func TestTextAusgabe(t *testing.T) {
	p := testPlan(t)
	a, _ := NeueAuskunft(testEinstellungen(), &testQuelle{p: p}, NeueGeo("http://127.0.0.1:1", "", "test", time.Second), slog.New(slog.NewTextHandler(io.Discard, nil)))
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 12, 0), 0) }
	a.Aktualisiere(context.Background())
	ant, err := a.Reise(context.Background(), "halt:A", "halt:D", time.Unix(zeit(p, 8, 0), 0))
	if err != nil {
		t.Fatal(err)
	}
	s := Text(ant)
	for _, teil := range []string{"Reise: Anfang → Dorf", "Soll:          Ankunft 08:35", "Realistisch:   Ankunft 08:40", "+5 min gegenüber Soll", "Zug RB2 Richtung Dorf, Bahnhof Gleis 2 → Dorf", "Störung: Ersatzverkehr", "Ereignisse:"} {
		if !strings.Contains(s, teil) {
			t.Errorf("Text enthält %q nicht:\n%s", teil, s)
		}
	}
}

// langsameQuelle hält das Laden der Echtzeit an, bis frei geschlossen ist oder der Kontext des Ladens endet.
type langsameQuelle struct {
	*testQuelle
	frei     chan struct{}
	begonnen chan struct{}
	aufrufe  atomic.Int32
}

func (q *langsameQuelle) LadeEchtzeit(ctx context.Context, p *Fahrplan, z *Zeitleiste, plan Echtzeitplan) error {
	if z.zurueck == nil { // nicht das Nachholen danach (holeRest)
		q.aufrufe.Add(1)
		q.begonnen <- struct{}{}
	}
	select {
	case <-q.frei:
	case <-ctx.Done():
		return fmt.Errorf("Echtzeit von rt für den %s lässt sich nicht laden: %w", z.Datum, ctx.Err())
	}
	return q.testQuelle.LadeEchtzeit(ctx, p, z, plan)
}

func langsameAuskunft(t *testing.T, grenze time.Duration) (*Auskunft, *langsameQuelle, *Fahrplan) {
	t.Helper()
	p := testPlan(t)
	q := &langsameQuelle{testQuelle: &testQuelle{p: p}, frei: make(chan struct{}), begonnen: make(chan struct{}, 10)}
	e := testEinstellungen()
	e.TagLadenZeitlimit = einstellungen.Dauer(grenze)
	a, err := NeueAuskunft(e, q, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 12, 0), 0) }
	if err := a.Aktualisiere(context.Background()); err != nil {
		t.Fatal(err)
	}
	return a, q, p
}

// Bricht die Anfrage ab, lädt der Tag trotzdem fertig; die nächste Anfrage wartet auf dasselbe Laden.
func TestTagLaedtNachAbbruchFertig(t *testing.T) {
	a, q, p := langsameAuskunft(t, time.Minute)
	ctx, abbrechen := context.WithCancel(context.Background())
	erste := make(chan error, 1)
	go func() {
		_, err := a.tag(ctx, p, testTag)
		erste <- err
	}()
	<-q.begonnen
	abbrechen()
	if err := <-erste; !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "läuft weiter") {
		t.Fatalf("abgebrochene Anfrage: %v", err)
	}
	zweite := make(chan *Zeitleiste, 1)
	go func() {
		z, err := a.tag(context.Background(), p, testTag)
		if err != nil {
			t.Error(err)
		}
		zweite <- z
	}()
	close(q.frei)
	z := <-zweite
	if z == nil || z.Stand("rt") == 0 {
		t.Fatalf("Tag nach dem Abbruch nicht geladen: %+v", z)
	}
	if z2, err := a.tag(context.Background(), p, testTag); err != nil || z2 != z {
		t.Fatalf("Tag nicht im Speicher: %v", err)
	}
	if n := q.aufrufe.Load(); n != 1 {
		t.Fatalf("Laden %d-mal begonnen, erwartet einmal", n)
	}
}

// Die Zeitgrenze kommt aus auskunft.tag_laden_zeitlimit; danach lädt die nächste Anfrage neu.
func TestTagZeitlimitAusEinstellungen(t *testing.T) {
	a, q, p := langsameAuskunft(t, 50*time.Millisecond)
	_, err := a.tag(context.Background(), p, testTag)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "50ms (auskunft.tag_laden_zeitlimit)") {
		t.Fatalf("Zeitgrenze: %v", err)
	}
	close(q.frei)
	if z, err := a.tag(context.Background(), p, testTag); err != nil || z.Stand("rt") == 0 {
		t.Fatalf("nach der Zeitgrenze: %v", err)
	}
	if n := q.aufrufe.Load(); n != 2 {
		t.Fatalf("Laden %d-mal begonnen, erwartet zweimal", n)
	}
}

// Eine vom Browser beendete Kartenanfrage ist kein Fehler des Dienstes.
func TestBeendeteKartenanfrage(t *testing.T) {
	var log strings.Builder
	a := &Auskunft{log: slog.New(slog.NewTextHandler(&log, nil))}
	w := httptest.NewRecorder()
	a.kartenFehler(w, fmt.Errorf("Die Anfrage endete: %w", context.Canceled))
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"beendet"`) || strings.Contains(log.String(), "level=ERROR") {
		t.Fatalf("%d %s\n%s", w.Code, w.Body, log.String())
	}
}

// Reisen über abgeschlossene Tage kommen beim zweiten Mal aus dem Zwischenspeicher, Reisen über offene Tage nicht.
func TestReiseAbgeschlossenAusDemSpeicher(t *testing.T) {
	a := testAuskunft(t)
	p := a.p
	ab := time.Unix(zeit(p, 8, 0), 0)
	erste, err := a.Reise(context.Background(), "halt:A", "halt:D", ab)
	if err != nil {
		t.Fatal(err)
	}
	if zweite, _ := a.Reise(context.Background(), "halt:A", "halt:D", ab); zweite == erste {
		t.Fatal("der Testtag ist offen (jetzt 8:15): die Reise muss neu gerechnet werden")
	}
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 8, 0), 0).Add(5 * 24 * time.Hour) }
	for range len(a.tage) + 1 { // die offenen Tage laden ein letztes Mal am Stück, dann noch einmal nach, und schließen
		if _, err := a.ladeFaellige(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := a.ladeNach(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	erste, _ = a.Reise(context.Background(), "halt:A", "halt:D", ab)
	zweite, _ := a.Reise(context.Background(), "halt:A", "halt:D", ab.Add(20*time.Second))
	if zweite != erste || a.reisen.Laenge() != 1 {
		t.Fatalf("abgeschlossene Tage: gleiche Minute aus dem Speicher erwartet (%d Einträge)", a.reisen.Laenge())
	}
	if dritte, _ := a.Reise(context.Background(), "halt:A", "halt:D", ab.Add(time.Minute)); dritte == erste {
		t.Fatal("andere Minute, andere Reise")
	}
	a.e.ReiseEinzelnSpeicherMB = 0
	b, _ := NeueAuskunft(a.e, a.q, a.geo, a.log)
	if b.reisen.Lege(reiseSchluessel{}, gemerkt[*Antwort]{wert: erste}, 1); b.reisen.Laenge() != 0 {
		t.Fatal("reise_einzeln_speicher_mb = 0 schaltet den Speicher ab")
	}
}
