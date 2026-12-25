package main

import (
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/oepnvnet/server/internal/api/vertrag"
)

// tabelle setzt Zeilen in Spalten; leere Spalten fallen weg.
type tabelle struct {
	kopf   []string
	zeilen [][]string
}

func (t *tabelle) zeile(z ...string) { t.zeilen = append(t.zeilen, z) }

func (t *tabelle) drucke(w io.Writer) {
	if len(t.zeilen) == 0 {
		return
	}
	var da []int
	for i := range t.kopf {
		for _, z := range t.zeilen {
			if z[i] != "" {
				da = append(da, i)
				break
			}
		}
	}
	alle := append([][]string{t.kopf}, t.zeilen...)
	breite := make([]int, len(t.kopf))
	for _, z := range alle {
		for _, i := range da {
			breite[i] = max(breite[i], utf8.RuneCountInString(z[i]))
		}
	}
	for _, z := range alle {
		var b strings.Builder
		for _, i := range da {
			b.WriteString(z[i] + strings.Repeat(" ", breite[i]+2-utf8.RuneCountInString(z[i])))
		}
		fmt.Fprintln(w, strings.TrimRight(b.String(), " "))
	}
}

func komma(x *float64, einheit string) string {
	if x == nil {
		return ""
	}
	return strings.Replace(fmt.Sprintf("%.1f", *x), ".", ",", 1) + einheit
}

func tausender(n uint64) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "." + s[i:]
	}
	return s
}

func uhr(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format("15:04")
}

func spaeter(min *int) string {
	switch {
	case min == nil:
		return ""
	case *min == 0:
		return "pünktlich"
	}
	return fmt.Sprintf("%+d min", *min)
}

