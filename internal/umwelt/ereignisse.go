package umwelt

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Ereignis ist eine Zeile für umwelt_ereignis.
type Ereignis struct {
	Quelle, Art, Kennung, Name string
	Beginn, Ende               time.Time
	Lat, Lon                   *float32
	Umkreis                    uint32
	Gebiet                     string
	Wert                       *float32
	Link                       string
	Daten                      map[string]string
}

// Zeile liefert die Werte in der Reihenfolge von datenbank.Spalten["umwelt_ereignis"] ohne abgerufen.
func (e Ereignis) Zeile(abgerufen time.Time) []any {
	return []any{e.Quelle, e.Art, e.Kennung, e.Name, e.Beginn.UTC(), e.Ende.UTC(), e.Lat, e.Lon, e.Umkreis, e.Gebiet, e.Wert, e.Link, e.Daten, abgerufen}
}

// Handtabellen nennt die Tabellen von Hand, die Ereignisse beschreiben, mit ihren Pflichtspalten.
var Handtabellen = map[string][]string{
	"streiks":  {"beginn", "ende", "gebiet", "betreiber", "verkehr", "name", "quelle", "vollstaendig"},
	"messen":   {"beginn", "ende", "name", "ort", "lat", "lon", "besucher", "besucher_jahr", "besucher_quelle", "quelle"},
	"konzerte": {"beginn", "ende", "name", "ort", "lat", "lon", "besucher", "quelle"},
	"semester": {"hochschule", "ort", "lat", "lon", "studierende", "art", "beginn", "ende", "quelle"},
}

// zeitpunkt liest „JJJJ-MM-TT“ (Beginn des Tages, beim Ende das Ende des Tages) oder „JJJJ-MM-TT HH:MM“ (Ortszeit).
func zeitpunkt(s string, ende bool, zone *time.Location) (time.Time, error) {
	if t, err := time.ParseInLocation("2006-01-02 15:04", s, zone); err == nil {
		return t, nil
	}
	t, err := time.ParseInLocation(time.DateOnly, s, zone)
	if err != nil {
		return t, fmt.Errorf("%q ist weder JJJJ-MM-TT noch JJJJ-MM-TT HH:MM", s)
	}
	if ende {
		t = t.AddDate(0, 0, 1)
	}
	return t, nil
}

// HandEreignisse macht aus einer Tabelle von Hand die Ereignisse (quelle = "hand_<tabelle>").
func HandEreignisse(t Tabelle, zone *time.Location) ([]Ereignis, error) {
	var aus []Ereignis
	for i, z := range t.Zeilen {
		fehler := func(err error) error { return fmt.Errorf("Tabelle %s, Zeile %d: %w", t.Name, i+2, err) }
		if !strings.HasPrefix(z["quelle"], "http") {
			return nil, fehler(fmt.Errorf("Spalte quelle braucht eine Adresse, die die Zeile belegt"))
		}
		beginn, err := zeitpunkt(z["beginn"], false, zone)
		if err != nil {
			return nil, fehler(err)
		}
		ende, err := zeitpunkt(z["ende"], true, zone)
		if err != nil {
			return nil, fehler(err)
		}
		if !ende.After(beginn) {
			return nil, fehler(fmt.Errorf("Ende liegt nicht nach dem Beginn"))
		}
		e := Ereignis{Quelle: "hand_" + t.Name, Beginn: beginn, Ende: ende, Link: z["quelle"], Daten: map[string]string{}}
		for _, s := range t.Spalten {
			switch s {
			case "beginn", "ende", "lat", "lon", "quelle", "name":
			default:
				if z[s] != "" {
					e.Daten[s] = z[s]
				}
			}
		}
		if z["lat"] != "" || z["lon"] != "" {
			lat, e1 := strconv.ParseFloat(z["lat"], 32)
			lon, e2 := strconv.ParseFloat(z["lon"], 32)
			if e1 != nil || e2 != nil {
				return nil, fehler(fmt.Errorf("lat und lon sind keine Zahlen"))
			}
			la, lo := float32(lat), float32(lon)
			e.Lat, e.Lon = &la, &lo
		}
		zahl := func(s string) *float32 {
			if v, err := strconv.ParseFloat(z[s], 32); err == nil {
				f := float32(v)
				return &f
			}
			return nil
		}
		kennung := z["beginn"] + "|" + z["name"]
		switch t.Name {
		case "streiks":
			e.Art, e.Name = "streik", z["name"]
			// je Gebiet eine Zeile: '00' bundesweit, Länder- oder Kreisschlüssel, mehrere mit Komma
			for _, g := range strings.Split(z["gebiet"], ",") {
				g = strings.TrimSpace(g)
				if g == "" || strings.Trim(g, "0123456789") != "" || (len(g) != 2 && len(g) != 5 && len(g) != 8) {
					return nil, fehler(fmt.Errorf("gebiet %q ist kein AGS-Präfix ('00', Land, Kreis oder Gemeinde)", g))
				}
				x := e
				x.Gebiet, x.Kennung = g, kennung+"|"+g
				aus = append(aus, x)
			}
			continue
		case "messen":
			e.Art, e.Name, e.Wert = "messe", z["name"], zahl("besucher")
		case "konzerte":
			e.Art, e.Name, e.Wert = "konzert", z["name"], zahl("besucher")
		case "semester":
			e.Art, e.Name, e.Wert = z["art"], z["hochschule"], zahl("studierende")
			kennung = z["hochschule"] + "|" + z["art"] + "|" + z["beginn"]
		}
		if e.Lat == nil {
			return nil, fehler(fmt.Errorf("lat und lon fehlen"))
		}
		e.Kennung = kennung
		aus = append(aus, e)
	}
	return aus, nil
}
