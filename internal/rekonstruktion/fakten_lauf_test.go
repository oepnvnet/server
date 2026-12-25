package rekonstruktion

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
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
}

// rundeGanz lädt wie im Betrieb erst alle fälligen Tage am Stück und schreibt dann die Fakten.
func rundeGanz(fs *Faktenschreiber) error {
	for range len(fs.a.tage) {
		if _, err := fs.a.ladeFaellige(context.Background()); err != nil {
			return err
		}
	}
	return fs.Runde(context.Background())
}

func (f *faktenSpeicher) FaktenStand(_ context.Context, d Datum) (FaktenStand, error) {
	s := f.stand[d]
	return FaktenStand{Bis: s[0], Abgeschlossen: s[1] == 1, Fahrplan: f.mit[d], Zeilen: f.n[d]}, nil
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

func (f *faktenSpeicher) LoescheFakten(_ context.Context, d Datum) error {
	var rest [][]any
	for _, z := range f.zeilen {
		if !z[0].(time.Time).Equal(d.Zeit()) {
			rest = append(rest, z)
		}
	}
	f.zeilen = rest
	delete(f.stand, d)
	return nil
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

// Neu schreiben: vorgemerkter Tag wird in der nächsten Runde gelöscht und vollständig neu geschrieben, ohne Doppelte.
func TestFaktenNeuSchreiben(t *testing.T) {
	a := testAuskunft(t)
	p := a.p
	ziel := &faktenSpeicher{stand: map[Datum][2]int64{}}
	e := einstellungen.Vorgaben().Editor
	e.AbTag = testTag.String()
	e.SchreibStapel = 3
	fs := NeuerFaktenschreiber(a, ziel, e, nil, nil)
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 12, 0)+86400, 0) }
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

// Ohne Löschfähigkeit des Ziels lehnt der Faktenschreiber das Vormerken ab.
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

func TestFaktenNeuOhneLoescher(t *testing.T) {
	a := testAuskunft(t)
	e := einstellungen.Vorgaben().Editor
	fs := NeuerFaktenschreiber(a, struct{ Faktenziel }{&faktenSpeicher{stand: map[Datum][2]int64{}}}, e, nil, nil)
	if err := fs.SchreibeNeu(testTag); err == nil {
		t.Fatal("Fehler erwartet")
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
	// nächster Tag 12:00: der Testtag ist vorbei und wird abgeschlossen, keine Zeile doppelt
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 12, 0)+86400, 0) }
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
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 10, 0), 0) }
	if err := rundeGanz(fs); err != nil {
		t.Fatal(err)
	}
	if ziel.stand[testTag][1] != 1 {
		t.Fatalf("Testtag um 10:00 abgeschlossen erwartet: %v", ziel.stand)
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

// Der Schreiber gleicht beim ersten Lauf alle Tage ab und rechnet danach je Runde nur die Zeilen dieser Runde ein:
// die Runde ist der Wert von geschrieben in genau diesen Zeilen. Ohne neue Zeilen kein Aufruf, außer der Tag schließt.
func TestFaktenVerdichtungJeRunde(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.AbTag = testTag.String()
	e.Verdichten = true
	e.VerdichtenZusammenfassen = 3.5 // anderer Wert als die Vorgabe
	alt := testTag - 3

	a := testAuskunft(t)
	p := a.p
	ziel := &verdichtungsSpeicher{faktenSpeicher: &faktenSpeicher{stand: map[Datum][2]int64{}}, abweichend: []Datum{alt}}
	fs := NeuerFaktenschreiber(a, ziel, e, nil, nil)
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 11, 40), 0) } // Puffer 3 h: Fahrten bis 8:40, der Tag endet 8:55
	if err := rundeGanz(fs); err != nil {
		t.Fatal(err)
	}
	if len(ziel.zeilen) == 0 {
		t.Fatal("erste Runde schreibt keine Zeilen")
	}
	geschrieben := ziel.zeilen[0][25].(time.Time).UTC().Format(time.DateTime)
	for _, z := range ziel.zeilen {
		if z[25].(time.Time).UTC().Format(time.DateTime) != geschrieben {
			t.Fatalf("Zeilen einer Runde mit verschiedenem geschrieben: %v, %v", z[25], geschrieben)
		}
	}
	// die erste Runde mit Zeilen nach dem Start prüft genau (doppelte Zeilen einer abgebrochenen Runde vor dem Start)
	erwartet := []string{alt.String() + " prüfen false", testTag.String() + " " + geschrieben + " genau false"}
	if fmt.Sprint(ziel.aufrufe) != fmt.Sprint(erwartet) || ziel.faktor != 3.5 {
		t.Fatalf("Aufrufe %v (Faktor %v), erwartet %v (3.5)", ziel.aufrufe, ziel.faktor, erwartet)
	}
	// gleiche Zeit: nichts Neues, kein Aufruf, kein zweiter Abgleich
	ziel.aufrufe = nil
	if err := rundeGanz(fs); err != nil {
		t.Fatal(err)
	}
	if len(ziel.aufrufe) != 0 || ziel.abgleiche != 1 {
		t.Fatalf("Runde ohne neue Zeilen: Aufrufe %v, Abgleiche %d", ziel.aufrufe, ziel.abgleiche)
	}
	// nächster Tag: der Testtag schließt mit seinen letzten Fahrten
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 12, 0)+86400, 0) }
	if err := rundeGanz(fs); err != nil {
		t.Fatal(err)
	}
	if len(ziel.aufrufe) == 0 || !strings.HasPrefix(ziel.aufrufe[0], testTag.String()+" ") || !strings.HasSuffix(ziel.aufrufe[0], " true") ||
		strings.Contains(ziel.aufrufe[0], "genau") {
		t.Fatalf("Abschluss des Testtags (ohne genau, die Runde davor lief durch): %v", ziel.aufrufe)
	}
}

