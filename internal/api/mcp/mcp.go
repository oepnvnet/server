// Package mcp stellt die Fragen der öffentlichen API als Werkzeuge für KI-Programme bereit (Model Context Protocol), über
// stdio (oepnv mcp) und über Streamable HTTP (/mcp). Es folgt der Fassung 2026-07-28 der Spezifikation
// (https://modelcontextprotocol.io/specification/2026-07-28): Jede Anfrage steht für sich, Fassung und Fähigkeiten des
// Programms stehen in _meta, es gibt keine Sitzung. Ältere Programme beginnen mit initialize; auch sie bekommen Antwort
// (Fassungen in frueher). Nur Werkzeuge, nur lesend.
package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/oepnvnet/server/internal/api/vertrag"
	"github.com/oepnvnet/server/internal/version"
)

// jetzige ist die Fassung ohne Handschlag, frueher sind die mit initialize, die neueste zuerst.
const jetzige = "2026-07-28"

var frueher = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

// Fehlernummern aus JSON-RPC und der Spezifikation.
const (
	unlesbar          = -32700
	keineAnfrage      = -32600
	keineMethode      = -32601
	falscheAngaben    = -32602
	internerFehler    = -32603
	kopfPasstNicht    = -32020
	fremdeFassung     = -32022
	abgewiesen        = -32000
	metaVersion       = "io.modelcontextprotocol/protocolVersion"
	metaFaehigkeiten  = "io.modelcontextprotocol/clientCapabilities"
	metaServer        = "io.modelcontextprotocol/serverInfo"
	werkzeugeGeltenMs = 3600_000 // so lange darf ein Programm die Liste der Werkzeuge behalten
)

// Ergebnis ist die Antwort auf eine Frage: Status wie über HTTP, JSON und die Sekunden bis zum nächsten Versuch.
type Ergebnis struct {
	Status int
	Roh    []byte
	Warten int
}

// Server beantwortet Nachrichten. Frage stellt eine Frage an die API, über HTTP oder im selben Prozess.
type Server struct {
	Frage  func(ctx context.Context, e *vertrag.Endpunkt, q url.Values) Ergebnis
	Geduld time.Duration // so lange wartet ein Werkzeug auf eine Reise, die noch rechnet

	// nur über HTTP
	Einlass   func() *vertrag.Fehler // fragt vor dem Lesen einer Nachricht, ob der Besucher noch eine schicken darf; nil: immer
	Lesefrist time.Duration          // so lange darf das Senden einer Nachricht dauern; 0: ohne Grenze
}

var anweisung = "Daten zu Bus und Bahn in Deutschland von oepnv.net: Abfahrten jetzt und früher, Pünktlichkeit, einzelne Fahrten, wie verlässlich eine Reise ist, Aufzüge. " +
	"Zeiten sind deutsche Zeit. Ist ein Name nicht sicher, zuerst suche aufrufen und den Namen von dort übernehmen. " +
	"tatsaechlich ist, was wirklich geschah, bei Zeiten in der Zukunft die Vorhersage; fehlt es, gab es keine Echtzeit. " +
	"Fahrpläne für morgen oder Fahrkarten gibt es hier nicht. " + vertrag.LizenzText("daten")

type nachricht struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Methode string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type angaben struct {
	Meta      map[string]json.RawMessage `json:"_meta"`
	Name      string                     `json:"name"`
	Arguments map[string]any             `json:"arguments"`
	Fassung   string                     `json:"protocolVersion"` // nur initialize
}

type objekt = map[string]any

// fehler ist ein Fehler des Protokolls (nicht einer des Werkzeugs) mit dem HTTP-Status, den die Spezifikation verlangt.
type fehler struct {
	nummer int
	text   string
	daten  any
	status int
}

func antwort(id json.RawMessage, ergebnis any, f *fehler) []byte {
	a := objekt{"jsonrpc": "2.0"}
	if len(id) > 0 {
		a["id"] = id
	}
	if f != nil {
		e := objekt{"code": f.nummer, "message": f.text}
		if f.daten != nil {
			e["data"] = f.daten
		}
		a["error"] = e
	} else {
		a["result"] = ergebnis
	}
	return kodiere(a)
}

func kodiere(v any) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.Encode(v)
	return bytes.TrimSpace(b.Bytes())
}

// lies zerlegt eine Nachricht. Eine Mitteilung hat keine id und bekommt keine Antwort.
func lies(roh []byte) (n nachricht, a angaben, f *fehler) {
	if err := json.Unmarshal(roh, &n); err != nil {
		if len(bytes.TrimSpace(roh)) > 0 && bytes.TrimSpace(roh)[0] == '[' {
			return n, a, &fehler{keineAnfrage, "Eine Nachricht je Anfrage, keine Liste.", nil, 400}
		}
		return n, a, &fehler{unlesbar, "Das ist kein lesbares JSON.", nil, 400}
	}
	if string(n.ID) == "null" || len(n.ID) > 0 && n.ID[0] != '"' && !ganzzahl(n.ID) {
		n.ID = nil
		return n, a, &fehler{keineAnfrage, "id muss ein Text oder eine ganze Zahl sein.", nil, 400}
	}
	if n.JSONRPC != "2.0" || n.Methode == "" {
		return n, a, &fehler{keineAnfrage, "Eine Nachricht braucht jsonrpc \"2.0\" und method.", nil, 400}
	}
	if len(n.Params) > 0 {
		if err := json.Unmarshal(n.Params, &a); err != nil {
			return n, a, &fehler{falscheAngaben, "params passt nicht: name ist ein Text, arguments und _meta sind Objekte.", nil, 400}
		}
	}
	return n, a, nil
}

