package rekonstruktion

import (
	"context"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

// tagFragen sind alle Adressen, deren Antwort aus der Echtzeit von Betriebstagen entsteht, zum Testtag. Eine neue gehört hierher.
func tagFragen(p *Fahrplan) map[string]string {
	tag := testTag.String()
	x, y := kachelXY(10, 52.2, 13.0)
	ax, ay := kachelXY(ausfallKachel, 52.2, 13.0)
	return map[string]string{
		"Prognosen":       "/karte/prognosen?tag=" + tag,
		"Tafel":           "/karte/tafel?bahnhof=Christusplatz&art=an&zeit=" + tag + "%2008:00",
		"Anschlüsse":      "/karte/anschluesse?bahnhof=Christusplatz&von=" + tag,
		"Lage":            "/karte/lage?zeit=" + tag + "%2008:20",
		"Lage im Rahmen":  "/karte/lage?rahmen=12,51,14,53&zoom=12&zeit=" + tag + "%2008:20",
		"Halt":            "/karte/halt?id=C&zeit=" + tag + "%2008:20",
		"Fahrzeuge":       fmt.Sprintf("/karte/fahrzeuge/10/%d/%d?zeit=%s%%2008:20", x, y, tag),
		"Fahrzeug":        "/karte/fahrzeug?zoom=12&id=" + p.fahrzeugID(testTag, 0) + "&zeit=" + tag + "%2008:20",
		"Ausfälle":        fmt.Sprintf("/karte/ausfaelle/%d/%d/%d?zeit=%s%%2008:00", ausfallKachel, ax, ay, tag),
		"Linie":           "/karte/linie/fahrzeuge?zoom=12&name=RE1%20%C2%B7%20&zeit=" + tag + "%2008:20",
		"Reise":           "/reise/einzeln?von=halt:A&nach=halt:C&ab=" + tag + "%2008:00",
		"Reisen je Woche": "/reise/zeiten?von=halt:A&nach=halt:C&von_h=8&bis_h=9",
	}
}

type tagAntwort struct{ dauer, etag, inhalt string }

var ohneDauer = regexp.MustCompile(`"millisekunden":\d+`)

func (b *betrieb) frage(pfad, etag string) (int, tagAntwort) {
	b.t.Helper()
	r, w := httptest.NewRequest("GET", pfad, nil), httptest.NewRecorder()
	if etag != "" {
		r.Header.Set("If-None-Match", etag)
	}
	b.a.OeffentlicherHandler().ServeHTTP(w, r)
	if w.Code != 200 && w.Code != 304 {
		b.t.Fatalf("%s: %d %s", pfad, w.Code, w.Body)
	}
	return w.Code, tagAntwort{w.Header().Get("Cache-Control"), w.Header().Get("ETag"), ohneDauer.ReplaceAllString(w.Body.String(), "")}
}

func lange(x tagAntwort) bool {
	return strings.HasPrefix(x.dauer, "public, max-age=86400,") || strings.HasPrefix(x.dauer, "public, max-age=3600,")
}

// herkunftBetrieb ist eine Auskunft acht Tage nach dem Testtag. F1 und F5 kommen eine Minute später an, und der Testtag
// bleibt nach dem ersten Laden offen, wenn scheitert das sagt: Es ist nicht festzustellen, ob dabei noch etwas ankam.
func herkunftBetrieb(t *testing.T, scheitert bool) (*Fahrplan, *betrieb) {
	p, q := einfacheQuelle(t)
	q.meldungen = []betriebsMeldung{melde(p, testTag, 0, 2, uhr(8, 0), uhr(8, 0), 1), melde(p, testTag, 4, 1, uhr(8, 0), uhr(8, 0), 1)}
	b := neuerBetrieb(t, q, testTag+8, 12, testTag+8, func(e *einstellungen.Auskunft) {
		e.ReiseZeitenRasterMin, e.ReiseZeitenMaxTage, e.TageImSpeicher = 60, 8, 20
	})
	if err := b.a.Aktualisiere(context.Background()); err != nil {
		t.Fatal(err)
	}
	q.stoere = func(was string, d Datum) error {
		if scheitert && was == "zaehlen" && d == testTag {
			scheitert = false
			return errStoerung
		}
		return nil
	}
	return p, b
}

// berichtige meldet F1 und F5 am Testtag stark verspätet und lässt F7 (ab C) ausfallen; das nächste Nachladen liest es.
func (b *betrieb) berichtige(p *Fahrplan) {
	for _, m := range []betriebsMeldung{melde(p, testTag, 0, 2, 0, uhr(8, 5), 12), melde(p, testTag, 0, 1, 0, uhr(8, 5), 12), melde(p, testTag, 4, 1, 0, uhr(8, 5), 25), melde(p, testTag, 6, 0, 0, uhr(8, 5), 0)} {
		if m.f == 6 {
			m.fst = 3
		}
		m.um = b.q.jetzt().Unix()
		b.q.meldungen = append(b.q.meldungen, m)
	}
}

// schliesse lädt den Testtag nach, noch einmal von vorn, bis er schließt.
func (b *betrieb) schliesseTesttag() {
	b.t.Helper()
	ctx := context.Background()
	b.a.mu.RLock()
	z := b.a.tage[testTag]
	b.a.mu.RUnlock()
	z.setzeZurueck(map[string]uint32{})
	for range 3 {
		if err := b.a.ladeNach(ctx); err != nil {
			b.t.Error(err)
		}
		if _, err := b.a.ladeFaellige(ctx); err != nil {
			b.t.Error(err)
		}
	}
	b.a.mu.RLock()
	z = b.a.tage[testTag]
	b.a.mu.RUnlock()
	if !z.endgueltig.Load() {
		b.t.Error("der Testtag schließt nicht")
	}
}

// frisch ist eine Auskunft, die nichts gemerkt hat, mit derselben Quelle und Uhr.
func (b *betrieb) frisch() *betrieb {
	x := neuerBetrieb(b.t, b.q, testTag+8, 12, testTag+8, func(e *einstellungen.Auskunft) { *e = b.a.e })
	b.q.jetzt = b.a.jetzt
	x.a.jetzt, x.a.log = b.a.jetzt, slog.New(slog.DiscardHandler)
	if err := x.a.Aktualisiere(context.Background()); err != nil {
		b.t.Fatal(err)
	}
	return x
}

// Bleibt ein alter Tag nach dem ersten Laden offen, ist jede Antwort aus ihm vorläufig: kurze Lebensdauer, kein ETag aus dem Stand der
// Daten. Kommt eine Berichtigung und schließt er, ist die nächste Antwort so, wie sie ein frischer Dienst gibt, auch wenn der Browser die
// alte noch hat, und gilt lange. Danach kommt sie mit 304, ohne Rechnung.
func TestAntwortFolgtDemTag(t *testing.T) {
	p, _ := einfacheQuelle(t)
	for name, pfad := range tagFragen(p) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p, b := herkunftBetrieb(t, true)
			_, erste := b.frage(pfad, "")
			if lange(erste) || strings.HasPrefix(erste.etag, `"v`) || b.a.tage[testTag].Abgeschlossen() {
				t.Fatalf("offener Tag: %s %s, abgeschlossen %v", erste.dauer, erste.etag, b.a.tage[testTag].Abgeschlossen())
			}
			if _, x := b.frage(pfad, ""); x.inhalt != erste.inhalt || lange(x) {
				t.Errorf("dieselbe Frage noch einmal: %s", x.dauer)
			}
			b.berichtige(p)
			z := b.a.tage[testTag]
			z.setzeZurueck(map[string]uint32{})
			if err := b.a.ladeNach(context.Background()); err != nil || z.Abgeschlossen() {
				t.Fatal(err, z.Abgeschlossen())
			}
			if _, x := b.frage(pfad, ""); lange(x) || (x.inhalt == erste.inhalt) != (name == "Reisen je Woche") { // die gelten 15 Minuten
				t.Errorf("berichtigt und noch offen: %s, anders als davor: %v", x.dauer, x.inhalt != erste.inhalt)
			}
			b.schliesseTesttag()
			code, zweite := b.frage(pfad, erste.etag)
			_, soll := b.frisch().frage(pfad, "")
			if code != 200 || zweite.inhalt != soll.inhalt {
				t.Fatalf("nach der Berichtigung: %d\n%s\nstatt\n%s", code, zweite.inhalt, soll.inhalt)
			}
			if zweite.inhalt == erste.inhalt {
				t.Fatal("die Berichtigung ändert die Antwort nicht: Der Test prüft nichts")
			}
			if name == "Reisen je Woche" { // gestern ist noch offen
				if lange(zweite) || !strings.Contains(zweite.dauer, "must-revalidate") {
					t.Errorf("mit offenem gestern: %s", zweite.dauer)
				}
				return
			}
			if !lange(zweite) {
				t.Errorf("geschlossen: %s", zweite.dauer)
			}
			if code, x := b.frage(pfad, zweite.etag); code != 304 || !lange(x) {
				t.Errorf("bekannt: %d %s", code, x.dauer)
			}
		})
	}
}

