package rekonstruktion

import (
	"context"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func antwortStatus(a *Auskunft, pfad string) (int, string) {
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, httptest.NewRequest("GET", pfad, nil))
	return w.Code, w.Body.String()
}

// Beide Gleise zählen als ein Halt unter dem Namen der Station; weit draußen fehlen Halte, an denen nur Busse fahren.
func TestKartenHalteJeStationUndZoom(t *testing.T) {
	a := fahrzeugAuskunft(t, "", 8, 15)
	h := a.kartenHalteVon(a.p)
	namen := func(stufe int) string {
		var n []string
		for _, k := range h.stufen[stufe] {
			n = append(n, h.namen.von(a.p, h.punkte[k.punkt].station))
		}
		return strings.Join(n, ",")
	}
	if n := namen(0); strings.Count(n, "Bahnhof") != 1 || strings.Contains(n, "Gleis") || strings.Contains(n, "Ecke") {
		t.Errorf("Zoom 10 zeigt %s; erwartet Bahnhof einmal, keine Gleise, keine Bushaltestelle Ecke", n)
	}
	if n := namen(2); !strings.Contains(n, "Ecke") {
		t.Errorf("Zoom 13 zeigt %s; die Bushaltestelle Ecke fehlt", n)
	}
	k := kachelVon(8, 52.1, 13)
	l := h.kachel(0, k)
	if len(l) == 0 || l[0].Lat == 0 {
		t.Fatalf("Kachel um den Bahnhof: %+v", l)
	}
	if c, _ := antwortStatus(a, "/karte/halte/9/1/1"); c != 400 {
		t.Errorf("Zoomstufe 9 gibt es nicht: Status %d", c)
	}
}

// Eine ausgefallene Fahrt zählt an den Halten, an denen sie in der nächsten Stunde noch abführe, nicht an ihrem Ziel und
// nicht an Halten, deren Abfahrt vorbei ist.
func TestKartenAusfaelleDerNaechstenStunde(t *testing.T) {
	a := fahrzeugAuskunft(t, "", 8, 5)
	fuegeEchtzeit(t, a, 0, 0, 0, 3)
	x := stand(t, a, 8, 5, 0)
	je := map[string]int32{}
	for s, n := range x.ausfaelle {
		je[a.p.Halte[s].Name] += n
	}
	if je["Bahnhof"] != 1 || je["Ecke"] != 1 || len(je) != 2 { // an der Ecke fällt F4 aus (Testdaten)
		t.Fatalf("F1 fällt aus und führe um 8:10 am Bahnhof ab (Anfang 8:00 ist vorbei, Christusplatz ist das Ziel): %v", je)
	}
	l := a.ausfaelle(x, kachelVon(ausfallKachel, 52.1, 13))
	// geplant sind am Bahnhof bis 9:05 Uhr F1 (8:10), F2 (8:15) und F3 (8:11); F7 endet dort
	if len(l) != 2 || l[0].Name != "Bahnhof" || l[0].N != 1 || l[0].Von != 3 {
		t.Fatalf("Kachel: %+v", l)
	}
}

// Fahrten desselben Namens ohne gemeinsamen Halt sind zwei Linien; bei wählt die nächste.
func TestKartenLinieTrenntStaedte(t *testing.T) {
	p := testPlan(t)
	p.Halte = append(p.Halte, Halt{ID: "X", Name: "Xdorf", Lat: 48, Lon: 9, Station: -1}, Halt{ID: "Y", Name: "Ydorf", Lat: 48.1, Lon: 9, Station: -1})
	n := int32(len(p.Halte))
	z := []int32{uhr(8, 0), uhr(8, 30)}
	p.FuegeFahrt(Fahrt{ID: "F8", Linie: 0, Ziel: "Ydorf"}, []int32{n - 2, n - 1}, []uint32{1, 2}, z, z)
	p.Indexe([]uint64{1000, 1001, 1002, 1003, 1004, 1005, 1006, 1007})
	netze := baueLinienNetze(p, p.aktivBits(testTag), linieSeite(p.Linien[0]))
	if len(netze) != 2 {
		t.Fatalf("RE1 fährt an zwei Orten ohne gemeinsamen Halt, gefunden: %d", len(netze))
	}
	hat := func(bei *[2]float64, halt int32) bool { return linieBei(p, netze, bei).stationen[halt] > 0 }
	if !hat(&[2]float64{48.05, 9.01}, n-1) || !hat(&[2]float64{52, 13}, 0) {
		t.Fatal("bei wählt nicht die Linie, die der Stelle am nächsten liegt")
	}
}

