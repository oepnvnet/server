package rekonstruktion

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"runtime/debug"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oepnvnet/server/internal/absturz"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/frische"
	"github.com/oepnvnet/server/internal/gattung"
	"github.com/oepnvnet/server/internal/gleise"
	"github.com/oepnvnet/server/internal/nutzung"
	"github.com/oepnvnet/server/internal/oberflaeche"
	"github.com/oepnvnet/server/internal/sperre"
	"github.com/oepnvnet/server/internal/zwischenspeicher"
)

// ErrNichtBereit: Der Fahrplan ist noch nicht geladen.
var ErrNichtBereit = errors.New("Die Seite startet gerade neu. In ein, zwei Minuten geht es weiter.")

// EingabeFehler betrifft Ort oder Zeit der Anfrage (HTTP 400).
type EingabeFehler struct{ error }

// Auskunft beantwortet Reiseanfragen und hält Fahrplan und Echtzeit im Speicher.
type Auskunft struct {
	geladen       chan struct{} // geschlossen, sobald der erste Durchlauf alles vorab geladen hat
	geladenEinmal sync.Once

	e     einstellungen.Auskunft
	q     Quelle
	geo   *Geo
	log   *slog.Logger
	zone  *time.Location
	jetzt func() time.Time
	// gattungen ordnen Linien für die Startseite Gattung und Bereich zu
	gattungen gattung.Regeln
	// echtzeit nennt die Echtzeitquellen in Rangfolge und wie sie zum Fahrplan passen
	echtzeit Echtzeitplan

	mu      sync.RWMutex
	p       *Fahrplan
	n       *Netz
	r       *Router
	tage    map[Datum]*Zeitleiste
	genutzt map[Datum]time.Time
	fehler  string

	spaeter     spaetererPlan        // neuer Fahrplan, der heute noch keine Fahrt hat (Aktualisiere)
	planVersuch versuch              // Fehlversuche am neuen Fahrplan
	ladeMu      sync.Mutex           // erstes Laden von Tagen und Laden von Fahrplänen nacheinander
	versuche    map[tagSache]versuch // Fehlversuche je Tag (mu, tagesbetrieb.go)
	// fruehereLuecken: Tage mit früherem Fahrplan, denen nach ihrer Frist noch etwas fehlt (mu, nenneLuecke)
	fruehereLuecken map[Datum]versuch
	ganzMu          sync.Mutex              // höchstens ein Laden am Stück zugleich; vor ladeMu nehmen
	ganzWarten      atomic.Int32            // so viele Fahrpläne warten auf ganzMu
	ganzStop        context.CancelCauseFunc // bricht das laufende Laden am Stück ab (mu)
	ladungen        map[Datum]*tagLadung    // laufendes Laden je Tag; alle Anfragen nach dem Tag warten darauf (mu)
	karte           kartenSpeicher
	halte           kartenHalteSpeicher                                        // Halte der Karte (/karte/halte)
	linien          *zwischenspeicher.Speicher[linieSchluessel, []*linienNetz] // Linien der Karte (/karte/linie)
	baustellen      baustellenSpeicher                                         // Autobahn-Ereignisse der Karte (/karte/baustellen/{z}/{x}/{y})
	ebenen          map[string]any                                             // Ebenen der Karte aus weiteren Diensten (MitEbenen)
	linienEinmal    sync.Once
	nina            *Nina
	zeitraum        zeitraumSpeicher
	zusatz          []func(*frische.Mux) // weitere Routen, etwa der Abfrage-Editor
	intern          []func(*frische.Mux) // weitere Routen nur am internen Port
	start           startSpeicher
	dateiMu         sync.Mutex     // Lesen der Tagesdateien nacheinander, unabhängig vom Laden aus ClickHouse (ladeMu)
	reise           reiseSpeicher  // Reisezeiten abgeschlossener Tage
	plaetze         rechenplaetze  // begrenzt, wie viele Reisen zugleich rechnen
	auftraege       reiseAuftraege // laufende und kürzlich fertige Rechnungen der Reisezeiten
	prognose        prognoseSpeicher

	vorfahrt vorfahrt               // Reisen der Seite vor denen der API
	sammler  []prometheus.Collector // weitere Werte unter /metrics (MitMetriken)

	oberflaeche *oberflaeche.Oberflaeche // Seiten und Dateien der Oberfläche (MitOberflaeche)
	nutzung     *nutzung.Zaehler         // zählt die Nutzung der öffentlichen Seiten (MitNutzung), nil: aus
	sperre      *sperre.Sperre           // weist Besucher aus gesperrten Ländern ab (MitSperre), nil: aus
	live        liveSpeicher             // Livezahlen der Sicht „Zahlen“ (/start/live)
	fahrzeuge   fahrzeugSpeicher         // Stände der Fahrzeugkarte (/karte/fahrzeuge)
	// Antworten von Reise über abgeschlossene Tage (auskunft.reise_einzeln_speicher_mb)
	reisen           *zwischenspeicher.Speicher[reiseSchluessel, gemerkt[*Antwort]]
	reisenGleiche    rechnungen[reiseSchluessel, *Antwort]
	betreiber        *betreiberRegeln // Namen der Unternehmen (MitBetreibern), nil: wie im Fahrplan
	planAbdruck      uint64           // Abdruck des Echtzeitplans für die Tagesdateien
	tagDateienMu     sync.Mutex       // je ein Schreiben einer Tagesdatei zugleich
	tagDateienLaufen sync.WaitGroup   // laufende Schreiben (Tests warten darauf)

	// gemeinden nennt die Gemeinde einer Stelle für die Namenssuche (MitGemeinden), nil bis die Grenzen geladen sind
	gemeinden   atomic.Pointer[func(lat, lon float64) string]
	namenFolgen atomic.Bool   // NamenFolgen
	beiwerk     atomic.Uint64 // BeiwerkNeu
	anlauf      int64         // Unix-Nanosekunden, für datenVersion
	// stationen: Namen der Halte in den Fakten (benenneStationen), nil bis zur ersten Runde des Faktenschreibers
	stationen atomic.Pointer[stationsnamen]
	// strecken: Länge jeder Fahrt des Fahrplans (FahrtStrecke), bei der ersten Frage im Hintergrund gerechnet;
	// streckenLaufen: Es rechnet gerade jemand
	strecken       atomic.Pointer[fahrtStrecken]
	streckenLaufen atomic.Bool
	streckenErst   atomic.Int64 // Unix-Nanosekunden: Nach einem Absturz rechnet vorher niemand wieder
}

