package verarbeitung

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/oepnvnet/server/internal/rohspeicher"
)

// UBALuft liest die Luftdaten des Umweltbundesamts (API v4), je Tag eine Datei: …/meta/json mit den Stationen und
// …/measures/json mit den Stundenmitteln eines Schadstoffs an allen Stationen.
//
// Die Zeiten der API sind Mitteleuropäische Zeit ohne Sommerzeit, der Schlüssel ist der Beginn der Stunde. Die API selbst
// nennt sie „MEZ bzw. MESZ“; das stimmt nicht: Am 29.03.2026 gibt es die Stunde 02:00, die in der Sommerzeit fehlt, und
// die Werte der Station Berlin-Wedding passen im Juli, Oktober und Dezember 2026 nur mit festen +01:00 auf die des
// Berliner Messnetzes, das seinen Abstand zu UTC mitschreibt.
type UBALuft struct{ umweltBasis }

func NeuUBALuft() *UBALuft { return &UBALuft{} }

// ubaGroessen benennt die Schadstoffe nach ihrer Nummer beim UBA; alle in Mikrogramm je Kubikmeter.
var ubaGroessen = map[int]string{1: "pm10_ug_m3", 3: "o3_ug_m3", 5: "no2_ug_m3", 9: "pm25_ug_m3"}

var mez = time.FixedZone("MEZ", 3600)

func (p *UBALuft) Verarbeite(k Kontext, aus Ausgabe) error {
	d := k.Datensatz
	if d.Art != rohspeicher.ArtAntwort || len(d.Inhalt) == 0 {
		return nil
	}
	switch {
	case strings.Contains(d.Strom, "/meta/json"):
		return p.stationen(k.Quelle, d.Inhalt, sekunde(d.Zeit), aus)
	case strings.Contains(d.Strom, "/measures/json"):
		return p.werte(k.Quelle, d.Inhalt, sekunde(d.Zeit), aus)
	}
	return fmt.Errorf("Strom %s ist keine bekannte Abfrage der Luftdaten", d.Strom)
}

func (p *UBALuft) werte(quelle string, inhalt []byte, abgerufen time.Time, aus Ausgabe) error {
	var v struct {
		Daten map[string]map[string][]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(inhalt, &v); err != nil {
		return fmt.Errorf("Messwerte des UBA sind kein JSON wie erwartet: %w", err)
	}
	zeiten := p.fenster(abgerufen, time.Hour)
	for _, station := range slices.Sorted(maps.Keys(v.Daten)) {
		for _, beginn := range slices.Sorted(maps.Keys(v.Daten[station])) {
			// Schadstoff, Art des Mittels, Wert, Ende, Luftqualitätsindex
			f := v.Daten[station][beginn]
			if len(f) < 3 {
				return fmt.Errorf("Messwert des UBA an Station %s um %s hat %d Felder, erwartet mindestens 3", station, beginn, len(f))
			}
			var stoff int
			var wert *float32
			if err := json.Unmarshal(f[0], &stoff); err != nil {
				return fmt.Errorf("Schadstoff %s des UBA ist keine Nummer", f[0])
			}
			if err := json.Unmarshal(f[2], &wert); err != nil {
				return fmt.Errorf("Messwert %s des UBA an Station %s ist keine Zahl", f[2], station)
			}
			t, err := time.ParseInLocation(time.DateTime, beginn, mez)
			if err != nil {
				return fmt.Errorf("Zeit %q des UBA hat nicht die Form JJJJ-MM-TT hh:mm:ss", beginn)
			}
			groesse := ubaGroessen[stoff]
			if wert == nil || groesse == "" || !zeiten.passt(t) {
				continue
			}
			if err := aus.Fuege("umwelt_punkt", quelle, groesse, station, t.UTC(), uint32(3600), *wert, abgerufen); err != nil {
				return err
			}
		}
	}
	return zeiten.fehler("Messwerte des UBA")
}

func (p *UBALuft) stationen(quelle string, inhalt []byte, abgerufen time.Time, aus Ausgabe) error {
	var v struct {
		// Nummer, Kennung, Name, Ort, Kürzel, aktiv von, bis, Länge, Breite, Netz, Umgebung, Art, Kürzel und Name des
		// Netzes, Umgebung lang und kurz, Art als Wort, Straße, Hausnummer, Postleitzahl
		Stationen map[string][]*string `json:"stations"`
	}
	if err := json.Unmarshal(inhalt, &v); err != nil {
		return fmt.Errorf("Stationsliste des UBA ist kein JSON wie erwartet: %w", err)
	}
	for _, id := range slices.Sorted(maps.Keys(v.Stationen)) {
		s := v.Stationen[id]
		if len(s) < 17 {
			return fmt.Errorf("Station %s des UBA hat %d Felder, erwartet mindestens 17", id, len(s))
		}
		text := func(i int) string {
			if s[i] == nil {
				return ""
			}
			return *s[i]
		}
		lon, e1 := strconv.ParseFloat(text(7), 32)
		lat, e2 := strconv.ParseFloat(text(8), 32)
		if e1 != nil || e2 != nil {
			continue
		}
		daten := map[string]string{"kennung": text(1), "ort": text(3), "umgebung": text(15), "art": text(16)}
		if err := aus.Fuege("umwelt_ort", quelle, id, text(2), float32(lat), float32(lon), (*float32)(nil), text(13), daten, abgerufen); err != nil {
			return err
		}
	}
	return nil
}
