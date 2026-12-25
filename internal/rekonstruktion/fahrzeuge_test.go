package rekonstruktion

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/gleise"
)

// fahrzeugAuskunft ist die Test-Auskunft mit einer Streckendatei pfad (leer: keine, alle Wege Luftlinie) und jetzt um h:m.
func fahrzeugAuskunft(t *testing.T, pfad string, h, m int) *Auskunft {
	t.Helper()
	p := testPlan(t)
	e := testEinstellungen()
	e.KarteStreckenDatei, e.KarteStrassenDatei = pfad, ""
	a, err := NeueAuskunft(e, &testQuelle{p: p}, NeueGeo("http://127.0.0.1:1", "", "test", time.Second), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	a.jetzt = func() time.Time { return time.Unix(zeit(p, h, m), 0) }
	if err := a.Aktualisiere(context.Background()); err != nil {
		t.Fatal(err)
	}
	return a
}

// fuegeEchtzeit meldet für Fahrt f an allen Halten an/ab Sekunden Verspätung, gemeldet um 8:05.
func fuegeEchtzeit(t *testing.T, a *Auskunft, f int32, an, ab int64, fahrtStatus uint8) {
	t.Helper()
	p := a.p
	z, err := a.tag(context.Background(), p, testTag)
	if err != nil {
		t.Fatal(err)
	}
	s, e := p.Positionen(f)
	n := int(e - s)
	seq, ts, ans, abs, hst, fst := make([]uint32, n), make([]uint32, n), make([]int64, n), make([]int64, n), make([]uint8, n), make([]uint8, n)
	for i := range n {
		seq[i], ts[i] = p.Seq[s+int32(i)], uint32(zeit(p, 8, 5))
		ans[i] = zeit(p, 0, 0) + int64(p.An[s+int32(i)]) + an
		abs[i] = zeit(p, 0, 0) + int64(p.Ab[s+int32(i)]) + ab
		fst[i] = fahrtStatus
	}
	z.Fuege(p, "rt", f, seq, ts, ans, abs, hst, fst)
}

func findeFahrzeug(x *fahrzeugStand, fahrt int32) *fahrzeug {
	for i := range x.fz {
		if x.fz[i].fahrt == fahrt {
			return &x.fz[i]
		}
	}
	return nil
}

func stand(t *testing.T, a *Auskunft, h, m, s int) *fahrzeugStand {
	t.Helper()
	x, err := a.fahrzeugStand(context.Background(), time.Unix(zeit(a.p, h, m)+int64(s), 0))
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func nahe(a, b float64) bool { return math.Abs(a-b) < 1e-4 }

// F1 (RE1) fährt laut Plan B 8:10 → C 8:30; mit 3 min Verspätung um 8:15 ein Zehntel des Wegs (8:13 → 8:33), ohne sie
// ein Viertel.
func TestFahrzeugZwischenZweiHaltenMitVerspaetung(t *testing.T) {
	a := fahrzeugAuskunft(t, "", 8, 15)
	fuegeEchtzeit(t, a, 0, 180, 180, 0)
	x := stand(t, a, 8, 15, 0)
	f := findeFahrzeug(x, 0)
	if f == nil {
		t.Fatal("F1 fährt um 8:15 und fehlt im Stand")
	}
	b := f.beine[0]
	if !f.echtzeit || f.verspaetung != 180 || b.ab != zeit(a.p, 8, 13) || b.an != zeit(a.p, 8, 33) || b.anSoll != zeit(a.p, 8, 30) {
		t.Fatalf("F1: echtzeit %v, verspätung %d, Abschnitt %+v", f.echtzeit, f.verspaetung, b)
	}
	if !nahe(f.lat, 52.11) || !nahe(f.lon, 13.0) {
		t.Fatalf("F1 um 8:15 bei Breite 52,11 (ein Zehntel von B nach C) erwartet, ist %.5f, %.5f", f.lat, f.lon)
	}
	if !f.ende || len(f.beine) != 1 {
		t.Fatalf("F1 endet in C: ende %v, %d Abschnitte", f.ende, len(f.beine))
	}
}

// Steht F1 in B (Ankunft 8:13, Abfahrt 8:15), bleibt sie dort und meldet die Verspätung der Abfahrt.
func TestFahrzeugHaeltAmBahnhof(t *testing.T) {
	a := fahrzeugAuskunft(t, "", 8, 14)
	fuegeEchtzeit(t, a, 0, 180, 300, 0)
	x := stand(t, a, 8, 14, 0)
	f := findeFahrzeug(x, 0)
	if f == nil {
		t.Fatal("F1 steht um 8:14 in B und fehlt im Stand")
	}
	b := f.beine[0]
	if b.ab != zeit(a.p, 8, 15) || f.verspaetung != 300 {
		t.Fatalf("F1: nächste Abfahrt 8:15 mit 5 min erwartet: %+v, verspätung %d", b, f.verspaetung)
	}
	if !nahe(f.lat, 52.1) || !nahe(f.lon, 13.0) {
		t.Fatalf("F1 hält um 8:14 in B (52,1; 13,0), ist %.5f, %.5f", f.lat, f.lon)
	}
}

// F2 hat keine Echtzeit: Lage nach Plan, ohne Verspätung, als solche markiert.
func TestFahrzeugOhneEchtzeit(t *testing.T) {
	a := fahrzeugAuskunft(t, "", 8, 20)
	x := stand(t, a, 8, 20, 0)
	f := findeFahrzeug(x, 1)
	if f == nil {
		t.Fatal("F2 fährt um 8:20 nach Plan und fehlt im Stand")
	}
	if f.echtzeit || f.beine[0].ab != f.beine[0].abSoll {
		t.Fatalf("F2 ohne Echtzeit: %+v", f)
	}
	if want := 52.1001 + 0.2*(52.3-52.1001); !nahe(f.lat, want) {
		t.Fatalf("F2 um 8:20 bei einem Fünftel von B2 nach D (%.5f) erwartet, ist %.5f", want, f.lat)
	}
	var d FahrzeugDetail
	frage(t, a, "/karte/fahrzeug?id="+a.p.fahrzeugID(testTag, 1), &d)
	if d.Verspaetung != nil || d.Echtzeit {
		t.Fatalf("Detail F2 ohne Echtzeit: verspätung %v", d.Verspaetung)
	}
}

// Eine ausgefallene Fahrt fehlt; vor ihrer Abfahrt und nach ihrer Ankunft fehlt eine Fahrt auch.
func TestFahrzeugAusgefallenUndAusserhalb(t *testing.T) {
	a := fahrzeugAuskunft(t, "", 8, 15)
	fuegeEchtzeit(t, a, 0, 0, 0, 3)
	x := stand(t, a, 8, 15, 0)
	if f := findeFahrzeug(x, 0); f != nil {
		t.Fatalf("F1 ist ausgefallen und darf nicht fahren: %+v", f)
	}
	if findeFahrzeug(x, 1) == nil {
		t.Fatal("F2 fährt ab 8:15 und fehlt")
	}
	if findeFahrzeug(x, 6) != nil || findeFahrzeug(x, 4) == nil {
		t.Fatal("F7 fährt erst um 8:35 und fehlt um 8:15, F5 (8:05 bis 8:20) fährt")
	}
	if findeFahrzeug(stand(t, a, 8, 20, 0), 4) != nil {
		t.Fatal("F5 ist um 8:20 angekommen und fehlt dann")
	}
	if findeFahrzeug(stand(t, a, 8, 34, 45), 6) == nil {
		t.Fatal("F7 fährt um 8:35 los und steht im Stand 8:34:30 (innerhalb eines Takts) schon da")
	}
}

// Kacheln: in Zoom 10 alle Fahrzeuge einzeln, in Zoom 5 nur Züge, den Bus als Zahl der Zelle; eine andere Kachel ist leer.
func TestFahrzeugKacheln(t *testing.T) {
	a := fahrzeugAuskunft(t, "", 8, 31)
	kachel := func(z int) (int, int) { return kachelXY(z, 52.2, 13.0) }
	var k10, k5, leer fzKachelAus
	// die Fahrzeuge liegen zwischen Breite 52,1 und 52,3: alle Kacheln dazwischen, nach id zusammengeführt
	x10, y10 := kachel(10)
	_, yNord := kachelXY(10, 52.3, 13.0)
	_, ySued := kachelXY(10, 52.1, 13.0)
	gesehen := map[string]bool{}
	k10.Wege, k10.Halte = map[string]fzWegAus{}, map[string]fzHaltAus{}
	for y := yNord; y <= ySued; y++ {
		var k fzKachelAus
		frage(t, a, fmt.Sprintf("/karte/fahrzeuge/10/%d/%d", x10, y), &k)
		for _, f := range k.Fahrzeuge {
			if gesehen[f.ID] {
				t.Fatalf("%s in zwei Kacheln", f.ID)
			}
			gesehen[f.ID] = true
			k10.Fahrzeuge = append(k10.Fahrzeuge, f)
		}
		for n, w := range k.Wege {
			k10.Wege[n] = w
		}
		for n, h := range k.Halte {
			k10.Halte[n] = h
		}
	}
	x5, y5 := kachel(5)
	frage(t, a, fmt.Sprintf("/karte/fahrzeuge/5/%d/%d", x5, y5), &k5)
	frage(t, a, fmt.Sprintf("/karte/fahrzeuge/10/%d/%d", x10+3, y10), &leer)
	klassen := func(k fzKachelAus) map[string]int {
		m := map[string]int{}
		for _, f := range k.Fahrzeuge {
			m[f.Klasse]++
		}
		return m
	}
	// um 8:31: F2 (Zug), F3 (S-Bahn), F6 (Bus); F1 kam um 8:30 an, F4 fällt aus
	if m := klassen(k10); m["zug"] != 1 || m["sbahn"] != 1 || m["bus"] != 1 || len(k10.Fahrzeuge) != 3 {
		t.Fatalf("Kachel Zoom 10: %v", m)
	}
	if m := klassen(k5); m["zug"] != 1 || len(m) != 1 {
		t.Fatalf("Kachel Zoom 5 nur Züge: %v", m)
	}
	n := map[string]int32{}
	for _, z := range k5.Zellen {
		for k, v := range z.Klassen {
			n[k] += v
		}
	}
	if n["bus"] != 1 || n["sbahn"] != 1 {
		t.Fatalf("Zellen Zoom 5: Bus und S-Bahn je einmal gezählt erwartet: %v", n)
	}
	if len(leer.Fahrzeuge) != 0 || len(leer.Zellen) != 0 {
		t.Fatalf("Kachel abseits: %d Fahrzeuge", len(leer.Fahrzeuge))
	}
	for _, f := range k10.Fahrzeuge {
		for _, b := range f.Beine {
			w, ok := k10.Wege[b.Weg]
			if !ok || w.Art != wegLuftlinie {
				t.Fatalf("%s: Weg %q fehlt oder ist keine Luftlinie (keine Streckendatei): %+v", f.Linie, b.Weg, w)
			}
			if _, ok := k10.Halte[b.Von]; !ok {
				t.Fatalf("%s: Halt %s fehlt in halte", f.Linie, b.Von)
			}
		}
	}
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/karte/fahrzeuge/7/0/0", nil))
	if w.Code != 400 {
		t.Fatalf("Zoom 7 ist keine Stufe: %d", w.Code)
	}
}

// Mit Streckendatei folgt der Abschnitt B–C dem Gleis (über einen Knick), in beiden Richtungen; ohne Eintrag bleibt
// die Luftlinie. Die Lage misst entlang der Linie.
func TestFahrzeugWegAusStreckendatei(t *testing.T) {
	pfad := filepath.Join(t.TempDir(), "strecken.json.gz")
	knick := gleise.Kodiere([]gleise.Punkt{{52.1, 13.0}, {52.15, 13.05}, {52.2, 13.0}})
	if err := gleise.Schreibe(pfad, &gleise.Datei{Toleranzen: []float64{10, 100, 500}, Strecken: []gleise.Strecke{{Von: "B", Nach: "C", Meter: 13000, Stufen: []string{knick, knick, knick}}}}); err != nil {
		t.Fatal(err)
	}
	a := fahrzeugAuskunft(t, pfad, 8, 20)
	x := stand(t, a, 8, 20, 0)
	f := findeFahrzeug(x, 0) // F1 B 8:10 → C 8:30: zur Hälfte am Knick
	if f == nil || !nahe(f.lat, 52.15) || !nahe(f.lon, 13.05) {
		t.Fatalf("F1 um 8:20 am Knick (52,15; 13,05) erwartet: %+v", f)
	}
	r := stand(t, a, 8, 40, 0)
	if g := findeFahrzeug(r, 6); g == nil || !nahe(g.lat, 52.15) || !nahe(g.lon, 13.05) { // F7 C 8:35 → B2 8:45
		t.Fatalf("F7 in Gegenrichtung um 8:40 am Knick erwartet: %+v", g)
	}
	var k fzKachelAus
	x10, y10 := kachelXY(10, 52.15, 13.05)
	frage(t, a, fmt.Sprintf("/karte/fahrzeuge/10/%d/%d?zeit=%s", x10, y10, url.QueryEscape(time.Unix(zeit(a.p, 8, 20), 0).Format(time.RFC3339))), &k)
	var arten []string
	for _, fz := range k.Fahrzeuge {
		w := k.Wege[fz.Beine[0].Weg]
		arten = append(arten, fz.Linie+":"+w.Art)
		if fz.Linie == "RE1" {
			pk, _ := gleise.Dekodiere(w.Punkte)
			if len(pk) != 3 || !nahe(pk[0][0], 52.1) || !nahe(pk[2][0], 52.2) {
				t.Fatalf("RE1 B→C in Fahrtrichtung über den Knick erwartet: %v", pk)
			}
		}
	}
	if s := strings.Join(arten, " "); !strings.Contains(s, "RE1:gleis") {
		t.Fatalf("RE1 auf dem Gleis erwartet: %s", s)
	}
	f2 := findeFahrzeug(x, 1)
	if v, art, _ := x.verlaufPunkte(f2, f2.beine[0], 2); art != wegLuftlinie || len(v) < 2 || !nahe(v[0][0], 52.1) || !nahe(v[len(v)-1][0], 52.3) {
		t.Fatalf("RB2 (B–D, nicht in der Datei) als Luftlinie von B nach D erwartet: %s, %v", art, v)
	}
}

// Eine neue Streckendatei gilt ohne Neustart (#92); eine unlesbare lässt die bisherigen Verläufe stehen.
func TestFahrzeugNeueStreckendatei(t *testing.T) {
	pfad := filepath.Join(t.TempDir(), "strecken.json.gz")
	schreibe := func(lon float64) {
		t.Helper()
		v := gleise.Kodiere([]gleise.Punkt{{52.1, 13.0}, {52.15, lon}, {52.2, 13.0}})
		if err := gleise.Schreibe(pfad, &gleise.Datei{Toleranzen: []float64{10}, Strecken: []gleise.Strecke{{Von: "B", Nach: "C", Meter: 13000, Stufen: []string{v}}}}); err != nil {
			t.Fatal(err)
		}
	}
	schreibe(13.05)
	a := fahrzeugAuskunft(t, pfad, 8, 20)
	a.e.KarteGleisePruefen = einstellungen.Dauer(time.Nanosecond)
	// knickBei fragt immer wieder nach dem Stand, bis F1 am erwarteten Knick steht
	knickBei := func(lon float64) bool {
		for ende := time.Now().Add(5 * time.Second); time.Now().Before(ende); time.Sleep(5 * time.Millisecond) {
			s, err := a.rechneFahrzeugStand(context.Background(), a.p, zeit(a.p, 8, 20))
			if err != nil {
				t.Fatal(err)
			}
			if f := findeFahrzeug(s, 0); f != nil && nahe(f.lon, lon) {
				return true
			}
		}
		return false
	}
	if !knickBei(13.05) {
		t.Fatal("Verlauf der ersten Datei erwartet")
	}
	schreibe(12.93)
	if !knickBei(12.93) {
		t.Fatal("die neue Datei gilt nicht")
	}
	if err := os.WriteFile(pfad, []byte("halb kopiert"), 0o644); err != nil {
		t.Fatal(err)
	}
	for range 20 {
		time.Sleep(5 * time.Millisecond)
		if !knickBei(12.93) {
			t.Fatal("eine unlesbare Datei darf die bisherigen Verläufe nicht verdrängen")
		}
	}
}

// Die Antwort gilt bis zum nächsten Stand; derselbe Stand kommt mit 304.
func TestFahrzeugKoepfe(t *testing.T) {
	a := fahrzeugAuskunft(t, "", 8, 20)
	a.jetzt = func() time.Time { return time.Unix(zeit(a.p, 8, 20)+12, 0) }
	x10, y10 := kachelXY(10, 52.2, 13.0)
	pfad := fmt.Sprintf("/karte/fahrzeuge/10/%d/%d", x10, y10)
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, httptest.NewRequest("GET", pfad, nil))
	if cc := w.Header().Get("Cache-Control"); !strings.HasPrefix(cc, "public, max-age=18,") {
		t.Fatalf("Stand 8:20:00, Takt 30 s, jetzt 8:20:12: max-age=18 erwartet, %q", cc)
	}
	r := httptest.NewRequest("GET", pfad, nil)
	r.Header.Set("If-None-Match", w.Header().Get("ETag"))
	w2 := httptest.NewRecorder()
	a.Handler().ServeHTTP(w2, r)
	if w2.Code != 304 {
		t.Fatalf("gleicher Stand: 304 erwartet, %d", w2.Code)
	}
	var d FahrzeugDetail
	frage(t, a, "/karte/fahrzeug?id="+a.p.fahrzeugID(testTag, 0)+"&zoom=12", &d)
	if len(d.Halte) != 3 || len(d.Wege) != 2 || d.Halte[1].Name != "Bahnhof" || d.Linie != "RE1" || d.Art != "RE" {
		t.Fatalf("Detail F1: %+v", d)
	}
	w3 := httptest.NewRecorder()
	a.Handler().ServeHTTP(w3, httptest.NewRequest("GET", "/karte/fahrzeug?id=20261006-zzzz", nil))
	if w3.Code != 404 {
		t.Fatalf("unbekannte Fahrt: 404 erwartet, %d", w3.Code)
	}
}

func frage(t *testing.T, a *Auskunft, pfad string, v any) {
	t.Helper()
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, httptest.NewRequest("GET", pfad, nil))
	if w.Code != 200 {
		t.Fatalf("%s: %d %s", pfad, w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), v); err != nil {
		t.Fatalf("%s: %v", pfad, err)
	}
}

