package rekonstruktion

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestGeo(t *testing.T) {
	p := testPlan(t)
	var anfrage string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		anfrage = r.URL.RawQuery + " " + r.UserAgent()
		switch r.URL.Query().Get("q") {
		case "Kassel Hbf":
			w.Write([]byte(`{"features":[{"geometry":{"coordinates":[9.4891,51.3184]},"properties":{"name":"Kassel Hauptbahnhof","street":"Rainer-Dierichs-Platz","housenumber":"1","postcode":"34117","city":"Kassel"}}]}`))
		case "kaputt":
			w.WriteHeader(http.StatusBadGateway)
		default:
			w.Write([]byte(`{"features":[]}`))
		}
	}))
	defer srv.Close()
	g := NeueGeo(srv.URL, "lang=de&limit=1", "test/1", time.Second)
	ctx := context.Background()
	o, err := g.Finde(ctx, "Kassel Hbf", p, nil)
	if err != nil || o.Lat != 51.3184 || o.Name != "Kassel Hauptbahnhof, Rainer-Dierichs-Platz 1, 34117 Kassel" || !strings.Contains(anfrage, "lang=de") || !strings.HasSuffix(anfrage, "test/1") {
		t.Fatalf("Photon: %+v %v %q", o, err, anfrage)
	}
	if o, err := g.Finde(ctx, "51.1, 13.2", p, nil); err != nil || o.Lon != 13.2 || o.Herkunft != "koordinate" {
		t.Fatalf("Koordinate: %+v %v", o, err)
	}
	if o, err := g.Finde(ctx, "halt:B1", p, nil); err != nil || o.Halt != p.HaltNach["B1"] || o.Name != "Bahnhof Gleis 1" {
		t.Fatalf("Halt: %+v %v", o, err)
	}
	for text, teil := range map[string]string{"halt:XX": "kennen wir nicht", "95,10": "außerhalb", "Nirgendwo": "kennen wir nicht", "kaputt": "antwortet gerade nicht", "": "Ort fehlt"} {
		if _, err := g.Finde(ctx, text, p, nil); err == nil || !strings.Contains(err.Error(), teil) {
			t.Errorf("%q: %v", text, err)
		}
	}
}

func TestSucheHalt(t *testing.T) {
	p := testPlan(t)
	n := NeuesNetz(p, testEinstellungen())
	for text, id := range map[string]string{"Christusplatz": "C", "christ": "C", "Bahnhof Gleis 2": "B2", "Dorf Bf": "D", "Ecke": "E", "Anfang": "A"} { // A ist Halt 0
		if h, ok := n.SucheHalt(text); !ok || p.Halte[h].ID != id {
			t.Errorf("%q: %v %v", text, h, ok)
		}
	}
	if h, ok := n.SucheHalt("Bahnhof"); ok {
		t.Errorf("nur Bahnhof ist zu unbestimmt: %v", p.Halte[h].ID)
	}
	if _, ok := n.SucheHalt("Zoo"); ok {
		t.Error("Zoo gibt es nicht")
	}
	// jedes Wort kostet einen Vergleich mit jedem Halt; so lang wie der längste Name samt Gemeinde darf die Eingabe sein
	if _, ok := n.SucheHalt(strings.Repeat("c ", hoechstensWoerter)); !ok {
		t.Errorf("%d Wörter sind erlaubt", hoechstensWoerter)
	}
	if h, ok := n.SucheHalt(strings.Repeat("c ", hoechstensWoerter+1)); ok {
		t.Errorf("mehr als %d Wörter: gefunden %s", hoechstensWoerter, p.Halte[h].ID)
	}
	// ein Halt, der genau so heißt, gilt auch mit Komma oder Ziffer (#138)
	p.Halte[p.HaltNach["D"]].Name = "Düren, Bf"
	n = NeuesNetz(p, testEinstellungen())
	for text, id := range map[string]string{"Düren, Bf": "D", "dueren, bahnhof": "D", "Bahnhof Gleis 2": "B2"} {
		if o, err := NeueGeo("http://127.0.0.1:1", "", "test", time.Second).Finde(context.Background(), text, p, n.SucheHalt); err != nil || p.Halte[o.Halt].ID != id {
			t.Errorf("%q: %+v %v, erwartet %s", text, o, err, id)
		}
	}
	// Namenssuche vor Photon, Adressen mit Ziffern gehen an Photon
	g := NeueGeo("http://127.0.0.1:1", "", "test", time.Second)
	if o, err := g.Finde(context.Background(), "Christusplatz", p, n.SucheHalt); err != nil || o.Herkunft != "haltestelle" || o.Name != "Christusplatz" {
		t.Fatalf("Namenssuche: %+v %v", o, err)
	}
	if _, err := g.Finde(context.Background(), "Christusplatz 3", p, n.SucheHalt); err == nil || !strings.Contains(err.Error(), "antwortet gerade nicht") {
		t.Fatalf("Adresse geht an Photon: %v", err)
	}
}

