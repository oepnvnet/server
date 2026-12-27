// Package api beantwortet die öffentliche API unter /api/v1 (Beschreibung: internal/api/vertrag) aus dem, was die Seite
// ohnehin rechnet, und hält ihre Grenzen ein: je Besucher (zaehler) und für alle zusammen (plaetze). Eine Frage der API
// darf nie einen Besucher der Seite warten lassen; darum hat sie eigene, wenige Plätze, einen eigenen Zwischenspeicher,
// höchstens api.kerne Kerne in der Datenbank, und ihre Reisen weichen denen der Seite.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/oepnvnet/server/internal/abfrage"
	"github.com/oepnvnet/server/internal/api/vertrag"
	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/frische"
	"github.com/oepnvnet/server/internal/rekonstruktion"
	"github.com/oepnvnet/server/internal/version"
	"github.com/oepnvnet/server/internal/zwischenspeicher"
)

// Fahrplan ist, was die API aus Fahrplan und Echtzeit im Speicher braucht (rekonstruktion.Auskunft). fest: Alle Tage hinter der Antwort
// waren schon endgültig, als die Rechnung sie ansah.
type Fahrplan interface {
	Jetzt() time.Time
	Datenstand(context.Context) (map[string]time.Time, error)
	TageImSpeicher(von, bis time.Time) bool
	SucheHalte(text string, anzahl int) ([]vertrag.Treffer, error)
	SucheLinien(text string, anzahl int) ([]vertrag.Treffer, error)
	SucheZuege(text string, anzahl int) ([]rekonstruktion.Zugname, error)
	LoeseHalt(name string) (*vertrag.Halt, []string, error)
	APIAbfahrten(ctx context.Context, halt string, t time.Time, dauer time.Duration, ankunft bool, verkehrsmittel string) (aus []vertrag.Abfahrt, hinweise []string, fest bool, err error)
	Beiwerk() uint64 // steigt, wenn sich Fahrplan, Namen, Wege oder zurückgesetzte Fakten ändern
	APIFahrt(ctx context.Context, kennung, zug, tag string) (f *vertrag.Fahrt, fest bool, err error)
	APIReise(ctx context.Context, von, nach string, abStunde, bisStunde int, tage string, g rekonstruktion.APIReisegrenzen) (r *vertrag.Reise, bis time.Time, err error)
}

// Zahlen ist, was die API aus der Datenbank braucht (abfrage.Dienst).
type Zahlen interface {
	Datenstand(context.Context) (von, bis string, err error)
	Gemeinden(context.Context) ([]abfrage.Gemeinde, error)
	Puenktlichkeit(context.Context, abfrage.Pfrage) (abfrage.Pkennzahlen, []abfrage.Pkennzahlen, error)
	TageFest(von, bis string) bool
	AufzuegeAm(ctx context.Context, bahnhof string) ([]abfrage.Aufzug, error)
	AufzuegeStill(context.Context) ([]abfrage.Aufzug, map[string]int, error)
}

// API beantwortet Fragen in den Grenzen von [api].
type API struct {
	e        einstellungen.API
	adresse  string // öffentliche Adresse der Instanz (editor.seo_adresse)
	f        Fahrplan
	z        Zahlen
	log      *slog.Logger
	zaehler  *zaehler
	alle     *plaetze
	teure    *plaetze
	eigene   jeBesucher // je Besucher eine teure Frage zugleich
	speicher *zwischenspeicher.Speicher[string, gemerkt]
	antwort  map[string]antworter

	abgewiesen *prometheus.CounterVec

	mu       sync.Mutex // schützt orte und zeitraum
	orte     []ort
	orteSeit time.Time // da gelesen
	orteBis  time.Time // so lange gelten sie, wenn der Zähler noch orteZu ist
	orteZu   uint64
	zeitraum [2]string
	zeitBis  time.Time
}

// gilt sagt, wie lange eine Antwort gilt; fest: ihre Zahlen ändern sich nicht mehr. ende: Danach darf sie niemand mehr bekommen. Meint
// die Frage heute, gestern oder jetzt, ist das die Mitternacht des Tages, an dem sie begann: Dann steht unter ihrer Adresse ein
// anderer Tag. Enthält eine Reise Tage, die sich noch ändern, ist es das Ende von deren Ergebnis.
type gilt struct {
	dauer time.Duration
	fest  bool
	ende  time.Time
}

