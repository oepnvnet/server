package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/oepnvnet/server/internal/api/vertrag"
)

const meta = `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}`

// testServer antwortet auf jede Frage mit ihrem Namen und ihren Angaben; „warte“ hält an, bis der Test abbricht.
func testServer() *Server {
	return &Server{Geduld: 50 * time.Millisecond, Frage: func(ctx context.Context, e *vertrag.Endpunkt, q url.Values) Ergebnis {
		switch q.Get("text") {
		case "fehler":
			return Ergebnis{Status: 429, Roh: []byte(`{"fehler":"Zu viele Fragen.","hilfe":"Warte 30 Sekunden.","art":"zu_viele"}`)}
		case "absturz":
			panic("kaputt")
		case "warte":
			<-ctx.Done()
		}
		if e.Name == "reise" {
			return Ergebnis{Status: 202, Roh: []byte(`{"fertig":false,"anteil":0.42}`)}
		}
		b, _ := json.Marshal(map[string]any{"frage": e.Name, "text": q.Get("text"), "anzahl": q.Get("anzahl"), "leer": nil, "lat": 5, "weiter": "/api/v1/suche?ab_eintrag=10&x=1"})
		return Ergebnis{Status: 200, Roh: b}
	}}
}

func post(s *Server, koerper string, koepfe ...string) (int, map[string]any) {
	r := httptest.NewRequest("POST", "/mcp", strings.NewReader(koerper))
	for i := 0; i+1 < len(koepfe); i += 2 {
		r.Header.Set(koepfe[i], koepfe[i+1])
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	var a map[string]any
	json.Unmarshal(w.Body.Bytes(), &a)
	return w.Code, a
}

func nummer(a map[string]any) float64 {
	f, _ := a["error"].(map[string]any)
	n, _ := f["code"].(float64)
	return n
}

// Die Fassung 2026-07-28: jede Anfrage steht für sich, Kopfzeilen und Nachricht müssen übereinstimmen.
func TestJetzigeFassung(t *testing.T) {
	s := testServer()
	k := func(methode string, mehr ...string) []string {
		return append([]string{"MCP-Protocol-Version", "2026-07-28", "Mcp-Method", methode}, mehr...)
	}
	status, a := post(s, `{"jsonrpc":"2.0","id":"d","method":"server/discover","params":{`+meta+`}}`, k("server/discover")...)
	r, _ := a["result"].(map[string]any)
	if status != 200 || a["id"] != "d" || r["resultType"] != "complete" || r["supportedVersions"].([]any)[0] != "2026-07-28" || r["cacheScope"] != "public" || r["ttlMs"] == nil || r["_meta"].(map[string]any)["io.modelcontextprotocol/serverInfo"] == nil {
		t.Fatalf("server/discover: %d %v", status, a)
	}
	status, a = post(s, `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{`+meta+`}}`, k("tools/list")...)
	r, _ = a["result"].(map[string]any)
	if w, _ := r["tools"].([]any); status != 200 || len(w) != len(vertrag.Endpunkte) || r["ttlMs"] == nil {
		t.Fatalf("tools/list: %d %v", status, a)
	}
	ruf := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"suche","arguments":{"text":"Köln"},` + meta + `}}`
	status, a = post(s, ruf, k("tools/call", "Mcp-Name", "suche")...)
	text := a["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"]
	if soll := `{"anzahl":"10","frage":"suche","text":"Köln"}` + "\nEs gibt mehr: mit ab_eintrag=10 kommt die nächste Seite."; status != 200 || text != soll {
		t.Errorf("tools/call: %d\n%v\nerwartet\n%s", status, text, soll)
	}
	if status, _ := post(s, ruf, k("tools/call", "Mcp-Name", "=?base64?c3VjaGU=?=")...); status != 200 {
		t.Errorf("Mcp-Name in Base64: %d", status)
	}
	for name, f := range map[string]struct {
		koerper string
		koepfe  []string
		status  int
		nummer  float64
	}{
		"anderer Name in der Kopfzeile": {ruf, k("tools/call", "Mcp-Name", "daten"), 400, -32020},
		"ohne Mcp-Method":               {ruf, []string{"MCP-Protocol-Version", "2026-07-28"}, 400, -32020},
		"fremde Fassung":                {strings.ReplaceAll(ruf, "2026-07-28", "1900-01-01"), []string{"MCP-Protocol-Version", "1900-01-01", "Mcp-Method", "tools/call", "Mcp-Name", "suche"}, 400, -32022},
		"ohne Fähigkeiten":              {strings.ReplaceAll(ruf, "clientCapabilities", "x"), k("tools/call", "Mcp-Name", "suche"), 400, -32602},
		"unbekannte Methode":            {`{"jsonrpc":"2.0","id":3,"method":"resources/list","params":{` + meta + `}}`, k("resources/list"), 404, -32601},
		"unbekanntes Werkzeug":          {strings.Replace(ruf, `"suche"`, `"kaufe"`, 1), k("tools/call", "Mcp-Name", "kaufe"), 200, -32602},
		"id null":                       {`{"jsonrpc":"2.0","id":null,"method":"tools/list"}`, nil, 400, -32600},
		"kein JSON":                     {`{`, nil, 400, -32700},
		"Liste":                         {`[{}]`, nil, 400, -32600},
	} {
		if status, a := post(s, f.koerper, f.koepfe...); status != f.status || nummer(a) != f.nummer {
			t.Errorf("%s: %d %v, erwartet %d und %v", name, status, a, f.status, f.nummer)
		}
	}
}

// Programme der Fassungen davor beginnen mit initialize und bekommen Antworten ohne die neuen Felder.
func TestFruehereFassungen(t *testing.T) {
	s := testServer()
	for gefragt, bekommt := range map[string]string{"2025-06-18": "2025-06-18", "2025-11-25": "2025-11-25", "2099-01-01": "2025-11-25"} {
		status, a := post(s, `{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"`+gefragt+`","capabilities":{},"clientInfo":{"name":"x","version":"1"}}}`)
		r, _ := a["result"].(map[string]any)
		if status != 200 || r["protocolVersion"] != bekommt || r["serverInfo"] == nil || r["resultType"] != nil {
			t.Errorf("initialize %s: %d %v", gefragt, status, a)
		}
	}
	if status, a := post(s, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, "MCP-Protocol-Version", "2025-06-18"); status != 202 || a != nil {
		t.Errorf("Mitteilung: %d %v", status, a)
	}
	if status, a := post(s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"suche","arguments":{"text":"x","anzahl":3}}}`, "MCP-Protocol-Version", "2025-06-18"); status != 200 || !strings.Contains(fmt.Sprint(a), `"anzahl":"3"`) {
		t.Errorf("tools/call: %d %v", status, a)
	}
	if status, a := post(s, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, "MCP-Protocol-Version", "1999-01-01"); status != 400 || nummer(a) != -32022 {
		t.Errorf("unbekannte Fassung nur in der Kopfzeile: %d %v", status, a)
	}
}