// Schließt ein Tag, während eine Antwort rechnet, die ihn noch offen sah, bleibt sie vorläufig, und die nächste Frage bekommt die
// Berichtigung.
func TestTagSchliesstWaehrendDerRechnung(t *testing.T) {
	tag, danach := testTag.String(), (testTag + 1).String()
	for name, pfad := range map[string]string{ // die ersten beiden lesen den Testtag, bevor der nächste lädt, die anderen danach
		"Anschlüsse": "/karte/anschluesse?bahnhof=Christusplatz&von=" + tag + "&bis=" + danach,
		"Tafel":      "/karte/tafel?bahnhof=Dorf&art=an&zeit=" + danach + "%2001:50",
		"Lage":       "/karte/lage?zeit=" + danach + "%2009:00",
		"Reise":      "/reise/einzeln?von=halt:A&nach=halt:C&ab=" + tag + "%2008:00",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p, b := herkunftBetrieb(t, true)
			b.q.meldungen = append(b.q.meldungen, melde(p, testTag, 7, 2, uhr(25, 0), uhr(25, 0), 1)) // N1 ist um 2 Uhr nachts in Dorf
			fertig := false
			b.q.mu.Lock()
			b.q.waehrend = func() {
				if z := b.a.tage[testTag]; z == nil || fertig {
					return
				}
				fertig = true
				b.berichtige(p)
				m := melde(p, testTag, 7, 2, 0, uhr(25, 30), 8)
				m.um = b.q.jetzt().Unix()
				b.q.meldungen = append(b.q.meldungen, m)
				b.schliesseTesttag()
			}
			b.q.mu.Unlock()
			_, erste := b.frage(pfad, "")
			if !fertig || lange(erste) || strings.HasPrefix(erste.etag, `"v`) {
				t.Fatalf("schloss während der Rechnung (%v): %s %s", fertig, erste.dauer, erste.etag)
			}
			_, zweite := b.frage(pfad, "")
			code, _ := b.frage(pfad, zweite.etag)
			_, soll := b.frisch().frage(pfad, "")
			frueh := name == "Anschlüsse" || name == "Tafel"
			if code != 304 || (zweite.inhalt == erste.inhalt) == frueh || zweite.inhalt != soll.inhalt || !lange(zweite) {
				t.Errorf("danach: %d %s, wie ein frischer Dienst: %v, anders als davor: %v", code, zweite.dauer, zweite.inhalt == soll.inhalt, zweite.inhalt != erste.inhalt)
			}
		})
	}
}

