package rekonstruktion

import (
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/oepnvnet/server/internal/absturz"
)

// Länge jeder Fahrt laut Plan: je Paar aufeinanderfolgender Halte der Weg auf den Gleisen (Streckendatei des Dienstes
// gleise) oder auf der Straße (Dienst strassen), sonst die Luftlinie zwischen den Halten. Einmal je Fahrplan und Stand der Dateien im
// Hintergrund gerechnet, sobald die Sicht „Zahlen“ (Kilometer je Gattung) danach fragt. shapes.txt mit shape_dist_traveled zeichnet der
// Verarbeiter nicht auf; die Verläufe aus DELFI folgen bei Zügen nur den Halten.

// FahrtStrecke ist die geplante Länge einer Fahrt.
type FahrtStrecke struct {
	Meter    float64 // ganze Fahrt
	WegMeter float64 // davon entlang Gleis oder Straße gemessen, der Rest als Luftlinie
	DauerS   int32   // erste Abfahrt bis letzte Ankunft laut Plan
}

// fahrtStrecken hält die Längen aller Fahrten eines Fahrplans.
type fahrtStrecken struct {
	p              *Fahrplan
	meter, wegM    []float32
	paare, wegPaar int // Paare von Halten, davon mit Weg aus einer Streckendatei
	// Stand der beiden Dateien vor dem Lesen; unlesbar: Eine war da, ließ sich aber nicht lesen
	stand    [2]dateiStand
	unlesbar bool
}

func (a *Auskunft) wegeDateien() [2]string {
	return [2]string{a.e.KarteStreckenDatei, a.e.KarteStrassenDatei}
}

// veraltet meldet, ob eine der Dateien da ist und einen anderen Stand hat als beim Rechnen, auch wenn sie damals noch fehlte.
func (fs *fahrtStrecken) veraltet(dateien [2]string) bool {
	return neueDatei(dateien[0], fs.stand[0]) || neueDatei(dateien[1], fs.stand[1])
}

// streckenDatei liest aus einer Streckendatei (gleise oder strassen) nur Von, Nach und Meter; die Polylinien bleiben
// ungelesen im Strom.
type streckenDatei struct {
	Strecken []struct {
		Von   string `json:"von"`
		Nach  string `json:"nach"`
		Meter int    `json:"meter"`
	} `json:"strecken"`
}

func liesStreckenMeter(pfad string) (*streckenDatei, error) {
	f, err := os.Open(pfad)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var r io.Reader = f
	if strings.HasSuffix(pfad, ".gz") {
		g, err := gzip.NewReader(f)
		if err != nil {
			return nil, err
		}
		defer g.Close()
		r = g
	}
	var d streckenDatei
	if err := json.NewDecoder(r).Decode(&d); err != nil {
		return nil, err
	}
	return &d, nil
}

// berechneFahrtStrecken rechnet die Längen aller Fahrten von p. dateien sind Streckendateien (erst Gleise, dann
// Straßen; ein Paar aus der ersten gilt); fehlt eine, bleibt es dort bei der Luftlinie.
func berechneFahrtStrecken(p *Fahrplan, dateien [2]string, log *slog.Logger) (*fahrtStrecken, error) {
	fs := &fahrtStrecken{p: p, meter: make([]float32, len(p.Fahrten)), wegM: make([]float32, len(p.Fahrten))}
	weg := map[[2]int32]float32{} // je Paar von Stationen (kleinere zuerst)
	for i, pfad := range dateien {
		if pfad == "" {
			continue
		}
		fs.stand[i] = dateiStandVon(pfad)
		d, err := liesStreckenMeter(pfad)
		if err != nil {
			log.Warn("Streckendatei für die Längen der Fahrten nicht lesbar; dort gilt die Luftlinie", "datei", pfad, "fehler", err)
			fs.unlesbar = fs.unlesbar || fs.stand[i] != dateiStand{}
			continue
		}
		for _, s := range d.Strecken {
			x, okX := p.HaltNach[s.Von]
			y, okY := p.HaltNach[s.Nach]
			if !okX || !okY || s.Meter <= 0 {
				continue
			}
			x, y = ort(p, x), ort(p, y)
			k := [2]int32{min(x, y), max(x, y)}
			if _, ok := weg[k]; !ok && x != y {
				weg[k] = float32(s.Meter)
			}
		}
	}
	n := len(p.Fahrten)
	teile := runtime.GOMAXPROCS(0)
	var wg sync.WaitGroup
	var mu sync.Mutex
	fehler := make([]error, teile)
	for t := range teile {
		wg.Go(func() {
			defer absturz.Fange(log, "Rechnen der Längen", &fehler[t])
			paare, wegPaar := 0, 0
			for f := t * n / teile; f < (t+1)*n/teile; f++ {
				a, e := p.Positionen(int32(f))
				var m, w float64
				for i := a + 1; i < e; i++ {
					h0, h1 := p.HaltIdx[i-1], p.HaltIdx[i]
					x, y := ort(p, h0), ort(p, h1)
					paare++
					if x == y {
						continue
					}
					if l, ok := weg[[2]int32{min(x, y), max(x, y)}]; ok {
						m += float64(l)
						w += float64(l)
						wegPaar++
						continue
					}
					m += entfernung(p.Halte[h0].Lat, p.Halte[h0].Lon, p.Halte[h1].Lat, p.Halte[h1].Lon)
				}
				fs.meter[f], fs.wegM[f] = float32(m), float32(w)
			}
			mu.Lock()
			fs.paare += paare
			fs.wegPaar += wegPaar
			mu.Unlock()
		})
	}
	wg.Wait()
	if err := errors.Join(fehler...); err != nil {
		return nil, err
	}
	return fs, nil
}

