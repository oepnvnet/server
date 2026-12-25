package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/oepnvnet/server/internal/api/vertrag"
)

// starte führt oepnv gegen einen Server aus, der mit antwort antwortet, und liefert Endestatus, Ausgabe, Meldungen und die
// Adressen, die er bekam.
func starte(t *testing.T, antwort http.HandlerFunc, args ...string) (ende int, aus, fehler string, gefragt []string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, _ := url.QueryUnescape(r.URL.String())
		gefragt = append(gefragt, u)
		antwort(w, r)
	}))
	defer srv.Close()
	var a, f bytes.Buffer
	ende = lauf(context.Background(), args, strings.NewReader(""), &a, &f, func(string) string { return srv.URL })
	return ende, a.String(), f.String(), gefragt
}

func mit(v any) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { json.NewEncoder(w).Encode(v) }
}

const abfahrten = `{"halt":{"name":"Köln Hbf","lat":1,"lon":1},"richtung":"abfahrt","ab":"2026-12-15T08:00:00+01:00","bis":"2026-12-15T10:00:00+01:00","abfahrten":[
{"geplant":"2026-12-15T08:02:00+01:00","tatsaechlich":"2026-12-15T08:09:00+01:00","verspaetung_min":7,"status":"faehrt","zug":"ICE 618","linie":"ICE 42 · DB","verkehrsmittel":"zug","ziel":"Hamburg-Altona","endet_in":null,"beginnt_in":null,"ueber":[],"gleis":"4","gleis_neu":"5","fahrt":"x"},
{"geplant":"2026-12-15T08:05:00+01:00","tatsaechlich":null,"verspaetung_min":null,"status":"faellt_aus","zug":"S11","linie":"S11 · DB","verkehrsmittel":"sbahn","ziel":"Bergisch Gladbach","endet_in":null,"beginnt_in":null,"ueber":[],"gleis":null,"gleis_neu":null,"fahrt":"y"}],
"weiter":"/api/v1/abfahrten?halt=K%C3%B6ln&ab_eintrag=20&anzahl=2","hinweise":["Auch möglich: Köln Süd."]}`

func TestAbfahrtenAlsTabelle(t *testing.T) {
	ende, aus, fehler, gefragt := starte(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, abfahrten) }, "abfahrten", "Köln Hbf", "--zeit=2026-12-15T08:00", "--ab-eintrag", "4")
	if ende != 0 || fehler != "" || len(gefragt) != 1 || gefragt[0] != "/api/v1/abfahrten?ab_eintrag=4&halt=Köln Hbf&zeit=2026-12-15T08:00" {
		t.Fatalf("%d %q %v", ende, fehler, gefragt)
	}
	soll := `Köln Hbf, Abfahrten ab 15.12.2026 08:00 Uhr

Plan   Echt              Zug      Nach               Gleis
08:02  08:09  +7 min     ICE 618  Hamburg-Altona     5 statt 4
08:05         fällt aus  S11      Bergisch Gladbach

Auch möglich: Köln Süd.

Es gibt mehr: denselben Befehl mit --ab-eintrag 20
`
	if aus != soll {
		t.Errorf("Ausgabe:\n%s\nerwartet:\n%s", aus, soll)
	}
	if _, aus, _, _ := starte(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, abfahrten) }, "abfahrten", "--halt", "Köln Hbf", "--json"); aus != abfahrten+"\n" {
		t.Errorf("--json gibt die Antwort unverändert aus: %s", aus)
	}
}

// Namen aus den Feeds können das Terminal nicht steuern, weder in Tabellen noch in Fehlern noch in --json.
func TestSteuerzeichen(t *testing.T) {
	boese := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("text") == "fehler" {
			w.WriteHeader(404)
			io.WriteString(w, `{"fehler":"A\u001b[2JB","hilfe":"C\u202eD","art":"nicht_gefunden"}`)
			return
		}
		io.WriteString(w, `{"treffer":[{"art":"halt","name":"K\u001b]0;x\u0007\u009b31mln","ort":"`+"\u009b\u202e"+`Ort"}],"weiter":null}`)
	}
	for _, args := range [][]string{{"suche", "x"}, {"suche", "fehler"}, {"suche", "x", "--json"}} {
		_, aus, fehler, _ := starte(t, boese, args...)
		if s := aus + fehler; len(s) < 10 || strings.ContainsAny(s, "\x1b\x07\u009b\u202e") {
			t.Errorf("%v: %q", args, s)
		}
	}
}

// Von https folgt oepnv keiner Weiterleitung auf http, sonst schon.
func TestWeiterleitung(t *testing.T) {
	offen := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, `{"treffer":[]}`) }))
	defer offen.Close()
	ziel := offen.URL
	sicher := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/da" {
			io.WriteString(w, `{"treffer":[]}`)
			return
		}
		http.Redirect(w, r, ziel, http.StatusFound)
	}))
	defer sicher.Close()
	c := neuerClient()
	c.Transport = sicher.Client().Transport
	d := dienst{adresse: sicher.URL, client: c}
	if x, err := d.einmal(context.Background(), vertrag.Finde("suche"), nil); err == nil || !strings.Contains(err.Error(), "ohne Verschlüsselung") {
		t.Errorf("auf http: %s %v", x.Roh, err)
	}
	ziel = "/da"
	if x, err := d.einmal(context.Background(), vertrag.Finde("suche"), nil); err != nil || x.Status != 200 {
		t.Errorf("auf https: %d %v", x.Status, err)
	}
}

