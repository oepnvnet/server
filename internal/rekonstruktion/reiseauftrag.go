package rekonstruktion

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oepnvnet/server/internal/nutzung"
)

// Reisezeiten als Auftrag: Eine Rechnung läuft unabhängig von der Verbindung, die sie angestoßen hat. Gleiche
// Anfragen teilen sich einen Auftrag. Die Seite holt die Schritte in Abschnitten von auskunft.reise_zeiten_abschnitt
// (je Abschnitt eine kurze Antwort, die auch ein puffernder Proxy sofort weitergibt) und setzt mit ab= und auftrag=
// fort. Bricht die Verbindung kurz ab, rechnet der Auftrag weiter. Fragt auskunft.reise_zeiten_verlassen lang niemand
// mehr nach ihm, endet er; seine fertigen Tage bleiben im Zwischenspeicher.

// ErrAusgelastet: es laufen schon auskunft.reise_zeiten_auftraege Rechnungen.
var ErrAusgelastet = errors.New("ausgelastet")

type reiseAuftrag struct {
	id     string
	mu     sync.Mutex
	zeilen [][]byte // NDJSON-Zeilen ohne Zeilenende; die letzte ist ergebnis oder fehler
	fertig bool
	ant    *Reisezeiten
	err    error
	ende   time.Time
	neu    chan struct{} // wird bei jeder neuen Zeile geschlossen und ersetzt

	hoerer    int         // Anfragen, die gerade auf den Auftrag warten
	verlassen *time.Timer // läuft, solange niemand wartet, und beendet dann die Rechnung
	abbruch   func()      // beendet die Rechnung
	// abgebrochen: Sie endet vor der Zeit. Wer ab dann fragt, bekommt eine neue, nie diese
	abgebrochen bool

	nachrang  *nachrang // Rechnung der API, nil: der Seite
	seite     int       // Besucher der Seite, die auf eine Rechnung der API warten
	seiteBis  time.Time // seit niemand davon mehr wartet: So lange gilt er noch als da, denn die Seite fragt in Abschnitten
	fristUm   bool      // api.reise_frist ist vorbei
	fristEnde func()    // beendet die Rechnung mit ErrReiseFrist
	anteil    float64   // so viel ist gerechnet, 0 bis 1
}

// apiReise sind die Grenzen einer Reise, die über die API kommt.
type apiReise struct {
	hoechstens int          // so viele Reisen der API rechnen zugleich
	darf       func() error // fragt vor einer neuen Rechnung, ob der Besucher noch eine darf
	frist      time.Duration
	fertig     func(dauer time.Duration) // läuft, wenn die Rechnung endet, bevor jemand ihr Ergebnis bekommt
}

// ErrReiseFrist: Eine Rechnung der API lief länger als api.reise_frist. Ihre fertigen Tage bleiben, die nächste setzt dort fort.
var ErrReiseFrist = errors.New("Die Reise zu rechnen dauert länger, als die API am Stück rechnet. Die fertigen Tage bleiben, die nächste Frage setzt dort fort.")

// hoere meldet eine Anfrage an, die auf den Auftrag wartet; die Rückgabe meldet sie ab. Wartet danach frist lang niemand,
// endet die Rechnung (frist 0: nie). seite: Es fragt ein Besucher der Seite. Solange einer wartet, hat auch eine Rechnung der API
// Vorrang und keine Frist (v). Beitreten, Gehen und das Ende der Frist laufen alle unter x.mu. Aufruf mit gehaltenem x.mu.
func (x *reiseAuftrag) hoere(frist time.Duration, seite bool, v *vorfahrt) func() {
	x.hoerer++
	if x.verlassen != nil {
		x.verlassen.Stop()
	}
	seite = seite && x.nachrang != nil && !x.fertig
	if seite {
		x.seite++
		v.hebe(x.nachrang)
	}
	return func() {
		x.mu.Lock()
		defer x.mu.Unlock()
		if seite {
			if x.seite--; x.seite == 0 && !x.fertig {
				noch := cmp.Or(frist, seiteNochDa)
				x.seiteBis = time.Now().Add(noch)
				time.AfterFunc(noch, x.seiteGegangen)
			}
		}
		x.hoerer--
		if x.hoerer == 0 && frist > 0 && !x.fertig && x.abbruch != nil {
			x.verlassen = time.AfterFunc(frist, x.beendeVerlassen)
		}
	}
}

// seiteNochDa gilt statt auskunft.reise_zeiten_verlassen, wenn dort 0 steht (nie verlassen).
const seiteNochDa = 10 * time.Second

func (x *reiseAuftrag) beendeVerlassen() {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.hoerer == 0 && !x.fertig {
		x.abgebrochen = true
		x.abbruch()
	}
}

