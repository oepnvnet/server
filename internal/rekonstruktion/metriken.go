package rekonstruktion

import (
	"context"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/oepnvnet/server/internal/absturz"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/oepnvnet/server/internal/zwischenspeicher"
)

// Grenzen der Histogramme: Anfragen brauchen im Mittel 5 ms, 95 % unter 44 ms, Ausreißer bis 17 s (Messung vom
// 17.12.2026); Antworten reichen von kurzen JSON-Fehlern bis zu mehreren MB Karte. Tage laden aus einer Datei in
// Sekunden, aus ClickHouse bis zu einigen Minuten.
var (
	anfrageGrenzen = []float64{0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 20}
	antwortGrenzen = []float64{256, 1 << 10, 4 << 10, 16 << 10, 64 << 10, 256 << 10, 1 << 20, 4 << 20}
	tagGrenzen     = []float64{0.5, 1, 2.5, 5, 10, 30, 60, 120, 300, 600}
)

// routeUnbekannt steht für jede Adresse ohne eigenes Muster im ServeMux; so bleibt die Zahl der Reihen fest,
// gleich welche Pfade Besucher und Scanner aufrufen.
const routeUnbekannt = "unbekannt"

var (
	metrikAnfrageDauer = prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "fahrtenschreiber_http_anfrage_sekunden",
		Help: "Dauer einer HTTP-Anfrage an die Auskunft je Route (Muster im ServeMux) und Statusklasse", Buckets: anfrageGrenzen}, []string{"route", "klasse"})
	metrikAntwortGroesse = prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "fahrtenschreiber_http_antwort_bytes",
		Help: "Größe der Antwort in Bytes (nach gzip) je Route", Buckets: antwortGrenzen}, []string{"route"})
	metrikLaufend = prometheus.NewGauge(prometheus.GaugeOpts{Name: "fahrtenschreiber_http_laufend",
		Help: "HTTP-Anfragen, die die Auskunft gerade beantwortet"})
	metrikTagLaden = prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "fahrtenschreiber_tag_laden_sekunden",
		Help: "Dauer des Ladens der Echtzeit eines Tages je Weg (datei, clickhouse)", Buckets: tagGrenzen}, []string{"art"})
	metrikReiseAbgewiesen = prometheus.NewCounter(prometheus.CounterOpts{Name: "fahrtenschreiber_reise_zeiten_abgewiesen_gesamt",
		Help: "Anfragen an /reise/zeiten, abgewiesen, weil schon auskunft.reise_zeiten_auftraege Rechnungen liefen"})
	metrikQuelleNeues = prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "fahrtenschreiber_quelle_neues_sekunden",
		Help: "Unix-Zeit der jüngsten inhaltlichen Änderung je Quelle aus benachrichtigung.stillstand_quellen (höchstens benachrichtigung.stillstand_rueckschau alt)"}, []string{"quelle"})
	metrikQuelleStillNach = prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "fahrtenschreiber_quelle_still_nach_sekunden",
		Help: "So lange darf eine Quelle ohne inhaltliche Änderung bleiben (benachrichtigung.stillstand_nach)"}, []string{"quelle"})
	metrikReiseNachtBeginn = prometheus.NewGauge(prometheus.GaugeOpts{Name: "fahrtenschreiber_reise_nachtlauf_beginn_sekunden",
		Help: "Unix-Zeit, zu der der letzte nächtliche Lauf der Reisezeiten begann; 0 seit dem Start keiner"})
	metrikReiseNachtEnde = prometheus.NewGauge(prometheus.GaugeOpts{Name: "fahrtenschreiber_reise_nachtlauf_ende_sekunden",
		Help: "Unix-Zeit, zu der der letzte nächtliche Lauf der Reisezeiten fertig wurde; 0 seit dem Start keiner"})
	metrikDatenstand = prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "fahrtenschreiber_daten_stand_sekunden",
		Help: "Unix-Zeit des jüngsten verarbeiteten Datensatzes je Quelle, wie ClickHouse ihn kennt"}, []string{"quelle"})

	fahrzeugStandSekunden = prometheus.NewHistogram(prometheus.HistogramOpts{Name: "fahrtenschreiber_fahrzeug_stand_sekunden",
		Help: "Rechenzeit eines Stands der Fahrzeugkarte (alle fahrenden Fahrzeuge in Deutschland)", Buckets: anfrageGrenzen})
	fahrzeugeImStand = prometheus.NewGauge(prometheus.GaugeOpts{Name: "fahrtenschreiber_fahrzeuge_im_stand",
		Help: "Fahrzeuge im zuletzt gerechneten Stand der Fahrzeugkarte"})

	tagLadenDatei      = metrikTagLaden.WithLabelValues("datei")
	tagLadenClickHouse = metrikTagLaden.WithLabelValues("clickhouse")

	speicherTage         = zwischenspeicher.Neu("tage")
	speicherKarte        = zwischenspeicher.Neu("karte")
	speicherReiseZeiten  = zwischenspeicher.Neu("reise_zeiten")
	speicherReiseEinzeln = zwischenspeicher.Neu("reise_einzeln")

	reiseTageWartend atomic.Int64 // Tage von /reise/zeiten, die auf einen Platz unter reise_zeiten_gleichzeitig warten
)

