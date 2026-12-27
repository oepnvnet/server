package rekonstruktion

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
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
	fst   uint8 // Status der Fahrt, 3: ausgefallen
}

// betriebsQuelle hält Fahrpläne und Meldungen im Speicher und scheitert auf Wunsch. Wie ClickHouse liefert sie beim Nachladen
// nur, was höchstens so alt ist wie das schon Geladene.
type betriebsQuelle struct {
	mu         sync.Mutex
	jetzt      func() time.Time
	plaene     map[string]*Fahrplan
	versionen  []string // die neueste zuletzt
	meldungen  []betriebsMeldung
	stoere     func(was string, d Datum) error // was: „laden“ (am Stück oder zum ersten Mal), „nachladen“, „zaehlen“ (EchtzeitUmfang), „fahrplan“
	haengt     func(d Datum) bool              // das Nachladen des Tages endet erst mit seinem Kontext
	nachgeholt func(d Datum)                   // läuft nach jedem Nachladen, bevor es fertig ist
	waehrend   func()                          // läuft, nachdem ein Tag am Stück gelesen ist und bevor er fertig ist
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
	ab, was := int64(z.ladeAb("rt")), "nachladen"
	if z.Stand("rt") == 0 {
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
			z.FuegePositionen(p, "rt", m.f, []int32{m.pos}, []uint32{uint32(m.t)}, []int64{basis + int64(p.An[s+m.pos]+m.d)}, []int64{basis + int64(p.Ab[s+m.pos]+m.d)}, []uint8{0}, []uint8{m.fst})
		}
	}
	if err == nil {
		z.MerkeStand("rt", uint32(basis))
	}
	if was == "laden" && q.waehrend != nil {
		q.waehrend()
	} else if was == "nachladen" && q.nachgeholt != nil {
		q.nachgeholt(z.Datum)
	}
	return err
}

func (q *betriebsQuelle) EchtzeitUmfang(_ context.Context, _ *Fahrplan, d Datum, _ Echtzeitplan) (string, error) {
	n, jetzt := 0, q.jetzt().Unix()
	for _, m := range q.meldungen {
		if m.tag == d && m.um <= jetzt {
			n++
		}
	}
	return fmt.Sprint(n), q.fehler("zaehlen", d)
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

func (b *betriebsZiel) SchreibeFeste(ctx context.Context, d Datum, z [][]any) error {
	if err := b.fehler("schreiben", d); err != nil {
		return err
	}
	return b.offenerSpeicher.SchreibeFeste(ctx, d, z)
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
	uhr   atomic.Int64 // dieselbe Zeit für die Läufe im Hintergrund
}

// vor stellt die Uhr weiter.
func (b *betrieb) vor(d time.Duration) {
	b.jetzt = b.jetzt.Add(d)
	b.uhr.Store(b.jetzt.UnixNano())
}

// neuerBetrieb startet eine Auskunft mit Faktenschreiber zur Uhrzeit h am Tag d; die Fakten beginnen am Tag ab.
func neuerBetrieb(t *testing.T, q *betriebsQuelle, d Datum, h int, ab Datum, aendere func(*einstellungen.Auskunft)) *betrieb {
	t.Helper()
	b := &betrieb{t: t, q: q}
	p := q.plaene[q.versionen[0]]
	b.jetzt = time.Unix(d.Basis(p.Zone)+int64(uhr(h, 0)), 0)
	b.uhr.Store(b.jetzt.UnixNano())
	q.jetzt = func() time.Time { return time.Unix(0, b.uhr.Load()) }
	es := testEinstellungen()
	es.FahrplanQuelle, es.SpeicherZurueckgeben = p.Quelle, false
	es.KarteStreckenDatei, es.KarteStrassenDatei = "", "" // sonst fehlten sie, und jede Antwort wäre vorläufig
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
	b.ziel = &betriebsZiel{offenerSpeicher: neuerOffenerSpeicher()}
	b.fs = NeuerFaktenschreiber(a, b.ziel, e, nil, nil)
	return b
}

// neustart ersetzt Auskunft und Faktenschreiber; Quelle, Uhr und Fakten bleiben.
func (b *betrieb) neustart() {
	x := neuerBetrieb(b.t, b.q, testTag, 0, testTag, nil)
	x.a.jetzt = func() time.Time { return time.Unix(0, b.uhr.Load()) }
	b.q.jetzt = x.a.jetzt
	b.a, b.fs = x.a, NeuerFaktenschreiber(x.a, b.ziel, x.fs.e, nil, nil)
}

// schritt ist ein Durchlauf aller Schleifen von Lauf und des Faktenschreibers nach dem Vorrücken der Uhr um d.
func (b *betrieb) schritt(d time.Duration) {
	ctx := context.Background()
	b.vor(d)
	b.a.Aktualisiere(ctx)
	b.a.vorladen(ctx)
	b.a.mu.RLock()
	vorher := maps.Clone(b.a.tage)
	b.a.mu.RUnlock()
	b.a.ladeFaellige(ctx)
	if x := verloren(b.a, vorher); x != "" {
		b.t.Fatalf("%s: %s", b.jetzt.In(b.a.zone).Format("02.01. 15:04"), x)
	}
	b.fs.Runde(ctx)
}

// verloren nennt die erste Angabe zu einem Halt oder einer ganzen Fahrt, die ein Tag vor dem Tausch schon kannte und der am Stück
// geladene an seiner Stelle nicht mehr.
func verloren(a *Auskunft, vorher map[Datum]*Zeitleiste) string {
	for d, neu := range a.tage {
		alt := vorher[d]
		if alt == nil || alt == neu {
			continue
		}
		for f := range int32(len(a.p.Fahrten)) {
			for _, x := range alt.direkt(f) { // je Kennung: Welche von zwei doppelten Fahrten gilt, darf sich ändern
				if (zuHalten(x) || x.zurFahrt() && x.an == keinWert) && !slices.Contains(neu.direkt(f), x) {
					return fmt.Sprintf("Der am Stück geladene %s kennt %+v zu Fahrt %d nicht, der davor schon", d, x, f)
				}
			}
		}
	}
	return ""
}

// zeilen zählt die Zeilen eines Tages, die Leser sehen.
func (b *betrieb) zeilen(d Datum) int {
	return len(b.ziel.aktuell[d])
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
	return betriebsMeldung{um: b + int64(um), t: b + int64(t), tag: d, f: f, pos: pos, d: verspaetung * 60}
}

var errStoerung = errors.New("ClickHouse antwortet nicht")

// Ein Tag, dessen Laden am Stück scheitert, hält die anderen nicht auf (vierte Prüfung vom 25.12.2026, Befunde 37 und 38): Sie
// laden nach, laden am Stück und bekommen Fakten. Er selbst lädt weiter jede Minute nach und schließt nach der Frist. Seine Fakten
// schließen, sobald er einmal ganz lud.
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
	if b.a.TagAbgeschlossen(testTag.String()) || b.a.TagAbgeschlossen((testTag + 2).String()) { // Befund 64
		t.Fatal("Der kaputte Tag gilt als abgeschlossen, obwohl er noch offen ist")
	}
	if b.ziel.stand[testTag][1] == 1 || b.lage(p, testTag, 8) != "+7" {
		t.Fatalf("Der kaputte Tag vor Ablauf der Frist: Stand %v, Fernbus %s", b.ziel.stand[testTag], b.lage(p, testTag, 8))
	}
	for b.jetzt.Unix() < basis+int64(uhr(52, 0)) { // Ende 46 Uhr, Puffer 3 h, Frist 2 h
		b.schritt(10 * time.Minute)
	}
	if !b.a.tage[testTag].Abgeschlossen() || b.ziel.stand[testTag][1] == 1 || b.lage(p, testTag, 8) != "+7" {
		t.Fatalf("Der kaputte Tag nach der Frist: Stand %v, Fernbus %s", b.ziel.stand[testTag], b.lage(p, testTag, 8))
	}
	q.stoere = nil
	for b.jetzt.Unix() < basis+int64(uhr(54, 30)) {
		b.schritt(10 * time.Minute)
	}
	if b.ziel.stand[testTag][1] != 1 || halteJe(b.ziel.zeilen, testTag) != "map[F1:3 F2:2 F3:2 F4:2 F5:2 F6:2 F7:2 FB:3 N1:3]" {
		t.Fatalf("Der kaputte Tag, als er wieder lud: Stand %v, %s", b.ziel.stand[testTag], halteJe(b.ziel.zeilen, testTag))
	}
}

