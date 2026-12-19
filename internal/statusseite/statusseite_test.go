package statusseite

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// prometheusAttrappe antwortet wie Prometheus: werte bestimmt je Teil eines Ausdrucks die Reihen. Bereiche bekommen
// zu jedem Schritt denselben Wert.
func prometheusAttrappe(t *testing.T, werte func(ausdruck string, zeit int64) []map[string]any) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		q := r.Form.Get("query")
		var zeiten []int64
		art := "vector"
		if strings.HasSuffix(r.URL.Path, "query_range") {
			art = "matrix"
			von, _ := strconv.ParseInt(r.Form.Get("start"), 10, 64)
			bis, _ := strconv.ParseInt(r.Form.Get("end"), 10, 64)
			schritt, _ := strconv.ParseInt(r.Form.Get("step"), 10, 64)
			for z := von; z <= bis; z += schritt {
				zeiten = append(zeiten, z)
			}
		} else {
			z, _ := strconv.ParseInt(r.Form.Get("time"), 10, 64)
			zeiten = []int64{z}
		}
		reihen := map[string]map[string]any{}
		var ergebnis []map[string]any
		for _, z := range zeiten {
			for _, r := range werte(q, z) {
				labels := r["labels"].(map[string]string)
				schluessel := fmt.Sprint(labels)
				punkt := []any{float64(z), fmt.Sprint(r["wert"])}
				if art == "vector" {
					ergebnis = append(ergebnis, map[string]any{"metric": labels, "value": punkt})
					continue
				}
				if reihen[schluessel] == nil {
					reihen[schluessel] = map[string]any{"metric": labels, "values": []any{}}
					ergebnis = append(ergebnis, reihen[schluessel])
				}
				reihen[schluessel]["values"] = append(reihen[schluessel]["values"].([]any), punkt)
			}
		}
		if ergebnis == nil {
			ergebnis = []map[string]any{}
		}
		json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{"resultType": art, "result": ergebnis}})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// stapel liefert die Messwerte eines Stapels, in dem die Prüfung der Seite probe ergibt und die Quelle vbb_rt seit
// vbbAlter Sekunden nichts geliefert hat; alles andere läuft.
func stapel(probe float64, vbbAlter int64) func(string, int64) []map[string]any {
	return func(q string, z int64) []map[string]any {
		reihe := func(wert any, labels ...string) map[string]any {
			l := map[string]string{}
			for i := 0; i+1 < len(labels); i += 2 {
				l[labels[i]] = labels[i+1]
			}
			return map[string]any{"labels": l, "wert": wert}
		}
		quellen := func(vbb, andere int64) []map[string]any {
			return []map[string]any{reihe(vbb, "quelle", "vbb_rt"), reihe(andere, "quelle", "iris")}
		}
		switch {
		case strings.Contains(q, "quantile_over_time"):
			return []map[string]any{reihe(15, "quelle", "vbb_rt"), reihe(5, "quelle", "iris")}
		case strings.Contains(q, "probe_success"):
			return []map[string]any{reihe(probe)}
		case strings.Contains(q, "up{"):
			return []map[string]any{reihe(1, "job", "sammler"), reihe(1, "job", "verarbeiter"), reihe(1, "job", "auskunft")}
		case strings.Contains(q, "verarbeitet_fehler"):
			return []map[string]any{reihe(0, "quelle", "vbb_rt"), reihe(0, "quelle", "iris")}
		case strings.Contains(q, "{__name__=~"), strings.Contains(q, "letzter_erfolg"), strings.Contains(q, "letzte_zeit"), strings.Contains(q, "daten_stand"):
			return quellen(z-vbbAlter, z-10)
		}
		return nil
	}
}

func starteDienst(t *testing.T, werte func(string, int64) []map[string]any) http.Handler {
	t.Helper()
	srv := prometheusAttrappe(t, werte)
	d := Neu(Optionen{Prometheus: &Prometheus{Adresse: srv.URL}, Stapel: "live", Ort: time.UTC, Tage: 3,
		Takt: time.Hour, VerlaufTakt: time.Hour, Grenzen: StandardGrenzen(), Log: nil})
	ctx := context.Background()
	d.leseGrenzen(ctx)
	d.leseJetzt(ctx)
	jetzt := time.Now().Truncate(Schritt)
	if err := d.leseVerlauf(ctx, jetzt.Add(-2*time.Hour), jetzt); err != nil {
		t.Fatal(err)
	}
	d.baue()
	ordner := t.TempDir()
	os.WriteFile(filepath.Join(ordner, "index.html"), []byte("<!doctype html><title>Status</title><!--stand--><div id=app></div>"), 0o644)
	h, err := d.Handler(ordner)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func hole(t *testing.T, h http.Handler, pfad string) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, pfad, nil))
	inhalt, _ := io.ReadAll(rec.Body)
	return rec.Code, string(inhalt)
}

// standAusSeite liest das JSON, das der Dienst in die Seite setzt; daraus zeichnet sie.
func standAusSeite(t *testing.T, html string) antwortJSON {
	t.Helper()
	_, rest, ok := strings.Cut(html, `<script id="stand" type="application/json">`)
	inhalt, _, ok2 := strings.Cut(rest, "</script>")
	if !ok || !ok2 {
		t.Fatalf("Seite ohne Stand: %s", html)
	}
	var a antwortJSON
	if err := json.Unmarshal([]byte(inhalt), &a); err != nil {
		t.Fatal(err)
	}
	return a
}

func teil(a antwortJSON, schluessel string) teilJSON {
	for _, t := range a.Teile {
		if t.Schluessel == schluessel {
			return t
		}
	}
	return teilJSON{}
}

