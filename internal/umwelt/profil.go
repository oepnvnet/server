package umwelt

import (
	"fmt"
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