// Die API erfährt aus derselben Quelle, ob eine Antwort fest ist: nicht, solange einer der Tage beim ersten Blick offen war.
func TestAPIFest(t *testing.T) {
	ctx, zone := context.Background(), time.UTC
	for _, scheitert := range []bool{true, false} {
		p, b := herkunftBetrieb(t, scheitert)
		_, _, fest, err := b.a.APIAbfahrten(ctx, "Anfang", time.Unix(zeit(p, 7, 55), 0).In(zone), time.Hour, false, "")
		if err != nil || fest == scheitert {
			t.Errorf("Abfahrten, Tag offen %v: fest %v, %v", scheitert, fest, err)
		}
		if f, fest, err := b.a.APIFahrt(ctx, p.fahrzeugID(testTag, 0), "", ""); err != nil || f == nil || fest == scheitert {
			t.Errorf("Fahrt, Tag offen %v: fest %v, %v", scheitert, fest, err)
		}
	}
}

// Fertige Tage bleiben billig: Dieselbe Frage rechnet nur einmal, auch wenn ein anderer Tag gerade nachlädt.
func TestFertigeTageRechnenEinmal(t *testing.T) {
	p, b := herkunftBetrieb(t, false)
	for name, pfad := range tagFragen(p) {
		b.frage(pfad, "")
		switch name {
		case "Lage", "Lage im Rahmen", "Fahrzeuge", "Prognosen": // Reise: TestReiseAbgeschlossenAusDemSpeicher
		default:
			continue
		}
		lagen, reisen, staende := b.a.karte.lagen.Laenge(), b.a.reisen.Laenge(), zaehlerStaende.Load()
		h := b.a.tage[testTag]
		h.mu.Lock() // wer jetzt rechnet, wartet
		fertig := make(chan struct{})
		go func() { b.frage(pfad, ""); close(fertig) }()
		select {
		case <-fertig:
		case <-time.After(5 * time.Second):
			t.Errorf("%s rechnet noch einmal", name)
		}
		h.mu.Unlock()
		<-fertig
		if b.a.karte.lagen.Laenge() != lagen || b.a.reisen.Laenge() != reisen || zaehlerStaende.Load() != staende {
			t.Errorf("%s legt noch einmal ab", name)
		}
	}
}

