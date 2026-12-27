package abfrage

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/oepnvnet/server/internal/datenbank"
)

// ListenZeile ist ein Wert der Liste (eine Linie, ein Verkehrsunternehmen …) mit seinen Kennzahlen.
type ListenZeile struct {
	Wert           string   `json:"wert"`
	Puenktlichkeit *float64 `json:"puenktlichkeit"`
	Mittel         *float64 `json:"mittel"`
	Ausfall        *float64 `json:"ausfall"`
	Halte          uint64   `json:"halte"`
	MitEchtzeit    uint64   `json:"mit_echtzeit"`
}

// Listenfrage ist ein Ausschnitt wie bei der Karte und die Dimension, nach der die Liste zeilt (editor.listen_dimensionen;
// leer heißt linie).
type Listenfrage struct {
	Kartenfrage
	Dimension string `json:"dimension"`
}

var abfrageLinienListe = datenbank.Benenne("linien_liste")

// Liste liefert alle Werte der Dimension im Ausschnitt (alle Linien eines Verbunds, alle Verkehrsunternehmen in
// Deutschland …) mit Pünktlichkeit, mittlerer Verspätung und Ausfallquote, die mit den meisten Halten zuerst,
// höchstens editor.linien_max; gekappt meldet, ob es mehr gab.
func (d *Dienst) Liste(ctx context.Context, lf Listenfrage) (zeilen []ListenZeile, gekappt bool, err error) {
	if lf.Dimension == "" {
		lf.Dimension = "linie"
	}
	if !slices.Contains(d.e.ListenDimensionen, lf.Dimension) {
		return nil, false, eingabe("Eine Liste nach %q gibt es nicht. Möglich sind: %s.", lf.Dimension, strings.Join(d.e.ListenDimensionen, ", "))
	}
	kf := lf.Kartenfrage
	schluessel, _ := json.Marshal(lf)
	type antwort struct {
		Z []ListenZeile
		G bool
	}
	if x := d.ausSpeicher("linien|" + string(schluessel)); x != nil {
		a := x.(antwort)
		return a.Z, a.G, nil
	}
	a, err := d.ausschnitt("puenktlichkeit", kf.ToleranzMin, kf.Von, kf.Bis, kf.Filter)
	if err != nil {
		return nil, false, err
	}
	dim, ok := d.v.Dimension(lf.Dimension)
	if !ok {
		return nil, false, eingabe("Die Dimension %q fehlt im Verzeichnis; die Liste braucht sie.", lf.Dimension)
	}
	var kennzahlen []*Kennzahl
	for _, s := range []string{"puenktlichkeit", "mittel", "ausfall"} {
		k, ok := d.v.Kennzahl(s)
		if !ok {
			return nil, false, eingabe("Die Kennzahl %q fehlt im Verzeichnis; die Liste braucht sie.", s)
		}
		kennzahlen = append(kennzahlen, k)
	}
	wo, par, err := d.wo(a, "")
	if err != nil {
		return nil, false, err
	}
	par = append(par, clickhouse.Named("grenze", d.e.LinienMax+1)) // eine mehr: so zeigt sich, ob es mehr gab
	t := d.tabelleFuer(a, kennzahlen, []*Dimension{dim})
	err = d.nebeneinander(ctx, []func(context.Context) error{func(ctx context.Context) error {
		rows, err := d.l.Zeilen(ctx, abfrageLinienListe, "SELECT toString("+dim.Ausdruck+") AS l, "+alsZahl(t.ausdruck(kennzahlen[0]))+", "+alsZahl(t.ausdruck(kennzahlen[1]))+", "+
			alsZahl(t.ausdruck(kennzahlen[2]))+", "+t.halte+" AS anz_halte, "+t.mit+" FROM "+t.name+" WHERE "+strings.Join(wo, " AND ")+
			" GROUP BY l ORDER BY anz_halte DESC, l LIMIT @grenze", par...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var z ListenZeile
			if err := rows.Scan(&z.Wert, &z.Puenktlichkeit, &z.Mittel, &z.Ausfall, &z.Halte, &z.MitEchtzeit); err != nil {
				return err
			}
			z.Puenktlichkeit, z.Mittel, z.Ausfall = endlich(z.Puenktlichkeit), endlich(z.Mittel), endlich(z.Ausfall)
			zeilen = append(zeilen, z)
		}
		return rows.Err()
	}})
	if err != nil {
		return nil, false, err
	}
	if len(zeilen) > d.e.LinienMax {
		zeilen, gekappt = zeilen[:d.e.LinienMax], true
	}
	if zeilen == nil {
		zeilen = []ListenZeile{}
	}
	d.inSpeicher("linien|"+string(schluessel), antwort{zeilen, gekappt}, a.von.Format(time.DateOnly), a.bis.Format(time.DateOnly))
	return zeilen, gekappt, nil
}
