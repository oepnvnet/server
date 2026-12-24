package vertrag

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"reflect"
	"testing"
	"time"
)

// Nimmt die Beispiele der Beschreibung neu auf, etwa nach einem neuen Feld:
//
//	OEPNV_AUFNEHMEN=https://oepnv.net go test ./internal/api/vertrag -run Aufnehmen
func TestAufnehmen(t *testing.T) {
	adresse := os.Getenv("OEPNV_AUFNEHMEN")
	if adresse == "" {
		t.Skip("OEPNV_AUFNEHMEN nicht gesetzt")
	}
	for _, e := range Endpunkte {
		var roh []byte
		for status := 202; status == 202; {
			a, err := http.Get(adresse + e.BeispielPfad())
			if err != nil {
				t.Fatal(err)
			}
			roh, _ = io.ReadAll(a.Body)
			a.Body.Close()
			if status = a.StatusCode; status == 202 {
				time.Sleep(2 * time.Second)
			} else if status != 200 {
				t.Fatalf("%s: %d %s", e.BeispielPfad(), status, roh)
			}
		}
		ziel := reflect.New(reflect.TypeOf(e.Antwort))
		if err := json.Unmarshal(roh, ziel.Interface()); err != nil {
			t.Fatal(err)
		}
		if e.Name != "daten" { // drei Einträge genügen, um eine Liste zu verstehen
			kuerze(ziel.Elem())
		}
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		enc.Encode(ziel.Interface())
		if err := os.WriteFile("beispiele/"+e.Name+".json", b.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// kuerze lässt von jeder Liste aus Strukturen höchstens drei Einträge.
func kuerze(v reflect.Value) {
	for i := range v.NumField() {
		if f := v.Field(i); f.Kind() == reflect.Slice && f.Type().Elem().Kind() == reflect.Struct && f.Len() > 3 {
			f.Set(f.Slice(0, 3))
		}
	}
}
