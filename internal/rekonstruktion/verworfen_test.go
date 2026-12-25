package rekonstruktion

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/absturz"
)

// stuerztAb lässt das Laden von testTag abstürzen: „laden“ (am Stück oder zum ersten Mal), „nachladen“ oder beides.
func stuerztAb(was ...string) func(string, Datum) error {
	return func(w string, d Datum) error {
		if d == testTag && strings.Contains(strings.Join(was, " ")+" ", w+" ") {
			panic("kaputt")
		}
		return nil
	}
}

// Stürzt das Laden am Stück bis über die Frist ab, schließt der Tag nicht mit dem, was er hat: Ihm fehlt vielleicht eine
// Berichtigung, die nur dieses Laden bringt. Seine Fakten bleiben offen, bis es gelingt, und stimmen dann (Codex zu #202).
func TestAbsturzBeimLadenAmStueck(t *testing.T) {
	for _, was := range []string{"laden", "nachladen"} { // nachladen: auch das Nachholen beim Tausch
		p, q := einfacheQuelle(t)
		const fernbus = 8
		q.meldungen = []betriebsMeldung{
			melde(p, testTag, fernbus, 2, uhr(47, 0), uhr(47, 0), 1),
			melde(p, testTag, 7, 2, uhr(48, 2), uhr(48, 2), 1),
			melde(p, testTag, fernbus, 2, uhr(48, 10), uhr(47, 30), 7), // spät eingetragen, älter als das schon Geladene
		}
		b := neuerBetrieb(t, q, testTag, 48, testTag, nil)
		ctx := context.Background()
		b.schritt(0)
		b.schritt(5 * time.Minute)
		b.a.ladeNach(ctx)
		if s := b.lage(p, testTag, fernbus); s != "+1" {
			t.Fatalf("Ausgangslage: %s", s)
		}
		q.stoere = stuerztAb(was)
		for d := time.Duration(0); d < b.a.e.EchtzeitAbschlussFrist.D()+6*time.Hour; d += 30 * time.Minute {
			b.schritt(30 * time.Minute)
			b.a.ladeNach(ctx)
			if s, _ := b.ziel.FaktenStand(ctx, testTag); was == "laden" && s.Abgeschlossen {
				t.Fatalf("%s: nach %v mit fehlenden Zeilen abgeschlossen", was, d)
			}
		}
		q.stoere = nil
		for range 12 {
			b.schritt(10 * time.Minute)
			b.a.ladeNach(ctx)
		}
		s, _ := b.ziel.FaktenStand(ctx, testTag)
		if v := b.a.verworfene(); len(v) != 0 || b.a.stand(testTag, tagAbsturz).fehler != 0 {
			t.Errorf("%s: der geschlossene Tag gilt noch als verworfen: %v", was, v)
		}
		if z := faktenText(b.ziel.faktenSpeicher)[testTag.String()+" FB 2"]; !s.Abgeschlossen || !strings.Contains(z, " 420 ") {
			t.Errorf("%s: danach abgeschlossen %v, Fernbus %q, erwartet 7 Minuten", was, s.Abgeschlossen, z)
		}
	}
}