func NeueAuskunft(e einstellungen.Auskunft, q Quelle, geo *Geo, log *slog.Logger) (*Auskunft, error) {
	zone, err := time.LoadLocation(e.Zeitzone)
	if err != nil {
		return nil, fmt.Errorf("auskunft.zeitzone %q ist unbekannt: %w", e.Zeitzone, err)
	}
	g, err := gattung.Lies(e.Gattungen)
	if err != nil {
		return nil, fmt.Errorf("auskunft.gattungen: %w", err)
	}
	plan, err := NeuerEchtzeitplan(e)
	if err != nil {
		return nil, err
	}
	nutzeragent := ""
	if geo != nil {
		nutzeragent = geo.Nutzeragent
	}
	if geo != nil && geo.Laender == nil {
		geo.Laender = e.PhotonLaender
	}
	return &Auskunft{anlauf: time.Now().UnixNano(), geladen: make(chan struct{}), e: e, q: q, geo: geo, log: log, zone: zone, jetzt: time.Now, gattungen: g, echtzeit: plan, tage: map[Datum]*Zeitleiste{}, genutzt: map[Datum]time.Time{},
		ladungen: map[Datum]*tagLadung{}, versuche: map[tagSache]versuch{}, planAbdruck: planAbdruck(plan), plaetze: neueRechenplaetze(e),
		reisen: zwischenspeicher.NeuerSpeicher[reiseSchluessel, gemerkt[*Antwort]](speicherReiseEinzeln, int64(e.ReiseEinzelnSpeicherMB)<<20),
		karte:  kartenSpeicher{lagen: zwischenspeicher.NeuerSpeicher[kartenSchluessel, gemerkt[*Kartenlage]](speicherKarte, int64(e.KarteZwischenspeicherMB)<<20)},
		nina:   NeueNina(e.NinaURL, e.NinaQuellen, e.NinaAbstand.D(), e.NinaMax, nutzeragent, e.GeoZeitlimit.D())}, nil
}

// MitGemeinden gibt der Namenssuche die Gemeinden (BKG VG250): Ein Halt passt dann auch, wenn die Stadt nur in
// seiner Gemeinde steht („Stuttgart Hbf“ für den Halt „Hauptbahnhof“ des VVS). Ohne sie sucht die Auskunft nur im
// Namen.
func (a *Auskunft) MitGemeinden(g func(lat, lon float64) string) {
	a.gemeinden.Store(&g)
	a.BeiwerkNeu()
}

// NamenFolgen sagt, ob zu jedem Fahrplan Namen der Stationen gehören, also Gemeinden eingestellt sind. Bis sie stehen, ist jede
// Antwort vorläufig.
func (a *Auskunft) NamenFolgen(ja bool) { a.namenFolgen.Store(ja) }

// NamenStehen meldet, ob die Namen der Stationen zum geltenden Fahrplan da sind oder keine kommen.
func (a *Auskunft) NamenStehen() bool {
	if !a.namenFolgen.Load() {
		return true
	}
	x := a.stationen.Load()
	return x != nil && a.istGeltend(x.p)
}

// BenenneStationen legt die Namen der Stationen zum geltenden Fahrplan an. Aufruf, sobald die Gemeinden da sind.
func (a *Auskunft) BenenneStationen() {
	a.mu.RLock()
	p := a.p
	a.mu.RUnlock()
	if p != nil {
		a.benenneStationen(p)
	}
}

func (a *Auskunft) gemeindeAn(lat, lon float64) (string, bool) {
	g := a.gemeinden.Load()
	if g == nil {
		return "", false
	}
	return (*g)(lat, lon), true
}

// findeOrt löst Start oder Ziel auf und sagt, in welcher Gemeinde es liegt und welche anderen Städte gemeint sein können.
func (a *Auskunft) findeOrt(ctx context.Context, rolle, text string, p *Fahrplan, n *Netz) (Ort, error) {
	var auch []int32
	o, err := a.geo.Finde(ctx, text, p, func(t string) (int32, bool) {
		h, andere, ok := n.sucheHalt(t)
		auch = andere
		return h, ok
	})
	if err != nil {
		var st geoStoerung
		if errors.As(err, &st) && ctx.Err() == nil {
			a.log.Warn("Adresssuche gestört", "fehler", st.ursache)
		}
		return o, EingabeFehler{fmt.Errorf("%s: %w", rolle, err)}
	}
	o.Gemeinde, _ = a.gemeindeAn(o.Lat, o.Lon)
	if o.Herkunft == "haltestelle" {
		for _, h := range auch {
			w := OrtWahl{Eingabe: "halt:" + p.Halte[h].ID, Name: p.Halte[h].Name}
			w.Gemeinde, _ = a.gemeindeAn(p.Halte[h].Lat, p.Halte[h].Lon)
			o.Auch = append(o.Auch, w)
		}
	}
	return o, nil
}

// findeWeg löst Start und Ziel einer Reise auf; derselbe Halt für beides ist keine Reise.
func (a *Auskunft) findeWeg(ctx context.Context, von, nach string, p *Fahrplan, n *Netz) (start, ziel Ort, err error) {
	if start, err = a.findeOrt(ctx, "Start", von, p, n); err != nil {
		return
	}
	if ziel, err = a.findeOrt(ctx, "Ziel", nach, p, n); err != nil {
		return
	}
	if start.Halt >= 0 && ziel.Halt >= 0 && ort(p, start.Halt) == ort(p, ziel.Halt) {
		err = EingabeFehler{errors.New("Start und Ziel sind derselbe Halt. Wähl ein anderes Ziel.")}
	}
	return
}

// Lauf lädt den Fahrplan und hält ihn und die Echtzeit der geladenen Tage aktuell, bis ctx endet.
func (a *Auskunft) Lauf(ctx context.Context) {
	if a.e.ReiseZeitenMaxTage+2 > a.e.TageImSpeicher {
		a.log.Warn("Reise rechnet über mehr Tage, als im Speicher bleiben: jede neue Strecke lädt dann ältere Tage nach und wird langsam. auskunft.tage_im_speicher auf reise_zeiten_max_tage + 2 (heute und morgen) setzen und echtzeit_max_aenderungen passend anheben",
			"reise_zeiten_max_tage", a.e.ReiseZeitenMaxTage, "tage_im_speicher", a.e.TageImSpeicher)
	}
	go a.reiseNachts(ctx)
	go a.messeLive(ctx)
	go a.messeDatenstand(ctx)
	go a.fahrzeugeVoraus(ctx)
	a.raeumeTagDateien(true)
	go a.imTakt(ctx, func() {
		if err := a.ladeNach(ctx); err != nil && ctx.Err() == nil {
			a.log.Error("Echtzeit nicht vollständig nachgeladen; jeder Tag versucht es für sich wieder", "fehler", err)
		}
	})
	go a.imTakt(ctx, func() {
		if _, err := a.ladeFaellige(ctx); err != nil && ctx.Err() == nil {
			a.log.Warn("Tag nicht am Stück geladen; er lädt weiter jede Minute nach und versucht es in wachsendem Abstand wieder", "fehler", err)
		}
	})
	a.imTakt(ctx, func() {
		if err := a.aktualisiereFahrplan(ctx); err != nil && ctx.Err() == nil {
			a.log.Error("Fahrplan nicht aktualisiert; der bisherige gilt weiter", "fehler", err)
		}
		if a.e.Vorladen {
			a.vorladen(ctx)
		}
		a.meldeGeladen()
	})
}

// meldeGeladen schließt a.geladen nach dem ersten Durchlauf, in dem alles für „jetzt“ da ist; die vorab geladenen Tage sind
// dann auch da.
func (a *Auskunft) meldeGeladen() {
	if len(a.Fehlt()) == 0 {
		a.geladenEinmal.Do(func() { close(a.geladen) })
	}
}

