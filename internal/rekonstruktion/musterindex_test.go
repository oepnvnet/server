package rekonstruktion

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

// TestMusterIndexGleicheAntworten: Tafel, Fahrten am Halt und Kartenlage sind mit und ohne Musterindex gleich, für jeden
// Bahnhof und Zeitpunkte über den ganzen Testtag (auch über Mitternacht und vor dem ersten Zug).
func TestMusterIndexGleicheAntworten(t *testing.T) {
	a := testAuskunft(t)
	mitEchtzeitF1(t, a)
	p := a.p
	// kurze Fenster statt der Vorgaben: sonst überdecken Rückschau und Puffer Fahrten, die früh beginnen und den
	// Bahnhof erst später erreichen
	a.e.TafelRueckschau, a.e.TafelNachlauf, a.e.TafelFenster = einstellungen.Dauer(time.Minute), einstellungen.Dauer(time.Hour), einstellungen.Dauer(20*time.Minute)
	a.e.VerspaetungPuffer, a.e.KarteFenster = einstellungen.Dauer(time.Minute), einstellungen.Dauer(10*time.Minute)
	// eine Fahrt über Mitternacht und eine Schleife, die denselben Bahnhof zweimal bedient
	p.FuegeFahrt(Fahrt{ID: "N", Linie: 0, Kalender: 0}, []int32{0, 1, 3}, []uint32{1, 2, 3}, []int32{uhr(23, 50), uhr(24, 10), uhr(24, 40)}, []int32{uhr(23, 50), uhr(24, 10), uhr(24, 40)})
	p.FuegeFahrt(Fahrt{ID: "S", Linie: 6, Kalender: 0}, []int32{3, 1, 4, 2, 3}, []uint32{1, 2, 3, 4, 5}, []int32{uhr(9, 0), uhr(9, 5), uhr(9, 10), uhr(9, 15), uhr(9, 20)}, []int32{uhr(9, 0), uhr(9, 5), uhr(9, 10), uhr(9, 15), uhr(9, 20)})
	hashes := make([]uint64, len(p.Fahrten))
	for i := range hashes {
		hashes[i] = uint64(1000 + i)
	}
	p.Indexe(hashes)
	antwort := func(aus bool, f func() any) string {
		musterIndexAus = aus
		defer func() { musterIndexAus = false }()
		a.karte.lagen.Leere()
		b, _ := json.Marshal(f())
		return string(b)
	}
	ctx := context.Background()
	verglichen := 0
	for min := -60; min <= 26*60; min += 3 {
		t0 := time.Unix(zeit(p, 0, 0)+int64(min)*60, 0)
		for _, name := range []string{"Anfang", "Bahnhof", "Christusplatz", "Dorf", "Ecke"} {
			for _, art := range []string{"ab", "an"} {
				for _, wissen := range []string{"", "ist", "stand"} {
					for _, verkehr := range []map[string]bool{nil, verkehrAus("bus")} {
						f := func() any {
							tafel, err := a.Bahntafel(ctx, name, t0, time.Time{}, art, wissen, verkehr)
							if err != nil {
								return err.Error()
							}
							return tafel
						}
						if alt, neu := antwort(true, f), antwort(false, f); alt != neu {
							t.Fatalf("Tafel %s %s %s um %s:\nohne Index %s\nmit Index  %s", name, art, wissen, t0.In(a.zone), alt, neu)
						}
						verglichen++
					}
				}
			}
		}
		for _, ist := range []bool{true, false} {
			f := func() any {
				k, err := a.Kartenlage(ctx, t0, ist, verkehrAus(""))
				if err != nil {
					return err.Error()
				}
				h, kk, nh, nk := k.GeoJSON([4]float64{-180, -90, 180, 90}, 100, 0)
				return []any{geordnet(h["features"]), geordnet(kk["features"]), nh, nk}
			}
			if alt, neu := antwort(true, f), antwort(false, f); alt != neu {
				t.Fatalf("Karte um %s:\nohne Index %s\nmit Index  %s", t0.In(a.zone), alt, neu)
			}
		}
		for _, id := range []string{"A", "B", "C", "D", "E"} {
			f := func() any {
				_, l, err := a.HaltFahrten(ctx, id, t0, true, verkehrAus(""))
				if err != nil {
					return err.Error()
				}
				return geordnet(l)
			}
			if alt, neu := antwort(true, f), antwort(false, f); alt != neu {
				t.Fatalf("Halt %s um %s:\nohne Index %s\nmit Index  %s", id, t0.In(a.zone), alt, neu)
			}
		}
	}
	if verglichen < 1000 {
		t.Fatalf("nur %d Tafeln verglichen", verglichen)
	}
}

func TestMusterIndexFindetNurBedienteFahrten(t *testing.T) {
	p := testPlan(t)
	x := p.index()
	orte := x.orteMitNamen(p, "Bahnhof")
	if len(orte) != 1 || p.Halte[orte[0]].ID != "B" {
		t.Fatalf("Bahnhof nach Namen: %v", orte)
	}
	basis := testTag.Basis(p.Zone)
	l := x.fahrtenAmOrt(p, orte, testTag, basis, zeit(p, 8, 9), zeit(p, 8, 12), p.aktivBits(testTag), nil)
	var ids []string
	for _, k := range ordneTagFahrten(l) {
		ids = append(ids, p.Fahrten[k.fahrt].ID)
	}
	// F1 hält 8:10 an B1, F3 fährt 8:11 an B1 ab; F2 (B2 8:15) und F7 (B2 8:45) liegen außerhalb
	if len(ids) != 2 || ids[0] != "F1" || ids[1] != "F3" {
		t.Fatalf("Fahrten an Bahnhof 8:09–8:12: %v", ids)
	}
}