// Stürzt das Nachladen ab, ist der Tag gleich weg, auch für die Fakten, und lädt von vorn; nach jedem weiteren Absturz mit größerem
// Abstand, auch wenn das Laden dazwischen gelingt.
func TestAbsturzBeimNachladen(t *testing.T) {
	_, q := einfacheQuelle(t)
	b := neuerBetrieb(t, q, testTag, 7, testTag, nil)
	ctx := context.Background()
	b.schritt(0)
	b.schritt(time.Minute)
	vorher := b.zeilen(testTag)
	var pausen []time.Duration
	for range 5 {
		z, err := b.a.tag(ctx, b.a.p, testTag)
		if err != nil {
			t.Fatal(err)
		}
		q.stoere = stuerztAb("nachladen")
		b.vor(time.Minute)
		if err := b.a.ladeNach(ctx); absturz.Aus(err) == nil {
			t.Fatalf("Absturz erwartet: %v", err)
		}
		q.stoere = nil
		if b.a.tage[testTag] != nil || !z.marke.verworfen.Load() || z.bestaetigt.Load() {
			t.Fatal("der Tag gilt noch")
		}
		k, err := b.fs.kontext(ctx, b.a.p, z, testTag, b.jetzt.Add(2*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if err := b.fs.zeigeTag(ctx, &faktenRunde{jetzt: k.jetzt}, k, 0); !errors.Is(err, errVerworfen) {
			t.Errorf("Fakten aus dem verworfenen Tag: %v", err)
		}
		pausen = append(pausen, max(0, b.a.stand(testTag, tagAbsturz).naechster.Sub(b.jetzt)))
		if _, err := b.a.tag(ctx, b.a.p, testTag); (err != nil) != (pausen[len(pausen)-1] > 0) {
			t.Errorf("Pause %v, Laden: %v", pausen[len(pausen)-1], err)
		}
		b.vor(pausen[len(pausen)-1])
	}
	if n := b.zeilen(testTag); n != vorher {
		t.Errorf("%d statt %d Zeilen", n, vorher)
	}
	if pausen[0] != 0 || pausen[2] <= pausen[1] || pausen[4] <= pausen[3] && pausen[4] < erstesLadenHoechstens {
		t.Errorf("Pausen %v sollen wachsen", pausen)
	}
	for range 5 { // danach ist alles wie immer, und nach einem ganzen Takt beginnt die Zählung neu
		b.schritt(20 * time.Minute)
		b.a.ladeNach(ctx)
	}
	if b.zeilen(testTag) <= vorher || !b.a.tage[testTag].bestaetigt.Load() || b.a.stand(testTag, tagAbsturz).fehler != 0 {
		t.Errorf("danach: %d Zeilen, %+v", b.zeilen(testTag), b.a.stand(testTag, tagAbsturz))
	}
}

// Ein Nachladen, das hängt, während der Tag verworfen wird, endet, und hinterlässt keinen Fehlversuch für den neuen Tag.
func TestVerwerfenHaeltNachladenAn(t *testing.T) {
	_, q := einfacheQuelle(t)
	b := neuerBetrieb(t, q, testTag, 7, testTag, nil)
	b.schritt(0)
	haengt := make(chan struct{}, 10)
	q.haengt = func(d Datum) bool {
		if d == testTag {
			haengt <- struct{}{}
		}
		return d == testTag
	}
	fertig := make(chan error)
	go func() { fertig <- b.a.ladeNach(context.Background()) }()
	<-haengt
	z := b.a.tage[testTag]
	b.a.verwirf(z, errors.New("kaputt"))
	select {
	case <-fertig:
	case <-time.After(5 * time.Second):
		t.Fatal("das Nachladen des verworfenen Tages läuft weiter")
	}
	if !z.laden.TryLock() || b.a.stand(testTag, tagNachladen).fehler != 0 {
		t.Errorf("Rest des verworfenen Tages: %+v", b.a.stand(testTag, tagNachladen))
	}
	b.vor(b.a.e.EchtzeitVeraltetNach.D())
	if x := strings.Join(b.a.Veraltet(), " "); !strings.Contains(x, testTag.String()+", verworfen") || b.a.rueckstand() < b.a.e.EchtzeitVeraltetNach.D() {
		t.Errorf("der fehlende Tag fällt niemandem auf: %s, %v", x, b.a.rueckstand())
	}
}

func reiseAuskunft(t *testing.T, spaeter time.Duration, tage int) (*Auskunft, *speicherQuelle, func(melde func(ReiseSchritt)) (string, error)) {
	t.Helper()
	p := testPlan(t)
	q := &speicherQuelle{testQuelle: &testQuelle{p: p}, zeiten: map[string][]ReiseFahrt{}}
	e := testEinstellungen()
	e.ReiseZeitenMaxTage = tage
	a, err := NeueAuskunft(e, q, NeueGeo("http://127.0.0.1:1", "", "test", time.Second), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 12, 0), 0).Add(spaeter) }
	if err := a.Aktualisiere(context.Background()); err != nil {
		t.Fatal(err)
	}
	return a, q, func(melde func(ReiseSchritt)) (string, error) {
		var s []string
		_, err := a.Reisezeiten(context.Background(), "halt:A", "halt:D", 7, 8, "alle", func(x ReiseSchritt) {
			s = append(s, x.Text)
			if melde != nil {
				melde(x)
			}
		})
		return strings.Join(s, "\n"), err
	}
}

// Wird ein Tag verworfen, während eine Reise mit ihm rechnet, bleibt ihr Ergebnis nirgends, auch wenn der Tag inzwischen neu und heil
// geladen ist (Codex zu #202).
func TestReiseUeberVerworfenenTag(t *testing.T) {
	a, q, reise := reiseAuskunft(t, 24*time.Hour, 1)
	ctx, einmal := context.Background(), true
	_, err := reise(func(x ReiseSchritt) {
		if z := a.tage[testTag]; einmal && strings.HasSuffix(x.Text, "gerechnet") && z != nil {
			einmal = false
			a.verwirf(z, errors.New("kaputt"))
			if neu, err := a.tag(ctx, a.p, testTag); err != nil || neu == z {
				t.Errorf("der Tag lädt nicht neu: %v", err)
			}
		}
	})
	if einmal || !errors.Is(err, errVerworfen) || len(q.zeiten) != 0 || len(a.reise.m) != 0 {
		t.Errorf("Fehler %v, %d gespeichert, %d im Speicher", err, len(q.zeiten), len(a.reise.m))
	}
	if s, err := reise(nil); err != nil || !strings.Contains(s, "gerechnet") {
		t.Errorf("danach: %v\n%s", err, s)
	}
}

