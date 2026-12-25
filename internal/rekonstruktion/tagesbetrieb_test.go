package rekonstruktion

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

var stoerungsFaelle = flag.Int("stoerungen", 30, "so viele zufällige Betriebe mit Störungen prüft TestEigenschaftenStoerungen")

// betriebsMeldung ist eine Verspätung an einem Halt: abgerufen um t, in der Datenbank ab um.
type betriebsMeldung struct {
	um, t int64
	tag   Datum
	f     int32
	pos   int32
	d     int32
}

// betriebsQuelle hält Fahrpläne und Meldungen im Speicher und scheitert auf Wunsch. Wie ClickHouse liefert sie beim Nachladen
// nur, was höchstens so alt ist wie das schon Geladene.
type betriebsQuelle struct {
	mu        sync.Mutex
	jetzt     func() time.Time
	plaene    map[string]*Fahrplan
	versionen []string // die neueste zuletzt
	meldungen []betriebsMeldung
	stoere    func(was string, d Datum) error // was: „laden“ (am Stück oder zum ersten Mal), „nachladen“, „fahrplan“
	haengt    func(d Datum) bool              // das Nachladen des Tages endet erst mit seinem Kontext
}

func (q *betriebsQuelle) fehler(was string, d Datum) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.stoere == nil {
		return nil
	}
	return q.stoere(was, d)
}

func (q *betriebsQuelle) NeuesteVersion(context.Context, string) (string, error) {
	return q.versionen[len(q.versionen)-1], nil
}

func (q *betriebsQuelle) Meldungen(context.Context, []string, []string, []string, time.Time, time.Time) ([]Meldung, error) {
	return nil, nil
}

func (q *betriebsQuelle) VersionVor(_ context.Context, _, v string) (string, error) {
	if i := slices.Index(q.versionen, v); i > 0 {
		return q.versionen[i-1], nil
	}
	return "", nil
}

func (q *betriebsQuelle) LadeFahrplan(_ context.Context, _, v string, _ *time.Location) (*Fahrplan, error) {
	if err := q.fehler("fahrplan", 0); err != nil {
		return nil, err
	}
	if p := q.plaene[v]; p != nil {
		return p, nil
	}
	return nil, fmt.Errorf("Version %q fehlt", v)
}

func (q *betriebsQuelle) LadeEchtzeit(ctx context.Context, p *Fahrplan, z *Zeitleiste, _ Echtzeitplan) error {
	ab, was := int64(z.Stand("rt")), "nachladen"
	if ab == 0 {
		was = "laden"
	}
	if q.haengt != nil && was == "nachladen" && q.haengt(z.Datum) {
		<-ctx.Done()
		return ctx.Err()
	}
	basis, jetzt := z.Datum.Basis(p.Zone), q.jetzt().Unix()
	err := q.fehler(was, z.Datum)
	for i, m := range q.meldungen {
		if err != nil && i%2 == 0 { // ein Teil kam noch an
			continue
		}
		if m.tag == z.Datum && m.um <= jetzt && m.t >= ab {
			s, _ := p.Positionen(m.f)
			z.FuegePositionen(p, "rt", m.f, []int32{m.pos}, []uint32{uint32(m.t)}, []int64{basis + int64(p.An[s+m.pos]+m.d)}, []int64{basis + int64(p.Ab[s+m.pos]+m.d)}, []uint8{0}, []uint8{0})
		}
	}
	if err == nil {
		z.MerkeStand("rt", uint32(basis))
	}
	return err
}

// betriebsZiel ist die Faktentabelle, deren Schreiben auf Wunsch scheitert.
type betriebsZiel struct {
	*offenerSpeicher
	stoere func(was string, d Datum) error
}

func (b *betriebsZiel) fehler(was string, d Datum) error {
	if b.stoere == nil {
		return nil
	}
	return b.stoere(was, d)
}

func (b *betriebsZiel) FaktenStand(ctx context.Context, d Datum) (FaktenStand, error) {
	if err := b.fehler("stand", d); err != nil {
		return FaktenStand{}, err
	}
	return b.offenerSpeicher.FaktenStand(ctx, d)
}