func TestSucheHauptbahnhof(t *testing.T) {
	p := testPlan(t)
	p.Halte = append(p.Halte, Halt{ID: "PC", Name: "Potsdam, Charlottenhof Bhf", Lat: 52.39, Lon: 13.03, Station: -1}, Halt{ID: "PH", Name: "S Potsdam Hauptbahnhof", Lat: 52.39, Lon: 13.06, Station: -1})
	p.FuegeFahrt(Fahrt{ID: "FP", Linie: 0, Kalender: 0}, []int32{7, 8}, []uint32{1, 2}, []int32{uhr(9, 0), uhr(9, 5)}, []int32{uhr(9, 0), uhr(9, 5)})
	n := NeuesNetz(p, testEinstellungen())
	for text, id := range map[string]string{"Potsdam Hbf": "PH", "Potsdam Hauptbahnhof": "PH", "Charlottenhof Bhf": "PC", "Potsdam Charlottenhof": "PC"} {
		if h, ok := n.SucheHalt(text); !ok || p.Halte[h].ID != id {
			t.Errorf("%q → %v", text, p.Halte[h].ID)
		}
	}
}

// „Köln H“ meint den Hauptbahnhof, auch wenn am Heumarkt mehr fährt: in der Suche nach Start und Ziel und in der der Karte.
// Wer weitertippt, findet den Heumarkt.
func TestSucheAngefangenerHauptbahnhof(t *testing.T) {
	p := testPlan(t)
	n0 := int32(len(p.Halte))
	p.Halte = append(p.Halte, Halt{ID: "KM", Name: "Köln Heumarkt", Lat: 50.936, Lon: 6.961, Station: -1}, Halt{ID: "KH", Name: "Köln Hbf", Lat: 50.943, Lon: 6.959, Station: -1})
	p.FuegeFahrt(Fahrt{ID: "RE9", Linie: 0, Kalender: 0}, []int32{n0 + 1, 4}, []uint32{1, 2}, []int32{uhr(9, 0), uhr(9, 5)}, []int32{uhr(9, 0), uhr(9, 5)})
	for i := range 20 {
		ab := uhr(9, i)
		p.FuegeFahrt(Fahrt{ID: fmt.Sprint("Bus", i), Linie: 3, Kalender: 0}, []int32{n0, 4}, []uint32{1, 2}, []int32{ab, ab + 300}, []int32{ab, ab + 300})
	}
	a := &Auskunft{e: testEinstellungen(), p: p, n: NeuesNetz(p, testEinstellungen())}
	for text, id := range map[string]string{"koeln h": "KH", "Köln": "KH", "Köln Heu": "KM"} {
		if h, ok := a.n.SucheHalt(text); !ok || p.Halte[h].ID != id {
			t.Errorf("Reise %q → %q, erwartet %s", text, p.Halte[h].Name, id)
		}
		aus := &KartenTreffer{}
		a.sucheKartenHalte(p, a.n, woerter(text), aus, 6)
		if len(aus.Halte) == 0 || aus.Halte[0].ID != id {
			t.Errorf("Karte %q → %+v, erwartet zuerst %s", text, aus.Halte, id)
		}
	}
}