func ganzzahl(b []byte) bool {
	_, err := strconv.ParseInt(string(b), 10, 64)
	return err == nil
}

// fassung liefert die Fassung, die eine Anfrage in _meta nennt; leer bei Programmen mit initialize.
func (a angaben) fassung() string {
	var s string
	json.Unmarshal(a.Meta[metaVersion], &s)
	return s
}

func unterstuetzt() []string { return append([]string{jetzige}, frueher...) }

// bearbeite beantwortet eine Anfrage.
func (s *Server) bearbeite(ctx context.Context, n nachricht, a angaben) (any, *fehler) {
	neu := a.Meta[metaVersion] != nil
	if neu {
		if v := a.fassung(); v != jetzige {
			return nil, &fehler{fremdeFassung, "Unsupported protocol version", objekt{"supported": unterstuetzt(), "requested": v}, 400}
		}
		if a.Meta[metaFaehigkeiten] == nil {
			return nil, &fehler{falscheAngaben, "In _meta fehlt " + metaFaehigkeiten + ".", nil, 400}
		}
	}
	fertig := func(o objekt) (any, *fehler) {
		if neu {
			o["resultType"] = "complete"
			o["_meta"] = objekt{metaServer: serverInfo()}
		}
		return o, nil
	}
	haltbar := func(o objekt) (any, *fehler) {
		if neu {
			o["ttlMs"], o["cacheScope"] = werkzeugeGeltenMs, "public"
		}
		return fertig(o)
	}
	switch {
	case n.Methode == "server/discover" && neu:
		return haltbar(objekt{"supportedVersions": unterstuetzt(), "capabilities": objekt{"tools": objekt{}}, "instructions": anweisung})
	case n.Methode == "initialize" && !neu:
		v := a.Fassung
		if !slices.Contains(frueher, v) {
			v = frueher[0]
		}
		return objekt{"protocolVersion": v, "capabilities": objekt{"tools": objekt{}}, "serverInfo": serverInfo(), "instructions": anweisung}, nil
	case n.Methode == "ping" && !neu:
		return objekt{}, nil
	case n.Methode == "tools/list":
		return haltbar(objekt{"tools": werkzeuge()})
	case n.Methode == "tools/call":
		text, istFehler, f := s.rufe(ctx, a)
		if f != nil {
			return nil, f
		}
		return fertig(objekt{"content": []any{objekt{"type": "text", "text": text}}, "isError": istFehler})
	}
	status := 200
	if neu {
		status = 404
	}
	return nil, &fehler{keineMethode, "Method not found: " + n.Methode, nil, status}
}

func serverInfo() objekt {
	return objekt{"name": "oepnv", "title": "oepnv.net", "version": version.Version, "websiteUrl": vertrag.Seite}
}

// zugabe: So viel länger als Geduld darf ein Werkzeug insgesamt dauern. Viele Programme brechen einen Aufruf nach 60 Sekunden ab,
// und dann liest niemand, was hilft.
const zugabe = 10 * time.Second

// jeSeite: So viele Einträge bekommt ein KI-Programm ohne eigene Angabe, weniger als über die API.
const jeSeite = "10"

// werkzeuge beschreibt je Frage ein Werkzeug, immer in derselben Reihenfolge.
func werkzeuge() []objekt {
	var aus []objekt
	for _, e := range vertrag.Endpunkte {
		felder, noetig := objekt{}, []string{}
		for _, p := range e.Parameter {
			s := p.Schema()
			s["description"] = p.Text
			if p.Name == "anzahl" {
				s["default"] = json.Number(jeSeite)
			}
			felder[p.Name] = s
			if p.Pflicht {
				noetig = append(noetig, p.Name)
			}
		}
		schema := objekt{"type": "object", "properties": felder, "additionalProperties": false}
		if len(noetig) > 0 {
			schema["required"] = noetig
		}
		aus = append(aus, objekt{"name": e.Name, "title": e.Titel, "description": e.Text, "inputSchema": schema,
			"annotations": objekt{"title": e.Titel, "readOnlyHint": true, "destructiveHint": false, "idempotentHint": true, "openWorldHint": true}})
	}
	return aus
}