// WarteOeffentlich wartet, bis die öffentlichen Seiten Verbindungen annehmen sollen (auskunft.oeffentlich_ab). false: ctx
// endete vorher. Danach bleibt die Auskunft offen, auch wenn ein neuer Fahrplan lädt.
func (a *Auskunft) WarteOeffentlich(ctx context.Context) bool {
	switch a.e.OeffentlichAb {
	case "geladen":
		select {
		case <-a.geladen:
		case <-ctx.Done():
		}
	case "bereit":
		t := time.NewTicker(100 * time.Millisecond)
		defer t.Stop()
		for len(a.Fehlt()) > 0 && ctx.Err() == nil {
			select {
			case <-t.C:
			case <-ctx.Done():
			}
		}
	}
	return ctx.Err() == nil
}

// Aktualisiere lädt eine neue Fahrplanversion und neue Echtzeit der offenen Tage. Scheitert der Fahrplan, laden die Tage trotzdem.
func (a *Auskunft) Aktualisiere(ctx context.Context) error {
	err := a.aktualisiereFahrplan(ctx)
	return errors.Join(err, a.ladeNach(ctx))
}

// aktualisiereFahrplan lädt eine neue Fahrplanversion und tauscht sie gegen die bisherige.
func (a *Auskunft) aktualisiereFahrplan(ctx context.Context) (err error) {
	defer func() {
		text := ""
		if err != nil {
			text = err.Error()
		}
		a.mu.Lock()
		a.fehler = text
		a.mu.Unlock()
	}()
	var v string
	if err = absturz.Sicher(a.log, "Suche nach einem neuen Fahrplan", func() (err error) {
		v, err = a.q.NeuesteVersion(ctx, a.e.FahrplanQuelle)
		return err
	}); err != nil {
		return err
	}
	a.mu.RLock()
	alt := a.p
	a.mu.RUnlock()
	heute := DatumAus(a.jetzt().In(a.zone))
	if alt != nil && (alt.Version == v || a.spaeter.version == v && heute < a.spaeter.ab) { // der zweite: schon angesehen, gilt erst ab a.spaeter.ab
		return nil
	}
	if alt != nil && a.jetzt().Before(a.planVersuch.naechster) {
		return errors.New(a.planVersuch.text)
	}
	if err := a.tauscheFahrplan(ctx, alt, v, heute); err != nil {
		if ctx.Err() == nil {
			a.planVersuch.scheitert(a.jetzt(), err, a.e.Nachladen.D(), a.e.EchtzeitGanzTakt.D())
		}
		return err
	}
	a.planVersuch = versuch{}
	return nil
}

// tauscheFahrplan lädt die Version v neben dem bisherigen Fahrplan und setzt sie an seine Stelle.
//
// Stürzt es ab, gilt der bisherige weiter, und der nächste Versuch folgt in wachsendem Abstand: Bis zum Tausch hängt nichts am neuen.
func (a *Auskunft) tauscheFahrplan(ctx context.Context, alt *Fahrplan, v string, heute Datum) (err error) {
	defer a.fange("Laden des Fahrplans", &err)
	// Rechnet dabei noch eine Reise, reicht der Speicher nicht. Erst die Plätze, dann ladeMu: Eine rechnende Reise wartet selbst
	// auf Tage, die unter ladeMu laden.
	frei, err := a.plaetze.alle(ctx)
	if err != nil {
		return err
	}
	defer frei()
	defer a.halteGanzAn()()
	a.ladeMu.Lock()
	defer a.ladeMu.Unlock()
	start := time.Now()
	if alt != nil {
		a.gibTageFrei()
	}
	p, ausDatei, err := a.holeFahrplan(ctx, v)
	if err != nil {
		return err
	}
	if ab, ok := p.giltErstAb(heute); ok {
		if alt != nil && alt.deckt(heute) == nil { // sonst wären Tafel und Karte bis dahin leer
			a.spaeter = spaetererPlan{v, ab}
			a.log.Info("Neuer Fahrplan gilt noch nicht; bis dahin bleibt der bisherige", "version", v, "ab", ab.String(), "bisher", alt.Version)
			if !ausDatei {
				a.speichereFahrplan(p)
			}
			return nil
		}
		if alt == nil {
			if q := a.fahrplanVorher(ctx, v, heute); q != nil {
				a.spaeter = spaetererPlan{v, ab}
				a.log.Info("Der neueste Fahrplan gilt noch nicht; bis dahin gilt der davor", "version", v, "ab", ab.String(), "bis_dahin", q.Version)
				p, v, ausDatei = q, q.Version, true // die Datei gehört dem neuesten
			}
		}
	}
	// Musterindex für Tafel, Karte und Suche, bevor die erste Anfrage kommt; neben den Fußwegen gebaut (je rund 1,3 s)
	indexFertig := make(chan error, 1)
	go func() {
		indexFertig <- absturz.Sicher(a.log, "Bau des Musterindex", func() error { p.index(); return nil })
	}()
	n := NeuesNetz(p, a.e)
	n.gemeinde = a.gemeindeAn
	if err := <-indexFertig; err != nil {
		return err
	}
	r := NeuerRouter(p, n, a.e)
	var namen *stationsnamen // gleich mit, damit gleichnamige Halte nach dem Tausch nicht ohne Stadt dastehen
	if g := a.gemeinden.Load(); g != nil {
		namen = baueStationsnamen(p, *g, float64(a.e.BahnhofUmkreis))
	}
	if a.e.SpeicherZurueckgeben {
		defer debug.FreeOSMemory() // nach dem Tausch: der alte Fahrplan ist dann frei
	}
	a.mu.Lock()
	a.p, a.n, a.r = p, n, r
	a.tage, a.genutzt, a.versuche = map[Datum]*Zeitleiste{}, map[Datum]time.Time{}, map[tagSache]versuch{}
	a.mu.Unlock()
	if namen != nil {
		a.stationen.Store(namen)
	}
	a.vergissFahrplan(p)
	a.BeiwerkNeu()
	if namen == nil {
		a.benenneStationen(p) // die Gemeinden kamen vielleicht, während er lud
	}
	a.log.Info("Fahrplan geladen", "version", v, "fahrten", len(p.Fahrten), "halte", len(p.Halte), "aus_datei", ausDatei, "sekunden", int(time.Since(start).Seconds()))
	if !ausDatei {
		a.speichereFahrplan(p)
	}
	return nil
}

// holeFahrplan liefert die Version v fertig hergerichtet, aus der Fahrplandatei oder aus ClickHouse.
func (a *Auskunft) holeFahrplan(ctx context.Context, v string) (p *Fahrplan, ausDatei bool, err error) {
	if p, ausDatei = a.ladeFahrplanDatei(v); !ausDatei {
		a.log.Info("Fahrplan wird geladen", "quelle", a.e.FahrplanQuelle, "version", v)
		if p, err = a.ladeFahrplan(ctx, v); err != nil {
			return nil, false, err
		}
	}
	a.bereiteVor(p)
	return p, ausDatei, nil
}

