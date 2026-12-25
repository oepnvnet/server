package verarbeitung

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/oepnvnet/server/internal/quellen"
	"github.com/oepnvnet/server/internal/rohspeicher"
)

// SMARD liest eine Wochendatei der Strommarktdaten: je Stunde ein Wert in MWh für Deutschland (umwelt_gebiet, ebene
// land, gebiet '00'). Stunden ohne Wert (null, etwa die Zukunft der laufenden Woche) bleiben weg.
type SMARD struct{ umweltBasis }

func NeuSMARD() *SMARD { return &SMARD{} }

// smardGroessen benennt die Filter.
var smardGroessen = map[string]string{"410": "netzlast_mwh", "4067": "wind_land_mwh", "1225": "wind_see_mwh", "4068": "photovoltaik_mwh"}

func (p *SMARD) Verarbeite(k Kontext, aus Ausgabe) error {
	d := k.Datensatz
	if d.Art != rohspeicher.ArtAntwort || len(d.Inhalt) == 0 {
		return nil
	}
	f, ok := quellen.SMARDFilter(d.Strom)
	if !ok {
		return fmt.Errorf("Strom %s ist keine Wochendatei von SMARD", d.Strom)
	}
	g := smardGroessen[f]
	if g == "" {
		g = "smard_" + f
	}
	var v struct {
		Reihe [][]*float64 `json:"series"`
	}
	if err := json.Unmarshal(d.Inhalt, &v); err != nil {
		return fmt.Errorf("Wochendatei von SMARD ist kein JSON wie erwartet: %w", err)
	}
	abgerufen := sekunde(d.Zeit)
	zeiten := p.fenster(abgerufen, time.Hour)
	for _, x := range v.Reihe {
		if len(x) < 2 || x[0] == nil || x[1] == nil {
			continue
		}
		t := time.UnixMilli(int64(*x[0])).UTC()
		if !zeiten.passt(t) {
			continue
		}
		if err := aus.Fuege("umwelt_gebiet", k.Quelle, g, "land", "00", t, uint32(3600), float32(*x[1]), abgerufen); err != nil {
			return err
		}
	}
	return zeiten.fehler("SMARD")
}
