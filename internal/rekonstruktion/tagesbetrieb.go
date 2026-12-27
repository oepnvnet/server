package rekonstruktion

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"
	"sync"
	"time"
)

// Jeder Tag steht für sich. Ein Tag, der sich nicht laden lässt, leer ist oder keinen Fahrplan hat, hält keinen anderen auf: Er
// behält seinen letzten guten Stand, lädt weiter jede Minute nach und versucht es in wachsenden Abständen wieder, die anderen
// zuerst. Dafür laufen drei Dinge getrennt (Lauf): das Nachladen aller offenen Tage (ladeNach, je Tag nebeneinander), das Laden
// am Stück (ladeFaellige, einer nach dem anderen) und Fahrplan und Vorladen.
//
// Offen ist ein Tag, bis seine letzte Fahrt und auskunft.verspaetung_puffer vorbei sind, mindestens bis zum Ende des Folgetags:
// Fernbusse fahren bis 68:55. Dann lädt er am Stück, bis dabei keine Zeile für ihn dazukommt, und schließt (beobachte): Mehr sähe auch
// ein frischer Dienst nicht. Gelingt das bis auskunft.echtzeit_abschluss_frist nicht, schließt er mit dem, was er hat.
//
// Vollständig ist ein Tag nur nach einem Laden am Stück, bei dem nichts dazukam. Nachholen ersetzt das nicht: Es behält, wie das Laden
// fremde Fahrten, Halte und alte Kennungen zugeordnet hat. Ein Tag, der ohne das schließt, hat Lücken (luecken): Vielleicht fehlt zu einem
// Ausfall die Rücknahme. Besucher sehen ihn so, aber seine Fakten bleiben vorläufig, und er lädt nach den offenen Tagen in wachsenden
// Abständen weiter am Stück. Nach lueckenHoechstens gilt er, wie er ist.

// versuch zählt, wie oft etwas hintereinander scheiterte, und nennt den nächsten Zeitpunkt dafür.
type versuch struct {
	fehler    int
	naechster time.Time
	text      string
}

// scheitert vermerkt einen Fehler. Der nächste Versuch darf gleich folgen, danach verdoppelt sich der Abstand bis hoechstens.
func (v *versuch) scheitert(jetzt time.Time, err error, takt, hoechstens time.Duration) {
	v.fehler++
	v.text, v.naechster = err.Error(), jetzt
	if v.fehler > 1 {
		v.naechster = jetzt.Add(min(takt<<min(v.fehler-2, 16), hoechstens))
	}
}

// Was an einem Tag für sich scheitern kann.
const (
	tagErstesLaden = iota // der Tag kommt neu in den Speicher (tag)
	tagNachladen
	tagAmStueck
	tagLuecken // am Stück, nachdem er mit Lücken schloss
)

const (
	// lueckenVersuchHoechstens: So lange wartet ein Tag mit Lücken höchstens auf den nächsten Versuch. Einer liest ihn ganz, 20 bis 40 s.
	lueckenVersuchHoechstens = 6 * time.Hour
	// lueckenHoechstens: So lange nach seinem Ende (vorbeiAb) nehmen die Fakten einen Tag hin, der nie ganz lud.
	lueckenHoechstens = 3 * 24 * time.Hour
)

// zustand meldet, ob der Tag geschlossen ist, und wenn ja, ob er noch darauf wartet, einmal vollständig zu laden. Beides stammt aus
// demselben Blick: Schließt er gerade, gilt er noch als offen. Fehlt einem Tag aus seiner Datei Echtzeit, zählt das nicht als Lücke: Den
// lädt ganzerTag neu.
func (a *Auskunft) zustand(p *Fahrplan, z *Zeitleiste) (zu, luecken bool) {
	zu = z.Abgeschlossen()
	wartet := a.jetzt().Before(a.vorbeiAb(p, z.Datum).Add(lueckenHoechstens))
	return zu, zu && wartet && !z.endgueltig.Load() && !z.ohnePlan && z.ohneEchtzeit == 0
}

func (a *Auskunft) luecken(p *Fahrplan, z *Zeitleiste) bool {
	_, luecken := a.zustand(p, z)
	return luecken
}

