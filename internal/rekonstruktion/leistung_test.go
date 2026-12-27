package rekonstruktion

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

func TestVerdraengeNachBudget(t *testing.T) {
	a := testAuskunft(t)
	jetzt := time.Now()
	tag := func(d Datum, zeilen int, alter time.Duration) {
		z := NeueZeitleiste(d)
		z.zeilen = zeilen
		a.tage[d], a.genutzt[d] = z, jetzt.Add(-alter)
	}
	a.tage, a.genutzt = map[Datum]*Zeitleiste{}, map[Datum]time.Time{}
	a.e.TageImSpeicher, a.e.EchtzeitMaxAenderungen = 7, 150
	a.jetzt = func() time.Time { return Datum(100).Zeit() } // alle Tage unten sind abgeschlossen
	tag(10, 100, time.Second)                               // großer laufender Tag, gerade benutzt
	tag(11, 1, time.Minute)                                 // kleine Tage, länger her
	tag(12, 1, 2*time.Minute)
	tag(9, 100, time.Hour) // großer Vortag, lange nicht benutzt
	a.verdraenge(12)
	if _, ok := a.tage[9]; ok || len(a.tage) != 3 || a.tage[10] == nil {
		t.Fatalf("der lange ungenutzte große Tag soll weichen, der laufende bleiben: %v", a.tage)
	}
	// Anzahl als zweite Grenze, mit anderem Wert als der Vorgabe
	a.e.TageImSpeicher = 2
	a.verdraenge(10)
	if len(a.tage) != 2 || a.tage[10] == nil || a.tage[11] == nil {
		t.Fatalf("zwei Tage, die zuletzt benutzten: %v", a.tage)
	}
}

// Gestern und heute bleiben im Speicher, auch wenn sie am längsten nicht gefragt waren: Karte und Tafel brauchen sie
// gleich wieder, und sie laden viel länger als ein abgeschlossener Tag.
func TestVerdraengeLaesstOffeneTage(t *testing.T) {
	a := testAuskunft(t)
	heute := DatumAus(a.jetzt().In(a.zone))
	a.tage, a.genutzt = map[Datum]*Zeitleiste{}, map[Datum]time.Time{}
	a.e.TageImSpeicher = 3
	for i, d := range []Datum{heute, heute - 1, heute - 5, heute - 4, heute - 3} { // heute am längsten her
		a.tage[d], a.genutzt[d] = NeueZeitleiste(d), time.Now().Add(time.Duration(i-10)*time.Minute)
		if d < heute-1 {
			a.tage[d].Abschliessen()
			a.tage[d].endgueltig.Store(true)
		}
	}
	a.verdraenge(heute - 3)
	if len(a.tage) != 3 || a.tage[heute] == nil || a.tage[heute-1] == nil || a.tage[heute-3] == nil {
		t.Fatalf("gestern, heute und der gerade geladene Tag sollen bleiben: %v", a.tage)
	}
}

func TestKarteLaedtNurNoetigeTage(t *testing.T) {
	a := testAuskunft(t)
	p := a.p
	a.tage, a.genutzt = map[Datum]*Zeitleiste{}, map[Datum]time.Time{}
	if _, err := a.Kartenlage(context.Background(), time.Unix(zeit(p, 8, 15), 0), true, verkehrAus("")); err != nil {
		t.Fatal(err)
	}
	d := DatumAus(time.Unix(zeit(p, 8, 15), 0).In(a.zone))
	if _, ok := a.tage[d+1]; ok {
		t.Fatalf("der Folgetag erreicht 08:15 nicht und soll nicht geladen werden: %v", a.tage)
	}
	if _, ok := a.tage[d]; !ok {
		t.Fatal("der Tag selbst fehlt")
	}
}