// versionenQuelle nennt die Fahrplanversion vor einer anderen, leer: keine (ClickHouse).
type versionenQuelle interface {
	VersionVor(ctx context.Context, quelle, version string) (string, error)
}

// fahrplanVorherHoechstens: so viele frühere Versionen sieht ein Start an, wenn die neueste erst später gilt.
const fahrplanVorherHoechstens = 5

// fahrplanVorher sucht nach einem Start die jüngste Version vor v, die heute eine Fahrt hat; nil: keine.
func (a *Auskunft) fahrplanVorher(ctx context.Context, v string, heute Datum) *Fahrplan {
	q, ok := a.q.(versionenQuelle)
	for i := 0; ok && i < fahrplanVorherHoechstens; i++ {
		var err error
		if v, err = q.VersionVor(ctx, a.e.FahrplanQuelle, v); err != nil || v == "" {
			if err != nil {
				a.log.Warn("Kein früherer Fahrplan geladen; der neueste gilt, obwohl er heute keine Fahrt hat", "fehler", err)
			}
			return nil
		}
		p, _, err := a.holeFahrplan(ctx, v)
		if err != nil {
			a.log.Warn("Früherer Fahrplan nicht geladen; der davor ist dran", "version", v, "fehler", err)
			continue
		}
		if p.deckt(heute) == nil {
			return p
		}
	}
	return nil
}

// spaetererPlan ist eine Version, die am Tag ihres Ladens noch keine Fahrt hatte, und der erste Tag, an dem sie eine hat.
type spaetererPlan struct {
	version string
	ab      Datum
}

// bereiteVor richtet einen geladenen Fahrplan her: unmögliche Fahrten, Namen der Unternehmen, doppelte Fahrten.
func (a *Auskunft) bereiteVor(p *Fahrplan) {
	if n := p.begrenzeBeginn(int32(a.e.SollzeitSpaetesterBeginn.D().Seconds())); n > 0 {
		a.log.Warn("Fahrten mit unmöglichen Sollzeiten ausgelassen (Beginn nach auskunft.sollzeit_spaetester_beginn)", "fahrten", n)
	}
	p.benenneBetreiber(a.betreiber)
	p.sucheDoppelte(a.e.DoppelteFahrtenMeter)
	if n := len(p.weicht); n > 0 {
		a.log.Info("Fahrten, die der Fahrplan unter zwei Unternehmen nennt; je Tag zählt eine davon", "fahrten", n)
	}
}