// rufe führt ein Werkzeug aus. Fehler der API sind Ergebnisse (istFehler), damit das KI-Programm sie liest und es besser macht.
func (s *Server) rufe(ctx context.Context, a angaben) (text string, istFehler bool, f *fehler) {
	e := vertrag.Finde(a.Name)
	if e == nil {
		return "", false, &fehler{falscheAngaben, "Unknown tool: " + a.Name, nil, 200}
	}
	q := url.Values{}
	for k, v := range a.Arguments {
		switch w := v.(type) {
		case nil:
		case string:
			q.Set(k, w)
		case float64:
			q.Set(k, strconv.FormatFloat(w, 'f', -1, 64))
		default:
			q.Set(k, strings.Trim(string(kodiere(v)), `"`))
		}
	}
	if q.Get("anzahl") == "" && slices.ContainsFunc(e.Parameter, func(p vertrag.Parameter) bool { return p.Name == "anzahl" }) {
		q.Set("anzahl", jeSeite)
	}
	ende := time.Now().Add(s.Geduld)
	ctx, stopp := context.WithTimeout(ctx, s.Geduld+zugabe)
	defer stopp()
	unterwegs := ""
	for {
		x := s.Frage(ctx, e, q)
		if x.Status == 200 {
			return knapp(x.Roh), false, nil
		}
		if x.Status == 202 {
			var r vertrag.Reise
			json.Unmarshal(x.Roh, &r)
			unterwegs = fmt.Sprintf("Die Reise ist zu %.0f %% nachgefahren. Ruf dasselbe Werkzeug mit denselben Angaben gleich noch einmal auf, dann geht es weiter.", 100*r.Anteil)
			if time.Now().Before(ende) {
				select {
				case <-time.After(time.Duration(max(1, x.Warten)) * time.Second):
					continue
				case <-ctx.Done():
				}
			}
		}
		switch {
		case unterwegs != "" && (x.Status == 202 && ctx.Err() == nil || errors.Is(ctx.Err(), context.DeadlineExceeded)):
			return unterwegs, false, nil
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			return "Die Antwort braucht gerade länger. Ruf dasselbe Werkzeug mit denselben Angaben gleich noch einmal auf; was schon geladen ist, bleibt.", true, nil
		case ctx.Err() != nil:
			return "Abgebrochen.", true, nil
		}
		var fe vertrag.Fehler
		if json.Unmarshal(x.Roh, &fe) != nil || fe.Fehler == "" {
			return fmt.Sprintf("oepnv.net antwortet mit Status %d. Später noch einmal versuchen.", x.Status), true, nil
		}
		return vertrag.Sauber(fe.Fehler + " " + fe.Hilfe), true, nil
	}
}

// ueberfluessig sind Felder, mit denen ein KI-Programm nichts anfängt.
var ueberfluessig = []string{"lat", "lon", "weiter", "fertig", "anteil"}

// knapp lässt aus einer Antwort weg, was leer oder überflüssig ist: weniger Text, gleicher Inhalt. Dass es mehr gibt, sagt
// ein Satz statt der Adresse der nächsten Seite.
func knapp(roh []byte) string {
	d := json.NewDecoder(bytes.NewReader(roh))
	b := &bytes.Buffer{}
	mehr := ""
	if err := schreibeKnapp(b, d, &mehr); err != nil {
		return string(roh)
	}
	if mehr != "" {
		return b.String() + "\nEs gibt mehr: mit ab_eintrag=" + mehr + " kommt die nächste Seite."
	}
	return b.String()
}

// schreibeKnapp kopiert den nächsten Wert und behält die Reihenfolge der Felder. Leere Werte schreibt der Aufrufer nicht.
func schreibeKnapp(b *bytes.Buffer, d *json.Decoder, mehr *string) error {
	t, err := d.Token()
	if err != nil {
		return err
	}
	switch t {
	case json.Delim('['):
		b.WriteByte('[')
		for i := 0; d.More(); i++ {
			if i > 0 {
				b.WriteByte(',')
			}
			if err := schreibeKnapp(b, d, mehr); err != nil {
				return err
			}
		}
		_, err = d.Token()
		b.WriteByte(']')
		return err
	case json.Delim('{'):
		b.WriteByte('{')
		erstes := true
		for d.More() {
			k, err := d.Token()
			if err != nil {
				return err
			}
			var wert bytes.Buffer
			if err := schreibeKnapp(&wert, d, mehr); err != nil {
				return err
			}
			name, _ := k.(string)
			if name == "weiter" && wert.String() != "null" {
				_, rest, _ := strings.Cut(strings.Trim(wert.String(), `"`), "ab_eintrag=")
				*mehr, _, _ = strings.Cut(rest, "&")
			}
			if w := wert.String(); w == "null" || w == "[]" || w == `""` || slices.Contains(ueberfluessig, name) {
				continue
			}
			if !erstes {
				b.WriteByte(',')
			}
			erstes = false
			b.Write(kodiere(name))
			b.WriteByte(':')
			b.Write(wert.Bytes())
		}
		_, err = d.Token()
		b.WriteByte('}')
		return err
	}
	if s, ok := t.(string); ok {
		s = vertrag.Sauber(s)
		t = s
		// die Sekunden einer Uhrzeit sagen nichts: 2026-12-15T08:00+01:00
		if z, err := time.Parse(time.RFC3339, s); err == nil && z.Second() == 0 {
			t = z.Format("2006-01-02T15:04Z07:00")
		}
	}
	b.Write(kodiere(t))
	return nil
}
