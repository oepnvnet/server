package abfrage

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"

	"github.com/oepnvnet/server/internal/einstellungen"
)

// Filter ist eine Bedingung: Dimension ist (nicht) einer der Werte.
type Filter struct {
	Dimension string   `json:"dimension" toml:"dimension"`
	Operator  string   `json:"operator" toml:"operator"` // ist, ist_nicht
	Werte     []string `json:"werte" toml:"werte"`
}

// Frage ist die strukturierte Frage der Seite.
type Frage struct {
	Kennzahl    string   `json:"kennzahl" toml:"kennzahl"`
	ToleranzMin int      `json:"toleranz_min" toml:"toleranz_min"`
	Dimensionen []string `json:"dimensionen" toml:"dimensionen"`
	Filter      []Filter `json:"filter" toml:"filter"`
	Von         string   `json:"von" toml:"von"`
	Bis         string   `json:"bis" toml:"bis"`
	// Stunden (1 bis StundenMax): statt von/bis die letzten Stunden bis jetzt, ab dem Beginn der Stunde Stunden-1
	// Stunden vor der laufenden (Ortszeit) – „Heute“ als die letzten 24 Stunden
	Stunden int `json:"stunden,omitempty" toml:"-"`
}

// StundenMax: so viele Stunden umfasst ein Fenster der letzten Stunden höchstens.
const StundenMax = 48

// Fehler ist ein Fehler mit verständlichem Text und einer Art für die Seite.
type Fehler struct{ Text, Art string }

func (f *Fehler) Error() string { return f.Text }

func eingabe(format string, a ...any) error { return &Fehler{fmt.Sprintf(format, a...), "eingabe"} }

// Gebaut ist das geprüfte SQL einer Frage mit seinen Parametern.
type Gebaut struct {
	SQL         string
	Parameter   []any
	Kennzahl    *Kennzahl
	Dimensionen []*Dimension
	Von, Bis    time.Time
	ToleranzMin int
}

// ohneNummer ist der Wert der Dimension zugnummer für Fahrten ohne Nummer, gleich welcher Linie.
const ohneNummer = "ohne Nummer"

// linienAus liefert jeden Namen, den die Linie zu einem der Werte tragen kann (linie_vor), nil ohne Eingrenzung. ankunft
// ist nach linie sortiert: Mit der Bedingung auf die Spalte liest ClickHouse nur die Zeilen dieser Linien, über den
// zusammengesetzten Wert allein jede Zeile des Zeitraums (24.12.2026, ein Zug über 28 Tage: 155 Mio. statt 4 Mio. Zeilen).
func (d *Dimension) linienAus(werte []string) []string {
	if d.LinieVor == "" {
		return nil
	}
	var aus []string
	for _, w := range werte {
		if w == ohneNummer {
			return nil
		}
		n := len(aus)
		for i := 0; ; { // der Name kann das Trennzeichen selbst enthalten („ICE 42“): jede Stelle zählt
			j := strings.Index(w[i:], d.LinieVor)
			if j < 0 {
				break
			}
			aus = append(aus, w[:i+j])
			i += j + len(d.LinieVor)
		}
		if len(aus) == n {
			return nil // ohne Trennzeichen: der Wert nennt keine Linie
		}
	}
	slices.Sort(aus)
	return slices.Compact(aus)
}

