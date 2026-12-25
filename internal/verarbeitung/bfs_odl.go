package verarbeitung

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/oepnvnet/server/internal/rohspeicher"
)

// BfSODL liest die Ortsdosisleistung des Bundesamts für Strahlenschutz (GeoJSON): je Messstelle der Mittelwert der letzten
// gemessenen Stunde in Mikrosievert je Stunde. Messstellen ohne Wert (defekt, Testbetrieb) stehen nur in umwelt_ort.
type BfSODL struct{ umweltBasis }

func NeuBfSODL() *BfSODL { return &BfSODL{} }

func (p *BfSODL) Verarbeite(k Kontext, aus Ausgabe) error {
	d := k.Datensatz
	if d.Art != rohspeicher.ArtAntwort || len(d.Inhalt) == 0 {
		return nil
	}
	var fc struct {
		Features []struct {
			Eig struct {
				Kennung string     `json:"kenn"`
				PLZ     string     `json:"plz"`
				Name    string     `json:"name"`
				Status  string     `json:"site_status_text"`
				Hoehe   *float32   `json:"height_above_sea"`
				Von     *time.Time `json:"start_measure"`
				Bis     *time.Time `json:"end_measure"`
				Wert    *float32   `json:"value"`
				Einheit string     `json:"unit"`
			} `json:"properties"`
			Geo struct {
				Koord []float32 `json:"coordinates"`
			} `json:"geometry"`
		} `json:"features"`
	}
	if err := json.Unmarshal(d.Inhalt, &fc); err != nil {
		return fmt.Errorf("Ortsdosisleistung ist kein GeoJSON wie erwartet: %w", err)
	}
	abgerufen := sekunde(d.Zeit)
	zeiten := p.fenster(abgerufen, time.Hour)
	for _, f := range fc.Features {
		e := f.Eig
		if e.Kennung == "" || len(f.Geo.Koord) < 2 {
			continue
		}
		if err := aus.Fuege("umwelt_ort", k.Quelle, e.Kennung, e.Name, f.Geo.Koord[1], f.Geo.Koord[0], e.Hoehe, "",
			map[string]string{"plz": e.PLZ, "status": e.Status}, abgerufen); err != nil {
			return err
		}
		if e.Wert == nil || e.Von == nil || e.Bis == nil || !zeiten.passt(*e.Von) {
			continue
		}
		if e.Einheit != "µSv/h" || e.Bis.Sub(*e.Von) != time.Hour {
			return fmt.Errorf("Messstelle %s: Einheit %q über %s, erwartet µSv/h über eine Stunde", e.Kennung, e.Einheit, e.Bis.Sub(*e.Von))
		}
		if err := aus.Fuege("umwelt_punkt", k.Quelle, "gammadosis_usv_h", e.Kennung, e.Von.UTC(), uint32(3600), *e.Wert, abgerufen); err != nil {
			return err
		}
	}
	return zeiten.fehler("Ortsdosisleistung")
}
