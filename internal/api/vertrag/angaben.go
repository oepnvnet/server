package vertrag

import (
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Angaben sind die geprüften Parameter einer Frage, mit den Vorgaben für die fehlenden.
type Angaben struct {
	e *Endpunkt
	w map[string]string
}

func fehler(p, hilfe, format string, a ...any) *Fehler {
	return &Fehler{Fehler: fmt.Sprintf(format, a...), Hilfe: hilfe, Art: "eingabe", Parameter: p}
}

// BeispielPfad ist ein Aufruf des Endpunkts, der funktioniert.
func (e *Endpunkt) BeispielPfad() string { return e.Pfad() + Abfrage(e.Beispiel...) }

// Abfrage baut den Teil einer Adresse ab dem Fragezeichen aus Name, Wert, Name, Wert, in dieser Reihenfolge.
func Abfrage(paare ...string) string {
	var b strings.Builder
	for i := 0; i+1 < len(paare); i += 2 {
		b.WriteString(map[bool]string{true: "?", false: "&"}[i == 0])
		b.WriteString(url.QueryEscape(paare[i]) + "=" + strings.ReplaceAll(url.QueryEscape(paare[i+1]), "+", "%20"))
	}
	return b.String()
}

// maxText: längere Texte sucht niemand; die Grenze hält Abfragen klein.
const maxText = 200

// Lies prüft die Parameter q gegen die Beschreibung des Endpunkts. Unbekannte Namen sind ein Fehler: Ein Tippfehler soll
// nicht still eine andere Frage beantworten.
func (e *Endpunkt) Lies(q url.Values) (Angaben, *Fehler) {
	a := Angaben{e: e, w: map[string]string{}}
	namen := make([]string, 0, len(q))
	for n := range q {
		namen = append(namen, n)
	}
	slices.Sort(namen)
	for _, n := range namen {
		p := e.parameter(n)
		if p == nil {
			var gibt []string
			for _, x := range e.Parameter {
				gibt = append(gibt, x.Name)
			}
			hilfe := e.Pfad() + " hat keine Parameter."
			if len(gibt) > 0 {
				hilfe = "Es gibt: " + strings.Join(gibt, ", ") + ". Beispiel: " + e.BeispielPfad()
			}
			return a, fehler(n, hilfe, "Den Parameter „%s“ gibt es hier nicht.", n)
		}
		if len(q[n]) > 1 {
			return a, fehler(n, "Gib ihn einmal an und frag für den zweiten Wert noch einmal.", "Der Parameter „%s“ steht mehrmals in der Adresse.", n)
		}
		w := strings.TrimSpace(q.Get(n))
		if w == "" {
			continue // wie weggelassen
		}
		if f := p.pruefe(w); f != nil {
			return a, f
		}
		a.w[n] = w
	}
	for _, p := range e.Parameter {
		if a.w[p.Name] != "" {
			continue
		}
		if p.Pflicht {
			return a, fehler(p.Name, "Beispiel: "+e.BeispielPfad(), "Der Parameter „%s“ fehlt (%s).", p.Name, p.Text)
		}
		if p.Vorgabe != "" {
			a.w[p.Name] = p.Vorgabe
		}
	}
	return a, nil
}

func (p *Parameter) pruefe(w string) *Fehler {
	switch p.Typ {
	case Text:
		if len([]rune(w)) > maxText {
			return fehler(p.Name, "Ein Name genügt, etwa „"+p.Beispiel+"“.", "„%s“ ist länger als %d Zeichen.", p.Name, maxText)
		}
	case Zahl:
		n, err := strconv.Atoi(w)
		if err != nil || n < p.Min || n > p.Max {
			return fehler(p.Name, fmt.Sprintf("Eine ganze Zahl von %d bis %d angeben.", p.Min, p.Max), "%s=%s passt nicht.", p.Name, w)
		}
	case Wahl:
		if !slices.Contains(p.Werte, w) {
			return fehler(p.Name, "Möglich sind: "+strings.Join(p.Werte, ", ")+".", "%s=%s gibt es nicht.", p.Name, w)
		}
	case Tag:
		if _, err := time.Parse(time.DateOnly, w); err != nil && w != "heute" && w != "gestern" {
			return fehler(p.Name, "Form: JJJJ-MM-TT, etwa "+p.Beispiel+", oder heute oder gestern.", "%s=%s ist kein Tag.", p.Name, w)
		}
	case Moment:
		if _, err := liesZeit(w, time.UTC); err != nil && w != "jetzt" {
			return fehler(p.Name, "Form: "+p.Beispiel+" (deutsche Zeit) oder mit Zeitzone 2026-12-18T08:00:00+01:00. Ein + in der Adresse schreibt man %2B.", "%s=%s ist keine Zeit.", p.Name, w)
		}
	}
	return nil
}

func liesZeit(s string, zone *time.Location) (t time.Time, err error) {
	if t, err = time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	if i := len(s) - 6; i > 10 && s[i] == ' ' && s[10] == 'T' { // ein + ohne %2B kommt als Leerzeichen an
		return time.Parse(time.RFC3339, s[:i]+"+"+s[i+1:])
	}
	for _, form := range []string{"2006-01-02T15:04", "2006-01-02 15:04", "2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if t, err = time.ParseInLocation(form, s, zone); err == nil {
			return t, nil
		}
	}
	return t, err
}