func TestKarteKurzeSchluesselUndNamen(t *testing.T) {
	a := testAuskunft(t)
	mitEchtzeitF1(t, a)
	p := a.p
	k, _ := a.Kartenlage(context.Background(), time.Unix(zeit(p, 8, 15), 0), true, verkehrAus(""))
	halte, kanten, _, _ := k.GeoJSON([4]float64{-180, -90, 180, 90}, 100, 0)
	h := halte["features"].([]any)[0].(map[string]any)["properties"].(map[string]any)
	if _, mitName := h["name"]; mitName || h["i"] == nil || h["k"] == nil || h["m"] == nil {
		t.Fatalf("Halt mit kurzen Schlüsseln ohne Namen: %v", h)
	}
	kk := kanten["features"].([]any)[0].(map[string]any)["properties"].(map[string]any)
	if kk["v"] == nil || kk["w"] == nil || kk["z"] == nil || kk["von"] != nil {
		t.Fatalf("Abschnitt mit Kennungen statt Namen: %v", kk)
	}
	srv := httptest.NewServer(a.Handler())
	defer srv.Close()
	var n map[string]string
	r, _ := srv.Client().Get(srv.URL + "/karte/namen?ids=B,unbekannt")
	json.NewDecoder(r.Body).Decode(&n)
	r.Body.Close()
	if r.StatusCode != 200 || n["B"] != "Bahnhof" || len(n) != 1 {
		t.Fatalf("Namen: %d %v", r.StatusCode, n)
	}
	a.e.KarteMaxObjekte = 1
	r, _ = srv.Client().Get(srv.URL + "/karte/namen?ids=A,B")
	r.Body.Close()
	if r.StatusCode != 400 {
		t.Fatalf("mehr Kennungen als karte_max_objekte: %d", r.StatusCode)
	}
}

func TestFahrplanAktivGleichzeitig(t *testing.T) {
	p := testPlan(t)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			p.Aktiv(testTag + Datum(i%4))
			p.Zeitraum()
		}(i)
	}
	wg.Wait()
	if von, bis := p.Zeitraum(); von >= bis {
		t.Fatalf("Zeitraum: %d bis %d", von, bis)
	}
}

func TestKartenlageParallelGleichSeriell(t *testing.T) {
	a := testAuskunft(t)
	p := a.p
	zp := time.Unix(zeit(p, 8, 15), 0)
	a.e.KarteRechenkerne = 1
	seriell, err := a.Kartenlage(context.Background(), zp, true, verkehrAus(""))
	if err != nil {
		t.Fatal(err)
	}
	a.karte.lagen.Leere() // Zwischenspeicher leeren
	a.e.KarteRechenkerne = 3
	parallel, err := a.Kartenlage(context.Background(), zp, true, verkehrAus(""))
	if err != nil || parallel == seriell {
		t.Fatalf("neu berechnet erwartet: %v", err)
	}
	if len(parallel.halte) != len(seriell.halte) || len(parallel.kanten) != len(seriell.kanten) {
		t.Fatalf("Anzahl: %d/%d gegen %d/%d", len(parallel.halte), len(parallel.kanten), len(seriell.halte), len(seriell.kanten))
	}
	for h, x := range seriell.halte {
		if y := parallel.halte[h]; y == nil || *y != *x {
			t.Fatalf("Halt %d: seriell %+v, parallel %+v", h, x, y)
		}
	}
	for s, x := range seriell.kanten {
		if y := parallel.kanten[s]; y == nil || !reflect.DeepEqual(*y, *x) {
			t.Fatalf("Abschnitt %v: seriell %+v, parallel %+v", s, x, y)
		}
	}
}