// MitMetriken meldet weitere Werte unter /metrics an (öffentliche API). Vor dem Start aufrufen.
func (a *Auskunft) MitMetriken(c ...prometheus.Collector) { a.sammler = append(a.sammler, c...) }

// registriereMetriken meldet die Metriken der Auskunft bei reg an, die Messgrößen des Zustands mit Lesern auf a.
func (a *Auskunft) registriereMetriken(reg prometheus.Registerer) {
	reg.MustRegister(metrikAnfrageDauer, metrikAntwortGroesse, metrikLaufend, metrikTagLaden, metrikReiseAbgewiesen, metrikDatenstand, fahrzeugStandSekunden, fahrzeugeImStand,
		metrikQuelleNeues, metrikQuelleStillNach, metrikReiseNachtBeginn, metrikReiseNachtEnde)
	zwischenspeicher.Registriere(reg)
	reg.MustRegister(a.sammler...)
	reg.MustRegister(
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "fahrtenschreiber_tage_im_speicher", Help: "Tage mit Echtzeit im Arbeitsspeicher"}, func() float64 {
			a.mu.RLock()
			defer a.mu.RUnlock()
			return float64(len(a.tage))
		}),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "fahrtenschreiber_echtzeit_rueckstand_sekunden",
			Help: "So lange lud der offene Tag, der am weitesten zurückliegt, keine Echtzeit mehr nach"}, func() float64 { return a.rueckstand().Seconds() }),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "fahrtenschreiber_tage_im_speicher_bytes",
			Help: "Geschätzter Arbeitsspeicher der Tage mit Echtzeit (Änderungen, Listen und Verzeichnisse, ohne Fahrplan)"}, func() float64 {
			a.mu.RLock()
			tage := make([]*Zeitleiste, 0, len(a.tage))
			for _, z := range a.tage {
				tage = append(tage, z)
			}
			a.mu.RUnlock()
			var n int64
			for _, z := range tage {
				n += z.Groesse()
			}
			return float64(n)
		}),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "fahrtenschreiber_reise_zeiten_auftraege_laufend", Help: "Laufende Rechnungen von /reise/zeiten"}, func() float64 {
			return float64(a.auftraege.laufend())
		}),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "fahrtenschreiber_reise_zeiten_tage_laufend", Help: "Tage, die /reise/zeiten gerade rechnet (höchstens auskunft.reise_zeiten_gleichzeitig)"}, func() float64 {
			return float64(len(a.plaetze.tage))
		}),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "fahrtenschreiber_reise_zeiten_tage_wartend", Help: "Tage von /reise/zeiten, die auf einen freien Platz zum Rechnen warten"}, func() float64 {
			return float64(reiseTageWartend.Load())
		}),
	)
}

// routenReihen sind die Reihen einer Route und Statusklasse, beim ersten Auftreten aufgelöst.
type routenReihen struct {
	dauer, groesse prometheus.Observer
}

type routenSchluessel struct {
	route  string
	klasse int
}

var routenJe sync.Map // routenSchluessel → *routenReihen

var klassenNamen = [6]string{"", "1xx", "2xx", "3xx", "4xx", "5xx"}

func reihenFuer(route string, status int) *routenReihen {
	k := routenSchluessel{route, min(max(status/100, 1), 5)}
	if r, ok := routenJe.Load(k); ok {
		return r.(*routenReihen)
	}
	r, _ := routenJe.LoadOrStore(k, &routenReihen{metrikAnfrageDauer.WithLabelValues(route, klassenNamen[k.klasse]), metrikAntwortGroesse.WithLabelValues(route)})
	return r.(*routenReihen)
}

// routeVon macht aus dem Muster, das der ServeMux gewählt hat, das Label route. Ohne Muster (keine Route, 405) und
// für den Auffänger "/" steht routeUnbekannt.
func routeVon(muster string) string {
	if muster == "" || muster == "/" {
		return routeUnbekannt
	}
	return muster
}

