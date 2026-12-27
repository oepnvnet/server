package verarbeitung

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/rohspeicher"
)

// versionsQuelle liefert bekannte GTFS-Versionen (ClickHouse, Speicher).
type versionsQuelle interface {
	GTFSVersionen(ctx context.Context) ([]string, error)
}

// inhaltsQuelle liefert die gespeicherten Fahrtinhalte einer GTFS-Quelle (ClickHouse, Speicher).
type inhaltsQuelle interface {
	GTFSInhalte(ctx context.Context, quelle string) (map[uint64]struct{}, error)
}

// pruefend findet Zeilen, die ein abgebrochenes Bündel schon schrieb, und lässt sie beim Wiederholen aus (ClickHouse).
type pruefend interface {
	Reste(ctx context.Context, ordner, quelle, format string) (datenbank.Reste, error)
	SchreibeNeue(ctx context.Context, tabelle string, zeilen [][]any, wievielte []uint32, seit time.Time) (schonDa uint64, err error)
}

// QuellenStand beschreibt den Fortschritt einer Quelle für Statusseite und Metriken.
type QuellenStand struct {
	Tag         string
	Datensatz   uint64
	LetzteZeit  time.Time // Zeit des zuletzt verarbeiteten Datensatzes
	Datensaetze uint64
	Quarantaene uint64
	Fehler      string
	Geprueft    time.Time // zuletzt bis ans Ende der Rohdaten gelesen, ohne Fehler
	Rueckstand  int64     // ungelesene Bytes im laufenden Segment, -1 unbekannt; ein späterer Tag zählt als Rückstand
	Fortschritt time.Time // zuletzt einen Stand gesichert
}

// Verarbeiter liest die Rohdaten aller Quellen und schreibt Zeilen ins Ziel.
type Verarbeiter struct {
	e    einstellungen.Einstellungen
	ziel datenbank.Ziel
	log  *slog.Logger
	zone *time.Location
	dek  *rohspeicher.Dekompressor

	mu    sync.Mutex
	stand map[string]*QuellenStand
	gross chan struct{} // große Datensätze nacheinander
	laden chan struct{} // gesicherte Erkennungen nacheinander laden

	start  time.Time  // Start dieses Prozesses
	starts *neustarts // Starts ohne Fortschritt (gesundheit.go)

	metriken *metriken
}

func Neu(e einstellungen.Einstellungen, ziel datenbank.Ziel, log *slog.Logger) (*Verarbeiter, error) {
	zone, err := time.LoadLocation(e.Verarbeiter.Zeitzone)
	if err != nil {
		return nil, fmt.Errorf("verarbeiter.zeitzone %q ist unbekannt: %w", e.Verarbeiter.Zeitzone, err)
	}
	wb, err := rohspeicher.LadeWoerterbuecher(e.Rohspeicher.WoerterbuchPfad)
	if err != nil {
		return nil, err
	}
	dek, err := rohspeicher.NeuerDekompressor(wb)
	if err != nil {
		return nil, err
	}
	dek.MitAntwortFenster(e.Rohspeicher.AntwortFensterMiB)
	v := &Verarbeiter{e: e, ziel: ziel, log: log, zone: zone, dek: dek, stand: map[string]*QuellenStand{}, gross: make(chan struct{}, 1),
		laden: make(chan struct{}, 1), metriken: neueMetriken(), start: time.Now()}
	v.starts = merkeStart(e.Verarbeiter.GedaechtnisPfad, v.start, log)
	return v, nil
}

// Staende liefert eine Momentaufnahme des Fortschritts je Quelle.
func (v *Verarbeiter) Staende() map[string]QuellenStand {
	v.mu.Lock()
	defer v.mu.Unlock()
	k := make(map[string]QuellenStand, len(v.stand))
	for n, s := range v.stand {
		k[n] = *s
	}
	return k
}

func (v *Verarbeiter) quellenStand(q string) *QuellenStand {
	v.mu.Lock()
	defer v.mu.Unlock()
	s := v.stand[q]
	if s == nil {
		s = &QuellenStand{Rueckstand: -1}
		v.stand[q] = s
	}
	return s
}

func (v *Verarbeiter) aendere(q string, f func(s *QuellenStand)) {
	s := v.quellenStand(q)
	v.mu.Lock()
	f(s)
	v.mu.Unlock()
}

// NachtragEndung kennzeichnet den Ordner, in den der Befehl nachtrag die Geschichte einer Quelle legt. Der Verarbeiter
// liest ihn wie eine eigene Quelle mit eigenem Stand und dem Parser der Quelle; die Zeilen tragen den Namen der Quelle.
const NachtragEndung = ".nachtrag"

// basis liefert den Namen der Quelle zu einem Ordner (ohne NachtragEndung).
func basis(q string) string { return strings.TrimSuffix(q, NachtragEndung) }

