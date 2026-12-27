package rekonstruktion

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oepnvnet/server/internal/absturz"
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

	hoerer      int                     // Anfragen, die gerade auf den Auftrag warten
	verlassen   *time.Timer             // läuft, solange niemand wartet, und beendet dann die Rechnung
	verlassenAb time.Time               // frühestens dann
	brich       context.CancelCauseFunc // beendet die Rechnung, nur über brichAb
	abgebrochen bool                    // sie endet vor der Zeit; wer ab dann fragt, bekommt eine neue

	nachrang *nachrang // Rechnung der API, nil: der Seite
	anteil   float64   // so viel ist gerechnet, 0 bis 1
}

// apiReise sind die Grenzen einer Reise, die über die API kommt.
type apiReise struct {
	hoechstens int          // so viele Reisen der API rechnen zugleich
	darf       func() error // fragt vor einer neuen Rechnung, ob der Besucher noch eine darf
	frist      time.Duration
	fertig     func(dauer time.Duration) // läuft, wenn die Rechnung endet, bevor jemand ihr Ergebnis bekommt
}

// reiseAbholen: So lange nach dem Ende bekommt, wer auf eine Rechnung wartete, ihr Ergebnis, auch wenn es nicht mehr gilt
// (Reisezeiten.bis). Seite und Programme fragen alle paar Sekunden, ob sie fertig ist, und sollen sie nicht noch einmal anstoßen.
const reiseAbholen = time.Minute

// ErrReiseFrist: Eine Rechnung der API lief länger als api.reise_frist. Ihre fertigen Tage bleiben, die nächste setzt dort fort.
var ErrReiseFrist = errors.New("Die Reise zu rechnen dauert länger, als die API am Stück rechnet. Die fertigen Tage bleiben, die nächste Frage setzt dort fort.")

// hoere meldet eine Anfrage an, die auf den Auftrag wartet; die Rückgabe meldet sie ab. Wartet danach frist lang niemand,
// endet die Rechnung (frist 0: nie). Aufruf mit gehaltenem x.mu.
func (x *reiseAuftrag) hoere(frist time.Duration) func() {
	x.hoerer++
	if x.verlassen != nil {
		x.verlassen.Stop()
	}
	return func() {
		x.mu.Lock()
		defer x.mu.Unlock()
		x.hoerer--
		if x.hoerer == 0 && frist > 0 && !x.fertig {
			x.verlassenAb = time.Now().Add(frist)
			x.verlassen = time.AfterFunc(frist, x.beendeVerlassen)
		}
	}
}

func (x *reiseAuftrag) beendeVerlassen() {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.hoerer == 0 && !time.Now().Before(x.verlassenAb) { // sonst kam noch jemand, und eine jüngere Uhr läuft
		x.brichAb(context.Canceled)
	}
}

// brichAb beendet die Rechnung vor der Zeit. Unter demselben Schloss wie das Anmelden: Eine Anfrage bekommt nie eine Rechnung, die
// gerade endet. Aufruf mit gehaltenem x.mu.
func (x *reiseAuftrag) brichAb(grund error) {
	if !x.fertig && !x.abgebrochen && x.brich != nil {
		x.abgebrochen = true
		x.brich(grund)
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
	if x.verlassen != nil {
		x.verlassen.Stop()
	}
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
// auftrag ist die Nummer der Rechnung, auf die der Fragende schon wartet: Nur er bekommt auch ihren Fehler oder kurz nach ihrem Ende
// ein Ergebnis, das nicht mehr gilt (reiseAbholen). Für alle anderen beginnt dann eine neue. Die Anfrage ist damit angemeldet; geh meldet sie ab.
func (a *Auskunft) reiseAuftragFuer(von, nach string, vonH, bisH int, art string, auftrag, besucher string) (x *reiseAuftrag, geh func(), err error) {
	return a.reiseAuftragMit(von, nach, vonH, bisH, art, auftrag, besucher, nil)
}

// reiseAuftragMit ist reiseAuftragFuer auch für die API. Seite und API haben eigene Aufträge, auch für dieselbe Reise: Die der API
// zählen getrennt, haben ihre eigene Frist, machen denen der Seite Platz (vorfahrt) und merken die Strecke nicht für das nächtliche
// Ergänzen. Fertige Tage teilen sich beide über die Speicher.
func (a *Auskunft) reiseAuftragMit(von, nach string, vonH, bisH int, art string, auftrag, besucher string, api *apiReise) (x *reiseAuftrag, geh func(), err error) {
	k := strings.ToLower(strings.TrimSpace(von)) + "|" + strings.ToLower(strings.TrimSpace(nach)) + "|" + strconv.Itoa(vonH) + "|" + strconv.Itoa(bisH) + "|" + art
	if api != nil {
		k = "api|" + k
	}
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
		abgelaufen := x.ant != nil && x.ant.abgelaufen(a, jetzt)
		seine := auftrag == x.id
		holtAb := (seine || api != nil) && jetzt.Sub(x.ende) < reiseAbholen // Programme nennen der API keine Nummer
		if (seine || !gescheitert) && (!abgelaufen || holtAb) && !x.abgebrochen {
			defer x.mu.Unlock()
			return x, x.hoere(verlassen), nil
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
	ctx, brich := context.WithCancelCause(context.Background())
	x = &reiseAuftrag{id: auftragVorsatz + strconv.Itoa(s.n), neu: make(chan struct{}), brich: brich}
	s.m[k] = x
	frist, grund := a.e.ReiseZeitenFrist.D(), context.DeadlineExceeded
	if api != nil {
		x.nachrang = &nachrang{}
		ctx = mitNachrang(ctx, x.nachrang)
		if api.frist < frist {
			frist, grund = api.frist, ErrReiseFrist
		}
	}
	uhr := time.AfterFunc(frist, func() {
		x.mu.Lock()
		defer x.mu.Unlock()
		x.brichAb(grund)
	})
	x.mu.Lock()
	geh = x.hoere(verlassen)
	x.mu.Unlock()
	beginn := time.Now()
	go func() {
		defer brich(nil)
		defer uhr.Stop()
		ctx = nutzung.MitBesucher(ctx, besucher) // zählt die Verbindung unter dem Besucher, der sie fragte
		ant, err := func() (ant *Reisezeiten, err error) {
			defer a.fange("Reisezeiten", &err)
			return a.reisezeiten(ctx, von, nach, vonH, bisH, art, func(s ReiseSchritt) { x.schritt(s) }, api == nil, false)
		}()
		if grund := context.Cause(ctx); grund != nil { // auch ohne Fehler: die letzten Suchen können fehlen
			ant, err = nil, grund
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
	if r := recover(); r != nil { // nicht absturz.Fange: recover wirkt nur in der Funktion, die mit defer aufgerufen ist
		*err = absturz.Melde(a.log, was, r)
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
