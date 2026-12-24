// Package gattung ordnet Fahrten nach Linienname und Verkehrsart (GTFS route_type) einer Gattung
// (ICE, RE, S-Bahn, Bus …) und einem Bereich (Fernverkehr, Nahverkehr) zu. Die Regeln stehen in den
// Einstellungen (auskunft.gattungen); die erste passende Regel gilt.
package gattung

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// OhneZuordnung heißen Gattung und Bereich einer Fahrt, auf die keine Regel passt.
const OhneZuordnung = "ohne Zuordnung"

// Regel ist ein Eintrag „Gattung|Bereich|Verkehrsarten|Muster“.
type Regel struct {
	Gattung, Bereich string
	Typen            [][2]int // Verkehrsarten als Bereiche (einschließlich); leer: alle
	Muster           string   // regulärer Ausdruck (RE2) auf den Liniennamen; leer: alle
	re               *regexp.Regexp
}

// Regeln gelten in ihrer Reihenfolge.
type Regeln []Regel

// Lies prüft die Einträge und liefert die Regeln.
func Lies(eintraege []string) (Regeln, error) {
	var r Regeln
	for _, s := range eintraege {
		teile := strings.SplitN(s, "|", 4) // das Muster darf selbst | enthalten
		if len(teile) != 4 || strings.TrimSpace(teile[0]) == "" || strings.TrimSpace(teile[1]) == "" {
			return nil, fmt.Errorf("Eintrag %q braucht die Form \"Gattung|Bereich|Verkehrsarten|Muster\", etwa \"ICE|Fernverkehr|2,100-117|^ICE( |[0-9]|$)\". Verkehrsarten und Muster dürfen leer sein.", s)
		}
		g := Regel{Gattung: strings.TrimSpace(teile[0]), Bereich: strings.TrimSpace(teile[1]), Muster: strings.TrimSpace(teile[3])}
		for _, t := range strings.Split(teile[2], ",") {
			if t = strings.TrimSpace(t); t == "" {
				continue
			}
			von, bis, istBereich := strings.Cut(t, "-")
			a, e1 := strconv.Atoi(strings.TrimSpace(von))
			b, e2 := a, error(nil)
			if istBereich {
				b, e2 = strconv.Atoi(strings.TrimSpace(bis))
			}
			if e1 != nil || e2 != nil || a < 0 || b < a {
				return nil, fmt.Errorf("Eintrag %q: Verkehrsart %q ist keine Zahl und kein Bereich wie \"100-117\".", s, t)
			}
			g.Typen = append(g.Typen, [2]int{a, b})
		}
		if g.Muster != "" {
			re, err := regexp.Compile(g.Muster)
			if err != nil {
				return nil, fmt.Errorf("Eintrag %q: Muster %q ist kein gültiger regulärer Ausdruck (%v).", s, g.Muster, err)
			}
			g.re = re
		}
		r = append(r, g)
	}
	return r, nil
}

func (g Regel) passt(linie string, typ int) bool {
	if len(g.Typen) > 0 && !slices.ContainsFunc(g.Typen, func(t [2]int) bool { return typ >= t[0] && typ <= t[1] }) {
		return false
	}
	return g.re == nil || g.re.MatchString(linie)
}

// Bestimme liefert Gattung und Bereich einer Linie.
func (r Regeln) Bestimme(linie string, typ int) (gattung, bereich string) {
	for _, g := range r {
		if g.passt(linie, typ) {
			return g.Gattung, g.Bereich
		}
	}
	return OhneZuordnung, OhneZuordnung
}

// marken sind Kürzel aus dem Fahrplan, die auf Anzeige und Fahrkarte anders stehen.
var marken = map[string]string{"THA": "Eurostar", "EST": "Eurostar", "ES": "Eurostar"}

var kuerzel = regexp.MustCompile(`^[A-Za-z]+`)

// Zugname nennt einen Zug, wie er auf der Anzeige und der Fahrkarte steht: im Fernverkehr Gattung und Zugnummer („ICE
// 556“ für die Fahrt 556 der Linie „ICE 19“), sonst die Linie („RE5“). Ohne Zugnummer bleibt es bei der Linie.
func (r Regeln) Zugname(linie string, typ int, nummer string) string {
	k := kuerzel.FindString(linie)
	if nummer == "" || k == "" {
		return linie
	}
	if _, bereich := r.Bestimme(linie, typ); bereich != "Fernverkehr" || typ != 2 && (typ < 100 || typ > 199) {
		return linie
	}
	if m, ok := marken[k]; ok {
		k = m
	}
	return k + " " + nummer
}

// Gattungen nennt die Gattungen in Reihenfolge der Regeln, zuletzt OhneZuordnung.
func (r Regeln) Gattungen() []string {
	return r.namen(func(g Regel) string { return g.Gattung })
}

// BereichJe ordnet jeder Gattung den Bereich ihrer ersten Regel zu.
func (r Regeln) BereichJe() map[string]string {
	m := map[string]string{OhneZuordnung: OhneZuordnung}
	for _, g := range r {
		if _, ok := m[g.Gattung]; !ok {
			m[g.Gattung] = g.Bereich
		}
	}
	return m
}

// Bereiche nennt die Bereiche in Reihenfolge der Regeln, zuletzt OhneZuordnung.
func (r Regeln) Bereiche() []string {
	return r.namen(func(g Regel) string { return g.Bereich })
}

func (r Regeln) namen(f func(Regel) string) []string {
	var n []string
	for _, g := range r {
		if !slices.Contains(n, f(g)) {
			n = append(n, f(g))
		}
	}
	return append(n, OhneZuordnung)
}

// SQLGattung ist der ClickHouse-Ausdruck für die Gattung; linie und typ sind Spaltenausdrücke.
func (r Regeln) SQLGattung(linie, typ string) string {
	return r.sql(linie, typ, func(g Regel) string { return g.Gattung })
}

// SQLBereich ist der ClickHouse-Ausdruck für den Bereich.
func (r Regeln) SQLBereich(linie, typ string) string {
	return r.sql(linie, typ, func(g Regel) string { return g.Bereich })
}

func (r Regeln) sql(linie, typ string, name func(Regel) string) string {
	var teile []string
	for _, g := range r {
		var bed []string
		if len(g.Typen) > 0 {
			var t []string
			for _, b := range g.Typen {
				if b[0] == b[1] {
					t = append(t, fmt.Sprintf("%s = %d", typ, b[0]))
				} else {
					t = append(t, fmt.Sprintf("%s BETWEEN %d AND %d", typ, b[0], b[1]))
				}
			}
			bed = append(bed, "("+strings.Join(t, " OR ")+")")
		}
		if g.Muster != "" {
			bed = append(bed, fmt.Sprintf("match(%s, %s)", linie, Text(g.Muster)))
		}
		if len(bed) == 0 {
			bed = []string{"1"}
		}
		teile = append(teile, strings.Join(bed, " AND "), Text(name(g)))
	}
	if len(teile) == 0 {
		return Text(OhneZuordnung)
	}
	return "multiIf(" + strings.Join(append(teile, Text(OhneZuordnung)), ", ") + ")"
}

// Text schreibt s als String-Literal für ClickHouse.
func Text(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}