func TestWegHTTP(t *testing.T) {
	s := testServer()
	for _, m := range []string{"GET", "DELETE"} { // Ereignisstrom und Sitzungen gibt es nicht
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest(m, "/mcp", nil))
		if w.Code != 405 || w.Header().Get("Allow") == "" {
			t.Errorf("%s: %d", m, w.Code)
		}
	}
	liste := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	if status, _ := post(s, liste, "Origin", "null"); status != 403 {
		t.Errorf("Origin null: %d", status)
	}
	if status, _ := post(s, liste, "Origin", "https://chat.example"); status != 200 {
		t.Errorf("Origin einer Seite: %d", status)
	}
	// Der Fehler nennt nichts aus dem Inneren des Programms
	if status, a := post(s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":5}}`); status != 400 || nummer(a) != -32602 || strings.Contains(fmt.Sprint(a), "angaben") {
		t.Errorf("falsche params: %d %v", status, a)
	}
	if status, _ := post(s, `{"x":"`+strings.Repeat("a", maxNachricht)+`"}`); status != 413 {
		t.Errorf("zu lang: %d", status)
	}
}

// Ein Fehler der API ist ein Ergebnis, das das KI-Programm lesen kann, mit dem Rat, was hilft. Eine Reise, die länger rechnet
// als die Geduld reicht, sagt, dass es weitergeht.
func TestWerkzeugFehlerUndGeduld(t *testing.T) {
	s := testServer()
	_, a := post(s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"suche","arguments":{"text":"fehler"}}}`)
	if r, _ := a["result"].(map[string]any); r["isError"] != true || !strings.Contains(fmt.Sprint(r["content"]), "Zu viele Fragen. Warte 30 Sekunden.") {
		t.Errorf("Fehler der API: %v", a)
	}
	_, a = post(s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"reise","arguments":{"von":"A","nach":"B"}}}`)
	if r, _ := a["result"].(map[string]any); r["isError"] != false || !strings.Contains(fmt.Sprint(r["content"]), "zu 42 %") {
		t.Errorf("Reise: %v", a)
	}
}

// Über stdio laufen Anfragen nebeneinander: Eine lange hält die nächste nicht auf, und nach einem Abbruch kommt keine Antwort.
func TestStdio(t *testing.T) {
	ein, schreib := io.Pipe()
	var aus bytes.Buffer
	antworten := make(chan string, 10)
	ende := make(chan error)
	go func() {
		ende <- testServer().Stdio(context.Background(), ein, schreiber(func(b []byte) { aus.Write(b); antworten <- string(b) }), time.Second)
	}()
	fmt.Fprintln(schreib, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"suche","arguments":{"text":"warte"},`+meta+`}}`)
	fmt.Fprintln(schreib, `{"jsonrpc":"2.0","id":8,"method":"server/discover","params":{`+meta+`}}`)
	if a := <-antworten; !strings.Contains(a, `"id":8`) {
		t.Errorf("erste Antwort: %s", a)
	}
	fmt.Fprintln(schreib, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":7}}`)
	fmt.Fprintln(schreib, `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"suche","arguments":{"text":"absturz"},`+meta+`}}`)
	if a := <-antworten; !strings.Contains(a, `"id":9`) || !strings.Contains(a, "-32603") { // der Server läuft weiter
		t.Errorf("Antwort nach dem Absturz: %s", a)
	}
	fmt.Fprintln(schreib, `kein JSON`)
	if a := <-antworten; !strings.Contains(a, "-32700") {
		t.Errorf("Antwort auf Unlesbares: %s", a)
	}
	schreib.Close()
	if err := <-ende; err != nil {
		t.Error(err)
	}
	if strings.Contains(aus.String(), `"id":7`) || strings.Count(aus.String(), "\n") != 3 {
		t.Errorf("Ausgabe: %s", aus.String())
	}
}

