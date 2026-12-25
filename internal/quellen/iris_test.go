package quellen

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/abruf"
	"github.com/oepnvnet/server/internal/einstellungen"
)

// irisWelt spielt IRIS: Züge je Station, der Plan je Stunde, fchg mit allen Prognosen, rchg mit denen der letzten zwei Minuten.
type irisWelt struct {
	t       *testing.T
	zuege   map[string][]weltZug
	kaputt  func(strom string) *abruf.Fehler
	abrufe  []weltAbruf
	gemerkt map[string]abruf.StromZustand
}

type weltZug struct{ plan, ist, bekanntAb time.Time } // ist: Prognose, die ab bekanntAb gilt

type weltAbruf struct {
	art, eva string
	stunde   time.Time // nur beim Plan
	zeit     time.Time
}

func (w *irisWelt) Strom(s string) abruf.StromZustand { return w.gemerkt[s] }
func (w *irisWelt) Merke(s string, t time.Time) {
	w.gemerkt[s] = abruf.StromZustand{LetzterErfolg: t, LetzterVersuch: t}
}

func neueWelt(t *testing.T) *irisWelt {
	return &irisWelt{t: t, zuege: map[string][]weltZug{}, gemerkt: map[string]abruf.StromZustand{}}
}

// takt legt an einer Station ab von so viele Züge in gleichem Abstand an.
func (w *irisWelt) takt(eva string, von time.Time, abstand time.Duration, anzahl int) {
	for i := range anzahl {
		z := von.Add(time.Duration(i) * abstand)
		w.zuege[eva] = append(w.zuege[eva], weltZug{plan: z})
	}
}

func (w *irisWelt) antwort(a weltAbruf) []byte {
	minute := func(t time.Time) string { return t.In(irisZone).Format("0601021504") }
	var b strings.Builder
	b.WriteString("<timetable>")
	for i, z := range w.zuege[a.eva] {
		neu := !z.ist.IsZero() && !a.zeit.Before(z.bekanntAb)
		switch {
		case a.art == "plan" && !z.plan.Before(a.stunde) && z.plan.Before(a.stunde.Add(time.Hour)):
			fmt.Fprintf(&b, `<s id="%d"><dp pt="%s"/></s>`, i, minute(z.plan))
		case a.art == "fchg" && neu, a.art == "rchg" && neu && a.zeit.Sub(z.bekanntAb) < 2*time.Minute:
			fmt.Fprintf(&b, `<s id="%d"><dp ct="%s"/></s>`, i, minute(z.ist))
		}
	}
	b.WriteString("</timetable>")
	return []byte(b.String())
}

// laufe ruft einen Takt nach dem anderen ab, wie der Planer.
func (w *irisWelt) laufe(q *IRIS, von time.Time, dauer time.Duration) {
	w.t.Helper()
	for jetzt := von; jetzt.Before(von.Add(dauer)); jetzt = jetzt.Add(q.e.Intervall.D()) {
		anfragen, err := q.Anfragen(ctx, jetzt)
		if err != nil {
			w.t.Fatal(err)
		}
		if len(anfragen) > q.e.ProTakt {
			w.t.Fatalf("%d Abrufe in einem Takt, erlaubt sind %d", len(anfragen), q.e.ProTakt)
		}
		for _, a := range anfragen {
			teile := strings.SplitN(a.Strom, "/", 3)
			x := weltAbruf{art: teile[0], eva: teile[1], zeit: jetzt}
			if x.art == "plan" {
				x.stunde, _ = time.ParseInLocation("060102/15", teile[2], irisZone)
			}
			w.abrufe = append(w.abrufe, x)
			if w.kaputt != nil {
				if f := w.kaputt(a.Strom); f != nil {
					q.Fehlschlag(a, f, jetzt)
					continue
				}
			}
			q.Antwort(a, abruf.Ergebnis{Status: 200, Inhalt: w.antwort(x)}, jetzt)
		}
	}
}

func (w *irisWelt) von(eva string, arten ...string) (aus []weltAbruf) {
	for _, a := range w.abrufe {
		if a.eva == eva && strings.Contains(strings.Join(arten, " "), a.art) {
			aus = append(aus, a)
		}
	}
	return aus
}