// ladeFrueheren lädt eine frühere Version des Fahrplans und den Tag d dazu, neben dem geltenden und ohne ihn zu ersetzen: für
// einen Tag, der noch offen ist und im geltenden nicht mehr vorkommt. Bis der Aufrufer frei ruft, rechnet keine Reise und lädt
// kein Tag am Stück: Zwei Fahrpläne zugleich brauchen rund ein Gigabyte mehr, solange beide da sind. Kam dabei noch etwas an, kommt
// errUnruhig, mit hinnehmen der Tag samt dem, was sich nachholen ließ.
func (a *Auskunft) ladeFrueheren(ctx context.Context, version string, d Datum, hinnehmen bool) (p *Fahrplan, z *Zeitleiste, frei func(), err error) {
	plaetze, err := a.plaetze.alle(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	weiter := a.halteGanzAn()
	gib := func() { weiter(); plaetze() }
	defer func() {
		if err != nil {
			gib()
		}
	}()
	a.ladeMu.Lock()
	defer a.ladeMu.Unlock()
	if p, err = a.ladeFahrplan(ctx, version); err != nil {
		return nil, nil, nil, err
	}
	a.bereiteVor(p)
	z = NeueZeitleisteMit(d, int(a.e.EchtzeitAbrufRaster.D().Seconds()))
	z.geladen = a.jetzt()
	unveraendert := a.beobachte(ctx, p, d)
	if err = a.ladeEchtzeit(ctx, p, z); err != nil {
		return nil, nil, nil, err
	}
	ganz := unveraendert()
	if !ganz { // aus ihm werden gleich endgültige Fakten
		if !hinnehmen {
			return nil, nil, nil, errUnruhig
		}
		a.log.Warn("Tag schließt mit dem, was er hat: Bis drei Tage nach seinem Ende lud er nicht in Ruhe am Stück", "tag", d.String(), "fahrplan", version)
		if fehler := a.holeRest(ctx, p, z); fehler != nil {
			if err = ctx.Err(); err != nil { // der Dienst endet
				return nil, nil, nil, err
			}
			a.log.Warn("Auch das letzte Nachholen eines Tages scheiterte; er schließt mit dem, was er am Stück geladen hat", "tag", d.String(), "fehler", fehler)
		}
	}
	z.setzeDoppelte(p, p.doppelteAm(d))
	z.Abschliessen()
	z.endgueltig.Store(ganz)
	return p, z, gib, nil
}

// fahrplanLadenHoechstens: Solange ein Fahrplan lädt, wartet das Laden ganzer Tage. Er braucht rund eine halbe Minute.
const fahrplanLadenHoechstens = 15 * time.Minute

// ladeFahrplan lädt die Version v aus ClickHouse und bereitet sie vor: Typen der Linien ohne Gleis, Sollzeiten aus
// auskunft.sollzeiten_ersatz, Gattungen aus IRIS. Das Ergebnis kommt in die Fahrplandatei.
func (a *Auskunft) ladeFahrplan(ctx context.Context, v string) (*Fahrplan, error) {
	ctx, stop := context.WithTimeout(ctx, fahrplanLadenHoechstens)
	defer stop()
	p, err := a.q.LadeFahrplan(ctx, a.e.FahrplanQuelle, v, a.zone)
	if err != nil {
		return nil, err
	}
	if a.e.LinienOhneGleis && a.e.KarteStreckenDatei != "" {
		if d, err := gleise.LiesDateiStrecken(a.e.KarteStreckenDatei); err == nil {
			a.log.Info("Linien ohne Gleis mit neuem Typ geführt (linien_ohne_gleis der Streckendatei)", "linien", p.SetzeTypen(d.LinienOhneGleis), "in_datei", len(d.LinienOhneGleis))
		}
	}
	if flach := p.MarkiereOhneSollzeiten(a.e.SollzeitenMindesthalte); flach > 0 {
		if sq, ok := a.q.(sollQuelle); ok && len(a.e.SollzeitenErsatz) > 0 {
			beginn := time.Now()
			ersetzt, err := ErsetzeSollzeiten(ctx, p, sq, a.e.SollzeitenErsatz, a.echtzeit.Regeln, int32(a.e.SollzeitenToleranz.D().Seconds()), a.e.SollzeitenAnteil)
			if err != nil {
				a.log.Warn("Sollzeiten aus auskunft.sollzeiten_ersatz nicht übernommen; die Fahrten bleiben ohne Sollzeiten", "fehler", err)
			}
			a.log.Info("Sollzeiten übernommen", "quellen", a.e.SollzeitenErsatz, "fahrten", ersetzt, "von", flach,
				"mit_eigenen_positionen", p.eigenePositionen, "sekunden", int(time.Since(beginn).Seconds()))
		}
		if rest := p.OhneSollzeiten(); rest > 0 {
			a.log.Warn("Fahrten ohne verwertbare Sollzeiten (an allen Halten dieselbe Zeit); sie zählen nicht in Pünktlichkeit, Karte und Reisen",
				"fahrten", rest, "anteil_prozent", 100*rest/max(len(p.Fahrten), 1))
		}
	}
	if iq, ok := a.q.(irisQuelle); ok && len(a.e.IRISGattungen) > 0 {
		g, err := iq.IRISGattungen(ctx, a.e.IRISGattungen)
		if err != nil {
			a.log.Warn("Gattungen aus IRIS nicht geladen; Fernverkehrslinien behalten ihre Nummer ohne Gattung", "fehler", err)
		} else {
			a.log.Info("Gattungen aus IRIS übernommen", "zugnummern", len(g), "fahrten", p.BenenneNachGattung(g))
		}
	}
	p.packeTexte()
	return p, nil
}

// schliesseAb legt einen Tag, der nicht mehr nachgeladen wird, kompakt ab (Zeitleiste.Abschliessen) und schreibt
// ihn in die Tagesdateien (auskunft.tag_dateien), wenn er vollständig ist.
func (a *Auskunft) schliesseAb(p *Fahrplan, z *Zeitleiste, vollstaendig bool) {
	start := time.Now()
	z.Abschliessen()
	z.endgueltig.Store(vollstaendig)
	aenderungen, _ := z.Umfang()
	if a.e.SpeicherZurueckgeben {
		debug.FreeOSMemory()
	}
	a.log.Info("Echtzeit eines Tages kompakt abgelegt", "tag", z.Datum.String(), "aenderungen", aenderungen, "millisekunden", time.Since(start).Milliseconds())
	if vollstaendig {
		a.speichereTag(p, z)
	}
}

// tagLadung ist das laufende Laden eines Tages; z und err gelten, sobald fertig geschlossen ist.
type tagLadung struct {
	p      *Fahrplan
	fertig chan struct{}
	z      *Zeitleiste
	err    error
}

// tag liefert die Zeitleiste eines Betriebstags und lädt sie bei Bedarf. Das Laden hängt nicht an ctx:
// Endet die Anfrage vorher, kehrt nur sie zurück; der Tag lädt bis auskunft.tag_laden_zeitlimit weiter
// und kommt in den Speicher. Weitere Anfragen nach demselben Tag warten auf dieses eine Laden.
func (a *Auskunft) tag(ctx context.Context, p *Fahrplan, d Datum) (*Zeitleiste, error) {
	z, err := a.holeTag(ctx, p, d)
	if err == nil {
		notiere(ctx, z)
	}
	return z, err
}

// holeTag ist tag, ohne die Zeitleiste in der Herkunft zu nennen: für Aufrufer, die sie vielleicht nicht nehmen.
func (a *Auskunft) holeTag(ctx context.Context, p *Fahrplan, d Datum) (*Zeitleiste, error) {
	a.mu.Lock()
	if z := a.tage[d]; z != nil && a.p == p {
		if nachrangAus(ctx) == nil { // Fragen der API halten keinen Tag im Speicher
			a.genutzt[d] = time.Now()
		}
		if z.ohnePlan && !z.endgueltig.Load() && a.vorbei(p, d) { // er kam außerhalb des Fahrplans in den Speicher und ging inzwischen vorbei
			z.fassung.Add(1)
			z.endgueltig.Store(true)
		}
		a.mu.Unlock()
		speicherTage.Zugriff(true)
		return z, nil
	}
	speicherTage.Zugriff(false)
	l := a.ladungen[d]
	if l == nil || l.p != p {
		if v := a.versuche[tagSache{d, tagErstesLaden}]; a.p == p && a.jetzt().Before(v.naechster) { // sonst hielte jede Anfrage danach die anderen Tage auf
			a.mu.Unlock()
			return nil, fmt.Errorf("Die Echtzeit für den %s ließ sich %d-mal nicht laden, der nächste Versuch folgt um %s Uhr: %s", d, v.fehler, v.naechster.In(a.zone).Format("15:04"), v.text)
		}
		l = &tagLadung{p: p, fertig: make(chan struct{})}
		a.ladungen[d] = l
		go a.ladeTag(context.WithoutCancel(ctx), l, d)
	}
	a.mu.Unlock()
	select {
	case <-l.fertig:
		return l.z, l.err
	case <-ctx.Done():
		return nil, fmt.Errorf("Die Anfrage endete, bevor die Echtzeit für den %s geladen war; das Laden läuft weiter, die nächste Anfrage findet den Tag im Speicher: %w", d, context.Cause(ctx))
	}
}

// ladeTag lädt einen Tag für alle wartenden Anfragen und legt ihn in den Speicher.
func (a *Auskunft) ladeTag(basis context.Context, l *tagLadung, d Datum) {
	z, err := a.ladeTagGesperrt(basis, l.p, d)
	if err != nil {
		a.log.Warn("Echtzeit eines Tages nicht geladen; die nächste Anfrage nach dem Tag lädt neu, nach mehreren Fehlern in wachsendem Abstand", "tag", d.String(), "fehler", err)
		a.scheitert(d, tagErstesLaden, err)
	} else {
		a.gelingt(d, tagErstesLaden)
	}
	a.mu.Lock()
	if a.ladungen[d] == l {
		delete(a.ladungen, d)
	}
	if err == nil && a.p == l.p { // sonst Fahrplan inzwischen gewechselt: nur für die wartenden Anfragen
		a.tage[d], a.genutzt[d] = z, genutztBeimLaden(basis)
		a.verdraenge(d)
	}
	a.mu.Unlock()
	l.z, l.err = z, err
	close(l.fertig)
}

// ladeTagGesperrt lädt unter ladeMu, damit Tage nacheinander laden und der Speicher nicht kurzzeitig
// über die Grenze steigt. Die Zeitgrenze zählt ab dem Beginn des Ladens, das Warten davor zählt nicht.
// Abgeschlossene Tage kommen aus ihrer Datei, ohne auf das Laden aus ClickHouse zu warten.
func (a *Auskunft) ladeTagGesperrt(basis context.Context, p *Fahrplan, d Datum) (z *Zeitleiste, err error) {
	defer func() {
		if r := recover(); r != nil { // läuft ohne Anfrage: ein Fehler beim Laden darf den Dienst nicht beenden
			a.log.Error("Laden der Echtzeit eines Tages abgestürzt", "tag", d.String(), "fehler", r, "stapel", string(debug.Stack()))
			z, err = nil, fmt.Errorf("Das Laden der Echtzeit für den %s ist an einem internen Fehler gescheitert. Später erneut versuchen; besteht das Problem weiter, das Log des Dienstes auskunft prüfen.", d)
		}
	}()
	defer func() { // auch für Tage aus ihrer Datei
		if z != nil {
			z.setzeDoppelte(p, p.doppelteAm(d))
		}
	}()
	if a.vorbei(p, d) { // lädt nicht mehr nach
		if z, ok := a.ladeAusDatei(p, d); ok {
			return z, nil
		}
	}
	a.ladeMu.Lock()
	defer a.ladeMu.Unlock()
	a.mu.RLock()
	z = a.tage[d]
	gleich := a.p == p
	a.mu.RUnlock()
	if z != nil && gleich {
		return z, nil
	}
	if p.Gueltig(d) != nil { // der Fahrplan kennt an dem Tag keine Fahrt, etwa am Vortag seines ersten Tages: nichts zu laden (#19)
		z = NeueZeitleisteMit(d, int(a.e.EchtzeitAbrufRaster.D().Seconds()))
		z.Abschliessen()
		z.ohnePlan = true
		z.endgueltig.Store(a.vorbei(p, d)) // für diesen Fahrplan; ein anderer kennt den Tag vielleicht (bleibt)
		return z, nil
	}
	grenze := a.e.TagLadenZeitlimit.D()
	ctx, stop := context.WithTimeout(basis, grenze)
	defer stop()
	start := time.Now()
	z = NeueZeitleisteMit(d, int(a.e.EchtzeitAbrufRaster.D().Seconds()))
	z.geladen = a.jetzt()
	z.anfang = z.geladen
	zu := !z.geladen.Before(a.vorbeiAb(p, d)) // erst hier: Vielleicht endete der Tag, während ein anderer lud
	z.frisch.Store(z.geladen.Unix())
	unveraendert := func() bool { return false }
	if zu {
		unveraendert = a.beobachte(ctx, p, d)
	}
	if err := a.q.LadeEchtzeit(ctx, p, z, a.echtzeit); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, fmt.Errorf("Die Echtzeit für den %s war nach %s (auskunft.tag_laden_zeitlimit) nicht fertig geladen. Später erneut versuchen; tritt das öfter auf, ClickHouse prüfen oder auskunft.tag_laden_zeitlimit erhöhen: %w", d, grenze, err)
		}
		return nil, err
	}
	if zu = unveraendert(); !zu { // sonst ist alles da
		if err := a.holeRest(basis, p, z); err != nil {
			a.log.Warn("Nach dem ersten Laden eines Tages fehlt vielleicht, was dabei ankam; er bleibt offen und lädt es nach", "tag", d.String(), "fehler", err)
		}
	}
	z.Straffe()
	if zu {
		a.schliesseAb(p, z, true)
	}
	if a.e.SpeicherZurueckgeben {
		debug.FreeOSMemory() // frei gewordenen Speicher dem System zurückgeben, statt ihn bis zum nächsten Bedarf zu halten
	}
	tagLadenClickHouse.Observe(time.Since(start).Seconds())
	zeilen, unpassend := z.Umfang()
	a.log.Info("Echtzeit eines Tages geladen", "tag", d.String(), "aenderungen", zeilen, "unpassend", unpassend, "sekunden", int(time.Since(start).Seconds()))
	return z, nil
}