type gemerkt struct {
	roh []byte
	bis time.Time
	g   gilt
}

type antworter func(ctx context.Context, b besucher, g vertrag.Angaben) (any, gilt, error)

var speicherAPI = zwischenspeicher.Neu("api")

// Neu legt die API an. adresse ist die öffentliche Adresse der Instanz.
func Neu(e einstellungen.API, adresse string, f Fahrplan, z Zahlen, log *slog.Logger) *API {
	a := &API{e: e, adresse: adresse, f: f, z: z, log: log, zaehler: neuerZaehler(e), alle: neuePlaetze(e.Gleichzeitig), teure: neuePlaetze(e.TeuerGleichzeitig),
		speicher: zwischenspeicher.NeuerSpeicher[string, gemerkt](speicherAPI, int64(e.SpeicherMB)<<20),
		abgewiesen: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "fahrtenschreiber_api_abgewiesen_gesamt",
			Help: "Fragen an die API, mit 429 abgewiesen: besucher (seine Grenze), platz (zu viele zugleich) oder reise (schon api.reisen_gleichzeitig Rechnungen)"}, []string{"grund"})}
	a.antwort = map[string]antworter{"suche": a.suche, "abfahrten": a.abfahrten, "puenktlichkeit": a.puenktlichkeit, "fahrt": a.fahrt, "reise": a.reise, "aufzuege": a.aufzuege, "daten": a.daten}
	for _, e := range vertrag.Endpunkte {
		if a.antwort[e.Name] == nil {
			panic("api: Endpunkt ohne Antwort: " + e.Name)
		}
	}
	return a
}

// Metriken sind die Werte der API für Prometheus.
func (a *API) Metriken() prometheus.Collector { return a.abgewiesen }

// GrenzenText nennt die Grenzen je Besucher in einem Satz.
func (a *API) GrenzenText() string {
	return fmt.Sprintf("Erlaubt sind %d Fragen je Minute, davon %d an die Pünktlichkeit und an ältere Tage, und %d neue Reisen je Stunde; danach kommt Status 429 mit Retry-After. "+
		"Mehrere Auswertungen laufen nacheinander, zwischen zwei Reisen liegen mindestens %d Sekunden.",
		a.e.JeMinute, a.e.TeuerJeMinute, a.e.ReisenJeStunde, int(reisePauseMindestens.Seconds()))
}

// Ergebnis ist eine Antwort, bevor sie über HTTP oder MCP geht.
type Ergebnis struct {
	Status int
	Roh    []byte // JSON
	Warten int    // Sekunden für Retry-After, 0: ohne
	gilt   gilt
}

// alsJSON schreibt ohne die Maskierung von & für HTML: Adressen in weiter bleiben lesbar.
func alsJSON(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	err := enc.Encode(v)
	return bytes.TrimSpace(b.Bytes()), err
}

func fehlerErgebnis(f *vertrag.Fehler) Ergebnis {
	roh, _ := alsJSON(f)
	return Ergebnis{Status: f.Status(), Roh: roh, Warten: f.Warten}
}

// zuViele ist der Fehler 429; grund zählt in der Metrik.
func (a *API) zuViele(grund string, warten time.Duration, text, hilfe string) *vertrag.Fehler {
	a.abgewiesen.WithLabelValues(grund).Inc()
	s := max(1, int(math.Ceil(warten.Seconds())))
	return &vertrag.Fehler{Fehler: text, Hilfe: fmt.Sprintf(hilfe, s), Art: "zu_viele", Warten: s}
}

const hilfeWarten = "Warte %d Sekunden und frag dann noch einmal (Retry-After nennt die Zeit)."

// zahle zieht eine Marke des Besuchers, außer seine Anfrage ist schon abgebrochen.
func (a *API) zahle(ctx context.Context, b besucher, klasse int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	warte, ok := a.zaehler.nimm(b, klasse, time.Now())
	if ok {
		return nil
	}
	text := map[int]string{
		klasseAlle:  fmt.Sprintf("Das waren mehr als %d Fragen in einer Minute.", a.e.JeMinute),
		klasseTeuer: fmt.Sprintf("Das waren mehr als %d Fragen nach Auswertungen oder älteren Tagen in einer Minute.", a.e.TeuerJeMinute),
		klasseReise: fmt.Sprintf("Das waren mehr als %d neue Reisen in einer Stunde.", a.e.ReisenJeStunde),
	}[klasse]
	return a.zuViele("besucher", warte, text, hilfeWarten)
}

