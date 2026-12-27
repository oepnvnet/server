package rekonstruktion

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/frische"
)

type faktenSpeicher struct {
	zeilen [][]any
	stand  map[Datum][2]int64 // bis, abgeschlossen
	mit    map[Datum]string   // Fahrplan
	n      map[Datum]uint64   // Zeilen laut Stand
	feste  map[Datum][][]any  // ein Tag, der gerade ganz neu entsteht
}

// rundeGanz lädt wie im Betrieb erst alle fälligen Tage am Stück und danach noch einmal nach, und schreibt dann die Fakten.
func rundeGanz(fs *Faktenschreiber) error {
	ctx, a := context.Background(), fs.a
	heute := DatumAus(a.jetzt().In(a.zone))
	for d := heute - 2; d <= heute; d++ {
		if a.p.deckt(d) == nil && d.String() >= fs.e.AbTag && (fs.e.BisTag == "" || d.String() <= fs.e.BisTag) {
			if _, err := a.tag(ctx, a.p, d); err != nil {
				return err
			}
		}
	}
	for range 2 { // beim zweiten Mal schließen, die vorbei sind
		for range len(a.tage) {
			if _, err := a.ladeFaellige(ctx); err != nil {
				return err
			}
		}
		if err := a.ladeNach(ctx); err != nil {
			return err
		}
	}
	return fs.Runde(ctx)
}

func (f *faktenSpeicher) FaktenStand(_ context.Context, d Datum) (FaktenStand, error) {
	s := f.stand[d]
	return FaktenStand{Bis: s[0], Abgeschlossen: s[1] == 1, Fahrplan: f.mit[d], Zeilen: f.n[d], Vorhanden: uint64(zeilenAm(f, d))}, nil
}

func (f *faktenSpeicher) SchreibeFakten(_ context.Context, z [][]any) error {
	f.zeilen = append(f.zeilen, z...)
	return nil
}

func (f *faktenSpeicher) SetzeFaktenStand(_ context.Context, d Datum, fahrplan string, bis int64, ab bool, n uint64) error {
	if f.mit == nil {
		f.mit, f.n = map[Datum]string{}, map[Datum]uint64{}
	}
	f.mit[d], f.n[d] = fahrplan, n
	x := int64(0)
	if ab {
		x = 1
	}
	f.stand[d] = [2]int64{bis, x}
	return nil
}

func (f *faktenSpeicher) BeginneFeste(_ context.Context, d Datum) error {
	if f.feste == nil {
		f.feste = map[Datum][][]any{}
	}
	f.feste[d] = nil
	return nil
}

func (f *faktenSpeicher) SchreibeFeste(_ context.Context, d Datum, z [][]any) error {
	f.feste[d] = append(f.feste[d], z...)
	return nil
}

func (f *faktenSpeicher) TauscheFeste(ctx context.Context, d Datum, fahrplan string, _ bool) error {
	f.SetzeFaktenStand(ctx, d, fahrplan+datenbank.NeuMarke, 1, false, 0)
	f.setzeEin(d)
	return nil
}

func (f *faktenSpeicher) setzeEin(d Datum) {
	f.zeilen = append(slices.DeleteFunc(slices.Clone(f.zeilen), func(z []any) bool { return z[0].(time.Time).Equal(d.Zeit()) }), f.feste[d]...)
}

func zeilenAm(f *faktenSpeicher, d Datum) int {
	n := 0
	for _, z := range f.zeilen {
		if z[0].(time.Time).Equal(d.Zeit()) {
			n++
		}
	}
	return n
}

// Neu schreiben: Ein vorgemerkter Tag entsteht in der nächsten Runde vollständig neu, ohne Doppelte.
func TestFaktenNeuSchreiben(t *testing.T) {
	a := testAuskunft(t)
	p := a.p
	ziel := &faktenSpeicher{stand: map[Datum][2]int64{}}
	e := einstellungen.Vorgaben().Editor
	e.AbTag = testTag.String()
	e.SchreibStapel = 3
	fs := NeuerFaktenschreiber(a, ziel, e, nil, nil)
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 12, 0)+2*86400, 0) }
	if err := rundeGanz(fs); err != nil {
		t.Fatal(err)
	}
	vorher := zeilenAm(ziel, testTag)
	if vorher == 0 || ziel.stand[testTag][1] != 1 {
		t.Fatalf("Testtag erst vollständig schreiben: %d Zeilen, Stand %v", vorher, ziel.stand[testTag])
	}
	if err := fs.SchreibeNeu(testTag - 1); err == nil || !strings.Contains(err.Error(), "editor.ab_tag") {
		t.Fatalf("Tag vor ab_tag: Fehler mit Hinweis erwartet, bekam %v", err)
	}
	var geloescht []string
	fs.BeiLoeschen(func(tag string) { geloescht = append(geloescht, tag) })
	if err := fs.SchreibeNeu(testTag); err != nil {
		t.Fatal(err)
	}
	if err := rundeGanz(fs); err != nil {
		t.Fatal(err)
	}
	if n := zeilenAm(ziel, testTag); n != vorher || ziel.stand[testTag][1] != 1 {
		t.Fatalf("nach dem Neuschreiben %d Zeilen (vorher %d), Stand %v", n, vorher, ziel.stand[testTag])
	}
	if len(geloescht) != 1 || geloescht[0] != testTag.String() {
		t.Fatalf("gelöschter Tag an BeiLoeschen gemeldet: %v", geloescht)
	}
}

// Der Neuaufbau rechnet je Fahrplan nur dessen Tage: editor.bis_tag begrenzt die Runde.
func TestFaktenBisTag(t *testing.T) {
	a := testAuskunft(t)
	ziel := &faktenSpeicher{stand: map[Datum][2]int64{}}
	e := einstellungen.Vorgaben().Editor
	e.AbTag, e.BisTag = (testTag - 1).String(), testTag.String()
	e.NachholenJeRunde = 31
	fs := NeuerFaktenschreiber(a, ziel, e, nil, nil)
	a.jetzt = func() time.Time { return time.Unix(zeit(a.p, 12, 0)+5*86400, 0) }
	if err := rundeGanz(fs); err != nil {
		t.Fatal(err)
	}
	for tag, soll := range map[Datum]bool{testTag - 2: false, testTag - 1: true, testTag: true, testTag + 1: false} {
		if _, da := ziel.stand[tag]; da != soll {
			t.Errorf("%s geschrieben: %v, erwartet %v", tag, da, soll)
		}
	}
}

