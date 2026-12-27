package rekonstruktion

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/frische"
)

// Reisezeiten beantworten „Ich will von A nach B: wann fahre ich am besten los?“. Für jede Abfahrtszeit im
// Raster (auskunft.reise_zeiten_raster_min) und jeden aufgezeichneten Tag: Plan zur Abfahrtszeit suchen, ihn in
// Wirklichkeit fahren (Reisender.fahre: entscheidet nach damaligem Wissen, erlebt die Ist-Zeiten) und, wenn er
// reißt, von dort die nächstbeste Verbindung nach Ist-Zeiten nehmen. Die Verbindungen eines Blocks von
// Abfahrtszeiten (auskunft.reise_zeiten_block) werden je Wissensstand einmal gebaut und von allen geteilt.

// ReiseFahrt ist eine Abfahrtszeit an einem Tag.
type ReiseFahrt struct {
	Tag      string `json:"tag"`
	ZugAb    string `json:"zug_ab,omitempty"` // erste Abfahrt eines Verkehrsmittels laut Plan (HH:MM)
	Linie    string `json:"linie,omitempty"`  // erstes Verkehrsmittel laut Plan
	Zug      string `json:"zug,omitempty"`    // linie wie auf der Anzeige: „ICE 556“, im Nahverkehr die Linie
	SollMin  *int   `json:"soll_min"`         // Dauer laut Plan ab der Abfahrtszeit; nil: keine Verbindung im Plan
	IstMin   *int   `json:"ist_min"`          // Dauer in Wirklichkeit; nil: nicht angekommen oder ohne Echtzeit unbekannt
	Umstiege int    `json:"umstiege"`
	Gerissen bool   `json:"gerissen"`        // der Plan hielt nicht, es ging mit einer anderen Verbindung weiter
	Grund    string `json:"grund,omitempty"` // was den Plan reißen ließ
	// OhneEchtzeit: mindestens ein gefahrenes Verkehrsmittel hatte keine Echtzeit. Wie die Reise ausging, ist dann
	// unbekannt (IstMin nil); sie zählt weder als pünktlich noch als nicht angekommen.
	OhneEchtzeit bool             `json:"ohne_echtzeit,omitempty"`
	Abschnitte   []ReiseAbschnitt `json:"abschnitte,omitempty"` // Fahrten des Plans in Reihenfolge, ohne Fußwege
	Riss         string           `json:"riss,omitempty"`       // mit Gerissen: Halt, an dem der Plan riss (Ausstieg des Abschnitts davor)
	// Weitere: so viele Abfahrten liegen laut Plan noch zwischen dieser und der des nächsten Rasters; sie stehen nicht in
	// der Antwort. Fehlt bei Reisen über weitereBis: dort nicht gezählt
	Weitere *int `json:"weitere,omitempty"`
}

// ReiseAbschnitt ist eine Fahrt des Plans mit dem, was sie am Ende des Tages tat. Die Ist-Zeiten fehlen ohne Echtzeit;
// sie stehen auch für Abschnitte nach einem Riss, die der Reisende nicht mehr fuhr.
type ReiseAbschnitt struct {
	Linie   string  `json:"linie"`
	Zug     string  `json:"zug"` // wie auf der Anzeige: „ICE 556“, im Nahverkehr die Linie
	Von     string  `json:"von"`
	Nach    string  `json:"nach"`
	SollAb  string  `json:"soll_ab"` // HH:MM
	SollAn  string  `json:"soll_an"`
	IstAb   *string `json:"ist_ab"`
	IstAn   *string `json:"ist_an"`
	Ausfall bool    `json:"ausfall"` // die Fahrt fiel aus oder hielt an Ein- oder Ausstieg nicht
}

// ReiseAbfahrt ist eine Abfahrtszeit mit ihren Fahrten über die Tage.
type ReiseAbfahrt struct {
	Ab      string       `json:"ab"` // HH:MM
	Fahrten []ReiseFahrt `json:"fahrten"`
}

// Reisezeiten ist die Antwort für ein Paar aus Start und Ziel.
type Reisezeiten struct {
	Von       Ort      `json:"von"`
	Nach      Ort      `json:"nach"`
	Tage      []string `json:"tage"`
	Tagesart  string   `json:"tagesart"`
	RasterMin int      `json:"raster_min"`
	// Stichprobe: Zwischen den Abfahrten im Raster fahren weitere (ReiseFahrt.Weitere); die Antwort zeigt nicht alle
	Stichprobe bool           `json:"stichprobe"`
	Abfahrten  []ReiseAbfahrt `json:"abfahrten"`
	Fahrplan   string         `json:"fahrplan"`
	Hinweise   []string       `json:"hinweise"`

	// bis: So lange gilt die Antwort. Es zählt der Tag, dessen Ergebnis zuerst abläuft (reiseErgebnis).
	bis time.Time
	aus tagHerkunft
}

