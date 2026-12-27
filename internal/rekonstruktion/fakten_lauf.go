package rekonstruktion

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/grenzen"
	"github.com/oepnvnet/server/internal/kalender"
)

// FaktenStand sagt, wie weit ein Betriebstag in ankunft steht (letzte Zeile von ankunft_lauf).
type FaktenStand struct {
	Bis           int64  // Fahrten, deren letzte Soll-Ankunft bis hier liegt, stehen in ankunft (Unix)
	Abgeschlossen bool   // alle Fahrten stehen, auch in den verdichteten Tabellen
	Fahrplan      string // Quelle und Version, mit der sie geschrieben sind
	Zeilen        uint64 // seit dem Beginn des Tages geschrieben
	Vorhanden     uint64 // so viele endgültige Zeilen des Tages stehen da
}

// Faktenziel nimmt die Zeilen von ankunft und den Stand je Tag auf (ClickHouse oder eine Fälschung in Tests).
type Faktenziel interface {
	FaktenStand(ctx context.Context, tag Datum) (FaktenStand, error)
	SchreibeFakten(ctx context.Context, zeilen [][]any) error
	SetzeFaktenStand(ctx context.Context, tag Datum, fahrplan string, bis int64, abgeschlossen bool, zeilen uint64) error

	// Ein Tag, der ganz neu entsteht: seine endgültigen Zeilen kommen erst daneben und ersetzen dann alle bisherigen. Bevor sie das
	// tun, setzt TauscheFeste hinter den Fahrplan im Stand datenbank.NeuMarke; bricht es ab, zählen sie nicht.
	BeginneFeste(ctx context.Context, tag Datum) error
	SchreibeFeste(ctx context.Context, tag Datum, zeilen [][]any) error
	TauscheFeste(ctx context.Context, tag Datum, fahrplan string, verdichten bool) error
}

// Verdichter hält die verdichteten Faktentabellen auf dem Stand von ankunft (ClickHouse): je Runde kommen nur die
// neuen Zeilen dazu, ein abweichender Tag entsteht neu.
type Verdichter interface {
	// VerdichteRunde rechnet die Zeilen der Runde runde (Wert von geschrieben) ein und prüft den Tag; ohne runde
	// (Nullzeit) prüft sie nur.
	// genau vergleicht mit ankunft FINAL (doppelte Zeilen nach einer abgebrochenen Runde).
	VerdichteRunde(ctx context.Context, tag Datum, runde time.Time, abgeschlossen, genau bool, faktor float64) (datenbank.Verdichtungsbericht, error)
	// BereinigeTag legt doppelte Zeilen eines Tages in ankunft zusammen; das braucht es auch ohne verdichtete Tabellen.
	BereinigeTag(ctx context.Context, tag Datum) error
	// AbweichendeTage liefert die Tage, an denen eine verdichtete Tabelle nicht zu ankunft passt.
	AbweichendeTage(ctx context.Context) ([]Datum, error)
}

// OffenesZiel hält den ganzen Tag, wie er jetzt bekannt ist: die endgültigen Zeilen und vorläufig die der übrigen Fahrten
// (ClickHouse). Jede Runde setzt ihn als Ganzes neu ein: beginnen, vorläufige Zeilen schreiben, tauschen. Leser sehen immer den Tag
// von vorher oder den neuen.
type OffenesZiel interface {
	BeginneOffene(ctx context.Context, tag Datum) error
	SchreibeOffene(ctx context.Context, tag Datum, zeilen [][]any) error
	TauscheOffene(ctx context.Context, tag Datum, verdichten bool) error
}

// Faktenschreiber schreibt abgeschlossene Fahrten in die Faktentabelle ankunft und hält daneben die vorläufigen Zeilen
// der übrigen Fahrten des laufenden Tages aktuell.
type Faktenschreiber struct {
	a        *Auskunft
	ziel     Faktenziel
	e        einstellungen.Editor
	gebiete  *grenzen.Gebiete
	kalender *kalender.Kalender

	mu  sync.Mutex
	ort map[string]map[int32]grenzen.Gebiet // nach Fahrplan.kennung

	neuMu        sync.Mutex
	neu          []Datum                    // zum Neuschreiben vorgemerkte Tage
	abgeglichen  bool                       // verdichtete Tabellen seit dem Start einmal mit ankunft abgeglichen
	pruefen      map[Datum]bool             // Tage, deren Runde vor dem Ende abbrach: verdichtete Tabellen prüfen
	versuche     map[Datum]versuch          // Tage, deren letzte Runde scheiterte
	fruehere     map[Datum]fruehererVersuch // Tage, die ein früherer Fahrplan schließen soll (fahrplanVon)
	gezeigt      map[Datum]uint64           // Tage mit Lücken, die Leser schon so sehen: Zeitleiste.nr
	sauber       map[Datum]bool             // Tage ohne Reste einer abgebrochenen Runde: Ihre letzte lief in diesem Dienst durch
	nachRunde    func()                     // erfährt jede Runde, die Zeilen geschrieben hat, etwa der Zwischenspeicher des Editors
	nachLoeschen func(tag string)           // erfährt jeden Tag, der neu entsteht (JJJJ-MM-TT), etwa der Zwischenspeicher des Editors
}

// BeiLoeschen meldet f jeden Tag, den der Faktenschreiber ganz neu schreibt. Aufruf vor Lauf.
func (fs *Faktenschreiber) BeiLoeschen(f func(tag string)) { fs.nachLoeschen = f }

// NachRunde ruft f nach jeder Runde auf, die Zeilen geschrieben hat. Aufruf vor Lauf.
func (fs *Faktenschreiber) NachRunde(f func()) { fs.nachRunde = f }