// Route /fakten/neu: Grenze editor.neu_schreiben_max_tage (anderer Wert als die Vorgabe), Eingabefehler, Erfolg.
func TestFaktenNeuRoute(t *testing.T) {
	a := testAuskunft(t)
	e := einstellungen.Vorgaben().Editor
	e.AbTag = testTag.String()
	var z atomic.Pointer[Faktenschreiber]
	mux := frische.NeuerMux(frische.Lebensdauern{})
	FaktenNeuRoute(&z, 2)(mux)
	frage := func(q string) (int, string) {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("POST", "/fakten/neu?"+q, nil))
		return w.Code, w.Body.String()
	}
	if c, _ := frage("von=" + testTag.String()); c != http.StatusServiceUnavailable {
		t.Fatalf("ohne Faktenschreiber: %d", c)
	}
	z.Store(NeuerFaktenschreiber(a, &faktenSpeicher{stand: map[Datum][2]int64{}}, e, nil, nil))
	if c, b := frage("von=gestern"); c != http.StatusBadRequest || !strings.Contains(b, "JJJJ-MM-TT") {
		t.Fatalf("kein Tag: %d %s", c, b)
	}
	if c, b := frage("von=" + testTag.String() + "&bis=" + (testTag + 2).String()); c != http.StatusBadRequest || !strings.Contains(b, "höchstens 2") {
		t.Fatalf("drei Tage bei Grenze 2: %d %s", c, b)
	}
	if c, b := frage("von=" + testTag.String() + "&bis=" + (testTag + 1).String()); c != http.StatusAccepted || !strings.Contains(b, (testTag+1).String()) {
		t.Fatalf("zwei Tage: %d %s", c, b)
	}
}

func TestFaktenRunde(t *testing.T) {
	a := testAuskunft(t)
	p := a.p
	ziel := &faktenSpeicher{stand: map[Datum][2]int64{}}
	e := einstellungen.Vorgaben().Editor
	e.AbTag = testTag.String()
	e.SchreibStapel = 2 // kleine Stapel, anderer Wert als die Vorgabe
	fs := NeuerFaktenschreiber(a, ziel, e, nil, nil)
	// 9:00: nur Fahrten, die vor 6:00 (9:00 minus 3 h Puffer) enden, gelten als abgeschlossen
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 9, 0), 0) }
	if err := rundeGanz(fs); err != nil {
		t.Fatal(err)
	}
	vorher := len(ziel.zeilen)
	if ziel.stand[testTag][1] != 0 {
		t.Fatal("Tag noch offen")
	}
	// übernächster Tag 12:00: der Testtag ist vorbei und wird abgeschlossen, keine Zeile doppelt
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 12, 0)+2*86400, 0) }
	if err := rundeGanz(fs); err != nil {
		t.Fatal(err)
	}
	if ziel.stand[testTag][1] != 1 {
		t.Fatalf("Testtag abgeschlossen erwartet: %v", ziel.stand)
	}
	n := 0
	for _, f := range p.Aktiv(testTag) {
		s, e := p.Positionen(f)
		n += int(e - s)
	}
	gesehen := map[string]bool{}
	for _, z := range ziel.zeilen {
		if z[0].(time.Time).Equal(testTag.Zeit()) {
			k := fmt.Sprint(z[1], "/", z[2])
			if gesehen[k] {
				t.Fatalf("doppelt: %s", k)
			}
			gesehen[k] = true
		}
	}
	if len(gesehen) != n || vorher > n {
		t.Fatalf("%d Zeilen für den Testtag, erwartet %d (erste Runde %d)", len(gesehen), n, vorher)
	}
	// Neustart: neuer Schreiber, gleicher Stand → nichts Neues für den Testtag
	alt := len(ziel.zeilen)
	if err := rundeGanz(NeuerFaktenschreiber(a, ziel, e, nil, nil)); err != nil {
		t.Fatal(err)
	}
	for _, z := range ziel.zeilen[alt:] {
		if z[0].(time.Time).Equal(testTag.Zeit()) {
			t.Fatal("nach Neustart doppelt geschrieben")
		}
	}
	for _, z := range ziel.zeilen {
		if z[23] != "unbekannt" {
			t.Fatalf("ohne Grenzen Bundesland unbekannt: %v", z[23])
		}
	}
}

// Ein Tag schließt, sobald seine eigenen Fahrten vorbei sind; eine lange Fahrt an einem anderen Tag (Fernbus bis
// 68:55) hält ihn nicht offen. Puffer hier 1 h (anderer Wert als die Vorgabe).
func TestFaktenAbschlussJeTag(t *testing.T) {
	a := testAuskunft(t)
	p := a.p
	a.e.VerspaetungPuffer, a.e.EchtzeitGanzTakt = einstellungen.Dauer(time.Hour), 0
	p.Kalender = append(p.Kalender, Kalender{ID: "morgen", Tage: 0x7f, Von: testTag + 1, Bis: testTag + 1})
	p.FuegeFahrt(Fahrt{ID: "FB", Linie: 0, Ziel: "Dorf", Kalender: 1}, []int32{0, 4}, []uint32{1, 2}, []int32{uhr(20, 0), uhr(68, 55)}, []int32{uhr(20, 0), uhr(68, 55)})
	hashes := make([]uint64, len(p.Fahrten))
	for i := range hashes {
		hashes[i] = uint64(1000 + i)
	}
	p.Indexe(hashes)
	if p.TagesEnde(testTag) != uhr(8, 55) || p.TagesEnde(testTag+1) != uhr(68, 55) {
		t.Fatalf("Ende: %d / %d", p.TagesEnde(testTag), p.TagesEnde(testTag+1))
	}
	if _, spaet := p.Zeitraum(); p.TagesEnde(testTag+40) != spaet {
		t.Fatal("ohne Fahrt am Tag gilt die späteste Ankunft aller Fahrten")
	}
	ziel := &faktenSpeicher{stand: map[Datum][2]int64{}}
	e := einstellungen.Vorgaben().Editor
	e.AbTag = testTag.String()
	fs := NeuerFaktenschreiber(a, ziel, e, nil, nil)
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 9, 50), 0) } // 8:50 nach Abzug des Puffers: F6 (8:55) läuft
	if err := rundeGanz(fs); err != nil {
		t.Fatal(err)
	}
	if ziel.stand[testTag][1] != 0 {
		t.Fatal("Testtag vor dem Ende von F6 offen erwartet")
	}
	for _, x := range []struct {
		h  int
		zu bool
	}{{10, false}, {47, false}, {48, true}} { // auch ohne weitere Fahrt erst, wenn der Folgetag vorbei ist und er nicht mehr nachlädt
		a.jetzt = func() time.Time { return time.Unix(zeit(p, x.h, 1), 0) }
		if err := rundeGanz(fs); err != nil {
			t.Fatal(err)
		}
		if (ziel.stand[testTag][1] == 1) != x.zu || ziel.stand[testTag+1][1] == 1 {
			t.Fatalf("um %d:01 abgeschlossen erwartet: %v, Stand %v", x.h, x.zu, ziel.stand)
		}
	}
}

