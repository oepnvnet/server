package rekonstruktion

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/oepnvnet/server/internal/frische"
)

// Baustellen und Sperrungen auf Autobahnen für die Live-Karte (GET /karte/baustellen/{z}/{x}/{y}): nur, was jetzt gilt, ohne
// Text und Linie; die liefert /karte/baustelle?id= beim Antippen. Der Bestand für ganz Deutschland (rund 1.700 Ereignisse)
// steht im Speicher, so fragt nicht jeder Ausschnitt die Datenbank.

const (
	baustellenKachel = 6
	// baustellenAlter: so alt darf der Bestand sein; die Aufzeichnung fragt die Autobahn GmbH alle 15 Minuten.
	baustellenAlter = 5 * time.Minute
)

type baustellenSpeicher struct {
	mu      sync.Mutex
	zeit    time.Time
	kacheln map[uint64][]KachelBaustelle
}

// KachelBaustelle ist ein Ereignis auf einer Autobahn.
type KachelBaustelle struct {
	ID       string  `json:"id"`
	Titel    string  `json:"titel"`
	Art      string  `json:"art"` // baustelle, sperrung oder warnung
	Gesperrt bool    `json:"gesperrt,omitempty"`
	Lon      float64 `json:"lon"`
	Lat      float64 `json:"lat"`
}

var baustellenArt = map[string]string{"roadworks": "baustelle", "closure": "sperrung", "warning": "warnung"}

func (a *Auskunft) baustellenKacheln(ctx context.Context) (map[uint64][]KachelBaustelle, error) {
	s := &a.baustellen
	s.mu.Lock()
	defer s.mu.Unlock()
	jetzt := a.jetzt()
	if s.kacheln != nil && jetzt.Sub(s.zeit) < baustellenAlter {
		return s.kacheln, nil
	}
	q, ok := a.q.(Baustellenquelle)
	if !ok {
		return nil, nil
	}
	rahmen, _ := rahmenAus("")
	liste, _, err := q.Baustellen(ctx, Baustellenfilter{Dienste: a.e.BaustellenDienste, T: jetzt, Rahmen: rahmen, Grenze: a.e.KarteMaxObjekte})
	if err != nil {
		if s.kacheln != nil {
			a.log.Warn("Baustellen nicht neu gelesen; die Karte zeigt die vorigen", "fehler", err)
			return s.kacheln, nil
		}
		return nil, err
	}
	k := map[uint64][]KachelBaustelle{}
	for _, b := range liste {
		if b.Kuenftig || b.Beginn != nil && b.Beginn.After(jetzt) {
			continue
		}
		sch := kachelVon(baustellenKachel, b.Lat, b.Lon)
		k[sch] = append(k[sch], KachelBaustelle{ID: b.Kennung, Titel: b.Titel, Art: baustellenArt[b.Dienst], Gesperrt: b.Gesperrt, Lon: rundeGrad(b.Lon), Lat: rundeGrad(b.Lat)})
	}
	s.kacheln, s.zeit = k, jetzt
	return k, nil
}

func (a *Auskunft) baustellenRouten(mux *frische.Mux) {
	mux.HandleFunc("GET /karte/baustellen/{z}/{x}/{y}", frische.Minute, func(w http.ResponseWriter, r *http.Request) {
		z, kx, ky, err := kachelAus(r, baustellenKachel)
		if err != nil {
			a.kartenFehler(w, err)
			return
		}
		k, err := a.baustellenKacheln(r.Context())
		if err != nil {
			a.kartenFehler(w, err)
			return
		}
		l := k[kachelSchl(z, kx, ky)]
		if l == nil {
			l = []KachelBaustelle{}
		}
		schreibeKompakt(w, r, http.StatusOK, map[string]any{"baustellen": l})
	})
}