// teuer zahlt eine teure Frage und tauscht ihren Platz gegen einen teuren: Wer darauf wartet, hält leichte Fragen nicht auf.
// Je Besucher läuft eine zugleich. Seine nächste reiht sich erst ein, wenn der Platz der vorigen ausgeruht hat; bis dahin ist
// dran, wer sonst wartet. Wer keinen Platz bekommt, bekommt seine Marke zurück.
func (a *API) teuer(ctx context.Context, b besucher) (frei func(), err error) {
	if err := a.zahle(ctx, b, klasseTeuer); err != nil {
		return nil, err
	}
	gibPlatzFrei(ctx)
	ende := time.Now().Add(a.e.Warten.D())
	eigenerFrei, ok := a.eigene.belege(ctx, b, a.e.Warten.D())
	if !ok {
		a.zaehler.gibZurueck(b, klasseTeuer)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, a.zuViele("besucher", a.wieder(a.teure), "Deine vorigen Auswertungen laufen noch, sie kommen nacheinander dran.", hilfeWarten)
	}
	p, ok := a.teure.belege(ctx, time.Until(ende))
	if !ok {
		eigenerFrei()
		a.zaehler.gibZurueck(b, klasseTeuer)
		return nil, a.belegt(ctx, a.teure)
	}
	return func() { p.gibFrei(eigenerFrei) }, nil
}

// wieder sagt einem Besucher ohne Platz, wann er wiederkommen soll: kurz bevor einer frei wird. Dann steht er schon in der
// Schlange. Käme er genau dann, wäre jedes Mal schon dran, wer ohne Pause fragt.
func (a *API) wieder(p *plaetze) time.Duration { return p.rest() - min(2*time.Second, a.e.Warten.D()) }

func (a *API) belegt(ctx context.Context, p *plaetze) error {
	if err := ctx.Err(); err != nil { // er bekam keinen, weil er nicht mehr fragt
		return err
	}
	return a.zuViele("platz", a.wieder(p), "Gerade fragen viele Programme zugleich.", hilfeWarten)
}

// Besucher bestimmt, wessen Grenzen für die Anfrage gelten.
func (a *API) Besucher(r *http.Request) besucher { return a.zaehler.besucher(r) }

// Frage beantwortet eine Frage an den Endpunkt e im Namen des Besuchers b, mit allen Grenzen.
func (a *API) Frage(ctx context.Context, b besucher, e *vertrag.Endpunkt, q url.Values) Ergebnis {
	if err := a.zahle(ctx, b, klasseAlle); err != nil {
		return a.ausFehler(ctx, e, err)
	}
	return a.beantworte(ctx, b, e, q, func() { a.zaehler.gibZurueck(b, klasseAlle) })
}

// beantworte ist Frage, wenn die Marke für eine Frage schon bezahlt ist. ohnePlatz läuft, wenn alle Plätze belegt blieben.
func (a *API) beantworte(ctx context.Context, b besucher, e *vertrag.Endpunkt, q url.Values, ohnePlatz func()) Ergebnis {
	angaben, f := e.Lies(q)
	if f != nil {
		return fehlerErgebnis(f)
	}
	beginn := a.f.Jetzt()
	schluessel := fmt.Sprintf("%s|%s|%d", angaben.Schluessel(), beginn.Format(time.DateOnly), a.f.Beiwerk()) // heute und gestern wechseln um Mitternacht
	if m, ok := a.speicher.Hole(schluessel); ok {
		if rest := time.Until(m.bis); rest > 0 {
			return Ergebnis{Status: http.StatusOK, Roh: m.roh, gilt: gilt{rest, m.g.fest, m.g.ende}}
		}
	}
	p, ok := a.alle.belege(ctx, a.e.Warten.D())
	if !ok {
		ohnePlatz()
		return a.ausFehler(ctx, e, a.belegt(ctx, a.alle))
	}
	platzFrei := func() { p.gibFrei(func() {}) }
	defer platzFrei()
	wert, g, err := a.antwort[e.Name](context.WithValue(datenbank.MitKernen(ctx, a.e.Kerne), platzSchluessel{}, platzFrei), b, angaben)
	if err != nil {
		return a.ausFehler(ctx, e, err)
	}
	if angaben.Relativ() { // unter derselben Adresse steht nach Mitternacht ein anderer Tag
		g.fest, g.ende = false, mitternachtNach(beginn)
	}
	if !g.ende.IsZero() {
		g.dauer = min(g.dauer, g.ende.Sub(a.f.Jetzt()))
	}
	if h, ok := wert.(interface{ Nenne(string) }); ok {
		h.Nenne(a.kurzeNennung())
	}
	roh, err := alsJSON(wert)
	if err != nil {
		return a.ausFehler(ctx, e, err)
	}
	if r, ok := wert.(*vertrag.Reise); ok && !r.Fertig {
		return Ergebnis{Status: http.StatusAccepted, Roh: roh, Warten: 2}
	}
	if g.dauer > 0 {
		a.speicher.Lege(schluessel, gemerkt{roh, time.Now().Add(g.dauer), g}, int64(len(roh)+len(schluessel)))
	}
	return Ergebnis{Status: http.StatusOK, Roh: roh, gilt: g}
}