// rechneFahrtStrecken rechnet die Längen zum Fahrplan p (StreckenBereit startet es im Hintergrund).
func (a *Auskunft) rechneFahrtStrecken(p *Fahrplan) (err error) {
	defer a.fange("Rechnen der Längen", &err)
	start := time.Now()
	fs, err := berechneFahrtStrecken(p, a.wegeDateien(), a.log)
	if err != nil {
		return err
	}
	if alt := a.strecken.Load(); fs.unlesbar && alt != nil && alt.p == p { // etwa halb kopiert: Die Längen von davor gelten bis zur nächsten
		kopie := *alt
		kopie.stand = fs.stand
		fs = &kopie
	}
	if a.legeFuer(p, func() { a.strecken.Store(fs) }) {
		a.BeiwerkNeu()
	}
	a.log.Info("Längen der Fahrten gerechnet", "fahrten", len(fs.meter), "paare", fs.paare, "paare_mit_weg", fs.wegPaar,
		"sekunden", time.Since(start).Seconds())
	return nil
}

// FahrtStrecke liefert die Länge der Fahrt mit diesem Hash der trip_id (cityHash64, wie ankunft.fahrt in ClickHouse)
// im aktuellen Fahrplan; false, wenn die Fahrt dort fehlt oder die Längen noch nicht gerechnet sind.
func (a *Auskunft) FahrtStrecke(hash uint64) (FahrtStrecke, bool) {
	fs := a.strecken.Load()
	if fs == nil {
		return FahrtStrecke{}, false
	}
	f, ok := fs.p.FahrtNachHash(hash)
	if !ok {
		return FahrtStrecke{}, false
	}
	s, e := fs.p.Positionen(f)
	return FahrtStrecke{Meter: float64(fs.meter[f]), WegMeter: float64(fs.wegM[f]), DauerS: fs.p.An[e-1] - fs.p.Ab[s]}, true
}

// StreckenBereit meldet, ob die Längen der Fahrten zum aktuellen Fahrplan und den Streckendateien von jetzt gerechnet sind; sonst beginnt
// es sie im Hintergrund zu rechnen und meldet false.
func (a *Auskunft) StreckenBereit() bool {
	a.mu.RLock()
	p := a.p
	a.mu.RUnlock()
	if p == nil {
		return false
	}
	if fs := a.strecken.Load(); fs != nil && fs.p == p && !fs.veraltet(a.wegeDateien()) {
		return true
	}
	if time.Now().UnixNano() >= a.streckenErst.Load() && a.streckenLaufen.CompareAndSwap(false, true) {
		go func() {
			defer a.streckenLaufen.Store(false)
			if err := a.rechneFahrtStrecken(p); err != nil { // sonst begänne jede Frage die Rechnung von vorn
				a.streckenErst.Store(time.Now().Add(max(a.e.KarteGleisePruefen.D(), time.Minute)).UnixNano())
				a.log.Warn("Längen der Fahrten nicht gerechnet; die Zahlen kommen bis zum nächsten Versuch ohne Kilometer", "fehler", err)
			}
		}()
	}
	return false
}