// Eine Frage gilt auf die Minute: Mit Sekunden gestellt, bekommt sie dieselbe Antwort, und sie hinterlässt im Speicher keine, die
// um diese Sekunden verschoben ist.
func TestFrageGiltAufDieMinute(t *testing.T) {
	p, _ := einfacheQuelle(t)
	for name, pfad := range tagFragen(p) {
		mit := strings.NewReplacer("%2008:00", "%2008:00:40", "%2008:20", "%2008:20:40").Replace(pfad)
		if mit == pfad {
			continue
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, b := herkunftBetrieb(t, false)
			_, erste := b.frage(mit, "")
			_, zweite := b.frage(pfad, "")
			if _, soll := b.frisch().frage(pfad, ""); erste.inhalt != soll.inhalt || zweite.inhalt != soll.inhalt {
				t.Errorf("mit Sekunden:\n%s\ndanach ohne:\n%s\nstatt\n%s", erste.inhalt, zweite.inhalt, soll.inhalt)
			}
		})
	}
	_, b := herkunftBetrieb(t, false)
	b.vor(40 * time.Second)
	for _, pfad := range []string{"/karte/lage?", "/karte/tafel?bahnhof=Christusplatz"} { // ohne Zeit: jetzt, auch auf die Minute
		if _, x := b.frage(pfad, ""); !strings.Contains(x.inhalt, `"zeit":"`+b.jetzt.Truncate(time.Minute).In(b.a.zone).Format(time.RFC3339)+`"`) {
			t.Errorf("%s: %.300s", pfad, x.inhalt)
		}
	}
}

// nebenQuelle ist eine Quelle, deren Gleise und Meldungen auf Wunsch fehlen.
type nebenQuelle struct {
	*betriebsQuelle
	gleise, meldungen error
}

func (q *nebenQuelle) TafelGleise(context.Context, Datum, Datum, []string) (map[irisSchluessel][2]string, error) {
	return nil, q.gleise
}

func (q *nebenQuelle) Meldungen(context.Context, []string, []string, []string, time.Time, time.Time) ([]Meldung, error) {
	return nil, q.meldungen
}