// MitLuecken meldet für die Auswertungen, ob der Tag (JJJJ-MM-TT) geschlossen ist und noch darauf wartet, einmal vollständig zu laden.
func (a *Auskunft) MitLuecken(tag string) bool {
	t, err := time.Parse(time.DateOnly, tag)
	if err != nil {
		return false
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	d := DatumAus(t)
	z := a.tage[d]
	return a.fruehereLuecken[d].fehler > 0 || z != nil && a.luecken(a.p, z)
}

// nenneLuecke merkt für /health, woran ein Tag mit früherem Fahrplan scheitert, der nicht im Speicher bleibt; ohne Fehlversuch: nichts mehr.
func (a *Auskunft) nenneLuecke(d Datum, v versuch) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if v.fehler == 0 {
		delete(a.fruehereLuecken, d)
		return
	}
	if a.fruehereLuecken == nil {
		a.fruehereLuecken = map[Datum]versuch{}
	}
	a.fruehereLuecken[d] = v
}

// tageMitLuecken liefert die Tage im Speicher, die noch einmal ganz laden sollen.
func (a *Auskunft) tageMitLuecken() []*Zeitleiste {
	a.mu.RLock()
	defer a.mu.RUnlock()
	var tage []*Zeitleiste
	for _, z := range a.tage {
		if a.luecken(a.p, z) {
			tage = append(tage, z)
		}
	}
	return tage
}

// vergissLuecken nimmt einen Tag, der mit Lücken schloss, aus dem Speicher; wer ihn braucht, lädt ihn neu.
func (a *Auskunft) vergissLuecken(d Datum) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if z := a.tage[d]; z != nil && z.Abgeschlossen() && !z.endgueltig.Load() {
		delete(a.tage, d)
		delete(a.genutzt, d)
	}
}

// erstesLadenHoechstens: So lange wartet ein Tag, der sich mehrmals nicht laden ließ, höchstens auf den nächsten Versuch.
const erstesLadenHoechstens = 5 * time.Minute

type tagSache struct {
	d   Datum
	was int
}

// stand liefert die Fehlversuche einer Sache; der leere Wert heißt: keine.
func (a *Auskunft) stand(d Datum, was int) versuch {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.versuche[tagSache{d, was}]
}

// scheitert vermerkt einen Fehlversuch. Nachladen läuft je Tag nebeneinander und hält niemanden auf: Es versucht es jede Minute
// wieder, damit die Tafel gleich nach einer Störung stimmt. Auch ein Tag, der noch ganz fehlt, wartet nicht lange.
func (a *Auskunft) scheitert(d Datum, was int, err error) {
	hoechstens := [...]time.Duration{tagErstesLaden: erstesLadenHoechstens, tagNachladen: 0, tagAmStueck: a.e.EchtzeitGanzTakt.D(), tagLuecken: lueckenVersuchHoechstens}[was]
	a.mu.Lock()
	defer a.mu.Unlock()
	v := a.versuche[tagSache{d, was}]
	v.scheitert(a.jetzt(), err, a.e.Nachladen.D(), hoechstens)
	a.versuche[tagSache{d, was}] = v
}

func (a *Auskunft) gelingt(d Datum, was int) {
	a.mu.Lock()
	delete(a.versuche, tagSache{d, was})
	a.mu.Unlock()
}

// vorbeiAb liefert, ab wann der Tag d schließen darf: Seine Fahrten samt auskunft.verspaetung_puffer sind vorbei, und der Folgetag ist
// zu Ende, je nachdem, was später ist. Nur ein Laden am Stück, das danach beginnt, zählt für das Schließen.
func (a *Auskunft) vorbeiAb(p *Fahrplan, d Datum) time.Time {
	fahrten := time.Unix(d.Basis(p.Zone)+int64(p.TagesEnde(d)), 0).Add(a.e.VerspaetungPuffer.D())
	j, m, t := (d + 2).Zeit().Date()
	if folgetag := time.Date(j, m, t, 0, 0, 0, 0, a.zone); folgetag.After(fahrten) {
		return folgetag
	}
	return fahrten
}

func (a *Auskunft) vorbei(p *Fahrplan, d Datum) bool { return !a.jetzt().Before(a.vorbeiAb(p, d)) }

