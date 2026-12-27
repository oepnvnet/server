package rekonstruktion

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

func testAuskunft(t *testing.T) *Auskunft {
	t.Helper()
	p := testPlan(t)
	a, err := NeueAuskunft(testEinstellungen(), &testQuelle{p: p}, NeueGeo("http://127.0.0.1:1", "", "test", time.Second), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 8, 15), 0) }
	if err := a.Aktualisiere(context.Background()); err != nil {
		t.Fatal(err)
	}
	return a
}

// mitEchtzeitF1 gibt F1 Echtzeit: an allen Halten 3 min verspätet, gemeldet um 8:05.
func mitEchtzeitF1(t *testing.T, a *Auskunft) {
	t.Helper()
	p := a.p
	z, err := a.tag(context.Background(), p, DatumAus(time.Unix(zeit(p, 8, 15), 0).In(a.zone)))
	if err != nil {
		t.Fatal(err)
	}
	s, _ := p.Positionen(0)
	t0 := uint32(zeit(p, 8, 5))
	soll := func(i int32) int64 { return zeit(p, 0, 0) + int64(p.An[s+i]) + 180 }
	z.Fuege(p, "rt", 0, []uint32{1, 2, 3}, []uint32{t0, t0, t0}, []int64{soll(0), soll(1), soll(2)}, []int64{soll(0), soll(1), soll(2)}, []uint8{0, 0, 0}, []uint8{0, 0, 0})
}

func TestKartenlage(t *testing.T) {
	a := testAuskunft(t)
	a.jetzt = func() time.Time { return time.Unix(zeit(a.p, 9, 0), 0) } // das Fenster um 8:15 ist vorbei
	mitEchtzeitF1(t, a)
	p := a.p
	ctx := context.Background()
	k, err := a.Kartenlage(ctx, time.Unix(zeit(p, 8, 15), 0), true, verkehrAus(""))
	if err != nil {
		t.Fatal(err)
	}
	b, e := k.halte[p.HaltNach["B"]], k.halte[p.HaltNach["E"]]
	if b == nil || b.n != 3 || k.halte[p.HaltNach["B1"]] != nil {
		t.Fatalf("Station B mit F1, F2 und F3 (Bahnsteige zusammengefasst): %+v", b)
	}
	// Verspätung nur aus F1 (Echtzeit); F2 und F3 ohne Echtzeit zählen nur als Halte
	if b.echt != 1 || b.summe != 180 || b.max != 180 {
		t.Fatalf("Station B: Verspätung nur aus Fahrten mit Echtzeit erwartet: %+v", b)
	}
	if c := k.halte[p.HaltNach["C"]]; c == nil || c.n != 2 || c.echt != 1 {
		t.Fatalf("Station C: %+v", c)
	}
	if e == nil || e.ausfall != 1 {
		t.Fatalf("Ausfall von F4 an E: %+v", e)
	}
	if kk := k.kanten[[2]int32{p.HaltNach["A"], p.HaltNach["B"]}]; kk == nil || kk.n != 1 {
		t.Fatalf("Abschnitt A–B: %+v", kk)
	}
	if k2, _ := a.Kartenlage(ctx, time.Unix(zeit(p, 8, 15)+20, 0), true, verkehrAus("")); k2 != k {
		t.Fatal("gleiche Minute kommt aus dem Zwischenspeicher")
	}
	nurZug, _ := a.Kartenlage(ctx, time.Unix(zeit(p, 8, 15), 0), true, verkehrAus("zug"))
	if nurZug.halte[p.HaltNach["E"]] != nil || nurZug.halte[p.HaltNach["B"]].n != 2 {
		t.Fatal("nur Züge: Bus an E und S-Bahn F3 fallen weg")
	}
	halte, kanten, nh, nk := k.GeoJSON([4]float64{12.9, 51.9, 13.1, 52.15}, 100, 0)
	if nh == 0 || nk == 0 || len(halte["features"].([]any)) != nh {
		t.Fatalf("GeoJSON im Rahmen: %d Halte, %d Abschnitte", nh, nk)
	}
	if _, _, nh2, _ := k.GeoJSON([4]float64{0, 0, 1, 1}, 100, 0); nh2 != 0 {
		t.Fatal("außerhalb des Rahmens nichts")
	}
	_ = kanten
	name, liste, err := a.HaltFahrten(ctx, "B", time.Unix(zeit(p, 8, 15), 0), true, verkehrAus(""))
	if err != nil || name != "Bahnhof" || len(liste) != 4 || !liste[2].Durchfahrt || liste[0].Linie != "RE1" || liste[0].Halt != "Bahnhof Gleis 1" {
		t.Fatalf("Fahrten an B: %q %+v %v", name, liste, err)
	}
	if _, _, err := a.HaltFahrten(ctx, "X", time.Now(), true, verkehrAus("")); err == nil {
		t.Fatal("unbekannter Halt")
	}
}

