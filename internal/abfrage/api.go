package abfrage

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"

	"github.com/oepnvnet/server/internal/datenbank"
)

// Was die öffentliche API (internal/api) aus der Datenbank braucht.

type kerneSchluessel struct{}

// MitKernen begrenzt die Kerne, die ClickHouse für die Abfragen unter ctx nutzt, damit Fragen der API den Besuchern der
// Seite Kerne lassen.
func MitKernen(ctx context.Context, n int) context.Context {
	return context.WithValue(ctx, kerneSchluessel{}, n)
}

// Gemeinde ist eine Stadt oder Gemeinde mit Halten.
type Gemeinde struct {
	Name, Kreis, Land string
	Halte             uint64
}

var abfrageAPIGemeinden = datenbank.Benenne("api_gemeinden")

// Gemeinden liefert alle Gemeinden des letzten Tages, der in den Fakten steht, die mit den meisten Halten zuerst.
func (d *Dienst) Gemeinden(ctx context.Context) ([]Gemeinde, error) {
	if err := d.belegeWartend(ctx); err != nil {
		return nil, err
	}
	defer d.frei()
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageAPIGemeinden, "SELECT toString(gemeinde) AS g, anyHeavy(toString(landkreis)), anyHeavy(toString(bundesland)), sum(halte) AS n FROM ankunft_bahnhof"+
		" WHERE tag = (SELECT max(tag) FROM ankunft_bahnhof WHERE tag < toDate(@heute)) AND g NOT IN ('', 'unbekannt') GROUP BY g ORDER BY n DESC, g",
		clickhouse.Named("heute", d.ortsTag(d.jetzt())))
	if err != nil {
		return nil, uebersetze(err)
	}
	defer rows.Close()
	var aus []Gemeinde
	for rows.Next() {
		var g Gemeinde
		if err := rows.Scan(&g.Name, &g.Kreis, &g.Land, &g.Halte); err != nil {
			return nil, uebersetze(err)
		}
		g.Name = ohneEigeneStadt(g.Name)
		aus = append(aus, g)
	}
	return aus, uebersetze2(rows.Err())
}

// Pkennzahlen sind Pünktlichkeit, Verspätung und Ausfälle eines Ausschnitts.
type Pkennzahlen struct {
	Wert                            string // Stufe der Aufteilung, leer für das Ganze
	Puenktlich, Mittel, Ausgefallen *float64
	Halte, MitEchtzeit              uint64
}

// Pfrage fragt Kennzahlen für einen Ausschnitt, aufgeteilt nach einer Dimension (leer: nicht aufgeteilt).
type Pfrage struct {
	Von, Bis   string
	BisMin     int
	Filter     []Filter
	Aufteilung string
}

var abfrageAPIPuenktlichkeit = datenbank.Benenne("api_puenktlichkeit")

// Puenktlichkeit beantwortet eine Pfrage mit einer einzigen Abfrage.
func (d *Dienst) Puenktlichkeit(ctx context.Context, f Pfrage) (gesamt Pkennzahlen, teile []Pkennzahlen, err error) {
	a, err := d.ausschnitt("puenktlichkeit", f.BisMin, f.Von, f.Bis, f.Filter)
	if err != nil {
		return gesamt, nil, err
	}
	var kennzahlen []*Kennzahl
	for _, s := range []string{"puenktlichkeit", "mittel", "ausfall"} {
		k, ok := d.v.Kennzahl(s)
		if !ok {
			return gesamt, nil, fmt.Errorf("die Kennzahl %q fehlt im Verzeichnis", s)
		}
		kennzahlen = append(kennzahlen, k)
	}
	stufe, gruppe := "''", ""
	var dims []*Dimension
	if f.Aufteilung != "" {
		dim, ok := d.v.Dimension(f.Aufteilung)
		if !ok {
			return gesamt, nil, eingabe("Die Dimension %q gibt es nicht.", f.Aufteilung)
		}
		dims = append(dims, dim)
		stufe, gruppe = "toString("+dim.Ausdruck+")", " GROUP BY w WITH TOTALS ORDER BY w"
	}
	wo, par, err := d.wo(a, "")
	if err != nil {
		return gesamt, nil, err
	}
	if err := d.belegeWartend(ctx); err != nil {
		return gesamt, nil, err
	}
	defer d.frei()
	t := d.tabelleFuer(a, kennzahlen, dims)
	sql := "SELECT " + stufe + " AS w"
	for _, k := range kennzahlen {
		sql += ", " + alsZahl(t.ausdruck(k))
	}
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageAPIPuenktlichkeit, sql+", "+t.halte+", "+t.mit+" FROM "+t.name+" WHERE "+strings.Join(wo, " AND ")+gruppe, par...)
	if err != nil {
		return gesamt, nil, uebersetze(err)
	}
	defer rows.Close()
	lies := func(scan func(...any) error) (x Pkennzahlen, err error) {
		err = scan(&x.Wert, &x.Puenktlich, &x.Mittel, &x.Ausgefallen, &x.Halte, &x.MitEchtzeit)
		x.Puenktlich, x.Mittel, x.Ausgefallen = endlich(x.Puenktlich), endlich(x.Mittel), endlich(x.Ausgefallen)
		return x, err
	}
	for rows.Next() {
		x, err := lies(rows.Scan)
		if err != nil {
			return gesamt, nil, uebersetze(err)
		}
		teile = append(teile, x)
	}
	if err := rows.Err(); err != nil {
		return gesamt, nil, uebersetze(err)
	}
	if gruppe == "" {
		if len(teile) == 1 {
			gesamt = teile[0]
		}
		return gesamt, nil, nil
	}
	if len(teile) > 0 {
		if gesamt, err = lies(rows.Totals); err != nil {
			return gesamt, nil, uebersetze(err)
		}
		gesamt.Wert = ""
	}
	return gesamt, teile, nil
}

