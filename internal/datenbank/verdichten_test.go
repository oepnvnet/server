package datenbank

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// teile zerlegt einen SELECT-Teil an den Kommas außerhalb von Klammern und Anführungszeichen.
func teile(s string) []string {
	var r []string
	tiefe, start, text := 0, 0, false
	for i, c := range s {
		switch {
		case c == '\'':
			text = !text
		case text:
		case c == '(' || c == '[':
			tiefe++
		case c == ')' || c == ']':
			tiefe--
		case c == ',' && tiefe == 0:
			r = append(r, strings.TrimSpace(s[start:i]))
			start = i + 1
		}
	}
	return append(r, strings.TrimSpace(s[start:]))
}

// Jede verdichtete Tabelle bekommt für jede Spalte genau einen Wert, in der Reihenfolge der Spaltenliste: sonst
// landen Zählwerte in falschen Spalten, ohne dass die Datenbank etwas bemerkt (alle sind Zahlen).
func TestVerdichtungenPassenZuDenSpalten(t *testing.T) {
	gesehen := map[string]bool{}
	for _, v := range Verdichtungen {
		gesehen[v.Tabelle] = true
		werte := teile(v.Schluessel)
		if v.Vorwerte != "" {
			werte = append(werte, teile(v.Vorwerte)...)
		}
		werte = append(werte, teile(zaehlwerte)...)
		if len(werte) != len(Spalten[v.Tabelle]) {
			t.Errorf("%s: %d Werte für %d Spalten: %v", v.Tabelle, len(werte), len(Spalten[v.Tabelle]), werte)
		}
	}
	if !gesehen["ankunft_tag"] {
		t.Fatal("ankunft_tag fehlt in Verdichtungen")
	}
	// ankunft_tag: Tag, Fahrten, ausgefallene Fahrten, dann die gemeinsamen Zählwerte
	for _, v := range Verdichtungen {
		if v.Tabelle != "ankunft_tag" {
			continue
		}
		s := Spalten[v.Tabelle]
		if s[0] != "tag" || s[1] != "fahrten" || s[2] != "fahrten_ausgefallen" || s[len(s)-1] != "verteilung" {
			t.Fatalf("Spalten: %v", s)
		}
		if !strings.Contains(v.Vorwerte, "uniqExact(fahrt)") || !strings.Contains(v.Vorwerte, "uniqExactIf(fahrt") {
			t.Fatalf("Vorwerte: %s", v.Vorwerte)
		}
	}
}

// deploy/zweit/neuaufbau.sh tauscht die Datenbanken erst, wenn jeder Tag in jeder gerechneten Tabelle stimmt. Eine neue Tabelle,
// die dort niemand einträgt, ginge ungeprüft live.
func TestNeuaufbauPrueftJedeTabelle(t *testing.T) {
	skript, err := os.ReadFile("../../deploy/zweit/neuaufbau.sh")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^VERDICHTET="([^"]+)"$`).FindSubmatch(skript)
	if m == nil {
		t.Fatal("VERDICHTET fehlt in neuaufbau.sh")
	}
	geprueft := strings.Fields(string(m[1]))
	var soll []string
	for _, v := range Verdichtungen {
		soll = append(soll, v.Tabelle)
	}
	slices.Sort(soll)
	if ist := slices.Sorted(slices.Values(geprueft)); !slices.Equal(ist, soll) {
		t.Errorf("neuaufbau.sh prüft %v, verdichtet werden %v", ist, soll)
	}
	if !strings.Contains(string(skript), GleisHalte("betriebstag = '$tag'")) {
		t.Error("neuaufbau.sh rechnet gleis_tag nicht mit der Abfrage von GleisHalte nach (schlechte_gleise)")
	}
	// jede Tabelle mit einem Tag je Zeile ist geprüft oder steht hier mit dem Grund, warum nicht
	ohne := map[string]string{
		"gleis_tag":          "eigene Prüfung (schlechte_gleise)",
		"ankunft":            "daran misst neuaufbau.sh die übrigen",
		"ankunft_lauf":       "der Stand je Tag, neuaufbau.sh liest ihn",
		"verarbeitung_stand": "der Stand je Quelle, neuaufbau.sh liest ihn",
		"quarantaene":        "Protokoll, tag ist der des Rohsegments",
		"nutzung":            "Zähler der Besucher, zieht beim Tausch um",
		"reise_zeiten":       "Zwischenspeicher, entsteht bei der nächsten Frage neu",
		"umwelt_kalender":    "Kalender, reicht in die Zukunft",
		"zusammenhang_tag":   "rechnet der Verarbeiter nach dem Tausch aus den fertigen Fakten",
		"zusammenhang_lauf":  "Stand dazu",
	}
	for _, x := range regexp.MustCompile(`(?s)CREATE TABLE IF NOT EXISTS (\w+) \((.*?)\n\) ENGINE`).FindAllStringSubmatch(schemaSQL, -1) {
		if name := x[1]; regexp.MustCompile(`(?m)^\s+tag Date`).MatchString(x[2]) && !slices.Contains(geprueft, name) && ohne[name] == "" {
			t.Errorf("Tabelle %s hat Zeilen je Tag, neuaufbau.sh prüft sie nicht: in VERDICHTET oder mit eigener Prüfung ergänzen, sonst hier mit Grund ausnehmen", name)
		}
	}
}