// verdichtungsSpeicher zeichnet auf, was der Faktenschreiber verdichten lässt.
type verdichtungsSpeicher struct {
	*faktenSpeicher
	abweichend []Datum
	abgleiche  int      // Aufrufe von AbweichendeTage
	aufrufe    []string // je VerdichteRunde: Tag, Runde (geschrieben der neuen Zeilen oder „prüfen“, dazu „genau“), abgeschlossen
	faktor     float64
	scheitern  int // so viele Aufrufe von VerdichteRunde scheitern noch
	bereinigt  []Datum
	ohne       bool // der Dienst verdichtet nicht
}

// BereinigeTag behält wie OPTIMIZE … FINAL je Halt einer Fahrt die letzte Zeile.
func (v *verdichtungsSpeicher) BereinigeTag(_ context.Context, d Datum) error {
	v.bereinigt = append(v.bereinigt, d)
	da := map[string]bool{}
	slices.Reverse(v.zeilen)
	v.zeilen = slices.DeleteFunc(v.zeilen, func(z []any) bool {
		k := fmt.Sprint(z[:3])
		alt := da[k]
		da[k] = true
		return alt && z[0].(time.Time).Equal(d.Zeit())
	})
	slices.Reverse(v.zeilen)
	return nil
}

func (v *verdichtungsSpeicher) TauscheFeste(ctx context.Context, d Datum, fahrplan string, verdichten bool) error {
	if v.scheitern > 0 {
		v.scheitern--
		return errors.New("ClickHouse weg")
	}
	if verdichten == v.ohne {
		return fmt.Errorf("verdichten: %v", verdichten)
	}
	return v.faktenSpeicher.TauscheFeste(ctx, d, fahrplan, verdichten)
}

func (v *verdichtungsSpeicher) VerdichteRunde(_ context.Context, d Datum, runde time.Time, ab, genau bool, faktor float64) (datenbank.Verdichtungsbericht, error) {
	if v.scheitern > 0 {
		v.scheitern--
		return datenbank.Verdichtungsbericht{}, errors.New("ClickHouse weg")
	}
	r := "prüfen"
	if !runde.IsZero() {
		r = runde.UTC().Format(time.DateTime)
	}
	if genau {
		r += " genau"
	}
	v.aufrufe = append(v.aufrufe, fmt.Sprintf("%s %s %v", d, r, ab))
	v.faktor = faktor
	return datenbank.Verdichtungsbericht{}, nil
}

func (v *verdichtungsSpeicher) AbweichendeTage(context.Context) ([]Datum, error) {
	v.abgleiche++
	return v.abweichend, nil
}

// Der Schreiber gleicht beim ersten Lauf alle Tage ab. Ein neuer Tag entsteht am Stück mit seinen verdichteten Tabellen; danach
// rechnet jede Runde nur ihre Zeilen ein: Die Runde ist der Wert von geschrieben in genau diesen Zeilen. Ohne neue Zeilen kein
// Aufruf, außer der Tag schließt.
func TestFaktenVerdichtungJeRunde(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.AbTag, e.BisTag = testTag.String(), testTag.String()
	e.Verdichten = true
	e.VerdichtenZusammenfassen = 3.5 // anderer Wert als die Vorgabe
	alt := testTag - 3

	a := testAuskunft(t)
	a.e.EchtzeitGanzTakt = 0
	p := a.p
	ziel := &verdichtungsSpeicher{faktenSpeicher: &faktenSpeicher{stand: map[Datum][2]int64{}}, abweichend: []Datum{alt}}
	fs := NeuerFaktenschreiber(a, ziel, e, nil, nil)
	um := func(h, m int) { a.jetzt = func() time.Time { return time.Unix(zeit(p, h, m), 0) } }
	runde := func(erwartet ...string) {
		t.Helper()
		ziel.aufrufe = nil
		if err := rundeGanz(fs); err != nil {
			t.Fatal(err)
		}
		if fmt.Sprint(ziel.aufrufe) != fmt.Sprint(erwartet) {
			t.Fatalf("%s: Aufrufe %v, erwartet %v", a.jetzt().In(p.Zone).Format("15:04"), ziel.aufrufe, erwartet)
		}
	}
	um(11, 25) // Puffer 3 h: Fahrten bis 8:25, der Tag endet 8:55
	runde(alt.String() + " prüfen false")
	n := len(ziel.zeilen)
	if n == 0 {
		t.Fatal("erste Runde schreibt keine Zeilen")
	}
	runde() // gleiche Zeit: nichts Neues
	um(11, 40)
	geschrieben := a.jetzt().UTC().Format(time.DateTime)
	runde(testTag.String() + " " + geschrieben + " false")
	if ziel.faktor != 3.5 || ziel.abgleiche != 1 || len(ziel.zeilen) == n {
		t.Fatalf("Faktor %v, %d Abgleiche, %d Zeilen (vorher %d)", ziel.faktor, ziel.abgleiche, len(ziel.zeilen), n)
	}
	for i, z := range ziel.zeilen {
		if g := z[25].(time.Time).UTC().Format(time.DateTime); (g == geschrieben) != (i >= n) {
			t.Fatalf("Zeile %d: geschrieben %s", i, g)
		}
	}
	// Neustart: Die erste Runde mit Zeilen prüft genau (doppelte Zeilen einer Runde, die davor abbrach)
	fs = NeuerFaktenschreiber(a, ziel, e, nil, nil)
	um(11, 52)
	runde(alt.String()+" prüfen false", testTag.String()+" "+a.jetzt().UTC().Format(time.DateTime)+" genau false")
	um(60, 0) // der Testtag schließt nach dem Folgetag mit seiner letzten Fahrt
	runde(testTag.String() + " " + a.jetzt().UTC().Format(time.DateTime) + " true")
}