func (w *irisWelt) quelle(proTakt int, eva ...string) *IRIS {
	e := einstellungen.Vorgaben().Quellen["iris"]
	e.Bahnhofsliste, e.ProTakt = eva, proTakt
	q := NeuIRIS(e, &testHoler{})
	q.g = w
	return q
}

var irisBeginn = time.Date(2026, 12, 22, 5, 0, 0, 0, time.UTC)

// Große Bahnhöfe alle paar Minuten, kleine kurz vor jedem Zug, die ohne Zug kaum; jeder Plan genau einmal.
func TestIRISFragtWoZuegeFahren(t *testing.T) {
	w := neueWelt(t)
	liste := []string{"100", "200"}
	w.takt("100", irisBeginn, 2*time.Minute, 30*16)
	w.takt("200", irisBeginn.Add(30*time.Minute), time.Hour, 16)
	for i := range 80 {
		liste = append(liste, fmt.Sprint(900+i))
	}
	q := w.quelle(1, liste...)
	w.laufe(q, irisBeginn, 14*time.Hour)

	eingespielt := irisBeginn.Add(time.Hour)
	var vorher, vollVorher time.Time
	rchg := 0
	for _, a := range w.von("100", "fchg", "rchg") {
		if a.zeit.After(eingespielt) {
			if d := a.zeit.Sub(vorher); d > 150*time.Second {
				t.Fatalf("großer Bahnhof %s ohne Abruf vor %s", d, a.zeit)
			}
			if a.art == "rchg" && a.zeit.Sub(vorher) > 2*time.Minute {
				t.Fatalf("rchg nach %s: Was dazwischen kam, fehlt darin", a.zeit.Sub(vorher))
			}
			if d := a.zeit.Sub(vollVorher); d > 13*time.Minute {
				t.Fatalf("%s ohne fchg vor %s", d, a.zeit)
			}
		}
		if vorher = a.zeit; a.art == "fchg" {
			vollVorher = a.zeit
		} else {
			rchg++
		}
	}
	if rchg < 200 {
		t.Fatalf("nur %d Mal rchg am großen Bahnhof", rchg)
	}

	klein := w.von("200", "fchg", "rchg")
	for _, z := range w.zuege["200"][1:13] {
		kurz := false
		for _, a := range klein {
			kurz = kurz || !a.zeit.After(z.plan) && z.plan.Sub(a.zeit) <= 4*time.Minute
		}
		if !kurz {
			t.Fatalf("kein Abruf in den vier Minuten vor dem Zug um %s", z.plan)
		}
	}
	for i := 1; i < len(klein); i++ {
		if d := klein[i].zeit.Sub(klein[i-1].zeit); d > 21*time.Minute {
			t.Fatalf("kleiner Bahnhof %s ohne Abruf vor %s", d, klein[i].zeit)
		}
	}

	if n := len(w.von("950", "fchg", "rchg")); n < 2 || n > 4 {
		t.Fatalf("Station ohne Zug: %d Abrufe in 14 Stunden", n)
	}
	for _, eva := range liste {
		je := map[int64]int{}
		for _, a := range w.von(eva, "plan") {
			je[irisStunde(a.stunde)]++
			if a.zeit.Sub(a.stunde) > irisPlanZurueck*time.Hour {
				t.Fatalf("Plan von %s für %s erst um %s", eva, a.stunde, a.zeit)
			}
		}
		for h := range int64(4) {
			if n := je[irisStunde(irisBeginn)+h]; n != 1 {
				t.Fatalf("Plan von %s, Stunde %d: %d Mal geholt", eva, h, n)
			}
		}
	}
}

// Eine Prognose verschiebt den Zug; der Abruf kurz vor der Abfahrt richtet sich nach ihr.
func TestIRISFragtVorDerTatsaechlichenAbfahrt(t *testing.T) {
	w := neueWelt(t)
	soll := irisBeginn.Add(40 * time.Minute)
	w.zuege["200"] = []weltZug{{plan: soll, ist: soll.Add(35 * time.Minute), bekanntAb: irisBeginn.Add(5 * time.Minute)}}
	w.laufe(w.quelle(1, "200"), irisBeginn, 2*time.Hour)
	for _, a := range w.von("200", "fchg", "rchg") {
		if d := soll.Add(35 * time.Minute).Sub(a.zeit); d >= 0 && d <= 4*time.Minute {
			return
		}
	}
	t.Fatal("kein Abruf in den vier Minuten vor der verspäteten Abfahrt")
}