// Falsche Aufrufe enden mit 2, ohne den Server zu fragen; Fehler des Servers mit 1 und seinem Rat.
func TestFehlerEndestatus(t *testing.T) {
	for _, f := range []struct{ args, teil string }{
		{"fliege", "oepnv hilfe"}, {"abfahrten", "oepnv abfahrten"}, {"abfahrten Köln --stunden 9", "von 1 bis 4"}, {"abfahrten Köln Hbf", "Anführungszeichen"},
		{"abfahrten Köln --halt", "fehlt der Wert"}, {"daten --x 1", "oepnv daten --help"},
	} {
		ende, _, fehler, gefragt := starte(t, mit(nil), strings.Split(f.args, " ")...)
		if ende != endeEingabe || len(gefragt) != 0 || !strings.Contains(fehler, f.teil) {
			t.Errorf("%q: %d %q, %d Anfragen", f.args, ende, fehler, len(gefragt))
		}
	}
	ende, aus, fehler, _ := starte(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(404)
		json.NewEncoder(w).Encode(vertrag.Fehler{Fehler: "Den Halt kennen wir nicht.", Hilfe: "Meintest du „Köln Hbf“?", Art: "nicht_gefunden"})
	}, "abfahrten", "Köln Hpf")
	if ende != endeFehler || aus != "" || fehler != "Den Halt kennen wir nicht. Meintest du „Köln Hbf“?\n" {
		t.Errorf("%d %q %q", ende, aus, fehler)
	}
	if ende, _, fehler, _ := starte(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(502) }, "daten"); ende != endeFehler || !strings.Contains(fehler, "Status 502") {
		t.Errorf("ohne JSON: %d %q", ende, fehler)
	}
}

// Solange die Reise rechnet, fragt oepnv dieselbe Adresse wieder.
func TestReiseWartet(t *testing.T) {
	n := 0
	ende, aus, _, gefragt := starte(t, func(w http.ResponseWriter, _ *http.Request) {
		if n++; n == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(202)
			io.WriteString(w, `{"fertig":false,"anteil":0.5}`)
			return
		}
		m := 24
		json.NewEncoder(w).Encode(vertrag.Reise{Fertig: true, Von: "Köln Hbf", Nach: "Bonn Hbf", Tage: []string{"2026-12-15"}, Verbindungen: []vertrag.Verbindung{{Ab: "07:32", Zuege: []string{"RE5"}, DauerGeplantMin: 22, DauerMeistMin: &m, Tage: 1, PuenktlichTage: 1, Rang: 1}}})
	}, "reise", "Köln Hbf", "Bonn Hbf")
	if ende != 0 || len(gefragt) != 2 || gefragt[0] != gefragt[1] || !strings.Contains(aus, "07:32  RE5  0:22 h     0:24 h  1 von 1 Tagen  1") {
		t.Errorf("%d %v\n%s", ende, gefragt, aus)
	}
}

// Jede Frage der API hat eine Tabelle, und ihr Beispiel in der Hilfe ist ein gültiger Aufruf.
func TestJedeFrageHatHilfeUndTabelle(t *testing.T) {
	_, alles, _, _ := starte(t, mit(nil))
	if !strings.Contains(alles, vertrag.LizenzText("oepnv daten")) {
		t.Errorf("Hilfe ohne Lizenz der Daten: %s", alles)
	}
	for _, e := range vertrag.Endpunkte {
		if !strings.Contains(alles, e.Name) || !strings.Contains(alles, beispiel(e)) {
			t.Errorf("Hilfe ohne %s", beispiel(e))
		}
		b, err := liesAngaben(e, zerlege(beispiel(e))[2:])
		if err != nil {
			t.Errorf("%s: %v", beispiel(e), err)
		} else if _, f := e.Lies(b.werte); f != nil {
			t.Errorf("%s: %v", beispiel(e), f)
		}
		var aus bytes.Buffer
		if roh, _ := json.Marshal(e.Antwort); drucke(&aus, e, roh) != nil || strings.HasPrefix(aus.String(), "{") {
			t.Errorf("%s hat keine Tabelle: %s", e.Name, aus.String())
		}
	}
}

// zerlege trennt einen Befehl wie die Kommandozeile, mit Anführungszeichen.
func zerlege(s string) (aus []string) {
	for i, teil := range strings.Split(s, `"`) {
		if i%2 == 1 {
			aus = append(aus, teil)
		} else {
			aus = append(aus, strings.Fields(teil)...)
		}
	}
	return aus
}

// oepnv mcp stellt die Fragen an dieselbe API; der Fehler einer Frage kommt beim KI-Programm an.
func TestMCPFragtDieAPI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("halt") != "Köln Hbf" || r.URL.Query().Get("anzahl") != "10" {
			t.Errorf("gefragt: %s", r.URL)
		}
		io.WriteString(w, abfahrten)
	}))
	defer srv.Close()
	ein := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"abfahrten","arguments":{"halt":"Köln Hbf"}}}` + "\n"
	var aus, fehler bytes.Buffer
	if ende := lauf(context.Background(), []string{"mcp"}, strings.NewReader(ein), &aus, &fehler, func(string) string { return srv.URL }); ende != 0 || !strings.Contains(aus.String(), "Hamburg-Altona") {
		t.Errorf("%d %s %s", ende, aus.String(), fehler.String())
	}
	srv.Close()
	aus.Reset()
	lauf(context.Background(), []string{"mcp"}, strings.NewReader(ein), &aus, &fehler, func(string) string { return srv.URL })
	if !strings.Contains(aus.String(), `"isError":true`) || !strings.Contains(aus.String(), "nicht erreichbar") {
		t.Errorf("ohne Verbindung: %s", aus.String())
	}
}