// bedingungen prüft Zeitraum und Filter und liefert die WHERE-Teile mit ihren Parametern.
func (v *Verzeichnis) bedingungen(f Frage, e einstellungen.Editor, heute time.Time) (wo []string, par []any, von, bis time.Time, err error) {
	tag := func(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC) }
	bis, von = tag(heute), tag(heute).AddDate(0, 0, -30)
	var stundenWo []string
	if f.Stunden != 0 {
		if f.Stunden < 1 || f.Stunden > StundenMax {
			return nil, nil, von, bis, eingabe("stunden = %d liegt außerhalb von 1 bis %d.", f.Stunden, StundenMax)
		}
		// Ortszeit: tag und stunde der Fakten sind Betriebstag und Stunde der Sollzeit in Ortszeit
		jetzt := heute.In(mustZone(e.Zeitzone))
		ab := time.Date(jetzt.Year(), jetzt.Month(), jetzt.Day(), jetzt.Hour(), 0, 0, 0, jetzt.Location()).Add(-time.Duration(f.Stunden-1) * time.Hour)
		f.Von, f.Bis = ab.Format("2006-01-02"), jetzt.Format("2006-01-02")
		stundenWo = []string{"(tag, stunde) >= (toDate(@ab_tag), toUInt8(@ab_stunde))", "(tag, stunde) <= (toDate(@bis_tag), toUInt8(@bis_stunde))"}
		par = append(par, clickhouse.Named("ab_tag", f.Von), clickhouse.Named("ab_stunde", ab.Hour()),
			clickhouse.Named("bis_tag", f.Bis), clickhouse.Named("bis_stunde", jetzt.Hour()))
	}
	if f.Bis != "" {
		if bis, err = time.Parse("2006-01-02", f.Bis); err != nil {
			return nil, nil, von, bis, eingabe("Das Enddatum %q ist ungültig. Form JJJJ-MM-TT verwenden.", f.Bis)
		}
	}
	if f.Von != "" {
		if von, err = time.Parse("2006-01-02", f.Von); err != nil {
			return nil, nil, von, bis, eingabe("Das Anfangsdatum %q ist ungültig. Form JJJJ-MM-TT verwenden.", f.Von)
		}
	}
	if bis.Before(von) {
		return nil, nil, von, bis, eingabe("Das Enddatum liegt vor dem Anfangsdatum. Die beiden Daten tauschen.")
	}
	if tage := int(bis.Sub(von).Hours()/24) + 1; tage > e.MaxZeitraumTage {
		return nil, nil, von, bis, eingabe("Der Zeitraum umfasst %d Tage, erlaubt sind höchstens %d. Zeitraum verkleinern.", tage, e.MaxZeitraumTage)
	}
	par = append(par, clickhouse.Named("von", von.Format("2006-01-02")), clickhouse.Named("bis", bis.Format("2006-01-02")))
	wo = append([]string{"tag BETWEEN @von AND @bis"}, stundenWo...)
	for i, fl := range f.Filter {
		d, ok := v.Dimension(fl.Dimension)
		if !ok {
			return nil, nil, von, bis, eingabe("Die Bedingung nutzt die unbekannte Dimension %q.", fl.Dimension)
		}
		op := map[string]string{"ist": "IN", "ist_nicht": "NOT IN"}[fl.Operator]
		if op == "" {
			return nil, nil, von, bis, eingabe("Der Operator %q ist unbekannt. „ist“ oder „ist_nicht“ verwenden.", fl.Operator)
		}
		if len(fl.Werte) == 0 {
			continue
		}
		switch fl.Dimension {
		case "bahnhof":
			fl.Werte = v.stationsnamen(fl.Werte...)
		case "gemeinde":
			fl.Werte = gemeindenamen(fl.Werte)
		}
		name := fmt.Sprintf("f%d", i)
		wo = append(wo, fmt.Sprintf("toString(%s) %s (@%s)", d.Ausdruck, op, name))
		par = append(par, clickhouse.Named(name, fl.Werte))
		if linien := d.linienAus(fl.Werte); op == "IN" && linien != nil {
			wo = append(wo, fmt.Sprintf("linie IN (@%s_linie)", name))
			par = append(par, clickhouse.Named(name+"_linie", linien))
		}
	}
	return wo, par, von, bis, nil
}

// Baue prüft jede Angabe gegen das Verzeichnis und setzt das SQL nur aus Verzeichnisausdrücken zusammen.
// Werte der Nutzer stehen ausschließlich in Parameter.
func (v *Verzeichnis) Baue(f Frage, e einstellungen.Editor, heute time.Time) (*Gebaut, error) {
	k, ok := v.Kennzahl(f.Kennzahl)
	if !ok {
		return nil, eingabe("Die Kennzahl %q gibt es nicht. Eine Kennzahl aus der Liste wählen.", f.Kennzahl)
	}
	if len(f.Dimensionen) > e.MaxDimensionen {
		return nil, eingabe("Es lassen sich höchstens %d Dimensionen verbinden, gewählt waren %d. Eine Dimension entfernen.", e.MaxDimensionen, len(f.Dimensionen))
	}
	for i, s := range f.Dimensionen {
		if slices.Contains(f.Dimensionen[:i], s) {
			return nil, eingabe("Die Dimension %q steht zweimal in der Frage. Eine davon entfernen.", s)
		}
	}
	g := &Gebaut{Kennzahl: k, ToleranzMin: f.ToleranzMin}
	if g.ToleranzMin <= 0 {
		g.ToleranzMin = int(e.ToleranzVorgabe.D().Minutes())
	}
	if g.ToleranzMin > 60 {
		return nil, eingabe("Die Toleranz von %d Minuten ist zu groß. Höchstens 60 Minuten wählen.", g.ToleranzMin)
	}
	wo, par, von, bis, err := v.bedingungen(f, e, heute)
	if err != nil {
		return nil, err
	}
	g.Von, g.Bis = von, bis
	par = append(par, clickhouse.Named("grenze", e.MaxZeilen))
	if strings.Contains(k.Ausdruck, "@toleranz") {
		par = append(par, clickhouse.Named("toleranz", g.ToleranzMin*60))
	}
	var spalten, gruppen []string
	for i, s := range f.Dimensionen {
		d, ok := v.Dimension(s)
		if !ok {
			return nil, eingabe("Die Dimension %q gibt es nicht. Eine Dimension aus der Liste wählen.", s)
		}
		g.Dimensionen = append(g.Dimensionen, d)
		spalten = append(spalten, fmt.Sprintf("toString(%s) AS d%d", d.Ausdruck, i))
		gruppen = append(gruppen, fmt.Sprintf("d%d", i))
	}
	sql := "SELECT " + strings.Join(append(spalten, k.Ausdruck+" AS wert", "count() AS halte", "countIf(echtzeit = 1) AS mit_echtzeit"), ", ") +
		"\nFROM ankunft_aktuell\nWHERE " + strings.Join(wo, "\n  AND ")
	if len(gruppen) > 0 {
		sql += "\nGROUP BY " + strings.Join(gruppen, ", ") + " WITH TOTALS\nORDER BY " + strings.Join(gruppen, ", ")
	}
	sql += "\nLIMIT @grenze"
	g.SQL, g.Parameter = sql, par
	return g, nil
}