// tagZu meldet, ob sich die Echtzeit des Tages d und aller davor nicht mehr ändert. Ein Tag, dessen letztes Laden am Stück
// scheitert, ist noch offen, auch wenn seine Zeit vorbei ist.
func (a *Auskunft) tagZu(d Datum) bool {
	p, offen := a.offeneTage()
	if slices.ContainsFunc(offen, func(z *Zeitleiste) bool { return z.Datum <= d }) {
		return false
	}
	if p == nil {
		return d < DatumAus(a.jetzt().In(a.zone))-1
	}
	if _, spaet := p.Zeitraum(); a.jetzt().Unix() >= d.Basis(p.Zone)+int64(max(spaet, uhrFolgetag))+int64(a.e.VerspaetungPuffer.D().Seconds()) {
		return true // ohne die Fahrten des Tages zu suchen: Anfragen nennen beliebige Tage
	}
	return a.vorbei(p, d)
}

const uhrFolgetag = 49 * 3600 // Sekunden ab Beginn eines Tages, nach denen auch der Folgetag vorbei ist, mit Zeitumstellung

// offeneTage liefert die Tage im Speicher, die noch nicht abgeschlossen sind, der jüngste zuerst.
func (a *Auskunft) offeneTage() (*Fahrplan, []*Zeitleiste) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	var offen []*Zeitleiste
	for _, z := range a.tage {
		if !z.Abgeschlossen() {
			offen = append(offen, z)
		}
	}
	slices.SortFunc(offen, func(x, y *Zeitleiste) int { return cmp.Compare(y.Datum, x.Datum) })
	return a.p, offen
}

// ladeEchtzeit lädt neue Echtzeit in z, höchstens auskunft.tag_laden_zeitlimit lang. Ein Absturz dabei ist ein Fehler dieses Tages.
func (a *Auskunft) ladeEchtzeit(ctx context.Context, p *Fahrplan, z *Zeitleiste) (err error) {
	defer func() {
		if r := recover(); r != nil {
			a.log.Error("Laden der Echtzeit eines Tages abgestürzt", "tag", z.Datum.String(), "fehler", r, "stapel", string(debug.Stack()))
			err = fmt.Errorf("interner Fehler: %v", r)
		}
	}()
	ctx, stop := context.WithTimeout(ctx, a.e.TagLadenZeitlimit.D())
	defer stop()
	return a.q.LadeEchtzeit(ctx, p, z, a.echtzeit)
}

// ladeNach lädt neue Echtzeit aller offenen Tage, jeden für sich. Es wartet höchstens auskunft.nachladen auf sie: Ein Tag, dessen
// Abfrage hängt, lädt im Hintergrund weiter und fehlt so lange in den nächsten Durchläufen.
func (a *Auskunft) ladeNach(ctx context.Context) error {
	p, offen := a.offeneTage()
	fertig := make(chan error, len(offen))
	n := 0
	for _, z := range offen {
		if !z.laden.TryLock() {
			continue
		}
		lauf, stop := context.WithCancelCause(ctx)
		z.nachStop.Store(&stop) // vor dem Blick auf abgeloest: ladeGanz setzt es und bricht dann ab
		if z.Abgeschlossen() || z.abgeloest.Load() {
			stop(nil)
			z.laden.Unlock()
			continue
		}
		n++
		go func() {
			defer stop(nil)
			z.abruf.Lock()
			beginn, ab := a.jetzt(), z.staende()
			err := a.ladeEchtzeit(lauf, p, z)
			if err != nil { // ein Teil kam vielleicht an: Das nächste Mal liest noch einmal ab demselben Stand
				z.setzeZurueck(ab)
				z.gescheitert.Add(1)
				z.bestaetigt.Store(false) // Fehlt etwas, wird nichts endgültig, und der Tag schließt nicht
			} else if z.nochNach == 0 {
				z.setzeZurueck(nil)
			} else { // das nächste Nachladen liest noch einmal ab dort: Was dieses verpasste, kann älter sein, als es schon kennt
				z.setzeZurueck(ab)
			}
			if errors.Is(context.Cause(lauf), errAbgeloest) {
				err = nil // der neue Tag holt alles nach, was dieser gelesen hätte
			} else if err == nil {
				z.bestaetigt.Store(z.nochNach == 0)
				z.nochNach = max(0, z.nochNach-1)
				z.frisch.Store(beginn.Unix())
				a.gelingt(z.Datum, tagNachladen)
			} else if err = fmt.Errorf("Der %s lädt nicht nach: %w", z.Datum, err); ctx.Err() == nil {
				a.scheitert(z.Datum, tagNachladen, err)
			}
			z.abruf.Unlock()
			z.laden.Unlock()
			fertig <- err
		}()
	}
	grenze := time.NewTimer(a.e.Nachladen.D())
	defer grenze.Stop()
	var fehler []error
	for range n {
		select {
		case err := <-fertig:
			fehler = append(fehler, err)
		case <-grenze.C:
			return errors.Join(append(fehler, errors.New("Ein Tag lädt noch nach; die übrigen laufen weiter."))...)
		}
	}
	return errors.Join(fehler...)
}