// Die Linie nennt Halte und Endhalte; ihre Fahrzeuge sind nur ihre eigenen. Die Tafel verweist mit linie_seite und fahrt dorthin.
func TestKartenLinieUndTafelGehoerenZusammen(t *testing.T) {
	a := fahrzeugAuskunft(t, "", 8, 15)
	tafel, err := a.Bahntafel(context.Background(), "Bahnhof", time.Unix(zeit(a.p, 8, 9), 0), time.Time{}, "ab", "", nil)
	if err != nil || len(tafel.Zeilen) == 0 {
		t.Fatalf("Tafel: %v %+v", err, tafel)
	}
	zeile := tafel.Zeilen[0]
	var l LinieAufKarte
	frage(t, a, "/karte/linie?name="+url.QueryEscape(zeile.LinieSeite), &l)
	if l.Linie != "RE1" || l.Enden != [2]string{"Anfang", "Christusplatz"} || len(l.Halte) != 3 || len(l.Wege) != 2 || l.Mehrfach {
		t.Fatalf("RE1: %+v", l)
	}
	var k fzKachelAus
	frage(t, a, "/karte/linie/fahrzeuge?name="+url.QueryEscape(zeile.LinieSeite), &k)
	if len(k.Fahrzeuge) != 1 || k.Fahrzeuge[0].ID != zeile.Fahrt {
		t.Fatalf("auf RE1 fährt um 8:15 genau die Fahrt der Tafel (%s): %+v", zeile.Fahrt, k.Fahrzeuge)
	}
	if c, b := antwortStatus(a, "/karte/linie?name=Nie+%C2%B7+Da"); c != 404 {
		t.Fatalf("unbekannte Linie: %d %s", c, b)
	}
}

type baustellenTestQuelle struct {
	*testQuelle
	abfragen int
}

func (q *baustellenTestQuelle) Baustellen(_ context.Context, f Baustellenfilter) ([]Baustelle, int, error) {
	q.abfragen++
	spaeter := f.T.Add(time.Hour)
	return []Baustelle{{Dienst: "closure", Kennung: "a", Titel: "A1 gesperrt", Lat: 52, Lon: 13, Gesperrt: true}, {Dienst: "roadworks", Kennung: "b", Lat: 52, Lon: 13, Kuenftig: true},
		{Dienst: "roadworks", Kennung: "c", Lat: 52, Lon: 13, Beginn: &spaeter}}, 3, nil
}

// Nur was jetzt gilt steht in der Kachel, und viele Ausschnitte kosten eine Abfrage.
func TestKartenBaustellenAusDemSpeicher(t *testing.T) {
	a := fahrzeugAuskunft(t, "", 8, 15)
	q := &baustellenTestQuelle{testQuelle: a.q.(*testQuelle)}
	a.q = q
	x, y := kachelXY(baustellenKachel, 52, 13)
	for range 3 {
		k, err := a.baustellenKacheln(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if l := k[kachelSchl(baustellenKachel, x, y)]; len(l) != 1 || l[0].ID != "a" || l[0].Art != "sperrung" {
			t.Fatalf("künftige Baustellen gehören nicht auf die Karte: %+v", l)
		}
	}
	if q.abfragen != 1 {
		t.Errorf("%d Abfragen statt einer", q.abfragen)
	}
}

// Text gibt es nur zu Warnungen des laufenden Stands, ohne HTML und je Version einmal geholt.
func TestNinaText(t *testing.T) {
	n := NeueNina("http://127.0.0.1:1", nil, time.Minute, 5, "", time.Second)
	if _, err := n.Text(context.Background(), "../../etc"); err != errWarnungUnbekannt {
		t.Fatalf("unbekannte Kennung: %v", err)
	}
	if s := klartext("Fenster schließen<br/>Radio an &amp; warten<b>!</b>"); s != "Fenster schließen\nRadio an & warten!" {
		t.Fatalf("Klartext: %q", s)
	}
}