// misst umschließt den ServeMux direkt: Er trägt das gewählte Muster in r.Pattern ein, das danach das Label route ist.
// Nie den rohen Pfad als Label nehmen, er kommt von außen.
func misst(mux http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		metrikLaufend.Inc()
		beginn := time.Now()
		s := &messSchreiber{ResponseWriter: w}
		defer func() {
			metrikLaufend.Dec()
			p := recover()
			status := s.status
			if p != nil {
				status = http.StatusInternalServerError
			} else if status == 0 {
				status = http.StatusOK
			}
			reihen := reihenFuer(routeVon(r.Pattern), status)
			reihen.dauer.Observe(time.Since(beginn).Seconds())
			reihen.groesse.Observe(float64(s.bytes))
			if p != nil {
				panic(p)
			}
		}()
		mux.ServeHTTP(s, r)
	})
}

// messSchreiber merkt sich Status und geschriebene Bytes. Flush und ReadFrom reicht er weiter (NDJSON von
// /reise/zeiten, Dateien der Oberfläche).
type messSchreiber struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (s *messSchreiber) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *messSchreiber) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	n, err := s.ResponseWriter.Write(b)
	s.bytes += int64(n)
	return n, err
}

func (s *messSchreiber) ReadFrom(r io.Reader) (int64, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	n, err := io.Copy(s.ResponseWriter, r)
	s.bytes += n
	return n, err
}

func (s *messSchreiber) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *messSchreiber) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// Groesse schätzt den Arbeitsspeicher der Zeitleiste in Bytes: Änderungen, Listen je Fahrt, Verzeichnisse der Quellen
// und den IRIS-Index. Maps zählen mit Schlüssel, Wert und rund 8 Byte Verwaltung je Eintrag.
func (z *Zeitleiste) Groesse() int64 {
	const (
		aenderungB = int64(unsafe.Sizeof(aenderung{}))
		listeB     = int64(unsafe.Sizeof([]aenderung{}))
		textB      = int64(unsafe.Sizeof(""))
		irisB      = int64(unsafe.Sizeof(irisEintrag{}))
	)
	z.mu.RLock()
	defer z.mu.RUnlock()
	var n int64
	for _, l := range z.jeFahrt {
		n += int64(cap(l))*aenderungB + 4 + listeB + 8
	}
	n += int64(len(z.quelleVon)) * (4 + textB + 8)
	n += int64(len(z.irisIdx)) * irisB
	if fl := z.flach; fl != nil {
		n += int64(cap(fl.werte))*aenderungB + int64(cap(fl.fahrten))*4 + int64(cap(fl.start))*4 + int64(cap(fl.quelle))
	}
	return n
}

// datenstandQuelle liefert die Zeit des jüngsten verarbeiteten Datensatzes je Quelle (ClickHouse).
type datenstandQuelle interface {
	Datenstand(ctx context.Context) (map[string]time.Time, error)
}

// messeDatenstand liest den Datenstand je Quelle im Abstand auskunft.datenstand_takt, bis ctx endet. Eine kleine
// Abfrage auf verarbeitung_stand; die Anfragen der Besucher lösen sie nie aus.
func (a *Auskunft) messeDatenstand(ctx context.Context) {
	q, ok := a.q.(datenstandQuelle)
	if !ok || a.e.DatenstandTakt.D() <= 0 {
		return
	}
	bekannt := map[string]bool{}
	t := time.NewTicker(a.e.DatenstandTakt.D())
	defer t.Stop()
	for {
		var stand map[string]time.Time
		err := absturz.Sicher(a.log, "Lesen des Datenstands", func() (err error) {
			stand, err = q.Datenstand(ctx)
			return err
		})
		if err != nil && ctx.Err() == nil {
			a.log.Warn("Datenstand je Quelle nicht gelesen; die Metrik behält den letzten Wert", "fehler", err)
		}
		if err == nil {
			for quelle, zeit := range stand {
				metrikDatenstand.WithLabelValues(quelle).Set(float64(zeit.Unix()))
				bekannt[quelle] = true
			}
			for quelle := range bekannt {
				if _, ok := stand[quelle]; !ok {
					metrikDatenstand.DeleteLabelValues(quelle)
					delete(bekannt, quelle)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// laufend zählt die Rechnungen, die noch nicht fertig sind.
func (s *reiseAuftraege) laufend() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, x := range s.m {
		x.mu.Lock()
		if !x.fertig {
			n++
		}
		x.mu.Unlock()
	}
	return n
}

// Datenstand liefert je Quelle die Zeit des jüngsten verarbeiteten Datensatzes.
func (q CHQuelle) Datenstand(ctx context.Context) (map[string]time.Time, error) {
	return q.CH.Datenstand(ctx)
}