// seiteGegangen läuft, wenn der letzte Besucher der Seite nicht wiederkam: Die Rechnung gehört wieder der API. Ist deren Frist
// schon um, endet sie gleich.
func (x *reiseAuftrag) seiteGegangen() {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.seite > 0 || x.fertig || time.Now().Before(x.seiteBis) { // kam wieder oder ging später noch einmal
		return
	}
	x.nachrang.gehoben.Store(false)
	x.pruefeFrist()
}

// fristAbgelaufen läuft einmal, wenn api.reise_frist um ist.
func (x *reiseAuftrag) fristAbgelaufen() {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.fristUm = true
	x.pruefeFrist()
}

// pruefeFrist beendet die Rechnung, wenn ihre Frist um ist und kein Besucher der Seite wartet. Aufruf mit gehaltenem x.mu.
func (x *reiseAuftrag) pruefeFrist() {
	if x.fristUm && !x.fertig && !x.nachrang.gehoben.Load() {
		x.abgebrochen = true
		x.fristEnde()
	}
}

// auftragVorsatz unterscheidet die Aufträge zweier Starts: Fragt eine Seite nach dem Ausrollen mit der Nummer aus der
// vorigen Auskunft weiter, beginnt sie bei der neuen von vorn, statt deren erste Zeilen zu überspringen.
var auftragVorsatz = strconv.FormatInt(time.Now().UnixNano(), 36) + "-"

type reiseAuftraege struct {
	mu sync.Mutex
	m  map[string]*reiseAuftrag
	n  int
}

func (x *reiseAuftrag) zeile(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	x.zeilen = append(x.zeilen, b)
	close(x.neu)
	x.neu = make(chan struct{})
}

func (x *reiseAuftrag) schritt(s ReiseSchritt) {
	x.mu.Lock()
	x.anteil = max(x.anteil, s.Anteil)
	x.mu.Unlock()
	x.zeile(s)
}

// stand liefert die Zeilen ab i, ob der Auftrag fertig ist, und den Kanal für die nächste Zeile.
func (x *reiseAuftrag) stand(i int) ([][]byte, bool, <-chan struct{}) {
	x.mu.Lock()
	defer x.mu.Unlock()
	i = min(max(i, 0), len(x.zeilen))
	return x.zeilen[i:], x.fertig, x.neu
}