// Kommt die Verspätung unterwegs dazu, steht der Zug, statt den ganzen Abschnitt langsam zu fahren: RE1 fährt pünktlich um
// 8:10 in B ab, um 8:24 meldet der Feed für C zehn Minuten. Er stand vermutlich von 8:14 bis 8:24 und fährt sonst nach Plan.
func TestFahrzeugStehtWoDieVerspaetungEntstand(t *testing.T) {
	melde := func(a *Auskunft, h, m int) {
		p := a.p
		z, err := a.tag(context.Background(), p, testTag)
		if err != nil {
			t.Fatal(err)
		}
		soll := zeit(p, 8, 30)
		z.Fuege(p, "rt", 0, []uint32{3}, []uint32{uint32(zeit(p, h, m))}, []int64{soll + 600}, []int64{soll + 600}, []uint8{0}, []uint8{0})
	}
	for _, f := range []struct{ minute, breite float64 }{{14, 52.12}, {20, 52.12}, {29, 52.145}} { // B 52,1 → C 52,2 in 20 Minuten Fahrt
		a := fahrzeugAuskunft(t, "", 8, int(f.minute))
		fuegeEchtzeit(t, a, 0, 0, 0, 0)
		melde(a, 8, 24)
		fz := findeFahrzeug(stand(t, a, 8, int(f.minute), 0), 0)
		if fz == nil || !nahe(fz.lat, f.breite) {
			t.Errorf("8:%02.0f: %+v, erwartet Breite %.3f", f.minute, fz, f.breite)
		} else if b := fz.beine[0]; b.steht != zeit(a.p, 8, 14) || b.faehrt != zeit(a.p, 8, 24) {
			t.Errorf("8:%02.0f: stand von %d bis %d", f.minute, b.steht, b.faehrt)
		}
	}
	// schon vor der Abfahrt bekannt: er fährt langsamer, um 8:25 die Hälfte
	a := fahrzeugAuskunft(t, "", 8, 25)
	melde(a, 8, 5)
	fuegeEchtzeit(t, a, 1, 0, 0, 0)
	if fz := findeFahrzeug(stand(t, a, 8, 25, 0), 0); fz == nil || fz.beine[0].faehrt != 0 || !nahe(fz.lat, 52.15) {
		t.Errorf("vorher bekannte Verspätung: %+v", fz)
	}
}

