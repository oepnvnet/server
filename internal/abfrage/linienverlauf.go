package abfrage

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/oepnvnet/server/internal/datenbank"
)

// Verspätung entlang der Linie (A1): je Richtung (letzter Halt der Fahrt) die Halte in der Reihenfolge der Fahrt,
// geordnet nach der Fahrzeit bis zum Ziel laut Plan (Fahrten einer Linie beginnen an verschiedenen Orten),
// mit mittlerer Verspätung, Anteil pünktlicher Ankünfte und Ausfällen. Der Unterschied zwischen zwei Halten zeigt,
// wo Verspätung entsteht und wo sie aufgeholt wird.

// LinienHalt ist ein Halt einer Richtung.
type LinienHalt struct {
	Bahnhof     string   `json:"bahnhof"`
	Pos         float64  `json:"pos"` // Lage in der Fahrt: minus die mittleren Minuten bis zum Ziel laut Plan
	Halte       uint64   `json:"halte"`
	MitEchtzeit uint64   `json:"mit_echtzeit"`
	Mittel      *float64 `json:"mittel"`     // mittlere Verspätung in Minuten
	Puenktlich  *float64 `json:"puenktlich"` // Anteil höchstens Toleranz, Prozent
	Ausfaelle   uint64   `json:"ausfaelle"`
}

// LinienRichtung ist eine Richtung der Linie.
type LinienRichtung struct {
	Ziel    string       `json:"ziel"`
	Fahrten uint64       `json:"fahrten"`
	Halte   []LinienHalt `json:"halte"`
}

// Linienverlauf ist die Antwort für eine Linie im Zeitraum.
type Linienverlauf struct {
	Linie       string           `json:"linie"`
	ToleranzMin int              `json:"toleranz_min"`
	Richtungen  []LinienRichtung `json:"richtungen"`
}

var abfrageLinienverlauf = datenbank.Benenne("linienverlauf")

// Linienverlauf liefert die Richtungen der Linie f.Linie mit den meisten Fahrten (editor.linienverlauf_richtungen,
// mindestens editor.linienverlauf_min_fahrten Fahrten) und je Halt die Werte im Zeitraum.
func (d *Dienst) Linienverlauf(ctx context.Context, f Musterfrage) (*Linienverlauf, error) {
	von, bis, err := d.musterZeitraum(f)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(f.Linie) == "" {
		return nil, eingabe("Linie fehlt. Eine Linie aus der Suche wählen, etwa „RE4 · DB Regio NRW“.")
	}
	linie, ok := d.v.Dimension("linie")
	if !ok {
		return nil, eingabe("Die Dimension „linie“ fehlt im Verzeichnis. Das Verzeichnis des Editors prüfen.")
	}
	schluessel := "linienverlauf|" + von + "|" + bis + "|" + f.Linie
	if v, ok := d.ausSpeicher(schluessel).(*Linienverlauf); ok {
		return v, nil
	}
	if err := d.belegeWartend(ctx); err != nil {
		return nil, err
	}
	defer d.frei()
	tol := int64(d.e.ToleranzVorgabe.D().Seconds())
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageLinienverlauf, `SELECT ziel, station_name, -avg(bis_ziel) / 60, count(), countIf(g), if(countIf(g) = 0, NULL, avgIf(verspaetung_s, g) / 60),
  if(countIf(g) = 0, NULL, 100 * countIf(g AND verspaetung_s <= @tol) / countIf(g)), countIf(status IN ('ausgefallen', 'ausgelassen')), uniqExact(tag, fahrt)
FROM (SELECT tag, fahrt, station_name, status, verspaetung_s, echtzeit = 1 AND status = 'gefahren' AS g,
        argMax(station_name, pos) OVER (PARTITION BY tag, fahrt) AS ziel,
        dateDiff('second', soll_an, max(soll_an) OVER (PARTITION BY tag, fahrt)) AS bis_ziel
      FROM ankunft WHERE tag BETWEEN toDate(@von) AND toDate(@bis) AND `+linie.Ausdruck+` = @linie)
GROUP BY ziel, station_name`,
		clickhouse.Named("von", von), clickhouse.Named("bis", bis), clickhouse.Named("linie", f.Linie), clickhouse.Named("tol", tol))
	if err != nil {
		return nil, uebersetze(err)
	}
	defer rows.Close()
	je := map[string]*LinienRichtung{}
	for rows.Next() {
		var ziel string
		var h LinienHalt
		var fahrten uint64
		if err := rows.Scan(&ziel, &h.Bahnhof, &h.Pos, &h.Halte, &h.MitEchtzeit, &h.Mittel, &h.Puenktlich, &h.Ausfaelle, &fahrten); err != nil {
			return nil, uebersetze(err)
		}
		h.Mittel, h.Puenktlich = endlich(h.Mittel), endlich(h.Puenktlich)
		r := je[ziel]
		if r == nil {
			r = &LinienRichtung{Ziel: ziel, Halte: []LinienHalt{}}
			je[ziel] = r
		}
		r.Fahrten = max(r.Fahrten, fahrten)
		r.Halte = append(r.Halte, h)
	}
	if err := rows.Err(); err != nil {
		return nil, uebersetze(err)
	}
	v := &Linienverlauf{Linie: f.Linie, ToleranzMin: int(tol / 60), Richtungen: []LinienRichtung{}}
	for _, r := range je {
		if r.Fahrten < uint64(d.e.LinienverlaufMinFahrten) {
			continue
		}
		slices.SortFunc(r.Halte, func(a, b LinienHalt) int { return cmp.Compare(a.Pos, b.Pos) })
		v.Richtungen = append(v.Richtungen, *r)
	}
	slices.SortFunc(v.Richtungen, func(a, b LinienRichtung) int {
		return cmp.Or(cmp.Compare(b.Fahrten, a.Fahrten), cmp.Compare(a.Ziel, b.Ziel))
	})
	v.Richtungen = v.Richtungen[:min(len(v.Richtungen), d.e.LinienverlaufRichtungen)]
	d.inSpeicher(schluessel, v, von, bis)
	return v, nil
}