// errPause bricht das Laden am Stück ab, wenn ein Fahrplan den Speicher braucht. Das ist kein Fehlversuch.
var errPause = errors.New("ein Fahrplan lädt")

// errAbgeloest bricht das Nachladen eines Tages ab, an dessen Stelle gerade ein am Stück geladener tritt.
var errAbgeloest = errors.New("der Tag ist neu geladen")

// halteGanzAn bricht ein laufendes Laden am Stück ab und lässt bis weiter() keins beginnen.
func (a *Auskunft) halteGanzAn() (weiter func()) {
	a.ganzWarten.Add(1)
	a.mu.RLock()
	stop := a.ganzStop
	a.mu.RUnlock()
	if stop != nil {
		stop(errPause)
	}
	a.ganzMu.Lock()
	a.ganzWarten.Add(-1)
	return a.ganzMu.Unlock
}

// ladeFaellige lädt höchstens einen offenen Tag am Stück neu: einen, dessen letztes Laden auskunft.echtzeit_ganz_takt her ist, oder
// einen, der vorbei ist; der schließt damit, wenn dabei nichts dazukam. Tage ohne Fehlversuch gehen vor, dann der älteste Stand.
// Wessen Frist um ist, der schließt mit dem, was er hat. Nach allen offenen kommen die geschlossenen mit Lücken. versucht: Ein Tag war dran.
func (a *Auskunft) ladeFaellige(ctx context.Context) (versucht bool, err error) {
	a.ganzMu.Lock()
	defer a.ganzMu.Unlock()
	lauf, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	a.setzeGanzStop(stop)
	defer a.setzeGanzStop(nil)
	if a.ganzWarten.Load() > 0 {
		return false, nil
	}
	jetzt := a.jetzt()
	p, offen := a.offeneTage()
	type kandidat struct {
		z      *Zeitleiste
		was    int
		fehler int
	}
	var dran []kandidat
	for _, z := range offen {
		ab := a.vorbeiAb(p, z.Datum)
		zu := !jetzt.Before(ab)
		v := a.stand(z.Datum, tagAmStueck)
		switch {
		case zu && v.fehler > 0 && !jetzt.Before(spaeter(ab, z.anfang).Add(a.e.EchtzeitAbschlussFrist.D())): // wer erst danach in den Speicher kam, bekommt sie ganz
			a.log.Warn("Tag schließt mit dem, was er hat: Bis auskunft.echtzeit_abschluss_frist lud er nicht in Ruhe am Stück", "tag", z.Datum.String(), "fehler", v.text)
			a.schliesse(p, z)
		case (zu || jetzt.Sub(z.geladen) >= a.e.EchtzeitGanzTakt.D()) && !jetzt.Before(v.naechster):
			dran = append(dran, kandidat{z, tagAmStueck, v.fehler})
		}
	}
	if len(dran) == 0 {
		for _, z := range a.tageMitLuecken() {
			if v := a.stand(z.Datum, tagLuecken); !jetzt.Before(v.naechster) {
				dran = append(dran, kandidat{z, tagLuecken, v.fehler})
			}
		}
	}
	if len(dran) == 0 {
		return false, nil
	}
	x := slices.MinFunc(dran, func(x, y kandidat) int {
		return cmp.Or(cmp.Compare(x.fehler, y.fehler), x.z.geladen.Compare(y.z.geladen), cmp.Compare(x.z.Datum, y.z.Datum))
	})
	if err := a.ladeGanz(lauf, p, x.z); err != nil {
		if ctx.Err() != nil || errors.Is(context.Cause(lauf), errPause) {
			return true, ctx.Err()
		}
		a.scheitert(x.z.Datum, x.was, err)
		if x.was == tagLuecken {
			a.log.Warn("Ein Tag, der mit Lücken schloss, ließ sich noch nicht ganz laden; seine Fakten bleiben vorläufig", "tag", x.z.Datum.String(),
				"nächster_versuch", a.stand(x.z.Datum, tagLuecken).naechster, "fehler", err)
			return true, nil
		}
		if errors.Is(err, errUnruhig) {
			a.log.Info("Ein Tag schließt noch nicht: Während er lud, kam noch Echtzeit für ihn an", "tag", x.z.Datum.String())
			return true, nil
		}
		return true, err
	}
	a.gelingt(x.z.Datum, x.was)
	return true, nil
}

