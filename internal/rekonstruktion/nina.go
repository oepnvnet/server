package rekonstruktion

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/oepnvnet/server/internal/absturz"
)

// Nina holt die aktuellen Warnungen der Warn-App NINA (bund.dev) samt Fläche je Warnung.
// Listen werden höchstens alle Abstand neu geholt, Flächen je Kennung und Version nur einmal.
type Nina struct {
	URL         string
	Quellen     []string
	Abstand     time.Duration
	Max         int
	Nutzeragent string
	Client      *http.Client

	mu       sync.Mutex
	geholt   time.Time
	stand    *NinaStand
	flaechen map[string]ninaFlaeche // Kennung → Fläche
}

type ninaFlaeche struct {
	version  int
	geometry []json.RawMessage
	text     *NinaText // erst nach der ersten Frage danach (Text)
}

// NinaStand ist das Ergebnis einer Runde: Warnflächen als GeoJSON und Hinweise zu Quellen, die
// nicht antworteten.
type NinaStand struct {
	Geholt    time.Time      `json:"geholt"`
	Warnungen map[string]any `json:"warnungen"`
	Anzahl    int            `json:"anzahl"`
	Gesamt    int            `json:"gesamt"`
	Hinweise  []string       `json:"hinweise,omitempty"`
}

type ninaEintrag struct {
	ID          string            `json:"id"`
	Version     int               `json:"version"`
	StartDate   string            `json:"startDate"`
	ExpiresDate string            `json:"expiresDate"`
	Severity    string            `json:"severity"`
	Urgency     string            `json:"urgency"`
	Type        string            `json:"type"`
	Titel       map[string]string `json:"i18nTitle"`
}

func NeueNina(url string, quellen []string, abstand time.Duration, max int, nutzeragent string, zeitlimit time.Duration) *Nina {
	return &Nina{URL: strings.TrimRight(url, "/"), Quellen: quellen, Abstand: abstand, Max: max, Nutzeragent: nutzeragent,
		Client: &http.Client{Timeout: zeitlimit}, flaechen: map[string]ninaFlaeche{}}
}

func (n *Nina) hole(ctx context.Context, url string, ziel any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	if n.Nutzeragent != "" {
		req.Header.Set("User-Agent", n.Nutzeragent)
	}
	resp, err := n.Client.Do(req)
	if err != nil {
		return fmt.Errorf("NINA ist nicht erreichbar (%s): %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		io.Copy(io.Discard, resp.Body)
		return fmt.Errorf("NINA antwortet auf %s mit Status %d", url, resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(ziel); err != nil {
		return fmt.Errorf("NINA-Antwort von %s ist kein lesbares JSON: %w", url, err)
	}
	return nil
}

// Stand liefert die Warnungen; innerhalb von Abstand aus dem Zwischenspeicher.
func (n *Nina) Stand(ctx context.Context, jetzt time.Time) (*NinaStand, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.stand != nil && jetzt.Sub(n.geholt) < n.Abstand {
		return n.stand, nil
	}
	type warnung struct {
		quelle string
		e      ninaEintrag
	}
	var liste []warnung
	var hinweise []string
	ok := 0
	for _, q := range n.Quellen {
		var es []ninaEintrag
		if err := n.hole(ctx, n.URL+"/"+q+"/mapData.json", &es); err != nil {
			hinweise = append(hinweise, err.Error())
			continue
		}
		ok++
		for _, e := range es {
			if e.ID != "" {
				liste = append(liste, warnung{q, e})
			}
		}
	}
	if ok == 0 && len(n.Quellen) > 0 {
		if n.stand != nil { // alter Stand bleibt besser als keiner
			return n.stand, nil
		}
		return nil, fmt.Errorf("Keine NINA-Quelle antwortete: %s", strings.Join(hinweise, "; "))
	}
	gesamt := len(liste)
	if len(liste) > n.Max {
		liste = liste[:n.Max]
		hinweise = append(hinweise, fmt.Sprintf("NINA meldet %d Warnungen, die Karte zeigt die ersten %d (Einstellung auskunft.nina_max).", gesamt, n.Max))
	}

	// Flächen parallel holen, je Kennung und Version nur einmal
	var wg sync.WaitGroup
	var fmu sync.Mutex
	sem := make(chan struct{}, 4)
	neu := map[string]ninaFlaeche{}
	fehlend := 0
	for _, w := range liste {
		if f, ok := n.flaechen[w.e.ID]; ok && f.version == w.e.Version {
			// neu teilen sich Schleife und Goroutinen, daher auch hier unter fmu
			fmu.Lock()
			neu[w.e.ID] = f
			fmu.Unlock()
			continue
		}
		wg.Add(1)
		go func(e ninaEintrag) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			f := ninaFlaeche{version: e.Version}
			err := absturz.Sicher(slog.Default(), "Laden einer Warnung von NINA", func() error { // sonst fehlt nur diese, wie wenn NINA nicht antwortet
				var fc struct {
					Features []struct {
						Geometry json.RawMessage `json:"geometry"`
					} `json:"features"`
				}
				if err := n.hole(ctx, n.URL+"/warnings/"+e.ID+".geojson", &fc); err != nil {
					return err
				}
				for _, ft := range fc.Features {
					if len(ft.Geometry) > 0 && string(ft.Geometry) != "null" {
						f.geometry = append(f.geometry, ft.Geometry)
					}
				}
				return nil
			})
			fmu.Lock()
			defer fmu.Unlock()
			if err != nil {
				fehlend++
				return
			}
			neu[e.ID] = f
		}(w.e)
	}
	wg.Wait()
	n.flaechen = neu
	if fehlend > 0 {
		hinweise = append(hinweise, fmt.Sprintf("Für %d Warnungen lieferte NINA keine Fläche; sie fehlen auf der Karte.", fehlend))
	}

	var features []any
	for _, w := range liste {
		titel := w.e.Titel["de"]
		if titel == "" {
			titel = w.e.Titel["en"]
		}
		for _, g := range neu[w.e.ID].geometry {
			features = append(features, map[string]any{"type": "Feature", "geometry": g, "properties": map[string]any{
				"id": w.e.ID, "quelle": w.quelle, "titel": titel, "schwere": w.e.Severity, "dringlichkeit": w.e.Urgency,
				"art": w.e.Type, "beginn": w.e.StartDate, "ende": w.e.ExpiresDate,
			}})
		}
	}
	if features == nil {
		features = []any{}
	}
	n.geholt = jetzt
	n.stand = &NinaStand{Geholt: jetzt, Warnungen: map[string]any{"type": "FeatureCollection", "features": features},
		Anzahl: len(liste), Gesamt: gesamt, Hinweise: hinweise}
	return n.stand, nil
}