// Bricht die Verdichtung einer Runde ab, prüft die nächste Runde den Tag zuerst (sonst fehlten die Zeilen der abgebrochenen Runde)
// und die nächsten Zeilen genau.
func TestFaktenVerdichtungNachAbbruch(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.AbTag = testTag.String()
	e.Verdichten = true
	a := testAuskunft(t)
	a.e.EchtzeitGanzTakt = 0
	p := a.p
	ziel := &verdichtungsSpeicher{faktenSpeicher: &faktenSpeicher{stand: map[Datum][2]int64{}}}
	fs := NeuerFaktenschreiber(a, ziel, e, nil, nil)
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 11, 25), 0) } // Puffer 3 h: Fahrten bis 8:25
	if err := rundeGanz(fs); err != nil {
		t.Fatal(err)
	}
	ziel.scheitern = 1
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 11, 40), 0) }
	if err := rundeGanz(fs); err == nil {
		t.Fatal("Fehler der Verdichtung erwartet")
	}
	ziel.aufrufe = nil
	if err := rundeGanz(fs); err != nil {
		t.Fatal(err)
	}
	if len(ziel.aufrufe) != 2 || ziel.aufrufe[0] != testTag.String()+" prüfen false" || !strings.Contains(ziel.aufrufe[1], " genau ") {
		t.Fatalf("nach dem Abbruch erwartet erst eine Prüfung des Testtags, dann seine Zeilen genau: %v", ziel.aufrufe)
	}
}

// Auch ohne verdichtete Tabellen (editor.verdichten = false) stehen die Fahrten einer Runde, die nach dem Schreiben abbrach, nach der
// nächsten nur einmal da (Befund 87).
func TestFaktenOhneVerdichtungNachAbbruch(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.AbTag, e.Verdichten, e.SchreibStapel = testTag.String(), false, 1
	a := testAuskunft(t)
	a.e.EchtzeitGanzTakt = 0
	p := a.p
	ziel := &abbruchSpeicher{verdichtungsSpeicher: &verdichtungsSpeicher{ohne: true, faktenSpeicher: &faktenSpeicher{stand: map[Datum][2]int64{}}}}
	fs := NeuerFaktenschreiber(a, ziel, e, nil, nil)
	um := func(h, m int) { a.jetzt = func() time.Time { return time.Unix(zeit(p, h, m), 0) } }
	um(11, 25) // Puffer 3 h: Fahrten bis 8:25
	if err := rundeGanz(fs); err != nil {
		t.Fatal(err)
	}
	um(12, 0)
	ziel.nach = func() { a.tage[testTag].gescheitert.Add(1) } // wie ein Nachladen, das gerade scheitert
	vorher := zeilenAm(ziel.faktenSpeicher, testTag)
	if err := rundeGanz(fs); err == nil || zeilenAm(ziel.faktenSpeicher, testTag) == vorher {
		t.Fatalf("Abbruch nach den ersten Zeilen erwartet: %v", err)
	}
	ziel.nach = nil
	if err := rundeGanz(fs); err != nil {
		t.Fatal(err)
	}
	da := map[string]bool{}
	for _, z := range ziel.zeilen {
		k := fmt.Sprint(z[:3])
		if da[k] {
			t.Fatalf("doppelt: %s", k)
		}
		da[k] = true
	}
	if len(ziel.bereinigt) != 1 || len(ziel.aufrufe) > 0 {
		t.Fatalf("bereinigt %v, verdichtet %v", ziel.bereinigt, ziel.aufrufe)
	}
}

// abbruchSpeicher ruft nach jedem Schreiben endgültiger Zeilen nach auf.
type abbruchSpeicher struct {
	*verdichtungsSpeicher
	nach func()
}

func (s *abbruchSpeicher) SchreibeFakten(ctx context.Context, z [][]any) error {
	err := s.verdichtungsSpeicher.SchreibeFakten(ctx, z)
	if s.nach != nil {
		s.nach()
	}
	return err
}

// offenerSpeicher nimmt neben den endgültigen auch die vorläufigen Zeilen auf. aktuell ist der ganze Tag, wie ihn Leser sehen; er
// wechselt nur in TauscheOffene. abbruch lässt eine Änderung scheitern, bevor sie wirkt.
type offenerSpeicher struct {
	*faktenSpeicher
	offen, bau, aktuell map[Datum][][]any
	doppelt             []string // Zeilen, die Leser je doppelt sahen
	weniger             []string // Tage, die beim Tausch je Zeilen verloren
	zuFrueh             []string // Stände, die kamen, bevor Leser den Tag sahen
	abbruch             func(was string) error
}

func neuerOffenerSpeicher() *offenerSpeicher {
	return &offenerSpeicher{faktenSpeicher: &faktenSpeicher{stand: map[Datum][2]int64{}}, offen: map[Datum][][]any{}, bau: map[Datum][][]any{}, aktuell: map[Datum][][]any{}}
}

func (o *offenerSpeicher) breche(was string) error {
	if o.abbruch == nil {
		return nil
	}
	return o.abbruch(was)
}

func (o *offenerSpeicher) BeginneOffene(_ context.Context, d Datum) error {
	if err := o.breche("vorläufige"); err != nil {
		return err
	}
	o.bau[d] = nil
	return nil
}

func (o *offenerSpeicher) SchreibeOffene(_ context.Context, d Datum, z [][]any) error {
	if err := o.breche("vorläufige"); err != nil {
		return err
	}
	o.bau[d] = append(o.bau[d], z...)
	return nil
}