// Was eine Minute bringt, während der Tag am Stück lädt, bleibt nach dem Tausch da (fünfte Prüfung vom 25.12.2026, Befund 56), beim
// letzten Laden auch in den Fakten. Das gilt auch für eine Meldung, die älter ist als die jüngste schon gelesene, und für eine, die
// erst kommt, wenn auch das Nachholen schon gelesen hat (Befunde 70 und 76).
func TestNachladenWaehrendGanzLaedt(t *testing.T) {
	for _, letztes := range []bool{false, true} {
		for _, spaet := range []bool{false, true} {
			if letztes && spaet {
				continue // kam beim letzten Lesen nichts dazu, holt der Tag nichts mehr nach
			}
			p, q := einfacheQuelle(t)
			h, f, pos, soll := 8, int32(0), int32(1), " F1 1"
			if letztes {
				h, f, pos, soll = 49, 8, 2, " FB 2" // der Fernbus kommt um 46 Uhr an, der Tag schließt nach 49 Uhr
			}
			b := neuerBetrieb(t, q, testTag, h-1, testTag, nil)
			b.schritt(0)
			q.meldungen = []betriebsMeldung{melde(p, testTag, 6, 1, uhr(h, 5), uhr(h, 5), 1)}
			q.stoere = func(was string, _ Datum) error { // Der bisherige Tag hängt etwas hinter dem, der gleich am Stück liest
				if was == "nachladen" {
					return errStoerung
				}
				return nil
			}
			b.vor(66 * time.Minute)
			kommt := func() {
				b.vor(30 * time.Second)
				q.meldungen = append(q.meldungen, melde(p, testTag, f, pos, uhr(h, 6), uhr(h, 4), 9))
				if err := b.a.ladeNach(context.Background()); err != nil {
					t.Error(err)
				}
			}
			gelesen := 0
			q.waehrend = func() {
				if gelesen++; gelesen == 1 {
					q.stoere = nil
					if !spaet {
						kommt()
					}
				}
			}
			q.nachgeholt = func(Datum) {
				if gelesen == 1 && spaet {
					gelesen++
					kommt()
				}
			}
			if _, err := b.a.ladeFaellige(context.Background()); err != nil || gelesen == 0 {
				t.Fatal(err, gelesen)
			}
			if b.a.tage[testTag].Abgeschlossen() {
				t.Fatal("schließt, obwohl beim Lesen etwas dazukam")
			}
			for range len(b.a.tage) { // nach den anderen lädt der Tag, der vorbei ist, gleich noch einmal
				b.a.ladeFaellige(context.Background())
			}
			if s := b.lage(p, testTag, f); !spaet && s != "+9" || b.a.tage[testTag].Abgeschlossen() != letztes {
				t.Fatalf("letztes Laden %v: %s nach dem Tausch, abgeschlossen %v", letztes, s, b.a.tage[testTag].Abgeschlossen())
			}
			b.fs.Runde(context.Background())
			for range 3 {
				b.schritt(time.Minute)
			}
			if s := b.lage(p, testTag, f); s != "+9" || b.a.tage[testTag].Abgeschlossen() != letztes {
				t.Fatalf("letztes Laden %v, spät %v: %s nach drei Minuten, abgeschlossen %v", letztes, spaet, s, b.a.tage[testTag].Abgeschlossen())
			}
			if s := faktenText(b.ziel.faktenSpeicher)[testTag.String()+soll]; letztes && !strings.Contains(s, " 540 ") {
				t.Fatalf("spät %v, Fakten: %q", spaet, s)
			}
		}
	}
}

// Lädt ein Tag erst nach seinem Ende zum ersten Mal, etwa nach einem Neustart, schließt er gleich, wenn dabei nichts ankommt. Kommt
// etwas, oder lässt sich das nicht feststellen, bleibt er offen, seine Fahrten bleiben vorläufig, und er lädt noch einmal, auch wenn
// auskunft.echtzeit_abschluss_frist seit seinem Ende schon um ist. Ebenso beim Laden mit einem früheren Fahrplan.
func TestErstesLadenNachDemEnde(t *testing.T) {
	ctx := context.Background()
	for _, fall := range []string{"nichts kommt", "etwas kommt", "zählt nicht"} {
		for _, frueherer := range []bool{false, true} {
			p, q := einfacheQuelle(t)
			b := neuerBetrieb(t, q, testTag, 60, testTag, nil) // der Fernbus kommt um 46 Uhr an, der Tag schließt nach 49 Uhr, die Frist endet um 55 Uhr
			q.meldungen = []betriebsMeldung{melde(p, testTag, 6, 1, uhr(59, 59), uhr(59, 59), 1)}
			spaet := melde(p, testTag, 8, 2, uhr(60, 0), uhr(59, 58), 9) // älter als die jüngste schon gelesene
			ruhig, einmal := fall == "nichts kommt", false
			if ruhig {
				q.meldungen = append(q.meldungen, spaet)
			} else {
				q.waehrend = func() {
					if !einmal {
						einmal = true
						b.vor(30 * time.Second)
						q.meldungen = append(q.meldungen, spaet)
					}
				}
			}
			gezaehlt := 0
			q.stoere = func(was string, d Datum) error {
				if was == "zaehlen" && d == testTag {
					if gezaehlt++; fall == "zählt nicht" && (gezaehlt == 2 || gezaehlt == 3) {
						return errStoerung
					}
				}
				return nil
			}
			if frueherer {
				_, _, frei, err := b.a.ladeFrueheren(ctx, "v", testTag, false)
				if ruhig != (err == nil) {
					t.Fatalf("%s, früherer Fahrplan: %v", fall, err)
				}
				z := (*Zeitleiste)(nil)
				for range 2 {
					if err != nil {
						_, z, frei, err = b.a.ladeFrueheren(ctx, "v", testTag, false)
					}
				}
				if err != nil || z != nil && len(z.direkt(8)) != 1 {
					t.Fatalf("%s, früherer Fahrplan danach: %v", fall, err)
				}
				frei()
				continue
			}
			if err := b.a.Aktualisiere(ctx); err != nil {
				t.Fatal(err)
			}
			z, err := b.a.tag(ctx, p, testTag)
			if err != nil || z.Abgeschlossen() != ruhig || z.endgueltig.Load() != ruhig {
				t.Fatalf("%s: abgeschlossen %v %v", fall, z.Abgeschlossen(), err)
			}
			b.a.ladeNach(ctx)
			b.fs.Runde(ctx)
			if s := halteJe(b.ziel.zeilen, testTag); !ruhig && (s != "map[]" || b.ziel.stand[testTag][1] == 1) {
				t.Errorf("%s: endgültige Fakten, bevor der Tag schließt: %s", fall, s)
			}
			for range 5 {
				b.schritt(time.Minute)
			}
			if soll := map[string]int{"nichts kommt": 2, "etwas kommt": 4, "zählt nicht": 5}[fall]; gezaehlt != soll { // vor und nach jedem Laden
				t.Errorf("%s: %d-mal gezählt statt %d", fall, gezaehlt, soll)
			}
			s := faktenText(b.ziel.faktenSpeicher)[testTag.String()+" FB 2"]
			if !b.a.tage[testTag].endgueltig.Load() || b.ziel.stand[testTag][1] != 1 || b.lage(p, testTag, 8) != "+9" || !strings.Contains(s, " 540 ") {
				t.Errorf("%s: %s, Stand %v, Fakten %q", fall, b.lage(p, testTag, 8), b.ziel.stand[testTag], s)
			}
		}
	}
}

// Kommt bei jedem Laden noch etwas, versucht es der Tag in wachsendem Abstand wieder und schließt nach der Frist mit dem, was er hat. Seine
// Fakten warten, bis er einmal in Ruhe lädt.
func TestTagKommtNichtZurRuhe(t *testing.T) {
	p, q := einfacheQuelle(t)
	b := neuerBetrieb(t, q, testTag, 48, testTag, nil)
	b.schritt(0)
	geladen := 0
	q.waehrend = func() {
		geladen++
		m := melde(p, testTag, 8, 2, 0, 0, int32(geladen%100))
		m.um = b.jetzt.Unix()
		m.t = m.um
		q.meldungen = append(q.meldungen, m)
	}
	zu := time.Unix(testTag.Basis(p.Zone)+int64(uhr(49, 0)), 0) // der Fernbus kommt um 46 Uhr an
	b.vor(time.Hour)
	geladen = 0
	for b.jetzt.Before(zu.Add(6 * time.Hour)) {
		if b.schritt(time.Minute); b.jetzt.Before(zu.Add(6*time.Hour)) && b.a.tage[testTag].Abgeschlossen() {
			t.Fatalf("schließt um %v", b.jetzt.In(b.a.zone))
		}
	}
	if geladen < 10 || geladen > 3*20 { // 1, 2, 4 … 30 Minuten; heute und der Folgetag laden daneben
		t.Errorf("%d Laden am Stück", geladen)
	}
	b.schritt(time.Minute)
	if z := b.a.tage[testTag]; !z.Abgeschlossen() || z.endgueltig.Load() || b.ziel.stand[testTag][1] != 0 {
		t.Errorf("nach der Frist: abgeschlossen %v, endgültig %v, Fakten %v", z.Abgeschlossen(), z.endgueltig.Load(), b.ziel.stand[testTag])
	}
	q.waehrend = nil
	for range 3 { // die offenen Tage laden zuerst
		b.schritt(time.Minute)
	}
	if z := b.a.tage[testTag]; !z.Abgeschlossen() || !z.endgueltig.Load() || b.ziel.stand[testTag][1] != 1 {
		t.Errorf("in Ruhe geladen: abgeschlossen %v, endgültig %v, Fakten %v", z.Abgeschlossen(), z.endgueltig.Load(), b.ziel.stand[testTag])
	}
}

// Kommt eine Berichtigung, während ein offener Tag zum ersten Mal lädt, etwa nach einem Neustart am Mittag, steht sie in den Fakten der
// Fahrten, die da schon vorbei sind.
func TestErstesLadenOffenerTag(t *testing.T) {
	p, q := einfacheQuelle(t)
	b := neuerBetrieb(t, q, testTag, 12, testTag, nil)
	q.meldungen = []betriebsMeldung{melde(p, testTag, 8, 1, uhr(11, 59), uhr(11, 59), 1)}
	if err := b.a.Aktualisiere(context.Background()); err != nil {
		t.Fatal(err)
	}
	da := false
	q.waehrend = func() {
		if !da {
			da = true
			q.meldungen = append(q.meldungen, melde(p, testTag, 4, 1, uhr(12, 0), uhr(11, 50), 9))
		}
	}
	if z, err := b.a.tag(context.Background(), p, testTag); err != nil || z.Abgeschlossen() || !da {
		t.Fatal(err, da)
	}
	for range 2 {
		b.schritt(time.Minute)
	}
	if s := faktenText(b.ziel.faktenSpeicher)[testTag.String()+" F5 1"]; !strings.Contains(s, " 540 ") {
		t.Errorf("Fakten von F5: %q in %v", s, slices.Sorted(maps.Keys(faktenText(b.ziel.faktenSpeicher))))
	}
}

