package rekonstruktion

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
	"weak"

	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/gleise"
)

// wechselQuelle nennt nach jedem naechster() eine neue Version des Testfahrplans und behält selbst keine.
type wechselQuelle struct {
	testQuelle
	t   *testing.T
	nr  int
	alt []weak.Pointer[Fahrplan]
}

func (q *wechselQuelle) NeuesteVersion(context.Context, string) (string, error) {
	return fmt.Sprintf("v%d", q.nr), nil
}
func (q *wechselQuelle) LadeFahrplan(context.Context, string, string, *time.Location) (*Fahrplan, error) {
	p := testPlan(q.t)
	p.Version = fmt.Sprintf("v%d", q.nr)
	q.alt = append(q.alt, weak.Make(p))
	return p, nil
}

func wechselAuskunft(t *testing.T) (*Auskunft, *wechselQuelle) {
	t.Helper()
	strecken := filepath.Join(t.TempDir(), "strecken.json.gz")
	weg, _ := json.Marshal(gleise.Kodiere([]gleise.Punkt{{52.1, 13}, {52.15, 13.01}, {52.2, 13}}))
	datei, err := os.Create(strecken)
	if err != nil {
		t.Fatal(err)
	}
	g := gzip.NewWriter(datei)
	fmt.Fprintf(g, `{"strecken":[{"von":"B","nach":"C","meter":11000,"stufen":[%s]}]}`, weg)
	g.Close()
	datei.Close()
	e := testEinstellungen()
	e.KarteStreckenDatei, e.KarteStrassenDatei = strecken, ""
	q := &wechselQuelle{t: t, nr: 1}
	a, err := NeueAuskunft(e, q, NeueGeo("http://127.0.0.1:1", "", "test", time.Second), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	a.MitGemeinden(func(lat, _ float64) string { return fmt.Sprintf("Gemeinde %.0f", lat) })
	plan := testPlan(t)
	jetzt := zeit(plan, 8, 15)
	a.jetzt = func() time.Time { return time.Unix(jetzt, 0) }
	if err := a.Aktualisiere(context.Background()); err != nil {
		t.Fatal(err)
	}
	return a, q
}

// benutzeAlles füllt jeden Speicher, der einen Fahrplan nennt. p ist der Fahrplan, mit dem die Anfragen rechnen; nach einem
// Wechsel der alte, wie bei einer Anfrage, die vorher begann.
func benutzeAlles(t *testing.T, a *Auskunft, p *Fahrplan) {
	t.Helper()
	ctx := context.Background()
	stand := zeit(p, 8, 15)
	x, err := a.rechneFahrzeugStand(ctx, p, stand)
	if err != nil {
		t.Fatal(err)
	}
	a.legeFuer(p, func() { a.legeFahrzeugStand(x, true, stand) })
	a.legeFuer(p, func() { a.legeFahrzeugStand(x, false, stand) })
	for z := range 11 {
		if z == 5 || z == 8 || z == 10 {
			kx, ky := kachelXY(z, 52.1, 13)
			if _, err := a.kachel(x, z, kx, ky); err != nil {
				t.Fatal(err)
			}
		}
	}
	a.linienNetze(p, testTag, linieSeite(p.Linien[0]))
	a.kartenHalteVon(p)
	a.streckennetz(p)
	if a.gleisStreckenVon(context.Background(), p) == nil {
		t.Fatal("Die Streckendatei des Tests lässt sich nicht lesen, der Speicher der Gleise bliebe ungeprüft")
	}
	a.rechneFahrtStrecken(p)
	a.benenneStationen(p)
}

// frageAlles stellt die Anfragen eines Besuchers an den geltenden Fahrplan.
func frageAlles(t *testing.T, a *Auskunft) {
	t.Helper()
	for _, pfad := range []string{"/karte/fahrzeuge/10/549/336", "/karte/fahrzeuge/10/549/336?zeit=" + url.QueryEscape("2026-10-06T08:20:00+02:00"), "/karte/ausfaelle/8/137/84", "/karte/halte/8/137/84",
		"/karte/linie?name=" + url.QueryEscape("RE1 · "), "/karte/linie/fahrzeuge?name=" + url.QueryEscape("RE1 · "), "/karte/lage?rahmen=12,51,14,53", "/karte/tafel?bahnhof=Bahnhof"} {
		if c, b := antwortStatus(a, pfad); c != 200 { // mit dem Text des Fehlers
			t.Fatalf("%s: %d %s", pfad, c, b)
		}
	}
	// eine Reise an einem abgeschlossenen Tag: Nur solche Antworten bleiben im Speicher
	jetzt := a.jetzt
	a.jetzt = func() time.Time { return jetzt().AddDate(0, 0, 10) }
	if _, err := a.Reise(context.Background(), "Anfang", "Christusplatz", jetzt().Add(-20*time.Minute)); err != nil {
		t.Fatal(err)
	}
	a.jetzt = jetzt
	for ende := time.Now().Add(10 * time.Second); !a.StreckenBereit(); time.Sleep(time.Millisecond) { // rechnet im Hintergrund
		if time.Now().After(ende) {
			t.Fatal("Die Längen der Fahrten zum geltenden Fahrplan werden nicht fertig")
		}
	}
}

// Fünf Fahrpläne nacheinander, jeder von allen Speichern benutzt, dazu Anfragen, die erst nach dem Wechsel fertig werden: Im
// Speicher bleibt nur der geltende. Der DELFI-Fahrplan belegt gut 1 GB; vor diesem Test blieben alle fünf.
func TestAlterFahrplanWirdFrei(t *testing.T) {
	t.Run("mit Besuchern", func(t *testing.T) { pruefeFrei(t, true) })
	// nachts fragt nach dem Wechsel niemand: Auch dann hält kein Speicher den vorigen fest, bis ihn jemand überschreibt
	t.Run("danach fragt niemand", func(t *testing.T) { pruefeFrei(t, false) })
}

func pruefeFrei(t *testing.T, danach bool) {
	a, q := wechselAuskunft(t)
	func() {
		for range 4 {
			frageAlles(t, a)
			a.mu.RLock()
			alt := a.p
			a.mu.RUnlock()
			benutzeAlles(t, a, alt)
			q.nr++
			if err := a.Aktualisiere(context.Background()); err != nil {
				t.Fatal(err)
			}
			benutzeAlles(t, a, alt) // begann vor dem Wechsel und endet danach
		}
		if danach {
			frageAlles(t, a)
		}
	}()
	a.tagDateienLaufen.Wait()
	for range 50 { // Goroutinen im Hintergrund lassen ihren Fahrplan einen Augenblick später los
		runtime.GC()
		if alle(q.alt[:4]) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	for i, w := range q.alt {
		if lebt := w.Value() != nil; lebt != (i == 4) {
			t.Errorf("Fahrplan v%d: im Speicher %v", i+1, lebt)
		}
	}
	runtime.KeepAlive(a)
}

func alle(l []weak.Pointer[Fahrplan]) bool {
	for _, w := range l {
		if w.Value() != nil {
			return false
		}
	}
	return true
}

// Lädt ein neuer Fahrplan, sind die abgeschlossenen Tage schon aus dem Speicher; der laufende bleibt für Karte und Tafel. Scheitert das
// Laden, kommen sie wieder.
func TestTageMachenDemFahrplanPlatz(t *testing.T) {
	_, q := einfacheQuelle(t)
	b := neuerBetrieb(t, q, testTag+4, 12, testTag, func(e *einstellungen.Auskunft) { e.TageImSpeicher = 9 })
	b.schritt(0)
	lade := func(d Datum) *Zeitleiste {
		t.Helper()
		z, err := b.a.tag(context.Background(), b.a.p, d)
		if err != nil {
			t.Fatal(err)
		}
		return z
	}
	if !lade(testTag).Abgeschlossen() || lade(testTag+4).Abgeschlossen() {
		t.Fatal("der Test braucht einen abgeschlossenen und einen offenen Tag")
	}
	im := func(d Datum) bool {
		b.a.mu.RLock()
		defer b.a.mu.RUnlock()
		return b.a.tage[d] != nil
	}
	var beimLaden [2]bool
	q.stoere = func(was string, _ Datum) error {
		if was != "fahrplan" {
			return nil
		}
		beimLaden = [2]bool{im(testTag), im(testTag + 4)}
		return errStoerung
	}
	q.versionen = append(q.versionen, "neu")
	if err := b.a.Aktualisiere(context.Background()); err == nil {
		t.Fatal("der Fahrplan lud trotz Störung")
	}
	if beimLaden != [2]bool{false, true} {
		t.Errorf("beim Laden im Speicher: abgeschlossener Tag %v, laufender %v", beimLaden[0], beimLaden[1])
	}
	q.stoere = nil
	if !lade(testTag).Abgeschlossen() {
		t.Error("der abgeschlossene Tag kommt nicht wieder")
	}
}