// TagFest meldet, ob sich die Zahlen eines Tages (JJJJ-MM-TT) nicht mehr ändern.
func (d *Dienst) TagFest(tag string) bool { return d.istFest(tag) }

// Aufzug ist ein Aufzug oder eine Rolltreppe mit ihrem Zustand jetzt.
type Aufzug struct {
	ID, Typ, Bahnhof, Beschreibung string
	Laeuft                         *bool      // nil: keine Meldung
	AusSeit                        *time.Time // nil: läuft oder Beginn unbekannt
}

// AufzuegeAm liefert alle Anlagen eines Bahnhofs, die stillstehenden zuerst.
func (d *Dienst) AufzuegeAm(ctx context.Context, bahnhof string) ([]Aufzug, error) {
	heute := d.ortsTag(d.jetzt())
	a, err := d.AnlagenIm(ctx, Musterfrage{Bahnhof: bahnhof, Von: heute, Bis: heute})
	if err != nil {
		return nil, err
	}
	var still, laufend []Aufzug
	for _, x := range a.Anlagen {
		z := Aufzug{ID: x.ID, Typ: x.Typ, Bahnhof: bahnhof, Beschreibung: x.Beschreibung}
		if x.Zuletzt != "unbekannt" {
			l := x.Zuletzt == "an"
			z.Laeuft = &l
		}
		if t, err := time.Parse(time.RFC3339, x.Seit); err == nil && !x.SeitBeginn && x.Zuletzt == "aus" {
			z.AusSeit = &t
		}
		if x.Zuletzt == "aus" {
			still = append(still, z)
		} else {
			laufend = append(laufend, z)
		}
	}
	return append(still, laufend...), nil
}

// AufzuegeStill liefert die Anlagen in ganz Deutschland, die gerade stillstehen, und die Zahl aller Anlagen je Typ.
func (d *Dienst) AufzuegeStill(ctx context.Context) (aus []Aufzug, gesamt map[string]int, err error) {
	u, err := d.AnlagenUebersicht(ctx)
	if err != nil {
		return nil, nil, err
	}
	gesamt = map[string]int{}
	for _, t := range u.Typen {
		gesamt[t.Typ] = t.Gesamt
	}
	for _, x := range u.Aus {
		nein := false
		z := Aufzug{ID: x.ID, Typ: x.Typ, Bahnhof: x.Bahnhof, Beschreibung: x.Beschreibung, Laeuft: &nein}
		if x.Seit > 0 && !x.SeitBeginn {
			t := time.Unix(x.Seit, 0)
			z.AusSeit = &t
		}
		aus = append(aus, z)
	}
	return aus, gesamt, nil
}

// Rund rundet auf eine Stelle nach dem Komma, nil bleibt nil.
func Rund(x *float64) *float64 {
	if x == nil {
		return nil
	}
	r := math.Round(*x*10) / 10
	return &r
}