func TestKartenHTTP(t *testing.T) {
	a := testAuskunft(t)
	a.jetzt = func() time.Time { return time.Unix(zeit(a.p, 9, 0), 0) } // das Fenster um 8:15 ist vorbei
	mitTestOberflaeche(t, a)
	srv := httptest.NewServer(a.Handler())
	defer srv.Close()
	hole := func(pfad string, ziel any) int {
		r, err := srv.Client().Get(srv.URL + pfad)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		json.NewDecoder(r.Body).Decode(ziel)
		return r.StatusCode
	}
	var konfig map[string]any
	if s := hole("/karte/konfig", &konfig); s != 200 || len(konfig["stile"].([]any)) != 5 || konfig["stil_dunkel"] != "OpenFreeMap dunkel" || konfig["sprache"] != "de" || konfig["bahn_bis_zoom"].(float64) != 8 ||
		fmt.Sprint(konfig["ortsnamen"]) != "[place Name_Punkt]" {
		t.Fatalf("Konfiguration: %d %v", s, konfig)
	}
	if konfig["lade_leiste_ab_ms"].(float64) != 200 || konfig["lade_hinweis_ab_ms"].(float64) != 3000 {
		t.Fatalf("Schwellen der Ladeanzeige (Vorgabe): %v", konfig)
	}
	a.e.KarteLadeLeisteAb, a.e.KarteLadeHinweisAb = einstellungen.Dauer(0), einstellungen.Dauer(90*time.Second)
	if hole("/karte/konfig", &konfig); konfig["lade_leiste_ab_ms"].(float64) != 0 || konfig["lade_hinweis_ab_ms"].(float64) != 90000 {
		t.Fatalf("Schwellen der Ladeanzeige (geändert): %v", konfig)
	}
	var lage map[string]any
	if s := hole("/karte/lage?zeit=2026-10-06%2008:15&rahmen=12,51,14,53", &lage); s != 200 || lage["halte_gesamt"].(float64) < 3 {
		t.Fatalf("Lage: %d %v", s, lage)
	}
	var fehler map[string]any
	if s := hole("/karte/lage?rahmen=1,2,3", &fehler); s != 400 {
		t.Fatalf("falscher Rahmen: %d %v", s, fehler)
	}
	// drei Halte und die Durchfahrt von RE5 (A → C ohne Halt in B)
	var halt map[string]any
	if s := hole("/karte/halt?id=B&zeit=2026-10-06%2008:15", &halt); s != 200 || len(halt["fahrten"].([]any)) != 4 {
		t.Fatalf("Halt: %d %v", s, halt)
	}
	r, _ := srv.Client().Get(srv.URL + "/karte") // die Seite der Oberfläche, keine Weiterleitung
	if r.Request.URL.Path != "/karte" {
		t.Fatalf("Kartenseite leitet weiter: %d %s", r.StatusCode, r.Request.URL)
	}
	r.Body.Close()
}