func TestSeiteMeldetAusfallAusMesswert(t *testing.T) {
	// Die Prüfung von https://oepnv.net/ schlägt fehl: Die Seite muss den Teil als ausgefallen zeigen, mit Störung
	code, html := hole(t, starteDienst(t, stapel(0, 30)), "/")
	if code != http.StatusOK {
		t.Fatalf("Status %d", code)
	}
	a := standAusSeite(t, html)
	if s := teil(a, "seite"); s.Zustand != Ausfall || s.Satz != "oepnv.net antwortet nicht." {
		t.Errorf("Teil Seite = %q (%q), erwartet ausfall", s.Zustand, s.Satz)
	}
	if a.Gesamt != Ausfall {
		t.Errorf("gesamt = %q, erwartet ausfall", a.Gesamt)
	}
	if len(a.Vorfaelle) == 0 || a.Vorfaelle[0].Teil != "seite" || a.Vorfaelle[0].Ende != "" || !a.Vorfaelle[0].Ausfall {
		t.Errorf("erwartet eine andauernde Störung der Seite, bekommen %+v", a.Vorfaelle)
	}

	// Gegenprobe: dieselben Werte mit gelungener Prüfung sind gut
	_, html = hole(t, starteDienst(t, stapel(1, 30)), "/")
	if a := standAusSeite(t, html); teil(a, "seite").Zustand != Gut || a.Gesamt != Gut || len(a.Vorfaelle) != 0 {
		t.Errorf("gesund: seite %q, gesamt %q, Störungen %+v", teil(a, "seite").Zustand, a.Gesamt, a.Vorfaelle)
	}
}

func TestQuelleOhneAbrufIstGestoert(t *testing.T) {
	// vbb_rt kommt etwa alle 30 s (Median des Alters 15 s), seit einer Stunde kam nichts: über der Mindestgrenze
	_, inhalt := hole(t, starteDienst(t, stapel(1, 3600)), "/status.json")
	var a antwortJSON
	json.Unmarshal([]byte(inhalt), &a)
	auf := teil(a, "aufzeichnung")
	if auf.Zustand != Gestoert || len(auf.Betroffen) != 1 || auf.Betroffen[0] != "Echtzeit VBB" {
		t.Fatalf("Aufzeichnung = %q, betroffen %v", auf.Zustand, auf.Betroffen)
	}
	if auf.Satz != "1 von 2 Quellen kommen gerade nicht an." {
		t.Errorf("Satz = %q", auf.Satz)
	}
	// Die Antwort nennt keine internen Namen
	for _, intern := range []string{"vbb_rt", "fahrtenschreiber", "prometheus", "sammler", "stack"} {
		if strings.Contains(strings.ToLower(inhalt), intern) {
			t.Errorf("Antwort enthält %q", intern)
		}
	}
}

// Ein Dienst, der kurz nach jedem Start abstürzt, ist für Prometheus meist erreichbar und meldet keinen Fehler; seine
// Starts machen den Teil trotzdem zum Ausfall.
func TestNeustartsMachenAusfall(t *testing.T) {
	jetzt := int64(1797700000)
	m := Messung{Zeit: jetzt, Oben: map[string]float64{"verarbeiter": 1}, Verarbeitet: map[string]float64{"vbb_rt": float64(jetzt - 30)},
		Gesammelt: map[string]float64{"vbb_rt": float64(jetzt - 20)}, Fehler: map[string]float64{}, Neustarts: map[string]float64{"verarbeiter": 2}}
	if z := Bewerte(m, StandardGrenzen())[Verarbeitung].Zustand; z != Gut {
		t.Fatalf("zwei Starts in 30 Minuten: %q, erwartet gut", z)
	}
	m.Neustarts["verarbeiter"] = 3
	if z := Bewerte(m, StandardGrenzen())[Verarbeitung].Zustand; z != Ausfall {
		t.Fatalf("drei Starts in 30 Minuten: %q, erwartet ausfall", z)
	}
}

func TestTageUndVorfaelle(t *testing.T) {
	v := NeuerVerlauf()
	tag := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	befunde := map[int64][anzahlTeile]Befund{}
	for i := range 24 { // 10:00 bis 11:55, von 10:30 bis 10:45 fehlt vbb_rt, danach eine Probe ohne Messwerte
		var b [anzahlTeile]Befund
		for teil := range anzahlTeile {
			b[teil] = Befund{Zustand: Gut}
		}
		switch {
		case i >= 6 && i < 9:
			b[Aufzeichnung] = Befund{Zustand: Gestoert, Betroffen: []string{"vbb_rt"}}
		case i == 9:
			b[Aufzeichnung] = Befund{Zustand: Unbekannt}
		}
		befunde[tag.Add(time.Duration(i)*Schritt).Unix()] = b
	}
	v.Setze(befunde, 0)
	tage := v.Tage(tag, time.UTC, 2)
	heute := tage[Aufzeichnung][1]
	if heute.Tag != "2026-12-16" || heute.Gemessen != 115 || heute.Gestoert != 15 || heute.Stufe != "zaeh" {
		t.Errorf("Tag = %+v", heute)
	}
	if gestern := tage[Aufzeichnung][0]; gestern.Gemessen != 0 || gestern.Stufe != "" {
		t.Errorf("Tag ohne Messung = %+v", gestern)
	}
	vs := v.Vorfaelle()
	if len(vs) != 1 {
		t.Fatalf("Vorfälle = %+v", vs)
	}
	if f := vs[0]; f.Teil != Aufzeichnung || f.Beginn != tag.Add(30*time.Minute).Unix() || f.Ende != tag.Add(50*time.Minute).Unix() ||
		f.Ausfall || len(f.Betroffen) != 1 {
		t.Errorf("Vorfall = %+v", f)
	}
}
