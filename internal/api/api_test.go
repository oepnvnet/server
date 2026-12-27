package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/abfrage"
	"github.com/oepnvnet/server/internal/api/vertrag"
	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/frische"
	"github.com/oepnvnet/server/internal/rekonstruktion"
)

var berlin, _ = time.LoadLocation("Europe/Berlin")

func z[T any](v T) *T { return &v }

// testFahrplan und testZahlen antworten mit festen Werten; belegt hält eine Auswertung an, bis der Test sie freigibt.
type testFahrplan struct {
	beiwerk    uint64
	gefragt    int       // so oft kam die Frage nach Abfahrten an
	ab         time.Time // ab wann zuletzt
	imSpeicher bool
	laeuft     bool          // die Reise rechnet noch
	wartet     chan struct{} // hält eine Reise an, die auf ihre Rechnung wartet
	begonnen   sync.Map      // Reisen, für die schon eine Rechnung lief
	dauer      time.Duration // so lange rechnet sie
	fehler     error
	uhr        func() time.Time // nil: immer 16.12.2026, 12 Uhr
	bis        time.Time        // so lange gilt eine Reise
}

func (f *testFahrplan) Jetzt() time.Time {
	if f.uhr != nil {
		return f.uhr()
	}
	return time.Date(2026, 12, 16, 12, 0, 0, 0, berlin)
}
func (f *testFahrplan) Datenstand(context.Context) (map[string]time.Time, error) {
	return map[string]time.Time{"iris": f.Jetzt()}, nil
}
func (f *testFahrplan) Beiwerk() uint64                    { return f.beiwerk }
func (f *testFahrplan) TageImSpeicher(_, _ time.Time) bool { return f.imSpeicher }
func (f *testFahrplan) SucheHalte(text string, n int) ([]vertrag.Treffer, error) {
	var aus []vertrag.Treffer
	for i := range min(n, 7) {
		aus = append(aus, vertrag.Treffer{Art: "halt", Name: fmt.Sprint("Köln Halt ", i), Ort: "Köln", Lat: z(50.9), Lon: z(6.9)})
	}
	return aus, nil
}
func (f *testFahrplan) SucheLinien(text string, n int) ([]vertrag.Treffer, error) {
	return []vertrag.Treffer{{Art: "linie", Name: "RE5 · National Express", Betreiber: "National Express", Verkehrsmittel: "zug"}, {Art: "linie", Name: "RE5 · Bayerische Regiobahn", Verkehrsmittel: "zug"}}, nil
}
func (f *testFahrplan) SucheZuege(text string, n int) ([]rekonstruktion.Zugname, error) {
	if text != "ICE 618" {
		return nil, nil
	}
	return []rekonstruktion.Zugname{{Fakten: "ICE 42 618", Treffer: vertrag.Treffer{Art: "zug", Name: "ICE 618", Von: "München Hbf", Nach: "Hamburg-Altona", Verkehrsmittel: "zug"}}}, nil
}
func (f *testFahrplan) LoeseHalt(name string) (*vertrag.Halt, []string, error) {
	if strings.Contains(name, "Hpf") {
		return nil, nil, f.fehler
	}
	return &vertrag.Halt{Name: name, Ort: "Köln", Lat: z(50.9), Lon: z(6.9)}, []string{"Köln (Bayern)"}, f.fehler
}
func (f *testFahrplan) APIAbfahrten(_ context.Context, _ string, t time.Time, dauer time.Duration, _ bool, _ string) ([]vertrag.Abfahrt, []string, bool, error) {
	f.gefragt++
	f.ab = t
	var aus []vertrag.Abfahrt
	for i := range 30 {
		x := vertrag.Abfahrt{Geplant: t.Add(time.Duration(i) * time.Minute), Status: "unbekannt", Zug: "RE5", Linie: "RE5 · National Express", Verkehrsmittel: "zug", Ziel: "Koblenz Hbf", Ueber: []string{}, Fahrt: fmt.Sprint("20261216-", i)}
		if i%2 == 0 {
			x.Tatsaechlich, x.VerspaetungMin, x.Status, x.Gleis = z(x.Geplant.Add(3*time.Minute)), z(3), "faehrt", z("5")
		}
		aus = append(aus, x)
	}
	return aus, nil, t.Add(dauer).Format(time.DateOnly) < "2026-12-15", nil
}
func (f *testFahrplan) APIFahrt(_ context.Context, kennung, zug, tag string) (*vertrag.Fahrt, bool, error) {
	if zug == "ICE 9" {
		return nil, false, nil
	}
	t := f.Jetzt()
	return &vertrag.Fahrt{Fahrt: "20261216-x", Tag: tag, Zug: zug, Linie: "ICE 42 · DB", Verkehrsmittel: "zug", Von: "A", Nach: "B", Echtzeit: true, Weitere: []string{},
		Halte: []vertrag.Fahrhalt{{Name: "A", Abfahrt: &vertrag.Zeiten{Geplant: t, Tatsaechlich: &t, VerspaetungMin: z(0)}}, {Name: "B", Ankunft: &vertrag.Zeiten{Geplant: t}, HaeltNicht: true}}}, tag < "2026-12-15", nil
}
func (f *testFahrplan) APIReise(ctx context.Context, von, nach string, _, _ int, _ string, g rekonstruktion.APIReisegrenzen) (*vertrag.Reise, time.Time, error) {
	if nach == "Nirgendwo" {
		return nil, f.bis, rekonstruktion.UnbekannterHalt{Rolle: "Ziel", Name: nach}
	}
	if _, da := f.begonnen.Load(von + nach); !da {
		if err := g.Darf(); err != nil {
			return nil, f.bis, err
		}
		f.begonnen.Store(von+nach, true)
		defer g.Fertig(f.dauer)
	}
	g.Wartet()
	if f.wartet != nil {
		f.wartet <- struct{}{} // meldet: wartet jetzt
		<-f.wartet
		if err := ctx.Err(); err != nil {
			return nil, f.bis, err
		}
	}
	r := &vertrag.Reise{Von: von, Nach: nach, Fertig: !f.laeuft, Anteil: 0.4, Tage: []string{}, Verbindungen: []vertrag.Verbindung{}, Hinweise: []string{}}
	if r.Fertig {
		r.Verbindungen = append(r.Verbindungen, vertrag.Verbindung{Ab: "07:01", Zuege: []string{"RE5"}, UmstiegIn: []string{}, DauerGeplantMin: 20, DauerMeistMin: z(22), Tage: 5, PuenktlichTage: 5, Rang: 1})
	}
	return r, f.bis, nil
}

