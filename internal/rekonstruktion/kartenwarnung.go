package rekonstruktion

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/oepnvnet/server/internal/frische"
)

// Eine Warnung mit ihrem Text (GET /karte/warnung?id=), erst beim Antippen: Die Liste von NINA nennt nur Titel und Fläche.

var errWarnungUnbekannt = errors.New("Warnung unbekannt")

// NinaText ist der Text einer Warnung.
type NinaText struct {
	ID           string `json:"id"`
	Absender     string `json:"absender,omitempty"`
	Beschreibung string `json:"beschreibung,omitempty"`
	Rat          string `json:"rat,omitempty"` // was zu tun ist
	Gebiet       string `json:"gebiet,omitempty"`
}

var (
	htmlZeile = regexp.MustCompile(`(?i)<\s*(br|/p|/li)\s*/?\s*>`)
	htmlRest  = regexp.MustCompile(`<[^>]*>`)
)

// klartext macht aus dem HTML mancher Warnungen einfachen Text mit Zeilenumbrüchen.
func klartext(s string) string {
	s = htmlRest.ReplaceAllString(htmlZeile.ReplaceAllString(s, "\n"), "")
	s = strings.NewReplacer("&nbsp;", " ", "&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", `"`, "\r", "").Replace(s)
	return strings.TrimSpace(s)
}

// Text liefert den Text der Warnung id. Nur Warnungen des laufenden Stands: So holt niemand über uns beliebige Adressen, und
// jeder Text kommt je Version einmal von NINA.
func (n *Nina) Text(ctx context.Context, id string) (*NinaText, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	f, ok := n.flaechen[id]
	if !ok {
		return nil, errWarnungUnbekannt
	}
	if f.text != nil {
		return f.text, nil
	}
	var roh struct {
		Info []struct {
			Sprache      string `json:"language"`
			Absender     string `json:"senderName"`
			Beschreibung string `json:"description"`
			Rat          string `json:"instruction"`
			Gebiete      []struct {
				Name string `json:"areaDesc"`
			} `json:"area"`
		} `json:"info"`
	}
	if err := n.hole(ctx, n.URL+"/warnings/"+id+".json", &roh); err != nil {
		return nil, err
	}
	t := &NinaText{ID: id}
	for i, x := range roh.Info {
		if i > 0 && !strings.HasPrefix(strings.ToLower(x.Sprache), "de") {
			continue
		}
		t.Absender, t.Beschreibung, t.Rat, t.Gebiet = klartext(x.Absender), klartext(x.Beschreibung), klartext(x.Rat), ""
		if len(x.Gebiete) > 0 {
			t.Gebiet = klartext(x.Gebiete[0].Name)
		}
		if strings.HasPrefix(strings.ToLower(x.Sprache), "de") {
			break
		}
	}
	f.text = t
	n.flaechen[id] = f
	return t, nil
}

func (a *Auskunft) warnungRouten(mux *frische.Mux) {
	mux.HandleFunc("GET /karte/warnung", frische.Minute, func(w http.ResponseWriter, r *http.Request) {
		t, err := a.nina.Text(r.Context(), r.URL.Query().Get("id"))
		switch {
		case err == errWarnungUnbekannt:
			schreibeJSON(w, http.StatusNotFound, fehlerAntwort{"Diese Warnung gilt nicht mehr.", "nicht_gefunden"})
		case err != nil:
			a.log.Warn("Text einer Warnung nicht geholt", "fehler", err)
			schreibeJSON(w, http.StatusBadGateway, fehlerAntwort{"Der Text der Warnung lädt gerade nicht. Versuch es gleich noch einmal.", "nina"})
		default:
			schreibeKompakt(w, r, http.StatusOK, t)
		}
	})
}