// Text liefert einen Parameter, leer wenn er fehlt.
func (a Angaben) Text(name string) string { return a.w[name] }

// Zahl liefert einen Parameter vom Typ Zahl, 0 wenn er fehlt.
func (a Angaben) Zahl(name string) int {
	n, _ := strconv.Atoi(a.w[name])
	return n
}

// Tag liefert einen Tag als JJJJ-MM-TT; heute und gestern gelten in der Zone von jetzt.
func (a Angaben) Tag(name string, jetzt time.Time) string {
	switch w := a.w[name]; w {
	case "heute":
		return jetzt.Format(time.DateOnly)
	case "gestern":
		return jetzt.AddDate(0, 0, -1).Format(time.DateOnly)
	default:
		return w
	}
}

// Relativ meldet, ob die Frage heute, gestern oder jetzt meint, auch durch eine Vorgabe: Dann ändert sich ihre Antwort mit
// dem Tag, obwohl die Adresse gleich bleibt.
func (a Angaben) Relativ() bool {
	return slices.ContainsFunc(a.e.Parameter, func(p Parameter) bool {
		w := a.w[p.Name]
		return p.Typ == Tag && (w == "heute" || w == "gestern") || p.Typ == Moment && w == "jetzt"
	})
}

// Zeit liefert einen Zeitpunkt; Angaben ohne Zeitzone gelten in der Zone von jetzt.
func (a Angaben) Zeit(name string, jetzt time.Time) time.Time {
	t, err := liesZeit(a.w[name], jetzt.Location())
	if err != nil {
		return jetzt
	}
	return t.In(jetzt.Location())
}

// Schluessel nennt die Frage eindeutig: gleiche Angaben in anderer Reihenfolge ergeben denselben Schlüssel.
func (a Angaben) Schluessel() string {
	var b strings.Builder
	b.WriteString(a.e.Name)
	for _, p := range a.e.Parameter {
		if w := a.w[p.Name]; w != "" {
			b.WriteString("|" + p.Name + "=" + w)
		}
	}
	return b.String()
}

// Mit liefert die Adresse derselben Frage mit anderen Werten (Name, Wert, Name, Wert), für die nächste Seite.
func (a Angaben) Mit(anders ...string) string {
	var paare []string
	for _, p := range a.e.Parameter {
		w := a.w[p.Name]
		if w == p.Vorgabe {
			w = ""
		}
		for i := 0; i+1 < len(anders); i += 2 {
			if anders[i] == p.Name {
				w = anders[i+1]
			}
		}
		if w != "" {
			paare = append(paare, p.Name, w)
		}
	}
	return a.e.Pfad() + Abfrage(paare...)
}