// abgelaufen meldet, ob die Antwort nicht mehr gilt: Ihre Zeit ist um, oder einer ihrer offenen Tage schloss.
func (r *Reisezeiten) abgelaufen(a *Auskunft, jetzt time.Time) bool {
	return !r.bis.IsZero() && (!jetzt.Before(r.bis) || a.schlossSeither(r.aus))
}

// frueher liefert die frühere von zwei Zeiten; die Nullzeit zählt nicht.
func frueher(x, y time.Time) time.Time {
	if x.IsZero() || !y.IsZero() && y.Before(x) {
		return y
	}
	return x
}

// ReiseSchritt ist eine Meldung für die Ladeanzeige: was gerade geschieht und wie weit die Rechnung ist (0 bis 1).
type ReiseSchritt struct {
	Text         string   `json:"schritt"`
	Tag          string   `json:"tag,omitempty"`
	Anteil       float64  `json:"anteil"`                 // ganze Rechnung
	TagAnteil    float64  `json:"tag_anteil"`             // dieser Tag
	Fertig       int      `json:"fertig"`                 // gerechnete Abfahrtszeiten dieses Tages
	Verbindungen int      `json:"verbindungen,omitempty"` // eben gebaute Verbindungen
	Tage         []string `json:"tage,omitempty"`         // zu Beginn: alle Tage der Rechnung
	Abfahrten    int      `json:"abfahrten,omitempty"`    // zu Beginn: Abfahrtszeiten je Tag
}

// Tagesarten der Auswahl; Feiertage zählen nach ihrem Wochentag.
var tagesarten = map[string]func(time.Weekday) bool{
	"alle":    func(time.Weekday) bool { return true },
	"werktag": func(w time.Weekday) bool { return w >= time.Monday && w <= time.Friday },
	"samstag": func(w time.Weekday) bool { return w == time.Saturday },
	"sonntag": func(w time.Weekday) bool { return w == time.Sunday },
}

// reiseSpeicher hält die Ergebnisse je Tag, Paar und Raster (auskunft.reise_zeiten_speicher).
type reiseSpeicher struct {
	mu    sync.Mutex
	m     map[string]reiseErgebnis
	reihe []string
}

type reiseErgebnis struct {
	f []ReiseFahrt
	// bis: auskunft.reise_zeiten_nachlauf ab der Rechnung, längstens bis der Tag schließt; ist er endgültig, frische.Hoechstens ab der
	// Rechnung oder dem Lesen aus der Datenbank
	bis time.Time
	aus tagHerkunft // offene Tage darin
}

// rechenplaetze begrenzen, wie viele Reisen zugleich rechnen, damit ihr Speicher eine feste Obergrenze hat: Tage von
// /reise/zeiten (auskunft.reise_zeiten_gleichzeitig) und einzelne Reisen (auskunft.reise_einzeln_gleichzeitig) getrennt,
// damit eine einzelne Reise nicht hinter einer langen Rechnung wartet.
type rechenplaetze struct{ tage, einzeln, ganz chan struct{} }

func neueRechenplaetze(e einstellungen.Auskunft) rechenplaetze {
	return rechenplaetze{tage: make(chan struct{}, e.ReiseZeitenGleichzeitig), einzeln: make(chan struct{}, e.ReiseGleichzeitig), ganz: make(chan struct{}, 1)}
}

