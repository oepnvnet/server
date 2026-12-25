package zusammenhang

import (
	"context"
	"math"
	"testing"
	"time"
)

// Von den Fakten bis zur Antwort, mit bekannter Wirkung: In Kassel regnet es jeden dritten Tag, dann sind 30 statt 10 % der
// Busse zu spät. In Wuppertal ist jeden fünften Tag ein Heimspiel, in der Stunde davor sind 40 statt 20 % zu spät.
func TestZusammenhaengeEcht(t *testing.T) {
	w := neueWelt(t, "regen", "sturm", "frost", "schnee", "spiel", "ferien", "feiertag")
	w.quellen()
	w.stationen()
	const tage = 56 // zwei ganze Abschnitte: jedes Spiel hat drei gleiche Wochentage ohne Spiel
	anfang := time.Date(2026, 10, 18, 0, 0, 0, 0, time.UTC)
	var alle []time.Time
	var spiele []partie
	for i := range tage {
		tag := anfang.AddDate(0, 0, i)
		alle = append(alle, tag)
		regnet, spielt := i%3 == 0, i%5 == 0
		for n := range 25 {
			bus, tram := 1, 2
			if regnet {
				bus = 3
			}
			if spielt {
				tram = 4
				if n == 0 {
					spiele = append(spiele, partie{nr: i, tag: tag, stunde: 17, beendet: true})
				}
			}
			w.halt(tag, 16, "06611000", "K"+string(rune('a'+n)), kassel, 10, bus)
			w.halt(tag, 16, "05124000", "W"+string(rune('a'+n)), stadion, 10, tram)
		}
		mm := float32(0)
		if regnet {
			mm = 1.5
		}
		w.wetter(tag, mm, w.uhr)
	}
	w.wetter(anfang.AddDate(0, 0, tage), 0, w.uhr)
	w.schliesse(alle...)
	w.spielplan(w.uhr, spiele...)

	// alle Tage nur für Regen und Spiel; von den übrigen Fragen einer, damit ihre Abfragen einmal laufen
	var beide []frage
	for _, f := range w.l.fragen {
		if f.name == "regen" || f.name == "spiel" {
			beide = append(beide, f)
		} else if err := w.l.rechneTag(t.Context(), f, anfang, false); err != nil {
			t.Fatal(err)
		}
	}
	w.l.fragen = beide
	antwort := func() map[string]Aussage {
		t.Helper()
		w.runde()
		a, err := Neueste(context.Background(), w.ch)
		if err != nil || a == nil {
			t.Fatal(a, err)
		}
		if a.Von != "2026-10-18" || a.Bis != "2026-12-12" || a.ToleranzMin != 5 {
			t.Fatalf("Zeitraum: %+v", a)
		}
		m := map[string]Aussage{}
		for _, x := range a.Aussagen {
			m[x.Frage+"/"+x.Art] = x
		}
		return m
	}
	m := antwort()
	if len(m) != 2 {
		t.Fatalf("%d Aussagen, erwartet Regen und Spiel: %+v; verworfen: %s", len(m), m, w.wert("SELECT verworfen FROM zusammenhang_aussage ORDER BY stand DESC LIMIT 1"))
	}
	regen, spiel := m["regen/bus"], m["spiel/bus"]
	if regen.Mit != 30 || regen.Ohne != 10 || regen.Unterschied != 20 || regen.Tage != 19 || regen.Vergleichstage != 37 || len(regen.Haelften) != 2 || len(regen.Quellen) != 1 {
		t.Fatalf("Regen: %+v", regen)
	}
	if s := regen.Teile["staerke"]; len(s) != 1 || s[0].Wert != 3 || s[0].Mit != 30 {
		t.Fatalf("Stärke: %+v", s)
	}
	if spiel.Mit != 40 || spiel.Ohne != 20 || spiel.Tage != 12 || spiel.Quellen[0].Name != "OpenLigaDB (ODbL)" {
		t.Fatalf("Spiel: %+v", spiel)
	}
	if s := spiel.Teile["stunde"]; len(s) != 1 || s[0].Wert != -1 || math.Abs(s[0].Unterschied-20) > 0.01 {
		t.Fatalf("Stunde vor dem Anstoß: %+v", s)
	}
	if s := spiel.Teile["entfernung"]; len(s) != 1 || s[0].Wert != 0 {
		t.Fatalf("Entfernung: %+v", s)
	}

	// neu geschriebene Fakten eines Tages: Er rechnet neu, ohne doppelt zu zählen
	w.schreibe("ankunft_lauf", []any{anfang, "test", anfang, uint8(1), uint64(200), w.uhr.Add(time.Minute)})
	w.schreibe("umwelt_quelle", []any{"openligadb", "openligadb", "Lizenz", "OpenLigaDB (ODbL)", "", uint8(0), w.uhr.Add(time.Minute)})
	m = antwort()
	if m["regen/bus"].Mit != 30 || m["regen/bus"].Tage != 19 {
		t.Fatalf("nach dem Neuschreiben: %+v", m["regen/bus"])
	}
	if _, da := m["spiel/bus"]; da {
		t.Fatal("Aussage aus einer nicht öffentlichen Quelle ausgeliefert")
	}
	if n := w.wert("SELECT count() FROM zusammenhang_tag WHERE frage = 'regen' AND tag = '2026-10-18'"); n != "1" {
		t.Fatalf("%s Zeilen des neu gerechneten Tages, erwartet 1", n)
	}
}