// Die Lage zählt nur, was schon geschah: Um 8:15 fehlen die Ankünfte ab 8:16, um 8:40 gibt es nichts zu zählen.
func TestKartenlageNurBisJetzt(t *testing.T) {
	a := testAuskunft(t) // jetzt ist 8:15
	mitEchtzeitF1(t, a)
	hole := func(zeit string) (ankuenfte float64, mittel any, bis string, zukunft bool) {
		w := httptest.NewRecorder()
		a.OeffentlicherHandler().ServeHTTP(w, httptest.NewRequest("GET", "/karte/lage?zeit=2026-10-06%20"+zeit, nil))
		var m struct {
			Summe   map[string]any `json:"summe"`
			Bis     string         `json:"bis"`
			Zukunft bool           `json:"zukunft"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil || w.Code != 200 {
			t.Fatalf("%s: %d %v", zeit, w.Code, err)
		}
		return m.Summe["ankuenfte"].(float64), m.Summe["mittel_min"], m.Bis, m.Zukunft
	}
	n, _, bis, zukunft := hole("08:15")
	if n != 5 || bis != "2026-10-06T08:15:00+02:00" || zukunft {
		t.Errorf("jetzt: %v Ankünfte bis %s, Zukunft %v; erwartet die fünf bis 8:15", n, bis, zukunft)
	}
	if n, mittel, _, zukunft := hole("08:40"); n != 0 || mittel != nil || !zukunft {
		t.Errorf("um 8:40: %v Ankünfte, Mittel %v, Zukunft %v", n, mittel, zukunft)
	}
	a.jetzt = func() time.Time { return time.Unix(zeit(a.p, 9, 0), 0) } // später zählt dieselbe Zeit das ganze Fenster
	if n, _, bis, _ := hole("08:15"); n <= 5 || bis != "2026-10-06T08:30:00+02:00" {
		t.Errorf("um 9 Uhr zu 8:15: %v Ankünfte bis %s", n, bis)
	}
}

// /karte/lage: ohne Rahmen nur die Summe über ganz Deutschland, mit Rahmen die Objekte darin; die Summe zählt alle
// Halte im Rahmen, auch über karte_max_objekte hinaus.
func TestKartenlageSummeUndRahmen(t *testing.T) {
	a := testAuskunft(t)
	a.jetzt = func() time.Time { return time.Unix(zeit(a.p, 9, 0), 0) } // das Fenster um 8:15 ist vorbei
	mitEchtzeitF1(t, a)
	a.e.KarteMaxObjekte = 1
	srv := httptest.NewServer(a.OeffentlicherHandler())
	defer srv.Close()
	hole := func(q string) map[string]any {
		r, err := srv.Client().Get(srv.URL + "/karte/lage?zeit=2026-10-06%2008:15" + q)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var m map[string]any
		json.NewDecoder(r.Body).Decode(&m)
		return m
	}
	ohne := hole("")
	if _, ok := ohne["halte"]; ok {
		t.Fatalf("ohne Rahmen keine Objekte: %v", ohne)
	}
	s := ohne["summe"].(map[string]any)
	if s["ankuenfte"].(float64) < 3 || s["mit_echtzeit"].(float64) != 3 || s["mittel_min"].(float64) != 3 || s["halte"].(float64) < 3 {
		t.Fatalf("Summe über ganz Deutschland (F1 an drei Halten 3 min spät): %v", s)
	}
	mit := hole("&rahmen=12.9,51.95,13.1,52.15")
	halte := mit["halte"].(map[string]any)["features"].([]any)
	if len(halte) != 1 || mit["summe"].(map[string]any)["halte"].(float64) < 2 {
		t.Fatalf("Rahmen um Anfang und Bahnhof: ein Objekt (Grenze 1), die Summe zählt beide: %v", mit["summe"])
	}
}

// Stürzt eine der Goroutinen der Karte oder der Fahrzeuge ab, bekommt nur diese Anfrage einen Fehler, und die Echtzeit des Tages
// bleibt lesbar und änderbar.
func TestAbsturzBeimRechnenDerKarte(t *testing.T) {
	a := testAuskunft(t)
	mitEchtzeitF1(t, a)
	ctx, jetzt := context.Background(), a.jetzt()
	alle := map[string]bool{}
	for _, k := range einstellungen.FahrzeugKlassen {
		alle[k] = true
	}
	err := a.kartenFahrten(ctx, a.p, jetzt, true, alle, 2, nil, func(int, int64, int32, *Lage, int64, int64) { panic("kaputt") })
	if err == nil {
		t.Error("Karte: kein Fehler")
	}
	z, _ := a.tag(ctx, a.p, testTag)
	raster := z.raster
	z.raster = 0 // teilt durch null, während die Zeitleiste gesperrt ist
	if err := a.kartenFahrten(ctx, a.p, jetzt, false, alle, 2, nil, func(int, int64, int32, *Lage, int64, int64) {}); err == nil {
		t.Error("Lage: kein Fehler")
	}
	z.raster = raster
	if !z.mu.TryLock() {
		t.Fatal("die Zeitleiste bleibt gesperrt")
	}
	z.mu.Unlock()
	linien := a.p.Linien
	a.p.Linien = linien[:1] // die übrigen Fahrten haben keine
	if _, err := a.fahrzeugStand(ctx, jetzt); err == nil {
		t.Error("Fahrzeuge: kein Fehler")
	}
	a.p.Linien = linien
	if x, err := a.fahrzeugStand(ctx, jetzt); err != nil || len(x.fz) == 0 {
		t.Errorf("danach: %v", err)
	}
}