type testZahlen struct {
	mehrOrte func() ([]abfrage.Gemeinde, error) // statt der festen Liste
	fragen   []abfrage.Pfrage
	belegt   chan struct{}
	beginnt  chan struct{}
	fehler   error
}

func (t *testZahlen) Datenstand(context.Context) (string, string, error) {
	return "2026-12-14", "2026-12-20", nil
}
func (t *testZahlen) Gemeinden(context.Context) ([]abfrage.Gemeinde, error) {
	if t.mehrOrte != nil {
		return t.mehrOrte()
	}
	return []abfrage.Gemeinde{{Name: "Köln", Kreis: "Kreisfreie Stadt Köln", Land: "Nordrhein-Westfalen", Halte: 9}, {Name: "Frankfurt am Main", Halte: 8}, {Name: "Frankfurt (Oder)", Halte: 3}}, nil
}
func (t *testZahlen) Puenktlichkeit(_ context.Context, f abfrage.Pfrage) (abfrage.Pkennzahlen, []abfrage.Pkennzahlen, error) {
	t.fragen = append(t.fragen, f)
	if t.belegt != nil {
		t.beginnt <- struct{}{}
		<-t.belegt
	}
	g := abfrage.Pkennzahlen{Puenktlich: z(80.5), Mittel: z(2.5), Ausgefallen: z(1.0), Halte: 1000, MitEchtzeit: 700}
	var teile []abfrage.Pkennzahlen
	for _, w := range map[string][]string{"stunde": {"07 Uhr"}, "wochentag": {"Dienstag", "Montag"}, "bundesland": {"Berlin"}, "verkehrsmittel": {"Zug"}}[f.Aufteilung] {
		x := g
		x.Wert = w
		teile = append(teile, x)
	}
	return g, teile, t.fehler
}
func (t *testZahlen) TageFest(_, bis string) bool { return bis < "2026-12-16" } // gestern steht schon fest
func (t *testZahlen) AufzuegeAm(context.Context, string) ([]abfrage.Aufzug, error) {
	return []abfrage.Aufzug{{ID: "1", Typ: "Aufzug", Bahnhof: "Köln Hbf", Laeuft: z(false), AusSeit: z(time.Unix(1_797_000_000, 0))}, {ID: "2", Typ: "Rolltreppe", Bahnhof: "Köln Hbf"}}, nil
}
func (t *testZahlen) AufzuegeStill(context.Context) ([]abfrage.Aufzug, map[string]int, error) {
	return []abfrage.Aufzug{{ID: "1", Typ: "Aufzug", Bahnhof: "Köln Hbf", Laeuft: z(false)}}, map[string]int{"Aufzug": 10, "Rolltreppe": 5}, nil
}

func testAPI(e einstellungen.API) (*testFahrplan, *testZahlen, http.Handler) {
	f, t := &testFahrplan{imSpeicher: true}, &testZahlen{}
	mux := frische.NeuerMux(frische.Lebensdauern{Laufend: 5 * time.Second, Abgeschlossen: 24 * time.Hour})
	// wie auf der Seite: die Dateien der Oberfläche und die Seite /api liegen daneben
	for _, m := range []string{"GET /{datei}", "GET /api", "GET /{$}"} {
		mux.HandleFunc(m, frische.Seite, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "Seite") })
	}
	Neu(e, "https://oepnv.example", f, t, slog.New(slog.NewTextHandler(io.Discard, nil))).Routen(mux)
	return f, t, mux
}