// An einer Station, die nie einen Zug hatte, hält nachts ein Ersatzbus: Ab dann liegen ihre Pläne im Voraus vor, auch wenn die
// Abrufe nicht für die Pläne aller Stationen reichen.
func TestIRISErkenntNeueStation(t *testing.T) {
	w := neueWelt(t)
	liste := []string{"999"}
	for i := range 330 {
		liste = append(liste, fmt.Sprint(100+i))
	}
	w.takt("999", irisBeginn.Add(3*time.Hour+10*time.Minute), 30*time.Minute, 40)
	q := w.quelle(1, liste...)
	q.e.Intervall = einstellungen.Dauer(10 * time.Second) // 360 Abrufe je Stunde
	w.laufe(q, irisBeginn, 16*time.Hour)
	var gesehen time.Time
	geprueft := 0
	for _, a := range w.von("999", "plan") {
		if gesehen.IsZero() {
			if !a.stunde.Before(irisBeginn.Add(3 * time.Hour)) {
				gesehen = a.zeit
			}
			continue
		}
		if a.stunde.After(gesehen.Add(2 * time.Hour)) {
			geprueft++
			if a.zeit.After(a.stunde) {
				t.Fatalf("Plan für %s erst um %s, obwohl der Zug seit %s bekannt ist", a.stunde, a.zeit, gesehen)
			}
		}
	}
	if geprueft < 5 {
		t.Fatalf("nur %d Pläne nach dem ersten Zug (%s)", geprueft, gesehen)
	}
}

// Nach der Übernahme von einem anderen Sammler fragt die Quelle nicht noch einmal nach allem und zuerst dort, wo Züge fahren.
func TestIRISMachtNachNeustartWeiter(t *testing.T) {
	w := neueWelt(t)
	w.takt("100", irisBeginn, 10*time.Minute, 60)
	jetzt := irisBeginn.Add(5 * time.Hour)
	alle := []string{"100"}
	for i := range 50 {
		alle = append(alle, fmt.Sprint(900+i))
	}
	for _, eva := range alle {
		for h := int64(-irisPlanZurueck); h <= 2; h++ {
			groesse := int64(13)
			if eva == "100" {
				groesse = 6 * irisBytesJeZug
			}
			w.gemerkt[irisPlanStrom(eva, irisStunde(jetzt)+h)] = abruf.StromZustand{LetzterErfolg: jetzt.Add(-time.Hour), Groesse: groesse}
		}
		w.gemerkt["fchg/"+eva] = abruf.StromZustand{LetzterErfolg: jetzt.Add(-50 * time.Minute)}
	}
	w.laufe(w.quelle(2, alle...), jetzt, 5*time.Minute)
	for _, a := range w.abrufe[:2] {
		if a.eva != "100" {
			t.Fatalf("zuerst %+v statt der Station mit Zügen", a)
		}
	}
	for _, a := range w.abrufe {
		if a.eva != "100" {
			t.Fatalf("noch einmal geholt: %+v", a)
		}
	}
}

// Fährt an einer Station nur alle paar Tage ein Zug, weiß das auch ein neu gestarteter Sammler noch.
func TestIRISMerktSichStationenMitVerkehr(t *testing.T) {
	w := neueWelt(t)
	w.takt("100", irisBeginn, 10*time.Minute, 6)
	w.laufe(w.quelle(1, "100", "900"), irisBeginn, 2*time.Hour)
	for k := range w.gemerkt {
		if !strings.HasPrefix(k, irisVerkehrStrom) {
			delete(w.gemerkt, k)
		}
	}
	q := w.quelle(1, "100", "900")
	jetzt := irisBeginn.Add(80 * time.Hour)
	w.laufe(q, jetzt, time.Second)
	if !q.nachEVA["100"].faehrt(jetzt) || q.nachEVA["900"].faehrt(jetzt) {
		t.Fatalf("gemerkt: %v", w.gemerkt)
	}
}