func (o *offenerSpeicher) TauscheOffene(_ context.Context, d Datum, _ bool) error {
	if err := o.breche("tausch"); err != nil {
		return err
	}
	var ganz [][]any
	da := map[string]bool{}
	for _, z := range slices.Concat(o.zeilen, o.bau[d]) {
		if !z[0].(time.Time).Equal(d.Zeit()) {
			continue
		}
		if k := fmt.Sprint(d, " ", z[1], " ", z[2]); da[k] {
			o.doppelt = append(o.doppelt, k)
		} else {
			da[k] = true
		}
		ganz = append(ganz, z)
	}
	if len(ganz) < len(o.aktuell[d]) {
		o.weniger = append(o.weniger, fmt.Sprintf("%s: %d statt %d", d, len(ganz), len(o.aktuell[d])))
	}
	o.offen[d], o.aktuell[d] = o.bau[d], ganz
	return nil
}

func (o *offenerSpeicher) BeginneFeste(ctx context.Context, d Datum) error {
	if err := o.breche("endgültige"); err != nil {
		return err
	}
	return o.faktenSpeicher.BeginneFeste(ctx, d)
}

func (o *offenerSpeicher) SchreibeFeste(ctx context.Context, d Datum, z [][]any) error {
	if err := o.breche("endgültige"); err != nil {
		return err
	}
	return o.faktenSpeicher.SchreibeFeste(ctx, d, z)
}

func (o *offenerSpeicher) TauscheFeste(ctx context.Context, d Datum, fahrplan string, _ bool) error {
	if err := o.breche("endgültige"); err != nil {
		return err
	}
	o.faktenSpeicher.SetzeFaktenStand(ctx, d, fahrplan+datenbank.NeuMarke, 1, false, 0)
	if err := o.breche("endgültige"); err != nil {
		return err
	}
	o.setzeEin(d)
	return nil
}

// SchreibeFakten hält wie ReplacingMergeTree je Halt einer Fahrt nur die letzte Zeile.
func (o *offenerSpeicher) SchreibeFakten(ctx context.Context, z [][]any) error {
	if err := o.breche("endgültige"); err != nil {
		return err
	}
	o.zeilen = slices.DeleteFunc(slices.Clone(o.zeilen), func(alt []any) bool {
		return slices.ContainsFunc(z, func(neu []any) bool { return neu[0] == alt[0] && neu[1] == alt[1] && neu[2] == alt[2] })
	})
	return o.faktenSpeicher.SchreibeFakten(ctx, z)
}

func (o *offenerSpeicher) SetzeFaktenStand(ctx context.Context, d Datum, fahrplan string, bis int64, ab bool, n uint64) error {
	if err := o.breche("stand"); err != nil {
		return err
	}
	if n := zeilenAm(o.faktenSpeicher, d) + len(o.offen[d]); bis > 1 && n != len(o.aktuell[d]) { // Befund 74: der Stand vor den Lesern
		o.zuFrueh = append(o.zuFrueh, fmt.Sprintf("%s: Leser sehen %d von %d Zeilen", d, len(o.aktuell[d]), n))
	}
	return o.faktenSpeicher.SetzeFaktenStand(ctx, d, fahrplan, bis, ab, n)
}

func halteJe(zeilen [][]any, d Datum) string {
	je := map[string]int{}
	for _, z := range zeilen {
		if z[0].(time.Time).Equal(d.Zeit()) {
			je[z[1].(string)]++
		}
	}
	return fmt.Sprint(je)
}

// Der laufende Tag steht nach jeder Runde bis jetzt da (#41): Fahrten, die noch nicht endgültig sind, mit den schon
// fälligen Halten in den vorläufigen Zeilen, und jede Fahrt nie zugleich dort und in ankunft.
func TestFaktenLaufenderTag(t *testing.T) {
	a := testAuskunft(t)
	p := a.p
	ziel := neuerOffenerSpeicher()
	e := einstellungen.Vorgaben().Editor
	e.AbTag = testTag.String()
	e.SchreibStapel = 2 // kleine Stapel, anderer Wert als die Vorgabe
	fs := NeuerFaktenschreiber(a, ziel, e, nil, nil)
	runden := 0
	fs.NachRunde(func() { runden++ })
	for _, f := range []struct {
		wann              string
		jetzt             int64
		endgueltig, offen string
	}{
		// F2 und F4 fahren erst um 8:15 und 8:16 ab; F1 ist erst an zwei von drei Halten fällig
		{"unterwegs", zeit(p, 8, 12), "map[]", "map[F1:2 F3:1 F5:1]"},
		// Puffer 3 h: was bis 8:40 ankam, ist endgültig
		{"zum Teil endgültig", zeit(p, 11, 40), "map[F1:3 F2:2 F4:2 F5:2]", "map[F3:2 F6:2 F7:2]"},
		{"vorbei", zeit(p, 12, 0) + 2*86400, "map[F1:3 F2:2 F3:2 F4:2 F5:2 F6:2 F7:2]", "map[]"},
	} {
		a.jetzt = func() time.Time { return time.Unix(f.jetzt, 0) }
		if err := rundeGanz(fs); err != nil {
			t.Fatal(err)
		}
		if g, o := halteJe(ziel.zeilen, testTag), halteJe(ziel.offen[testTag], testTag); g != f.endgueltig || o != f.offen {
			t.Fatalf("%s: endgültig %s, erwartet %s; vorläufig %s, erwartet %s", f.wann, g, f.endgueltig, o, f.offen)
		}
	}
	if len(ziel.doppelt) > 0 {
		t.Fatalf("Fahrten zugleich vorläufig und endgültig: %v", ziel.doppelt)
	}
	if runden != 3 {
		t.Fatalf("NachRunde %d-mal gerufen, erwartet 3", runden)
	}
}