// Der Korridor mit Vorprüfung nach Breite und die Muster über die Bahnhöfe ergeben dasselbe wie die volle Rechnung über
// alle Halte und alle Muster.
func TestKorridorUndMusterWieVolleRechnung(t *testing.T) {
	p := testPlan(t)
	zufall := rand.New(rand.NewPCG(1, 2))
	for i := range 3000 {
		lat, lon := 47+8*zufall.Float64(), 6+9*zufall.Float64()
		station := int32(-1)
		if i%2 == 1 { // Steig des vorigen Halts, weit weg: ein Bahnhof liegt dann halb im Korridor
			station, lat = int32(len(p.Halte)-1), p.Halte[len(p.Halte)-1].Lat+0.5
		}
		p.Halte = append(p.Halte, Halt{ID: fmt.Sprintf("Z%d", i), Lat: lat, Lon: lon, Station: station})
	}
	for i := range 400 {
		a, b, c := int32(7+zufall.IntN(3000)), int32(7+zufall.IntN(3000)), int32(7+zufall.IntN(3000))
		p.FuegeFahrt(Fahrt{ID: fmt.Sprintf("R%d", i), Kalender: 0}, []int32{a, b, c}, []uint32{1, 2, 3}, []int32{0, 60, 120}, []int32{0, 60, 120})
	}
	p.Indexe(make([]uint64, len(p.Fahrten)))
	e := testEinstellungen()
	r := NeuerRouter(p, nil, e)
	km := func(lat1, lon1, lat2, lon2 float64) float64 {
		x := (lon2 - lon1) * 111.32 * math.Cos((lat1+lat2)/2*math.Pi/180)
		y := (lat2 - lat1) * 110.57
		return math.Hypot(x, y)
	}
	x := p.index()
	for range 50 {
		von, nach := int32(7+zufall.IntN(3000)), int32(7+zufall.IntN(3000))
		k := r.baueKorridor(von, nach)
		a, b := p.Halte[von], p.Halte[nach]
		grenze := e.KorridorFaktor*km(a.Lat, a.Lon, b.Lat, b.Lon) + float64(e.KorridorRand)/1000
		drin := 0
		for h, ja := range k {
			soll := km(a.Lat, a.Lon, p.Halte[h].Lat, p.Halte[h].Lon)+km(p.Halte[h].Lat, p.Halte[h].Lon, b.Lat, b.Lon) <= grenze
			if ja != soll {
				t.Fatalf("Halt %d: Korridor %v, volle Rechnung %v", h, ja, soll)
			}
			if ja {
				drin++
			}
		}
		muster := x.musterImKorridor(p, k)
		for m := range x.kopf {
			soll := false
			for _, h := range p.HaltIdx[x.kopf[m]:x.kopfEnde[m]] {
				soll = soll || k[h]
			}
			if muster[m] != soll {
				t.Fatalf("Muster %d: %v, volle Rechnung %v", m, muster[m], soll)
			}
		}
		if drin == 0 || drin == len(k) {
			t.Logf("Korridor mit %d von %d Halten", drin, len(k))
		}
	}
}

// Eine Lage nur im Rahmen ergibt im Rahmen dieselben Halte, Abschnitte und Summe wie die Lage für ganz Deutschland.
func TestKartenlageImRahmenGleich(t *testing.T) {
	a := testAuskunft(t)
	mitEchtzeitF1(t, a)
	ctx := context.Background()
	for _, r := range [][4]float64{{12.9, 51.95, 13.1, 52.05}, {12.9, 52.05, 13.1, 52.15}, {12.99, 52.15, 13.01, 52.35}, {0, 0, 1, 1}} {
		for min := 7*60 + 30; min <= 9*60; min += 5 {
			t0 := time.Unix(zeit(a.p, 0, 0)+int64(min)*60, 0)
			ganz, err := a.Kartenlage(ctx, t0, true, verkehrAus(""))
			if err != nil {
				t.Fatal(err)
			}
			teil, err := a.KartenlageIm(ctx, t0, true, verkehrAus(""), &r)
			if err != nil {
				t.Fatal(err)
			}
			h1, k1, n1, m1 := ganz.GeoJSON(r, 100, 0)
			h2, k2, n2, m2 := teil.GeoJSON(r, 100, 0)
			a1, _ := json.Marshal([]any{geordnet(h1["features"]), geordnet(k1["features"]), n1, m1, ganz.Summe(r)})
			a2, _ := json.Marshal([]any{geordnet(h2["features"]), geordnet(k2["features"]), n2, m2, teil.Summe(r)})
			if string(a1) != string(a2) {
				t.Fatalf("Rahmen %v um %d min:\nganz %s\nteil %s", r, min, a1, a2)
			}
		}
	}
}