// wurzeln liefert rohspeicher.pfad und danach verarbeiter.weitere_rohspeicher.
func (v *Verarbeiter) wurzeln() []string {
	return append([]string{v.e.Rohspeicher.Pfad}, v.e.Verarbeiter.WeitereRohspeicher...)
}

// wurzel liefert die erste Wurzel, die den Ordner q hat (sonst rohspeicher.pfad).
func (v *Verarbeiter) wurzel(q string) string {
	for _, w := range v.wurzeln() {
		if info, err := os.Stat(filepath.Join(w, q)); err == nil && info.IsDir() {
			return w
		}
	}
	return v.e.Rohspeicher.Pfad
}

// Quellen liefert alle Quellen aus den Einstellungen, für die es Rohdaten gibt, in irgendeiner Wurzel, und ihre
// Nachträge.
func (v *Verarbeiter) Quellen() []string {
	var q []string
	for _, n := range v.e.QuellenNamen() {
		for _, ordner := range []string{n, n + NachtragEndung} {
			for _, w := range v.wurzeln() {
				if info, err := os.Stat(filepath.Join(w, ordner)); err == nil && info.IsDir() {
					q = append(q, ordner)
					break
				}
			}
		}
	}
	return q
}

// Lauf verarbeitet alle Quellen nebeneinander, bis ctx endet. Neue Quellenverzeichnisse werden erkannt.
func (v *Verarbeiter) Lauf(ctx context.Context) error {
	var wg sync.WaitGroup
	laufend := map[string]bool{}
	for ctx.Err() == nil {
		for _, q := range v.Quellen() {
			if laufend[q] {
				continue
			}
			laufend[q] = true
			v.quellenStand(q) // ab jetzt in /health, auch bevor der erste Datensatz verarbeitet ist
			wg.Add(1)
			go func() {
				defer wg.Done()
				v.folge(ctx, q)
			}()
		}
		t := time.NewTimer(v.e.Verarbeiter.Warten.D() * 12)
		select {
		case <-ctx.Done():
		case <-t.C:
		}
		t.Stop()
	}
	wg.Wait()
	return nil
}

// folge verarbeitet eine Quelle laufend: Durchlauf bis zum Ende, warten, weiter.
func (v *Verarbeiter) folge(ctx context.Context, q string) {
	z := v.neuerZustand(q)
	defer func() { z.schliesse() }()
	for ctx.Err() == nil {
		if err := v.durchlauf(ctx, z); err != nil && ctx.Err() == nil {
			v.log.Error("Verarbeitung einer Quelle unterbrochen; sie beginnt nach der Wartezeit erneut ab dem gesicherten Stand", "quelle", q, "fehler", err)
			v.aendere(q, func(s *QuellenStand) { s.Fehler = err.Error() })
			if z.buendel.fehler != nil {
				z.m.fehlschlag(fehlerSchreiben)
			} else {
				z.m.fehlschlag(fehlerDurchlauf)
			}
			z.schliesse()
			z = v.neuerZustand(q) // ungesicherte Zeilen und Erkennungsstand verwerfen, neu aufwärmen
		} else if err == nil && ctx.Err() == nil {
			nichts := z.leser == nil // kein Segment offen: Es gibt keines, das noch wartet
			v.aendere(q, func(s *QuellenStand) {
				s.Geprueft, s.Fehler = time.Now(), ""
				if nichts {
					s.Rueckstand = 0
				}
			})
		}
		t := time.NewTimer(v.e.Verarbeiter.Warten.D())
		select {
		case <-ctx.Done():
		case <-t.C:
		}
		t.Stop()
	}
}

// zustand hält, was eine Quelle zwischen Durchläufen braucht.
type zustand struct {
	quelle string
	format string
	parser Parser

	tag       time.Time
	nr        uint64 // verarbeitet bis einschließlich dieser Datensatznummer des Tages
	gesichert uint64 // zuletzt im Ziel gesicherte Datensatznummer
	geladen   bool   // Stand aus dem Ziel gelesen
	leser     *rohspeicher.Leser
	laeuft    bool // Sammler lief zuletzt (start ohne stop)
	letzte    time.Time
	buendel   *buendel
	aufwaerm  map[string]gemerkt
	aufwaermG int64 // Größe der gemerkten Antworten

	grossGesperrt bool // Sperre für einen großen Datensatz gehalten
	gross         bool // Quelle liefert große Datensätze (Einstellung oder einmal gesehen)

	// Gedächtnis (#99): exakt heißt, der Parser hat seine Erkennung aus der Sicherung, und die Datensätze danach bis
	// zum gesicherten Stand (bisTag, bisNr) spielt der Verarbeiter ohne Schreiben nach. gemerkt: zuletzt gesichert.
	exakt        bool
	bisTag       time.Time
	bisNr        uint64
	gemerkt      time.Time // Uhrzeit der letzten Sicherung
	gemerktDaten time.Time // Zeit des Datensatzes, bis zu dem sie gilt

	m *quellenMetriken
}