func frage(h http.Handler, pfad string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", pfad, nil))
	return w
}

// gegenSchema prüft einen JSON-Wert gegen ein Schema der OpenAPI-Datei, so weit sie JSON Schema nutzt.
func gegenSchema(t *testing.T, wo string, wert any, schema, alle map[string]any) {
	t.Helper()
	if r, ok := schema["$ref"].(string); ok {
		schema = alle[strings.TrimPrefix(r, "#/components/schemas/")].(map[string]any)
	}
	if viele, ok := schema["anyOf"].([]any); ok { // Verweis oder null
		if wert != nil {
			gegenSchema(t, wo, wert, viele[0].(map[string]any), alle)
		}
		return
	}
	typen := []any{schema["type"]}
	if l, ok := schema["type"].([]any); ok {
		typen = l
	}
	hat := map[bool]string{}
	switch w := wert.(type) {
	case nil:
		hat[true] = "null"
	case string:
		hat[true] = "string"
		if en, ok := schema["enum"].([]any); ok && !enthaelt(en, w) {
			t.Errorf("%s: %q steht nicht in %v", wo, w, en)
		}
		if schema["format"] == "date-time" {
			if _, err := time.Parse(time.RFC3339, w); err != nil || strings.Contains(w, ".") || strings.HasSuffix(w, "Z") {
				t.Errorf("%s: %q ist keine Zeit mit Abstand zu UTC und ganzen Sekunden", wo, w)
			}
		}
	case bool:
		hat[true] = "boolean"
	case float64:
		if hat[true] = "number"; w == float64(int64(w)) && enthaelt(typen, "integer") {
			hat[true] = "integer"
		}
	case []any:
		hat[true] = "array"
		for i, x := range w {
			gegenSchema(t, fmt.Sprintf("%s[%d]", wo, i), x, schema["items"].(map[string]any), alle)
		}
	case map[string]any:
		hat[true] = "object"
		felder, _ := schema["properties"].(map[string]any)
		for k, x := range w {
			if felder[k] == nil {
				t.Errorf("%s: Feld %q steht nicht in der Beschreibung", wo, k)
				continue
			}
			gegenSchema(t, wo+"."+k, x, felder[k].(map[string]any), alle)
		}
		for _, k := range schema["required"].([]any) {
			if _, da := w[k.(string)]; !da {
				t.Errorf("%s: Feld %q fehlt", wo, k)
			}
		}
	}
	if !enthaelt(typen, hat[true]) {
		t.Errorf("%s: %s statt %v", wo, hat[true], typen)
	}
}

func enthaelt(l []any, w any) bool {
	for _, x := range l {
		if x == w {
			return true
		}
	}
	return false
}

// Jeder Endpunkt antwortet so, wie die ausgelieferte OpenAPI-Datei es beschreibt: bei Erfolg, bei Fehlern und ohne Echtzeit.
func TestAntwortenPassenZurBeschreibung(t *testing.T) {
	e := testGrenzen()
	e.JeMinute, e.TeuerJeMinute, e.ReisenJeStunde = 1000, 1000, 1000
	f, _, h := testAPI(e)
	var d struct {
		Paths map[string]map[string]struct {
			Responses map[string]struct {
				Content map[string]struct{ Schema map[string]any }
			}
		}
		Components struct{ Schemas map[string]any }
	}
	w := frage(h, "/api/v1/openapi.json")
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	n := 0
	pruefe := func(pfad string, status int) {
		t.Helper()
		r, w := httptest.NewRequest("GET", pfad, nil), httptest.NewRecorder()
		n++
		r.Header.Set("X-Forwarded-For", fmt.Sprint("203.0.113.", n)) // nach einer Reise hätte derselbe Besucher Pause
		h.ServeHTTP(w, r)
		if w.Code != status || w.Header().Get("Access-Control-Allow-Origin") != "*" {
			t.Errorf("%s: Status %d statt %d, CORS %q: %s", pfad, w.Code, status, w.Header().Get("Access-Control-Allow-Origin"), w.Body)
			return
		}
		var wert any
		if err := json.Unmarshal(w.Body.Bytes(), &wert); err != nil {
			t.Fatalf("%s: %v", pfad, err)
		}
		ohne, _, _ := strings.Cut(pfad, "?")
		gegenSchema(t, pfad, wert, d.Paths[ohne]["get"].Responses[fmt.Sprint(status)].Content["application/json"].Schema, d.Components.Schemas)
	}
	for _, x := range vertrag.Endpunkte {
		pruefe(x.BeispielPfad(), 200)
		pruefe(x.Pfad()+"?gibtsnicht=1", 400)
	}
	for _, p := range []string{"/suche?text=ICE%20618&art=zug", "/puenktlichkeit?zug=ICE%20618&je=stunde", "/puenktlichkeit?ort=K%C3%B6ln&halt=K%C3%B6ln%20Hbf&linie=re5&je=wochentag", "/aufzuege"} {
		pruefe("/api/v1"+p, 200)
	}
	for _, p := range []string{"/abfahrten?halt=K%C3%B6ln%20Hpf", "/puenktlichkeit?ort=Frankfurt", "/puenktlichkeit?zug=ICE%201", "/puenktlichkeit?bis=2026-10-01", "/fahrt?zug=ICE%209", "/reise?von=A&nach=Nirgendwo"} {
		pruefe("/api/v1"+p, 404)
	}
	for _, p := range []string{"/puenktlichkeit?linie=RE5", "/puenktlichkeit?von=2026-01-01&bis=2026-12-15", "/puenktlichkeit?von=2026-12-15&bis=2026-12-14", "/fahrt", "/reise?von=A&nach=B&ab_stunde=9&bis_stunde=8"} {
		pruefe("/api/v1"+p, 400)
	}
	f.laeuft = true
	pruefe("/api/v1/reise?von=A&nach=C", 202)
	f.fehler = rekonstruktion.ErrNichtBereit
	pruefe("/api/v1/abfahrten?halt=Bonn", 503)
}