func (x *reiseAuftrag) beende(ant *Reisezeiten, err error, f *fehlerAntwort, jetzt time.Time) {
	if f != nil {
		x.zeile(f)
	} else {
		x.zeile(map[string]any{"ergebnis": ant})
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	x.fertig, x.ant, x.err, x.ende = true, ant, err, jetzt
	close(x.neu)
	x.neu = make(chan struct{})
}

// warte wartet, bis der Auftrag fertig ist oder ctx endet.
func (x *reiseAuftrag) warte(ctx context.Context) (*Reisezeiten, error) {
	for {
		_, fertig, neu := x.stand(0)
		if fertig {
			x.mu.Lock()
			defer x.mu.Unlock()
			return x.ant, x.err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-neu:
		}
	}
}

// reiseAuftragFuer findet den laufenden oder kürzlich fertigen Auftrag der Anfrage oder startet einen neuen.
// neu verlangt einen frischen Auftrag, falls der vorhandene mit einem Fehler endete. Die Anfrage ist damit angemeldet; geh meldet sie ab.
func (a *Auskunft) reiseAuftragFuer(von, nach string, vonH, bisH int, art string, neu bool, besucher string) (x *reiseAuftrag, geh func(), err error) {
	return a.reiseAuftragMit(von, nach, vonH, bisH, art, neu, besucher, nil)
}

// reiseAuftragMit ist reiseAuftragFuer auch für die API: Ihre Rechnungen zählen getrennt von denen der Seite, machen ihnen
// Platz (vorfahrt) und merken die Strecke nicht für das nächtliche Ergänzen.
func (a *Auskunft) reiseAuftragMit(von, nach string, vonH, bisH int, art string, neu bool, besucher string, api *apiReise) (x *reiseAuftrag, geh func(), err error) {
	k := strings.ToLower(strings.TrimSpace(von)) + "|" + strings.ToLower(strings.TrimSpace(nach)) + "|" + strconv.Itoa(vonH) + "|" + strconv.Itoa(bisH) + "|" + art
	s := &a.auftraege
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]*reiseAuftrag{}
	}
	jetzt, laufend := a.jetzt(), 0
	for schl, x := range s.m {
		x.mu.Lock()
		weg := x.fertig && jetzt.Sub(x.ende) > a.e.ReiseZeitenNachlauf.D()
		if !x.fertig && !x.abgebrochen && (x.nachrang != nil) == (api != nil) {
			laufend++
		}
		x.mu.Unlock()
		if weg {
			delete(s.m, schl)
		}
	}
	verlassen := a.e.ReiseZeitenVerlassen.D()
	if x, ok := s.m[k]; ok {
		x.mu.Lock()
		gescheitert := x.fertig && x.err != nil
		// niemand hat mehr gefragt, oder die Frist der API war um; wer jetzt fragt, braucht eine neue Rechnung
		beendet := x.abgebrochen || x.fertig && errors.Is(x.err, context.Canceled)
		if !(neu && gescheitert) && !beendet {
			defer x.mu.Unlock()
			return x, x.hoere(verlassen, api == nil, &a.vorfahrt), nil
		}
		x.mu.Unlock()
	}
	hoechstens := a.e.ReiseZeitenAuftraege
	if api != nil {
		hoechstens = api.hoechstens
	}
	if laufend >= hoechstens {
		metrikReiseAbgewiesen.Inc()
		return nil, nil, ErrAusgelastet
	}
	if api != nil {
		if err := api.darf(); err != nil {
			return nil, nil, err
		}
	}
	s.n++
	ctx, stop := context.WithTimeout(context.Background(), a.e.ReiseZeitenFrist.D())
	x = &reiseAuftrag{id: auftragVorsatz + strconv.Itoa(s.n), neu: make(chan struct{}), abbruch: stop}
	s.m[k] = x
	if api != nil {
		x.nachrang = &nachrang{}
		var brich context.CancelCauseFunc
		ctx, brich = context.WithCancelCause(mitNachrang(ctx, x.nachrang))
		x.fristEnde = func() { brich(ErrReiseFrist) }
		uhr := time.AfterFunc(api.frist, x.fristAbgelaufen)
		x.abbruch = func() { uhr.Stop(); stop() }
	}
	x.mu.Lock()
	geh = x.hoere(verlassen, api == nil, &a.vorfahrt)
	x.mu.Unlock()
	beginn := time.Now()
	go func() {
		defer x.abbruch()
		ctx = nutzung.MitBesucher(ctx, besucher) // zählt die Verbindung unter dem Besucher, der sie fragte
		ant, err := func() (ant *Reisezeiten, err error) {
			defer a.fange("Reisezeiten", &err)
			return a.reisezeiten(ctx, von, nach, vonH, bisH, art, func(s ReiseSchritt) { x.schritt(s) }, api == nil)
		}()
		if err != nil && errors.Is(context.Cause(ctx), ErrReiseFrist) {
			err = ErrReiseFrist
		}
		if api != nil {
			api.fertig(time.Since(beginn))
		}
		var f *fehlerAntwort
		if err != nil {
			_, fa := a.reiseFehler(err, von, nach)
			f = &fa
		}
		x.beende(ant, err, f, a.jetzt())
	}()
	return x, geh, nil
}

// fange macht aus einem Absturz den Fehler err. Eine Rechnung läuft ohne Anfrage in eigenen Goroutinen; dort beendete ein
// Absturz sonst den ganzen Dienst. Aufruf nur mit defer.
func (a *Auskunft) fange(was string, err *error) {
	if r := recover(); r != nil {
		a.log.Error(was+" abgestürzt", "fehler", r, "stapel", string(debug.Stack()))
		*err = fmt.Errorf("%s: Absturz: %v", was, r)
	}
}

// reiseFehler übersetzt einen Fehler der Reisezeiten in Status und Antwort.
func (a *Auskunft) reiseFehler(err error, von, nach string) (int, fehlerAntwort) {
	var ein EingabeFehler
	switch {
	case errors.As(err, &ein):
		return 400, fehlerAntwort{err.Error(), "eingabe"}
	case errors.Is(err, ErrNichtBereit):
		return 503, fehlerAntwort{err.Error(), "nicht_bereit"}
	case errors.Is(err, ErrAusgelastet):
		return 503, fehlerAntwort{"Gerade rechnen wir viele Reisen gleichzeitig. Versuch es in einer Minute noch einmal.", "ausgelastet"}
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, ErrReiseFrist):
		return 503, fehlerAntwort{"Diese Reise zu rechnen hat zu lange gedauert. Versuch es noch einmal oder wähl weniger Stunden.", "frist"}
	case errors.Is(err, context.Canceled):
		return 503, fehlerAntwort{"Die Rechnung wurde beendet, bevor alle Tage fertig waren. Frag noch einmal, dann geht es weiter.", "beendet"}
	default:
		a.log.Error("Reisezeiten fehlgeschlagen", "von", von, "nach", nach, "fehler", err)
		return 500, fehlerAntwort{"Die Reisezeiten ließen sich nicht rechnen. Versuch es in ein paar Minuten noch einmal.", "intern"}
	}
}