func (a *Auskunft) setzeGanzStop(stop context.CancelCauseFunc) {
	a.mu.Lock()
	a.ganzStop = stop
	a.mu.Unlock()
}

func spaeter(x, y time.Time) time.Time {
	if x.After(y) {
		return x
	}
	return y
}

// errUnruhig: Der Tag lud am Stück, aber dabei kam noch etwas für ihn an.
var errUnruhig = errors.New("während er lud, kam noch Echtzeit für ihn an")

// beobachte merkt sich, welche Zeilen es für den Tag d gibt. unveraendert meldet später, ob es noch dieselben sind. Dann hat ein Laden
// am Stück dazwischen alles auf einmal gesehen, gleich in welcher Folge es liest und zuordnet. Lässt sich das nicht feststellen, gilt es
// als nein.
func (a *Auskunft) beobachte(ctx context.Context, p *Fahrplan, d Datum) (unveraendert func() bool) {
	umfang := func() (string, bool) {
		ctx, stop := context.WithTimeout(ctx, a.e.TagLadenZeitlimit.D())
		defer stop()
		s, err := a.q.EchtzeitUmfang(ctx, p, d, a.echtzeit)
		if err != nil && ctx.Err() == nil {
			a.log.Warn("Nicht festzustellen, ob für einen Tag noch Echtzeit ankommt; er bleibt offen und lädt noch einmal", "tag", d.String(), "fehler", err)
		}
		return s, err == nil
	}
	vorher, ok := umfang()
	return func() bool {
		if !ok {
			return false
		}
		nachher, ok := umfang()
		return ok && nachher == vorher
	}
}

// schliesse schließt einen Tag, dessen Frist um ist, mit Lücken: Lud er nach seinem Ende am Stück und blieb offen, kam dabei etwas dazu. Ein
// Nachladen, das noch läuft oder hängt, bricht dafür ab.
func (a *Auskunft) schliesse(p *Fahrplan, z *Zeitleiste) {
	if !z.laden.TryLock() {
		z.haltAn()
		z.laden.Lock()
	}
	defer z.laden.Unlock()
	a.schliesseAb(p, z, false)
	a.gelingt(z.Datum, tagAmStueck)
	a.gelingt(z.Datum, tagNachladen)
}

// haltAn bricht ein laufendes Nachladen ab und lässt keins mehr beginnen. Danach ist laden frei.
func (z *Zeitleiste) haltAn() {
	z.abgeloest.Store(true)
	if stop := z.nachStop.Load(); stop != nil {
		(*stop)(errAbgeloest)
	}
}

// zwischenAbrufen ruft f auf, während kein Nachladen des Tages etwas ändert; eins, das beginnen will, wartet so lange. f soll kurz sein.
// Lädt der Tag gerade nach, wartet es höchstens hoechstens lang; danach liefert es false, und f lief nicht. Vielleicht ist schon das
// nächste vorgemerkt: ladeNach hält laden, bevor es abruf nimmt. Ob eins scheiterte, sagt darum nur ohneNachladen.
func (z *Zeitleiste) zwischenAbrufen(ctx context.Context, hoechstens time.Duration, f func()) bool {
	return mitSperre(ctx, &z.abruf, hoechstens, f)
}

