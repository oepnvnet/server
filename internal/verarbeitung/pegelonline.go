package verarbeitung

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/oepnvnet/server/internal/rohspeicher"
)

// Pegelonline liest die Übersicht der Pegel (Orte) und die Messwerte je Pegel und Zeitreihe (Punktreihe im
// 15-Minuten-Raster). Strom der Messwerte: …/stations/<uuid>/<Kürzel>/measurements.json. 226 der 739 Wasserstände
// kommen minütlich (17.12.2026); geschrieben werden nur Werte auf dem gemeinsamen 15-Minuten-Raster, der Rohspeicher
// behält alle.
type Pegelonline struct{ umweltBasis }

func NeuPegelonline() *Pegelonline { return &Pegelonline{} }

// pegelGroessen benennt die Zeitreihen in umwelt_punkt; andere Kürzel heißen pegel_<kürzel>.
var pegelGroessen = map[string]string{"W": "wasserstand_cm", "Q": "abfluss_m3s", "WT": "wassertemperatur_c"}

func (p *Pegelonline) Verarbeite(k Kontext, aus Ausgabe) error {
	d := k.Datensatz
	if d.Art != rohspeicher.ArtAntwort || len(d.Inhalt) == 0 {
		return nil
	}
	abgerufen := sekunde(d.Zeit)
	teile := strings.Split(strings.SplitN(d.Strom, "?", 2)[0], "/")
	if n := len(teile); n >= 4 && teile[n-1] == "measurements.json" && teile[n-4] == "stations" {
		uuid, kurz := teile[n-3], teile[n-2]
		groesse := pegelGroessen[kurz]
		if groesse == "" {
			groesse = "pegel_" + kennzeichen(kurz)
		}
		var werte []struct {
			Zeit string   `json:"timestamp"`
			Wert *float64 `json:"value"`
		}
		if err := json.Unmarshal(d.Inhalt, &werte); err != nil {
			return fmt.Errorf("Messwerte von Pegelonline sind kein JSON wie erwartet: %w", err)
		}
		zeiten := p.fenster(abgerufen, time.Hour)
		for _, w := range werte {
			t, err := time.Parse(time.RFC3339, w.Zeit)
			if err != nil {
				return fmt.Errorf("Zeitpunkt %q von Pegelonline ist kein RFC 3339: %w", w.Zeit, err)
			}
			if w.Wert == nil || t.Unix()%900 != 0 || !zeiten.passt(t) {
				continue
			}
			if err := aus.Fuege("umwelt_punkt", k.Quelle, groesse, uuid, t.UTC(), uint32(900), float32(*w.Wert), abgerufen); err != nil {
				return err
			}
		}
		return zeiten.fehler("Messwerte von Pegelonline")
	}
	var stationen []struct {
		UUID      string   `json:"uuid"`
		Nummer    string   `json:"number"`
		Kurz      string   `json:"shortname"`
		Lang      string   `json:"longname"`
		Km        *float64 `json:"km"`
		Agentur   string   `json:"agency"`
		Lat       *float64 `json:"latitude"`
		Lon       *float64 `json:"longitude"`
		Gewaesser struct {
			Lang string `json:"longname"`
		} `json:"water"`
		Reihen []struct {
			Kurz string `json:"shortname"`
		} `json:"timeseries"`
	}
	if err := json.Unmarshal(d.Inhalt, &stationen); err != nil {
		return fmt.Errorf("Übersicht der Pegel ist kein JSON wie erwartet: %w", err)
	}
	for _, s := range stationen {
		if s.UUID == "" || s.Lat == nil || s.Lon == nil {
			continue
		}
		var reihen []string
		for _, r := range s.Reihen {
			reihen = append(reihen, r.Kurz)
		}
		daten := map[string]string{"nummer": s.Nummer, "gewaesser": s.Gewaesser.Lang, "agentur": s.Agentur, "zeitreihen": strings.Join(reihen, ",")}
		if s.Km != nil {
			daten["km"] = fmt.Sprintf("%g", *s.Km)
		}
		if err := aus.Fuege("umwelt_ort", k.Quelle, s.UUID, s.Lang, float32(*s.Lat), float32(*s.Lon), (*float32)(nil), "", daten, abgerufen); err != nil {
			return err
		}
	}
	return nil
}