// Scheitert ein Schritt einer Runde, sehen die Leser weiter den Tag von vorher, vollständig; die nächste Runde holt alles nach.
func TestFaktenVorlaeufigScheitert(t *testing.T) {
	a := testAuskunft(t)
	p := a.p
	ziel := neuerOffenerSpeicher()
	e := einstellungen.Vorgaben().Editor
	e.AbTag = testTag.String()
	fs := NeuerFaktenschreiber(a, ziel, e, nil, nil)
	for _, m := range []int{25, 32} { // 11:25: endgültig bis 8:25
		a.jetzt = func() time.Time { return time.Unix(zeit(p, 11, m), 0) }
		if err := rundeGanz(fs); err != nil {
			t.Fatal(err)
		}
	}
	const ganz = "map[F1:3 F2:2 F3:2 F4:2 F5:2 F6:2 F7:2]"
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 12, 10), 0) }
	for _, was := range []string{"endgültige", "stand", "vorläufige", "tausch"} {
		ziel.abbruch = func(x string) error {
			if x == was {
				return errors.New("ClickHouse voll")
			}
			return nil
		}
		if err := rundeGanz(fs); err == nil || halteJe(ziel.aktuell[testTag], testTag) != ganz {
			t.Fatalf("%s scheitert: %v, Leser sehen %s", was, err, halteJe(ziel.aktuell[testTag], testTag))
		}
	}
	ziel.abbruch = nil
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 60, 0), 0) } // jetzt schließt er
	if err := rundeGanz(fs); err != nil {
		t.Fatal(err)
	}
	if g, x := halteJe(ziel.zeilen, testTag), halteJe(ziel.aktuell[testTag], testTag); g != ganz || x != ganz || len(ziel.doppelt)+len(ziel.weniger)+len(ziel.zuFrueh) > 0 || ziel.stand[testTag][1] != 1 {
		t.Fatalf("endgültig %s, Leser sehen %s, doppelt %v, weniger %v", g, x, ziel.doppelt, ziel.weniger)
	}
}

// Eine Fahrt mit Zeiten ab 90 Uhr verkehrt nicht und hält ihren Tag nicht offen (#102); eine lange Fahrt, die am
// Betriebstag beginnt, bleibt.
func TestFaktenUnmoeglicheSollzeiten(t *testing.T) {
	p := testPlan(t)
	p.FuegeFahrt(Fahrt{ID: "Bus 692", Linie: 0}, []int32{0, 4}, []uint32{1, 2}, []int32{uhr(90, 9), uhr(90, 55)}, []int32{uhr(90, 9), uhr(90, 55)})
	p.FuegeFahrt(Fahrt{ID: "Nachtbus", Linie: 0}, []int32{0, 4}, []uint32{1, 2}, []int32{uhr(23, 0), uhr(33, 30)}, []int32{uhr(23, 0), uhr(33, 30)})
	hashes := make([]uint64, len(p.Fahrten))
	for i := range hashes {
		hashes[i] = uint64(1000 + i)
	}
	for _, f := range []struct {
		grenze int32
		weg    int
		ende   int32
	}{{0, 0, uhr(90, 55)}, {uhr(48, 0), 1, uhr(33, 30)}, {uhr(100, 0), 0, uhr(90, 55)}} {
		p.Indexe(hashes)
		if n := p.begrenzeBeginn(f.grenze); n != f.weg || p.TagesEnde(testTag) != f.ende || len(p.Aktiv(testTag)) != len(p.Fahrten)-f.weg {
			t.Errorf("Grenze %d h: %d Fahrten fallen weg, Tag endet %d, %d aktiv; erwartet %d, %d", f.grenze/3600, n, p.TagesEnde(testTag), len(p.Aktiv(testTag)), f.weg, f.ende)
		}
	}
}

// Ein Tag ohne Fahrplan bleibt offen und meldet einen Fehler; die Tage daneben entstehen trotzdem. Mit null Zeilen
// abgeschlossen fiele er nie auf (Prüfung vom 24.12.2026, Befund 2).
func TestFaktenTagOhneFahrplan(t *testing.T) {
	a := testAuskunft(t)
	ziel := &faktenSpeicher{stand: map[Datum][2]int64{}}
	e := einstellungen.Vorgaben().Editor
	for i := range a.p.Kalender {
		a.p.Kalender[i].Von = max(a.p.Kalender[i].Von, testTag)
	}
	e.AbTag, e.BisTag, e.NachholenJeRunde = (testTag - 1).String(), testTag.String(), 31
	fs := NeuerFaktenschreiber(a, ziel, e, nil, nil)
	a.jetzt = func() time.Time { return time.Unix(zeit(a.p, 12, 0)+5*86400, 0) }
	if err := rundeGanz(fs); err == nil || !strings.Contains(err.Error(), "keinen Fahrplan") {
		t.Fatalf("Fehler erwartet, bekam %v", err)
	}
	if _, da := ziel.stand[testTag-1]; da || ziel.stand[testTag][1] != 1 || zeilenAm(ziel, testTag) == 0 {
		t.Fatalf("Stand %v", ziel.stand)
	}
}

// Kommt ein neuer Fahrplan, während ein Tag noch offen ist, entsteht der ganze Tag mit dem neuen: Keine Fahrt steht doppelt
// (andere Kennung, andere Ankunft), keine entfallene bleibt stehen, und der Tag schließt (Befund 7).
func TestFaktenNeuerFahrplanAmOffenenTag(t *testing.T) {
	a := testAuskunft(t)
	p := a.p
	ziel := &faktenSpeicher{stand: map[Datum][2]int64{}}
	e := einstellungen.Vorgaben().Editor
	e.AbTag, e.BisTag = testTag.String(), testTag.String()
	fs := NeuerFaktenschreiber(a, ziel, e, nil, nil)
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 11, 35), 0) } // Fahrten bis 8:35
	if err := rundeGanz(fs); err != nil {
		t.Fatal(err)
	}
	vorher := zeilenAm(ziel, testTag)
	if vorher == 0 || ziel.stand[testTag][1] == 1 {
		t.Fatalf("Tag offen mit Zeilen erwartet: %d, %v", vorher, ziel.stand)
	}
	p.Version = "neu"
	for i := range p.Fahrten {
		p.Fahrten[i].ID = "neu" + p.Fahrten[i].ID
	}
	_, letzter := p.Positionen(0) // F1, schon geschrieben, kommt im neuen Fahrplan 20 Minuten später an
	p.An[letzter-1] += 20 * 60
	p.Ab[letzter-1] += 20 * 60
	p.Indexe(p.fahrtHash)
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 12, 0)+2*86400, 0) }
	if err := rundeGanz(fs); err != nil {
		t.Fatal(err)
	}
	soll := 0
	for _, f := range p.Aktiv(testTag) {
		s, e := p.Positionen(f)
		soll += int(e - s)
	}
	if n := zeilenAm(ziel, testTag); n != soll || ziel.n[testTag] != uint64(n) || ziel.stand[testTag][1] != 1 || !strings.HasSuffix(ziel.mit[testTag], " neu") {
		t.Fatalf("%d Zeilen statt %d, Stand %v, %d Zeilen gemeldet, Fahrplan %q", n, soll, ziel.stand[testTag], ziel.n[testTag], ziel.mit[testTag])
	}
}