// Der VVS nennt den Stuttgarter Hauptbahnhof nur „Hauptbahnhof“. Mit den Gemeinden findet „Stuttgart Hbf“ ihn statt
// „Stadtwerke Stuttgart“; die Stadt im Namen gilt weiter vor der Gemeinde.
func TestSucheHaltMitGemeinde(t *testing.T) {
	p := testPlan(t)
	n0 := len(p.Halte)
	p.Halte = append(p.Halte, Halt{ID: "SH", Name: "Hauptbahnhof", Lat: 48.785, Lon: 9.183, Station: -1},
		Halt{ID: "SW", Name: "Stadtwerke Stuttgart", Lat: 48.767, Lon: 9.249, Station: -1},
		Halt{ID: "UH", Name: "Ulm Hauptbahnhof", Lat: 48.399, Lon: 9.983, Station: -1},
		Halt{ID: "UK", Name: "Hauptbahnhof (A.-Klett-Platz)", Lat: 48.783, Lon: 9.181, Station: -1})
	p.FuegeFahrt(Fahrt{ID: "RE5", Linie: 0, Kalender: 0}, []int32{int32(n0), int32(n0 + 2)}, []uint32{1, 2}, []int32{uhr(9, 0), uhr(10, 0)}, []int32{uhr(9, 0), uhr(10, 0)})
	p.FuegeFahrt(Fahrt{ID: "Bus", Linie: 3, Kalender: 0}, []int32{int32(n0 + 1), int32(n0 + 3)}, []uint32{1, 2}, []int32{uhr(9, 0), uhr(9, 20)}, []int32{uhr(9, 0), uhr(9, 20)})
	n := NeuesNetz(p, testEinstellungen())
	if h, _ := n.SucheHalt("Stuttgart Hbf"); p.Halte[h].ID != "SW" {
		t.Fatalf("ohne Gemeinden nur nach Namen: %q", p.Halte[h].Name)
	}
	n.gemeinde = func(lat, lon float64) (string, bool) {
		if lat > 48.7 && lat < 48.9 {
			return "Stuttgart", true
		}
		return "Ulm", true
	}
	for text, id := range map[string]string{"Stuttgart Hbf": "SH", "Stuttgart Hauptbahnhof": "SH", "ULM HBF": "UH", "Stuttgart": "SH", "Ulm Hbf": "UH", "Ulm": "UH",
		"Stadtwerke Stuttgart": "SW", "Stadtwerke": "SW", "Christusplatz": "C"} {
		if h, ok := n.SucheHalt(text); !ok || p.Halte[h].ID != id {
			t.Errorf("%q → %q, erwartet %s", text, p.Halte[h].Name, id)
		}
	}
}

