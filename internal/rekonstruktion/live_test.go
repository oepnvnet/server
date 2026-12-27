package rekonstruktion

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

type liveFake struct {
	*testQuelle
	abrufe int
	zeilen uint64
	bytes  uint64
	e      uint64
	fehler error
}

func (q *liveFake) Live(context.Context) ([]TabellenZahl, map[string]uint64, error) {
	q.abrufe++
	if q.fehler != nil {
		return nil, nil, q.fehler
	}
	return []TabellenZahl{{Name: "ankunft", Zeilen: q.zeilen, Bytes: q.bytes}}, map[string]uint64{"iris": q.e * 2, "delfi": q.e}, nil
}

// Die Livezahlen: höchstens alle auskunft.live_takt gemessen, die Rate aus dem Fenster auskunft.live_fenster, eine Rate
// von 0 bei schrumpfendem Bestand, bei einem Fehler gilt der letzte Stand.
func TestLive(t *testing.T) {
	a := testAuskunft(t)
	q := &liveFake{testQuelle: a.q.(*testQuelle), zeilen: 1000, bytes: 2000, e: 100}
	a.q = q
	a.e.LiveTakt, a.e.LiveFenster = einstellungen.Dauer(2*time.Second), einstellungen.Dauer(30*time.Second)
	t0 := time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC)
	jetzt := t0
	a.jetzt = func() time.Time { return jetzt }
	ctx := context.Background()

	st, err := a.Live(ctx)
	if err != nil || st.ZeilenGesamt != 1000 || st.BytesGesamt != 2000 || st.ZeilenJeSekunde != 0 || len(st.Echtzeit) != 2 || st.Echtzeit[0].Quelle != "iris" {
		t.Fatalf("erste Messung: %v %+v", err, st)
	}
	jetzt = t0.Add(time.Second)
	q.zeilen = 9999
	if st2, _ := a.Live(ctx); q.abrufe != 1 || st2.ZeilenGesamt != 1000 {
		t.Fatalf("innerhalb live_takt aus dem Zwischenspeicher: %d Abrufe, %d Zeilen", q.abrufe, st2.ZeilenGesamt)
	}
	jetzt, q.zeilen, q.bytes, q.e = t0.Add(10*time.Second), 1500, 3000, 150
	st, _ = a.Live(ctx)
	if st.ZeilenJeSekunde != 50 || st.BytesJeSekunde != 100 || st.Echtzeit[0].JeSekunde != 10 || st.Echtzeit[1].JeSekunde != 5 || st.FensterS != 10 {
		t.Fatalf("Rate nach 10 s: %+v", st)
	}
	jetzt, q.zeilen = t0.Add(50*time.Second), 2900 // das Fenster (30 s) beginnt bei 20 s; die letzte Messung davor, bei 10 s, ist der Bezug
	st, _ = a.Live(ctx)
	if st.FensterS != 40 || st.ZeilenJeSekunde != 35 {
		t.Fatalf("Rate im Fenster: %+v", st)
	}
	jetzt, q.zeilen = t0.Add(60*time.Second), 100 // Bestand schrumpft: Rate 0
	if st, _ = a.Live(ctx); st.ZeilenJeSekunde != 0 {
		t.Fatalf("schrumpfender Bestand: %+v", st)
	}
	jetzt, q.fehler = t0.Add(70*time.Second), errors.New("ClickHouse weg")
	if st2, err := a.Live(ctx); err != nil || st2.ZeilenGesamt != 100 {
		t.Fatalf("bei Fehler der letzte Stand: %v %+v", err, st2)
	}
	jetzt = t0.Add(60*time.Second + time.Hour)
	if st2, err := a.Live(ctx); err == nil {
		t.Fatalf("nach einer Stunde mit Fehlern gilt noch der Stand von %v", st2.Zeit)
	}

	// ohne ersten Stand meldet der Fehler, was zu tun ist; die Route antwortet mit 503
	b := testAuskunft(t)
	b.q = &liveFake{testQuelle: b.q.(*testQuelle), fehler: errors.New("ClickHouse weg")}
	srv := httptest.NewServer(b.OeffentlicherHandler())
	defer srv.Close()
	r, _ := srv.Client().Get(srv.URL + "/start/live")
	var f map[string]string
	json.NewDecoder(r.Body).Decode(&f)
	r.Body.Close()
	if r.StatusCode != 503 || !strings.Contains(f["fehler"], "gerade nicht zu bekommen") {
		t.Fatalf("Route ohne Stand: %d %v", r.StatusCode, f)
	}
	c := testAuskunft(t)
	c.q = &liveFake{testQuelle: c.q.(*testQuelle), zeilen: 7, bytes: 9, e: 3}
	srv2 := httptest.NewServer(c.OeffentlicherHandler())
	defer srv2.Close()
	r, _ = srv2.Client().Get(srv2.URL + "/start/live")
	var j map[string]any
	json.NewDecoder(r.Body).Decode(&j)
	r.Body.Close()
	if r.StatusCode != 200 || j["zeilen_gesamt"].(float64) != 7 || r.Header.Get("Cache-Control") != "public, max-age=5, stale-while-revalidate=30" {
		t.Fatalf("Route: %d %v", r.StatusCode, j)
	}
}

// Ohne Besucher misst der Takt nur einmal je auskunft.live_fenster; solange Besucher fragen, in jedem Takt, und viele
// Besucher zugleich lösen keine weiteren Messungen aus.
func TestLiveMisstNurWennJemandFragt(t *testing.T) {
	a := testAuskunft(t)
	q := &liveFake{testQuelle: a.q.(*testQuelle), zeilen: 1000, bytes: 2000, e: 100}
	a.q = q
	a.e.LiveTakt, a.e.LiveFenster, a.e.LiveRuhe = einstellungen.Dauer(3*time.Second), einstellungen.Dauer(3*time.Minute), einstellungen.Dauer(time.Minute)
	jetzt := time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)
	a.jetzt = func() time.Time { return jetzt }
	ctx := context.Background()
	takt := func(n int, besucher int) {
		for range n {
			if a.liveFaellig() {
				a.liveStand(ctx, false)
			}
			for range besucher {
				if _, err := a.Live(ctx); err != nil {
					t.Fatal(err)
				}
			}
			jetzt = jetzt.Add(3 * time.Second)
		}
	}
	takt(1200, 0) // eine Stunde ohne Besucher
	if q.abrufe > 21 {
		t.Fatalf("ohne Besucher %d Messungen in einer Stunde, höchstens 21", q.abrufe)
	}
	vorher := q.abrufe
	takt(20, 50) // eine Minute lang 50 Besucher je Takt
	if n := q.abrufe - vorher; n < 19 || n > 21 {
		t.Fatalf("mit Besuchern eine Messung je Takt, gemessen %d in 20 Takten", n)
	}
	vorher = q.abrufe
	takt(40, 0) // live_ruhe läuft aus
	if n := q.abrufe - vorher; n < 19 || n > 22 {
		t.Fatalf("nach dem letzten Besucher noch live_ruhe lang im Takt, dann Ruhe: %d Messungen", n)
	}
}