func (v *Verarbeiter) neuerZustand(q string) *zustand {
	format := v.e.Quellen[basis(q)].Format
	m := v.metriken.fuer(q)
	return &zustand{quelle: q, format: format, parser: v.neuerParser(format), gross: v.e.Quellen[basis(q)].Gross, m: m,
		buendel: &buendel{ziel: v.ziel, max: v.e.Verarbeiter.Buendelgroesse, zeilen: datenbank.Zeilen{}, m: m, quelle: q, warten: v.e.Verarbeiter.Warten.D(), log: v.log}}
}

func (v *Verarbeiter) neuerParser(format string) Parser {
	p := parserFuer(format)
	if a, ok := p.(umweltParser); ok {
		a.setzeUmwelt(v.umweltKontext())
	}
	return p
}

// parserFuer liefert einen frischen Parser für ein Format; nil bei leerem Format.
func parserFuer(format string) Parser {
	switch format {
	case "gtfs":
		return &GTFS{}
	case "gtfs-rt":
		return NeuGTFSRT()
	case "iris":
		return NeuIRIS()
	case "gbfs":
		return NeuGBFS()
	case "autobahn":
		return NeuAutobahn()
	case "dwd-cap":
		return NeuDWD()
	case "siri-fm":
		return NeuSIRIFM()
	case "fasta":
		return NeuFaSta()
	case "netex":
		return NeuNeTEx()
	case "dokument":
		return NeuDokument()
	case "pegelonline":
		return NeuPegelonline()
	case "dwd-klima":
		return NeuDWDKlima()
	case "radolan":
		return NeuRadolan()
	case "warnwetter":
		return NeuWarnWetter()
	case "phaenologie":
		return NeuPhaenologie()
	case "openligadb":
		return NeuOpenLigaDB()
	case "rki":
		return NeuRKI()
	case "profil":
		return NeuProfil()
	case "smard":
		return NeuSMARD()
	case "pollen":
		return NeuPollen()
	case "uvindex":
		return NeuUVIndex()
	case "uba-luft":
		return NeuUBALuft()
	case "bfs-odl":
		return NeuBfSODL()
	}
	return nil
}

// Durchlauf verarbeitet eine Quelle bis zum aktuellen Ende ihrer Rohdaten (für Tests und Neuaufbau).
func (v *Verarbeiter) Durchlauf(ctx context.Context, q string) error {
	z := v.neuerZustand(q)
	defer z.schliesse()
	return v.durchlauf(ctx, z)
}

func (z *zustand) schliesse() {
	if z.leser != nil {
		z.leser.Schliesse()
		z.leser = nil
	}
}