func (a *Auskunft) ladeAusDatei(p *Fahrplan, d Datum) (*Zeitleiste, bool) {
	a.dateiMu.Lock()
	defer a.dateiMu.Unlock()
	beginn := time.Now()
	z, ok := a.ladeTagDatei(p, d)
	if ok {
		tagLadenDatei.Observe(time.Since(beginn).Seconds())
	}
	return z, ok
}

// Zustand für /health.
type Zustand struct {
	Bereit   bool   `json:"bereit"`
	Fahrplan string `json:"fahrplan,omitempty"`
	Fahrten  int    `json:"fahrten"`
	// OhneSollzeiten: Fahrten mit derselben Soll-Zeit an allen Halten (auskunft.sollzeiten_mindesthalte)
	OhneSollzeiten int          `json:"fahrten_ohne_sollzeiten"`
	Halte          int          `json:"halte"`
	Tage           []TagZustand `json:"tage"`
	Fehler         string       `json:"fehler,omitempty"`
	Veraltet       []string     `json:"veraltet"` // offene Tage, deren Echtzeit nicht mehr nachlädt
	Luecken        []string     `json:"luecken"`  // geschlossene Tage, die noch nie ganz luden: Ihre Fakten bleiben so lange vorläufig
}

type TagZustand struct {
	Datum       string `json:"datum"`
	Aenderungen int    `json:"aenderungen"`
	Unpassend   int    `json:"unpassend"`
	// je Quelle: Fahrten mit Echtzeit, gewichene Angaben, Angaben ohne Halt, Zuordnung fremder Fahrten
	Fahrten   map[string]int             `json:"fahrten_je_quelle"`
	Gewichen  map[string]int             `json:"gewichen"`
	OhneHalt  map[string]int             `json:"ohne_halt"`
	Zuordnung map[string]Zuordnungsstand `json:"zuordnung"`
	// Abgeschlossen: lädt nicht mehr nach. Sonst: letztes Nachladen, letztes Laden am Stück und was daran gerade scheitert
	Abgeschlossen bool       `json:"abgeschlossen"`
	Nachgeladen   *time.Time `json:"nachgeladen,omitempty"`
	AmStueck      *time.Time `json:"am_stueck,omitempty"`
	Fehler        []string   `json:"fehler,omitempty"`
}

func (a *Auskunft) Zustand() Zustand {
	a.mu.RLock() // nur zum Abschreiben: Wer hier wartet, hält jede andere Anfrage auf
	p, tage, versuche := a.p, maps.Clone(a.tage), maps.Clone(a.versuche)
	z := Zustand{Bereit: p != nil, Fehler: a.fehler, Tage: []TagZustand{}, Luecken: []string{}}
	fruehere := maps.Clone(a.fruehereLuecken)
	a.mu.RUnlock()
	nenne := func(d Datum, v versuch) {
		s := "Echtzeit " + d.String() + " hat Lücken"
		if v.fehler > 0 {
			s += fmt.Sprintf(", nächster Versuch %s: %s", v.naechster.In(a.zone).Format("02.01.2006 15:04"), v.text)
		}
		z.Luecken = append(z.Luecken, s)
	}
	for d, v := range fruehere {
		nenne(d, v)
	}
	z.Veraltet = a.Veraltet()
	if p != nil {
		z.Fahrplan, z.Fahrten, z.Halte = p.Quelle+" "+p.Version, len(p.Fahrten), len(p.Halte)
		z.OhneSollzeiten = p.OhneSollzeiten()
	}
	for d, t := range tage {
		n, u := t.Umfang()
		x := TagZustand{Datum: d.String(), Aenderungen: n, Unpassend: u, Fahrten: t.FahrtenJeQuelle(),
			Gewichen: t.Verdraengt(), OhneHalt: t.OhneHalt(), Zuordnung: t.Zuordnung(), Abgeschlossen: t.Abgeschlossen()}
		if !x.Abgeschlossen {
			nach, ganz := time.Unix(t.frisch.Load(), 0).In(a.zone), t.geladen.In(a.zone)
			x.Nachgeladen, x.AmStueck = &nach, &ganz
			for _, was := range []int{tagNachladen, tagAmStueck} {
				if v := versuche[tagSache{d, was}]; v.fehler > 0 {
					x.Fehler = append(x.Fehler, v.text)
				}
			}
		}
		if a.luecken(p, t) {
			nenne(d, versuche[tagSache{d, tagLuecken}])
		}
		z.Tage = append(z.Tage, x)
	}
	sort.Strings(z.Luecken)
	sort.Slice(z.Tage, func(i, j int) bool { return z.Tage[i].Datum < z.Tage[j].Datum })
	return z
}