// Abgeschlossen ist ein Tag erst, wenn auch die verdichteten Tabellen stimmen; scheitert das Verdichten, holt die nächste
// Runde es nach, obwohl der Tag keine Fahrten mehr bekommt (Befund 16).
func TestFaktenAbschlussNachVerdichten(t *testing.T) {
	a := testAuskunft(t)
	e := einstellungen.Vorgaben().Editor
	e.AbTag, e.BisTag, e.Verdichten = testTag.String(), testTag.String(), true
	ziel := &verdichtungsSpeicher{faktenSpeicher: &faktenSpeicher{stand: map[Datum][2]int64{}}, scheitern: 1}
	a.jetzt = func() time.Time { return time.Unix(zeit(a.p, 12, 0)+2*86400, 0) }
	if err := rundeGanz(NeuerFaktenschreiber(a, ziel, e, nil, nil)); err == nil {
		t.Fatal("Fehler beim Verdichten erwartet")
	}
	if ziel.stand[testTag][1] == 1 {
		t.Fatalf("Tag trotz fehlender Verdichtung abgeschlossen: %v", ziel.stand)
	}
	// Neustart: ein neuer Schreiber kennt den abgebrochenen Tag nicht
	if err := rundeGanz(NeuerFaktenschreiber(a, ziel, e, nil, nil)); err != nil {
		t.Fatal(err)
	}
	if n := zeilenAm(ziel.faktenSpeicher, testTag); ziel.stand[testTag][1] != 1 || n != 15 || ziel.n[testTag] != uint64(n) {
		t.Fatalf("Stand %v, Zeilen %d, gemeldet %d", ziel.stand, n, ziel.n[testTag])
	}
}

// spaeteQuelle liefert beim Laden am Stück eine Meldung, die das Nachladen nie sieht (nachgetragen mit älterer Zeit).
type spaeteQuelle struct {
	testQuelle
	da bool
}

func (q *spaeteQuelle) LadeEchtzeit(_ context.Context, p *Fahrplan, z *Zeitleiste, _ Echtzeitplan) error {
	q.ladung.Add(1)
	if z.Datum == testTag && z.Stand("rt") == 0 {
		z.MerkeStand("rt", uint32(zeit(p, 8, 0)))
		if q.da {
			irisMeldung{"rt", 7, 50, 1, 9, false}.in(z, p, 0)
		}
	}
	return nil
}