// Ein Tippfehler und eine mehrdeutige Angabe nennen, was gemeint sein kann.
func TestFehlerHelfen(t *testing.T) {
	e := testGrenzen()
	e.JeMinute, e.TeuerJeMinute = 100, 100
	_, _, h := testAPI(e)
	for pfad, teile := range map[string][]string{
		"/api/v1/abfahrten?halt=K%C3%B6ln%20Hpf": {"Köln Hpf", "Meintest du „Köln Halt 0“", "/suche?text="},
		"/api/v1/puenktlichkeit?ort=Frankfurt":   {"Frankfurt am Main", "Frankfurt (Oder)"},
		"/api/v1/puenktlichkeit?linie=RE5":       {"2-mal", "National Express", "Bayerische Regiobahn"},
		"/api/v1/abfahrtn":                       {"/api/v1/abfahrten", "https://oepnv.example/api"},
	} {
		w := frage(h, pfad)
		for _, teil := range teile {
			if !strings.Contains(w.Body.String(), teil) {
				t.Errorf("%s: ohne %q: %s", pfad, teil, w.Body)
			}
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/api/v1/suche", nil))
	if w.Code != 405 || w.Header().Get("Allow") == "" || !strings.Contains(w.Body.String(), "nur GET") {
		t.Errorf("POST: %d %s", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("OPTIONS", "/api/v1/suche", nil))
	if w.Code != 204 || w.Header().Get("Access-Control-Allow-Methods") == "" {
		t.Errorf("Anfrage vorab: %d %v", w.Code, w.Header())
	}
}

// Seiten einer Liste schließen lückenlos aneinander an, und die nächste gilt ab demselben Zeitpunkt, nicht ab dem neuen Jetzt.
func TestBlaettern(t *testing.T) {
	e := testGrenzen()
	e.JeMinute = 100
	_, _, h := testAPI(e)
	pfad, gesehen, seiten := "/api/v1/abfahrten?halt=K%C3%B6ln%20Hbf&anzahl=12", []string{}, 0
	for pfad != "" {
		var a vertrag.Abfahrten
		w := frage(h, pfad)
		if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil || w.Code != 200 {
			t.Fatalf("%s: %d %v", pfad, w.Code, err)
		}
		for _, x := range a.Abfahrten {
			gesehen = append(gesehen, x.Fahrt)
		}
		seiten++
		if pfad = ""; a.Weiter != nil {
			pfad = *a.Weiter
			if u, _ := url.Parse(pfad); u.Query().Get("zeit") != "2026-12-16T12:00:00+01:00" {
				t.Fatalf("weiter ohne festen Zeitpunkt: %s", pfad)
			}
		}
	}
	if seiten != 3 || len(gesehen) != 30 || gesehen[29] != "20261216-29" || gesehen[12] != "20261216-12" {
		t.Errorf("%d Seiten, %d Einträge: %v", seiten, len(gesehen), gesehen)
	}
}

// Über der Grenze kommt 429 mit Retry-After. Eine Antwort aus dem Zwischenspeicher zählt nicht als teuer.
func TestGrenzeJeBesucher(t *testing.T) {
	_, zahlen, h := testAPI(testGrenzen()) // 6 je Minute, davon 2 teuer
	a, b := "/api/v1/puenktlichkeit?ort=K%C3%B6ln", "/api/v1/puenktlichkeit?halt=K%C3%B6ln%20Hbf"
	for i, p := range []string{a, a, b, a} {
		if w := frage(h, p); w.Code != 200 {
			t.Fatalf("Frage %d: %d %s", i+1, w.Code, w.Body)
		}
	}
	if len(zahlen.fragen) != 2 {
		t.Errorf("%d Abfragen, erwartet 2 (Zwischenspeicher)", len(zahlen.fragen))
	}
	w := frage(h, "/api/v1/puenktlichkeit?linie=RE5%20%C2%B7%20National%20Express")
	var f vertrag.Fehler
	json.Unmarshal(w.Body.Bytes(), &f)
	if w.Code != 429 || w.Header().Get("Retry-After") != "30" || f.Art != "zu_viele" || !strings.Contains(f.Hilfe, "30 Sekunden") || w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("dritte teure Frage: %d %v %s", w.Code, w.Header(), w.Body)
	}
	frage(h, "/api/v1/suche?text=x")
	if w := frage(h, "/api/v1/suche?text=y"); w.Code != 429 {
		t.Errorf("siebte Frage: %d", w.Code)
	}
}

// Rechnet schon eine teure Frage, wartet die nächste höchstens api.warten und bekommt dann 429, auch von anderen Besuchern.
func TestPlaetzeFuerAlle(t *testing.T) {
	e := testGrenzen()
	e.Gleichzeitig, e.Warten = 2, einstellungen.Dauer(20*time.Millisecond)
	_, zahlen, h := testAPI(e)
	zahlen.belegt, zahlen.beginnt = make(chan struct{}), make(chan struct{}, 1)
	fertig := make(chan int)
	go func() { fertig <- frage(h, "/api/v1/puenktlichkeit?ort=K%C3%B6ln").Code }()
	<-zahlen.beginnt
	r := httptest.NewRequest("GET", "/api/v1/puenktlichkeit?halt=K%C3%B6ln%20Hbf", nil)
	r.Header.Set("X-Forwarded-For", "203.0.113.9")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Errorf("zweite teure Frage zugleich: %d %s", w.Code, w.Body)
	}
	if w := frage(h, "/api/v1/suche?text=x"); w.Code != 200 {
		t.Errorf("eine leichte Frage geht nebenher: %d", w.Code)
	}
	close(zahlen.belegt)
	if s := <-fertig; s != 200 {
		t.Errorf("erste Frage: %d", s)
	}
}

// Eine Reise, die auf ihre Rechnung wartet, belegt keinen Platz: Andere Fragen kommen dran.
func TestReiseWartetOhnePlatz(t *testing.T) {
	f, _, h := testAPI(testGrenzen()) // ein Platz für alle
	f.wartet = make(chan struct{})
	fertig := make(chan int)
	go func() { fertig <- frage(h, "/api/v1/reise?von=A&nach=B").Code }()
	<-f.wartet
	if w := frage(h, "/api/v1/suche?text=x"); w.Code != 200 {
		t.Errorf("Suche neben der wartenden Reise: %d %s", w.Code, w.Body)
	}
	f.wartet <- struct{}{}
	if s := <-fertig; s != 200 {
		t.Errorf("Reise: %d", s)
	}
}

// Abgeschlossene Zeiträume darf ein Zwischenspeicher lange halten, laufende kurz, eine laufende Rechnung nie.
func TestKoepfe(t *testing.T) {
	e := testGrenzen()
	e.JeMinute, e.TeuerJeMinute, e.ReisenJeStunde = 100, 100, 100
	f, _, h := testAPI(e)
	f.laeuft = true
	for pfad, soll := range map[string]string{
		"/api/v1/puenktlichkeit?bis=2026-12-14":          "public, max-age=86400",
		"/api/v1/puenktlichkeit?bis=heute":               "public, max-age=1",
		"/api/v1/abfahrten?halt=x&zeit=2026-12-14T08:00": "public, max-age=86400",
		"/api/v1/reise?von=A&nach=B":                     "no-store",
		"/api/v1/puenktlichkeit?bis=2026-12-15":          "public, max-age=86400",
		"/api/v1/puenktlichkeit":                         "public, max-age=3", // ohne bis: gestern, morgen ein anderer Tag
		"/api/v1/puenktlichkeit?bis=gestern":             "public, max-age=3",
	} {
		if w := frage(h, pfad); !strings.HasPrefix(w.Header().Get("Cache-Control"), soll) {
			t.Errorf("%s: %q, erwartet %q", pfad, w.Header().Get("Cache-Control"), soll)
		}
	}
	if w := frage(h, "/api/v1/reise?von=A&nach=B"); w.Header().Get("Retry-After") != "2" {
		t.Errorf("laufende Reise ohne Retry-After: %v", w.Header())
	}
}

// Ändert sich das Beiwerk, etwa die Namen der Stationen, kommt nichts mehr aus dem Speicher.
func TestBeiwerkEntwertetDenSpeicher(t *testing.T) {
	f, _, h := testAPI(testGrenzen())
	const pfad = "/api/v1/abfahrten?halt=x&zeit=2026-12-14T08:00"
	frage(h, pfad)
	n := f.gefragt
	if frage(h, pfad); f.gefragt != n {
		t.Fatal("die zweite Frage kommt nicht aus dem Speicher")
	}
	f.beiwerk++
	if frage(h, pfad); f.gefragt == n {
		t.Error("die Antwort mit dem alten Beiwerk gilt weiter")
	}
	// Sekunden zählen: Um 8:00:35 ist ein Zug um 8:00 weg
	if frage(h, pfad+":35"); f.ab.Second() != 35 {
		t.Errorf("Abfahrten ab %v", f.ab)
	}
}

// Über Mitternacht liefert kein Zwischenspeicher eine Antwort zu heute, gestern oder jetzt aus: Sie gilt längstens bis dahin, ohne
// Nachfrist, und wird sie erst danach fertig, speichert sie niemand. Fragen mit festem Tag betrifft das nicht.
func TestUeberMitternacht(t *testing.T) {
	mitternacht := time.Date(2026, 12, 17, 0, 0, 0, 0, berlin)
	for name, x := range map[string]struct {
		beginn, danach time.Duration // erste Zeit, die jemand abliest, und alle weiteren, bis Mitternacht
		soll           string
	}{
		"fertig nach Mitternacht": {time.Second, -time.Second, "no-store"},
		"kurz davor":              {4500 * time.Millisecond, 3500 * time.Millisecond, "public, max-age=3, must-revalidate"},
		"im letzten Augenblick":   {time.Second, 500 * time.Millisecond, "no-store"},
	} {
		for _, pfad := range []string{"puenktlichkeit?ort=K%C3%B6ln", "puenktlichkeit?bis=gestern", "fahrt?zug=ICE%20618&tag=heute", "abfahrten?halt=x", "puenktlichkeit?bis=2026-12-14"} {
			e := testGrenzen()
			f, _, h := testAPI(e)
			abgelesen := 0
			f.uhr = func() time.Time {
				if abgelesen++; abgelesen == 1 {
					return mitternacht.Add(-x.beginn)
				}
				return mitternacht.Add(-x.danach)
			}
			w := frage(h, "/api/v1/"+pfad)
			soll := x.soll
			if strings.HasSuffix(pfad, "-14") {
				soll = "public, max-age=86400"
			}
			if cc := w.Header().Get("Cache-Control"); w.Code != 200 || !strings.HasPrefix(cc, soll) || strings.HasSuffix(soll, "must-revalidate") && w.Header().Get("X-Accel-Expires") != "0" {
				t.Errorf("%s, %s: %d %q, erwartet %q", name, pfad, w.Code, cc, soll)
			}
		}
	}
}

// Eine Reise mit Tagen, die sich noch ändern, gilt nur, bis deren Ergebnis veraltet, nicht wieder eine halbe Stunde.
func TestReiseGiltSolangeIhreTage(t *testing.T) {
	mittag := (&testFahrplan{}).Jetzt()
	for soll, bis := range map[string]time.Time{"public, max-age=1800, stale": {}, "public, max-age=300, must-revalidate": mittag.Add(5 * time.Minute), "no-store": mittag.Add(-time.Second)} {
		f, _, h := testAPI(testGrenzen())
		f.bis = bis
		if w := frage(h, "/api/v1/reise?von=A&nach=B"); w.Code != 200 || !strings.HasPrefix(w.Header().Get("Cache-Control"), soll) {
			t.Errorf("gilt bis %v: %d %q, erwartet %q", bis, w.Code, w.Header().Get("Cache-Control"), soll)
		}
	}
}

// Dieselbe Antwort aus dem Zwischenspeicher geht an viele zugleich, ohne dass einer in den Speicher des anderen schreibt (mit -race).
func TestGleicheAntwortZugleich(t *testing.T) {
	e := testGrenzen()
	e.JeMinute = 100
	_, _, h := testAPI(e)
	erste := frage(h, "/api/v1/puenktlichkeit?bis=2026-12-14").Body.String()
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if s := frage(h, "/api/v1/puenktlichkeit?bis=2026-12-14").Body.String(); s != erste || !strings.HasSuffix(s, "}\n") {
				t.Errorf("andere Antwort: %q", s)
			}
		})
	}
	wg.Wait()
}