// Endet ein Tag, während sein erstes Laden auf einen anderen wartet, holt er nach wie jeder, der erst nach seinem Ende lädt. Eine
// Berichtigung, die beim Lesen kommt und älter ist als die jüngste schon gelesene, fehlt sonst für immer.
func TestTagEndetVorDemErstenLaden(t *testing.T) {
	p, q := einfacheQuelle(t)
	b := neuerBetrieb(t, q, testTag, 48, testTag, nil) // der Tag schließt nach 49 Uhr
	b.vor(time.Hour - time.Second)
	q.meldungen = []betriebsMeldung{melde(p, testTag, 6, 1, uhr(48, 50), uhr(48, 50), 1)}
	if err := b.a.Aktualisiere(context.Background()); err != nil {
		t.Fatal(err)
	}
	gelesen := false
	q.waehrend = func() {
		if !gelesen {
			gelesen = true
			q.meldungen = append(q.meldungen, melde(p, testTag, 8, 2, uhr(49, 0), uhr(48, 40), 9))
		}
	}
	b.a.ladeMu.Lock() // ein anderer Tag lädt
	fertig := make(chan error)
	go func() {
		_, err := b.a.tag(context.Background(), p, testTag)
		fertig <- err
	}()
	time.Sleep(100 * time.Millisecond)
	b.vor(2 * time.Second)
	b.a.ladeMu.Unlock()
	if err := <-fertig; err != nil {
		t.Fatal(err)
	}
	for range 3 {
		b.schritt(time.Minute)
	}
	s := faktenText(b.ziel.faktenSpeicher)[testTag.String()+" FB 2"]
	if b.lage(p, testTag, 8) != "+9" || b.ziel.stand[testTag][1] != 1 || !strings.Contains(s, " 540 ") {
		t.Errorf("%s, Stand %v, Fakten %q", b.lage(p, testTag, 8), b.ziel.stand[testTag], s)
	}
}

// Scheitert beim ersten Laden eines offenen Tages schon das Nachholen, werden Fahrten erst nach zwei gelungenen endgültig: Was beim
// ersten davon kommt, bringt das zweite, auch wenn es älter ist als das schon Gelesene.
func TestNachholenZweimalAuchNachFehler(t *testing.T) {
	p, q := einfacheQuelle(t)
	b := neuerBetrieb(t, q, testTag, 12, testTag, nil)
	q.meldungen = []betriebsMeldung{melde(p, testTag, 8, 1, uhr(11, 59), uhr(11, 59), 1)}
	if err := b.a.Aktualisiere(context.Background()); err != nil {
		t.Fatal(err)
	}
	n := 0
	q.stoere = func(was string, d Datum) error {
		if was == "nachladen" && d == testTag {
			if n++; n == 1 {
				return errStoerung
			}
		}
		return nil
	}
	da := false
	q.nachgeholt = func(d Datum) {
		if d == testTag && n == 2 && !da { // während das erste liest, das gelingt
			da = true
			q.meldungen = append(q.meldungen, melde(p, testTag, 4, 1, uhr(12, 0), uhr(11, 50), 9))
		}
	}
	if _, err := b.a.tag(context.Background(), p, testTag); err != nil {
		t.Fatal(err)
	}
	b.schritt(time.Minute)
	if s := halteJe(b.ziel.zeilen, testTag); !da || s != "map[]" {
		t.Errorf("endgültig nach nur einem gelungenen Nachladen: %s", s)
	}
	b.schritt(time.Minute)
	if s := faktenText(b.ziel.faktenSpeicher)[testTag.String()+" F5 1"]; !strings.Contains(s, " 540 ") {
		t.Errorf("Fakten von F5: %q", s)
	}
}

// Ist die letzte Fahrt eines Tages samt Puffer vor Mitternacht des Folgetags vorbei, schließt er trotzdem erst danach, und nur mit einem
// Laden, das dann begann. Eine Berichtigung, die bei einem Laden kurz davor kommt, steht so in den Fakten, und davor schließen sie den
// Tag nicht.
func TestSchliesstErstNachMitternacht(t *testing.T) {
	for _, beginn := range []time.Duration{-4 * time.Minute, -time.Second, time.Second} {
		p, q := einfacheQuelle(t)
		_, e := p.Positionen(8)
		p.An[e-1], p.Ab[e-1] = uhr(44, 0), uhr(44, 0) // die letzte Ankunft um 20 Uhr, mit Puffer 23 Uhr
		b := neuerBetrieb(t, q, testTag, 48, testTag, nil)
		mitternacht := b.jetzt
		if ab := b.a.vorbeiAb(p, testTag); !ab.Equal(mitternacht) {
			t.Fatalf("schließt ab %v statt %v", ab, mitternacht)
		}
		b.vor(beginn)
		q.meldungen = []betriebsMeldung{melde(p, testTag, 6, 1, uhr(47, 55), uhr(47, 55), 1)}
		if err := b.a.Aktualisiere(context.Background()); err != nil {
			t.Fatal(err)
		}
		gelesen := false
		q.waehrend = func() {
			if !gelesen {
				gelesen = true
				m := melde(p, testTag, 8, 2, 0, uhr(47, 50), 9)
				m.um = q.jetzt().Unix()
				q.meldungen = append(q.meldungen, m)
			}
		}
		if _, err := b.a.tag(context.Background(), p, testTag); err != nil || !gelesen {
			t.Fatal(err, gelesen)
		}
		for b.jetzt.Before(mitternacht.Add(5 * time.Minute)) {
			b.schritt(time.Minute)
			if zu := b.ziel.stand[testTag][1] == 1; zu && b.jetzt.Before(mitternacht) || zu != b.a.tage[testTag].Abgeschlossen() {
				t.Fatalf("Beginn %v: Fakten um %v abgeschlossen: %v, Tag: %v", beginn, b.jetzt.In(b.a.zone), zu, b.a.tage[testTag].Abgeschlossen())
			}
		}
		s := faktenText(b.ziel.faktenSpeicher)[testTag.String()+" FB 2"]
		if b.lage(p, testTag, 8) != "+9" || b.ziel.stand[testTag][1] != 1 || !strings.Contains(s, " 540 ") {
			t.Errorf("Beginn %v: %s, Stand %v, Fakten %q", beginn, b.lage(p, testTag, 8), b.ziel.stand[testTag], s)
		}
	}
}

// Eine Berichtigung, die während eines Ladens am Stück ankommt und etwas älter ist als das jüngste schon Gelesene, steht in den
// Fakten, gleich welches Laden es ist: beim halbstündlichen für eine Fahrt vom Morgen, beim letzten vor dem Schließen und beim ersten,
// auch wenn alle Fahrten seit Stunden vorbei sind.
func TestAeltereZeileWaehrendDesLadens(t *testing.T) {
	for _, f := range []struct {
		name             string
		beginn, juengste int32 // erstes Laden, jüngste Meldung davor
		laden, abruf     int32 // während dieses Ladens am Stück kommt die Berichtigung, mit dieser Abrufzeit
		fahrt, pos       int32
		zeile            string
	}{
		{"halbstündlich", uhr(11, 30), uhr(11, 28), uhr(12, 0), uhr(11, 58), 1, 1, " F2 1"},
		{"halbstündlich, 29 Minuten", uhr(11, 30), uhr(11, 28), uhr(12, 0), uhr(11, 30), 1, 1, " F2 1"},
		{"das letzte", uhr(47, 56), uhr(47, 55), uhr(48, 0), uhr(47, 50), 8, 2, " FB 2"},
		{"das erste, nach der letzten Fahrt", uhr(47, 56), uhr(47, 55), uhr(47, 56), uhr(47, 20), 7, 2, " N1 2"},
	} {
		p, q := einfacheQuelle(t)
		_, e := p.Positionen(8)
		p.An[e-1], p.Ab[e-1] = uhr(44, 0), uhr(44, 0) // die letzte Ankunft um 20 Uhr
		b := neuerBetrieb(t, q, testTag, 0, testTag, nil)
		b.vor(time.Duration(f.beginn) * time.Second)
		q.meldungen = []betriebsMeldung{melde(p, testTag, 6, 1, f.juengste, f.juengste, 1)}
		if f.laden-f.juengste > 180 { // bis zum Laden kommt weiter jede Minute etwas
			for m := f.juengste; m < f.laden; m += 60 {
				q.meldungen = append(q.meldungen, melde(p, testTag, 6, 1, m, m, 1))
			}
		}
		if err := b.a.Aktualisiere(context.Background()); err != nil {
			t.Fatal(err)
		}
		da := false
		q.waehrend = func() {
			if jetzt := int32(q.jetzt().Unix() - testTag.Basis(p.Zone)); !da && jetzt >= f.laden {
				da = true
				q.meldungen = append(q.meldungen, melde(p, testTag, f.fahrt, f.pos, jetzt, f.abruf, 9))
			}
		}
		if _, err := b.a.tag(context.Background(), p, testTag); err != nil {
			t.Fatal(err)
		}
		for !da || b.jetzt.Unix() < testTag.Basis(p.Zone)+int64(f.laden)+300 {
			b.schritt(time.Minute)
			if b.jetzt.Unix() > testTag.Basis(p.Zone)+int64(f.laden)+3600 {
				t.Fatalf("%s: kein Laden am Stück", f.name)
			}
		}
		if s := faktenText(b.ziel.faktenSpeicher)[testTag.String()+f.zeile]; !strings.Contains(s, " 540 ") {
			t.Errorf("%s: Fakten %q", f.name, s)
		}
	}
}

