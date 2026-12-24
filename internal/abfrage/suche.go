package abfrage

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/oepnvnet/server/internal/datenbank"
)

// suche zerlegt einen Suchtext in Wörter. Jedes Wort muss im Wert vorkommen oder – bei Dimensionen mit
// suche_auch, etwa Linien – in einer dieser Spalten an einem Halt, an dem der Wert vorkommt (Halt, Gemeinde).
type suche struct {
	dim     *Dimension
	woerter []string
	formen  [][]string // je Wort das Wort und seine gleichwertigen Schreibweisen aus editor.suche_gleich
	vorrang string     // editor.suche_vorrang: Zusatz, mit dem ein Wert vorn steht, etwa Hbf
	vorsatz string     // editor.suche_vorrang_vorsatz: davor erlaubt, etwa „S+U “
}

func (d *Dienst) neueSuche(dim *Dimension, text string) (*suche, error) {
	w := strings.Fields(text)
	if len(w) > d.e.SucheMaxWoerter {
		return nil, eingabe("Die Suche hat %d Wörter, höchstens %d sind möglich. Weniger Wörter eingeben.", len(w), d.e.SucheMaxWoerter)
	}
	s := &suche{dim: dim, woerter: w, vorrang: d.e.SucheVorrang, vorsatz: d.e.SucheVorrangVorsatz}
	for _, wort := range w {
		f := append([]string{wort}, mitUmlauten(wort)...)
		for _, g := range d.e.SucheGleich {
			teile := strings.Split(g, "|")
			if slices.ContainsFunc(teile, func(t string) bool { return strings.EqualFold(strings.TrimSpace(t), wort) }) {
				for _, t := range teile {
					if t = strings.TrimSpace(t); t != "" && !strings.EqualFold(t, wort) {
						f = append(f, t)
					}
				}
			}
		}
		s.formen = append(s.formen, f)
	}
	return s, nil
}

// mitUmlauten liefert die Schreibweisen mit Umlaut und ß zu einem Wort ohne sie: „koeln“ → „köln“, „strasse“ → „straße“,
// „duesseldorf“ → „düsseldorf“ und „düßeldorf“.
func mitUmlauten(wort string) []string {
	umlaut := strings.NewReplacer("ae", "ä", "oe", "ö", "ue", "ü", "Ae", "Ä", "Oe", "Ö", "Ue", "Ü", "AE", "Ä", "OE", "Ö", "UE", "Ü")
	eszett := strings.NewReplacer("ss", "ß", "SS", "ß")
	var aus []string
	for _, x := range []string{umlaut.Replace(wort), eszett.Replace(wort), eszett.Replace(umlaut.Replace(wort))} {
		if x != wort && !slices.Contains(aus, x) {
			aus = append(aus, x)
		}
	}
	return aus
}

func (s *suche) leer() bool { return len(s.woerter) == 0 }

// ortTreffer ist die Bedingung je Zeile von ankunft: ein Wort einer Spalte aus suche_auch beginnt mit Wort i.
// Nur Wortanfänge, sonst fände „Kassel“ auch Niederkassel und „RE“ den Bundesrechnungshof.
func (s *suche) ortTreffer(i int) string {
	var t []string
	for _, sp := range s.dim.SucheAuch {
		t = append(t, fmt.Sprintf("match(toString(%s), @ort_%d)", sp, i))
	}
	return "(" + strings.Join(t, " OR ") + ")"
}

// ortMuster findet wort am Anfang eines Wortes, ohne Groß- und Kleinschreibung; weitere Formen gelten gleich.
func ortMuster(wort string, formen ...string) string {
	alle := []string{regexp.QuoteMeta(wort)}
	for _, f := range formen {
		alle = append(alle, regexp.QuoteMeta(f))
	}
	return `(?i)(^|[^\p{L}\p{N}])(` + strings.Join(alle, "|") + `)`
}

// kompakt ist der Suchtext ohne Leerzeichen: „RE 5“ wird „RE5“.
func (s *suche) kompakt() string { return strings.Join(s.woerter, "") }