// Ein Name, der kein Halt ist, führt nur zu einem Ort, den man damit meinen kann: im Land, kein Laden, mit jedem Wort.
// „xyz“ war ein Friseur in Belgien. Adressen mit Hausnummer oder Komma gelten überall.
func TestGeoWeistUnsinnAb(t *testing.T) {
	treffer := map[string]string{
		"xyz":                 `"osm_key":"shop","name":"XYZ","city":"Arel","countrycode":"BE"`,
		"xyz robotics":        `"osm_key":"office","name":"XYZ Robotics","city":"Neuss","countrycode":"DE"`,
		"Arel":                `"osm_key":"place","name":"Arel","countrycode":"BE"`,
		"Koelner Zoo":         `"osm_key":"tourism","name":"Kölner Zoo","city":"Köln","countrycode":"DE"`,
		"qwertz asdf":         `"osm_key":"place","name":"Qwertz","countrycode":"DE"`,
		"Avenue de la Gare 5": `"osm_key":"place","name":"Avenue de la Gare 5","countrycode":"BE"`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"features":[{"geometry":{"coordinates":[6.9,50.9]},"properties":{` + treffer[r.URL.Query().Get("q")] + `}}]}`))
	}))
	defer srv.Close()
	g := NeueGeo(srv.URL, "", "test", time.Second)
	g.Laender = []string{"DE"}
	for text, gilt := range map[string]bool{"xyz": false, "xyz robotics": false, "Arel": false, "Koelner Zoo": true, "qwertz asdf": false, "Avenue de la Gare 5": true} {
		if o, err := g.Finde(context.Background(), text, testPlan(t), nil); (err == nil) != gilt {
			t.Errorf("%q: %+v %v, erwartet gefunden=%v", text, o, err, gilt)
		}
	}
}

// „Frankfurt“ ist Frankfurt am Main, auch wenn beide Bahnhöfe gleich heißen: dort fahren die meisten; die Antwort nennt, wohin sie auflöste, und
// Frankfurt (Oder) als andere Möglichkeit. Mit „Oder“ ist es eindeutig.
func TestReiseNenntMehrdeutigeStadt(t *testing.T) {
	p := testPlan(t)
	n0 := int32(len(p.Halte))
	p.Halte = append(p.Halte, Halt{ID: "FO", Name: "Frankfurt (Oder), Bahnhof", Lat: 52.336, Lon: 14.546, Station: -1},
		Halt{ID: "FM", Name: "Frankfurt (Main) Bahnhof", Lat: 50.107, Lon: 8.663, Station: -1},
		Halt{ID: "FS", Name: "Frankfurt (Main) Süd", Lat: 50.099, Lon: 8.686, Station: -1})
	fahrt := func(id string, a, b int32) {
		z := []int32{uhr(9, 0), uhr(9, 5)}
		p.FuegeFahrt(Fahrt{ID: id, Linie: 0, Kalender: 0}, []int32{a, b}, []uint32{1, 2}, z, z)
	}
	fahrt("O1", n0, 0)
	for _, id := range []string{"M1", "M2", "M3"} {
		fahrt(id, n0+1, n0+2)
	}
	p.Indexe(make([]uint64, len(p.Fahrten)))
	a, err := NeueAuskunft(testEinstellungen(), &testQuelle{p: p}, NeueGeo("http://127.0.0.1:1", "", "test", time.Second), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 8, 15), 0) }
	a.MitGemeinden(func(lat, lon float64) string {
		switch {
		case lat < 51:
			return "Frankfurt am Main"
		case lon > 14:
			return "Frankfurt (Oder)"
		}
		return "Anderswo"
	})
	if err := a.Aktualisiere(context.Background()); err != nil {
		t.Fatal(err)
	}
	ant, err := a.Reise(context.Background(), "Frankfurt", "halt:A", time.Unix(zeit(p, 8, 30), 0))
	if err != nil {
		t.Fatal(err)
	}
	if v := ant.Von; v.Name != "Frankfurt (Main) Bahnhof" || v.Gemeinde != "Frankfurt am Main" || len(v.Auch) != 1 || v.Auch[0] != (OrtWahl{"halt:FO", "Frankfurt (Oder), Bahnhof", "Frankfurt (Oder)"}) {
		t.Errorf("Frankfurt: %+v", v)
	}
	if ant.Nach.Gemeinde != "Anderswo" || ant.Nach.Auch != nil {
		t.Errorf("Ziel: %+v", ant.Nach)
	}
	ant, err = a.Reise(context.Background(), "frankfurt oder", "halt:A", time.Unix(zeit(p, 8, 30), 0))
	if err != nil || ant.Von.Name != "Frankfurt (Oder), Bahnhof" || ant.Von.Auch != nil {
		t.Errorf("Frankfurt Oder: %+v %v", ant, err)
	}
	if _, err := a.Reise(context.Background(), "Frankfurt", "halt:FM", time.Unix(zeit(p, 8, 30), 0)); err == nil || !strings.Contains(err.Error(), "derselbe Halt") {
		t.Errorf("Start gleich Ziel: %v", err)
	}
}