// SchreibeNeu merkt Tage zum Neuschreiben vor. Die nächste Runde setzt ihren Stand zurück; bis sie neu geschrieben sind, bleiben die
// alten Zeilen stehen.
func (fs *Faktenschreiber) SchreibeNeu(tage ...Datum) error {
	ab, err := time.Parse("2006-01-02", fs.e.AbTag)
	if err != nil {
		return fmt.Errorf("editor.ab_tag %q ist kein Datum: %w", fs.e.AbTag, err)
	}
	for _, t := range tage {
		if t < DatumAus(ab) {
			return fmt.Errorf("Der %s liegt vor editor.ab_tag (%s) und wird nicht geschrieben. Einen späteren Tag wählen oder editor.ab_tag vorziehen.", t, fs.e.AbTag)
		}
	}
	fs.neuMu.Lock()
	fs.neu = append(fs.neu, tage...)
	fs.neuMu.Unlock()
	return nil
}

// verwirfVorgemerkte setzt den Stand der vorgemerkten Tage zurück. Scheitert ein Tag, bleibt er vorgemerkt.
func (fs *Faktenschreiber) verwirfVorgemerkte(ctx context.Context) error {
	fs.neuMu.Lock()
	tage := fs.neu
	fs.neu = nil
	fs.neuMu.Unlock()
	var fehler []error
	for _, tag := range tage {
		if err := fs.verwirf(ctx, tag); err != nil {
			fs.neuMu.Lock()
			fs.neu = append(fs.neu, tag)
			fs.neuMu.Unlock()
			fehler = append(fehler, err)
			continue
		}
		fs.a.log.Info("Faktentabelle: Tag vorgemerkt, die folgenden Runden schreiben ihn neu", "tag", tag.String())
	}
	return errors.Join(fehler...)
}

// verwirf vermerkt im Stand eines Tages, dass seine endgültigen Zeilen nicht zählen. Der Fahrplan bleibt stehen: Kennt der geltende
// den Tag nicht mehr, entsteht er mit diesem neu.
func (fs *Faktenschreiber) verwirf(ctx context.Context, tag Datum) error {
	stand, err := fs.ziel.FaktenStand(ctx, tag)
	if err != nil || stand.Fahrplan == "" {
		return err
	}
	fs.a.vergissLuecken(tag)
	if err := fs.ziel.SetzeFaktenStand(ctx, tag, strings.TrimSuffix(stand.Fahrplan, datenbank.NeuMarke)+datenbank.NeuMarke, 1, false, stand.Zeilen); err != nil {
		return err
	}
	fs.meldeNeu(tag)
	return nil
}

func (fs *Faktenschreiber) meldeNeu(tag Datum) {
	if fs.nachLoeschen != nil {
		fs.nachLoeschen(tag.String())
	}
}

func NeuerFaktenschreiber(a *Auskunft, ziel Faktenziel, e einstellungen.Editor, g *grenzen.Gebiete, k *kalender.Kalender) *Faktenschreiber {
	return &Faktenschreiber{a: a, ziel: ziel, e: e, gebiete: g, kalender: k, ort: map[string]map[int32]grenzen.Gebiet{}}
}

// wetterVon lädt die Wetterwarnungen für einen Tag (gesendet ab editor.wetter_vorlauf vor Tagesbeginn).
// Ohne Quelle, ohne Gemeinden oder bei einem Fehler bleibt die Wetterlage leer („nicht erfasst“).
func (fs *Faktenschreiber) wetterVon(ctx context.Context, tag Datum, basis int64, spaet int32) *Wetterlage {
	wq, ok := fs.ziel.(WetterQuelle)
	if !ok || len(fs.e.WetterQuellen) == 0 || !fs.gebiete.MitGemeinden() {
		return nil
	}
	von := time.Unix(basis, 0).Add(-fs.e.WetterVorlauf.D())
	bis := time.Unix(basis+int64(spaet), 0)
	ws, err := wq.Wetterwarnungen(ctx, fs.e.WetterQuellen, fs.e.WetterDringlichkeit, von, bis)
	if err != nil {
		fs.a.log.Warn("Wetterwarnungen nicht geladen; die Spalte wetter bleibt für diese Fahrten leer, neu schreiben füllt sie nach", "tag", tag.String(), "fehler", err)
		return nil
	}
	return NeueWetterlage(ws)
}

// tagVon liefert Tagesart, Feiertag und Ferien je Gemeindeschlüssel für einen Tag, je Land einmal berechnet.
// Ohne Kalender oder ohne Gemeinden bleiben die Angaben leer („nicht erfasst“).
func (fs *Faktenschreiber) tagVon(ctx context.Context, tag Datum) func(ags string) [3]string {
	if fs.kalender == nil || !fs.gebiete.MitGemeinden() {
		return func(string) [3]string { return [3]string{} }
	}
	// Alle Länder gleich hier: Der erste Zugriff lädt das Jahr aus dem Netz, und wer die Angaben braucht, hält das Nachladen an (schreibeTag)
	merk := map[string][3]string{"": {kalender.OhneLand}}
	for _, land := range kalender.LandVonAGS {
		art, feiertag, ferien, err := fs.kalender.Tag(ctx, land, tag.Zeit())
		if err != nil {
			fs.a.log.Warn("Feiertage und Ferien nicht geladen; Tagesart bleibt für diesen Tag leer, neu schreiben füllt sie nach", "tag", tag.String(), "fehler", err)
			break
		}
		merk[land] = [3]string{art, feiertag, ferien}
	}
	return func(ags string) [3]string {
		land := ""
		if len(ags) >= 2 {
			land = kalender.LandVonAGS[ags[:2]]
		}
		return merk[land]
	}
}

