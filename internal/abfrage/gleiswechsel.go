package abfrage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/oepnvnet/server/internal/datenbank"
)

// Gleiswechsel aus IRIS: ein Halt zählt als Wechsel, wenn die jüngste gemeldete Gleisangabe vom geplanten Gleis
// (Abfahrt, sonst Ankunft) abweicht. Grundlage sind iris_plan und iris_aenderung; die Namen der Bahnhöfe
// kommen über die EVA-Nummer aus netex_bahnhof. Mindestzahl, Länge der Liste und Umkreis: editor.gleiswechsel_*.

// GleisBahnhof ist ein Bahnhof mit seinen Gleiswechseln.
type GleisBahnhof struct {
	Bahnhof string  `json:"bahnhof"`
	Halte   uint64  `json:"halte"`
	Wechsel uint64  `json:"wechsel"`
	Prozent float64 `json:"prozent"`
}

// GleisStunde zählt Gleiswechsel je Stunde des Tages (Ortszeit, nach der geplanten Zeit).
type GleisStunde struct {
	Tag     string  `json:"tag,omitempty"` // mit stunden gefragt: der Tag der Stunde, die Stunden in zeitlicher Folge
	Stunde  int     `json:"stunde"`
	Halte   uint64  `json:"halte"`
	Wechsel uint64  `json:"wechsel"`
	Prozent float64 `json:"prozent"`
}

// Gleiswechsel ist die Antwort für einen Zeitraum, bundesweit oder um einen Bahnhof.
type Gleiswechsel struct {
	Bahnhof   string         `json:"bahnhof,omitempty"`
	Halte     uint64         `json:"halte"`
	Wechsel   uint64         `json:"wechsel"`
	Prozent   float64        `json:"prozent"`
	Stunden   []GleisStunde  `json:"stunden"`
	Bahnhoefe []GleisBahnhof `json:"bahnhoefe,omitempty"` // nur bundesweit: höchster Anteil zuerst
	MinHalte  int            `json:"min_halte"`
	Gefunden  bool           `json:"gefunden"`
	Hinweis   string         `json:"hinweis"`
}

// gleisSQL ist der gemeinsame Kern: je Halt geplantes Gleis und jüngste Gleisangabe.
const gleisSQL = "WITH p AS (SELECT eva, iris_id, argMax(gleis_an, abgerufen) AS gan, argMax(gleis_ab, abgerufen) AS gab," +
	" argMax(coalesce(soll_ab, soll_an), abgerufen) AS soll FROM iris_plan WHERE betriebstag BETWEEN toDate(@von) AND toDate(@bis)%s GROUP BY eva, iris_id)," +
	" c AS (SELECT eva, iris_id, argMaxIf(ist_gleis, abgerufen, ist_gleis != '') AS gl FROM iris_aenderung" +
	" WHERE betriebstag BETWEEN toDate(@von) AND toDate(@bis)%s GROUP BY eva, iris_id)"

// gleisWechsel ist der Ausdruck „Gleis gewechselt“ über p und c.
const gleisWechsel = "c.gl != '' AND c.gl != if(p.gab != '', p.gab, p.gan)"

var (
	abfrageGleiswechselJeStunde  = datenbank.Benenne("gleiswechsel_je_stunde")
	abfrageGleiswechselJeBahnhof = datenbank.Benenne("gleiswechsel_je_bahnhof")
)