// Steht der Stand der Fakten schon bei der letzten Ankunft, etwa weil der Tag im neuen Fahrplan früher endet, schließen sie ihn trotzdem
// erst, wenn er nicht mehr nachlädt.
func TestFaktenWartenAufOffenenTag(t *testing.T) {
	p, q := einfacheQuelle(t)
	b := neuerBetrieb(t, q, testTag, 47, testTag, nil)
	b.schritt(0)
	b.ziel.SetzeFaktenStand(context.Background(), testTag, p.Quelle+" v", testTag.Basis(p.Zone)+int64(p.TagesEnde(testTag)), false, 0)
	for b.jetzt.Unix() < testTag.Basis(p.Zone)+int64(uhr(49, 10)) {
		b.schritt(10 * time.Minute)
		if zu := b.ziel.stand[testTag][1] == 1; zu && !b.a.tage[testTag].Abgeschlossen() {
			t.Fatalf("Fakten um %v abgeschlossen, der Tag ist offen", b.jetzt.In(b.a.zone))
		}
	}
	for range 3 {
		b.schritt(time.Minute)
	}
	if b.ziel.stand[testTag][1] != 1 {
		t.Errorf("schließt nicht: %v", b.ziel.stand[testTag])
	}
}

// Bleibt ein alter Tag nach seinem ersten Laden offen, weil nicht festzustellen war, ob noch etwas kommt, gilt die Güte seiner Prognosen nur kurz, auch wenn
// die Frage davor nach einem abgeschlossenen Tag aussah. Ist er geschlossen, gilt sie lange, und eine Berichtigung dazwischen zählt.
func TestPrognosenOffenerAlterTag(t *testing.T) {
	p, q := einfacheQuelle(t)
	b := neuerBetrieb(t, q, testTag+8, 12, testTag+8, nil)
	if err := b.a.Aktualisiere(context.Background()); err != nil {
		t.Fatal(err)
	}
	q.meldungen = []betriebsMeldung{melde(p, testTag, 0, 2, uhr(8, 40), uhr(8, 40), 1)}
	gestoert := false
	q.stoere = func(was string, d Datum) error {
		if was == "zaehlen" && d == testTag && !gestoert {
			gestoert = true
			return errStoerung
		}
		return nil
	}
	frage := func() (string, string) {
		w := httptest.NewRecorder()
		b.a.OeffentlicherHandler().ServeHTTP(w, httptest.NewRequest("GET", "/karte/prognosen?tag="+testTag.String(), nil))
		if w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		return w.Header().Get("Cache-Control"), w.Body.String()
	}
	cc, erste := frage()
	if !gestoert || !strings.HasPrefix(cc, "public, max-age=5,") || !strings.Contains(erste, `"fahrten":1`) {
		t.Errorf("offen: %q %s", cc, erste)
	}
	m := melde(p, testTag, 1, 1, 0, uhr(8, 50), 4) // eine zweite Fahrt bekommt Echtzeit
	m.um = b.jetzt.Unix()
	q.meldungen = append(q.meldungen, m)
	b.a.tage[testTag].setzeZurueck(map[string]uint32{})
	for range 3 {
		b.schritt(time.Minute)
	}
	if cc, zweite := frage(); !strings.HasPrefix(cc, "public, max-age=3600, stale-while-revalidate=3600") || !strings.Contains(zweite, `"fahrten":2`) {
		t.Errorf("geschlossen: %q %s", cc, zweite)
	}
}

// Sind die Fakten eines Tages schon endgültig und fehlt seiner Datei Echtzeit, ersetzt sie die erste Reise oder Prognose, die ihn
// braucht. Danach bleibt das Ergebnis, statt mit jeder Frage neu zu entstehen.
func TestReiseErsetztLueckigeDatei(t *testing.T) {
	for _, reise := range []bool{true, false} {
		p, bq := einfacheQuelle(t)
		bq.meldungen = []betriebsMeldung{melde(p, testTag, 0, 2, uhr(8, 0), uhr(8, 0), 3), melde(p, testTag, 4, 1, uhr(8, 0), uhr(8, 0), 3)}
		dir := t.TempDir()
		q := &speicherQuelle{zeiten: map[string][]ReiseFahrt{}}
		neu := func() *betrieb {
			b := neuerBetrieb(t, bq, testTag+3, 12, testTag+3, func(e *einstellungen.Auskunft) {
				e.TagDateien, e.TagDateienKompression, e.ReiseZeitenMaxTage, e.ReiseZeitenRasterMin = dir, "schnell", 3, 60
			})
			b.a.q = struct {
				*betriebsQuelle
				*reiseTabelle
			}{bq, (*reiseTabelle)(q)}
			if err := b.a.Aktualisiere(context.Background()); err != nil {
				t.Fatal(err)
			}
			return b
		}
		b := neu()
		for d := testTag - 1; d <= testTag+1; d++ {
			if _, err := b.a.tag(context.Background(), p, d); err != nil {
				t.Fatal(err)
			}
		}
		b.a.tagDateienLaufen.Wait()
		os.Remove(b.a.fahrplanDateiPfad())
		_, e := p.Positionen(4)
		p.An[e-1] += 60 // F5 kommt laut Plan eine Minute später an
		b = neu()
		if z, err := b.a.tag(context.Background(), p, testTag); err != nil || z.ohneEchtzeit != 1 {
			t.Fatalf("aus der Datei: %+v %v", z, err)
		}
		if !reise {
			if x, err := b.a.Prognosen(context.Background(), testTag.String()); err != nil || x.Fahrten != 2 {
				t.Errorf("Prognosen: %+v %v", x, err)
			}
			b.a.tagDateienLaufen.Wait()
			continue
		}
		x, err := b.a.Reisezeiten(context.Background(), "halt:A", "halt:C", 8, 9, "alle", nil)
		if err != nil {
			t.Fatal(err)
		}
		k := Reiseschluessel{Stand: b.a.e.ReiseZeitenStand, Von: x.Von.Name, Nach: x.Nach.Name}
		if f, da := q.zeiten[q.schluessel(k, testTag)]; !da || f[0].OhneEchtzeit || f[0].IstMin == nil {
			t.Errorf("nicht gespeichert: %+v", f)
		}
		b.a.tagDateienLaufen.Wait()
		if z, ok := b.a.ladeAusDatei(p, testTag); !ok || z.ohneEchtzeit != 0 {
			t.Error("die Datei ist nicht ersetzt")
		}
	}
}

// Fehlt einem Tag aus seiner Datei die Echtzeit einer Fahrt, weil sich ihr Soll änderte, kommt er für die Fakten aus der Datenbank. Seine
// Datei ist danach wieder vollständig.
func TestFaktenNichtAusLueckigerDatei(t *testing.T) {
	p, q := einfacheQuelle(t)
	q.meldungen = []betriebsMeldung{melde(p, testTag, 8, 2, uhr(46, 0), uhr(46, 0), 9)}
	dir := t.TempDir()
	mitDateien := func(e *einstellungen.Auskunft) { e.TagDateien, e.TagDateienKompression = dir, "schnell" }
	b := neuerBetrieb(t, q, testTag, 50, testTag, mitDateien)
	b.a.Aktualisiere(context.Background())
	if _, err := b.a.tag(context.Background(), p, testTag); err != nil {
		t.Fatal(err)
	}
	b.a.tagDateienLaufen.Wait()
	os.Remove(b.a.fahrplanDateiPfad())
	_, ende := p.Positionen(8)
	p.An[ende-1] += 120 // dieselbe Fahrt kommt laut Plan zwei Minuten später an
	b = neuerBetrieb(t, q, testTag, 50, testTag, mitDateien)
	b.a.Aktualisiere(context.Background())
	if z, err := b.a.tag(context.Background(), p, testTag); err != nil || b.a.p != p || z.ohneEchtzeit != 1 || z.HatEchtzeit(8) {
		t.Fatalf("der Tag soll aus der Datei kommen, ohne die Echtzeit des Fernbusses: %v", err)
	}
	b.fs.Runde(context.Background())
	b.a.tagDateienLaufen.Wait()
	if s := faktenText(b.ziel.faktenSpeicher)[testTag.String()+" FB 2"]; b.ziel.stand[testTag][1] != 1 || !strings.Contains(s, " 540 ") {
		t.Errorf("Stand %v, Fakten des Fernbusses: %q", b.ziel.stand[testTag], s)
	}
	if z, ok := b.a.ladeAusDatei(p, testTag); !ok || !z.endgueltig.Load() || !z.HatEchtzeit(8) {
		t.Errorf("die Datei ist nicht wieder vollständig: %v", ok)
	}
}