// ortVon liefert Bundesland, Kreis und Gemeinde je Station, einmal je Fahrplan berechnet.
func (fs *Faktenschreiber) ortVon(p *Fahrplan) func(int32) grenzen.Gebiet {
	fs.mu.Lock()
	m := fs.ort[p.kennung()]
	if m == nil {
		m = map[int32]grenzen.Gebiet{}
		fs.ort = map[string]map[int32]grenzen.Gebiet{p.kennung(): m} // ein älterer Fahrplan fällt weg
	}
	fs.mu.Unlock()
	return func(st int32) grenzen.Gebiet {
		fs.mu.Lock()
		defer fs.mu.Unlock()
		if g, ok := m[st]; ok {
			return g
		}
		g := fs.gebiete.Bestimme(p.Halte[st].Lat, p.Halte[st].Lon)
		for _, feld := range []*string{&g.Land, &g.Kreis, &g.Gemeinde} {
			if *feld == "" {
				*feld = "unbekannt"
			}
		}
		m[st] = g
		return g
	}
}

// faktenRunde ist, was die Tage einer Runde gemeinsam haben.
type faktenRunde struct {
	p           *Fahrplan
	jetzt       time.Time
	vd          Verdichter
	verdichten  bool
	nachgeholt  int
	geschrieben bool
	fehler      map[Datum]error
}

// faktenVersuchHoechstens: So lange wartet ein Tag, dessen Runden scheitern, höchstens bis zum nächsten Versuch.
const faktenVersuchHoechstens = time.Hour