// ohneNachladen ruft f auf, während kein Nachladen des Tages läuft oder vorgemerkt ist, und wartet darauf wie zwischenAbrufen. Der Tag
// lässt dieses Nachladen aus, wenn eins beginnen will.
func (z *Zeitleiste) ohneNachladen(ctx context.Context, hoechstens time.Duration, f func()) bool {
	return mitSperre(ctx, &z.laden, hoechstens, f)
}

// mitSperre ruft f mit gehaltenem mu auf und wartet höchstens hoechstens lang darauf; false: f lief nicht.
func mitSperre(ctx context.Context, mu *sync.Mutex, hoechstens time.Duration, f func()) bool {
	ctx, stop := context.WithTimeout(ctx, hoechstens)
	defer stop()
	if ctx.Err() != nil {
		return false
	}
	for !mu.TryLock() {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(20 * time.Millisecond):
		}
	}
	defer mu.Unlock()
	f()
	return true
}

// ladeGanz lädt den Tag von z noch einmal am Stück und setzt ihn an seine Stelle. Das Nachladen jede
// Minute liest nur, was jünger ist als das schon Geladene. Es sieht nie wieder, was später mit älterer Zeit eingetragen oder
// berichtigt wird: einen neuen Fahrplan aus IRIS, eine Meldung aus einem nachgeholten Abruf, eine alte Kennung, die erst nach dem
// Zuordnen Echtzeit bekommt. Mit dem ganzen Tag alle halbe Stunde hält ein solcher Fehler höchstens so lange; Fakten schließen nur
// Fahrten, die am Stück geladen sind (Faktenschreiber). Wer z schon hat, rechnet damit zu Ende.
//
// Während er liest, lädt z weiter nach. Was dabei dazukam, holt er nach, bevor er an die Stelle von z tritt; so lange lädt z
// nicht mehr nach. Sonst ginge es zurück. Was erst beim Tausch kommt, bringt das nächste Nachladen (bestaetigt).
//
// Ist der Tag vorbei und kam in der Zeit nichts dazu, schließt er dabei; sonst kommt errUnruhig, und er lädt später noch einmal. Einer, der
// schon mit Lücken schloss, bleibt dabei für die Besucher geschlossen.
func (a *Auskunft) ladeGanz(ctx context.Context, p *Fahrplan, z *Zeitleiste) error {
	start, beginn, luecken := time.Now(), a.jetzt(), a.luecken(p, z)
	ab := nachholAb(p, z, beginn)
	neu := NeueZeitleisteMit(z.Datum, int(a.e.EchtzeitAbrufRaster.D().Seconds()))
	vorbei := !beginn.Before(a.vorbeiAb(p, z.Datum))
	unveraendert := func() bool { return false }
	if vorbei {
		unveraendert = a.beobachte(ctx, p, z.Datum)
	}
	if err := a.ladeEchtzeit(ctx, p, neu); err != nil {
		return fmt.Errorf("Der %s ließ sich nicht am Stück laden, er behält seinen Stand: %w", z.Datum, err)
	}
	neu.geladen, neu.anfang = beginn, z.anfang
	neu.setzeDoppelte(p, p.doppelteAm(z.Datum))
	z.haltAn()
	z.laden.Lock()
	defer z.laden.Unlock()
	zu := unveraendert() // erst hier: z lädt nicht mehr nach und kennt nichts, was neu fehlt
	if !zu {
		if err := a.holeNach(ctx, p, neu, ab); err != nil {
			z.abgeloest.Store(false)
			return fmt.Errorf("Der %s ist am Stück geladen, aber nicht, was dabei dazukam; er behält seinen Stand: %w", z.Datum, err)
		}
	}
	neu.Straffe()
	if zu || luecken {
		a.schliesseAb(p, neu, zu)
	}
	a.mu.Lock()
	if a.p == p && a.tage[z.Datum] == z {
		a.tage[z.Datum] = neu
	}
	a.mu.Unlock()
	if a.e.SpeicherZurueckgeben {
		debug.FreeOSMemory()
	}
	zeilen, _ := neu.Umfang()
	vorher, _ := z.Umfang()
	a.log.Info("Echtzeit eines Tages am Stück neu geladen", "tag", z.Datum.String(), "aenderungen", zeilen, "vorher", vorher, "millisekunden", time.Since(start).Milliseconds())
	if vorbei && !zu {
		return errUnruhig
	}
	return nil
}

