package zusammenhang

import (
	"testing"
	"time"
)

const gerechnet = "SELECT count() FROM (SELECT DISTINCT tag FROM zusammenhang_lauf WHERE frage = 'spiel')"

// Ein einziges Spiel in der Datenbank ist noch kein Spielplan: Die übrigen Heimspiele zählten sonst als Tage ohne Spiel.
func TestSpieltagWartetAufDenGanzenSpielplan(t *testing.T) {
	w := neueWelt(t, "spiel")
	w.halt(erster, 16, "05124000", "Zoo", stadion, 10, 2)
	w.schliesse(erster)
	w.spiele(w.uhr, 0, partie{nr: 1, tag: erster, stunde: 17, beendet: true})
	w.runde()
	if n := w.wert(gerechnet); n != "0" {
		t.Fatalf("%s Tage mit einem halben Spielplan gerechnet", n)
	}
	w.spielplan(w.uhr, partie{nr: 1, tag: erster, stunde: 17, beendet: true})
	w.runde()
	if n := w.wert(gerechnet); n != "1" {
		t.Fatalf("%s Tage mit vollem Spielplan gerechnet, erwartet 1", n)
	}
}

// Verlegte Spiele zählen nur am neuen Tag, auch wenn die alte Zeile in einem anderen Monat liegt.
func TestVerlegtesSpiel(t *testing.T) {
	w := neueWelt(t, "spiel")
	spaeter := erster.AddDate(0, 0, 21) // Montag, 7. Dezember
	for _, tag := range []time.Time{erster, spaeter} {
		w.halt(tag, 16, "05124000", "Zoo", stadion, 10, 2)
	}
	w.schliesse(erster, spaeter)
	w.spielplan(w.uhr, partie{nr: 1, tag: erster, stunde: 17, beendet: true})
	w.runde()
	w.spielplan(w.uhr.Add(time.Second), partie{nr: 1, tag: spaeter, stunde: 17, beendet: true})
	w.runde()
	if tage := w.wert("SELECT arrayStringConcat(groupUniqArray(toString(tag)), ' ') FROM zusammenhang_tag WHERE frage = 'spiel' AND teil > 0"); tage != "2026-12-07" {
		t.Fatalf("Spieltage: %q, erwartet nur 2026-12-07", tage)
	}
}

// Eine Station, die einmal am Tag etwas gemeldet hat, deckt den Tag nicht ab.
func TestWettertagBrauchtDenGanzenTag(t *testing.T) {
	w := neueWelt(t, "regen")
	w.stationen()
	w.halt(erster, 16, "06611000", "Hbf", kassel, 10, 2)
	w.schliesse(erster)
	for _, tag := range []time.Time{erster, erster.AddDate(0, 0, 1)} {
		w.schreibe("umwelt_punkt", []any{"dwd_zehn_tu", "temperatur_c", "1", tag, uint32(600), float32(8), w.uhr},
			[]any{"dwd_zehn_rr", "niederschlag_mm", "2", tag, uint32(600), float32(0), w.uhr}, []any{"dwd_zehn_fx", "boe_ms", "3", tag, uint32(600), float32(4), w.uhr})
	}
	const tage = "SELECT count() FROM (SELECT DISTINCT tag FROM zusammenhang_lauf WHERE frage = 'regen')"
	w.runde()
	if n := w.wert(tage); n != "0" {
		t.Fatalf("%s Tage mit einem Messwert je Station gerechnet", n)
	}
	w.wetter(erster, 0, w.uhr)
	w.wetter(erster.AddDate(0, 0, 1), 0, w.uhr)
	w.runde()
	if n := w.wert(tage); n != "1" {
		t.Fatalf("%s Tage mit ganzem Wetter gerechnet, erwartet 1", n)
	}
}