// Bricht die Verdichtung einer Runde ab, prüft die nächste Runde den Tag zuerst, auch wenn er inzwischen nichts
// Neues mehr bekommt (sonst fehlten die Zeilen der abgebrochenen Runde bis zum nächsten Start).
func TestFaktenVerdichtungNachAbbruch(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.AbTag = testTag.String()
	e.Verdichten = true
	a := testAuskunft(t)
	a.e.EchtzeitGanzTakt = 0
	p := a.p
	ziel := &verdichtungsSpeicher{faktenSpeicher: &faktenSpeicher{stand: map[Datum][2]int64{}}, scheitern: 1}
	fs := NeuerFaktenschreiber(a, ziel, e, nil, nil)
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 11, 40), 0) } // Puffer 3 h: Fahrten bis 8:40, der Tag endet 8:55
	if err := rundeGanz(fs); err == nil {
		t.Fatal("Fehler der Verdichtung erwartet")
	}
	if err := rundeGanz(fs); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(ziel.aufrufe) != fmt.Sprint([]string{testTag.String() + " prüfen false"}) {
		t.Fatalf("nach dem Abbruch erwartet eine Prüfung des Testtags, gelesen %v", ziel.aufrufe)
	}
	// die nächste Runde mit Zeilen prüft genau
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 11, 52), 0) }
	ziel.aufrufe = nil
	if err := rundeGanz(fs); err != nil {
		t.Fatal(err)
	}
	if len(ziel.aufrufe) != 1 || !strings.Contains(ziel.aufrufe[0], " genau ") {
		t.Fatalf("nach dem Abbruch erwartet genaue Prüfung der nächsten Runde mit Zeilen: %v", ziel.aufrufe)
	}
}

// offenerSpeicher nimmt neben den endgültigen auch die vorläufigen Zeilen auf und merkt sich, ob je eine Fahrt in
// beiden stand.
type offenerSpeicher struct {
	*faktenSpeicher
	offen, bau  map[Datum][][]any
	doppelt     []string
	tauschFehl  bool
	schreibFehl bool
}

func (o *offenerSpeicher) BeginneOffene(_ context.Context, d Datum) error {
	o.bau[d] = nil
	return nil
}

func (o *offenerSpeicher) SchreibeOffene(_ context.Context, d Datum, z [][]any) error {
	o.bau[d] = append(o.bau[d], z...)
	return nil
}

func (o *offenerSpeicher) TauscheOffene(_ context.Context, d Datum, _ bool) error {
	if o.tauschFehl {
		return errors.New("ClickHouse voll")
	}
	o.offen[d] = o.bau[d]
	return nil
}

func (o *offenerSpeicher) LeereOffene(_ context.Context, d Datum) error {
	delete(o.offen, d)
	return nil
}

func (o *offenerSpeicher) ErsetzeFakten(ctx context.Context, d Datum, _ bool) error {
	if o.tauschFehl {
		return errors.New("ClickHouse voll")
	}
	o.offen[d] = o.bau[d]
	return o.LoescheFakten(ctx, d)
}