// GleiswechselIm liefert Gleiswechsel im Zeitraum: bundesweit mit den Bahnhöfen mit dem höchsten Anteil,
// mit Bahnhof für die IRIS-Stationen im Umkreis editor.gleiswechsel_umkreis.
func (d *Dienst) GleiswechselIm(ctx context.Context, f Musterfrage) (*Gleiswechsel, error) {
	fenster, err := d.musterFensterVon(f)
	if err != nil {
		return nil, err
	}
	von, bis := fenster.von, fenster.bis
	schluessel := "gleiswechsel|" + fenster.schluessel() + "|" + f.Bahnhof
	if g := d.ausSpeicher(schluessel); g != nil {
		return g.(*Gleiswechsel), nil
	}
	if err := d.belegeWartend(ctx); err != nil {
		return nil, err
	}
	defer d.frei()
	g := &Gleiswechsel{MinHalte: d.e.GleiswechselMinHalte, Stunden: []GleisStunde{}}
	par := []any{clickhouse.Named("von", von), clickhouse.Named("bis", bis), clickhouse.Named("zone", d.e.Zeitzone), clickhouse.Named("mit_tag", fenster.stunden > 0)}
	zeit := "" // die letzten Stunden: Halte mit geplanter Zeit im Fenster
	if fenster.stunden > 0 {
		zeit = " AND p.soll >= @ab AND p.soll < @ende"
		par = append(par, clickhouse.Named("ab", fenster.ab), clickhouse.Named("ende", fenster.ende))
	}
	eingrenzung := ""
	if b := strings.TrimSpace(f.Bahnhof); b != "" {
		g.Bahnhof = b
		lat, lon, err := d.bahnhofLage(ctx, b, von, bis)
		if err != nil {
			return nil, err
		}
		evas, err := d.evasFuer(ctx, b, lat, lon)
		if err != nil {
			return nil, err
		}
		if len(evas) == 0 {
			g.Hinweis = fmt.Sprintf("Für %s liegen keine Gleisangaben der DB (IRIS) vor; sie gibt es nur für Bahnhöfe der DB.", b)
			d.inSpeicher(schluessel, g, bis)
			return g, nil
		}
		eingrenzung = " AND eva IN (@evas)"
		par = append(par, clickhouse.Named("evas", evas))
	}
	kern := fmt.Sprintf(gleisSQL, eingrenzung, eingrenzung)
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageGleiswechselJeStunde, kern+" SELECT if(@mit_tag, toString(toDate(p.soll, @zone)), '') AS t, toUInt8(toHour(p.soll, @zone)) AS h, count(), countIf("+gleisWechsel+") FROM p LEFT JOIN c USING (eva, iris_id)"+
		" WHERE if(p.gab != '', p.gab, p.gan) != '' AND p.soll IS NOT NULL"+zeit+" GROUP BY t, h ORDER BY t, h", par...)
	if err != nil {
		return nil, uebersetze(err)
	}
	for rows.Next() {
		var s GleisStunde
		var h uint8
		if err := rows.Scan(&s.Tag, &h, &s.Halte, &s.Wechsel); err != nil {
			rows.Close()
			return nil, uebersetze(err)
		}
		s.Stunde, s.Prozent = int(h), prozentVon(s.Wechsel, s.Halte)
		g.Halte += s.Halte
		g.Wechsel += s.Wechsel
		g.Stunden = append(g.Stunden, s)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, uebersetze(err)
	}
	rows.Close()
	g.Prozent, g.Gefunden = prozentVon(g.Wechsel, g.Halte), g.Halte > 0
	if g.Bahnhof == "" && g.Halte > 0 {
		rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageGleiswechselJeBahnhof, kern+", n AS (SELECT toUInt32(assumeNotNull(eva)) AS eva, argMax(name, abgerufen) AS name FROM netex_bahnhof WHERE eva IS NOT NULL GROUP BY eva)"+
			" SELECT any(n.name) AS name, count() AS halte, countIf("+gleisWechsel+") AS wechsel FROM p LEFT JOIN c USING (eva, iris_id) LEFT JOIN n ON n.eva = p.eva"+
			" WHERE if(p.gab != '', p.gab, p.gan) != ''"+zeit+" GROUP BY p.eva HAVING halte >= @min AND name != '' ORDER BY wechsel / halte DESC LIMIT @anzahl",
			append(par, clickhouse.Named("min", uint64(d.e.GleiswechselMinHalte)), clickhouse.Named("anzahl", uint64(d.e.GleiswechselAnzahl)))...)
		if err != nil {
			return nil, uebersetze(err)
		}
		defer rows.Close()
		for rows.Next() {
			var b GleisBahnhof
			if err := rows.Scan(&b.Bahnhof, &b.Halte, &b.Wechsel); err != nil {
				return nil, uebersetze(err)
			}
			b.Prozent = prozentVon(b.Wechsel, b.Halte)
			g.Bahnhoefe = append(g.Bahnhoefe, b)
		}
		if err := rows.Err(); err != nil {
			return nil, uebersetze(err)
		}
	}
	g.Hinweis = "Gleisangaben der DB (IRIS); ein Halt zählt als Wechsel, wenn das zuletzt gemeldete Gleis vom geplanten abweicht."
	if g.Bahnhof != "" && !g.Gefunden {
		g.Hinweis = fmt.Sprintf("Für %s liegen im Zeitraum keine Gleisangaben der DB (IRIS) vor.", g.Bahnhof)
	}
	d.inSpeicher(schluessel, g, bis)
	return g, nil
}