// platzSchluessel führt im Kontext zu der Funktion, die den Platz der Frage vorzeitig freigibt: Eine Reise wartet meist nur.
type platzSchluessel struct{}

func gibPlatzFrei(ctx context.Context) {
	if frei, ok := ctx.Value(platzSchluessel{}).(func()); ok {
		frei()
	}
}

func mitternachtNach(t time.Time) time.Time {
	j, m, d := t.Date()
	return time.Date(j, m, d+1, 0, 0, 0, 0, t.Location())
}

// ausFehler macht aus jedem Fehler eine Antwort, die sagt, was nicht stimmt und was hilft.
func (a *API) ausFehler(ctx context.Context, e *vertrag.Endpunkt, err error) Ergebnis {
	var fertig *vertrag.Fehler
	var zahlen *abfrage.Fehler
	var eingabe rekonstruktion.EingabeFehler
	var ohne rekonstruktion.ErrOhneFahrplan
	var halt rekonstruktion.UnbekannterHalt
	beispiel := "Beispiel: " + a.adresse + e.BeispielPfad()
	switch {
	case errors.As(err, &fertig):
		return fehlerErgebnis(fertig)
	case errors.As(err, &halt):
		return fehlerErgebnis(a.unbekannterHalt(map[string]string{"Start": "von", "Ziel": "nach"}[halt.Rolle], halt.Name))
	case errors.As(err, &ohne):
		return fehlerErgebnis(&vertrag.Fehler{Fehler: ohne.Text, Hilfe: "Frag nach einem Tag aus diesem Zeitraum.", Art: "nicht_gefunden"})
	case errors.Is(err, rekonstruktion.ErrAusgelastet):
		return fehlerErgebnis(a.zuViele("reise", 15*time.Second, "Gerade rechnen wir schon eine Reise für ein anderes Programm.", hilfeWarten))
	case errors.Is(err, rekonstruktion.ErrNichtBereit):
		return fehlerErgebnis(&vertrag.Fehler{Fehler: "Wir laden gerade einen neuen Fahrplan.", Hilfe: "Versuch es in einer halben Minute noch einmal.", Art: "nicht_bereit", Warten: 30})
	case errors.As(err, &eingabe):
		return fehlerErgebnis(&vertrag.Fehler{Fehler: err.Error(), Hilfe: beispiel, Art: "eingabe"})
	case errors.As(err, &zahlen) && zahlen.Art == "belegt":
		return a.ausFehler(ctx, e, a.belegt(ctx, a.teure))
	case errors.As(err, &zahlen) && zahlen.Art == "grenze":
		return fehlerErgebnis(&vertrag.Fehler{Fehler: "Das sind zu viele Daten auf einmal.", Hilfe: "Nimm einen kürzeren Zeitraum oder grenze die Frage ein, etwa mit linie oder halt.", Art: "eingabe"})
	case errors.As(err, &zahlen) && zahlen.Art == "eingabe":
		return fehlerErgebnis(&vertrag.Fehler{Fehler: zahlen.Text, Hilfe: beispiel, Art: "eingabe"})
	case ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled):
		return fehlerErgebnis(&vertrag.Fehler{Fehler: "Die Antwort war nicht rechtzeitig fertig.", Hilfe: "Frag noch einmal; was schon gerechnet ist, bleibt.", Art: "nicht_bereit", Warten: 5})
	}
	a.log.Error("Frage an die API fehlgeschlagen", "endpunkt", e.Name, "fehler", err)
	return fehlerErgebnis(&vertrag.Fehler{Fehler: "Das hat gerade nicht geklappt.", Hilfe: "Versuch es in ein paar Minuten noch einmal.", Art: "intern"})
}