// /mcp stellt dieselben Fragen im Namen desselben Besuchers: Es zahlt aus demselben Topf wie /api/v1.
func TestMCPTeiltDieGrenzen(t *testing.T) {
	_, _, h := testAPI(testGrenzen()) // 6 je Minute
	ruf := func() string {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"suche","arguments":{"text":"x"}}}`)))
		return w.Body.String()
	}
	for range 5 {
		frage(h, "/api/v1/suche?text=x")
	}
	if a := ruf(); !strings.Contains(a, "Köln Halt 0") || !strings.Contains(a, `"isError":false`) {
		t.Errorf("sechste Frage: %s", a)
	}
	if a := ruf(); !strings.Contains(a, "mehr als 6 Fragen") {
		t.Errorf("siebte Frage: %s", a)
	}
	// auch was kein Werkzeug ruft, kostet den Server Arbeit und zählt; eine lange Nachricht liest er dann nicht mehr
	gelesen := false
	r := httptest.NewRequest("POST", "/mcp", leser(func(b []byte) (int, error) { gelesen = true; return 0, io.EOF }))
	r.ContentLength = 5000
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 429 || w.Header().Get("Retry-After") != "10" || gelesen {
		t.Errorf("ohne freie Frage: %d %v, gelesen %v", w.Code, w.Header(), gelesen)
	}
}

// Im Browser geöffnet erklärt /mcp, wie man es benutzt; die Seite /api daneben bleibt eine Seite.
func TestMCPNebenDerSeite(t *testing.T) {
	_, _, h := testAPI(testGrenzen())
	if w := frage(h, "/mcp"); w.Code != 405 || !strings.Contains(w.Body.String(), "nur mit POST") {
		t.Errorf("GET /mcp: %d %s", w.Code, w.Body)
	}
	if w := frage(h, "/api"); w.Code != 200 || w.Body.String() != "Seite" {
		t.Errorf("GET /api: %d %s", w.Code, w.Body)
	}
}

// Jede Antwort und jede Beschreibung nennt die Lizenz der Daten und nimmt IRIS davon aus; die Beispiele tun es genauso.
func TestLizenzUeberall(t *testing.T) {
	e := testGrenzen()
	e.JeMinute, e.TeuerJeMinute = 1000, 1000
	_, _, h := testAPI(e)
	pruefe := func(wo, text string) {
		t.Helper()
		if !strings.Contains(text, vertrag.Lizenz) || !strings.Contains(text, vertrag.OhneLizenz) {
			t.Errorf("%s ohne Lizenz oder Ausnahme: %s", wo, text)
		}
	}
	for _, x := range vertrag.Endpunkte {
		var ist, beispiel struct{ Nennung string }
		json.Unmarshal(frage(h, x.BeispielPfad()).Body.Bytes(), &ist)
		json.Unmarshal(x.BeispielAntwort(), &beispiel)
		pruefe(x.Name, ist.Nennung)
		if soll := strings.ReplaceAll(ist.Nennung, "oepnv.example", "oepnv.net"); beispiel.Nennung != soll {
			t.Errorf("beispiele/%s.json nennt %q statt %q", x.Name, beispiel.Nennung, soll)
		}
	}
	var d struct{ Info struct{ Description string } }
	json.Unmarshal(frage(h, "/api/v1/openapi.json").Body.Bytes(), &d)
	pruefe("OpenAPI", d.Info.Description)
	pruefe("llms.txt", frage(h, "/llms.txt").Body.String())
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`)))
	pruefe("MCP", w.Body.String())
}