type schreiber func([]byte)

func (s schreiber) Write(b []byte) (int, error) { s(b); return len(b), nil }

func TestKnapp(t *testing.T) {
	roh := `{"b":{"name":"Köln Hbf","lat":50.9,"lon":6.9},"a":[{"geplant":"2026-12-15T08:00:00+01:00","ist":null,"ueber":[],"min":0,"faellt_aus":false}],"weiter":null}`
	if ist, soll := knapp([]byte(roh)), `{"b":{"name":"Köln Hbf"},"a":[{"geplant":"2026-12-15T08:00+01:00","min":0,"faellt_aus":false}]}`; ist != soll {
		t.Errorf("%s\nerwartet\n%s", ist, soll)
	}
	if ist := knapp([]byte(`{"name":"A\u001b[31m\u202eB\u009b1m"}`)); ist != `{"name":"A [31m B 1m"}` {
		t.Errorf("Steuerzeichen: %q", ist)
	}
}

// Ohne freie Frage überlebt die Sitzung: Ein Werkzeug sagt als Ergebnis, woran es liegt, und der Anfang einer Sitzung geht weiter.
// Nur eine lange Nachricht bekommt 429.
func TestOhneFreieFrage(t *testing.T) {
	s := testServer()
	s.Einlass = func() *vertrag.Fehler {
		return &vertrag.Fehler{Fehler: "Das waren zu viele Fragen.", Hilfe: "Warte 7 Sekunden.", Art: "zu_viele", Warten: 7}
	}
	s.Frage = func(context.Context, *vertrag.Endpunkt, url.Values) Ergebnis {
		t.Error("die Frage geht trotzdem an die API")
		return Ergebnis{}
	}
	ruf := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"suche","arguments":{"text":"%s"}}}`
	status, a := post(s, fmt.Sprintf(ruf, "x"))
	if r, _ := a["result"].(map[string]any); status != 200 || r["isError"] != true || !strings.Contains(fmt.Sprint(r["content"]), "zu viele Fragen. Warte 7 Sekunden.") {
		t.Errorf("tools/call: %d %v", status, a)
	}
	if status, a := post(s, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); status != 200 || nummer(a) != -32000 || !strings.Contains(fmt.Sprint(a), "Warte 7 Sekunden") {
		t.Errorf("tools/list: %d %v", status, a)
	}
	if status, a := post(s, `{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{}}}`); status != 200 || a["result"] == nil {
		t.Errorf("initialize: %d %v", status, a)
	}
	if status, _ := post(s, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); status != 202 {
		t.Errorf("Mitteilung: %d", status)
	}
	lang := fmt.Sprintf(ruf, strings.Repeat("x", maxOhneMarke))
	for _, laenge := range []int64{int64(len(lang)), -1} { // -1: Das Programm nennt die Länge nicht
		r, w := httptest.NewRequest("POST", "/mcp", strings.NewReader(lang)), httptest.NewRecorder()
		r.ContentLength = laenge
		s.ServeHTTP(w, r)
		if w.Code != 429 || w.Header().Get("Retry-After") != "7" {
			t.Errorf("lange Nachricht, Länge %d: %d %v", laenge, w.Code, w.Header())
		}
	}
}

// Ein Werkzeug antwortet vor den 60 Sekunden, nach denen viele Programme aufgeben, auch wenn die API länger braucht.
func TestWerkzeugAntwortetVorDerFrist(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := testServer()
		s.Geduld = 45 * time.Second
		s.Frage = func(ctx context.Context, e *vertrag.Endpunkt, _ url.Values) Ergebnis {
			if e.Name != "reise" {
				<-ctx.Done()
				return Ergebnis{Status: 429, Roh: []byte(`{"fehler":"Gerade fragen viele.","hilfe":"","art":"zu_viele"}`)}
			}
			select {
			case <-time.After(20 * time.Second):
				return Ergebnis{Status: 202, Roh: []byte(`{"fertig":false,"anteil":0.42}`), Warten: 2}
			case <-ctx.Done():
				return Ergebnis{Status: 503, Roh: []byte(`{"fehler":"Nicht fertig.","hilfe":"","art":"nicht_bereit"}`)}
			}
		}
		for name, soll := range map[string]string{"daten": "noch einmal auf", "reise": "zu 42 %"} {
			beginn := time.Now()
			text, _, _ := s.rufe(context.Background(), angaben{Name: name})
			if d := time.Since(beginn); d >= time.Minute || !strings.Contains(text, soll) {
				t.Errorf("%s nach %v: %s", name, d, text)
			}
		}
	})
}