// In die Datenbank kommen nur Reisen über endgültige Tage. Die offener Tage gelten im Speicher, bis der Tag neu lädt.
func TestReiseOffenerTage(t *testing.T) {
	a, q, reise := reiseAuskunft(t, 24*time.Hour, 1) // gestern ist noch offen
	erwarte := func(wann, teil string, gespeichert int) {
		t.Helper()
		if s, err := reise(nil); err != nil || !strings.Contains(s, teil) || len(q.zeiten) != gespeichert {
			t.Errorf("%s: %v, %d gespeichert\n%s", wann, err, len(q.zeiten), s)
		}
	}
	erwarte("zum ersten Mal", "gerechnet", 0)
	erwarte("gleich danach", "aus dem Zwischenspeicher", 0)
	z := a.tage[testTag]
	jetzt := a.jetzt
	a.jetzt = func() time.Time { return jetzt().Add(time.Minute) }
	if err := a.ladeGanz(context.Background(), a.p, z); err != nil {
		t.Fatal(err)
	}
	erwarte("neu geladen", "gerechnet", 0)

	a, q, reise = reiseAuskunft(t, 5*24*time.Hour, 2) // vorgestern ist endgültig, gestern nicht
	erwarte("endgültig", "gerechnet", 1)
	// geschlossen mit dem, was er hatte: nicht endgültig
	a, q, reise = reiseAuskunft(t, 5*24*time.Hour, 2)
	z, err := a.tag(context.Background(), a.p, testTag+3)
	if err != nil || !z.Abgeschlossen() {
		t.Fatalf("%v", err)
	}
	z.lueckenhaft.Store(true)
	erwarte("lückenhaft", "gerechnet", 0)
}

// Was aus einem verworfenen Tag entstand, verlässt die Speicher, und was gerade noch rechnet, kommt nicht mehr hinein.
func TestVerwerfenLeertSpeicher(t *testing.T) {
	a := testAuskunft(t)
	ctx, jetzt := context.Background(), a.jetzt()
	fuelle := func() *fahrzeugStand {
		x, err := a.fahrzeugStand(ctx, jetzt)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.Kartenlage(ctx, jetzt, true, map[string]bool{"zug": true}); err != nil {
			t.Fatal(err)
		}
		return x
	}
	x := fuelle()
	if len(a.fahrzeuge.live) != 1 || a.karte.lagen.Bytes() == 0 {
		t.Fatalf("nichts abgelegt: %d Stände, %d Bytes", len(a.fahrzeuge.live), a.karte.lagen.Bytes())
	}
	a.auftraege.m = map[string]*reiseAuftrag{"fertig": {fertig: true}, "läuft": {}}
	a.verwirf(a.tage[testTag], errors.New("kaputt"))
	a.legeAus(a.p, x.aus, func() { a.legeFahrzeugStand(x, true, x.stand) })
	if len(a.fahrzeuge.live) != 0 || a.karte.lagen.Bytes() != 0 || len(a.auftraege.m) != 1 {
		t.Errorf("übrig: %d Stände, %d Bytes, %d Reisen", len(a.fahrzeuge.live), a.karte.lagen.Bytes(), len(a.auftraege.m))
	}
	if fuelle(); len(a.fahrzeuge.live) != 1 {
		t.Error("nach dem neuen Laden bleibt nichts im Speicher")
	}
}

// Ein Absturz beim Rechnen der Karte ist ein Fehler dieser Anfrage.
func TestAbsturzBeiKarte(t *testing.T) {
	a := testAuskunft(t)
	_, err := a.kartenFahrten(context.Background(), a.p, a.jetzt(), true, map[string]bool{"zug": true}, 2, nil, func(int, int64, int32, *Lage, int64, int64) { panic("kaputt") })
	if absturz.Aus(err) == nil {
		t.Errorf("Kartenlage: %v", err)
	}
	a.p.HaltIdx = nil // ein Fahrplan, den es so nicht geben darf
	if _, err := a.rechneFahrzeugStand(context.Background(), a.p, a.jetzt().Unix()); absturz.Aus(err) == nil {
		t.Errorf("Fahrzeugstand: %v", err)
	}
}
