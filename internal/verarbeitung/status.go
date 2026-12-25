package verarbeitung

import (
	"encoding/json"
	"net/http"
	"net/http/pprof"
	"sort"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/planer"
)

var (
	metrikDatensaetze = prometheus.NewDesc("fahrtenschreiber_verarbeitet_datensaetze", "Verarbeitete Datensätze je Quelle seit dem Start", []string{"quelle"}, nil)
	metrikQuarantaene = prometheus.NewDesc("fahrtenschreiber_verarbeitet_quarantaene", "Datensätze in der Quarantäne je Quelle seit dem Start", []string{"quelle"}, nil)
	metrikLetzte      = prometheus.NewDesc("fahrtenschreiber_verarbeitet_letzte_zeit_sekunden", "Unix-Zeit des zuletzt verarbeiteten Datensatzes", []string{"quelle"}, nil)
	metrikFehler      = prometheus.NewDesc("fahrtenschreiber_verarbeitet_fehler", "1, solange die Verarbeitung einer Quelle gestört ist", []string{"quelle"}, nil)
	metrikErwartet    = prometheus.NewDesc("fahrtenschreiber_quelle_erwartet_ab_sekunden", "Unix-Zeit, nach der der letzte erfolgreiche Abruf einer Quelle liegen muss; sonst ist sie länger still als ihr Abstand oder Zeitplan erlaubt (nur mit stille_melden)", []string{"quelle"}, nil)
	metrikProbleme    = prometheus.NewDesc("fahrtenschreiber_verarbeitet_probleme", "Zahl der Probleme, die /health meldet (gestörte Quellen, Quellen ohne Fortschritt, Starts ohne Fortschritt)", nil, nil)
)

type sammlerMetriken struct{ v *Verarbeiter }

func (s sammlerMetriken) Describe(ch chan<- *prometheus.Desc) {
	ch <- metrikDatensaetze
	ch <- metrikQuarantaene
	ch <- metrikLetzte
	ch <- metrikFehler
	ch <- metrikProbleme
	ch <- metrikErwartet
}

func (s sammlerMetriken) Collect(ch chan<- prometheus.Metric) {
	for q, st := range s.v.Staende() {
		ch <- prometheus.MustNewConstMetric(metrikDatensaetze, prometheus.CounterValue, float64(st.Datensaetze), q)
		ch <- prometheus.MustNewConstMetric(metrikQuarantaene, prometheus.CounterValue, float64(st.Quarantaene), q)
		ch <- prometheus.MustNewConstMetric(metrikLetzte, prometheus.GaugeValue, float64(st.LetzteZeit.Unix()), q)
		fehler := 0.0
		if st.Fehler != "" {
			fehler = 1
		}
		ch <- prometheus.MustNewConstMetric(metrikFehler, prometheus.GaugeValue, fehler, q)
		if qe, ok := s.v.e.Quellen[q]; ok && qe.StilleMelden {
			ch <- prometheus.MustNewConstMetric(metrikErwartet, prometheus.GaugeValue, float64(planer.ErwartetAb(qe, time.Now()).Unix()), q)
		}
	}
	ch <- prometheus.MustNewConstMetric(metrikProbleme, prometheus.GaugeValue, float64(len(s.v.probleme(time.Now()))))
}

// Handler liefert /health (JSON, 200 oder 503 bei einem Problem, siehe probleme) und /metrics.
func (v *Verarbeiter) Handler() http.Handler {
	reg := prometheus.NewRegistry()
	reg.MustRegister(sammlerMetriken{v}, collectors.NewGoCollector())
	reg.MustRegister(v.metriken.sammler()...)
	datenbank.RegistriereMetriken(reg)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		st := v.Staende()
		namen := make([]string, 0, len(st))
		for n := range st {
			namen = append(namen, n)
		}
		sort.Strings(namen)
		probleme := v.probleme(time.Now())
		gesund := len(probleme) == 0
		quellen := map[string]any{}
		for _, n := range namen {
			s := st[n]
			quellen[n] = map[string]any{"tag": s.Tag, "datensatz": s.Datensatz, "letzte_zeit": s.LetzteZeit.Format(time.RFC3339), "datensaetze": s.Datensaetze,
				"quarantaene": s.Quarantaene, "rueckstand": s.Rueckstand, "fortschritt": s.Fortschritt.Format(time.RFC3339),
				"geprueft": s.Geprueft.UTC().Format(time.RFC3339)}
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if !gesund {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		json.NewEncoder(w).Encode(map[string]any{"gesund": gesund, "probleme": probleme, "quellen": quellen})
	})
	mux.Handle("GET /metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))
	if v.e.Verarbeiter.Profil {
		mux.HandleFunc("GET /debug/pprof/", pprof.Index)
		mux.HandleFunc("GET /debug/pprof/profile", pprof.Profile)
	}
	return mux
}