// maxVarianten begrenzt die Schreibweisen eines Suchtexts (Produkt der Formen je Wort) in der Wertung.
const maxVarianten = 32

// varianten liefert den Suchtext in allen Schreibweisen aus editor.suche_gleich, Wörter mit Leerzeichen getrennt:
// „Kölle Hbf“ auch als „Köln Hbf“ und „Köln Hauptbahnhof“. Die erste ist der Text selbst.
func (s *suche) varianten() []string {
	aus := []string{""}
	for _, formen := range s.formen {
		var weiter []string
		for _, a := range aus {
			for _, f := range formen {
				if len(weiter) < maxVarianten {
					weiter = append(weiter, strings.TrimSpace(a+" "+f))
				}
			}
		}
		aus = weiter
	}
	return aus
}

// alternativen setzt die Varianten als Alternativen eines regulären Ausdrucks; kompakt ohne Leerzeichen.
func (s *suche) alternativen(kompakt bool) string {
	var t []string
	for _, v := range s.varianten() {
		if kompakt {
			v = strings.ReplaceAll(v, " ", "")
		}
		t = append(t, regexp.QuoteMeta(v))
	}
	return "(?:" + strings.Join(t, "|") + ")"
}

// vorab ist eine Bedingung je Zeile für Dimensionen mit suche_im_namen: Ein Wort der Suche steht im Wert selbst. Alles
// andere kann kein Treffer sein und wird gar nicht erst gruppiert. Leer ohne Eingrenzung.
func (s *suche) vorab() string {
	if s.leer() || !s.dim.SucheImNamen {
		return ""
	}
	return "multiSearchAnyCaseInsensitiveUTF8(toString(" + s.dim.Ausdruck + "), @formen_alle)"
}

// bedingung liefert die HAVING-Bedingung über den Alias w samt Parametern. wo sind die Bedingungen der Frage
// (auf ankunft gültig); die Suche über Halte schaut nur in Zeilen, die sie erfüllen.
// tab ist die Tabelle der Unterabfrage über Halte (ankunft oder eine verdichtete mit den Spalten aus suche_auch).
func (s *suche) bedingung(wo []string, tab string) (string, []any) {
	if s.leer() {
		return "1", nil
	}
	var teile []string
	// für die Wertung: ganzer Name (bis zum Ende des Werts oder bis name_ende), Namensanfang, beides ohne Leerzeichen;
	// Vorrang: der Suchtext plus ein Zusatz aus editor.suche_vorrang („Köln“ → „Köln Hbf“). Jede Schreibweise aus
	// editor.suche_gleich zählt wie der Text selbst: „Kölle“ ist dann der ganze Name „Köln“, nicht nur der Anfang von
	// „Kölleda“.
	k := s.alternativen(true)
	ende := "$"
	if e := strings.ReplaceAll(s.dim.NameEnde, " ", ""); e != "" {
		ende = "(" + regexp.QuoteMeta(e) + "|$)"
	}
	par := []any{clickhouse.Named("kompakt_genau", `(?i)^`+k+ende), clickhouse.Named("kompakt_anfang", `(?i)^`+k),
		clickhouse.Named("vorrang", `(?i)^(?:`+s.vorsatz+`)?`+s.alternativen(false)+`\s*(`+s.vorrang+`)$`),
		clickhouse.Named("vorrang_ort", `(?i)^(?:`+s.vorsatz+`)?(`+s.vorrang+`)([^\p{L}\p{N}]|$)`)}
	if s.angefangen() {
		ort := &suche{formen: s.formen[:len(s.formen)-1]}
		par = append(par, clickhouse.Named("vorrang_teil", `(?i)^(?:`+s.vorsatz+`)?`+ort.alternativen(false)+`\s*(`+s.vorrang+`)$`))
	}
	if s.dim.SucheImNamen {
		par = append(par, clickhouse.Named("formen_alle", slices.Concat(s.formen...)))
	}
	for i, w := range s.woerter {
		par = append(par, clickhouse.Named(fmt.Sprintf("ort_%d", i), ortMuster(w, s.formen[i][1:]...)),
			clickhouse.Named(fmt.Sprintf("formen_%d", i), s.formen[i]))
		name := fmt.Sprintf("multiSearchAnyCaseInsensitiveUTF8(w, @formen_%d)", i)
		if len(s.dim.SucheAuch) == 0 || (s.dim.SucheImNamen && len(s.woerter) == 1) {
			teile = append(teile, name)
			continue
		}
		nur := strings.Join(wo, " AND ")
		if v := s.vorab(); v != "" {
			nur += " AND " + v
		}
		ort := "w IN (SELECT DISTINCT toString(" + s.dim.Ausdruck + ") FROM " + tab + " WHERE " + nur + " AND " + s.ortTreffer(i) + ")"
		teile = append(teile, "("+name+" OR "+ort+")")
	}
	return strings.Join(teile, " AND "), par
}