var abfrageEvasFuer = datenbank.Benenne("evas_fuer")

// evasFuer liefert die EVA-Nummern eines Bahnhofs: über den Namen (auch ohne Vorsatz wie „S+U“ und Zusatz wie
// „Bhf“ oder „(Berlin)“) und über Aufzüge im Umkreis editor.gleiswechsel_umkreis, deren StaDa-Nummer in
// netex_bahnhof auf die EVA-Nummer führt. NeTEx selbst liefert keine Koordinaten.
func (d *Dienst) evasFuer(ctx context.Context, bahnhof string, lat, lon float64) ([]uint32, error) {
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageEvasFuer, "SELECT DISTINCT toUInt32(assumeNotNull(eva)) FROM netex_bahnhof WHERE eva IS NOT NULL AND (lower(name) IN (@namen)"+
		" OR stada IN (SELECT DISTINCT bahnhof FROM anlage WHERE lat IS NOT NULL AND geoDistance(assumeNotNull(lon), assumeNotNull(lat), @lon, @lat) <= @umkreis))",
		clickhouse.Named("namen", namensFormen(bahnhof)), clickhouse.Named("lat", lat), clickhouse.Named("lon", lon), clickhouse.Named("umkreis", float64(d.e.GleiswechselUmkreis)))
	if err != nil {
		return nil, uebersetze(err)
	}
	defer rows.Close()
	var evas []uint32
	for rows.Next() {
		var e uint32
		if err := rows.Scan(&e); err != nil {
			return nil, uebersetze(err)
		}
		evas = append(evas, e)
	}
	if err := rows.Err(); err != nil {
		return nil, uebersetze(err)
	}
	return evas, nil
}

// namensFormen bildet Schreibweisen eines Haltestellennamens, wie die DB ihre Bahnhöfe nennt (klein geschrieben):
// „S+U Jungfernheide Bhf (Berlin)“ ergibt auch „jungfernheide“, „berlin jungfernheide“ und „berlin-jungfernheide“.
func namensFormen(name string) []string {
	n := strings.ToLower(strings.TrimSpace(name))
	formen := map[string]bool{n: true}
	ort := ""
	if i := strings.LastIndex(n, " ("); i > 0 && strings.HasSuffix(n, ")") {
		ort, n = n[i+2:len(n)-1], n[:i]
	}
	for _, vorsatz := range []string{"s+u ", "s ", "u ", "s-bahnhof ", "bahnhof "} {
		n = strings.TrimPrefix(n, vorsatz)
	}
	for _, zusatz := range []string{" bhf", " bahnhof"} {
		n = strings.TrimSuffix(n, zusatz)
	}
	formen[n] = true
	if ort != "" {
		formen[ort+" "+n], formen[ort+"-"+n], formen[n+" ("+ort+")"] = true, true, true
	}
	aus := make([]string, 0, len(formen))
	for f := range formen {
		aus = append(aus, f)
	}
	return aus
}

func prozentVon(teil, ganz uint64) float64 {
	if ganz == 0 {
		return 0
	}
	return float64(teil) / float64(ganz) * 100
}

// Aufwaermen beantwortet nach dem Start die teuerste Frage, die Erkunden beim Öffnen stellt (24.12.2026: 15 s), bevor der
// erste Besucher sie stellt.
func (d *Dienst) Aufwaermen(ctx context.Context) error {
	heute := d.jetzt().In(mustZone(d.e.Zeitzone))
	_, err := d.GleiswechselIm(ctx, Musterfrage{Von: heute.AddDate(0, 0, -1).Format(time.DateOnly), Bis: heute.Format(time.DateOnly)})
	_, leihen := d.leihKacheln(ctx)
	return errors.Join(err, leihen)
}