// Fehlt nennt, was noch geladen werden muss, bevor die Auskunft Besucher bedienen soll: den Fahrplan und die Echtzeit
// der Tage, die Karte und Tafel für „jetzt“ brauchen. Leer: bereit.
func (a *Auskunft) Fehlt() []string {
	a.mu.RLock()
	p := a.p
	a.mu.RUnlock()
	if p == nil {
		return []string{"Fahrplan"}
	}
	fehlt := []string{}
	for _, d := range a.kartenTage(p, a.jetzt()) {
		if p.Gueltig(d) != nil {
			continue
		}
		a.mu.RLock()
		z := a.tage[d]
		a.mu.RUnlock()
		if z == nil {
			fehlt = append(fehlt, "Echtzeit "+d.String())
		}
	}
	return fehlt
}

// ParseZeit liest RFC 3339 oder „JJJJ-MM-TT HH:MM“ in Ortszeit. Sekunden zählen: Um 8:05:30 ist der Zug um 8:05
// weg.
func (a *Auskunft) ParseZeit(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	for _, f := range []string{"2006-01-02 15:04", "2006-01-02T15:04", "2006-01-02 15:04:05"} {
		if t, err := time.ParseInLocation(f, s, a.zone); err == nil {
			return t, nil
		}
	}
	return time.Time{}, EingabeFehler{fmt.Errorf("Zeit %q ist nicht lesbar. Form: 2026-10-06 08:00 (Ortszeit) oder 2026-10-06T08:00:00+02:00.", s)}
}

// reiseSchluessel bezeichnet eine Reise im Zwischenspeicher: Fahrplan, Orte wie gefragt und Abfahrt.
type reiseSchluessel struct {
	plan      string // Fahrplan.kennung
	von, nach string
	ab        int64 // auf die Nanosekunde: Mit genau der Zeit ist gerechnet
}

// ReiseAbgeschlossen meldet, ob eine Reise ab ab nur abgeschlossene Tage berührt (vom Vortag bis zum Ende von
// auskunft.max_reisedauer); ihre Antwort ändert sich dann nicht mehr.
func (a *Auskunft) ReiseAbgeschlossen(ab time.Time) bool {
	return a.tagZu(DatumAus(ab.Add(a.e.MaxReisedauer.D()).In(a.zone)))
}

// Reise beantwortet eine Anfrage: Soll, realistisch, rückblickend bestmöglich. Reisen über abgeschlossene Tage kommen
// beim zweiten Mal aus dem Zwischenspeicher (auskunft.reise_einzeln_speicher_mb).
func (a *Auskunft) Reise(ctx context.Context, von, nach string, ab time.Time) (*Antwort, error) {
	a.mu.RLock()
	p := a.p
	a.mu.RUnlock()
	if p == nil {
		return nil, ErrNichtBereit
	}
	if !a.ReiseAbgeschlossen(ab) {
		return a.berechneReise(ctx, von, nach, ab)
	}
	k := reiseSchluessel{p.kennung(), von, nach, ab.UnixNano()}
	return merke(ctx, a, p, &a.reisenGleiche, k, false, func() (gemerkt[*Antwort], bool) { return a.reisen.Hole(k) },
		func(x gemerkt[*Antwort]) {
			b, _ := json.Marshal(x.wert)
			a.reisen.Lege(k, x, int64(len(b)))
		},
		func(ctx context.Context) (*Antwort, error) {
			return a.berechneReise(ctx, von, nach, ab)
		})
}

func (a *Auskunft) berechneReise(ctx context.Context, von, nach string, ab time.Time) (*Antwort, error) {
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
	d := DatumAus(ab.In(a.zone))
	if err := p.Gueltig(d); err != nil {
		return nil, EingabeFehler{err}
	}
	zugang, abgang := n.Zugang(start.Lat, start.Lon), n.Zugang(ziel.Lat, ziel.Lon)
	if len(zugang) == 0 {
		return nil, EingabeFehler{fmt.Errorf("Im Umkreis von %d m um den Start „%s“ hält nichts. Such dir einen Ort in der Nähe eines Halts.", a.e.ZugangRadius, start.Name)}
	}
	if len(abgang) == 0 {
		return nil, EingabeFehler{fmt.Errorf("Im Umkreis von %d m um das Ziel „%s“ hält nichts. Such dir einen Ort in der Nähe eines Halts.", a.e.ZugangRadius, ziel.Name)}
	}
	defer a.vorfahrt.seite()() // Rechnungen der API machen Platz
	frei, err := belege(ctx, a.plaetze.einzeln)
	if err != nil {
		return nil, err
	}
	defer frei()
	letzter := DatumAus(ab.Add(a.e.MaxReisedauer.D()).In(a.zone))
	var tage []Tag
	for t := d - 1; t <= letzter; t++ {
		z, err := a.tag(ctx, p, t)
		if err != nil {
			return nil, err
		}
		tage = append(tage, Tag{t, z})
	}
	t0 := ab.Unix()
	starts := make([]Startpunkt, len(zugang))
	for i, z := range zugang {
		starts[i] = Startpunkt{Halt: z.Halt, Bereit: t0 + int64(z.Dauer), Gehen: z.Dauer}
	}
	direkt := int32(-1)
	if g, ok := n.Direkt(start.Lat, start.Lon, ziel.Lat, ziel.Lon); ok {
		direkt = g
	}
	suche := Suche{Ab: t0, Start: starts, Ziel: abgang, Direkt: direkt, Tage: tage, Kontext: ctx}
	suche.Bis = Soll
	soll := r.Suche(suche)
	suche.Bis = Ist
	rueck := r.Suche(suche)
	reisender := NeuerReisender(r, tage, abgang)
	reisender.ctx = ctx
	real := reisender.Reise(t0, starts, direkt, soll)
	if real.Erreicht && (!rueck.Gefunden || (real.Ankunft-t0)/60 < (rueck.Ankunft-t0)/60) { // der erste Zug fuhr eine Minute zu früh, siehe erreicht
		rueck = Weg{Gefunden: true, Ankunft: real.Ankunft, Abschnitte: real.Abschnitte}
	}
	if err := ctx.Err(); err != nil { // eine abgebrochene Suche findet nichts; das ist keine Antwort
		return nil, err
	}

	b := antwortBauer{a: a, p: p, tage: tage, ctx: ctx}
	ant := &Antwort{Von: start, Nach: ziel, Abfahrt: ab.In(a.zone), Betriebstag: d.String(), Fahrplan: p.Quelle + " " + p.Version}
	ant.Soll = b.fassung(soll, t0, nil)
	ant.Rueckblickend = b.fassung(rueck, t0, nil)
	ant.Realistisch = b.fassung(Weg{Gefunden: real.Erreicht, Ankunft: real.Ankunft, Abschnitte: real.Abschnitte}, t0, &real)
	if soll.Gefunden {
		for _, f := range []*Fassung{&ant.Realistisch, &ant.Rueckblickend} {
			if f.Erreicht {
				m := int((f.ankunft - soll.Ankunft) / 60)
				f.GegenSollMin = &m
			}
		}
	}
	a.addTripPlatforms(ctx, ant)
	ant.OhneEchtzeitProzent = b.ohneEchtzeit(real.Abschnitte)
	if real.Ankunft > a.jetzt().Unix() || (!real.Erreicht && t0+int64(a.e.MaxReisedauer.D().Seconds()) > a.jetzt().Unix()) {
		ant.Hinweise = append(ant.Hinweise, "Die Reise reicht in die Zukunft oder läuft noch. Ist-Zeiten und realistische Ankunft beruhen auf dem bisher bekannten Stand.")
	}
	if ant.OhneEchtzeitProzent > 0 {
		ant.Hinweise = append(ant.Hinweise, fmt.Sprintf("%d %% der Fahrzeit des realistischen Reisenden lag auf Fahrten ohne Echtzeit; dort gilt Ist = Soll.", ant.OhneEchtzeitProzent))
	}
	return ant, nil
}

