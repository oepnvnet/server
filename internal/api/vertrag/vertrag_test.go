package vertrag

import (
	"bytes"
	"encoding/json"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Jede falsche Angabe nennt den Parameter und sagt, wie es richtig geht; Vorgaben gelten nur, wo nichts steht.
func TestLiesPrueftAngaben(t *testing.T) {
	for _, f := range []struct{ endpunkt, abfrage, parameter, hilfe string }{
		{"abfahrten", "hallt=K%C3%B6ln", "hallt", "Es gibt: halt, zeit"},
		{"abfahrten", "", "halt", "/api/v1/abfahrten?halt="},
		{"abfahrten", "halt=K%C3%B6ln&halt=Bonn", "halt", "einmal"},
		{"abfahrten", "halt=K%C3%B6ln&anzahl=0", "anzahl", "von 1 bis 200"},
		{"abfahrten", "halt=K%C3%B6ln&verkehrsmittel=ubahn", "verkehrsmittel", "stadtbahn"},
		{"abfahrten", "halt=K%C3%B6ln&zeit=morgen", "zeit", "2026-12-18T08:00"},
		{"puenktlichkeit", "von=14.12.2026", "von", "JJJJ-MM-TT"},
		{"abfahrten", "halt=" + strings.Repeat("a", 201), "halt", "Köln Hbf"},
	} {
		q, _ := url.ParseQuery(f.abfrage)
		_, fehler := Finde(f.endpunkt).Lies(q)
		if fehler == nil || fehler.Status() != 400 || fehler.Parameter != f.parameter || !strings.Contains(fehler.Hilfe, f.hilfe) {
			t.Errorf("%s?%s: %+v", f.endpunkt, f.abfrage, fehler)
		}
	}
	zone, _ := time.LoadLocation("Europe/Berlin")
	jetzt := time.Date(2026, 12, 16, 0, 30, 0, 0, zone)
	g, fehler := Finde("puenktlichkeit").Lies(url.Values{"ort": {" Köln "}, "je": {""}})
	if fehler != nil || g.Text("ort") != "Köln" || g.Tag("bis", jetzt) != "2026-12-15" || g.Zahl("puenktlich_bis_min") != 5 || g.Text("je") != "" {
		t.Errorf("Vorgaben: %+v %v", g, fehler)
	}
	// deutsche Zeit ohne Zone; ein + ohne %2B kommt als Leerzeichen an und gilt trotzdem
	for _, zeit := range []string{"2026-12-15T08:00", "2026-12-15T08:00:00+01:00", "2026-12-15T08:00:00 01:00", "2026-12-15T07:00:00Z"} {
		g, fehler := Finde("abfahrten").Lies(url.Values{"halt": {"Köln"}, "zeit": {zeit}})
		if fehler != nil || g.Zeit("zeit", jetzt).Format(time.RFC3339) != "2026-12-15T08:00:00+01:00" {
			t.Errorf("Zeit %q: %v %v", zeit, g.Zeit("zeit", jetzt), fehler)
		}
	}
}

// Die Adresse der nächsten Seite stellt dieselbe Frage: Lies nimmt sie an, nur der gewünschte Wert ändert sich.
func TestMitStelltDieselbeFrage(t *testing.T) {
	g, _ := Finde("abfahrten").Lies(url.Values{"halt": {"Köln Messe/Deutz & Co"}, "anzahl": {"20"}, "stunden": {"3"}})
	u, err := url.Parse(g.Mit("ab_eintrag", "20", "zeit", "2026-12-15T08:00:00+01:00"))
	if err != nil {
		t.Fatal(err)
	}
	w, fehler := Finde("abfahrten").Lies(u.Query())
	if fehler != nil || w.Text("halt") != "Köln Messe/Deutz & Co" || w.Zahl("stunden") != 3 || w.Zahl("ab_eintrag") != 20 || w.Text("zeit") != "2026-12-15T08:00:00+01:00" {
		t.Errorf("%s: %+v %v", u, w, fehler)
	}
}

// Beispiele stehen in jeder Beschreibung und müssen durch die eigene Prüfung kommen.
func TestBeispieleGelten(t *testing.T) {
	for _, e := range Endpunkte {
		u, _ := url.Parse(e.BeispielPfad())
		if _, f := e.Lies(u.Query()); f != nil {
			t.Errorf("%s: %v", e.BeispielPfad(), f)
		}
		for _, p := range e.Parameter {
			if f := p.pruefe(p.Beispiel); f != nil {
				t.Errorf("%s, Beispiel von %s: %v", e.Name, p.Name, f)
			}
			if p.Vorgabe != "" && p.pruefe(p.Vorgabe) != nil {
				t.Errorf("%s: Vorgabe %q von %s", e.Name, p.Vorgabe, p.Name)
			}
		}
		// die aufgenommene Antwort passt noch zum Typ: kein Feld fehlt, keines ist fremd
		ziel := reflect.New(reflect.TypeOf(e.Antwort)).Interface()
		d := json.NewDecoder(bytes.NewReader(e.BeispielAntwort()))
		d.DisallowUnknownFields()
		if err := d.Decode(ziel); err != nil {
			t.Errorf("beispiele/%s.json: %v", e.Name, err)
			continue
		}
		var ist, soll any
		roh, _ := json.Marshal(ziel)
		json.Unmarshal(roh, &soll)
		json.Unmarshal(e.BeispielAntwort(), &ist)
		if !reflect.DeepEqual(ist, soll) {
			t.Errorf("beispiele/%s.json fehlt ein Feld, das die Antwort heute hat; neu aufnehmen (docs/betrieb.md)", e.Name)
		}
		for _, s := range e.Stelle {
			if e.parameter(s) == nil {
				t.Errorf("%s: Stelle %q ist kein Parameter", e.Name, s)
			}
		}
	}
}

// Die OpenAPI-Datei verweist nur auf Schemata, die sie enthält.
func TestOpenAPIVerweise(t *testing.T) {
	roh, err := OpenAPI("https://oepnv.net", "1.2.3", "Grenzen.")
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		OpenAPI    string
		Paths      map[string]any
		Components struct{ Schemas map[string]any }
	}
	if err := json.Unmarshal(roh, &d); err != nil || d.OpenAPI != "3.1.0" || len(d.Paths) != len(Endpunkte) {
		t.Fatalf("%v %s %d", err, d.OpenAPI, len(d.Paths))
	}
	for _, teil := range strings.Split(string(roh), `"$ref": "#/components/schemas/`)[1:] {
		if name, _, _ := strings.Cut(teil, `"`); d.Components.Schemas[name] == nil {
			t.Errorf("Schema %q fehlt", name)
		}
	}
}