func (b *betriebsZiel) SchreibeFakten(ctx context.Context, z [][]any) error {
	if err := b.fehler("schreiben", DatumAus(z[0][0].(time.Time))); err != nil {
		return err
	}
	return b.offenerSpeicher.SchreibeFakten(ctx, z)
}

func (b *betriebsZiel) TauscheOffene(ctx context.Context, d Datum, v bool) error {
	if err := b.fehler("offene", d); err != nil {
		return err
	}
	return b.offenerSpeicher.TauscheOffene(ctx, d, v)
}

type betrieb struct {
	t     *testing.T
	a     *Auskunft
	q     *betriebsQuelle
	fs    *Faktenschreiber
	ziel  *betriebsZiel
	jetzt time.Time
}

// neuerBetrieb startet eine Auskunft mit Faktenschreiber zur Uhrzeit h am Tag d; die Fakten beginnen am Tag ab.
func neuerBetrieb(t *testing.T, q *betriebsQuelle, d Datum, h int, ab Datum, aendere func(*einstellungen.Auskunft)) *betrieb {
	t.Helper()
	b := &betrieb{t: t, q: q}
	p := q.plaene[q.versionen[0]]
	b.jetzt = time.Unix(d.Basis(p.Zone)+int64(uhr(h, 0)), 0)
	q.jetzt = func() time.Time { return b.jetzt }
	es := testEinstellungen()
	es.FahrplanQuelle, es.SpeicherZurueckgeben = p.Quelle, false
	if aendere != nil {
		aendere(&es)
	}
	a, err := NeueAuskunft(es, q, NeueGeo("http://127.0.0.1:1", "", "test", time.Second), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	a.jetzt = q.jetzt
	b.a = a
	e := einstellungen.Vorgaben().Editor
	e.AbTag, e.Verdichten, e.NachholenJeRunde = ab.String(), false, 3
	b.ziel = &betriebsZiel{offenerSpeicher: &offenerSpeicher{faktenSpeicher: &faktenSpeicher{stand: map[Datum][2]int64{}}, offen: map[Datum][][]any{}, bau: map[Datum][][]any{}}}
	b.fs = NeuerFaktenschreiber(a, b.ziel, e, nil, nil)
	return b
}

// schritt ist ein Durchlauf aller Schleifen von Lauf und des Faktenschreibers nach dem Vorrücken der Uhr um d.
func (b *betrieb) schritt(d time.Duration) {
	ctx := context.Background()
	b.jetzt = b.jetzt.Add(d)
	b.a.Aktualisiere(ctx)
	b.a.vorladen(ctx)
	b.a.ladeFaellige(ctx)
	b.fs.Runde(ctx)
}

func (b *betrieb) lage(p *Fahrplan, d Datum, f int32) string {
	z, err := b.a.tag(context.Background(), p, d)
	if err != nil {
		return err.Error()
	}
	var l Lage
	z.Lage(p, f, d.Basis(p.Zone), Ist, &l)
	_, e := p.Positionen(f)
	return fmt.Sprintf("%+d", (l.An[len(l.An)-1]-d.Basis(p.Zone)-int64(p.An[e-1]))/60)
}

// betriebsPlan ist der Testfahrplan, dazu eine Fahrt über Nacht und ein Fernbus von 20 bis 46 Uhr.
func betriebsPlan(t *testing.T, version string) *Fahrplan {
	p := testPlan(t)
	p.Version = version
	p.FuegeFahrt(Fahrt{ID: "N1", Linie: 5, Ziel: "Dorf"}, []int32{0, 1, 4}, []uint32{1, 2, 3}, []int32{uhr(23, 0), uhr(24, 30), uhr(26, 0)}, []int32{uhr(23, 0), uhr(24, 30), uhr(26, 0)})
	p.FuegeFahrt(Fahrt{ID: "FB", Linie: 3, Ziel: "Dorf"}, []int32{0, 1, 4}, []uint32{1, 2, 3}, []int32{uhr(20, 0), uhr(33, 0), uhr(46, 0)}, []int32{uhr(20, 0), uhr(33, 0), uhr(46, 0)})
	hashes := make([]uint64, len(p.Fahrten))
	for i := range hashes {
		hashes[i] = uint64(1000 + i)
	}
	p.Indexe(hashes)
	return p
}

func einfacheQuelle(t *testing.T) (*Fahrplan, *betriebsQuelle) {
	p := betriebsPlan(t, "v")
	return p, &betriebsQuelle{plaene: map[string]*Fahrplan{"v": p}, versionen: []string{"v"}}
}

func melde(p *Fahrplan, d Datum, f, pos, um, t, verspaetung int32) betriebsMeldung {
	b := d.Basis(p.Zone)
	return betriebsMeldung{b + int64(um), b + int64(t), d, f, pos, verspaetung * 60}
}

var errStoerung = errors.New("ClickHouse antwortet nicht")

// Ein Tag, dessen Laden am Stück scheitert, hält die anderen nicht auf (vierte Prüfung vom 25.12.2026, Befunde 37 und 38): Sie
// laden nach, laden am Stück und bekommen Fakten. Er selbst lädt weiter jede Minute nach und schließt nach der Frist.
func TestTagScheitertFuerSich(t *testing.T) {
	p, q := einfacheQuelle(t)
	kaputt := testTag
	b := neuerBetrieb(t, q, testTag, 7, testTag, func(e *einstellungen.Auskunft) { e.EchtzeitAbschlussFrist = einstellungen.Dauer(2 * time.Hour) })
	b.schritt(0)
	versuche := 0
	q.stoere = func(was string, d Datum) error {
		if was == "laden" && d == kaputt {
			versuche++
			return errStoerung
		}
		return nil
	}
	// am Tag darauf eine Verspätung für beide Tage; die von heute kommt 40 Minuten nach ihrer Abrufzeit
	q.meldungen = []betriebsMeldung{melde(p, testTag, 8, 2, uhr(40, 0), uhr(40, 0), 7), melde(p, testTag+1, 0, 1, uhr(8, 10), uhr(7, 30), 9),
		melde(p, testTag+1, 1, 1, uhr(8, 0), uhr(8, 0), 1)}
	basis := testTag.Basis(p.Zone)
	for b.jetzt.Unix() < basis+int64(uhr(37, 0)) {
		b.schritt(10 * time.Minute)
	}
	heute := b.a.tage[testTag+1]
	if alt := b.jetzt.Sub(heute.geladen); alt > 40*time.Minute || len(b.a.Veraltet()) > 0 {
		t.Fatalf("Heute lud vor %s am Stück, veraltet %v", alt, b.a.Veraltet())
	}
	if s, g := b.lage(p, testTag+1, 0), halteJe(b.ziel.zeilen, testTag+1); s != "+9" || g != "map[F1:3 F2:2 F3:2 F4:2 F5:2 F6:2 F7:2]" {
		t.Fatalf("Heute um 13 Uhr: F1 %s, Fakten %s", s, g)
	}
	if n := versuche; n < 5 || n > 66 { // 30 Stunden, Abstand höchstens 30 Minuten
		t.Fatalf("%d Versuche", n)
	}
	for b.jetzt.Unix() < basis+int64(uhr(50, 40)) {
		b.schritt(10 * time.Minute)
	}
	if b.ziel.stand[testTag][1] == 1 || b.lage(p, testTag, 8) != "+7" {
		t.Fatalf("Der kaputte Tag vor Ablauf der Frist: Stand %v, Fernbus %s", b.ziel.stand[testTag], b.lage(p, testTag, 8))
	}
	for b.jetzt.Unix() < basis+int64(uhr(52, 0)) { // Ende 46 Uhr, Puffer 3 h, Frist 2 h
		b.schritt(10 * time.Minute)
	}
	if b.ziel.stand[testTag][1] != 1 || halteJe(b.ziel.zeilen, testTag) != "map[F1:3 F2:2 F3:2 F4:2 F5:2 F6:2 F7:2 FB:3 N1:3]" {
		t.Fatalf("Der kaputte Tag nach der Frist: Stand %v, %s", b.ziel.stand[testTag], halteJe(b.ziel.zeilen, testTag))
	}
}

// Hängt das Nachladen eines Tages, laden die anderen weiter, und /health und /bereit nennen ihn (Befund 37).
func TestNachladenHaengt(t *testing.T) {
	p, q := einfacheQuelle(t)
	b := neuerBetrieb(t, q, testTag+1, 1, testTag, func(e *einstellungen.Auskunft) { e.Nachladen = einstellungen.Dauer(20 * time.Millisecond) })
	b.schritt(0)
	if _, err := b.a.tag(context.Background(), p, testTag); err != nil {
		t.Fatal(err)
	}
	q.meldungen = []betriebsMeldung{melde(p, testTag, 8, 2, uhr(25, 0), uhr(25, 0), 1), melde(p, testTag+1, 0, 1, uhr(1, 0), uhr(1, 0), 1)}
	b.schritt(time.Minute)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	q.haengt = func(d Datum) bool { return d == testTag }
	q.meldungen = append(q.meldungen, melde(p, testTag+1, 0, 1, uhr(1, 2), uhr(1, 2), 4))
	for range 8 {
		b.jetzt = b.jetzt.Add(time.Minute)
		b.a.ladeNach(ctx)
	}
	if s := b.lage(p, testTag+1, 0); s != "+4" {
		t.Fatalf("Heute: %s", s)
	}
	alt := b.a.Veraltet()
	if len(alt) != 1 || !strings.HasPrefix(alt[0], "Echtzeit "+testTag.String()+", zuletzt nachgeladen 07.10.2026 01:01") || b.a.rueckstand() != 8*time.Minute {
		t.Fatalf("veraltet: %v, %s", alt, b.a.rueckstand())
	}
	srv := httptest.NewServer(b.a.Handler())
	defer srv.Close()
	for _, pfad := range []string{"/health", "/bereit"} {
		r, err := http.Get(srv.URL + pfad)
		if err != nil {
			t.Fatal(err)
		}
		var x struct{ Veraltet []string }
		if err := json.NewDecoder(r.Body).Decode(&x); err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusOK || !slices.Equal(x.Veraltet, alt) {
			t.Errorf("%s: %d %v", pfad, r.StatusCode, x.Veraltet)
		}
	}
}

// Fehlt der Fahrplan eines alten offenen Tages, schreibt der Faktenschreiber die übrigen trotzdem (Befund 39). Scheitert dessen
// Schreiben, behält er den geliehenen Fahrplan nicht (Befund 40).
func TestFaktenAlterTagOhneFahrplan(t *testing.T) {
	alt, neu := betriebsPlan(t, "alt"), betriebsPlan(t, "neu")
	neu.Kalender[0].Von = testTag + 4
	q := &betriebsQuelle{plaene: map[string]*Fahrplan{"neu": neu}, versionen: []string{"neu"}}
	b := neuerBetrieb(t, q, testTag+4, 12, testTag, nil)
	bis := testTag.Basis(alt.Zone) + int64(uhr(12, 0))
	b.ziel.SetzeFaktenStand(context.Background(), testTag, alt.Quelle+" alt", bis, false, 0)
	for d := testTag + 1; d < testTag+4; d++ {
		b.ziel.SetzeFaktenStand(context.Background(), d, alt.Quelle+" alt", bis, true, 0)
	}
	geladen := 0
	q.stoere = func(was string, _ Datum) error {
		if was == "fahrplan" {
			geladen++
		}
		return nil
	}
	b.schritt(0)
	if g := halteJe(b.ziel.zeilen, testTag+4); g != "map[F1:3 F2:2 F3:2 F4:2 F5:2 F6:2 F7:2]" || geladen != 2 {
		t.Fatalf("Heute: %s, %d-mal ein Fahrplan geladen", g, geladen)
	}
	for range 12 {
		b.schritt(5 * time.Minute)
	}
	if geladen > 7 { // eine Stunde in wachsenden Abständen: nach 0, 5, 10, 20 und 40 Minuten
		t.Fatalf("%d-mal nach dem fehlenden Fahrplan gefragt", geladen)
	}
	// Jetzt ist er da, aber der Tag lässt sich erst nicht schreiben
	q.plaene["alt"] = alt
	b.ziel.stoere = func(was string, d Datum) error {
		if was == "schreiben" && d == testTag {
			return errStoerung
		}
		return nil
	}
	b.schritt(time.Hour)
	b.ziel.stoere = nil
	if b.ziel.stand[testTag][1] == 1 {
		t.Fatal("Der alte Tag schloss trotz Fehler")
	}
	b.schritt(time.Hour)
	if b.ziel.stand[testTag][1] != 1 || b.ziel.mit[testTag] != alt.Quelle+" alt" {
		t.Fatalf("Der alte Tag schließt nicht: %v", b.ziel.stand[testTag])
	}
}

// Ein leerer Vortag belegt keinen Platz: Heute lädt trotzdem jede halbe Stunde am Stück (Befund 46). Und eine Meldung zu einer
// Fahrt über 24 Uhr des Folgetags hinaus, die nach Mitternacht kommt, steht in Tafel und Fakten (Befund 45).
func TestLeererVortagUndLangerTag(t *testing.T) {
	p, q := einfacheQuelle(t)
	p.Kalender[0].Von = testTag
	b := neuerBetrieb(t, q, testTag, 7, testTag, nil)
	b.schritt(0)
	if z, err := b.a.tag(context.Background(), p, testTag-1); err != nil || !z.Abgeschlossen() {
		t.Fatal("leerer Vortag soll abgeschlossen sein", err)
	}
	q.meldungen = []betriebsMeldung{melde(p, testTag, 1, 1, uhr(7, 30), uhr(7, 30), 1), melde(p, testTag, 0, 1, uhr(7, 40), uhr(7, 0), 6),
		melde(p, testTag, 8, 2, uhr(45, 0), uhr(45, 0), 20), melde(p, testTag, 8, 2, uhr(48, 30), uhr(47, 0), 9)}
	for b.jetzt.Unix() < testTag.Basis(p.Zone)+int64(uhr(8, 30)) {
		b.schritt(10 * time.Minute)
	}
	if s := b.lage(p, testTag, 0); s != "+6" {
		t.Fatalf("F1 um 8:30: %s", s)
	}
	for b.jetzt.Unix() < testTag.Basis(p.Zone)+int64(uhr(50, 0)) {
		b.schritt(10 * time.Minute)
		if b.jetzt.Unix() < testTag.Basis(p.Zone)+int64(uhr(49, 0)) && b.a.TagAbgeschlossen(testTag.String()) {
			t.Fatal("Der Tag gilt als abgeschlossen, während der Fernbus fährt")
		}
	}
	if s := b.lage(p, testTag, 8); s != "+9" || !b.a.tage[testTag].Abgeschlossen() || b.ziel.stand[testTag][1] != 1 {
		t.Fatalf("Fernbus %s, Stand %v", s, b.ziel.stand[testTag])
	}
	if s := faktenText(b.ziel.faktenSpeicher)[testTag.String()+" FB 2"]; !strings.Contains(s, " 540 ") {
		t.Fatalf("Fakten des Fernbusses: %q", s)
	}
}

// Nach einem Neustart gilt der Fahrplan, der heute gilt, auch wenn der neueste erst morgen beginnt (Befund 47).
func TestNeustartVorNeuemFahrplan(t *testing.T) {
	alt, neu := betriebsPlan(t, "alt"), betriebsPlan(t, "neu")
	neu.Kalender[0].Von = testTag + 1
	q := &betriebsQuelle{plaene: map[string]*Fahrplan{"alt": alt, "neu": neu}, versionen: []string{"alt", "kaputt", "neu"}}
	b := neuerBetrieb(t, q, testTag, 12, testTag, nil)
	for _, f := range []struct {
		stunden int
		gilt    string
	}{{0, "alt"}, {6, "alt"}, {8, "neu"}} {
		if b.schritt(time.Duration(f.stunden) * time.Hour); b.a.p.Version != f.gilt {
			t.Fatalf("%s: es gilt %s, erwartet %s", b.jetzt.In(alt.Zone).Format("02.01. 15:04"), b.a.p.Version, f.gilt)
		}
	}
}

// Fällt ClickHouse für Stunden ganz aus, stimmen Tafel und Fakten beim ersten Durchlauf danach wieder: Der Abstand wächst nur für
// einen Tag, an dem es selbst liegt.
func TestNachAusfallGleichWiederDa(t *testing.T) {
	p, q := einfacheQuelle(t)
	b := neuerBetrieb(t, q, testTag, 6, testTag, nil)
	b.schritt(0)
	weg := func(string, Datum) error { return errStoerung }
	q.stoere, b.ziel.stoere = weg, weg
	for range 40 {
		b.schritt(10 * time.Minute)
	}
	q.meldungen = []betriebsMeldung{melde(p, testTag, 1, 1, uhr(12, 35), uhr(12, 35), 5), melde(p, testTag, 7, 0, uhr(12, 40), uhr(12, 40), 5)}
	if len(b.a.Veraltet()) == 0 {
		t.Fatal("Der Stillstand fehlt in veraltet")
	}
	q.stoere, b.ziel.stoere = nil, nil
	b.schritt(5 * time.Minute)
	if s := b.lage(p, testTag, 1); s != "+5" || len(b.a.Veraltet()) > 0 || len(b.ziel.offen[testTag]) == 0 {
		t.Fatalf("fünf Minuten danach: F2 %s, veraltet %v, %d vorläufige Zeilen", s, b.a.Veraltet(), len(b.ziel.offen[testTag]))
	}
}

// Ein neuer Fahrplan, der sich nicht laden lässt, hält die Echtzeit nicht auf.
func TestFahrplanScheitert(t *testing.T) {
	p, q := einfacheQuelle(t)
	b := neuerBetrieb(t, q, testTag, 7, testTag, nil)
	b.schritt(0)
	q.versionen = append(q.versionen, "kaputt")
	q.meldungen = []betriebsMeldung{melde(p, testTag, 0, 1, uhr(7, 5), uhr(7, 5), 3)}
	if err := b.a.Aktualisiere(context.Background()); err == nil {
		t.Fatal("Fehler erwartet")
	}
	b.schritt(10 * time.Minute)
	if s := b.lage(p, testTag, 0); s != "+3" || !strings.Contains(b.a.Zustand().Fehler, "kaputt") || len(b.a.Veraltet()) > 0 {
		t.Fatalf("F1 %s, %+v", s, b.a.Zustand())
	}
}

// Betrieb über mehrere Tage mit Störungen: Laden, Nachladen und Schreiben scheitern zufällig, für einen Tag oder für alle, auch
// mit halb geladenem Ergebnis. Tage ohne Störung fallen dabei nicht zurück, und danach steht jeder Tag so in den Fakten, wie ihn
// ein frischer Dienst am Ende am Stück schreibt.
func TestEigenschaftenStoerungen(t *testing.T) {
	von, bis := uint64(1), uint64(*stoerungsFaelle)
	if *eigenschaftenSaat > 0 {
		von, bis = *eigenschaftenSaat, *eigenschaftenSaat
	}
	for saat := von; saat <= bis; saat++ {
		t.Run(fmt.Sprint("Saat ", saat), func(t *testing.T) {
			t.Parallel()
			pruefeStoerungen(t, rand.New(rand.NewPCG(saat, 9)))
		})
	}
}

func pruefeStoerungen(t *testing.T, r *rand.Rand) {
	const tage = 4
	p, q := einfacheQuelle(t)
	p.Kalender[0].Bis = testTag + tage - 1
	if r.IntN(3) == 0 {
		p.Kalender[0].Von = testTag // der Vortag ist leer
	}
	for d := testTag; d < testTag+tage; d++ {
		for f := range int32(len(p.Fahrten)) {
			s, e := p.Positionen(f)
			for range r.IntN(5) {
				pos := r.Int32N(e - s)
				t := p.An[e-1] - r.Int32N(6*3600) + 1800
				um := t
				if r.IntN(3) == 0 { // kommt später in die Datenbank, spätestens vor Ablauf des Puffers
					um = min(t+r.Int32N(3*3600), p.An[e-1]+2*3600)
				}
				q.meldungen = append(q.meldungen, melde(p, d, f, pos, um, t, r.Int32N(30)-3))
			}
		}
	}
	slices.SortStableFunc(q.meldungen, func(x, y betriebsMeldung) int { return cmp.Compare(x.um, y.um) })

	// Störungen: Zeitraum, Tag (0: alle) und was scheitert. Höchstens fünf Stunden, damit kein Tag nach der Frist schließt.
	type stoerung struct {
		von, bis int64
		tag      Datum
		was      string
	}
	var liste []stoerung
	basis := testTag.Basis(p.Zone)
	for range 1 + r.IntN(6) {
		x := stoerung{was: []string{"laden", "laden", "nachladen", "stand", "schreiben", "offene"}[r.IntN(6)]}
		x.von = basis + int64(uhr(7, 0)) + r.Int64N((tage+1)*86400)
		x.bis = x.von + r.Int64N(5*3600)
		if r.IntN(3) > 0 {
			x.tag = testTag + Datum(r.IntN(tage))
		}
		liste = append(liste, x)
	}
	b := neuerBetrieb(t, q, testTag, 7, testTag, nil)
	gestoert := func(was string, d Datum) bool {
		return slices.ContainsFunc(liste, func(x stoerung) bool {
			return (was == "" || x.was == was) && (x.tag == 0 || x.tag == d) && x.von <= b.jetzt.Unix() && b.jetzt.Unix() < x.bis
		})
	}
	stoere := func(was string, d Datum) error {
		if gestoert(was, d) {
			return errStoerung
		}
		return nil
	}
	b.schritt(0)
	q.stoere, b.ziel.stoere = stoere, stoere
	ruhig := map[Datum]int{} // so viele Schritte ist der Tag ohne eigene Störung
	const schritt = 10 * time.Minute
	for b.jetzt.Unix() < basis+int64(uhr(24*(tage+2)+2, 0)) {
		b.schritt(schritt)
		for d := testTag; d < testTag+tage; d++ {
			if gestoert("", d) {
				ruhig[d] = 0
				continue
			}
			ruhig[d]++
			z := b.a.tage[d]
			if z == nil || z.Abgeschlossen() || ruhig[d] < 11 { // bis zu einer Stunde Abstand der Fakten, dann der Takt mit drei offenen Tagen
				continue
			}
			alt, frisch := b.jetzt.Sub(z.geladen), b.jetzt.Sub(time.Unix(z.frisch.Load(), 0))
			offen := b.jetzt.Unix() - int64(uhr(3, 0)) - int64(alt.Seconds()) - int64(schritt.Seconds())
			soll := 0
			for _, f := range p.Aktiv(d) {
				if s, e := p.Positionen(f); d.Basis(p.Zone)+int64(p.An[e-1]) <= offen {
					soll += int(e - s)
				}
			}
			if ist := zeilenAm(b.ziel.faktenSpeicher, d); alt > 70*time.Minute || frisch > schritt || ist < soll {
				t.Fatalf("%s: Der %s fällt zurück, ohne gestört zu sein: am Stück vor %s, nachgeladen vor %s, %d Zeilen statt %d\n%v", b.jetzt.In(p.Zone).Format("02.01. 15:04"), d, alt, frisch, ist, soll, liste)
			}
		}
	}
	q.stoere = nil
	frisch := neuerBetrieb(t, q, testTag+tage+2, 2, testTag, nil)
	for range 4 {
		frisch.schritt(0)
	}
	q.jetzt = func() time.Time { return b.jetzt }
	x, y := faktenText(b.ziel.faktenSpeicher), faktenText(frisch.ziel.faktenSpeicher)
	if len(y) != tage*(2*6+3*3) {
		t.Fatalf("Der frische Dienst schrieb %d Zeilen", len(y))
	}
	for k, soll := range y {
		if x[k] != soll {
			t.Fatalf("%s: Betrieb %q, frisch %q\n%v", k, x[k], soll, liste)
		}
	}
	if len(x) != len(y) || len(b.ziel.doppelt) > 0 {
		t.Fatalf("%d Zeilen statt %d, zugleich vorläufig %v", len(x), len(y), b.ziel.doppelt)
	}
	for d := testTag; d < testTag+tage; d++ {
		if b.ziel.stand[d][1] != 1 || len(b.ziel.offen[d]) > 0 {
			t.Fatalf("%s: Stand %v, %d vorläufige Zeilen", d, b.ziel.stand[d], len(b.ziel.offen[d]))
		}
	}
}