// belege wartet auf einen Platz; frei gibt ihn zurück. Der Fehler ist das Ende der Anfrage.
func belege(ctx context.Context, plaetze chan struct{}) (frei func(), err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case plaetze <- struct{}{}:
		return func() { <-plaetze }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// alle belegt sämtliche Plätze: Solange ein neuer Fahrplan neben dem alten lädt, rechnet keine Reise. Immer nur einer sammelt
// (ganz): Zwei hielten sonst je einen Teil und warteten für immer aufeinander.
func (x rechenplaetze) alle(ctx context.Context) (frei func(), err error) {
	var belegt []func()
	frei = func() {
		for _, f := range belegt {
			f()
		}
	}
	for _, p := range []chan struct{}{x.ganz, x.tage, x.einzeln} {
		for range cap(p) {
			f, err := belege(ctx, p)
			if err != nil {
				frei()
				return nil, err
			}
			belegt = append(belegt, f)
		}
	}
	return frei, nil
}

func (s *reiseSpeicher) hole(k string, jetzt time.Time) (reiseErgebnis, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	x, ok := s.m[k]
	return x, ok && jetzt.Before(x.bis)
}

func (s *reiseSpeicher) lege(k string, f []ReiseFahrt, bis time.Time, aus tagHerkunft, max int) {
	// Die Namen von Linien und Halten liegen in den Textblöcken des Fahrplans (textLager), je 1 MB; ein einziger hielte einen
	// ganzen Block eines alten Fahrplans fest. Darum eigene Texte
	if b, err := json.Marshal(f); err == nil {
		var eigene []ReiseFahrt
		if json.Unmarshal(b, &eigene) == nil {
			f = eigene
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]reiseErgebnis{}
	}
	if _, ok := s.m[k]; !ok {
		s.reihe = append(s.reihe, k)
	}
	s.m[k] = reiseErgebnis{f, bis, aus}
	for len(s.reihe) > max {
		delete(s.m, s.reihe[0])
		s.reihe = s.reihe[1:]
	}
}

// Reisezeiten rechnet die Abfahrtszeiten von vonStunde bis bisStunde (Ortszeit) über die Tage bis gestern
// der Tagesart, bis zu auskunft.reise_zeiten_gleichzeitig Tage zugleich. melde erfährt jeden Schritt (für die
// Ladeanzeige), auch aus mehreren Goroutinen nacheinander; nil, wenn niemand zuhört.
func (a *Auskunft) Reisezeiten(ctx context.Context, von, nach string, vonStunde, bisStunde int, tagesart string, melde func(ReiseSchritt)) (*Reisezeiten, error) {
	return a.reisezeiten(ctx, von, nach, vonStunde, bisStunde, tagesart, melde, true, false)
}

// reisezeiten rechnet wie Reisezeiten; merken legt die Anfrage für das nächtliche Ergänzen ab (der nächtliche
// Lauf selbst merkt sich nichts, sonst verfiele eine Strecke nie). nurFest lässt Tage aus, die sich noch ändern können: Ihr
// Ergebnis bliebe nicht.
func (a *Auskunft) reisezeiten(ctx context.Context, von, nach string, vonStunde, bisStunde int, tagesart string, melde func(ReiseSchritt), merken, nurFest bool) (*Reisezeiten, error) {
	var meldeMu sync.Mutex
	anteile := []float64{}
	gesamt := func() float64 {
		s := 0.0
		for _, x := range anteile {
			s += x
		}
		return s / float64(max(1, len(anteile)))
	}
	sage := func(tag, text string, i int, s ReiseSchritt) {
		if melde == nil {
			return
		}
		meldeMu.Lock()
		defer meldeMu.Unlock()
		if i >= 0 {
			anteile[i] = max(anteile[i], s.TagAnteil)
			s.TagAnteil = anteile[i]
		}
		s.Text, s.Tag, s.Anteil = text, tag, gesamt()
		melde(s)
	}
	passt, ok := tagesarten[tagesart]
	if !ok {
		return nil, EingabeFehler{fmt.Errorf("Die Tagesart %q gibt es nicht. Eine von alle, werktag, samstag, sonntag wählen.", tagesart)}
	}
	if vonStunde < 0 || bisStunde > 24 || vonStunde >= bisStunde {
		return nil, EingabeFehler{fmt.Errorf("Das Zeitfenster %d bis %d Uhr passt nicht. Zwei Stunden von 0 bis 24 wählen, die erste vor der zweiten.", vonStunde, bisStunde)}
	}
	a.mu.RLock()
	p, n, r := a.p, a.n, a.r
	a.mu.RUnlock()
	if p == nil {
		return nil, ErrNichtBereit
	}
	start, ziel, err := a.findeWeg(ctx, von, nach, p, n)
	if err != nil {
		return nil, err
	}
	zugang, abgang := n.Zugang(start.Lat, start.Lon), n.Zugang(ziel.Lat, ziel.Lon)
	if len(zugang) == 0 || len(abgang) == 0 {
		ort := start.Name
		if len(zugang) > 0 {
			ort = ziel.Name
		}
		return nil, EingabeFehler{fmt.Errorf("Im Umkreis von %d m um „%s“ hält nichts. Such dir einen Ort in der Nähe eines Halts.", a.e.ZugangRadius, ort)}
	}
	direkt := int32(-1)
	if g, ok := n.Direkt(start.Lat, start.Lon, ziel.Lat, ziel.Lon); ok {
		direkt = g
	}
	if merken {
		a.zaehleReise(ctx, start, ziel)
	}
	sage("", fmt.Sprintf("Start %s mit %d Halten im Umkreis, Ziel %s mit %d", start.Name, len(zugang), ziel.Name, len(abgang)), -1, ReiseSchritt{})

	// abgeschlossene Tage der Aufzeichnung, die der Fahrplan abdeckt, die jüngsten zuerst
	heute := DatumAus(a.jetzt().In(a.zone))
	beginn, bekannt := a.aufzeichnungAb(ctx)
	erster := DatumAus(beginn.In(a.zone))
	var tage []Datum
	for d := heute - 1; d >= erster && len(tage) < a.e.ReiseZeitenMaxTage; d-- {
		if passt(d.Zeit().Weekday()) && p.Gueltig(d) == nil {
			tage = append([]Datum{d}, tage...)
		}
	}
	if len(tage) == 0 {
		return nil, EingabeFehler{fmt.Errorf("Für die Tagesart %q gibt es noch keinen abgeschlossenen Tag in der Aufzeichnung. Andere Tagesart wählen oder „alle“.", tagesart)}
	}
	var minuten []int
	for m := vonStunde * 60; m < bisStunde*60; m += a.e.ReiseZeitenRasterMin {
		minuten = append(minuten, m)
	}
	namen := make([]string, len(tage))
	for i, d := range tage {
		namen[i] = d.String()
	}
	sage("", fmt.Sprintf("%d %s mit je %d Abfahrtszeiten von %d bis %d Uhr", len(tage), map[bool]string{true: "Tag", false: "Tage"}[len(tage) == 1], len(minuten), vonStunde, bisStunde), -1, ReiseSchritt{Tage: namen, Abfahrten: len(minuten)})
	ant := &Reisezeiten{Von: start, Nach: ziel, Tagesart: tagesart, RasterMin: a.e.ReiseZeitenRasterMin, Fahrplan: p.Quelle + " " + p.Version, Hinweise: []string{}}
	if !bekannt { // vielleicht fehlen Tage
		ant.bis = a.jetzt().Add(time.Minute)
	}
	for _, m := range minuten {
		ant.Abfahrten = append(ant.Abfahrten, ReiseAbfahrt{Ab: fmt.Sprintf("%02d:%02d", m/60, m%60), Fahrten: []ReiseFahrt{}})
	}
	// dauerhafter Speicher: gefragte Strecke merken, schon gerechnete Tage lesen
	k := Reiseschluessel{Stand: a.e.ReiseZeitenStand, Von: start.Name, Nach: ziel.Name, Raster: a.e.ReiseZeitenRasterMin, VonH: vonStunde, BisH: bisStunde}
	rs, mitSpeicher := a.q.(Reisespeicher)
	gespeichert := map[Datum][]ReiseFahrt{}
	if mitSpeicher {
		if merken {
			if err := rs.MerkeReiseanfrage(ctx, Reiseanfrage{Von: von, Nach: nach, Raster: k.Raster, VonH: vonStunde, BisH: bisStunde, Gefragt: a.jetzt()}); err != nil {
				a.log.Warn("Gefragte Strecke nicht gemerkt; sie wird nachts nicht ergänzt", "fehler", err)
			}
		}
		if g, err := rs.LiesReisezeiten(ctx, k, tage); err != nil {
			a.log.Warn("Gespeicherte Reisezeiten nicht gelesen; die Tage werden gerechnet", "fehler", err)
		} else {
			gespeichert = g
		}
	}
	meldeMu.Lock()
	anteile = make([]float64, len(tage))
	meldeMu.Unlock()
	ergebnis := make([][]ReiseFahrt, len(tage))
	fehler := make([]error, len(tage))
	tagCtx, abbruch := context.WithCancel(ctx)
	defer abbruch()
	beiwerk := a.beiwerk.Load() // wie in gemerkt
	schluesselVon := func(d Datum) string {
		return fmt.Sprintf("%d|%d|%s|%s|%d|%d-%d|%d", beiwerk, k.Stand, k.Von, k.Nach, k.Raster, k.VonH, k.BisH, d)
	}
	var offen []int // Tage, die noch zu rechnen sind
	for i, d := range tage {
		ant.Tage = append(ant.Tage, d.String())
		x, ok := a.reise.hole(schluesselVon(d), a.jetzt())
		ok = ok && !a.schlossSeither(x.aus)
		speicherReiseZeiten.Zugriff(ok)
		if ok {
			ergebnis[i], ant.bis = x.f, frueher(ant.bis, x.bis)
			ant.aus.offen = append(ant.aus.offen, x.aus.offen...)
			sage(d.String(), "aus dem Zwischenspeicher", i, ReiseSchritt{TagAnteil: 1, Fertig: len(minuten)})
			continue
		}
		if f, ok := gespeichert[d]; ok && len(f) == len(minuten) {
			bis := a.jetzt().Add(frische.Hoechstens)
			ergebnis[i], ant.bis = f, frueher(ant.bis, bis)
			a.reise.lege(schluesselVon(d), f, bis, tagHerkunft{}, a.e.ReiseZeitenSpeicher)
			sage(d.String(), "aus der Datenbank", i, ReiseSchritt{TagAnteil: 1, Fertig: len(minuten)})
			continue
		}
		offen = append(offen, i)
	}
	if len(offen) > 0 && nachrangAus(ctx) == nil {
		defer a.vorfahrt.seite()() // Rechnungen der API machen Platz
	}
	bis, aus, fuerImmer := make([]time.Time, len(tage)), make([]tagHerkunft, len(tage)), make([]bool, len(tage)) // je gerechnetem Tag wie in reiseErgebnis
	rechneTag := func(ctx context.Context, i int) (f []ReiseFahrt, err error) {
		defer a.fange("Reisezeiten eines Tages", &err)
		reiseTageWartend.Add(1)
		frei, err := belege(ctx, a.plaetze.tage)
		reiseTageWartend.Add(-1)
		if err != nil {
			return nil, err
		}
		defer frei()
		d := tage[i]
		ctx, s := a.mitHerkunft(ctx)
		f, fest, err := a.reisezeitenTag(ctx, p, n, r, d, zugang, abgang, direkt, minuten, nurFest, func(s ReiseSchritt) { sage(d.String(), s.Text, i, s) })
		h := s.herkunft()
		if fuerImmer[i] = fest && !h.fehlt; fuerImmer[i] {
			bis[i], aus[i] = h.seit.Add(frische.Hoechstens), tagHerkunft{}
		} else {
			bis[i], aus[i] = h.seit.Add(min(a.e.ReiseZeitenNachlauf.D(), frische.Hoechstens)), h
		}
		return f, err
	}
	rechne := func(i int) (err error) {
		defer a.fange("Reisezeiten eines Tages", &err)
		d := tage[i]
		f, err := a.vorfahrt.mitNachrang(tagCtx, func(ctx context.Context) ([]ReiseFahrt, error) { return rechneTag(ctx, i) })
		if errors.Is(err, errNichtFest) {
			return nil
		}
		if err != nil {
			return err
		}
		a.reise.lege(schluesselVon(d), f, bis[i], aus[i], a.e.ReiseZeitenSpeicher)
		if mitSpeicher && fuerImmer[i] {
			if err := rs.SchreibeReisezeiten(context.WithoutCancel(tagCtx), k, d, f); err != nil {
				a.log.Warn("Reisezeiten eines Tages nicht gespeichert; sie bleiben bis zum Neustart im Arbeitsspeicher", "tag", d.String(), "fehler", err)
			}
		}
		ergebnis[i] = f
		return nil
	}
	// der Reihe nach: Jeder Tag braucht auch die Echtzeit der Nachbartage, so liegt sie vom vorigen noch im Speicher.
	// In zufälliger Folge lud jeder Tag bis zu drei Tage neu und verdrängte die des nächsten.
	var wg sync.WaitGroup
	var naechster atomic.Int64
	for range min(a.e.ReiseZeitenGleichzeitig, len(offen)) {
		wg.Go(func() {
			for {
				j := int(naechster.Add(1)) - 1
				if j >= len(offen) {
					return
				}
				if fehler[offen[j]] = rechne(offen[j]); fehler[offen[j]] != nil {
					abbruch()
					return
				}
			}
		})
	}
	wg.Wait()
	for i := range tage {
		if fehler[i] != nil {
			if ctx.Err() == nil && errors.Is(fehler[i], context.Canceled) {
				continue // abgebrochen wegen des Fehlers eines anderen Tages
			}
			return nil, fehler[i]
		}
	}
	for _, e := range fehler {
		if e != nil {
			return nil, e
		}
	}
	for i, f := range ergebnis {
		ant.bis = frueher(ant.bis, bis[i])
		ant.aus.offen = append(ant.aus.offen, aus[i].offen...)
		for j := range f {
			ant.Abfahrten[j].Fahrten = append(ant.Abfahrten[j].Fahrten, f[j])
			ant.Stichprobe = ant.Stichprobe || f[j].Weitere != nil && *f[j].Weitere > 0
		}
	}
	if len(tage) < a.e.ReiseZeitenMinTage {
		ant.Hinweise = append(ant.Hinweise, fmt.Sprintf("Die Aussage beruht auf %d %s. Belastbar wird sie ab etwa %d Tagen derselben Art.", len(tage), map[bool]string{true: "Tag", false: "Tagen"}[len(tage) == 1], a.e.ReiseZeitenMinTage))
	}
	return ant, nil
}

// errNichtFest: Der Tag oder ein Nachbartag kann sich noch ändern, und nurFest verlangt, dass das Ergebnis bleibt.
var errNichtFest = errors.New("der Tag ist noch nicht endgültig")

// reisezeitenTag rechnet alle Abfahrtszeiten (Minuten ab Mitternacht) eines Tages. fest: Alle Tage, deren Echtzeit sie brauchen, sind
// endgültig, das Ergebnis bleibt so. Sonst rechnet es mit nurFest gar nicht erst (errNichtFest).
// melde erfährt Schritt, Anteil des Tages (0 bis 1), gerechnete Abfahrtszeiten und gebaute Verbindungen.
func (a *Auskunft) reisezeitenTag(ctx context.Context, p *Fahrplan, n *Netz, r *Router, d Datum, zugang, abgang []Fussweg, direkt int32, minuten []int, nurFest bool, meldeTag func(ReiseSchritt)) (_ []ReiseFahrt, fest bool, _ error) {
	gerechnet := 0
	melde := func(text string, anteil float64, verbindungen ...int) {
		s := ReiseSchritt{Text: text, TagAnteil: anteil, Fertig: gerechnet}
		if len(verbindungen) > 0 {
			s.Verbindungen = verbindungen[0]
		}
		meldeTag(s)
	}
	spanne := int64(a.e.ReiseZeitenSpanne.D().Seconds())
	basis := d.Basis(p.Zone)
	letzter := DatumAus(unixZeit(basis + int64(minuten[len(minuten)-1])*60 + spanne).In(a.zone))
	var tage []Tag
	fest = true
	const ladeAnteil = 0.15 // Anteil des Ladens der Echtzeit am Tag, für die Ladeanzeige
	for t := d - 1; t <= letzter; t++ {
		anteil := ladeAnteil * float64(t-d+1) / float64(letzter-d+2)
		melde(fmt.Sprintf("Echtzeit vom %s wird bereitgestellt", t), anteil)
		z, err := a.ganzerTag(ctx, p, t)
		if err != nil {
			return nil, false, err
		}
		if fest = fest && bleibt(p, z); nurFest && !fest {
			return nil, false, errNichtFest
		}
		zeilen, _ := z.Umfang()
		melde(fmt.Sprintf("Echtzeit vom %s: %s Änderungen", t, tausender(zeilen)), anteil)
		tage = append(tage, Tag{t, z})
	}
	anteil := func(k int) float64 { return ladeAnteil + (1-ladeAnteil)*float64(k)/float64(len(minuten)) }
	startAb := func(t0 int64) []Startpunkt {
		s := make([]Startpunkt, len(zugang))
		for i, z := range zugang {
			s[i] = Startpunkt{Halt: z.Halt, Bereit: t0 + int64(z.Dauer), Gehen: z.Dauer}
		}
		return s
	}
	ergebnis := make([]ReiseFahrt, len(minuten))
	block := int64(a.e.ReiseZeitenBlock.D().Seconds())
	rs := NeuerReisender(r, tage, abgang)
	// Das Fenster nach der letzten Abfahrt wächst nach Bedarf bis auskunft.reise_zeiten_spanne: Was erst nach der
	// gefundenen Ankunft abfährt, kann sie nicht verbessern. Der nächste Block beginnt mit dem Fenster, das genügte.
	// Der erste rechnet mit einer Stunde und 100 km/h Luftlinie; reicht das nicht, verdoppelt es sich.
	von, nach := p.Halte[zugang[0].Halt], p.Halte[abgang[0].Halt]
	fenster := min(3600+int64(n.meter(von.Lat, von.Lon, nach.Lat, nach.Lon)/100_000*3600), spanne)
	// sucheAlle baut den Netzstand zu s und lässt suche damit arbeiten, bis es genügt (true) oder das Fenster voll ist
	sucheAlle := func(s Suche, tEnde int64, gebaut func(*Netzstand), suche func(n *Netzstand, bis int64) bool) error {
		for {
			bis := tEnde + fenster
			n := r.BaueNetzstand(s, bis)
			genug := ctx.Err() == nil
			if genug {
				gebaut(n)
				genug = suche(n, bis) || fenster >= spanne
			}
			r.GibFrei(n)
			if err := ctx.Err(); err != nil || genug {
				return err
			}
			fenster = min(2*fenster, spanne)
		}
	}
	// ein Weg steht fest, wenn er im Fenster ankommt, in dem er gefunden wurde; sonst sucht das nächste Fenster ihn neu
	steht := func(w Weg, bis int64) bool { return w.Gefunden && w.Ankunft <= bis }
	// zaehleWeitere zählt je Abfahrt des Blocks ab i die, die das Raster überspringt: Es sucht von jeder gleich nach ihrer
	// Abfahrt weiter, bis die des nächsten Rasters kommt (nach der letzten: bis das Raster zu Ende ist).
	weitere := make([]*int, len(minuten))
	zaehleWeitere := func(n *Netzstand, plaene []Weg, i int) {
		raster := int64(a.e.ReiseZeitenRasterMin) * 60
		for k, plan := range plaene {
			t := basis + int64(minuten[i+k])*60
			ab, ok := ersteAbfahrt(plan)
			if !ok || plan.Ankunft-t > weitereBis {
				continue
			}
			ende := t + raster
			if k+1 < len(plaene) {
				if x, ok := ersteAbfahrt(plaene[k+1]); ok {
					ende = x
				}
			}
			zahl := 0
			// ab wann man losgeht: gerade zu spät für diese Abfahrt. Näher liegende Halte erreicht man dann noch früher; fährt
			// dort etwas vor ihr, zählt es nicht, und die Suche geht eine Minute später weiter
			for los := ab + 1 - int64(gehzeit(plan)); ctx.Err() == nil; {
				w := r.SucheIn(n, Suche{Ab: los, Start: startAb(los), Ziel: abgang, Direkt: -1, Bis: Soll, Tage: tage, Kontext: ctx})
				x, ok := ersteAbfahrt(w)
				if !ok || x >= ende {
					break
				}
				if x <= ab {
					los += 60
					continue
				}
				ab, los = x, x+1-int64(gehzeit(w))
				zahl++
			}
			weitere[i+k] = &zahl
		}
	}
	for i := 0; i < len(minuten); {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		t0 := basis + int64(minuten[i])*60
		j := i
		for j < len(minuten) && basis+int64(minuten[j])*60 < t0+block {
			j++
		}
		tEnde := basis + int64(minuten[j-1])*60
		s := Suche{Ab: t0, Start: startAb(t0), Ziel: abgang, Direkt: direkt, Bis: Soll, Tage: tage, Kontext: ctx}
		melde(fmt.Sprintf("Verbindungen laut Plan für %s–%s Uhr werden gebaut", uhrMin(p, t0), uhrMin(p, tEnde)), anteil(i))
		plaene, fest := make([]Weg, j-i), make([]bool, j-i)
		err := sucheAlle(s, tEnde, func(n *Netzstand) {
			melde(fmt.Sprintf("%s Verbindungen laut Plan im Korridor, %d Abfahrtszeiten werden gesucht", tausender(n.Verbindungen()), j-i), anteil(i), n.Verbindungen())
		}, func(n *Netzstand, bis int64) bool {
			alle := true
			for k := i; k < j; k++ {
				if t := basis + int64(minuten[k])*60; !fest[k-i] {
					plaene[k-i] = r.SucheIn(n, Suche{Ab: t, Start: startAb(t), Ziel: abgang, Direkt: direkt, Bis: Soll, Tage: tage, Kontext: ctx})
					fest[k-i] = steht(plaene[k-i], bis)
					alle = alle && fest[k-i]
				}
			}
			if alle || fenster >= spanne {
				zaehleWeitere(n, plaene, i)
			}
			return alle
		})
		if err != nil {
			return nil, false, err
		}
		// erst fahren, wie der Tag wirklich lief; was reißt, sucht danach gemeinsam im Netz nach Ist-Zeiten weiter
		type gerissen struct {
			k        int
			ab       int64
			start    []Startpunkt
			weg      Weg
			fest     bool
			gefahren []Abschnitt
		}
		var risse []gerissen
		for k := i; k < j; k++ {
			t := basis + int64(minuten[k])*60
			plan := plaene[k-i]
			f := ReiseFahrt{Tag: d.String(), Weitere: weitere[k]}
			if !plan.Gefunden {
				ergebnis[k] = f
				gerechnet++
				continue
			}
			sollMin := int((plan.Ankunft - t) / 60)
			f.SollMin, f.Umstiege = &sollMin, plan.Umstiege()
			f.Abschnitte = rs.abschnitteDesPlans(plan, a.zugname)
			if len(f.Abschnitte) > 0 {
				f.ZugAb, f.Linie, f.Zug = f.Abschnitte[0].SollAb, f.Abschnitte[0].Linie, f.Abschnitte[0].Zug
			}
			var v Verlauf
			fertig, weiter, jetzt, _ := rs.fahre(&v, plan, t, map[FahrtAmTag]bool{})
			if fertig {
				m := int((jetzt - t) / 60)
				f.IstMin = &m
			} else {
				f.Gerissen = true
				f.Riss = rs.riss(plan, v.Abschnitte)
				if len(v.Ereignisse) > 0 {
					f.Grund = v.Ereignisse[len(v.Ereignisse)-1].Text
				}
				risse = append(risse, gerissen{k: k, ab: jetzt, start: weiter, gefahren: v.Abschnitte})
			}
			if fertig && !rs.mitEchtzeit(v.Abschnitte) {
				f.OhneEchtzeit, f.IstMin = true, nil
			}
			ergebnis[k] = f
			gerechnet++
		}
		if len(risse) > 0 {
			x := risse[0]
			melde(fmt.Sprintf("%s: %s Verbindungen nach Ist-Zeiten für %s–%s Uhr werden gebaut", uhrMin(p, basis+int64(minuten[x.k])*60), kuerze(ergebnis[x.k].Grund), uhrMin(p, t0), uhrMin(p, tEnde)), anteil(j-1))
			s.Bis = Ist
			err := sucheAlle(s, tEnde, func(n *Netzstand) {
				melde(fmt.Sprintf("%s Verbindungen nach Ist-Zeiten im Korridor", tausender(n.Verbindungen())), anteil(j-1), n.Verbindungen())
			}, func(n *Netzstand, bis int64) bool {
				alle := true
				for i := range risse {
					if x := &risse[i]; !x.fest {
						x.weg = r.SucheIn(n, Suche{Ab: x.ab, Start: x.start, Ziel: abgang, Direkt: -1, Bis: Ist, Tage: tage, Kontext: ctx})
						x.fest = steht(x.weg, bis)
						alle = alle && x.fest
					}
				}
				return alle
			})
			if err != nil {
				return nil, false, err
			}
			for _, x := range risse {
				f := &ergebnis[x.k]
				if x.weg.Gefunden {
					m := int((x.weg.Ankunft - basis - int64(minuten[x.k])*60) / 60)
					f.IstMin = &m
					x.gefahren = append(x.gefahren, x.weg.Abschnitte...)
				}
				if !rs.mitEchtzeit(x.gefahren) {
					f.OhneEchtzeit, f.IstMin = true, nil
				}
			}
		}
		melde(fmt.Sprintf("Abfahrten %s–%s Uhr gerechnet", uhrMin(p, t0), uhrMin(p, tEnde)), anteil(j))
		i = j
	}
	return ergebnis, fest, nil
}

// weitereBis: Nur bei Reisen bis zu dieser Dauer (Sekunden) zählt die Auskunft Abfahrten zwischen dem Raster; auf langen
// Strecken fährt selten etwas dazwischen, und jede Suche dort kostet ein Vielfaches.
const weitereBis = 90 * 60

// ersteAbfahrt ist die Abfahrt des ersten Verkehrsmittels eines Wegs.
func ersteAbfahrt(w Weg) (int64, bool) {
	for _, a := range w.Abschnitte {
		if !a.Fuss {
			return a.Ab, true
		}
	}
	return 0, false
}

// gehzeit ist der Fußweg vom Startort zum ersten Verkehrsmittel eines Wegs.
func gehzeit(w Weg) int32 {
	if len(w.Abschnitte) > 0 && w.Abschnitte[0].Fuss {
		return int32(w.Abschnitte[0].An - w.Abschnitte[0].Ab)
	}
	return 0
}

// abschnitteDesPlans liefert die Fahrten eines Plans mit Soll und dem Endstand der Echtzeit.
func (rs *Reisender) abschnitteDesPlans(plan Weg, zug func(*Fahrplan, int32) string) []ReiseAbschnitt {
	p := rs.r.p
	var aus []ReiseAbschnitt
	var l Lage
	for _, a := range plan.Abschnitte {
		if a.Fuss {
			continue
		}
		basis := a.Datum.Basis(p.Zone)
		s := p.Start[a.Fahrt]
		x := ReiseAbschnitt{
			Linie: rs.linie(a.Fahrt), Zug: zug(p, a.Fahrt), Von: stationsname(p, a.Von), Nach: stationsname(p, a.Nach),
			SollAb: uhrMin(p, basis+int64(p.Ab[s+int32(a.PosVon)])), SollAn: uhrMin(p, basis+int64(p.An[s+int32(a.PosNach)])),
		}
		rs.zeitleiste(a.Datum).Lage(p, a.Fahrt, basis, Ist, &l)
		if l.Echtzeit {
			x.Ausfall = l.Ausgefallen || l.AbAus[a.PosVon] || l.AnAus[a.PosNach] || a.PosNach > l.EndetNach(a.PosVon)
			if !x.Ausfall {
				ab, an := uhrMin(p, l.Ab[a.PosVon]), uhrMin(p, l.An[a.PosNach])
				x.IstAb, x.IstAn = &ab, &an
			}
		}
		aus = append(aus, x)
	}
	return aus
}

// riss nennt den Halt, an dem ein Plan riss: den geplanten Ausstieg der zuletzt gefahrenen Fahrt (dort riss der
// Umstieg, auch wenn die Fahrt ihn ausließ), ohne gefahrene Fahrt den Einstieg der ersten.
// gefahren sind die Abschnitte, die der Reisende nach dem Plan tatsächlich fuhr.
func (rs *Reisender) riss(plan Weg, gefahren []Abschnitt) string {
	p := rs.r.p
	var geplant, fuhr []Abschnitt
	for _, a := range plan.Abschnitte {
		if !a.Fuss {
			geplant = append(geplant, a)
		}
	}
	for _, a := range gefahren {
		if !a.Fuss {
			fuhr = append(fuhr, a)
		}
	}
	if len(geplant) == 0 {
		return ""
	}
	if n := min(len(fuhr), len(geplant)); n > 0 {
		return stationsname(p, geplant[n-1].Nach)
	}
	return stationsname(p, geplant[0].Von)
}

// mitEchtzeit meldet, ob jede gefahrene Fahrt Echtzeit hatte. Ohne sie stünde dort nur das Soll.
func (rs *Reisender) mitEchtzeit(gefahren []Abschnitt) bool {
	for _, a := range gefahren {
		if !a.Fuss && !rs.zeitleiste(a.Datum).HatEchtzeit(a.Fahrt) {
			return false
		}
	}
	return true
}

// stationsname nennt einen Halt mit dem Namen seiner Station (Bahnsteige und Masten eines Bahnhofs heißen gleich).
func stationsname(p *Fahrplan, h int32) string {
	if h < 0 {
		return ""
	}
	if s := p.Halte[h].Station; s >= 0 {
		return p.Halte[s].Name
	}
	return p.Halte[h].Name
}

// kuerze nimmt den ersten Satz eines Ereignistexts für die Ladeanzeige.
func kuerze(s string) string {
	if i := strings.Index(s, ". "); i > 0 {
		return s[:i+1]
	}
	return s
}

func uhrMin(p *Fahrplan, t int64) string { return unixZeit(t).In(p.Zone).Format("15:04") }

// tausender schreibt eine Zahl mit Punkten: 1234567 → 1.234.567.
func tausender(n int) string {
	s := fmt.Sprint(n)
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte('.')
		}
		b.WriteRune(c)
	}
	return b.String()
}