// Runde schreibt je Tag ab editor.ab_tag (bis editor.bis_tag) die Fahrten, deren Ende plus auskunft.verspaetung_puffer vorbei ist
// und die noch fehlen; die übrigen schon begonnenen Fahrten stehen bis dahin vorläufig in den offenen Tabellen. Ein Tag gilt als
// abgeschlossen, wenn seine späteste Fahrt (Fahrplan.TagesEnde) so weit vorbei ist. Tage, die erst geladen werden müssen, höchstens
// editor.nachholen_je_runde je Runde.
//
// Jeder Tag steht für sich: Scheitert einer, laufen die übrigen weiter; er kommt nach ihnen und in wachsenden Abständen wieder dran.
func (fs *Faktenschreiber) Runde(ctx context.Context) error {
	a := fs.a
	a.mu.RLock()
	p := a.p
	a.mu.RUnlock()
	if p == nil {
		return ErrNichtBereit
	}
	var fehler []error
	if err := fs.verwirfVorgemerkte(ctx); err != nil {
		fehler = append(fehler, err)
	}
	ab, err := time.ParseInLocation("2006-01-02", fs.e.AbTag, a.zone)
	if err != nil {
		return fmt.Errorf("editor.ab_tag %q ist kein Datum: %w", fs.e.AbTag, err)
	}
	r := &faktenRunde{p: p, jetzt: a.jetzt(), fehler: map[Datum]error{}}
	defer func() {
		if r.geschrieben && fs.nachRunde != nil {
			fs.nachRunde()
		}
	}()
	r.vd, r.verdichten = fs.ziel.(Verdichter)
	r.verdichten = r.verdichten && fs.e.Verdichten
	if r.verdichten {
		if err := fs.gleicheVerdichtungAb(ctx, r); err != nil { // was zu welchem Tag fehlt, ist nicht bekannt: Neue Zeilen zählten dort vielleicht doppelt
			return errors.Join(append(fehler, err)...)
		}
	}
	letzter := DatumAus(r.jetzt.In(a.zone))
	if fs.e.BisTag != "" {
		bis, err := time.ParseInLocation("2006-01-02", fs.e.BisTag, a.zone)
		if err != nil {
			return fmt.Errorf("editor.bis_tag %q ist kein Datum: %w", fs.e.BisTag, err)
		}
		letzter = min(letzter, DatumAus(bis))
	}
	var tage []Datum
	for tag := DatumAus(ab); tag <= letzter; tag++ {
		if !r.jetzt.Before(fs.versuche[tag].naechster) && !r.jetzt.Before(fs.fruehere[tag].naechster) {
			tage = append(tage, tag)
		}
	}
	slices.SortStableFunc(tage, func(x, y Datum) int { return cmp.Compare(fs.versuche[x].fehler, fs.versuche[y].fehler) })
	gelungen := false
	for _, tag := range tage {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if r.verdichten && fs.pruefen[tag] {
			continue // seine verdichteten Tabellen ließen sich gerade nicht prüfen
		}
		if err := fs.schreibeRunde(ctx, r, tag); err != nil {
			r.fehler[tag] = fmt.Errorf("Fakten für den %s: %w", tag, err)
			continue
		}
		delete(fs.versuche, tag)
		if _, da := fs.fruehere[tag]; da { // vielleicht schloss ihn inzwischen ein neuer Fahrplan
			delete(fs.fruehere, tag)
			a.nenneLuecke(tag, versuch{})
		}
		gelungen = true
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	for _, tag := range slices.Sorted(maps.Keys(r.fehler)) {
		fehler = append(fehler, r.fehler[tag])
		if gelungen { // sonst liegt es nicht am Tag, und nach der Störung sollen alle gleich wieder dran sein
			v := fs.versuche[tag]
			v.scheitert(r.jetzt, r.fehler[tag], fs.e.Schreibtakt.D(), faktenVersuchHoechstens)
			if fs.versuche == nil {
				fs.versuche = map[Datum]versuch{}
			}
			fs.versuche[tag] = v
		}
	}
	return errors.Join(fehler...)
}

// schreibeRunde schreibt die Zeilen eines Tages. Was sie dafür lädt, auch einen früheren Fahrplan, ist danach wieder frei.
func (fs *Faktenschreiber) schreibeRunde(ctx context.Context, r *faktenRunde, tag Datum) (err error) {
	a := fs.a
	stand, err := fs.ziel.FaktenStand(ctx, tag)
	if err != nil || stand.Abgeschlossen {
		return err
	}
	// Die endgültigen Zeilen zählen nicht, wenn der Tag neu entstehen soll oder das dabei abbrach, und wenn weniger da sind, als der
	// Stand sagt (eine ältere Version brach beim Ersetzen ab).
	bisher, marke := strings.CutSuffix(stand.Fahrplan, datenbank.NeuMarke)
	verworfen := marke || stand.Vorhanden < stand.Zeilen
	if stand.Fahrplan = bisher; verworfen {
		stand.Bis = 0
	}
	// ohne Fahrplan bleibt der Tag offen: Mit null Zeilen abgeschlossen fehlte er für immer, ohne dass es jemand merkt
	p := r.p
	var z *Zeitleiste
	if ohne := p.deckt(tag); ohne != nil {
		var warten bool
		var frei func()
		if p, z, frei, warten, err = fs.fahrplanVon(ctx, stand, tag, r.jetzt); err != nil || warten {
			return err
		}
		if p == nil {
			return ohne
		}
		defer frei()
		if a.e.SpeicherZurueckgeben {
			defer debug.FreeOSMemory()
		}
	}
	fahrplan := p.Quelle + " " + p.Version
	ende := tag.Basis(p.Zone) + int64(p.TagesEnde(tag)) // abgeschlossen, sobald die Fahrten dieses Tages vorbei sind
	puffer := int64(a.e.VerspaetungPuffer.D().Seconds())
	neuBis := min(r.jetzt.Unix()-puffer, ende)
	if neuBis <= stand.Bis && stand.Bis < ende { // steht ein Tag bis zum Ende, ist aber nicht abgeschlossen, fehlt noch das Verdichten
		return nil
	}
	a.mu.RLock()
	geladen := a.tage[tag]
	a.mu.RUnlock()
	if z == nil && geladen != nil && !verworfen && stand.Fahrplan == fahrplan && fs.gezeigt[tag] == geladen.nr && a.luecken(p, geladen) {
		return nil // bis er noch einmal lädt, ändert sich an ihm nichts
	}
	if geladen == nil && z == nil {
		if r.nachgeholt >= fs.e.NachholenJeRunde {
			return nil
		}
		r.nachgeholt++
	}
	k, err := fs.kontext(ctx, p, z, tag, r.jetzt)
	if err != nil {
		return err
	}
	// Ein neuer Fahrplan nennt Fahrten mit anderen Kennungen und Zeiten: An seinem Rest des Tages ständen einige doppelt und andere
	// gar nicht (19.12.2026). Der ganze Tag entsteht deshalb mit dem neuen. Ebenso, wenn die endgültigen Zeilen nicht
	// zählen.
	neu, wechsel := stand.Bis == 0 || stand.Fahrplan != fahrplan, stand.Bis > 0 && stand.Fahrplan != fahrplan
	if neu {
		if wechsel {
			a.log.Info("Neuer Fahrplan: Der noch offene Tag wird ganz neu geschrieben", "tag", tag.String(), "bisher", stand.Fahrplan, "neu", fahrplan)
		}
		stand = FaktenStand{Fahrplan: fahrplan}
	}
	ruhig := k.z.ohneNachladen(ctx, a.e.Nachladen.D(), func() { k.gescheitert = k.z.gescheitert.Load() })
	// Schloss er mit Lücken, wird aus ihm nichts Endgültiges: Zu einem Ausfall fehlt vielleicht die Rücknahme. Der Tag bleibt für die
	// Fakten offen, bis er einmal vollständig lud oder lueckenHoechstens um ist. Schließt er gerade erst, wartet er auf die nächste Runde.
	geschlossen, luecken := a.zustand(p, k.z)
	if luecken {
		defer func() {
			if err == nil {
				if fs.gezeigt == nil {
					fs.gezeigt = map[Datum]uint64{}
				}
				fs.gezeigt[tag] = k.z.nr
			}
		}()
	}
	if geschlossen = geschlossen && !luecken; !geschlossen {
		// Endgültig wird eine Fahrt nur, wenn der Tag nach ihrem Ende und dem Puffer am Stück geladen ist (Auskunft.ladeFaellige):
		// Nachgeladen fehlte ihr vielleicht eine Meldung, die später mit älterer Zeit kam. Die übrigen bleiben bis dahin vorläufig.
		// Die mit der letzten Ankunft warten, bis er geschlossen ist: So schließen die Fakten nie einen Tag, der noch nachlädt.
		neuBis = min(neuBis, k.z.geladen.Unix()-puffer, ende-1)
		// Nicht, während er nachlädt: Scheitert das, fehlt ein Teil (schreibeTag prüft es danach noch einmal).
		// Ist der Tag vorbei, schließt er gleich, mit einem Stand, bei dem nichts mehr dazukam: Bis dahin wird nichts mehr endgültig.
		if !ruhig || !k.z.bestaetigt.Load() || neuBis < stand.Bis || a.vorbei(p, tag) {
			neuBis = stand.Bis
		}
	}
	// Reihenfolge: endgültige Zeilen, verdichtete, der ganze Tag für die Leser, zuletzt der Stand. Was davor abbricht, holt die nächste
	// Runde nach; die Leser behalten so lange den Tag von vorher. Erst mit dem Stand merkt sich der Editor Antworten für länger.
	fertig := geschlossen && neuBis >= ende
	var n uint64
	switch {
	case neu:
		if n, err = fs.beginneTag(ctx, r, k, fahrplan, neuBis); err != nil {
			return err
		}
		if wechsel {
			fs.meldeNeu(tag)
		}
	case neuBis > stand.Bis || stand.Bis >= ende:
		if n, err = fs.setzeTagFort(ctx, r, k, stand.Bis, neuBis, fertig); err != nil {
			fs.merkePruefen(tag)
			return err
		}
	case !fs.sauber[tag]:
		// Nach einem Start oder Fehler stehen vielleicht endgültige Zeilen einer Runde da, die vor ihrem Stand abbrach. Bis die nächste
		// sie ersetzt, behalten die Leser den Tag von vorher: Hier zählten diese Fahrten auch als vorläufige.
		return nil
	default:
		return fs.zeigeTag(ctx, r, k, stand.Bis)
	}
	// fertig erst hier: Dann stimmen auch die verdichteten Tabellen, und die Leser sehen den ganzen Tag (neuaufbau.sh tauscht danach)
	if err = fs.zeigeTag(ctx, r, k, neuBis); err == nil {
		err = fs.ziel.SetzeFaktenStand(ctx, tag, fahrplan, neuBis, fertig, stand.Zeilen+n)
	}
	if err != nil {
		if delete(fs.sauber, tag); !neu { // endgültige Zeilen, von denen der Stand nichts weiß
			fs.merkePruefen(tag)
		}
		return err
	}
	if delete(fs.gezeigt, tag); fertig && !k.z.endgueltig.Load() {
		a.log.Warn("Die Fakten eines Tages sind fertig, aber vielleicht mit Lücken: Drei Tage lang lud seine Echtzeit nie, ohne dass etwas dazukam. Ist der Grund behoben, schreibt fakten-neu ihn neu", "tag", tag.String())
	}
	if n > 0 || fertig {
		a.log.Info("Faktentabelle geschrieben", "tag", tag.String(), "zeilen", n, "abgeschlossen", fertig)
	}
	return nil
}

// beginneTag schreibt alle endgültigen Fahrten eines Tages bis bis daneben und ersetzt damit, was von ihm da ist.
func (fs *Faktenschreiber) beginneTag(ctx context.Context, r *faktenRunde, k *faktenKontext, fahrplan string, bis int64) (uint64, error) {
	if err := fs.ziel.BeginneFeste(ctx, k.tag); err != nil {
		return 0, err
	}
	n, err := fs.schreibeTag(ctx, k, 0, bis, func(z [][]any) error { return fs.ziel.SchreibeFeste(ctx, k.tag, z) })
	if err != nil {
		return 0, err
	}
	if err := fs.ziel.TauscheFeste(ctx, k.tag, fahrplan, r.verdichten); err != nil {
		return 0, err
	}
	delete(fs.pruefen, k.tag) // was eine frühere Runde offen ließ, ist ersetzt
	fs.merkeSauber(k.tag)
	r.geschrieben = true
	return n, nil
}

// setzeTagFort hängt die Fahrten an, die seit der letzten Runde endgültig sind, und rechnet sie in die verdichteten Tabellen ein.
func (fs *Faktenschreiber) setzeTagFort(ctx context.Context, r *faktenRunde, k *faktenKontext, von, bis int64, fertig bool) (uint64, error) {
	n, err := fs.schreibeTag(ctx, k, von, bis, func(z [][]any) error { return fs.ziel.SchreibeFakten(ctx, z) })
	if err != nil {
		return n, err
	}
	if !r.verdichten && r.vd != nil && n > 0 && !fs.sauber[k.tag] { // Fahrten einer abgebrochenen Runde stehen vielleicht schon da
		if err := r.vd.BereinigeTag(ctx, k.tag); err != nil {
			return n, err
		}
	}
	if r.verdichten && (n > 0 || fertig) {
		runde := r.jetzt
		if n == 0 {
			runde = time.Time{} // nichts Neues, der abgeschlossene Tag wird nur zusammengefasst
		}
		// die erste Runde mit Zeilen nach dem Start oder einem Fehler kann Fahrten der abgebrochenen noch einmal
		// geschrieben haben: genau prüfen
		if err := fs.verdichte(ctx, r.vd, k.tag, runde, fertig, n > 0 && !fs.sauber[k.tag]); err != nil {
			return n, err
		}
	}
	fs.merkeSauber(k.tag) // auch ohne Zeilen: Eine abgebrochene Runde reichte nie weiter als diese
	return n, nil
}

func (fs *Faktenschreiber) merkeSauber(tag Datum) {
	if fs.sauber == nil {
		fs.sauber = map[Datum]bool{}
	}
	fs.sauber[tag] = true
}

// zeigeTag setzt den ganzen Tag für die Leser neu ein: die endgültigen Fahrten bis bis und vorläufig alle, die begonnen haben und
// deren letzte Soll-Ankunft danach liegt, mit den Halten, deren Soll-Zeit schon erreicht ist. Ein verspäteter Halt zählt so mit
// der gemeldeten Prognose, sobald er fällig war; ohne ihn sähen die letzten Minuten zu pünktlich aus.
func (fs *Faktenschreiber) zeigeTag(ctx context.Context, r *faktenRunde, k *faktenKontext, bis int64) error {
	ziel, ok := fs.ziel.(OffenesZiel)
	if !ok {
		return nil
	}
	start, jetzt := time.Now(), k.jetzt.Unix()
	if err := ziel.BeginneOffene(ctx, k.tag); err != nil {
		return err
	}
	offen := *k
	offen.bisSoll = jetzt
	fahrten := fs.fahrten(k, func(erste, letzte int64) bool { return erste <= jetzt && letzte > bis })
	n, err := fs.schreibe(ctx, &offen, fahrten, k.tag.Basis(k.p.Zone), min(fs.e.SchreibStapel, offenerStapel), func(lies func()) error { lies(); return nil }, func(z [][]any) error { return ziel.SchreibeOffene(ctx, k.tag, z) })
	if err != nil {
		return err
	}
	if err := ziel.TauscheOffene(ctx, k.tag, r.verdichten); err != nil {
		return err
	}
	r.geschrieben = true
	fs.a.log.Info("Vorläufige Fakten geschrieben", "tag", k.tag.String(), "zeilen", n, "sekunden", time.Since(start).Seconds())
	return nil
}

// frueherNach: So lange nach Beginn eines Betriebstags sind seine Fahrten vorbei (sie beginnen höchstens 48 Stunden danach,
// auskunft.sollzeit_spaetester_beginn). Dann schließt ihn der Fahrplan, mit dem er begann.
const frueherNach = 72 * time.Hour

// fruehererVersuch zählt die Versuche, einen Tag mit seinem früheren Fahrplan zu schließen; seit: der erste.
type fruehererVersuch struct {
	versuch
	seit time.Time
}

// fahrplanVon liefert für einen offenen Tag, den der geltende Fahrplan nicht mehr kennt, den, mit dem er begann, und seine
// Echtzeit: Kommt ein Fahrplan, der erst später gilt, blieben seine vorläufigen Zeilen sonst für immer stehen. Er lädt, wenn alle
// Fahrten vorbei sind, und schließt den Tag in einer Runde, denn zwei Fahrpläne zugleich brauchen rund ein Gigabyte mehr; bis dahin
// gelten die vorläufigen Zeilen (warten). frei gibt ihn wieder her. Hat der Tag noch keinen Stand, gibt es nichts zu schließen (p nil).
//
// Der Tag bleibt nicht im Speicher. Wann der erste Versuch war und wann der nächste dran ist, steht darum hier (fruehere), auch wenn
// sonst kein Tag gelingt: Jeder Versuch hält die Reisen und das Laden am Stück an. auskunft.echtzeit_abschluss_frist gilt wie sonst,
// ebenso lueckenHoechstens: Bis dahin bleibt der Tag nach der Frist offen und versucht es noch einige Male am Tag.
func (fs *Faktenschreiber) fahrplanVon(ctx context.Context, stand FaktenStand, tag Datum, jetzt time.Time) (p *Fahrplan, z *Zeitleiste, frei func(), warten bool, err error) {
	version, ok := strings.CutPrefix(stand.Fahrplan, fs.a.e.FahrplanQuelle+" ")
	if !ok {
		return nil, nil, nil, false, nil
	}
	vorbei := time.Unix(tag.Basis(fs.a.zone), 0).Add(frueherNach + fs.a.e.VerspaetungPuffer.D())
	if jetzt.Before(vorbei) {
		return nil, nil, nil, true, nil
	}
	v, da := fs.fruehere[tag]
	if !da {
		v.seit = jetzt
	}
	frist := v.fehler > 0 && !jetzt.Before(v.seit.Add(fs.a.e.EchtzeitAbschlussFrist.D()))
	defer func() {
		if err == nil {
			fs.a.nenneLuecke(tag, versuch{})
		} else if ctx.Err() == nil {
			hoechstens := faktenVersuchHoechstens
			if frist {
				hoechstens = lueckenVersuchHoechstens
			}
			if v.scheitert(jetzt, err, fs.e.Schreibtakt.D(), hoechstens); frist {
				fs.a.nenneLuecke(tag, v.versuch)
			}
			if fs.fruehere == nil {
				fs.fruehere = map[Datum]fruehererVersuch{}
			}
			fs.fruehere[tag] = v
		}
	}()
	hinnehmen := frist && !jetzt.Before(vorbei.Add(lueckenHoechstens))
	if p, z, frei, err = fs.a.ladeFrueheren(ctx, version, tag, hinnehmen); err != nil {
		return nil, nil, nil, false, fmt.Errorf("Er begann mit dem Fahrplan %s, der sich nicht laden lässt: %w", stand.Fahrplan, err)
	}
	if err := p.deckt(tag); err != nil {
		frei()
		return nil, nil, nil, false, err
	}
	fs.a.log.Info("Ein offener Tag kommt im geltenden Fahrplan nicht vor; der Fahrplan, mit dem er begann, schließt ihn", "tag", tag.String(), "fahrplan", stand.Fahrplan)
	return p, z, frei, false, nil
}

// gleicheVerdichtungAb prüft beim ersten Lauf nach dem Start alle Tage, danach die Tage abgebrochener Runden, und
// baut abweichende verdichtete Tabellen neu (erster Start, Abbruch zwischen ankunft und Verdichtung, neue Tabelle).
// Ein Tag, der dabei scheitert, bleibt in fs.pruefen und steht in r.fehler; einen Fehler gibt es nur, wenn die Tage unbekannt sind.
func (fs *Faktenschreiber) gleicheVerdichtungAb(ctx context.Context, r *faktenRunde) error {
	if !fs.abgeglichen {
		tage, err := r.vd.AbweichendeTage(ctx)
		if err != nil {
			return err
		}
		for _, tag := range tage {
			fs.merkePruefen(tag)
		}
		fs.abgeglichen = true
	}
	for _, tag := range slices.Sorted(maps.Keys(fs.pruefen)) {
		if r.jetzt.Before(fs.versuche[tag].naechster) {
			continue
		}
		if err := fs.verdichte(ctx, r.vd, tag, time.Time{}, false, false); err != nil {
			r.fehler[tag] = fmt.Errorf("Verdichtete Tabellen für den %s: %w", tag, err)
			continue
		}
		delete(fs.pruefen, tag)
	}
	return nil
}

// verdichte rechnet eine Runde ein (oder prüft nur, ohne runde) und meldet, was geschah.
func (fs *Faktenschreiber) verdichte(ctx context.Context, vd Verdichter, tag Datum, runde time.Time, abgeschlossen, genau bool) error {
	start := time.Now()
	b, err := vd.VerdichteRunde(ctx, tag, runde, abgeschlossen, genau, fs.e.VerdichtenZusammenfassen)
	if err != nil {
		return err
	}
	if b.Doppelte {
		fs.a.log.Warn("Faktentabelle: doppelte Zeilen in ankunft zusammengelegt (abgebrochene Runde)", "tag", tag.String())
	}
	if len(b.NeuGebaut) > 0 {
		fs.a.log.Info("Faktentabelle verdichtet", "tag", tag.String(), "neu_gebaut", b.NeuGebaut, "sekunden", time.Since(start).Seconds())
	} else if !runde.IsZero() || len(b.Zusammengefasst) > 0 {
		fs.a.log.Debug("Faktentabelle verdichtet", "tag", tag.String(), "zusammengefasst", b.Zusammengefasst, "sekunden", time.Since(start).Seconds())
	}
	return nil
}

func (fs *Faktenschreiber) merkePruefen(tag Datum) {
	delete(fs.sauber, tag)
	if fs.pruefen == nil {
		fs.pruefen = map[Datum]bool{}
	}
	fs.pruefen[tag] = true
}

// kontext stellt zusammen, was die Zeilen eines Tages brauchen.
// z ist die Echtzeit des Tages, nil: die der Auskunft.
func (fs *Faktenschreiber) kontext(ctx context.Context, p *Fahrplan, z *Zeitleiste, tag Datum, jetzt time.Time) (*faktenKontext, error) {
	if z == nil {
		var err error
		if z, err = fs.a.ganzerTag(ctx, p, tag); err != nil {
			return nil, err
		}
		if z.ohneEchtzeit > 0 {
			return nil, fmt.Errorf("Der Tagesdatei fehlt die Echtzeit von %d Fahrten, und sie ließ sich nicht ersetzen.", z.ohneEchtzeit)
		}
	}
	_, spaet := p.Zeitraum()
	return &faktenKontext{p: p, z: z, tag: tag, zone: fs.a.zone, ort: fs.ortVon(p), namen: fs.a.benenneStationen(p), kalender: fs.tagVon(ctx, tag),
		wetter:   fs.wetterVon(ctx, tag, tag.Basis(p.Zone), spaet),
		schwelle: int16(fs.e.VorlaufSchwelle.D().Seconds()), jetzt: jetzt, quelle: fs.a.e.FahrplanQuelle}, nil
}

// fahrten liefert die Fahrten des Tages, deren erste Abfahrt und letzte Ankunft (Soll, Unix) passt annimmt.
func (fs *Faktenschreiber) fahrten(k *faktenKontext, passt func(erste, letzte int64) bool) []int32 {
	basis := k.tag.Basis(k.p.Zone)
	var fahrten []int32
	for _, f := range k.p.Aktiv(k.tag) {
		if erste, letzte := k.p.Spanne(f); passt(basis+int64(erste), basis+int64(letzte)) {
			fahrten = append(fahrten, f)
		}
	}
	slices.Sort(fahrten)
	return fahrten
}

// schreibeTag gibt die endgültigen Zeilen der Fahrten, deren letzte Soll-Ankunft in (von, bis] liegt, an ab.
// Gelesen wird stapelweise und nur zwischen zwei ganzen Abrufen: Mitten in einem kennt eine Fahrt vielleicht ihre Verspätung schon und
// ihren Ausfall noch nicht. Scheitert inzwischen ein Nachladen, endet es mit einem Fehler: Von ihm kam nur ein Teil an. Das entscheidet
// sich am Ende, wenn keins mehr läuft oder vorgemerkt ist; vor jedem Stapel spart die Frage nur Arbeit.
func (fs *Faktenschreiber) schreibeTag(ctx context.Context, k *faktenKontext, von, bis int64, ab func([][]any) error) (uint64, error) {
	fahrten := fs.fahrten(k, func(_, letzte int64) bool { return letzte > von && letzte <= bis })
	wenn := func(warte func(context.Context, time.Duration, func()) bool, lies func()) error {
		ganz := false
		warte(ctx, fs.a.e.Nachladen.D(), func() {
			if ganz = k.z.gescheitert.Load() == k.gescheitert; ganz {
				lies()
			}
		})
		if err := ctx.Err(); err != nil {
			return err
		}
		if !ganz {
			return errors.New("Während die endgültigen Fahrten entstanden, lud die Echtzeit nicht vollständig nach. Die nächste Runde schreibt sie noch einmal.")
		}
		return nil
	}
	n, err := fs.schreibe(ctx, k, fahrten, k.tag.Basis(k.p.Zone), fs.e.SchreibStapel, func(lies func()) error { return wenn(k.z.zwischenAbrufen, lies) }, ab)
	if err != nil || n == 0 {
		return n, err
	}
	return n, wenn(k.z.ohneNachladen, func() {})
}

// offenerStapel: höchstens so viele vorläufige Zeilen hält eine Runde zugleich. Zwischen den Runden der vollsten Stunde
// (3,5 Mio. Zeilen alle fünf Minuten) belegten 100.000 Zeilen am Stück rund 250 MB, 25.000 rund 50 MB (24.12.2026).
const offenerStapel = 25_000

// schreibe gibt die Zeilen der Fahrten in Stapeln an ab und liefert ihre Zahl. Jeden Stapel liest es in einem Aufruf von lesen, das
// schreiben liegt dazwischen.
func (fs *Faktenschreiber) schreibe(ctx context.Context, k *faktenKontext, fahrten []int32, basis int64, groesse int, lesen func(lies func()) error, ab func([][]any) error) (uint64, error) {
	var stapel [][]any
	var n uint64
	var l Lage
	for len(fahrten) > 0 {
		stapel = stapel[:0]
		if err := lesen(func() {
			for len(fahrten) > 0 && len(stapel) < groesse {
				k.z.Lage(k.p, fahrten[0], basis, Ist, &l)
				stapel, fahrten = append(stapel, k.zeilen(fahrten[0], &l)...), fahrten[1:]
			}
		}); err != nil {
			return n, err
		}
		if len(stapel) == 0 {
			break
		}
		if err := ab(stapel); err != nil {
			return n, err
		}
		n += uint64(len(stapel))
		if err := ctx.Err(); err != nil {
			return n, err
		}
	}
	return n, nil
}

// Lauf führt Runde im Takt editor.schreibtakt aus, bis ctx endet.
func (fs *Faktenschreiber) Lauf(ctx context.Context) {
	for ctx.Err() == nil {
		warte := fs.e.Schreibtakt.D()
		if err := fs.Runde(ctx); errors.Is(err, ErrNichtBereit) {
			warte = fs.a.e.Nachladen.D() // Fahrplan lädt noch: bald erneut
		} else if err != nil && ctx.Err() == nil {
			fs.a.log.Error("Faktentabelle: Runde fehlgeschlagen; neuer Versuch nach editor.schreibtakt", "fehler", err)
		}
		t := time.NewTimer(warte)
		select {
		case <-ctx.Done():
		case <-t.C:
		}
		t.Stop()
	}
}

// --- ClickHouse ---

var abfrageFaktenStand = datenbank.Benenne("fakten_stand")

func (q CHQuelle) FaktenStand(ctx context.Context, tag Datum) (FaktenStand, error) {
	var s FaktenStand
	rows, err := q.CH.Zeilen(ctx, abfrageFaktenStand, `SELECT toInt64(toUnixTimestamp(argMax(bis, geschrieben))), argMax(abgeschlossen, geschrieben) = 1,
		argMax(fahrplan, geschrieben), argMax(zeilen, geschrieben), assumeNotNull((SELECT count() FROM ankunft WHERE tag = ?)) FROM ankunft_lauf WHERE tag = ? GROUP BY tag`, tag.Zeit(), tag.Zeit())
	if err != nil {
		return s, fmt.Errorf("Stand der Faktentabelle für den %s lässt sich nicht lesen: %w", tag, err)
	}
	defer rows.Close()
	if !rows.Next() {
		return s, rows.Err()
	}
	if err := rows.Scan(&s.Bis, &s.Abgeschlossen, &s.Fahrplan, &s.Zeilen, &s.Vorhanden); err != nil {
		return s, fmt.Errorf("Stand der Faktentabelle für den %s ist nicht lesbar: %w", tag, err)
	}
	return s, nil
}

func (q CHQuelle) VerdichteRunde(ctx context.Context, tag Datum, runde time.Time, abgeschlossen, genau bool, faktor float64) (datenbank.Verdichtungsbericht, error) {
	return q.CH.VerdichteRunde(ctx, tag.Zeit(), runde, abgeschlossen, genau, faktor)
}

func (q CHQuelle) BereinigeTag(ctx context.Context, tag Datum) error {
	return q.CH.BereinigeTag(ctx, tag.Zeit())
}

func (q CHQuelle) AbweichendeTage(ctx context.Context) ([]Datum, error) {
	t, err := q.CH.AbweichendeTage(ctx)
	tage := make([]Datum, len(t))
	for i, x := range t {
		tage[i] = DatumAus(x)
	}
	return tage, err
}

func (q CHQuelle) SchreibeFakten(ctx context.Context, zeilen [][]any) error {
	return q.CH.Schreibe(ctx, "ankunft", zeilen)
}

func (q CHQuelle) SetzeFaktenStand(ctx context.Context, tag Datum, fahrplan string, bis int64, abgeschlossen bool, zeilen uint64) error {
	return q.CH.SetzeAnkunftStand(ctx, tag.Zeit(), fahrplan, time.Unix(bis, 0), abgeschlossen, zeilen)
}

func (q CHQuelle) BeginneOffene(ctx context.Context, tag Datum) error {
	return q.CH.BeginneOffene(ctx, tag.Zeit())
}

func (q CHQuelle) SchreibeOffene(ctx context.Context, tag Datum, zeilen [][]any) error {
	return q.CH.SchreibeOffene(ctx, tag.Zeit(), zeilen)
}

func (q CHQuelle) TauscheOffene(ctx context.Context, tag Datum, verdichten bool) error {
	return q.CH.TauscheOffene(ctx, tag.Zeit(), verdichten)
}

func (q CHQuelle) BeginneFeste(ctx context.Context, tag Datum) error {
	return q.CH.BeginneFeste(ctx, tag.Zeit())
}

func (q CHQuelle) SchreibeFeste(ctx context.Context, tag Datum, zeilen [][]any) error {
	return q.CH.SchreibeFeste(ctx, tag.Zeit(), zeilen)
}

func (q CHQuelle) TauscheFeste(ctx context.Context, tag Datum, fahrplan string, verdichten bool) error {
	return q.CH.TauscheFeste(ctx, tag.Zeit(), fahrplan, verdichten)
}