// Endgültig wird eine Fahrt nur zwischen zwei ganzen Abrufen (Befund 82): nicht, während ein Nachladen läuft, und nicht, wenn eins
// scheitert, das beim Schreiben begann.
func TestFaktenZwischenGanzenAbrufen(t *testing.T) {
	for _, wann := range []string{"Nachladen läuft", "beim Schreiben am Stück", "beim ersten Stapel", "beim letzten Stapel", "vorgemerkt"} {
		t.Run(wann, func(t *testing.T) {
			p, q := einfacheQuelle(t)
			h, f, pos, soll := 14, int32(0), int32(1), " F1 1"
			b := neuerBetrieb(t, q, testTag, h, testTag, func(e *einstellungen.Auskunft) { e.Nachladen = einstellungen.Dauer(50 * time.Millisecond) })
			ctx := context.Background()
			b.vor(0)
			b.a.Aktualisiere(ctx)
			b.a.vorladen(ctx)
			b.vor(65 * time.Minute)
			if _, err := b.a.ladeFaellige(ctx); err != nil {
				t.Fatal(err)
			}
			if err := b.a.ladeNach(ctx); err != nil || !b.a.tage[testTag].bestaetigt.Load() {
				t.Fatal("Ausgangslage", err)
			}
			q.meldungen = []betriebsMeldung{melde(p, testTag, f, pos, uhr(h+1, 5), uhr(h+1, 4), 9), melde(p, testTag, 7, 2, uhr(h+1, 5), uhr(h+1, 5), 1)}
			gestoert := func() {
				setze := func(f func(string, Datum) error) {
					q.mu.Lock()
					q.stoere = f
					q.mu.Unlock()
				}
				setze(func(string, Datum) error { return errStoerung }) // die jüngere Meldung kommt noch an
				if err := b.a.ladeNach(ctx); err == nil {
					t.Error("Fehler erwartet")
				}
				setze(nil)
			}
			switch wann {
			case "Nachladen läuft":
				geschrieben := make(chan struct{})
				q.nachgeholt = func(d Datum) {
					if d == testTag {
						b.fs.Runde(ctx)
						close(geschrieben)
					}
				}
				gestoert()
				<-geschrieben // ladeNach wartet nur auskunft.nachladen lang
				b.a.tage[testTag].laden.Lock()
				q.nachgeholt = nil
				b.a.tage[testTag].laden.Unlock()
			default:
				beim, stapel, soll := 1, 0, 1 // so viele Stapel schreibt die Runde
				if wann != "beim Schreiben am Stück" {
					b.fs.e.SchreibStapel = 1 // je Fahrt einer, sieben sind vorbei
				}
				fertig := make(chan struct{})
				close(fertig)
				if wann == "vorgemerkt" { // ladeNach hält schon laden, aber noch nicht abruf, und scheitert erst danach
					z := b.a.tage[testTag]
					fertig = make(chan struct{})
					gestoert = func() {
						z.laden.Lock()
						go func() {
							defer close(fertig)
							time.Sleep(20 * time.Millisecond)
							z.gescheitert.Add(1)
							z.bestaetigt.Store(false)
							z.laden.Unlock()
						}()
					}
				}
				if wann == "beim letzten Stapel" || wann == "vorgemerkt" {
					beim, soll = 7, 7
				}
				b.ziel.stoere = func(was string, _ Datum) error {
					if was == "schreiben" {
						if stapel++; stapel == beim {
							gestoert()
						}
					}
					return nil
				}
				if err := b.fs.Runde(ctx); err == nil || stapel != soll {
					t.Errorf("Die Runde zählt, obwohl das Nachladen scheiterte: %v, %d Stapel", err, stapel)
				}
				<-fertig
				b.ziel.stoere = nil
			}
			if s := b.ziel.stand[testTag]; strings.Contains(halteJe(b.ziel.zeilen, testTag), strings.Fields(soll)[0]+":") || s[1] == 1 {
				t.Fatalf("zu früh endgültig: %s, Stand %v", halteJe(b.ziel.zeilen, testTag), s)
			}
			for range 3 {
				b.schritt(time.Minute)
			}
			if s := faktenText(b.ziel.faktenSpeicher)[testTag.String()+soll]; !strings.Contains(s, " 540 ") || b.ziel.stand[testTag][1] == 1 {
				t.Fatalf("danach: %q, Stand %v", s, b.ziel.stand[testTag])
			}
		})
	}
}

func TestZwischenAbrufenNachAbbruch(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	stop()
	if NeueZeitleiste(testTag).zwischenAbrufen(ctx, time.Minute, func() { t.Error("läuft trotz Abbruch") }) {
		t.Error("gelungen trotz Abbruch")
	}
}