// /karte/suche findet Halte und Linien ohne geladene Kacheln: mit Lage, Rahmen, Linienseite und einem fahrenden Fahrzeug.
func TestKartensuche(t *testing.T) {
	a := fahrzeugAuskunft(t, "", 8, 15)
	a.p.Linien[0].Betreiber, a.p.Linien[3].Betreiber = "Bahn Nord", "Stadtwerke"
	hole := func(pfad string, ziel any) {
		t.Helper()
		w := httptest.NewRecorder()
		a.OeffentlicherHandler().ServeHTTP(w, httptest.NewRequest("GET", pfad, nil))
		if err := json.Unmarshal(w.Body.Bytes(), ziel); w.Code != 200 || err != nil {
			t.Fatalf("%s: %d %s", pfad, w.Code, w.Body)
		}
	}
	suche := func(text string) (k KartenTreffer) {
		t.Helper()
		hole("/karte/suche?text="+url.QueryEscape(text), &k)
		return k
	}
	if k := suche("christ"); len(k.Halte) != 1 || k.Halte[0].ID != "C" || k.Halte[0].Lat != 52.2 || len(k.Linien) != 0 {
		t.Errorf("christ: %+v", k)
	}
	if k := suche(strings.Repeat("c ", hoechstensWoerter+1)); len(k.Halte) != 0 {
		t.Errorf("mehr als %d Wörter: %+v", hoechstensWoerter, k.Halte)
	}
	if k := suche("Bahnhof"); len(k.Halte) != 1 || k.Halte[0].ID != "B" {
		t.Errorf("Bahnhof: die Station, nicht ihre Gleise: %+v", k.Halte)
	}
	k := suche("RE 1")
	if len(k.Linien) != 1 {
		t.Fatalf("RE 1: %+v", k)
	}
	l := k.Linien[0]
	if l.LinieSeite != "RE1 · Bahn Nord" || l.Rahmen != [4]float64{13, 52, 13, 52.2} || l.Unterwegs != 1 || l.Fahrzeug == nil || l.Lat != l.Fahrzeug.Lat {
		t.Errorf("RE 1: %+v", l)
	}
	if k := suche("bus stadtwerke 4"); len(k.Linien) != 1 || k.Linien[0].Linie != "Bus 4" {
		t.Errorf("Gattung und Betreiber grenzen ein: %+v", k.Linien)
	}
	if k := suche("bus stadtwerke 6"); len(k.Linien) != 0 {
		t.Errorf("Bus 6 fährt nicht für die Stadtwerke: %+v", k.Linien)
	}
	var d FahrzeugDetail
	hole("/karte/fahrzeug?id="+l.Fahrzeug.ID, &d)
	if d.LinieSeite != l.LinieSeite {
		t.Errorf("linie_seite des Fahrzeugs: %q", d.LinieSeite)
	}
}