// Was scheitert, kommt wieder dran; nur einen Plan, den IRIS nicht hat, fragt niemand noch einmal.
func TestIRISWiederholtGescheiterte(t *testing.T) {
	w := neueWelt(t)
	w.takt("100", irisBeginn, 10*time.Minute, 60)
	stoerung := true
	w.kaputt = func(strom string) *abruf.Fehler {
		switch {
		case strings.HasPrefix(strom, "plan/200"):
			return &abruf.Fehler{Art: abruf.FehlerAnfrage, Status: 404}
		case stoerung:
			return &abruf.Fehler{Art: abruf.FehlerServer, Status: 503}
		}
		return nil
	}
	q := w.quelle(4, "100", "200")
	w.laufe(q, irisBeginn, 10*time.Minute)
	stoerung = false
	vorher := len(w.abrufe)
	w.laufe(q, irisBeginn.Add(10*time.Minute), 20*time.Minute)
	arten := map[string]int{}
	for _, a := range w.abrufe[vorher:] {
		if a.eva == "100" {
			arten[a.art]++
		}
	}
	if arten["plan"] != 1+q.e.PlanVorlaufStunden || arten["fchg"] == 0 {
		t.Fatalf("nach der Störung geholt: %v", arten)
	}
	if n := len(w.von("200", "plan")); n != 1+q.e.PlanVorlaufStunden {
		t.Fatalf("Pläne, die es nicht gibt, %d Mal gefragt", n)
	}
}

// Baue verpackt den Holer; der Zustand früherer Abrufe muss trotzdem bei der Quelle ankommen.
func TestBaueGibtIRISDasGedaechtnis(t *testing.T) {
	q, err := Baue("iris", irisEinst(), abruf.NeuerClient(time.Second, 1<<20, "test", nil))
	if err != nil || q.(*IRIS).g == nil {
		t.Fatalf("ohne Gedächtnis: %v", err)
	}
}

// Nach einer Pause, die länger ist als das Fenster von rchg, fragt der Sammler wieder nach allem.
func TestIRISNachPauseWiederAlles(t *testing.T) {
	w := neueWelt(t)
	w.takt("100", irisBeginn, 2*time.Minute, 60)
	q := w.quelle(1, "100")
	w.laufe(q, irisBeginn, 5*time.Minute)
	if a := w.von("100", "fchg", "rchg"); a[len(a)-1].art != "rchg" {
		t.Fatalf("vor der Pause: %+v", a)
	}
	vorher := len(w.abrufe)
	w.laufe(q, irisBeginn.Add(8*time.Minute), time.Second)
	if a := w.abrufe[vorher:]; len(a) != 1 || a[0].art != "fchg" {
		t.Fatalf("nach der Pause: %+v", a)
	}
}

// In der Nacht, in der die Sommerzeit endet, gibt es die Stunde 02 zweimal, ihren Plan nur einmal.
func TestIRISHoltPlanDerDoppeltenStundeEinmal(t *testing.T) {
	w := neueWelt(t)
	beginn := time.Date(2026, 10, 24, 22, 0, 0, 0, time.UTC)
	w.takt("100", beginn, 10*time.Minute, 60)
	w.laufe(w.quelle(1, "100"), beginn, 5*time.Hour)
	je := map[string]int{}
	for _, a := range w.von("100", "plan") {
		je[a.stunde.In(irisZone).Format("060102/15")]++
	}
	if len(je) < 6 {
		t.Fatalf("Pläne: %v", je)
	}
	for k, n := range je {
		if n != 1 {
			t.Fatalf("Plan %s %d Mal geholt", k, n)
		}
	}
}

// Auch wenn die Abrufe den ganzen Tag nicht reichen, kommt eine stille Station dran, bevor fchg ihre Züge vergisst.
func TestIRISVergisstStilleStationNicht(t *testing.T) {
	w := neueWelt(t)
	liste := []string{"900"}
	for i := range 110 {
		eva := fmt.Sprint(100 + i)
		liste = append(liste, eva)
		w.takt(eva, irisBeginn, 3*time.Minute, 20*32)
	}
	q := w.quelle(1, liste...)
	q.e.Intervall = einstellungen.Dauer(10 * time.Second)
	w.laufe(q, irisBeginn, 30*time.Hour)
	vorher := irisBeginn
	for _, a := range append(w.von("900", "fchg", "rchg"), weltAbruf{zeit: irisBeginn.Add(30 * time.Hour)}) {
		if d := a.zeit.Sub(vorher); d > 11*time.Hour {
			t.Fatalf("%s ohne Abruf vor %s", d, a.zeit)
		}
		vorher = a.zeit
	}
}