func text(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func gleis(g, neu *string) string {
	if neu != nil {
		return *neu + " statt " + text(g)
	}
	return text(g)
}

var verkehrsmittelText = map[string]string{"zug": "Züge", "sbahn": "S-Bahn", "stadtbahn": "U-Bahn und Straßenbahn", "bus": "Bus", "faehre": "Fähre", "sonst": "Sonstige"}

var statusText = map[string]string{"faellt_aus": "fällt aus", "haelt_nicht": "hält hier nicht", "unbekannt": "keine Echtzeit"}

func tagText(tag string) string {
	t, err := time.Parse(time.DateOnly, tag)
	if err != nil {
		return tag
	}
	return t.Format("02.01.2006")
}

func zeitraum(von, bis string) string {
	if von == bis {
		return "am " + tagText(von)
	}
	return "vom " + tagText(von) + " bis " + tagText(bis)
}

// drucke gibt die Antwort als Text für Menschen aus.
func drucke(w io.Writer, e *vertrag.Endpunkt, roh []byte) error {
	ziel := reflect.New(reflect.TypeOf(e.Antwort)).Interface()
	if err := json.Unmarshal(roh, ziel); err != nil {
		return err
	}
	vertrag.SaubereTexte(ziel)
	var hinweise []string
	var weiter *string
	switch a := ziel.(type) {
	case *vertrag.Suche:
		t := tabelle{kopf: []string{"Art", "Name", "Wo"}}
		for _, x := range a.Treffer {
			wo := x.Ort
			switch x.Art {
			case "ort":
				wo = strings.Trim(x.Kreis+", "+x.Land, ", ")
			case "zug":
				wo = x.Von + " – " + x.Nach
			}
			t.zeile(x.Art, x.Name, wo)
		}
		if t.drucke(w); len(a.Treffer) == 0 {
			fmt.Fprintln(w, "Nichts gefunden. Weniger Wörter oder nur den Anfang eingeben.")
		}
		weiter = a.Weiter
	case *vertrag.Abfahrten:
		was, wohin := "Abfahrten", "Nach"
		if a.Richtung == "ankunft" {
			was, wohin = "Ankünfte", "Aus"
		}
		fmt.Fprintf(w, "%s, %s ab %s Uhr\n\n", a.Halt.Name, was, a.Ab.Format("02.01.2006 15:04"))
		t := tabelle{kopf: []string{"Plan", "Echt", "", "Zug", wohin, "Gleis"}}
		for _, x := range a.Abfahrten {
			lage := spaeter(x.VerspaetungMin)
			if s := statusText[x.Status]; s != "" {
				lage = s
			}
			ziel := x.Ziel
			if x.EndetIn != nil {
				ziel = *x.EndetIn + " statt " + ziel
			}
			if x.BeginntIn != nil {
				ziel = *x.BeginntIn + " statt " + ziel
			}
			t.zeile(uhr(&x.Geplant), uhr(x.Tatsaechlich), lage, x.Zug, ziel, gleis(x.Gleis, x.GleisNeu))
		}
		t.drucke(w)
		hinweise, weiter = a.Hinweise, a.Weiter
	case *vertrag.Puenktlichkeit:
		var teile []string
		for _, s := range []string{a.Gefragt.Zug, a.Gefragt.Linie, a.Gefragt.Halt, a.Gefragt.Ort, verkehrsmittelText[a.Gefragt.Verkehrsmittel]} {
			if s != "" {
				teile = append(teile, s)
			}
		}
		if len(teile) == 0 {
			teile = []string{"Deutschland"}
		}
		fmt.Fprintf(w, "%s, %s (pünktlich: höchstens %d min später)\n\n", strings.Join(teile, ", "), zeitraum(a.Von, a.Bis), a.PuenktlichBisMin)
		t := tabelle{kopf: []string{map[string]string{"stunde": "Ab", "wochentag": "Tag", "tag": "Tag"}[a.Je], "Pünktlich", "Verspätung", "Ausgefallen", "Halte"}}
		zeile := func(name string, k vertrag.Kennzahlen) {
			t.zeile(name, komma(k.PuenktlichProzent, " %"), komma(k.VerspaetungMittelMin, " min"), komma(k.AusgefallenProzent, " %"), tausender(k.HalteMitEchtzeit))
		}
		for _, x := range a.Werte {
			zeile(map[bool]string{true: tagText(x.Wert), false: x.Wert}[a.Je == "tag"], x.Kennzahlen)
		}
		zeile(map[bool]string{true: "gesamt"}[len(a.Werte) > 0], a.Gesamt)
		t.drucke(w)
		hinweise = a.Hinweise
	case *vertrag.Fahrt:
		fmt.Fprintf(w, "%s von %s nach %s am %s", a.Zug, a.Von, a.Nach, tagText(a.Tag))
		switch {
		case a.FaelltAus:
			fmt.Fprint(w, ": fällt aus")
		case !a.Echtzeit:
			fmt.Fprint(w, ": keine Echtzeit")
		}
		fmt.Fprint(w, "\n\n")
		t := tabelle{kopf: []string{"Halt", "An", "", "Ab", "", "Gleis"}}
		zelle := func(z *vertrag.Zeiten) (string, string) {
			if z == nil {
				return "", ""
			}
			if z.Entfaellt {
				return uhr(&z.Geplant), "entfällt"
			}
			return uhr(&z.Geplant), spaeter(z.VerspaetungMin)
		}
		for _, h := range a.Halte {
			an, anS := zelle(h.Ankunft)
			ab, abS := zelle(h.Abfahrt)
			t.zeile(h.Name, an, anS, ab, abS, gleis(h.Gleis, h.GleisNeu))
		}
		t.drucke(w)
		if len(a.Weitere) > 0 {
			hinweise = append(hinweise, "Unter diesem Namen fahren an dem Tag weitere: oepnv fahrt --fahrt "+a.Weitere[0])
		}
	case *vertrag.Reise:
		fmt.Fprintf(w, "%s – %s, nachgefahren an %d %s\n\n", a.Von, a.Nach, len(a.Tage), map[bool]string{true: "Tag", false: "Tagen"}[len(a.Tage) == 1])
		t := tabelle{kopf: []string{"Ab", "Mit", "Umstieg", "Laut Plan", "Meist", "Pünktlich", "Anschluss verpasst", "Rang"}}
		dauer := func(m *int) string {
			if m == nil {
				return "nie angekommen"
			}
			return fmt.Sprintf("%d:%02d h", *m/60, *m%60)
		}
		for _, v := range a.Verbindungen {
			verpasst := ""
			if v.AnschlussVerpasstTage > 0 {
				verpasst = fmt.Sprintf("%d-mal", v.AnschlussVerpasstTage)
			}
			t.zeile(v.Ab, strings.Join(v.Zuege, ", "), strings.Join(v.UmstiegIn, ", "), dauer(&v.DauerGeplantMin), dauer(v.DauerMeistMin), fmt.Sprintf("%d von %d Tagen", v.PuenktlichTage, v.Tage), verpasst, fmt.Sprint(v.Rang))
		}
		t.drucke(w)
		hinweise = a.Hinweise
	case *vertrag.Aufzuege:
		wo := "In Deutschland"
		if a.Halt != nil {
			wo = a.Halt.Name
		}
		fmt.Fprintf(w, "%s: %d von %d stehen still (Stand %s Uhr)\n\n", wo, a.AusserBetrieb, a.Gesamt, a.Stand.Format("02.01.2006 15:04"))
		t := tabelle{kopf: []string{"Art", "Bahnhof", "Wo", "Zustand"}}
		for _, x := range a.Anlagen {
			zustand := "keine Meldung"
			if x.InBetrieb != nil {
				if zustand = "läuft"; !*x.InBetrieb {
					if zustand = "steht still"; x.AusSeit != nil {
						zustand += " seit " + x.AusSeit.Format("02.01. 15:04")
					}
				}
			}
			bahnhof := x.Halt
			if a.Halt != nil {
				bahnhof = ""
			}
			t.zeile(map[string]string{"aufzug": "Aufzug", "rolltreppe": "Rolltreppe"}[x.Art], bahnhof, x.Beschreibung, zustand)
		}
		t.drucke(w)
		weiter = a.Weiter
	case *vertrag.Daten:
		fmt.Fprintf(w, "Zahlen gibt es %s.\n\nEchtzeit in den letzten sieben Tagen:\n\n", zeitraum(a.Von, a.Bis))
		t := tabelle{kopf: []string{"", "Mit Echtzeit", "Halte"}}
		for _, x := range append(a.Verkehrsmittel, a.Laender...) {
			t.zeile(x.Name, komma(x.EchtzeitProzent, " %"), tausender(x.Halte))
		}
		t.drucke(w)
		fmt.Fprint(w, "\nQuellen:\n\n")
		q := tabelle{kopf: []string{"Von", "Inhalt", "Lizenz"}}
		for _, x := range a.Quellen {
			q.zeile(x.Name, x.Inhalt, x.Lizenz)
		}
		q.drucke(w)
		fmt.Fprintf(w, "\nSo nennst du die Daten:\n%s\n", a.Nennung)
	default:
		var b strings.Builder
		enc := json.NewEncoder(&b)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		enc.Encode(ziel)
		fmt.Fprint(w, b.String())
	}
	for i, h := range hinweise {
		if i == 0 {
			fmt.Fprintln(w)
		}
		fmt.Fprintln(w, h)
	}
	if weiter != nil {
		_, ab, _ := strings.Cut(*weiter, "ab_eintrag=")
		ab, _, _ = strings.Cut(ab, "&")
		fmt.Fprintf(w, "\nEs gibt mehr: denselben Befehl mit --ab-eintrag %s\n", ab)
	}
	return nil
}