// imNamen meldet, ob alle Wörter (in einer ihrer Formen) im Wert selbst stehen.
func (s *suche) imNamen(wert string) bool {
	k := strings.ToLower(wert)
	for _, formen := range s.formen {
		if !slices.ContainsFunc(formen, func(f string) bool { return strings.Contains(k, strings.ToLower(f)) }) {
			return false
		}
	}
	return true
}

// namensWertung bewertet den Wert selbst, höhere Wertung zuerst:
//   - 16, wenn der Suchtext ohne Leerzeichen der ganze Name ist („RE 5“ für „RE5 · National Express“),
//   - 12, wenn der Wert der Suchtext plus ein Zusatz aus editor.suche_vorrang ist („Köln“ für „Köln Hbf“),
//   - ebenso, wenn das letzte Wort der Anfang des Zusatzes ist: „Köln H“ meint eher „Köln Hbf“ als „Köln Heumarkt“,
//   - 8, wenn der Name mit dem Suchtext beginnt („Köln“ für „Köln Messe/Deutz“),
//   - je Wort 2, wenn der Wert damit beginnt, und 1, wenn ein Wort im Wert damit beginnt („Landkreis“ zählt nicht für „RE“).
//
// Jede Schreibweise aus editor.suche_gleich zählt wie das Wort selbst („Kölle“ für „Köln“). Bei gleicher Wertung
// entscheidet die Zahl der Halte: der große Ort vor dem kleinen, der nur gleich anfängt („Ham“: Hamburg vor Hameln).
//
// Leer ohne Suchwörter: eine Konstante in ORDER BY läse ClickHouse als Spaltennummer.
func (s *suche) namensWertung() string {
	if s.leer() {
		return ""
	}
	ohne := "replaceAll(w, ' ', '')"
	t := []string{"match(" + ohne + ", @kompakt_genau) * 16", "match(" + ohne + ", @kompakt_anfang) * 8"}
	if s.vorrang != "" {
		t = append(t, "match(w, @vorrang) * 12")
	}
	if s.angefangen() {
		t = append(t, fmt.Sprintf("(match(w, @vorrang_teil) AND match(w, @ort_%d)) * 12", len(s.woerter)-1))
	}
	for i := range s.woerter {
		t = append(t, fmt.Sprintf("(multiSearchFirstPositionCaseInsensitiveUTF8(w, @formen_%d) = 1) * 2 + match(w, @ort_%d)", i, i))
	}
	return strings.Join(t, " + ")
}

// angefangen: Vor dem letzten Wort steht schon ein Ort, das letzte kann der Anfang eines Zusatzes aus editor.suche_vorrang sein.
func (s *suche) angefangen() bool { return s.vorrang != "" && len(s.woerter) > 1 }