// nachholenHoechstens: So lange lädt ein Tag beim Tausch höchstens nicht nach. Es ist ein Schritt wie jede Minute.
const nachholenHoechstens = time.Minute

// ueberlappung: So weit vor dem Stand einer Quelle liest das Nachholen nach jedem Laden am Stück noch einmal. Der Verarbeiter schreibt
// die Zeilen einer Quelle in der Reihenfolge ihrer Abrufzeit, auch beim Aufholen; älter als das schon Gelesene ist eine neue Zeile also
// höchstens um einen Abruf oder ein Bündel (docs/betrieb.md, „Jeder Tag für sich“).
const ueberlappung = 30 * time.Minute

// nachholAb liefert je Quelle, ab wann nach einem Laden am Stück nachzuholen ist, das bei beginn zu lesen begann: ueberlappung vor dem
// Stand, den z hat, höchstens vor beginn, und spätestens ab der letzten Soll-Ankunft des Tages. Danach kommt nur noch wenig.
func nachholAb(p *Fahrplan, z *Zeitleiste, beginn time.Time) map[string]uint32 {
	ab, ende := z.staende(), z.Datum.Basis(p.Zone)+int64(p.TagesEnde(z.Datum))
	for quelle, t := range ab {
		ab[quelle] = uint32(max(0, min(min(int64(t), beginn.Unix())-int64(ueberlappung.Seconds()), ende)))
	}
	return ab
}

// holeNach lädt in neu, was seit ab dazukam (nachholAb). Das erste Nachladen danach beginnt noch einmal dort: Was erst jetzt kommt,
// kann ebenso etwas älter sein als das, was neu schon kennt.
func (a *Auskunft) holeNach(ctx context.Context, p *Fahrplan, neu *Zeitleiste, ab map[string]uint32) error {
	ctx, stop := context.WithTimeout(ctx, nachholenHoechstens)
	defer stop()
	beginn := a.jetzt()
	neu.setzeZurueck(ab)
	if err := a.ladeEchtzeit(ctx, p, neu); err != nil {
		return err
	}
	neu.frisch.Store(beginn.Unix()) // zurueck bleibt: Auch das nächste Nachladen liest noch einmal ab dort
	return nil
}

// holeRest macht einen zum ersten Mal geladenen Tag so vollständig wie einen, der am Stück neu lud (ladeGanz): Es holt nach, was ankam,
// während er las. Was dabei kommt, bringt das nächste Nachladen (bestaetigt). Scheitert es, müssen zwei gelingen (nochNach), bis Fahrten
// endgültig werden.
func (a *Auskunft) holeRest(ctx context.Context, p *Fahrplan, z *Zeitleiste) error {
	if err := a.holeNach(ctx, p, z, nachholAb(p, z, z.geladen)); err != nil {
		z.nochNach = 1
		return fmt.Errorf("Der %s ist geladen, aber nicht, was dabei dazukam: %w", z.Datum, err)
	}
	return nil
}

// Veraltet nennt die offenen Tage, deren Echtzeit seit auskunft.echtzeit_veraltet_nach nicht mehr nachlädt.
func (a *Auskunft) Veraltet() []string {
	_, offen := a.offeneTage()
	alt := []string{}
	for _, z := range offen {
		if t := time.Unix(z.frisch.Load(), 0); a.jetzt().Sub(t) >= a.e.EchtzeitVeraltetNach.D() {
			alt = append(alt, fmt.Sprintf("Echtzeit %s, zuletzt nachgeladen %s", z.Datum, t.In(a.zone).Format("02.01.2006 15:04")))
		}
	}
	return alt
}

// rueckstand ist das Alter der Echtzeit des offenen Tages, der am längsten nicht nachlud.
func (a *Auskunft) rueckstand() time.Duration {
	_, offen := a.offeneTage()
	var r time.Duration
	for _, z := range offen {
		r = max(r, a.jetzt().Sub(time.Unix(z.frisch.Load(), 0)))
	}
	return r
}

// imTakt ruft f alle auskunft.nachladen auf, bis ctx endet.
func (a *Auskunft) imTakt(ctx context.Context, f func()) {
	for ctx.Err() == nil {
		f()
		t := time.NewTimer(a.e.Nachladen.D())
		select {
		case <-ctx.Done():
		case <-t.C:
		}
		t.Stop()
	}
}