// Der DWD berichtigt Werte später. Der gerechnete Tag folgt dem neuesten Abruf, auch solange beide Zeilen in der Tabelle stehen,
// und rechnet nicht neu, wenn ein späterer Abruf dasselbe sagt.
func TestBerichtigtesWetterRechnetNeu(t *testing.T) {
	w := neueWelt(t, "regen")
	w.stationen()
	w.halt(erster, 16, "06611000", "Hbf", kassel, 10, 2)
	w.schliesse(erster)
	w.wetter(erster, 0, w.uhr)
	w.wetter(erster.AddDate(0, 0, 1), 0, w.uhr)
	w.runde()
	const teile = "SELECT arrayStringConcat(arraySort(groupArray(toString(teil))), ' ') FROM zusammenhang_tag WHERE frage = 'regen'"
	if s := w.wert(teile); s != "0" {
		t.Fatalf("trockener Tag: Teile %q", s)
	}
	for i := range 5 { // jeder Abruf nennt einen anderen Wert, der letzte 1,5 mm je Stunde
		w.wetter(erster, 6.5-float32(i+1), w.uhr.Add(time.Duration(i+1)*time.Second))
	}
	w.runde()
	if s := w.wert(teile); s != "3" {
		t.Fatalf("nach der Berichtigung auf 1,5 mm: Teile %q, erwartet 3", s)
	}
	// gelöschte Tageswerte kämen beim Rechnen wieder
	if err := w.ch.Loesche(t.Context(), "zusammenhang_tag", "frage = 'regen'"); err != nil {
		t.Fatal(err)
	}
	w.uhr = w.uhr.Add(time.Hour)
	w.wetter(erster, 1.5, w.uhr)
	w.runde()
	if n := w.wert("SELECT count() FROM zusammenhang_tag WHERE frage = 'regen'"); n != "0" {
		t.Fatal("gleiche Werte in einem neuen Abruf haben den Tag neu gerechnet")
	}
}

// Die Seite verspricht dieselben Haltestellen am selben Wochentag. Am Montag spielt die Mannschaft, dann fährt nur der Bus an
// der Haltestelle Zoo; freitags fährt der an der Haltestelle Markt. Beide liegen im selben Kilometer, vergleichbar sind sie nicht.
func TestSpielVergleichtDieselbeHaltestelleAmSelbenWochentag(t *testing.T) {
	w := neueWelt(t, "spiel")
	montag, naechster := erster, erster.AddDate(0, 0, 7)
	w.halt(montag, 16, "05124000", "Zoo", stadion, 10, 4)
	w.halt(montag.AddDate(0, 0, 4), 16, "05124000", "Markt", stadion, 10, 0) // Freitag
	w.halt(montag.AddDate(0, 0, 4), 16, "05124000", "Zoo", stadion, 10, 0)
	w.halt(naechster, 16, "05124000", "Zoo", stadion, 10, 1)
	w.halt(naechster, 16, "05124000", "Markt", stadion, 10, 10)
	w.schliesse(montag, montag.AddDate(0, 0, 4), naechster)
	w.spielplan(w.uhr, partie{nr: 1, tag: montag, stunde: 17, beendet: true})
	w.runde()
	var p pruefung
	if _, _, err := w.l.pruefe(t.Context(), w.l.fragen[0], "bus", &p); err != nil {
		t.Fatal(err)
	}
	if p.ganz.Mit != 40 || p.ganz.Ohne != 10 {
		t.Fatalf("%.0f statt %.0f %%, erwartet 40 statt 10: nur die Haltestelle Zoo am nächsten Montag", p.ganz.Mit, p.ganz.Ohne)
	}
}

// Ohne Heimspiel heißt: in keinem Stadion in der Nähe. Nebenan spielt am nächsten Montag ein anderer Verein.
func TestVergleichstagOhneSpielNebenan(t *testing.T) {
	w := neueWelt(t, "spiel")
	tage := []time.Time{erster, erster.AddDate(0, 0, 7), erster.AddDate(0, 0, 14)}
	for i, spaet := range []int{4, 10, 1} {
		w.halt(tage[i], 16, "05124000", "Zoo", stadion, 10, spaet)
	}
	w.schliesse(tage...)
	w.spielplan(w.uhr, partie{nr: 1, tag: tage[0], stunde: 17, beendet: true},
		partie{nr: 2, tag: tage[1], stunde: 17, beendet: true, ort: "Nachbarstadion", lage: [2]float32{stadion[0] + 0.03, stadion[1]}})
	w.runde()
	var p pruefung
	if _, _, err := w.l.pruefe(t.Context(), w.l.fragen[0], "bus", &p); err != nil {
		t.Fatal(err)
	}
	if n := w.wert("SELECT count() FROM zusammenhang_tag WHERE startsWith(ort, '0/Stadion am Zoo') AND tag = '2026-11-23'"); n != "0" {
		t.Fatal("der Tag mit Spiel nebenan zählt als Tag ohne Spiel")
	}
	if n := w.wert("SELECT sum(spaet) FROM zusammenhang_tag WHERE startsWith(ort, '0/Stadion am Zoo') AND teil = 0"); n != "1" {
		t.Fatalf("%s späte Busse an Vergleichstagen, erwartet 1", n)
	}
}