// Was das Nachladen verpasst, steht nach auskunft.echtzeit_ganz_takt in Tafel und Karte, und endgültige Fakten rechnen nur mit
// dem Tag am Stück: Eine Fahrt bleibt vorläufig, bis er nach ihrem Ende und dem Puffer neu geladen ist.
func TestTagLaedtAmStueckNeu(t *testing.T) {
	p := testPlan(t)
	q := &spaeteQuelle{testQuelle: testQuelle{p: p}}
	es := testEinstellungen()
	es.EchtzeitGanzTakt = einstellungen.Dauer(20 * time.Minute) // anderer Wert als die Vorgabe
	a, err := NeueAuskunft(es, q, NeueGeo("http://127.0.0.1:1", "", "test", time.Second), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	e := einstellungen.Vorgaben().Editor
	e.AbTag, e.BisTag = testTag.String(), testTag.String()
	ziel := neuerOffenerSpeicher()
	fs := NeuerFaktenschreiber(a, ziel, e, nil, nil)
	for _, f := range []struct {
		h, m  int
		lage  string // F1
		fest  string // endgültige Fahrten, Puffer 3 h
		laden bool   // am Stück
	}{
		{11, 25, "+0 +0 +0 ausgefallen=false", "map[F5:2]", true},
		{11, 35, "+0 +0 +0 ausgefallen=false", "map[F5:2]", false}, // F1 endet 8:30, der Tag ist aber von 11:25
		{11, 45, "+0 +9 +9 ausgefallen=false", "map[F1:3 F2:2 F4:2 F5:2 F7:2]", true},
	} {
		a.jetzt = func() time.Time { return time.Unix(zeit(p, f.h, f.m), 0) }
		if err := a.Aktualisiere(ctx); err != nil {
			t.Fatal(err)
		}
		if err := rundeGanz(fs); err != nil {
			t.Fatal(err)
		}
		z, err := a.tag(ctx, p, testTag)
		if err != nil {
			t.Fatal(err)
		}
		if s, g := lageText(z, p, 0), halteJe(ziel.zeilen, testTag); s != f.lage || g != f.fest || (z.geladen == a.jetzt()) != f.laden {
			t.Fatalf("%d:%d: F1 %s, endgültig %s, geladen %s; erwartet %s, %s, am Stück %v", f.h, f.m, s, g, z.geladen.In(p.Zone).Format("15:04"), f.lage, f.fest, f.laden)
		}
		q.da = true // nachgetragen, nachdem der Tag das erste Mal geladen ist
	}
	sp := datenbank.Spalten["ankunft"]
	for _, x := range ziel.zeilen {
		if x[slices.Index(sp, "fahrt")] == "F1" && x[slices.Index(sp, "pos")] == uint16(1) && x[slices.Index(sp, "verspaetung_s")] != int32(540) {
			t.Fatalf("F1 in B: %v", x)
		}
	}
}

// planQuelle kennt mehrere Versionen des Fahrplans; neueste nennt die zuletzt abgerufene.
type planQuelle struct {
	testQuelle
	plaene  map[string]*Fahrplan
	neueste string
}

func (q *planQuelle) NeuesteVersion(context.Context, string) (string, error) { return q.neueste, nil }
func (q *planQuelle) LadeFahrplan(_ context.Context, _, version string, _ *time.Location) (*Fahrplan, error) {
	if p := q.plaene[version]; p != nil {
		return p, nil
	}
	return nil, fmt.Errorf("Version %q fehlt", version)
}

// Ein neuer Fahrplan, der erst morgen gilt (zweite Prüfung vom 24.12.2026, Rest von Befund 7): Heute bleibt der bisherige, und er
// schließt den Tag auch, wenn inzwischen der neue gilt. Vorher blieben die vorläufigen Zeilen für immer stehen.
func TestFaktenNeuerFahrplanAbMorgen(t *testing.T) {
	alt, neu := testPlan(t), testPlan(t)
	alt.Version, neu.Version = "alt", "neu"
	for i := range neu.Kalender {
		neu.Kalender[i].Von = testTag + 1
	}
	for i := range neu.Fahrten {
		neu.Fahrten[i].ID = "neu" + neu.Fahrten[i].ID
	}
	q := &planQuelle{testQuelle: testQuelle{p: alt}, plaene: map[string]*Fahrplan{"alt": alt, "neu": neu}, neueste: "alt"}
	es := testEinstellungen()
	es.FahrplanQuelle = alt.Quelle
	a, err := NeueAuskunft(es, q, NeueGeo("http://127.0.0.1:1", "", "test", time.Second), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	e := einstellungen.Vorgaben().Editor
	e.AbTag, e.BisTag = testTag.String(), testTag.String()
	ziel := neuerOffenerSpeicher()
	fs := NeuerFaktenschreiber(a, ziel, e, nil, nil)
	for _, f := range []struct {
		wann          string
		stunden       int // nach 8:40 am Testtag
		neueste, gilt string
		zu            bool
	}{
		{"mit dem alten", 3, "alt", "alt", false},
		{"der neue ist da, gilt aber erst morgen", 4, "neu", "alt", false},
		{"am nächsten Tag", 24, "neu", "neu", false},
		{"nach drei Tagen", 72, "neu", "neu", true},
		{"danach", 73, "neu", "neu", true},
	} {
		q.neueste = f.neueste
		jetzt := time.Unix(zeit(alt, 8, 40), 0).Add(time.Duration(f.stunden) * time.Hour)
		a.jetzt = func() time.Time { return jetzt }
		if err := a.Aktualisiere(ctx); err != nil {
			t.Fatal(f.wann, err)
		}
		if f.stunden != 4 { // so bleibt der Tag offen, bis der neue gilt
			if err := rundeGanz(fs); err != nil {
				t.Fatal(f.wann, err)
			}
		}
		if a.p.Version != f.gilt || (ziel.stand[testTag][1] == 1) != f.zu || ziel.mit[testTag] != alt.Quelle+" alt" {
			t.Fatalf("%s: Fahrplan %s, Stand %v mit %q", f.wann, a.p.Version, ziel.stand[testTag], ziel.mit[testTag])
		}
		if n := len(ziel.offen[testTag]); (n > 0) == f.zu {
			t.Fatalf("%s: %d vorläufige Zeilen", f.wann, n)
		}
	}
	if g := halteJe(ziel.zeilen, testTag); g != "map[F1:3 F2:2 F3:2 F4:2 F5:2 F6:2 F7:2]" {
		t.Fatalf("endgültig %s", g)
	}
}

// neuaufbau.sh hält den Faktenschreiber vor dem Tausch zwischen zwei Runden an (runde_vorbei, letzte_tage). Es erkennt das Ende einer
// Runde an der letzten Zeile im Log, und ein offener Tag hat seine endgültigen Zeilen erst, wenn sein Stand über null steht: Nach der
// ersten Runde ist das noch nicht so (Codex 81, 25.12.2026: drei Versuche, jedes Mal „leer“).
func TestNeuaufbauErkenntDieRunde(t *testing.T) {
	skript, err := os.ReadFile("../../deploy/zweit/neuaufbau.sh")
	if err != nil {
		t.Fatal(err)
	}
	muster := regexp.MustCompile(`grep -E '("msg":[^']+)'`).FindSubmatch(skript)
	if muster == nil {
		t.Fatal("runde_vorbei sucht nicht mehr nach dem Log des Faktenschreibers")
	}
	ctx, a := context.Background(), testAuskunft(t)
	var log bytes.Buffer
	a.log = slog.New(slog.NewJSONHandler(&log, nil))
	jetzt := time.Unix(zeit(a.p, 2, 0)+86400, 0) // nachts um zwei: gestern ist noch offen
	a.jetzt = func() time.Time { return jetzt }
	ziel := neuerOffenerSpeicher()
	e := einstellungen.Vorgaben().Editor
	e.AbTag, e.Verdichten, e.NachholenJeRunde = testTag.String(), false, 31
	fs := NeuerFaktenschreiber(a, ziel, e, nil, nil)
	clear(a.tage)
	for runde, soll := range []bool{false, true} {
		jetzt = jetzt.Add(5 * time.Minute)
		log.Reset()
		if err := fs.Runde(ctx); err != nil {
			t.Fatal(err)
		}
		letzte := ""
		for _, z := range strings.Split(log.String(), "\n") {
			if regexp.MustCompile(string(muster[1])).MatchString(z) {
				letzte = z
			}
		}
		if !strings.HasPrefix(letzte, `{"time":"`) || !strings.Contains(letzte, `"tag":"`+(testTag+1).String()+`"`) {
			t.Fatalf("Runde %d endet nicht mit einer Zeile zum laufenden Tag: %s", runde+1, letzte)
		}
		if s := ziel.stand[testTag]; (s[0] > 0) != soll || (zeilenAm(ziel.faktenSpeicher, testTag) > 0) != soll {
			t.Fatalf("nach Runde %d: Stand %v, %d endgültige Zeilen, erwartet welche: %v", runde+1, s, zeilenAm(ziel.faktenSpeicher, testTag), soll)
		}
		if err := a.ladeNach(ctx); err != nil {
			t.Fatal(err)
		}
	}
}