// ortWertung zählt je Wort die Spalten aus suche_auch mit Treffer (Aggregat über ankunft): eine Linie, deren
// Gemeinde und Halt „Kassel“ heißen, steht vor einer mit „Dresden Kasseler Straße“.
func (s *suche) ortWertung() string {
	if s.leer() || len(s.dim.SucheAuch) == 0 {
		return ""
	}
	var t []string
	for i := range s.woerter {
		for _, sp := range s.dim.SucheAuch {
			t = append(t, fmt.Sprintf("(countIf(match(toString(%s), @ort_%d)) > 0)", sp, i))
		}
	}
	return strings.Join(t, " + ")
}

// vorrangOrt wertet mit 12 einen Wert, der mit dem Zusatz aus editor.suche_vorrang beginnt („Hauptbahnhof (tief)“)
// und in der gesuchten Gemeinde liegt, also den Ortsnamen selbst nicht trägt. Gehört zur Namenswertung.
func (s *suche) vorrangOrt() string {
	if s.leer() || s.vorrang == "" || len(s.dim.SucheAuch) == 0 {
		return ""
	}
	var alle []string
	for i := range s.woerter {
		var je []string
		for _, sp := range s.dim.SucheAuch {
			je = append(je, fmt.Sprintf("countIf(match(toString(%s), @ort_%d)) > 0", sp, i))
		}
		alle = append(alle, "("+strings.Join(je, " OR ")+")")
	}
	return "(match(w, @vorrang_ort) AND " + strings.Join(alle, " AND ") + ") * 12"
}

var abfrageSucheOrte = datenbank.Benenne("suche_orte")

// orte liefert je Wert, der nur über Halte gefunden wurde, die passenden Halte (höchstens suche_orte).
func (d *Dienst) orte(ctx context.Context, s *suche, wo []string, par []any, werte []string, tab tabelle) (map[string]string, error) {
	if s.leer() || len(s.dim.SucheAuch) == 0 || s.dim.SucheZeigen == "" {
		return nil, nil
	}
	var gesucht []string
	for _, w := range werte {
		if !s.imNamen(w) {
			gesucht = append(gesucht, w)
		}
	}
	if len(gesucht) == 0 {
		return nil, nil
	}
	var treffer []string
	for i := range s.woerter {
		treffer = append(treffer, s.ortTreffer(i))
	}
	_, spar := s.bedingung(wo, tab.name)
	// die meistbefahrenen passenden Halte, bei Gleichstand nach Namen (vorher eine zufällige Auswahl, je Abfrage anders)
	sql := fmt.Sprintf("SELECT w, arrayStringConcat(arraySlice(arrayMap(x -> x.2, arraySort(x -> (-x.1, x.2), groupArray((n, h)))), 1, %d), ', ') FROM "+
		"(SELECT toString(%s) AS w, toString(%s) AS h, %s AS n FROM %s WHERE %s AND toString(%s) IN (@gezeigt) AND (%s) GROUP BY w, h) GROUP BY w",
		max(1, s.dim.SucheOrte), s.dim.Ausdruck, s.dim.SucheZeigen, tab.halte, tab.name, strings.Join(wo, " AND "), s.dim.Ausdruck, strings.Join(treffer, " OR "))
	p := append(append(slices.Clone(par), spar...), clickhouse.Named("gezeigt", gesucht))
	rows, err := d.l.Zeilen(ctx, abfrageSucheOrte, sql, p...)
	if err != nil {
		return nil, uebersetze(err)
	}
	defer rows.Close()
	aus := map[string]string{}
	for rows.Next() {
		var w, o string
		if err := rows.Scan(&w, &o); err != nil {
			return nil, uebersetze(err)
		}
		if o != "" {
			aus[w] = o
		}
	}
	return aus, rows.Err()
}

// reihenfolge setzt ORDER BY aus den Wertungen der Suche und den übrigen Schlüsseln zusammen; leere fallen weg.
func (s *suche) reihenfolge(rest ...string) string {
	var t []string
	name := s.namensWertung()
	if v := s.vorrangOrt(); v != "" {
		name += " + " + v
	}
	for _, w := range []string{name, s.ortWertung()} {
		if w != "" {
			t = append(t, w+" DESC")
		}
	}
	return strings.Join(append(t, rest...), ", ")
}