// Lagen von heute gelten auskunft.cache_laufend, Lagen abgeschlossener Tage auskunft.cache_abgeschlossen und tragen einen
// ETag aus dem Stand der Daten: ein zweiter Abruf mit If-None-Match bekommt 304, ohne dass die Lage gerechnet wird.
func TestKarteCacheControlUndVorab(t *testing.T) {
	a := testAuskunft(t)
	a.e.CacheLaufend, a.e.CacheLaufendVeraltet = einstellungen.Dauer(7*time.Second), einstellungen.Dauer(9*time.Second)
	a.e.CacheAbgeschlossen, a.e.CacheAbgeschlossenAlt = einstellungen.Dauer(time.Hour), einstellungen.Dauer(2*time.Hour)
	a.e.KarteStreckenDatei, a.e.KarteStrassenDatei = "", "" // sonst fehlten die Wege
	srv := httptest.NewServer(a.Handler())
	defer srv.Close()
	jetzt := a.jetzt().In(a.zone)
	hole := func(z time.Time, etag string) *http.Response {
		rq, _ := http.NewRequest("GET", srv.URL+"/karte/lage?zeit="+z.Format("2006-01-02T15:04"), nil)
		if etag != "" {
			rq.Header.Set("If-None-Match", etag)
		}
		r, err := srv.Client().Do(rq)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		return r
	}
	if c := hole(jetzt, "").Header.Get("Cache-Control"); c != "public, max-age=7, stale-while-revalidate=9" {
		t.Fatalf("Lage von heute: %q", c)
	}
	alt := jetzt.Add(-3 * 24 * time.Hour)
	r := hole(alt, "")
	if c := r.Header.Get("Cache-Control"); c != "public, max-age=3600, stale-while-revalidate=7200" {
		t.Fatalf("Lage eines abgeschlossenen Tags: %q", c)
	}
	etag := r.Header.Get("ETag")
	if !strings.HasPrefix(etag, `"v`) {
		t.Fatalf("ETag aus dem Stand der Daten erwartet: %q", etag)
	}
	a.karte.lagen.Leere()
	if r = hole(alt, etag); r.StatusCode != http.StatusNotModified {
		t.Fatalf("bekannter Stand: %d", r.StatusCode)
	}
	if a.karte.lagen.Laenge() != 0 {
		t.Fatal("für 304 wurde die Lage gerechnet")
	}
}

func TestVorladen(t *testing.T) {
	a := testAuskunft(t)
	a.tage, a.genutzt = map[Datum]*Zeitleiste{}, map[Datum]time.Time{}
	a.vorladen(context.Background())
	if _, ok := a.tage[DatumAus(a.jetzt().In(a.zone))]; !ok {
		t.Fatalf("der laufende Tag soll im Speicher liegen: %v", a.tage)
	}
}

// Vorladen abgeschlossener Tage: die jüngsten bis auskunft.vorladen_tage, nur solange Platz im Speicher ist.
func TestVorladenAbgeschlosseneTage(t *testing.T) {
	p := testPlan(t)
	for _, f := range []struct {
		tage, imSpeicher int
		geladen          []Datum
		fehlt            []Datum
	}{
		{1, 7, []Datum{testTag}, []Datum{testTag - 1}},
		{2, 7, []Datum{testTag, testTag - 1}, nil},
		{0, 7, nil, []Datum{testTag}},
		{2, 1, nil, []Datum{testTag, testTag - 1}}, // kein Platz neben dem laufenden Tag
	} {
		e := testEinstellungen()
		e.VorladenTage, e.TageImSpeicher = f.tage, f.imSpeicher
		a, _ := NeueAuskunft(e, &testQuelle{p: p}, NeueGeo("http://127.0.0.1:1", "", "test", time.Second), slog.New(slog.NewTextHandler(io.Discard, nil)))
		a.jetzt = func() time.Time { return time.Unix(zeit(p, 12, 0)+86400, 0) }
		if err := a.Aktualisiere(context.Background()); err != nil {
			t.Fatal(err)
		}
		a.vorladen(context.Background())
		for _, d := range f.geladen {
			if a.tage[d] == nil {
				t.Errorf("%+v: %s soll geladen sein", f, d)
			}
		}
		for _, d := range f.fehlt {
			if a.tage[d] != nil {
				t.Errorf("%+v: %s soll fehlen", f, d)
			}
		}
		// vor gestern wird nicht mehr nachgeladen: Zuordnung und IRIS-Index sind frei; gestern bleibt offen
		if z := a.tage[testTag-1]; z != nil && !z.Abgeschlossen() {
			t.Errorf("%+v: %s soll abgeschlossen sein", f, testTag-1)
		}
		if z := a.tage[testTag]; z != nil && z.Abgeschlossen() {
			t.Errorf("%+v: %s (gestern) soll offen bleiben", f, testTag)
		}
	}
}