// Scheitert eine Abfrage nebenbei, kommt die Antwort trotzdem. Sie gilt aber nur kurz und bleibt in keinem Speicher, auch wenn alle
// Tage geschlossen sind: Die nächste Frage bekommt das Fehlende.
func TestFehlendeAngabeBleibtVorlaeufig(t *testing.T) {
	ctx := context.Background()
	for name, stoere := range map[string]func(*Auskunft, *nebenQuelle, bool){
		"Gleise": func(_ *Auskunft, q *nebenQuelle, ja bool) {
			if q.gleise = nil; ja {
				q.gleise = errStoerung
			}
		},
		"Meldungen": func(_ *Auskunft, q *nebenQuelle, ja bool) {
			if q.meldungen = nil; ja {
				q.meldungen = errStoerung
			}
		},
		"Gemeinden": func(a *Auskunft, _ *nebenQuelle, ja bool) { a.NamenFolgen(ja) },
	} {
		t.Run(name, func(t *testing.T) {
			p, b := herkunftBetrieb(t, false)
			for i := range p.Fahrten {
				p.Fahrten[i].Nummer = fmt.Sprint(100 + i)
			}
			q := &nebenQuelle{betriebsQuelle: b.q}
			b.a.q = q
			api := func() map[string]bool {
				_, _, ab, err := b.a.APIAbfahrten(ctx, "Anfang", time.Unix(zeit(p, 7, 55), 0), time.Hour, false, "")
				_, fahrt, err2 := b.a.APIFahrt(ctx, p.fahrzeugID(testTag, 0), "", "")
				if err != nil || err2 != nil {
					t.Fatal(err, err2)
				}
				return map[string]bool{"API Abfahrten": ab, "API Fahrt": fahrt}
			}
			fragen := map[string]string{"Reise": tagFragen(p)["Reise"]}
			if name != "Meldungen" { // die nennt nur die Reise
				fragen["Tafel"] = tagFragen(p)["Tafel"]
			}
			if name == "Gemeinden" {
				fragen["Fahrzeug"] = tagFragen(p)["Fahrzeug"]
			}
			stoere(b.a, q, true)
			for was, pfad := range fragen {
				if _, x := b.frage(pfad, ""); lange(x) || strings.HasPrefix(x.etag, `"v`) {
					t.Errorf("%s, gestört: %s %s", was, x.dauer, x.etag)
				}
			}
			for was, fest := range api() {
				if fest && name != "Meldungen" {
					t.Errorf("%s, gestört: fest", was)
				}
			}
			if b.a.reisen.Laenge() != 0 {
				t.Error("die Reise ohne die Angabe liegt im Speicher")
			}
			stoere(b.a, q, false)
			for was, pfad := range fragen {
				if _, x := b.frage(pfad, ""); !lange(x) {
					t.Errorf("%s, wieder da: %s", was, x.dauer)
				}
			}
			for was, fest := range api() {
				if !fest {
					t.Errorf("%s, wieder da: nicht fest", was)
				}
			}
		})
	}
}

// Was noch kommt, gilt nur kurz: ein späterer Stand der Fahrzeugkarte und Tage, die der Fahrplan nicht mehr kennt. Ein neuer Fahrplan
// kann sie kennen. Sind sie vorbei, ändert sich daran nichts mehr.
func TestZukunftGiltKurz(t *testing.T) {
	p, b := herkunftBetrieb(t, false)
	x, y := kachelXY(10, 52.2, 13.0)
	danach := testTag + 40
	if p.Gueltig(danach) == nil {
		t.Fatal("der Fahrplan kennt den Tag: Der Test prüft nichts")
	}
	kachel := func(zeit string) tagAntwort {
		_, a := b.frage(fmt.Sprintf("/karte/fahrzeuge/10/%d/%d?zeit=%s", x, y, zeit), "")
		return a
	}
	_, laufend := b.frage("/karte/lage", "")
	for _, zeit := range []string{(testTag + 8).String() + "%2015:00", (testTag + 9).String() + "%2008:20", danach.String() + "%2008:20"} {
		if a := kachel(zeit); a.dauer != laufend.dauer {
			t.Errorf("Fahrzeuge um %s: %s statt %s", zeit, a.dauer, laufend.dauer)
		}
	}
	lage := "/karte/lage?zeit=" + danach.String() + "%2008:20"
	if _, a := b.frage(lage, ""); lange(a) {
		t.Errorf("Tag nach dem Fahrplan: %s", a.dauer)
	}
	b.vor(40 * 24 * time.Hour)
	if _, a := b.frage(lage, ""); !lange(a) {
		t.Errorf("derselbe Tag, inzwischen vorbei: %s", a.dauer)
	}
}

// Ein Tag, der inzwischen schloss und dem Speicher schon wieder weichen musste, macht die Reisezeiten von davor ungültig.
func TestGeschlossenerTagWeicht(t *testing.T) {
	p, b := herkunftBetrieb(t, true)
	pfad := tagFragen(p)["Reisen je Woche"]
	_, erste := b.frage(pfad, "")
	b.berichtige(p)
	b.schliesseTesttag()
	b.a.mu.Lock()
	delete(b.a.tage, testTag)
	b.a.mu.Unlock()
	_, zweite := b.frage(pfad, "")
	if _, soll := b.frisch().frage(pfad, ""); zweite.inhalt != soll.inhalt || zweite.inhalt == erste.inhalt {
		t.Errorf("nach der Berichtigung:\n%s\nstatt\n%s", zweite.inhalt, soll.inhalt)
	}
}