// llms.txt nennt jede Frage mit einem Aufruf, der gilt, auf der Adresse dieser Instanz.
func TestLlms(t *testing.T) {
	_, _, h := testAPI(testGrenzen())
	w := frage(h, "/llms.txt")
	if w.Code != 200 || !strings.HasPrefix(w.Body.String(), "# oepnv.net\n\n> ") || !strings.Contains(w.Body.String(), "(https://oepnv.example/mcp)") || !strings.Contains(w.Body.String(), "Erlaubt sind 6 Fragen") {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	for _, e := range vertrag.Endpunkte {
		if !strings.Contains(w.Body.String(), "("+"https://oepnv.example"+e.BeispielPfad()+")") {
			t.Errorf("ohne %s", e.Name)
		}
	}
}

// Ein unerwarteter Fehler verrät nichts über das Innere.
func TestInternerFehler(t *testing.T) {
	_, zahlen, h := testAPI(testGrenzen())
	zahlen.fehler = errors.New("dial tcp 10.0.0.5:9000")
	if w := frage(h, "/api/v1/puenktlichkeit"); w.Code != 500 || strings.Contains(w.Body.String(), "10.0.0.5") || !strings.Contains(w.Body.String(), `"art":"intern"`) {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

type leser func([]byte) (int, error)

func (l leser) Read(b []byte) (int, error) { return l(b) }

// Wer seine Nachricht nicht zu Ende schickt, verliert die Verbindung nach der Frist, auch wenn er schon abgewiesen ist. Eine
// Antwort darf länger dauern als die Frist.
func TestMCPLesefrist(t *testing.T) {
	davor := mcpLesefrist
	mcpLesefrist = 100 * time.Millisecond
	defer func() { mcpLesefrist = davor }()
	f, _, h := testAPI(testGrenzen())
	srv := httptest.NewServer(h)
	defer srv.Close()

	f.wartet = make(chan struct{})
	fertig := make(chan string)
	go func() {
		a, err := http.Post(srv.URL+"/mcp", "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"reise","arguments":{"von":"A","nach":"B"}}}`))
		if err != nil {
			fertig <- err.Error()
			return
		}
		defer a.Body.Close()
		b, _ := io.ReadAll(a.Body)
		fertig <- string(b)
	}()
	<-f.wartet
	time.Sleep(3 * mcpLesefrist)
	f.wartet <- struct{}{}
	if a := <-fertig; !strings.Contains(a, "07:01") {
		t.Errorf("Antwort nach der Frist: %s", a)
	}

	for i, status := range []string{"408", "408", "408", "408", "408", "408"} { // eine von sechs Fragen ist verbraucht, die letzte hat keine frei
		c, err := net.Dial("tcp", srv.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprint(c, "POST /mcp HTTP/1.1\r\nHost: x\r\nContent-Length: 1000\r\n\r\n{\"json")
		c.SetReadDeadline(time.Now().Add(5 * time.Second))
		b, err := io.ReadAll(c) // endet erst, wenn der Server schließt
		if err != nil || !strings.HasPrefix(string(b), "HTTP/1.1 "+status) {
			t.Errorf("angefangene Nachricht %d: %v %.60s, erwartet %s", i+1, err, b, status)
		}
		c.Close()
	}
}

// Nach einer Reise wartet derselbe Besucher so lange, wie sie rechnete, mindestens 20 Sekunden, höchstens
// 5 Minuten. Ein anderer ist gleich dran.
func TestPauseNachReise(t *testing.T) {
	for dauer, soll := range map[time.Duration]string{time.Second: "20", 90 * time.Second: "90", time.Hour: "300"} {
		e := testGrenzen()
		e.ReisenJeStunde, e.ReiseFrist = 10, einstellungen.Dauer(time.Hour) // die Pause hat ihre eigene Grenze
		f, _, h := testAPI(e)
		f.dauer = dauer
		reise := func(ziel, von string) *httptest.ResponseRecorder {
			r, w := httptest.NewRequest("GET", "/api/v1/reise?von=A&nach="+ziel, nil), httptest.NewRecorder()
			r.Header.Set("X-Forwarded-For", von)
			h.ServeHTTP(w, r)
			return w
		}
		if w := reise("B", "203.0.113.1"); w.Code != 200 {
			t.Fatalf("erste Reise: %d %s", w.Code, w.Body)
		}
		if w := reise("C", "203.0.113.1"); w.Code != 429 || w.Header().Get("Retry-After") != soll {
			t.Errorf("nach %v: %d, Retry-After %q statt %q", dauer, w.Code, w.Header().Get("Retry-After"), soll)
		}
		if w := reise("C", "203.0.113.2"); w.Code != 200 {
			t.Errorf("anderer Besucher: %d %s", w.Code, w.Body)
		}
	}
}

// Die Liste der Gemeinden gilt eine Stunde ab dem Lesen und nur, bis der Zähler des Beiwerks steigt, auch wenn die Datenbank nicht
// antwortet.
func TestGemeindenHoechstensEineStunde(t *testing.T) {
	jetzt, liste, gelesen := time.Date(2026, 12, 16, 12, 0, 0, 0, berlin), []abfrage.Gemeinde{{Name: "Köln"}}, 0
	var fehler error
	f := &testFahrplan{uhr: func() time.Time { return jetzt }}
	a := Neu(einstellungen.Vorgaben().API, "https://oepnv.example", f, &testZahlen{mehrOrte: func() ([]abfrage.Gemeinde, error) { gelesen++; return liste, fehler }}, slog.New(slog.DiscardHandler))
	frage := func(was string, soll, abfragen int) {
		t.Helper()
		o, err := a.alleOrte(context.Background())
		if len(o) != soll || (err != nil) != (soll == 0) || gelesen != abfragen {
			t.Errorf("%s: %d Gemeinden, %v, %d Abfragen", was, len(o), err, gelesen)
		}
	}
	frage("erste", 1, 1)
	liste = append(liste, abfrage.Gemeinde{Name: "Bonn"})
	jetzt = jetzt.Add(59 * time.Minute)
	frage("nach 59 Minuten", 1, 1)
	jetzt = jetzt.Add(time.Minute)
	frage("nach einer Stunde", 2, 2)
	liste = append(liste, abfrage.Gemeinde{Name: "Aachen"})
	f.beiwerk++
	frage("Zähler", 3, 3)
	frage("danach", 3, 3)
	fehler = errors.New("weg")
	f.beiwerk++
	jetzt = jetzt.Add(58 * time.Minute)
	frage("Datenbank weg", 3, 4)
	jetzt = jetzt.Add(time.Minute)
	frage("fünf Minuten lang kein neuer Versuch", 3, 4)
	jetzt = jetzt.Add(time.Minute)
	frage("Datenbank weg, eine Stunde alt", 0, 5)
}
