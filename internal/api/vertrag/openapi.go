package vertrag

import (
	"embed"
	"encoding/json"
	"reflect"
	"strings"
	"time"
)

type objekt = map[string]any

// beispiele sind echte Antworten auf die Beispiele der Endpunkte, aufgenommen am 24.12.2026 (neu aufnehmen:
// docs/betrieb.md „Öffentliche API“); lange Listen sind gekürzt. TestBeispieleGelten prüft sie gegen die Typen.
//
//go:embed beispiele/*.json
var beispiele embed.FS

// BeispielAntwort ist die Antwort auf BeispielPfad.
func (e *Endpunkt) BeispielAntwort() json.RawMessage {
	b, err := beispiele.ReadFile("beispiele/" + e.Name + ".json")
	if err != nil {
		panic("vertrag: " + err.Error())
	}
	return b
}

// OpenAPI beschreibt die API als OpenAPI 3.1, erzeugt aus Endpunkte und den Typen der Antworten. adresse ist die der
// Instanz (https://oepnv.net), grenzen ein Satz zu den Grenzen je Besucher.
func OpenAPI(adresse, version, grenzen string) ([]byte, error) {
	schemata := objekt{}
	pfade := objekt{}
	antwort := func(text string, v any) objekt {
		return objekt{"description": text, "content": objekt{"application/json": objekt{"schema": schemaVon(reflect.TypeOf(v), schemata)}}}
	}
	warten := objekt{"Retry-After": objekt{"description": "So viele Sekunden warten", "schema": objekt{"type": "integer"}}}
	for i, e := range Endpunkte {
		par := []any{}
		for _, p := range e.Parameter {
			par = append(par, objekt{"name": p.Name, "in": "query", "required": p.Pflicht, "description": p.Text, "schema": p.Schema(), "example": p.beispiel()})
		}
		zuViele := antwort("Zu viele Fragen: Retry-After Sekunden warten", Fehler{})
		zuViele["headers"] = warten
		gut := antwort("Die Antwort", e.Antwort)
		gut["content"].(objekt)["application/json"].(objekt)["example"] = e.BeispielAntwort()
		a := objekt{"200": gut, "400": antwort("Eine Angabe passt nicht; hilfe sagt, wie es geht", Fehler{}),
			"404": antwort("Das gibt es nicht", Fehler{}), "429": zuViele, "503": antwort("Gerade nicht möglich", Fehler{})}
		if e.Rechnet {
			rechnet := antwort("Wir rechnen noch: dieselbe Adresse nach Retry-After Sekunden noch einmal abrufen", e.Antwort)
			rechnet["headers"] = warten
			a["202"] = rechnet
		}
		pfade[e.Pfad()] = objekt{"get": objekt{"operationId": e.Name, "summary": e.Frage, "description": e.Text, "parameters": par, "responses": a,
			"x-beispiel": e.BeispielPfad(), "x-reihenfolge": i + 1}} // für die Seite /api der Oberfläche
	}
	return json.MarshalIndent(objekt{
		"openapi": "3.1.0",
		"info": objekt{"title": "oepnv.net", "version": version, "summary": "Wie pünktlich Bus und Bahn in Deutschland fahren",
			"x-grenzen":   grenzen,
			"description": "Ohne Anmeldung und ohne Schlüssel. " + grenzen + " Quellen, Lizenzen und die nötige Namensnennung stehen unter " + Basis + "/daten."},
		"servers":    []any{objekt{"url": adresse}},
		"paths":      pfade,
		"components": objekt{"schemas": schemata},
	}, "", "  ")
}

func (p *Parameter) beispiel() any {
	if p.Typ == Zahl {
		return json.Number(p.Beispiel)
	}
	return p.Beispiel
}

// Schema ist der Parameter als JSON Schema.
func (p *Parameter) Schema() map[string]any {
	s := objekt{"type": "string"}
	switch p.Typ {
	case Zahl:
		s = objekt{"type": "integer", "minimum": p.Min, "maximum": p.Max}
	case Wahl:
		s["enum"] = p.Werte
	case Text:
		s["maxLength"] = maxText
	}
	if p.Vorgabe != "" {
		s["default"] = p.Vorgabe
		if p.Typ == Zahl {
			s["default"] = json.Number(p.Vorgabe)
		}
	}
	return s
}

var zeitTyp = reflect.TypeOf(time.Time{})

// schemaVon liefert das JSON Schema eines Typs; benannte Strukturen kommen in schemata und werden verwiesen.
func schemaVon(t reflect.Type, schemata objekt) objekt {
	switch {
	case t == zeitTyp:
		return objekt{"type": "string", "format": "date-time"}
	case t.Kind() == reflect.Pointer:
		s := schemaVon(t.Elem(), schemata)
		if typ, ok := s["type"].(string); ok {
			s["type"] = []string{typ, "null"}
			return s
		}
		return objekt{"anyOf": []any{s, objekt{"type": "null"}}}
	case t.Kind() == reflect.Slice:
		return objekt{"type": "array", "items": schemaVon(t.Elem(), schemata)}
	case t.Kind() == reflect.Struct:
		if _, ok := schemata[t.Name()]; !ok {
			s := objekt{}
			schemata[t.Name()] = s
			felder, noetig := objekt{}, []string{}
			sammleFelder(t, felder, &noetig, schemata)
			s["type"], s["properties"], s["required"] = "object", felder, noetig
		}
		return objekt{"$ref": "#/components/schemas/" + t.Name()}
	}
	switch t.Kind() {
	case reflect.String:
		return objekt{"type": "string"}
	case reflect.Bool:
		return objekt{"type": "boolean"}
	case reflect.Float64:
		return objekt{"type": "number"}
	case reflect.Int, reflect.Uint64:
		return objekt{"type": "integer"}
	}
	panic("vertrag: Typ ohne Schema: " + t.String())
}

func sammleFelder(t reflect.Type, felder objekt, noetig *[]string, schemata objekt) {
	for i := range t.NumField() {
		f := t.Field(i)
		if f.Anonymous {
			sammleFelder(f.Type, felder, noetig, schemata)
			continue
		}
		name, zusatz, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		s := schemaVon(f.Type, schemata)
		if d := f.Tag.Get("doc"); d != "" {
			s["description"] = d
		}
		if w := f.Tag.Get("enum"); w != "" {
			s["enum"] = strings.Split(w, ",")
		}
		if w := f.Tag.Get("format"); w != "" {
			s["format"] = w
		}
		felder[name] = s
		if zusatz != "omitempty" {
			*noetig = append(*noetig, name)
		}
	}
}