// verdraenge entfernt die am längsten ungenutzten Tage, solange mehr als auskunft.tage_im_speicher
// Tage oder mehr als auskunft.echtzeit_max_aenderungen Änderungen im Speicher liegen. Der Tag
// behalte bleibt immer. Kleine Tage (etwa künftige) zählen so kaum; früher verdrängten sie den
// großen laufenden Tag, der danach jedes Mal neu geladen wurde. Gestern und heute bleiben, solange ein anderer Tag
// weichen kann: Karte und Tafel brauchen sie laufend, und sie laden 10 bis 17 s aus ClickHouse, ein abgeschlossener Tag
// in einer Sekunde aus seiner Datei. Bis 0.14.14 verdrängte jede Reise sie. Aufruf mit gehaltenem a.mu.
func (a *Auskunft) verdraenge(behalte Datum) {
	summe := func() int64 {
		var n int64
		for _, z := range a.tage {
			zeilen, _ := z.Umfang()
			n += int64(zeilen)
		}
		return n
	}
	for len(a.tage) > a.e.TageImSpeicher || (len(a.tage) > 1 && summe() > a.e.EchtzeitMaxAenderungen) {
		var aeltester Datum
		erst, weich := time.Time{}, false // weich: der gefundene Tag ist abgeschlossen
		for t, g := range a.genutzt {
			w := a.tage[t] == nil || a.tage[t].Abgeschlossen() && !a.luecken(a.p, a.tage[t]) // einer mit Lücken käme auch aus ClickHouse
			if t != behalte && (erst.IsZero() || w && !weich || w == weich && g.Before(erst)) {
				aeltester, erst, weich = t, g, w
			}
		}
		if erst.IsZero() {
			return
		}
		a.log.Info("Echtzeit eines Tages aus dem Speicher genommen", "tag", aeltester.String())
		delete(a.tage, aeltester)
		delete(a.genutzt, aeltester)
	}
}

// gibTageFrei nimmt vor dem Laden eines neuen Fahrplans die abgeschlossenen Tage aus dem Speicher: Neben ihnen und dem bisherigen
// Fahrplan ist kein Platz für den neuen (am 29.12.2026 beendete der Kernel den Dienst dabei an seiner Grenze). Gilt er, sind sie ohnehin
// alle neu zu laden; gilt er noch nicht, kommen sie in einer Sekunde aus ihrer Datei. Offene Tage und solche mit Lücken bleiben, denn
// Karte und Tafel brauchen sie, bis der neue da ist. Aufruf mit gehaltenem a.ladeMu.
func (a *Auskunft) gibTageFrei() {
	a.mu.Lock()
	n := 0
	for d, z := range a.tage {
		if z.Abgeschlossen() && !a.luecken(a.p, z) {
			delete(a.tage, d)
			delete(a.genutzt, d)
			n++
		}
	}
	a.mu.Unlock()
	if n == 0 {
		return
	}
	a.log.Info("Abgeschlossene Tage aus dem Speicher genommen, ein neuer Fahrplan lädt", "tage", n)
	if a.e.SpeicherZurueckgeben {
		debug.FreeOSMemory()
	}
}

// vorladen holt die Echtzeit der Tage in den Speicher, die die Karte für „jetzt“ braucht (kurz nach
// Mitternacht auch den Vortag), damit die erste Anfrage nicht darauf wartet (auskunft.vorladen).
func (a *Auskunft) vorladen(ctx context.Context) {
	a.mu.RLock()
	p := a.p
	a.mu.RUnlock()
	if p == nil {
		return
	}
	for _, tag := range a.kartenTage(p, a.jetzt()) {
		if _, err := a.tag(ctx, p, tag); err != nil && ctx.Err() == nil {
			a.log.Warn("Vorladen der Echtzeit fehlgeschlagen; sie wird bei der ersten Anfrage geladen", "tag", tag.String(), "fehler", err)
		}
	}
	// danach die jüngsten abgeschlossenen Tage für Reise und Bahntafel, höchstens auskunft.vorladen_tage und nur,
	// solange Platz bleibt: sonst verdrängten sie die Tage, die die Karte für „jetzt“ braucht
	if a.e.VorladenTage == 0 {
		return
	}
	heute := DatumAus(a.jetzt().In(a.zone))
	erster := DatumAus(a.aufzeichnungsbeginn(ctx).In(a.zone))
	for d, n := heute-1, 0; d >= erster && n < a.e.VorladenTage && ctx.Err() == nil; d-- {
		if p.Gueltig(d) != nil {
			continue
		}
		n++
		geladen, platz := a.platzFuer(d)
		if geladen {
			continue
		}
		if !platz {
			a.log.Info("Vorladen abgeschlossener Tage beendet: kein Platz mehr im Speicher (auskunft.tage_im_speicher, auskunft.echtzeit_max_aenderungen)", "bis_tag", (d + 1).String())
			return
		}
		if _, err := a.tag(ctx, p, d); err != nil && ctx.Err() == nil {
			a.log.Warn("Vorladen der Echtzeit fehlgeschlagen; sie wird bei der ersten Anfrage geladen", "tag", d.String(), "fehler", err)
		}
	}
}

// platzFuer sagt, ob der Tag schon im Speicher liegt und ob er noch hineinpasst, ohne einen anderen zu verdrängen
// (geschätzt mit dem größten geladenen Tag).
func (a *Auskunft) platzFuer(d Datum) (geladen, platz bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.tage[d] != nil {
		return true, true
	}
	var summe, groesster int64
	for _, z := range a.tage {
		zeilen, _ := z.Umfang()
		summe += int64(zeilen)
		groesster = max(groesster, int64(zeilen))
	}
	return false, len(a.tage)+1 <= a.e.TageImSpeicher && summe+groesster <= a.e.EchtzeitMaxAenderungen
}