// offen erlaubt jeder Seite im Browser, die API zu lesen: Sie kennt keine Anmeldung und keine Cookies.
func offen(w http.ResponseWriter) {
	k := w.Header()
	k.Set("Access-Control-Allow-Origin", "*")
	k.Set("Access-Control-Expose-Headers", "Retry-After, ETag")
}

// Schreibe sendet ein Ergebnis über HTTP.
func (a *API) schreibe(w http.ResponseWriter, x Ergebnis) {
	offen(w)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	switch {
	case x.Status == http.StatusAccepted:
		frische.Setze(w, frische.Nie)
	case !x.gilt.ende.IsZero():
		jetzt := a.f.Jetzt()
		ende := jetzt.Add(x.gilt.dauer)
		if x.gilt.ende.Before(ende) {
			ende = x.gilt.ende
		}
		frische.BisStreng(w, ende, jetzt)
	case x.gilt.fest:
		frische.Tag(w, true)
	case x.gilt.dauer > 0:
		jetzt := time.Now()
		frische.Bis(w, jetzt.Add(x.gilt.dauer), jetzt)
	}
	if x.Warten > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(x.Warten))
	}
	w.WriteHeader(x.Status)
	w.Write(x.Roh) // ohne append: Mehrere Anfragen teilen sich die Antwort aus dem Zwischenspeicher
	w.Write([]byte{'\n'})
}

// Routen hängt /api/v1 an.
func (a *API) Routen(mux *frische.Mux) {
	if !a.e.Aktiv {
		return
	}
	for _, e := range vertrag.Endpunkte {
		mux.HandleFunc("GET "+e.Pfad(), frische.NachTag, func(w http.ResponseWriter, r *http.Request) {
			q, err := url.ParseQuery(r.URL.RawQuery)
			if err != nil {
				a.schreibe(w, fehlerErgebnis(&vertrag.Fehler{Fehler: "Die Adresse ist nicht richtig kodiert.", Hilfe: "Umlaute, Leerzeichen und & in Namen kodieren. Beispiel: " + a.adresse + e.BeispielPfad(), Art: "eingabe"}))
				return
			}
			a.schreibe(w, a.Frage(r.Context(), a.Besucher(r), e, q))
		})
	}
	beschreibung, err := vertrag.OpenAPI(a.adresse, version.Version, a.GrenzenText())
	if err != nil {
		panic("api: OpenAPI lässt sich nicht schreiben: " + err.Error())
	}
	mux.HandleFunc("GET "+vertrag.Basis+"/openapi.json", frische.Stunde, func(w http.ResponseWriter, r *http.Request) {
		offen(w)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Write(beschreibung)
	})
	a.mcpRouten(mux)
	mux.HandleFunc("/api/", frische.Nie, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions { // Anfrage des Browsers vor der eigentlichen Frage
			offen(w)
			w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "*")
			w.Header().Set("Access-Control-Max-Age", "86400")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		f := &vertrag.Fehler{Fehler: "Diese Adresse gibt es in der API nicht.", Hilfe: "Es gibt " + pfade() + ". Beschreibung: " + a.adresse + "/api", Art: "nicht_gefunden"}
		x := fehlerErgebnis(f)
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			f.Fehler, f.Hilfe, f.Art = "Die API beantwortet nur GET.", "Stell die Frage als Adresse, etwa "+a.adresse+vertrag.Endpunkte[0].BeispielPfad(), "eingabe"
			x = fehlerErgebnis(f)
			x.Status = http.StatusMethodNotAllowed
			w.Header().Set("Allow", "GET, HEAD, OPTIONS")
		}
		a.schreibe(w, x)
	})
}

func pfade() string {
	s := ""
	for i, e := range vertrag.Endpunkte {
		if i > 0 {
			s += ", "
		}
		s += e.Pfad()
	}
	return s
}
