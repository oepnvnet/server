package verarbeitung

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/oepnvnet/server/internal/rohspeicher"
	"github.com/oepnvnet/server/internal/umwelt"
)

// Pollen liest den Pollenflug-Gefahrenindex des DWD: je Gebiet (ort = Nummer des Gebiets) und Pollenart die Stufe 0 bis 3
// für heute, morgen und übermorgen. Stufen wie „1-2“ stehen als Mitte (1,5) da, fehlende (-1) bleiben weg.
//
// Wie beim UV-Index überschreibt der neuere Abruf die Werte desselben Tages; fällt ein Tag aus, bleibt für ihn die
// Vorhersage der Tage davor.
type Pollen struct{ umweltBasis }

func NeuPollen() *Pollen { return &Pollen{} }

func (p *Pollen) Verarbeite(k Kontext, aus Ausgabe) error {
	d := k.Datensatz
	if d.Art != rohspeicher.ArtAntwort || len(d.Inhalt) == 0 {
		return nil
	}
	var v struct {
		Stand  string `json:"last_update"`
		Inhalt []struct {
			Gebiet int                          `json:"region_id"`
			Teil   int                          `json:"partregion_id"`
			Pollen map[string]map[string]string `json:"Pollen"`
		} `json:"content"`
	}
	if err := json.Unmarshal(d.Inhalt, &v); err != nil {
		return fmt.Errorf("Pollenflug-Gefahrenindex ist kein JSON wie erwartet: %w", err)
	}
	abgerufen := sekunde(d.Zeit)
	heute, err := ausgabetag(v.Stand, abgerufen)
	if err != nil {
		return fmt.Errorf("Pollenflug-Gefahrenindex: %w", err)
	}
	gebiete, err := umwelt.Pollengebiete()
	if err != nil {
		return err
	}
	zeiten := p.fenster(abgerufen, vorhersageVoraus)
	for _, g := range gebiete {
		if err := aus.Fuege("umwelt_ort", k.Quelle, g.Kennung, g.Name, float32(g.Lat), float32(g.Lon), (*float32)(nil), "", map[string]string{}, abgerufen); err != nil {
			return err
		}
	}
	for _, x := range v.Inhalt {
		// Gebiete ohne Teile (Mecklenburg-Vorpommern, Brandenburg und Berlin) tragen partregion_id -1
		ort := x.Teil
		if ort <= 0 {
			ort = x.Gebiet
		}
		for art, tage := range x.Pollen {
			for i, spalte := range vorhersageTage {
				wert, ok, err := pollenStufe(tage[spalte])
				if err != nil {
					return fmt.Errorf("Pollenflug-Gefahrenindex, Gebiet %d, %s: %w", ort, art, err)
				}
				tag := heute.AddDate(0, 0, i)
				if !ok || !zeiten.passt(tag) {
					continue
				}
				if err := aus.Fuege("umwelt_punkt", k.Quelle, "pollen_"+kennzeichen(art), strconv.Itoa(ort), tag, uint32(86400), wert, abgerufen); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// vorhersageTage sind die Schlüssel des DWD für heute, morgen und übermorgen.
var vorhersageTage = [3]string{"today", "tomorrow", "dayafter_to"}

// vorhersageVoraus: Eine Ausgabe gilt für ihren Tag und die zwei danach; am Abend des Abrufs kann der Tag in Deutschland schon
// der nächste sein.
const vorhersageVoraus = 3 * 24 * time.Hour

// ausgabetag liest den Kalendertag am Anfang einer Zeitangabe des DWD („2026-12-24 11:00 Uhr“, „2026-12-24“). Er muss zum Abruf
// passen: höchstens einen Tag danach, höchstens einen Monat davor (solange liegt bei einer Störung die alte Datei da).
func ausgabetag(s string, abgerufen time.Time) (time.Time, error) {
	if len(s) < len(time.DateOnly) {
		return time.Time{}, fmt.Errorf("Zeitangabe %q beginnt nicht mit JJJJ-MM-TT", s)
	}
	t, err := time.Parse(time.DateOnly, s[:len(time.DateOnly)])
	if err != nil {
		return time.Time{}, fmt.Errorf("Zeitangabe %q beginnt nicht mit JJJJ-MM-TT", s)
	}
	if t.After(abgerufen.AddDate(0, 0, 1)) || t.Before(abgerufen.AddDate(0, 0, -31)) {
		return time.Time{}, fmt.Errorf("Ausgabe vom %s passt nicht zum Abruf am %s", t.Format(time.DateOnly), abgerufen.Format(time.DateOnly))
	}
	return t, nil
}

// pollenStufe macht aus „0“, „0-1“ … „3“ eine Zahl; ok ist false ohne Angabe.
func pollenStufe(s string) (wert float32, ok bool, err error) {
	if s == "" || s == "-1" {
		return 0, false, nil
	}
	von, bis, spanne := strings.Cut(s, "-")
	if !spanne {
		bis = von
	}
	a, e1 := strconv.Atoi(von)
	b, e2 := strconv.Atoi(bis)
	if e1 != nil || e2 != nil || a < 0 || b < a || b > 3 {
		return 0, false, fmt.Errorf("Stufe %q ist unbekannt", s)
	}
	return float32(a+b) / 2, true, nil
}

// UVIndex liest den UV-Gefahrenindex des DWD: je Stadt der erwartete Höchstwert für heute, morgen und übermorgen.
type UVIndex struct{ umweltBasis }

func NeuUVIndex() *UVIndex { return &UVIndex{} }

// uvStationen: Nummer, Lage und Höhe der Stationen, für die der DWD den UV-Index nennt. Die Vorhersage selbst enthält nur
// den Namen; die Orte stammen aus dem Geodienst des DWD (Ebene dwd:Uv_Stationen, abgerufen am 25.12.2026).
var uvStationen = map[string]struct {
	nummer          string
	lat, lon, hoehe float32
}{
	"Arkona":             {"183", 54.6817, 13.4367, 42},
	"Berlin":             {"430", 52.5656, 13.3108, 36},
	"Bonn":               {"601", 50.7, 7.0333, 158},
	"Bremen":             {"691", 53.0464, 8.7994, 5},
	"Cottbus":            {"880", 51.7686, 14.3169, 69},
	"Dresden":            {"1048", 51.1292, 13.7561, 227},
	"Düsseldorf":         {"1078", 51.2972, 6.77, 37},
	"Frankfurt/Main":     {"1420", 50.0464, 8.5986, 112},
	"Freiburg":           {"1443", 48.0017, 7.8461, 269},
	"Großer Arber":       {"1832", 49.1139, 13.1353, 1436},
	"Hahn":               {"5871", 49.9475, 7.2647, 497},
	"Hamburg":            {"1975", 53.635, 9.99, 11},
	"Hannover":           {"2014", 52.4658, 9.6797, 59},
	"Kahler Asten":       {"2483", 51.1814, 8.4897, 839},
	"Kassel":             {"2532", 51.2978, 9.4436, 231},
	"Kiel":               {"2564", 54.3778, 10.1447, 27},
	"Konstanz":           {"2712", 47.6781, 9.1911, 443},
	"Leipzig":            {"2932", 51.4358, 12.2408, 141},
	"List auf Sylt":      {"3032", 55.0125, 8.4125, 26},
	"Magdeburg":          {"3126", 52.1033, 11.5844, 76},
	"Marienleuchte":      {"3170", 54.5, 11.2333, 5},
	"München":            {"3379", 48.1642, 11.5442, 515},
	"Neubrandenburg":     {"3478", 53.5483, 13.1931, 81},
	"Norderney":          {"3631", 53.7139, 7.1525, 11},
	"Nürnberg":           {"3668", 49.5044, 11.0569, 314},
	"Osnabrück":          {"3815", 52.2572, 8.0544, 95},
	"Regensburg":         {"4104", 49.0428, 12.1044, 366},
	"Rostock":            {"4271", 54.1817, 12.0822, 4},
	"Sankt Peter-Ording": {"4393", 54.3297, 8.6028, 5},
	"Seehausen":          {"4642", 52.8928, 11.7306, 21},
	"Stuttgart":          {"4928", 48.8294, 9.2011, 311},
	"Ulm":                {"5155", 48.3847, 9.9539, 571},
	"Waren":              {"5349", 53.5228, 12.6669, 70},
	"Weimar":             {"5419", 50.9756, 11.3094, 264},
	"Weinbiet":           {"5426", 49.3769, 8.1225, 553},
	"Wernigerode":        {"5490", 51.8478, 10.7697, 234},
	"Würzburg":           {"5705", 49.7717, 9.9586, 268},
	"Zugspitze":          {"5792", 47.4222, 10.9867, 2960},
}

func (p *UVIndex) Verarbeite(k Kontext, aus Ausgabe) error {
	d := k.Datensatz
	if d.Art != rohspeicher.ArtAntwort || len(d.Inhalt) == 0 {
		return nil
	}
	var v struct {
		Tag    string `json:"forecast_day"`
		Inhalt []struct {
			Stadt string              `json:"city"`
			Werte map[string]*float32 `json:"forecast"`
		} `json:"content"`
	}
	if err := json.Unmarshal(d.Inhalt, &v); err != nil {
		return fmt.Errorf("UV-Gefahrenindex ist kein JSON wie erwartet: %w", err)
	}
	abgerufen := sekunde(d.Zeit)
	heute, err := ausgabetag(v.Tag, abgerufen)
	if err != nil {
		return fmt.Errorf("UV-Gefahrenindex: %w", err)
	}
	zeiten := p.fenster(abgerufen, vorhersageVoraus)
	for _, x := range v.Inhalt {
		ort := x.Stadt
		if s, ok := uvStationen[x.Stadt]; ok {
			ort = s.nummer
			hoehe := s.hoehe
			if err := aus.Fuege("umwelt_ort", k.Quelle, ort, x.Stadt, s.lat, s.lon, &hoehe, "", map[string]string{}, abgerufen); err != nil {
				return err
			}
		}
		for i, spalte := range vorhersageTage {
			wert, tag := x.Werte[spalte], heute.AddDate(0, 0, i)
			if wert == nil || *wert < 0 || !zeiten.passt(tag) {
				continue
			}
			if err := aus.Fuege("umwelt_punkt", k.Quelle, "uv_index", ort, tag, uint32(86400), *wert, abgerufen); err != nil {
				return err
			}
		}
	}
	return nil
}