func (o *offenerSpeicher) SchreibeFakten(ctx context.Context, z [][]any) error {
	if o.schreibFehl {
		return errors.New("ClickHouse voll")
	}
	for _, neu := range z {
		for _, alt := range o.offen[DatumAus(neu[0].(time.Time))] {
			if neu[1] == alt[1] {
				o.doppelt = append(o.doppelt, fmt.Sprint(neu[1]))
			}
		}
	}
	return o.faktenSpeicher.SchreibeFakten(ctx, z)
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
	ziel := &offenerSpeicher{faktenSpeicher: &faktenSpeicher{stand: map[Datum][2]int64{}}, offen: map[Datum][][]any{}, bau: map[Datum][][]any{}}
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
		{"vorbei", zeit(p, 12, 0) + 86400, "map[F1:3 F2:2 F3:2 F4:2 F5:2 F6:2 F7:2]", "map[]"},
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

// Lassen sich die vorläufigen Zeilen nicht ersetzen, bleiben die alten, und die Fahrten werden erst danach endgültig: Sonst zählten
// sie doppelt oder gar nicht. Scheitern die endgültigen, stehen ihre Fahrten wieder vorläufig da.
func TestFaktenVorlaeufigScheitert(t *testing.T) {
	a := testAuskunft(t)
	p := a.p
	ziel := &offenerSpeicher{faktenSpeicher: &faktenSpeicher{stand: map[Datum][2]int64{}}, offen: map[Datum][][]any{}, bau: map[Datum][][]any{}}
	e := einstellungen.Vorgaben().Editor
	e.AbTag = testTag.String()
	fs := NeuerFaktenschreiber(a, ziel, e, nil, nil)
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 8, 12), 0) }
	if err := rundeGanz(fs); err != nil || len(ziel.offen[testTag]) == 0 {
		t.Fatalf("erste Runde: %v, vorläufig %v", err, ziel.offen)
	}
	ziel.tauschFehl = true
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 11, 40), 0) }
	vorher := halteJe(ziel.offen[testTag], testTag)
	if err := rundeGanz(fs); err == nil || len(ziel.zeilen) > 0 || halteJe(ziel.offen[testTag], testTag) != vorher {
		t.Fatalf("Tausch scheitert: %v, endgültig %d Zeilen, vorläufig %v", err, len(ziel.zeilen), ziel.offen)
	}
	ziel.tauschFehl, ziel.schreibFehl = false, true
	if err := rundeGanz(fs); err == nil || len(ziel.zeilen) > 0 || halteJe(ziel.offen[testTag], testTag) != "map[F1:3 F2:2 F3:2 F4:2 F5:2 F6:2 F7:2]" {
		t.Fatalf("Schreiben scheitert: %v, endgültig %d Zeilen, vorläufig %s", err, len(ziel.zeilen), halteJe(ziel.offen[testTag], testTag))
	}
	ziel.schreibFehl = false
	if err := rundeGanz(fs); err != nil {
		t.Fatal(err)
	}
	if g, o := halteJe(ziel.zeilen, testTag), halteJe(ziel.offen[testTag], testTag); g != "map[F1:3 F2:2 F4:2 F5:2]" || o != "map[F3:2 F6:2 F7:2]" || len(ziel.doppelt) != 0 {
		t.Fatalf("endgültig %s, vorläufig %s, doppelt %v", g, o, ziel.doppelt)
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
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 12, 0)+86400, 0) }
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
	a.jetzt = func() time.Time { return time.Unix(zeit(a.p, 12, 0)+86400, 0) }
	if err := rundeGanz(NeuerFaktenschreiber(a, ziel, e, nil, nil)); err == nil {
		t.Fatal("Fehler beim Verdichten erwartet")
	}
	n := zeilenAm(ziel.faktenSpeicher, testTag)
	if ziel.stand[testTag][1] == 1 || n == 0 {
		t.Fatalf("Tag trotz fehlender Verdichtung abgeschlossen: %v", ziel.stand)
	}
	// Neustart: ein neuer Schreiber kennt den abgebrochenen Tag nicht
	if err := rundeGanz(NeuerFaktenschreiber(a, ziel, e, nil, nil)); err != nil {
		t.Fatal(err)
	}
	if ziel.stand[testTag][1] != 1 || zeilenAm(ziel.faktenSpeicher, testTag) != n || ziel.n[testTag] != uint64(n) {
		t.Fatalf("Stand %v, Zeilen %d (vorher %d), gemeldet %d", ziel.stand, zeilenAm(ziel.faktenSpeicher, testTag), n, ziel.n[testTag])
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
	ziel := &offenerSpeicher{faktenSpeicher: &faktenSpeicher{stand: map[Datum][2]int64{}}, offen: map[Datum][][]any{}, bau: map[Datum][][]any{}}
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
	ziel := &offenerSpeicher{faktenSpeicher: &faktenSpeicher{stand: map[Datum][2]int64{}}, offen: map[Datum][][]any{}, bau: map[Datum][][]any{}}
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
