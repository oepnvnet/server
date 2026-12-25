package verarbeitung

import (
	"bytes"
	"compress/bzip2"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/oepnvnet/server/internal/rohspeicher"
)

// WarnWetter liest die Meldungen der WarnWetter-App des DWD (GeoJSON, bzip2): je Meldung ein Ereignis mit Ort und
// Zeitpunkt, Art = Kategorie (glaette, nebel, regen, schneedecke, wind …), Name = Ausprägung. Gelöschte Meldungen
// bleiben weg.
type WarnWetter struct{ umweltBasis }

func NeuWarnWetter() *WarnWetter { return &WarnWetter{} }

func (p *WarnWetter) Verarbeite(k Kontext, aus Ausgabe) error {
	d := k.Datensatz
	if d.Art != rohspeicher.ArtAntwort || len(d.Inhalt) == 0 {
		return nil
	}
	roh := d.Inhalt
	if bytes.HasPrefix(roh, []byte("BZh")) {
		b, err := io.ReadAll(entpackt(bzip2.NewReader(bytes.NewReader(roh)), 64<<20))
		if err != nil {
			return fmt.Errorf("WarnWetter-Datei lässt sich nicht entpacken: %w", err)
		}
		roh = b
	}
	// der DWD liefert für manche Tage eine leere Datei (1.11.2026: 14 Byte bzip2 ohne Inhalt): keine Meldungen
	if len(bytes.TrimSpace(roh)) == 0 {
		return nil
	}
	var fc struct {
		Features []struct {
			Eig struct {
				ID          int64    `json:"meldungId"`
				Ort         string   `json:"place"`
				Zeit        int64    `json:"timestamp"`
				Kategorie   string   `json:"category"`
				Auspraegung string   `json:"auspraegung"`
				Zusatz      []string `json:"zusatzAttribute"`
				Geloescht   bool     `json:"deleted"`
				Quelle      string   `json:"positionSource"`
			} `json:"properties"`
			Geo struct {
				Typ   string    `json:"type"`
				Koord []float64 `json:"coordinates"`
			} `json:"geometry"`
		} `json:"features"`
	}
	if err := json.Unmarshal(roh, &fc); err != nil {
		return fmt.Errorf("WarnWetter-Meldungen sind kein GeoJSON wie erwartet: %w", err)
	}
	abgerufen := sekunde(d.Zeit)
	zeiten := p.fenster(abgerufen, time.Hour)
	for _, f := range fc.Features {
		e := f.Eig
		if e.Geloescht || e.ID == 0 || f.Geo.Typ != "Point" || len(f.Geo.Koord) < 2 {
			continue
		}
		zeit := time.UnixMilli(e.Zeit).UTC().Truncate(time.Second)
		if !zeiten.passt(zeit) {
			continue
		}
		lat, lon := float32(f.Geo.Koord[1]), float32(f.Geo.Koord[0])
		daten := map[string]string{"ort": e.Ort, "position": e.Quelle}
		if len(e.Zusatz) > 0 {
			daten["zusatz"] = strings.Join(e.Zusatz, ",")
		}
		if err := aus.Fuege("umwelt_ereignis", k.Quelle, kennzeichen(e.Kategorie), strconv.FormatInt(e.ID, 10), e.Auspraegung, zeit, zeit,
			&lat, &lon, uint32(0), "", (*float32)(nil), "", daten, abgerufen); err != nil {
			return err
		}
	}
	return nil
}