// Beginnt ein Nachladen, während endgültige Fahrten entstehen, und bringt erst die Verspätung einer Fahrt und dann ihren Ausfall, liest
// der Faktenschreiber sie nicht dazwischen (Befund 86).
func TestFaktenNichtMittenImAbruf(t *testing.T) {
	p, q := einfacheQuelle(t)
	b := neuerBetrieb(t, q, testTag, 14, testTag, nil)
	b.fs.e.SchreibStapel = 1 // je Fahrt einer
	ctx := context.Background()
	b.a.Aktualisiere(ctx)
	b.a.vorladen(ctx)
	b.vor(65 * time.Minute)
	if _, err := b.a.ladeFaellige(ctx); err != nil {
		t.Fatal(err)
	}
	if err := b.a.ladeNach(ctx); err != nil {
		t.Fatal(err)
	}
	halb, fertig, z := make(chan struct{}), make(chan error, 1), b.a.tage[testTag]
	q.nachgeholt = func(d Datum) {
		if d != testTag {
			return
		}
		close(halb)
		time.Sleep(100 * time.Millisecond) // so lange könnte der Faktenschreiber F2 lesen
		z.fuegeFahrtStatus(p, "rt", map[int32][]statusWechsel{1: {{uint32(zeit(p, 7, 5)), fahrtFaelltAus}}}, nil, nil)
	}
	erster := true
	b.ziel.stoere = func(was string, d Datum) error {
		if was == "schreiben" && d == testTag && erster { // F1 ist geschrieben, F2 noch nicht gelesen
			erster = false
			q.meldungen = []betriebsMeldung{melde(p, testTag, 1, 1, uhr(15, 5), uhr(7, 0), 9)}
			go func() { fertig <- b.a.ladeNach(ctx) }()
			<-halb
		}
		return nil
	}
	if err := b.fs.Runde(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-fertig; err != nil {
		t.Fatal(err)
	}
	for _, pos := range []string{"0", "1"} {
		if s := faktenText(b.ziel.faktenSpeicher)[testTag.String()+" F2 "+pos]; !strings.Contains(s, "ausgefallen") {
			t.Fatalf("F2, Halt %s: %q", pos, s)
		}
	}
}

// Ein Nachladen, das hängt, hält einen Tag nicht über auskunft.echtzeit_abschluss_frist hinaus offen (Befund 84).
func TestSchliesstTrotzHaengendemNachladen(t *testing.T) {
	_, q := einfacheQuelle(t)
	b := neuerBetrieb(t, q, testTag, 48, testTag, func(e *einstellungen.Auskunft) { e.Nachladen = einstellungen.Dauer(20 * time.Millisecond) })
	b.schritt(0)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	b.vor(65 * time.Minute)
	q.stoere = func(was string, _ Datum) error { // am Stück lädt er nicht, sonst schlösse er
		if was == "laden" {
			return errStoerung
		}
		return nil
	}
	q.haengt = func(d Datum) bool { return d == testTag }
	z := b.a.tage[testTag]
	for _, x := range []struct {
		nach time.Duration
		zu   bool
	}{{0, false}, {5 * time.Hour, false}, {time.Hour, true}} {
		b.vor(x.nach)
		b.a.ladeNach(ctx)
		b.a.ladeFaellige(ctx)
		if b.a.tage[testTag] != z || z.Abgeschlossen() != x.zu {
			t.Fatalf("nach weiteren %s: abgeschlossen %v", x.nach, z.Abgeschlossen())
		}
	}
	b.fs.Runde(ctx)
	if b.ziel.stand[testTag][1] != 0 || !b.a.luecken(b.a.p, z) { // er lud nach seinem Ende nie ganz: TestTagMitLuecken
		t.Fatalf("Fakten: Stand %v", b.ziel.stand[testTag])
	}
}

// Bricht das Nachladen zwischen einem Ausfall und seiner Rücknahme ab und lädt der Tag bis zu seiner Frist nie ganz, schließt er mit
// Lücken. Besucher sehen ihn so, aber keine Fahrt, die noch offen war, wird endgültig, bis er einmal ganz lud. Er versucht es in
// wachsenden Abständen, die Fakten schreiben ihn dazwischen nicht neu, und /health nennt ihn. Gelingt es nie, gilt er nach drei Tagen.
func TestTagMitLuecken(t *testing.T) {
	const nie = 1000 * time.Hour
	for name, x := range map[string]struct {
		wieder   time.Duration // so lange nach dem Schließen lädt er wieder
		zaehlt   bool          // dann ist auch festzustellen, ob noch etwas ankommt
		neustart bool
		von, bis time.Duration // so lange nach dem Schließen sind die Fakten fertig
		status   string
	}{
		"lädt wieder":          {30 * time.Hour, true, false, 30 * time.Hour, 36*time.Hour + 10*time.Minute, "gefahren"},
		"lädt, kommt nie Ruhe": {30 * time.Hour, false, false, lueckenHoechstens - 6*time.Hour, lueckenHoechstens - 5*time.Hour, "gefahren"},
		"Neustart":             {30 * time.Hour, true, true, 30 * time.Hour, 31 * time.Hour, "gefahren"},
		"lädt nie mehr":        {nie, true, false, lueckenHoechstens - 6*time.Hour, lueckenHoechstens - 5*time.Hour, "ausgefallen"},
	} {
		t.Run(name, func(t *testing.T) {
			p, q := einfacheQuelle(t)
			b := neuerBetrieb(t, q, testTag, 47, testTag, nil)
			b.fs.e.BisTag = testTag.String()
			b.schritt(0)
			b.schritt(time.Minute)
			// beide kommen mit demselben Abruf; bricht er ab, fehlt die Rücknahme
			ausfall, zurueck := melde(p, testTag, 8, 2, uhr(47, 5), uhr(47, 5), 0), melde(p, testTag, 8, 2, uhr(47, 5), uhr(47, 6), 9)
			ausfall.fst = 3
			q.meldungen = []betriebsMeldung{zurueck, ausfall}
			geladen, wieder := 0, time.Time{}
			q.stoere = func(was string, d Datum) error {
				if d != testTag {
					return nil
				}
				if was == "laden" {
					geladen++
				}
				if wieder.IsZero() || q.jetzt().Before(wieder) || was == "zaehlen" && !x.zaehlt {
					return errStoerung
				}
				return nil
			}
			fahrt := testTag.String() + " FB 2"
			for !b.a.tage[testTag].Abgeschlossen() {
				if b.schritt(10 * time.Minute); b.jetzt.Unix() > testTag.Basis(p.Zone)+int64(uhr(56, 0)) {
					t.Fatal("der Tag schließt nicht")
				}
			}
			zu, z := b.jetzt, b.a.tage[testTag]
			wieder = zu.Add(x.wieder)
			if z.endgueltig.Load() || b.ziel.stand[testTag][1] != 0 || b.lage(p, testTag, 8) == "+9" {
				t.Fatalf("geschlossen: endgültig %v, Stand %v", z.endgueltig.Load(), b.ziel.stand[testTag])
			}
			geladen = 0
			getauscht := 0
			b.ziel.stoere = func(was string, d Datum) error {
				if was == "offene" {
					getauscht++
				}
				return nil
			}
			for b.jetzt.Sub(zu) < min(x.von, 29*time.Hour) {
				b.schritt(10 * time.Minute)
				if s := faktenText(b.ziel.faktenSpeicher)[fahrt]; s != "" || b.ziel.stand[testTag][1] != 0 || b.a.tage[testTag] != z {
					t.Fatalf("nach %s: endgültig %q, Stand %v, derselbe Tag %v", b.jetzt.Sub(zu), s, b.ziel.stand[testTag], b.a.tage[testTag] == z)
				}
			}
			if geladen < 5 || geladen > 14 || getauscht > 1 {
				t.Errorf("%d-mal geladen, %d-mal vorläufig geschrieben", geladen, getauscht)
			}
			if b.zeilen(testTag) == 0 {
				t.Error("Leser sehen den Tag nicht")
			}
			mitTestOberflaeche(t, b.a)
			w := httptest.NewRecorder()
			b.a.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/health", nil))
			if w.Code != 200 || !strings.Contains(w.Body.String(), "Echtzeit "+testTag.String()+" hat Lücken, nächster Versuch") {
				t.Errorf("/health: %d %s", w.Code, w.Body)
			}
			if x.neustart {
				b.vor(wieder.Sub(b.jetzt))
				b.neustart()
				b.fs.e.BisTag = testTag.String()
			}
			for b.ziel.stand[testTag][1] != 1 && b.jetzt.Sub(zu) < x.bis+time.Hour {
				if b.schritt(10 * time.Minute); !b.a.tage[testTag].Abgeschlossen() {
					t.Fatal("der Tag ist wieder offen")
				}
			}
			if nach := b.jetzt.Sub(zu); nach < x.von || nach > x.bis || b.ziel.stand[testTag][1] != 1 {
				t.Errorf("fertig nach %s, Stand %v", nach, b.ziel.stand[testTag])
			}
			if s := faktenText(b.ziel.faktenSpeicher)[fahrt]; !strings.Contains(s, x.status) {
				t.Errorf("Fakten: %q", s)
			}
			geladen = 0
			for range 100 {
				b.schritt(10 * time.Minute)
			}
			if l := b.a.Zustand().Luecken; geladen > 1 || len(l) > 0 {
				t.Errorf("danach noch %d-mal geladen, /health nennt %q", geladen, l)
			}
		})
	}
}

// Kennt nach Tagen ein neuer Fahrplan den Tag wieder, schließt ihn der gewöhnliche Weg. Dann nennt /health keine Lücke mehr.
func TestLueckeEndetMitNeuemFahrplan(t *testing.T) {
	alt, neu, wieder := betriebsPlan(t, "alt"), betriebsPlan(t, "neu"), betriebsPlan(t, "wieder")
	neu.Kalender[0].Von = testTag + 4
	q := &betriebsQuelle{plaene: map[string]*Fahrplan{"alt": alt, "neu": neu, "wieder": wieder}, versionen: []string{"alt", "neu"}}
	b := neuerBetrieb(t, q, testTag+4, 0, testTag, nil)
	b.fs.e.BisTag = testTag.String()
	b.ziel.SetzeFaktenStand(context.Background(), testTag, alt.Quelle+" alt", testTag.Basis(alt.Zone)+int64(uhr(12, 0)), false, 0)
	q.stoere = func(was string, _ Datum) error {
		if was == "zaehlen" {
			return errStoerung
		}
		return nil
	}
	for range 10 * 6 {
		b.schritt(10 * time.Minute)
	}
	if l := b.a.Zustand().Luecken; len(l) != 1 || !b.a.MitLuecken(testTag.String()) || b.a.MitLuecken((testTag + 1).String()) {
		t.Fatalf("/health nennt %q", l)
	}
	q.stoere, q.versionen = nil, append(q.versionen, "wieder")
	for range 6 * 7 {
		b.schritt(10 * time.Minute)
	}
	if l := b.a.Zustand().Luecken; b.a.p != wieder || b.ziel.stand[testTag][1] != 1 || len(l) != 0 || b.a.MitLuecken(testTag.String()) {
		t.Errorf("Stand %v, /health nennt noch %q", b.ziel.stand[testTag], l)
	}
}

// Schließt ein Tag mit Lücken, während der Faktenschreiber ihn gerade für offen hielt, wird in dieser Runde nichts endgültig.
func TestSchliesstWaehrendDerFaktenrunde(t *testing.T) {
	p, q := einfacheQuelle(t)
	b := neuerBetrieb(t, q, testTag, 47, testTag, nil)
	b.fs.e.BisTag = testTag.String()
	b.schritt(0)
	b.schritt(time.Minute)
	ausfall, zurueck := melde(p, testTag, 8, 2, uhr(47, 5), uhr(47, 5), 0), melde(p, testTag, 8, 2, uhr(47, 5), uhr(47, 6), 9)
	ausfall.fst = 3
	q.meldungen = []betriebsMeldung{zurueck, ausfall}
	q.stoere = func(_ string, d Datum) error {
		if d == testTag {
			return errStoerung
		}
		return nil
	}
	for b.jetzt.Unix() < testTag.Basis(p.Zone)+int64(uhr(54, 50)) {
		b.schritt(10 * time.Minute)
	}
	b.vor(20 * time.Minute) // die Frist ist um
	ctx, z, geschlossen := context.Background(), b.a.tage[testTag], false
	b.a.jetzt = func() time.Time {
		pc := make([]uintptr, 8)
		var wo string
		for f, mehr := runtime.CallersFrames(pc[:runtime.Callers(1, pc)]), true; mehr; {
			var x runtime.Frame
			x, mehr = f.Next()
			wo += x.Function + " "
		}
		if !geschlossen && strings.Contains(wo, ".zustand ") && strings.Contains(wo, ".schreibeRunde ") {
			if geschlossen = true; z.Abgeschlossen() {
				t.Error("schon vorher geschlossen")
			}
			b.a.ladeFaellige(ctx)
		}
		return q.jetzt()
	}
	if err := b.fs.Runde(ctx); err != nil {
		t.Fatal(err)
	}
	if !geschlossen || !z.Abgeschlossen() {
		t.Fatal("der Tag schloss nicht dazwischen: Der Test prüft nichts")
	}
	fahrt := testTag.String() + " FB 2"
	if s := faktenText(b.ziel.faktenSpeicher)[fahrt]; s != "" || b.ziel.stand[testTag][1] != 0 {
		t.Fatalf("endgültig: %q, Stand %v", s, b.ziel.stand[testTag])
	}
	q.stoere = nil
	for range 3 {
		b.schritt(time.Minute)
	}
	if s := faktenText(b.ziel.faktenSpeicher)[fahrt]; !strings.Contains(s, "gefahren") || b.ziel.stand[testTag][1] != 1 {
		t.Errorf("danach: %q, Stand %v", s, b.ziel.stand[testTag])
	}
}

// Ist der Speicher voll, weicht ein fertiger Tag vor einem mit Lücken: Der käme jedes Mal neu aus ClickHouse. fakten-neu lässt auch ihn
// neu laden, denn vielleicht gelingt es jetzt.
func TestTagMitLueckenBleibtImSpeicher(t *testing.T) {
	p, q := einfacheQuelle(t)
	b := neuerBetrieb(t, q, testTag+2, 12, testTag, func(e *einstellungen.Auskunft) { e.TageImSpeicher = 1 })
	if err := b.a.Aktualisiere(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, d := range []Datum{testTag, testTag - 1} {
		z := NeueZeitleiste(d)
		z.Abschliessen()
		z.endgueltig.Store(d != testTag)
		b.a.tage[d], b.a.genutzt[d] = z, b.jetzt.Add(time.Duration(testTag-d)*time.Hour) // der mit Lücken ist länger ungenutzt
	}
	b.a.verdraenge(testTag + 9)
	if b.a.tage[testTag] == nil || b.a.tage[testTag-1] != nil {
		t.Fatal("der Tag mit Lücken weicht zuerst")
	}
	b.ziel.SetzeFaktenStand(context.Background(), testTag, p.kennung(), 1, true, 0)
	if err := b.fs.verwirf(context.Background(), testTag); err != nil || b.a.tage[testTag] != nil {
		t.Error("fakten-neu behält den Tag mit Lücken", err)
	}
}

// Nach einem Fahrplanwechsel gehen die Fakten eines offenen Tages erst, wenn die neuen fertig sind (Befund 57): nicht, solange die
// Echtzeit nicht lädt, und nicht, solange in dieser Runde kein Platz zum Nachholen ist.
func TestFahrplanwechselBehaeltFakten(t *testing.T) {
	p, q := einfacheQuelle(t)
	neu := betriebsPlan(t, "neu")
	for i := range neu.Fahrten {
		neu.Fahrten[i].ID = "neu" + neu.Fahrten[i].ID
	}
	q.plaene["neu"] = neu
	b := neuerBetrieb(t, q, testTag, 13, testTag, nil)
	b.schritt(0)
	b.schritt(0)
	if n := zeilenAm(b.ziel.faktenSpeicher, testTag); n != 15 {
		t.Fatalf("%d endgültige Zeilen", n)
	}
	q.versionen = append(q.versionen, "neu")
	q.stoere = func(was string, _ Datum) error {
		if was == "laden" {
			return errStoerung
		}
		return nil
	}
	alt := halteJe(b.ziel.aktuell[testTag], testTag)
	pruefe := func(wann string) {
		t.Helper()
		if g := halteJe(b.ziel.aktuell[testTag], testTag); b.a.p.Version != "neu" || g != alt {
			t.Fatalf("%s: Fahrplan %s, Leser sehen %s", wann, b.a.p.Version, g)
		}
	}
	b.schritt(5 * time.Minute)
	pruefe("Laden scheitert")
	b.fs.e.NachholenJeRunde = 0
	b.schritt(10 * time.Minute)
	pruefe("kein Platz")
	b.fs.e.NachholenJeRunde, q.stoere = 3, nil
	b.ziel.stoere = func(was string, _ Datum) error {
		if was == "offene" {
			return errStoerung
		}
		return nil
	}
	b.schritt(10 * time.Minute)
	pruefe("Ersetzen scheitert")
	b.ziel.stoere = nil
	for range 2 { // nach dem Laden erst vorläufig, nach dem nächsten Nachladen endgültig
		b.schritt(40 * time.Minute)
		if n := b.zeilen(testTag); n != 15 {
			t.Fatalf("Leser sehen %d Zeilen", n)
		}
	}
	if g := halteJe(b.ziel.zeilen, testTag); g != "map[neuF1:3 neuF2:2 neuF3:2 neuF4:2 neuF5:2 neuF6:2 neuF7:2]" || p.Version == "neu" {
		t.Fatal(g)
	}
}

// Ein Fahrplanwechsel am offenen Tag, abgebrochen nach jeder einzelnen Änderung an den Fakten, danach ein Neustart (sechste Prüfung vom
// 25.12.2026, Befunde 67 bis 69): mit demselben Fahrplan, mit einem dritten, dessen Fahrten anders heißen, oder mit einem dritten, der
// den Tag nicht mehr kennt. Leser sehen immer einen vollständigen Tag, keine Zeile doppelt, und am Ende schließt er mit allen Halten.
func TestFahrplanwechselAbbruchUeberall(t *testing.T) {
	stellen := 0
	for _, danach := range []string{"b", "c", "ohne"} {
		for k := 0; ; k++ {
			q := &betriebsQuelle{plaene: map[string]*Fahrplan{}, versionen: []string{"a"}}
			for _, v := range []string{"a", "b", "c", "ohne"} {
				p := betriebsPlan(t, v)
				for i := range p.Fahrten {
					p.Fahrten[i].ID = v + p.Fahrten[i].ID
				}
				q.plaene[v] = p
			}
			q.plaene["ohne"].Kalender[0].Von = testTag + 1
			for _, v := range []string{"a", "b", "c"} {
				q.plaene[v].Kalender[0].Bis = testTag // nur dieser Tag
			}
			q.plaene["b"].Kalender[0].Bis, q.plaene["c"].Kalender[0].Bis = testTag+9, testTag+9
			b := neuerBetrieb(t, q, testTag, 11, testTag, nil)
			b.fs.e.BisTag, b.fs.e.SchreibStapel = testTag.String(), 3
			b.schritt(0)
			b.schritt(30 * time.Minute) // Gestern und heute laden nacheinander am Stück
			b.schritt(0)
			b.schritt(5 * time.Minute)
			if b.zeilen(testTag) != 15 || zeilenAm(b.ziel.faktenSpeicher, testTag) == 0 {
				t.Fatalf("Ausgangslage: Leser sehen %d Zeilen", b.zeilen(testTag))
			}
			q.versionen = append(q.versionen, "b")
			n, weg := 0, false
			b.ziel.abbruch = func(string) error {
				if n++; n > k {
					weg = true
					return errStoerung
				}
				return nil
			}
			for range 5 {
				b.schritt(15 * time.Minute)
			}
			b.ziel.abbruch = nil
			if !weg {
				stellen = max(stellen, k)
				break
			}
			if danach != "b" {
				b.vor(time.Duration(testTag.Basis(b.a.zone)+int64(uhr(34, 0))-b.jetzt.Unix()) * time.Second)
				q.versionen = append(q.versionen, danach)
			}
			b.neustart()
			b.fs.e.BisTag, b.fs.e.SchreibStapel = testTag.String(), 3
			for range 100 {
				b.schritt(time.Hour)
				if x := b.zeilen(testTag); x < 15 || x > 21 {
					t.Fatalf("Abbruch bei %d, danach %s: Leser sehen %d Zeilen", k, danach, x)
				}
			}
			g := halteJe(b.ziel.aktuell[testTag], testTag)
			if b.zeilen(testTag) != 21 || g != halteJe(b.ziel.zeilen, testTag) || b.ziel.stand[testTag][1] != 1 || len(b.ziel.doppelt)+len(b.ziel.weniger)+len(b.ziel.zuFrueh) > 0 {
				t.Fatalf("Abbruch bei %d, danach %s: Leser sehen %s, endgültig %s, Stand %v, doppelt %v, weniger %v", k, danach, g, halteJe(b.ziel.zeilen, testTag), b.ziel.stand[testTag], b.ziel.doppelt, b.ziel.weniger)
			}
		}
	}
	if stellen < 12 {
		t.Fatalf("nur %d Stellen geprüft", stellen)
	}
}

// Zwei, die alle Plätze der Reisen brauchen, warten nicht aufeinander, wenn die Plätze einzeln frei werden (Befund 66).
func TestAllePlaetzeOhneVerklemmung(t *testing.T) {
	x := rechenplaetze{tage: make(chan struct{}, 2), einzeln: make(chan struct{}, 1), ganz: make(chan struct{}, 1)}
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	for range 200 {
		var reisen []func()
		for range 2 {
			frei, err := belege(ctx, x.tage)
			if err != nil {
				t.Fatal(err)
			}
			reisen = append(reisen, frei)
		}
		fertig := make(chan error, 2)
		for range 2 {
			go func() {
				frei, err := x.alle(ctx)
				if err == nil {
					frei()
				}
				fertig <- err
			}()
		}
		for _, frei := range reisen {
			time.Sleep(20 * time.Microsecond)
			frei()
		}
		for range 2 {
			if err := <-fertig; err != nil {
				t.Fatal("beide warten aufeinander:", err)
			}
		}
	}
}

// Bricht das Nachladen mitten im Tag ab und scheitert auch der Tausch, liest das nächste Nachladen noch einmal ab dem alten Stand
// (Befund 71): Der Stand steigt schon mit der ersten Fahrt, die übrigen fehlten sonst bis zum nächsten Laden am Stück.
func TestNachladenHalbAbgebrochen(t *testing.T) {
	p, q := einfacheQuelle(t)
	b := neuerBetrieb(t, q, testTag, 7, testTag, nil)
	b.schritt(0)
	// Beim Scheitern kommt nur jede zweite Meldung an, hier die jüngere
	q.meldungen = []betriebsMeldung{melde(p, testTag, 1, 1, uhr(7, 4), uhr(7, 4), 9), melde(p, testTag, 0, 1, uhr(7, 5), uhr(7, 5), 3)}
	q.stoere = func(was string, _ Datum) error { return errStoerung }
	b.schritt(10 * time.Minute)
	if s := b.lage(p, testTag, 0); s != "+3" {
		t.Fatalf("F1 kam halb an: %s", s)
	}
	q.stoere = nil
	b.vor(time.Minute)
	if err := b.a.ladeNach(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s := b.lage(p, testTag, 1); s != "+9" {
		t.Fatalf("F2 nach dem nächsten Nachladen: %s", s)
	}
}

// Solange der Faktenschreiber mit einem geliehenen Fahrplan arbeitet, rechnet keine Reise und lädt kein Tag am Stück (Befund 60).
func TestGeliehenerFahrplanHaeltPlatz(t *testing.T) {
	alt, neu := betriebsPlan(t, "alt"), betriebsPlan(t, "neu")
	neu.Kalender[0].Von = testTag + 4
	q := &betriebsQuelle{plaene: map[string]*Fahrplan{"neu": neu, "alt": alt}, versionen: []string{"neu"}}
	b := neuerBetrieb(t, q, testTag+4, 12, testTag, nil)
	b.ziel.SetzeFaktenStand(context.Background(), testTag, alt.Quelle+" alt", testTag.Basis(alt.Zone)+int64(uhr(7, 0)), false, 0)
	geprueft := false
	b.ziel.stoere = func(was string, d Datum) error {
		if was == "schreiben" && d == testTag {
			geprueft = true
			if len(b.a.plaetze.einzeln) != cap(b.a.plaetze.einzeln) || len(b.a.plaetze.tage) != cap(b.a.plaetze.tage) || b.a.ganzMu.TryLock() {
				t.Error("Während der alte Fahrplan im Speicher ist, sind Plätze frei")
			}
		}
		return nil
	}
	b.schritt(0)
	if !geprueft || b.ziel.stand[testTag][1] != 1 || len(b.a.plaetze.einzeln)+len(b.a.plaetze.tage) != 0 || !b.a.ganzMu.TryLock() {
		t.Fatalf("geprüft %v, Stand %v, danach belegt %d", geprueft, b.ziel.stand[testTag], len(b.a.plaetze.einzeln)+len(b.a.plaetze.tage))
	}
}

// /health wartet nicht auf eine Zuordnung, die auf ClickHouse wartet, und hält so auch keine andere Anfrage auf (Befund 59).
func TestZustandWartetNicht(t *testing.T) {
	p, q := einfacheQuelle(t)
	b := neuerBetrieb(t, q, testTag, 12, testTag, nil)
	b.schritt(0)
	z, err := b.a.tag(context.Background(), p, testTag)
	if err != nil {
		t.Fatal(err)
	}
	s := neuerFremdStand()
	s.zuletzt.Store(&Zuordnungsstand{Fahrten: 7})
	z.fremd["fremd"] = s
	s.mu.Lock()
	defer s.mu.Unlock()
	fertig := make(chan Zustand, 1)
	go func() { fertig <- b.a.Zustand() }()
	select {
	case x := <-fertig:
		if n := len(x.Tage); n == 0 || x.Tage[n-1].Zuordnung["fremd"].Fahrten != 7 {
			t.Fatalf("%+v", x)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Zustand wartet auf die Zuordnung")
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
		b.vor(time.Minute)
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
	b.schritt(0) // nach dem ersten Nachladen
	if g := halteJe(b.ziel.zeilen, testTag+4); g != "map[F1:3 F2:2 F3:2 F4:2 F5:2 F6:2 F7:2]" || geladen != 3 {
		t.Fatalf("Heute: %s, %d-mal ein Fahrplan geladen", g, geladen)
	}
	for range 12 {
		b.schritt(5 * time.Minute)
	}
	if geladen > 8 { // eine Stunde in wachsenden Abständen: nach 0, 5, 10, 20 und 40 Minuten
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

// Lässt sich bei einem Tag, den sein früherer Fahrplan schließt, nicht feststellen, ob noch etwas ankommt, versucht er es in wachsenden
// Abständen. Er schließt, wenn er einmal vollständig lud, oder nach lueckenHoechstens, auch wenn kein anderer Tag gelingt und auch das
// Nachholen scheitert.
func TestFruehererFahrplanHatEineFrist(t *testing.T) {
	const immer = 1000 * time.Hour
	ende := 72*time.Hour + einstellungen.Vorgaben().Auskunft.VerspaetungPuffer.D() + lueckenHoechstens - 4*24*time.Hour
	for _, x := range []struct {
		kaputt     time.Duration // so lange ist es nicht festzustellen
		nachholen  bool          // gelingt
		von, bis   time.Duration // dazwischen schließt er
		hoechstens int           // so oft lädt er
	}{{0, true, 0, 5 * time.Minute, 1}, {20 * time.Hour, true, 20 * time.Hour, 26*time.Hour + 10*time.Minute, 16},
		{immer, true, ende, ende + 6*time.Hour + 10*time.Minute, 24}, {immer, false, ende, ende + 6*time.Hour + 10*time.Minute, 24}} {
		t.Run(fmt.Sprint(x.kaputt, x.nachholen), func(t *testing.T) { pruefeFristFrueherer(t, x.kaputt, x.nachholen, x.von, x.bis, x.hoechstens) })
	}
}

func pruefeFristFrueherer(t *testing.T, kaputt time.Duration, nachholen bool, von, bis time.Duration, hoechstens int) {
	alt, neu := betriebsPlan(t, "alt"), betriebsPlan(t, "neu")
	neu.Kalender[0].Von = testTag + 4
	q := &betriebsQuelle{plaene: map[string]*Fahrplan{"alt": alt, "neu": neu}, versionen: []string{"alt", "neu"}}
	q.meldungen = []betriebsMeldung{melde(alt, testTag, 8, 2, uhr(46, 0), uhr(46, 0), 9)}
	b := neuerBetrieb(t, q, testTag+4, 0, testTag, nil)
	b.fs.e.BisTag = testTag.String()
	b.ziel.SetzeFaktenStand(context.Background(), testTag, alt.Quelle+" alt", testTag.Basis(alt.Zone)+int64(uhr(12, 0)), false, 0)
	geladen, ctx, erster := 0, context.Background(), b.jetzt
	q.stoere = func(was string, d Datum) error {
		if was == "laden" && d == testTag {
			geladen++
		}
		if was == "zaehlen" && q.jetzt().Before(erster.Add(kaputt)) || was == "nachladen" && !nachholen {
			return errStoerung
		}
		return nil
	}
	if err := b.a.Aktualisiere(ctx); err != nil || b.a.p != neu {
		t.Fatal(err)
	}
	for b.ziel.stand[testTag][1] != 1 && b.jetzt.Before(erster.Add(bis+time.Hour)) {
		b.fs.Runde(ctx)
		if nach := b.jetzt.Sub(erster); nach == 12*time.Hour && kaputt > nach {
			if l := b.a.Zustand().Luecken; len(l) != 1 || !strings.Contains(l[0], testTag.String()+" hat Lücken, nächster Versuch") {
				t.Errorf("/health nennt %q", l)
			}
		}
		b.vor(5 * time.Minute)
	}
	if nach := b.jetzt.Sub(erster); nach < von || nach > bis || geladen > hoechstens {
		t.Errorf("schließt nach %s, %d-mal geladen", nach, geladen)
	}
	if s := faktenText(b.ziel.faktenSpeicher)[testTag.String()+" FB 2"]; !strings.Contains(s, " 540 ") {
		t.Errorf("Fakten %q", s)
	}
	if l := b.a.Zustand().Luecken; len(l) > 0 {
		t.Errorf("/health nennt danach noch %q", l)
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
		x := stoerung{was: []string{"laden", "laden", "nachladen", "zaehlen", "stand", "schreiben", "offene"}[r.IntN(7)]}
		x.von = basis + int64(uhr(7, 0)) + r.Int64N((tage+1)*86400)
		x.bis = x.von + r.Int64N(5*3600)
		if r.IntN(3) > 0 {
			x.tag = testTag + Datum(r.IntN(tage))
		}
		liste = append(liste, x)
	}
	b := neuerBetrieb(t, q, testTag, 7, testTag, nil)
	// Während ein Tag am Stück lädt, vergehen Minuten, und die anderen Schleifen laufen weiter
	q.waehrend = func() {
		b.vor(time.Duration(r.IntN(5)) * time.Minute)
		b.a.ladeNach(context.Background())
	}
	neu := betriebsPlan(t, "neu") // in der Hälfte der Fälle kommt mittendrin ein neuer Fahrplan mit anderen Kennungen
	neu.Kalender = p.Kalender
	for i := range neu.Fahrten {
		neu.Fahrten[i].ID = "neu" + neu.Fahrten[i].ID
	}
	q.plaene["neu"] = neu
	wechsel := basis + int64(uhr(8, 0)) + r.Int64N(2*tage*86400)
	if i := slices.IndexFunc(liste, func(x stoerung) bool { return x.was == "laden" }); i >= 0 && r.IntN(2) == 0 { // gern dann, wenn der neue Tag nicht lädt
		wechsel = liste[i].von + 1
	}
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
	b.fs.e.SchreibStapel = 1 + r.IntN(20)
	q.stoere, b.ziel.stoere = stoere, func(was string, d Datum) error {
		if was == "schreiben" && r.IntN(3) == 0 { // ein Nachladen beginnt, während endgültige Fahrten entstehen
			b.a.ladeNach(context.Background())
		}
		return stoere(was, d)
	}
	ruhig := map[Datum]int{}              // so viele Schritte ist der Tag ohne eigene Störung
	bestaetigt := map[Datum]*Zeitleiste{} // lud vor dieser Runde schon nach: erst dann wird etwas endgültig
	const schritt = 10 * time.Minute
	for b.jetzt.Unix() < basis+int64(uhr(24*(tage+2)+2, 0)) {
		if len(q.versionen) == 1 && b.jetzt.Unix() >= wechsel && b.jetzt.Unix() < basis+int64(uhr(24*tage, 0)) {
			q.versionen = append(q.versionen, "neu")
			clear(ruhig)
		}
		vorher := map[Datum]int{}
		for d := testTag; d < testTag+tage; d++ {
			vorher[d] = b.zeilen(d)
			if z := b.a.tage[d]; z != nil && z.bestaetigt.Load() {
				bestaetigt[d] = z
			}
		}
		b.schritt(schritt)
		p := b.a.p
		for d := testTag; d < testTag+tage; d++ {
			if n := b.zeilen(d); n < vorher[d] {
				t.Fatalf("%s: Der %s verliert Fakten ohne Ersatz: %d, vorher %d\n%v", b.jetzt.In(p.Zone).Format("02.01. 15:04"), d, n, vorher[d], liste)
			}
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
			if ist := zeilenAm(b.ziel.faktenSpeicher, d); alt > 70*time.Minute || frisch > schritt || ist < soll && bestaetigt[d] == z {
				t.Fatalf("%s: Der %s fällt zurück, ohne gestört zu sein: am Stück vor %s, nachgeladen vor %s, %d Zeilen statt %d\n%v", b.jetzt.In(p.Zone).Format("02.01. 15:04"), d, alt, frisch, ist, soll, liste)
			}
		}
	}
	q.stoere, q.waehrend = nil, nil
	frisch := neuerBetrieb(t, q, testTag+tage+2, 2, testTag, nil)
	for range 4 {
		frisch.schritt(0)
	}
	q.jetzt = func() time.Time { return time.Unix(0, b.uhr.Load()) }
	// Tage, die vor dem Wechsel schlossen, tragen die alten Kennungen
	ohneNeu := func(m map[string]string) map[string]string {
		x := map[string]string{}
		for k, v := range m {
			x[strings.Replace(k, " neu", " ", 1)] += v
		}
		return x
	}
	x, y := ohneNeu(faktenText(b.ziel.faktenSpeicher)), ohneNeu(faktenText(frisch.ziel.faktenSpeicher))
	if len(y) != tage*(2*6+3*3) {
		t.Fatalf("Der frische Dienst schrieb %d Zeilen", len(y))
	}
	for k, soll := range y {
		if x[k] != soll {
			t.Fatalf("%s: Betrieb %q, frisch %q\n%v", k, x[k], soll, liste)
		}
	}
	if len(x) != len(y) || len(b.ziel.doppelt)+len(b.ziel.weniger)+len(b.ziel.zuFrueh) > 0 {
		t.Fatalf("%d Zeilen statt %d, doppelt %v, weniger %v", len(x), len(y), b.ziel.doppelt, b.ziel.weniger)
	}
	for d := testTag; d < testTag+tage; d++ {
		if b.ziel.stand[d][1] != 1 || len(b.ziel.offen[d]) > 0 || b.zeilen(d) != 2*6+3*3 {
			t.Fatalf("%s: Stand %v, %d vorläufige Zeilen", d, b.ziel.stand[d], len(b.ziel.offen[d]))
		}
	}
}
