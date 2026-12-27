package umwelt

import (
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"time"
)

// Kreiszahl ist eine feste Kennzahl eines Kreises (Tabelle inkar).
type Kreiszahl struct {
	Merkmal, Kreis string
	Stand          time.Time
	Wert           float64
}

// Kreiszahlen liest die Tabelle inkar aus ordner (leer: die eingebaute).
func Kreiszahlen(ordner string) ([]Kreiszahl, error) {
	t, err := LeseTabelle(ordner, "inkar", "merkmal", "stand", "kreis", "wert")
	if err != nil {
		return nil, err
	}
	aus := make([]Kreiszahl, 0, len(t.Zeilen))
	for i, z := range t.Zeilen {
		stand, e1 := time.Parse(time.DateOnly, z["stand"])
		wert, e2 := strconv.ParseFloat(z["wert"], 64)
		if e1 != nil || e2 != nil || z["merkmal"] == "" || len(z["kreis"]) != 5 {
			return nil, fmt.Errorf("Tabelle inkar, Zeile %d: erwartet Merkmal, Stand JJJJ-MM-TT, Kreis mit fünf Stellen und Zahl, gelesen %v", i+2, z)
		}
		aus = append(aus, Kreiszahl{Merkmal: z["merkmal"], Kreis: z["kreis"], Stand: stand, Wert: wert})
	}
	return aus, nil
}

// Gemeindezahl ist eine feste Kennzahl einer Gemeinde (Tabelle osm).
type Gemeindezahl struct {
	Merkmal, AGS string
	Stand        time.Time
	Wert         float64
}

// Gemeindezahlen liest die Tabelle osm (Bahnübergänge und Ampeln) aus ordner (leer: die eingebaute). Ein eigener Ordner darf
// ohne sie auskommen.
func Gemeindezahlen(ordner string) ([]Gemeindezahl, error) {
	merkmale := []string{"bahnuebergaenge", "ampeln"}
	t, err := LeseTabelle(ordner, "osm", append([]string{"stand", "gemeinde"}, merkmale...)...)
	if ordner != "" && errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	aus := make([]Gemeindezahl, 0, len(merkmale)*len(t.Zeilen))
	for i, z := range t.Zeilen {
		for _, m := range merkmale {
			stand, e1 := time.Parse(time.DateOnly, z["stand"])
			wert, e2 := strconv.ParseUint(z[m], 10, 32)
			if e1 != nil || e2 != nil || len(z["gemeinde"]) != 8 {
				return nil, fmt.Errorf("Tabelle osm, Zeile %d: erwartet Stand JJJJ-MM-TT, Gemeinde mit acht Stellen und Anzahl, gelesen %v", i+2, z)
			}
			aus = append(aus, Gemeindezahl{Merkmal: m, AGS: z["gemeinde"], Stand: stand, Wert: float64(wert)})
		}
	}
	return aus, nil
}