func (v *Verarbeiter) durchlauf(ctx context.Context, z *zustand) error {
	if !z.geladen {
		if err := v.ladeStand(ctx, z); err != nil {
			return err
		}
		if !z.geladen {
			return nil // noch keine Segmente
		}
	}
	for ctx.Err() == nil {
		if z.leser == nil {
			pfad := rohspeicher.SegmentPfad(v.wurzel(z.quelle), z.quelle, z.tag)
			l, err := rohspeicher.OeffneSegment(pfad, v.dek)
			if errors.Is(err, fs.ErrNotExist) {
				if naechster, ok := v.naechsterTag(z.quelle, z.tag); ok {
					z.tag, z.nr = naechster, 0
					continue
				}
				return nil
			}
			if err != nil {
				return err
			}
			l.VergesseNach(v.e.Rohspeicher.VollstandAbstand.D())
			l.SetzeInhaltLesen(rohspeicher.InhaltLesen{ZipStufe: v.e.Rohspeicher.InhaltZipStufe, FensterMiB: v.e.Rohspeicher.InhaltFensterMiB, MaxKette: v.e.Rohspeicher.InhaltMaxKette})
			switch {
			case z.parser == nil:
				l.NurKopf() // nur Betriebsereignisse
			case v.e.Quellen[z.quelle].Intervall.D() >= v.e.Rohspeicher.VollstandAbstand.D():
				l.OhneVerweise() // Sammler schreibt jede Antwort als Vollstand
			}
			z.leser = l
		}
		// große Datensätze nacheinander, schon vor dem Lesen
		// Der Rahmen kann viel kleiner sein als der zusammengesetzte Datensatz (Teilstücke, zstd).
		if g, err := z.leser.NaechsteGroesse(); err == nil && (int64(g) >= v.e.Verarbeiter.GrossAb || z.gross) && z.parser != nil {
			select {
			case v.gross <- struct{}{}:
			case <-ctx.Done():
				return ctx.Err()
			}
			z.grossGesperrt = true
		}
		d, teile, err := z.leser.NaechsterTeile()
		gesperrt := z.grossGesperrt
		z.grossGesperrt = false
		if err != nil && gesperrt {
			<-v.gross
			gesperrt = false
		}
		switch {
		case err == nil:
			groesse := teileGroesse(teile)
			if !z.gross && groesse >= v.e.Verarbeiter.GrossAb {
				z.gross = true
				v.log.Info("Quelle liefert große Datensätze; sie werden ab jetzt einzeln verarbeitet", "quelle", z.quelle, "groesse", groesse)
			}
			nummer := z.leser.Nummer()
			if nummer <= z.nr || z.vorStand(nummer) {
				v.ueberspringe(z, d, teile, nummer > z.nr) // ohne Zusammensetzen: nur der letzte je Strom wird gebraucht
				if gesperrt {
					<-v.gross
				}
				continue
			}
			if teile != nil {
				d.Inhalt = rohspeicher.Verbinde(teile)
			}
			teile = nil
			err := v.verarbeite(ctx, z, d, nummer)
			if gesperrt {
				d = rohspeicher.Datensatz{}
				<-v.gross
				gesperrt = false
			}
			if err != nil {
				return err
			}
			z.nr = nummer
			if z.buendel.faellig(v.e.Verarbeiter.BuendelAbstand.D()) {
				if err := v.sichere(ctx, z); err != nil {
					return err
				}
			}
		case errors.Is(err, io.EOF) || errors.Is(err, rohspeicher.ErrAbgeschnitten):
			v.waerme(z) // gemerkte Antworten gleich freigeben, auch wenn lange nichts Neues kommt
			if err := v.sichere(ctx, z); err != nil {
				return err
			}
			z.leser.Fortsetzen()
			if naechster, ok := v.naechsterTag(z.quelle, z.tag); ok && errors.Is(err, io.EOF) {
				// Der Sammler schreibt nur vorwärts: ein späteres Segment heißt, dieses ist fertig,
				// sobald hinter dem letzten Datensatz nichts mehr steht.
				if rest, e2 := z.leser.Rest(); e2 == nil && rest == 0 {
					z.leser.Schliesse()
					z.leser, z.tag, z.nr, z.gesichert = nil, naechster, 0, 0
					z.aufwaerm = nil
					continue
				}
				continue
			}
			return nil
		default:
			// beschädigter Datensatz: in die Quarantäne, weiterlesen
			nummer := z.leser.Nummer()
			if err := v.quarantaene(z, nummer, rohspeicher.Datensatz{}, err, fehlerBeschaedigt); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}

func (v *Verarbeiter) ladeStand(ctx context.Context, z *zustand) error {
	tag, nr, ok, err := v.ziel.Stand(ctx, z.quelle)
	if err != nil {
		return err
	}
	if !ok {
		erster, gefunden := v.naechsterTag(z.quelle, time.Time{})
		if !gefunden {
			return nil
		}
		tag, nr = erster, 0
	}
	if g, ok := z.parser.(*GTFS); ok {
		if vq, ok := v.ziel.(versionsQuelle); ok {
			bekannt, err := vq.GTFSVersionen(ctx)
			if err != nil {
				return err
			}
			g.Bekannt(bekannt)
		}
		if iq, ok := v.ziel.(inhaltsQuelle); ok {
			g.Inhalte = func(quelle string) map[uint64]struct{} {
				b, err := iq.GTFSInhalte(ctx, quelle)
				if err != nil {
					v.log.Warn("Gespeicherte Fahrtinhalte nicht gelesen; alle Inhalte des Fahrplans werden geschrieben", "quelle", quelle, "fehler", err)
				}
				return b
			}
		}
	}
	if p, ok := v.ziel.(pruefend); ok && z.parser != nil {
		if z.buendel.reste, err = p.Reste(ctx, z.quelle, basis(z.quelle), z.format); err != nil {
			return err
		}
	}
	z.tag, z.nr, z.gesichert, z.geladen = tag.UTC(), nr, nr, true
	v.aendere(z.quelle, func(s *QuellenStand) { s.Tag, s.Datensatz = z.tag.Format(time.DateOnly), nr })
	if ok && !v.beendet(z.quelle, z.tag) {
		v.stelleGedaechtnisHer(z)
	}
	return nil
}

// beendetNach: so lange schreibt der Sammler nichts mehr, bis eine Quelle als beendet gilt.
const beendetNach = 48 * time.Hour

// beendet meldet, ob von der Quelle seit beendetNach nichts mehr kommt, etwa weil sie abgeschaltet ist. Ihre gesicherte
// Erkennung bleibt dann in der Datei: Im Speicher belegte die von gtfsde_rt rund 2 GB, solange der Verarbeiter lief.
func (v *Verarbeiter) beendet(quelle string, stand time.Time) bool {
	if _, weiter := v.naechsterTag(quelle, stand); weiter {
		return false
	}
	pfade, _ := filepath.Glob(filepath.Join(v.wurzel(quelle), quelle, "*", stand.Format(time.DateOnly)+".seg"))
	for _, p := range pfade {
		if i, err := os.Stat(p); err != nil || time.Since(i.ModTime()) < beendetNach {
			return false
		}
	}
	return len(pfade) > 0
}

// stelleGedaechtnisHer liest die gesicherte Erkennung der Quelle. Liegt sie vor dem Stand, beginnt das Lesen bei ihr,
// und die Datensätze bis zum Stand gehen nur in die Erkennung. Ohne passende Sicherung wärmt die Quelle wie bisher mit
// der letzten Antwort je Strom auf.
func (v *Verarbeiter) stelleGedaechtnisHer(z *zustand) {
	m, ok := z.parser.(merkend)
	ordner := v.e.Verarbeiter.GedaechtnisPfad
	if !ok || ordner == "" {
		return
	}
	stand, standNr := z.tag, z.nr
	// nacheinander: jede Sicherung belegt beim Laden kurz mehr als danach, alle Quellen zugleich überschritten die Grenze
	v.laden <- struct{}{}
	defer func() { <-v.laden }()
	k, geladen, err := ladeGedaechtnis(ordner, z.quelle, z.format, m, func(k gedaechtnisKopf) bool {
		// nach dem Stand (etwa nach einem Neuaufbau) fehlen die Zeilen dazu im Ziel: dann gilt die Sicherung nicht
		return k.Tag.Before(stand) || k.Tag.Equal(stand) && k.Nr <= standNr
	})
	if err != nil {
		v.log.Warn("Gesicherte Änderungserkennung nicht lesbar; die Quelle wärmt nur mit der letzten Antwort je Strom auf und schreibt dabei manches Unveränderte noch einmal",
			"quelle", z.quelle, "datei", gedaechtnisDatei(ordner, z.quelle), "fehler", err)
		z.parser = v.neuerParser(z.format)
		return
	}
	if !geladen {
		return
	}
	z.exakt, z.gemerkt = true, time.Now()
	z.tag, z.nr, z.gesichert = k.Tag, k.Nr, k.Nr
	z.bisTag, z.bisNr = stand, standNr
	v.log.Info("Änderungserkennung aus der Sicherung hergestellt", "quelle", z.quelle,
		"gilt_nach", fmt.Sprintf("%s/%d", k.Tag.Format(time.DateOnly), k.Nr), "stand", fmt.Sprintf("%s/%d", stand.Format(time.DateOnly), standNr))
}

// vorStand meldet, ob ein Datensatz des laufenden Tages schon vor dem Laden geschrieben war (nur nach einer
// hergestellten Erkennung; sonst gilt allein z.nr).
func (z *zustand) vorStand(nummer uint64) bool {
	return z.exakt && (z.tag.Before(z.bisTag) || z.tag.Equal(z.bisTag) && nummer <= z.bisNr)
}

// merke sichert die Erkennung der Quelle, wenn seit der letzten Sicherung verarbeiter.gedaechtnis_abstand vergangen ist
// oder die Daten um verarbeiter.gedaechtnis_daten weiter sind. Nur nach der Uhr gezählt lag die Sicherung beim
// Aufholen (eine Stunde Aufzeichnung je Minute) bis zu 30 Stunden Daten zurück, und ein Neustart spielte sie alle nach.
func (v *Verarbeiter) merke(z *zustand) {
	m, ok := z.parser.(merkend)
	ordner := v.e.Verarbeiter.GedaechtnisPfad
	if !ok || ordner == "" {
		return
	}
	if time.Since(z.gemerkt) < v.e.Verarbeiter.GedaechtnisAbstand.D() && z.letzte.Sub(z.gemerktDaten) < v.e.Verarbeiter.GedaechtnisDaten.D() {
		return
	}
	z.gemerkt, z.gemerktDaten = time.Now(), z.letzte
	if err := sichereGedaechtnis(ordner, z.quelle, z.format, z.tag, z.nr, m); err != nil {
		v.log.Warn("Änderungserkennung nicht gesichert; nach einem Neustart schreibt die Quelle manches Unveränderte noch einmal",
			"quelle", z.quelle, "ordner", ordner, "fehler", err)
		return
	}
	v.log.Debug("Änderungserkennung gesichert", "quelle", z.quelle, "dauer", time.Since(z.gemerkt))
}

// naechsterTag liefert den ersten Segmenttag nach tag (oder den ersten überhaupt bei Nullzeit).
func (v *Verarbeiter) naechsterTag(q string, tag time.Time) (time.Time, bool) {
	pfade, _ := filepath.Glob(filepath.Join(v.wurzel(q), q, "*", "*.seg"))
	var tage []string
	for _, p := range pfade {
		tage = append(tage, strings.TrimSuffix(filepath.Base(p), ".seg"))
	}
	sort.Strings(tage)
	grenze := ""
	if !tag.IsZero() {
		grenze = tag.Format(time.DateOnly)
	}
	for _, t := range tage {
		if t > grenze {
			if d, err := time.Parse(time.DateOnly, t); err == nil {
				return d, true
			}
		}
	}
	return time.Time{}, false
}

// ueberspringe merkt sich bei bereits verarbeiteten Datensätzen, was für die Fortsetzung zählt.
// gemerkt ist eine übersprungene Antwort fürs Aufwärmen, als Teile (noch nicht zusammengesetzt).
type gemerkt struct {
	d       rohspeicher.Datensatz
	teile   [][]byte
	groesse int64
}

func teileGroesse(teile [][]byte) int64 {
	var n int64
	for _, t := range teile {
		n += int64(len(t))
	}
	return n
}

// nachspielen: der Datensatz liegt nach der gesicherten Erkennung und geht in sie ein (nur bei z.exakt).
func (v *Verarbeiter) ueberspringe(z *zustand, d rohspeicher.Datensatz, teile [][]byte, nachspielen bool) {
	z.m.uebersprungen.Inc()
	z.letzte = d.Zeit
	if d.Art == rohspeicher.ArtBetrieb {
		switch d.Meta["ereignis"] {
		case "start":
			z.laeuft = true
		case "stop":
			z.laeuft = false
		}
	}
	if z.exakt {
		// Erkennung aus der Sicherung: jeder Datensatz danach zählt, in seiner Reihenfolge
		if nachspielen && d.Art == rohspeicher.ArtAntwort && z.parser != nil {
			if teile != nil {
				d.Inhalt = rohspeicher.Verbinde(teile)
			}
			z.parser.Verarbeite(Kontext{Quelle: basis(z.quelle), Datensatz: d, Zone: v.zone, Verlaeufe: v.e.Quellen[basis(z.quelle)].Verlaeufe}, verwerfen{})
		}
		return
	}
	// Alle Formate außer GTFS erkennen Änderungen gegenüber der vorigen Antwort je Strom.
	if d.Art == rohspeicher.ArtAntwort && z.parser != nil && z.format != "gtfs" {
		if z.aufwaerm == nil {
			z.aufwaerm = map[string]gemerkt{}
		}
		g := gemerkt{d: d, teile: teile, groesse: teileGroesse(teile)}
		// Gemerktes einspielen, bevor der neue Datensatz den Puffer überschreitet. Ein einzelner großer
		// Datensatz löst das nicht aus: von einem Strom zählt nur der letzte (NeTEx, 300 MB je Antwort).
		// Je Strom bleibt die Reihenfolge erhalten, Neuere kommen erst nach diesem Schritt dazu.
		z.aufwaermG -= z.aufwaerm[d.Strom].groesse
		if z.aufwaermG > 0 && z.aufwaermG+g.groesse > v.e.Verarbeiter.AufwaermenPuffer {
			v.waerme(z)
			z.aufwaerm = map[string]gemerkt{}
		}
		z.aufwaerm[d.Strom] = g
		z.aufwaermG += g.groesse
	}
}

// waerme füttert die Änderungserkennung mit dem letzten Stand jedes Stroms, ohne zu schreiben.
func (v *Verarbeiter) waerme(z *zustand) {
	if z.aufwaerm == nil || z.parser == nil {
		return
	}
	for _, g := range z.aufwaerm {
		d := g.d
		d.Inhalt = rohspeicher.Verbinde(g.teile)
		z.parser.Verarbeite(Kontext{Quelle: basis(z.quelle), Datensatz: d, Zone: v.zone, Verlaeufe: v.e.Quellen[basis(z.quelle)].Verlaeufe}, verwerfen{})
	}
	z.aufwaerm, z.aufwaermG = nil, 0
}

type verwerfen struct{}

func (verwerfen) Fuege(string, ...any) error { return nil }

func (v *Verarbeiter) verarbeite(ctx context.Context, z *zustand, d rohspeicher.Datensatz, nummer uint64) error {
	v.waerme(z)
	z.buendel.ctx = ctx
	if d.Art == rohspeicher.ArtBetrieb {
		ereignis := d.Meta["ereignis"]
		if ereignis == "start" && z.laeuft && !z.letzte.IsZero() {
			if err := z.buendel.Fuege("betriebsereignis", z.quelle, z.letzte, "ausfall", "ohne_stop", "Sammler endete ohne Stopp-Datensatz (Absturz oder harter Neustart)."); err != nil {
				return err
			}
		}
		switch ereignis {
		case "start":
			z.laeuft = true
		case "stop":
			z.laeuft = false
		}
		if err := z.buendel.Fuege("betriebsereignis", z.quelle, d.Zeit, ereignis, d.Meta["grund"], d.Meta["meldung"]); err != nil {
			return err
		}
	}
	z.letzte = d.Zeit
	if z.parser != nil && d.Art == rohspeicher.ArtAntwort {
		if err := z.parser.Verarbeite(Kontext{Quelle: basis(z.quelle), Datensatz: d, Zone: v.zone, Verlaeufe: v.e.Quellen[basis(z.quelle)].Verlaeufe}, z.buendel); err != nil {
			if z.buendel.fehler != nil {
				return z.buendel.fehler // Schreibfehler: nicht in die Quarantäne, später erneut
			}
			if err := v.quarantaene(z, nummer, d, err, fehlerParser); err != nil {
				return err
			}
		}
	}
	v.aendere(z.quelle, func(s *QuellenStand) { s.Datensaetze++; s.LetzteZeit = d.Zeit })
	return nil
}

func (v *Verarbeiter) quarantaene(z *zustand, nummer uint64, d rohspeicher.Datensatz, fehler error, art int) error {
	z.m.fehlschlag(art)
	v.log.Warn("Datensatz in die Quarantäne gelegt", "quelle", z.quelle, "tag", z.tag.Format(time.DateOnly), "datensatz", nummer, "strom", d.Strom, "fehler", fehler)
	v.aendere(z.quelle, func(s *QuellenStand) { s.Quarantaene++ })
	return z.buendel.Fuege("quarantaene", z.quelle, z.tag, nummer, d.Strom, d.Zeit, fehler.Error(), time.Now().UTC())
}

// sichere schreibt das Bündel und danach den Stand.
func (v *Verarbeiter) sichere(ctx context.Context, z *zustand) error {
	z.buendel.ctx = ctx
	if err := z.buendel.leere(); err != nil {
		return err
	}
	z.buendel.voll, z.buendel.davor = false, nil // der Datensatz ist zu Ende
	if r := z.buendel.reste.Bis; !r.IsZero() && z.letzte.After(r.Add(resteNach)) {
		z.buendel.reste = datenbank.Reste{} // ab hier ist alles neu
	}
	if z.leser != nil {
		if rest, err := z.leser.Rest(); err == nil {
			z.m.rueckstand.Set(float64(rest))
			if _, spaeter := v.naechsterTag(z.quelle, z.tag); spaeter && rest == 0 {
				rest = 1
			}
			v.aendere(z.quelle, func(s *QuellenStand) { s.Rueckstand = rest })
		}
	}
	if z.nr == z.gesichert {
		return nil
	}
	if err := z.buendel.wiederhole(ctx, "verarbeitung_stand", 1, func() error { return v.ziel.SetzeStand(ctx, z.quelle, z.tag, z.nr, z.letzte) }); err != nil {
		return err
	}
	z.gesichert = z.nr
	jetzt := time.Now()
	v.aendere(z.quelle, func(s *QuellenStand) {
		s.Tag, s.Datensatz, s.Fehler, s.Fortschritt = z.tag.Format(time.DateOnly), z.nr, "", jetzt
	})
	v.starts.fortschritt(jetzt)
	v.merke(z)
	return nil
}

// resteNach: So weit nach dem jüngsten Rest prüft ein Bündel noch. Die Zeiten der Datensätze einer Quelle steigen fast immer.
const resteNach = 10 * time.Second

// buendel sammelt Zeilen und schreibt sie, sobald sichere aufgerufen wird, spätestens bei max. Scheitert das
// Schreiben, gehen dieselben Zeilen nach warten noch einmal hinaus, bis es klappt oder der Verarbeiter endet. Ein
// Neubeginn ab dem gesicherten Stand schriebe sonst die Tabellen, die vor dem Fehler schon geschrieben waren, ein
// zweites Mal (#98).
//
// Der Stand wandert mit jedem Bündel mit: Nach dem Datensatz, der es fast füllt, ist es fällig. Nur einer, der allein mehr als ein
// Viertel ausmacht, kann es mittendrin füllen; dann folgt der Stand nach ihm (voll).
//
// Endet der Verarbeiter zwischen zwei Tabellen, stehen nach dem Neustart schon Zeilen da. Bis er an ihnen vorbei ist (reste), und
// bei jedem zweiten Versuch, schreibt er nur, was noch fehlt (pruefend): Auch ein gescheitertes Schreiben kam vielleicht an.
type buendel struct {
	ctx    context.Context
	ziel   datenbank.Ziel
	max    int
	zeilen datenbank.Zeilen
	anzahl int
	seit   time.Time
	voll   bool // seit dem letzten Stand ging ein Teil hinaus
	reste  datenbank.Reste
	davor  map[string]map[uint64]uint32 // je Tabelle: so oft ging eine Zeile dieses Datensatzes schon hinaus (wievielte)
	fehler error
	m      *quellenMetriken
	quelle string
	warten time.Duration
	log    *slog.Logger
}

func (b *buendel) Fuege(tabelle string, werte ...any) error {
	if b.anzahl == 0 {
		b.seit = time.Now()
	}
	b.zeilen.Fuege(tabelle, werte...)
	b.anzahl++
	if b.anzahl >= b.max {
		b.voll = true
		vorher := maps.Clone(b.zeilen)
		if err := b.leere(); err != nil {
			return err
		}
		b.merkeDavor(vorher)
	}
	return nil
}

// merkeDavor zählt Zeilen, die mitten in einem Datensatz hinausgingen. Es rechnet je Zeile einen Abdruck, aber nur nach Datensätzen, die
// allein mehr als ein Viertel eines Bündels ausmachen.
func (b *buendel) merkeDavor(zeilen datenbank.Zeilen) {
	for t, zz := range zeilen {
		if _, kann := b.ziel.(pruefend); !kann || !datenbank.BehaeltAlles(t) {
			continue
		}
		if b.davor == nil {
			b.davor = map[string]map[uint64]uint32{}
		}
		if b.davor[t] == nil {
			b.davor[t] = make(map[uint64]uint32, len(zz))
		}
		for _, z := range zz {
			b.davor[t][fingerabdruck(z...)]++
		}
	}
}

// wievielte nennt zu jeder Zeile, zum wievielten Mal ihr Datensatz sie bringt, ab 1.
func (b *buendel) wievielte(tabelle string, zeilen [][]any) []uint32 {
	bisher, nr := make(map[uint64]uint32, len(zeilen)), make([]uint32, len(zeilen))
	for i, z := range zeilen {
		h := fingerabdruck(z...)
		if _, ok := bisher[h]; !ok {
			bisher[h] = b.davor[tabelle][h]
		}
		bisher[h]++
		nr[i] = bisher[h]
	}
	return nr
}

// faellig meldet nach einem ganzen Datensatz, ob Zeilen und Stand jetzt hinausgehen.
func (b *buendel) faellig(abstand time.Duration) bool {
	return b.voll || b.anzahl > 0 && (time.Since(b.seit) >= abstand || b.anzahl >= b.max-b.max/4)
}

func (b *buendel) leere() error {
	ctx := b.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	tabellen := make([]string, 0, len(b.zeilen))
	for t := range b.zeilen {
		tabellen = append(tabellen, t)
	}
	sort.Strings(tabellen)
	// der Plan aus IRIS zuerst: Die Auskunft liest eine Meldung nur mit ihm und suchte ihn später nicht mehr weit genug zurück
	sort.SliceStable(tabellen, func(i, j int) bool { return tabellen[i] == "iris_plan" && tabellen[j] != "iris_plan" })
	for _, t := range tabellen {
		if err := b.schreibe(ctx, t, b.zeilen[t]); err != nil {
			b.fehler = err
			return err
		}
		b.m.geschrieben(t, len(b.zeilen[t]))
		delete(b.zeilen, t)
	}
	b.anzahl, b.fehler = 0, nil
	return nil
}

func (b *buendel) schreibe(ctx context.Context, tabelle string, zeilen [][]any) error {
	p, kann := b.ziel.(pruefend)
	seit, pruefe := b.reste.Seit, !b.reste.Bis.IsZero()
	if !pruefe {
		seit = time.Now()
	}
	return b.wiederhole(ctx, tabelle, len(zeilen), func() error {
		if !kann || !pruefe {
			pruefe = true
			return b.ziel.Schreibe(ctx, tabelle, zeilen)
		}
		n, err := p.SchreibeNeue(ctx, tabelle, zeilen, b.wievielte(tabelle, zeilen), seit)
		if n > 0 && err == nil && b.log != nil {
			b.log.Info("Zeilen aus einem abgebrochenen Bündel standen schon da", "quelle", b.quelle, "tabelle", tabelle, "zeilen", n, "von", len(zeilen))
		}
		return err
	})
}

// wiederhole führt schreibe aus, bis es gelingt, und wartet nach jedem Fehler b.warten. Ein Fehler kommt nur zurück,
// wenn ctx endet.
func (b *buendel) wiederhole(ctx context.Context, tabelle string, zeilen int, schreibe func() error) error {
	for versuch := 1; ; versuch++ {
		err := schreibe()
		if err == nil || ctx.Err() != nil {
			return err
		}
		b.m.fehlschlag(fehlerSchreiben)
		if b.log != nil {
			b.log.Warn("Schreiben fehlgeschlagen; dieselben Zeilen gehen nach der Wartezeit noch einmal hinaus",
				"quelle", b.quelle, "tabelle", tabelle, "zeilen", zeilen, "versuch", versuch, "fehler", err)
		}
		t := time.NewTimer(b.warten)
		select {
		case <-ctx.Done():
			t.Stop()
			return err
		case <-t.C:
		}
	}
}
