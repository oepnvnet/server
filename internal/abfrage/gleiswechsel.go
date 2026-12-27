package abfrage

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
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

var (
	abfrageGleiswechsel       = datenbank.Benenne("gleiswechsel")
	abfrageGleiswechselNamen  = datenbank.Benenne("gleiswechsel_namen")
	abfrageGleiswechselLuecke = datenbank.Benenne("gleiswechsel_luecke")
	abfrageGleiswechselStand  = datenbank.Benenne("gleiswechsel_stand")
)

// gleisStand fasst zusammen, aus welchem Inhalt die Tage in gleis_tag entstanden (je Tag eine Zeile, eva 0). Er gehört in den
// Schlüssel des Zwischenspeichers: Antworten zu abgeschlossenen Tagen gelten einen Tag lang, datenbank.FuelleNach baut einen
// solchen Tag aber neu, wenn die Bahn seinen Plan berichtigt oder er noch fehlte.
func (d *Dienst) gleisStand(ctx context.Context, fenster musterFenster) (stand uint64, err error) {
	if fenster.stunden > 0 || !d.e.Verdichten {
		return 0, nil // rechnet je Halt, ohne gleis_tag
	}
	err = d.zeilen(ctx, abfrageGleiswechselStand, "SELECT sum(cityHash64(tag, plan_abdruck, aenderung_abdruck)) FROM gleis_tag WHERE eva = 0 AND tag BETWEEN toDate(@von) AND toDate(@bis)",
		[]any{clickhouse.Named("von", fenster.von), clickhouse.Named("bis", fenster.bis)}, func(rows driver.Rows) error { return rows.Scan(&stand) })
	return stand, err
}

// gleisQuelle wählt, woraus die Zahlen kommen: ganze Tage aus gleis_tag, die letzten Stunden aus den Angaben je Halt. Fehlt
// in gleis_tag ein Tag, den IRIS hat (nach dem ersten Start holt ihn datenbank.FuelleNach nach), rechnet die Abfrage
// ebenfalls je Halt; der heutige fehlt kurz nach Mitternacht und zählt dann noch nicht.
func (d *Dienst) gleisQuelle(ctx context.Context, fenster musterFenster, bahnhof bool, par []any) (string, error) {
	eva := ""
	if bahnhof {
		eva = " AND eva IN (@evas)"
	}
	if fenster.stunden == 0 && d.e.Verdichten { // ohne editor.verdichten hält niemand gleis_tag frisch
		var fehlen uint64
		if err := d.zeilen(ctx, abfrageGleiswechselLuecke, "SELECT uniqExact(betriebstag) FROM iris_plan WHERE betriebstag BETWEEN toDate(@von) AND toDate(@bis) AND (betriebstag < toDate(@heute) OR @von = @heute)"+
			" AND betriebstag NOT IN (SELECT tag FROM gleis_tag GROUP BY tag)", append(par, clickhouse.Named("heute", d.ortsTag(d.jetzt()))), func(rows driver.Rows) error { return rows.Scan(&fehlen) }); err != nil {
			return "", err
		}
		if fehlen == 0 {
			return fmt.Sprintf("(SELECT '' AS t, if(stunde = %d, NULL, stunde) AS h, eva, halte, wechsel FROM gleis_tag WHERE tag BETWEEN toDate(@von) AND toDate(@bis)%s)", datenbank.GleisOhneStunde, eva), nil
		}
	}
	zeit := "" // die letzten Stunden: Halte mit geplanter Zeit im Fenster
	if fenster.stunden > 0 {
		zeit = " WHERE soll >= @ab AND soll < @ende"
	}
	return "(SELECT if(@mit_tag, ifNull(toString(toDate(soll, @zone)), ''), '') AS t, toHour(soll, @zone) AS h, eva, toUInt64(1) AS halte, toUInt64(wechsel) AS wechsel FROM " +
		datenbank.GleisHalte("betriebstag BETWEEN toDate(@von) AND toDate(@bis)"+eva) + zeit + ")", nil
}

// GleiswechselIm liefert Gleiswechsel im Zeitraum: bundesweit mit den Bahnhöfen mit dem höchsten Anteil,
// mit Bahnhof für die IRIS-Stationen im Umkreis editor.gleiswechsel_umkreis.
func (d *Dienst) GleiswechselIm(ctx context.Context, f Musterfrage) (*Gleiswechsel, error) {
	fenster, err := d.musterFensterVon(f)
	if err != nil {
		return nil, err
	}
	von, bis := fenster.von, fenster.bis
	// Stand vor dem Rechnen: Füllt sich ein Tag währenddessen neu, liegt die Antwort unter dem alten und niemand findet sie mehr
	stand, err := d.gleisStand(ctx, fenster)
	if err != nil {
		return nil, err
	}
	schluessel := fmt.Sprintf("gleiswechsel|%s|%s|%x", fenster.schluessel(), f.Bahnhof, stand)
	if g := d.ausSpeicher(schluessel); g != nil {
		return g.(*Gleiswechsel), nil
	}
	if err := d.belegeWartend(ctx); err != nil {
		return nil, err
	}
	defer d.frei()
	g := &Gleiswechsel{MinHalte: d.e.GleiswechselMinHalte, Stunden: []GleisStunde{}}
	par := []any{clickhouse.Named("von", von), clickhouse.Named("bis", bis), clickhouse.Named("zone", d.e.Zeitzone), clickhouse.Named("mit_tag", fenster.stunden > 0)}
	if fenster.stunden > 0 {
		par = append(par, clickhouse.Named("ab", fenster.ab), clickhouse.Named("ende", fenster.ende))
	}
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
			d.inSpeicher(schluessel, g, von, bis)
			return g, nil
		}
		par = append(par, clickhouse.Named("evas", evas))
	}
	quelle, err := d.gleisQuelle(ctx, fenster, g.Bahnhof != "", par)
	if err != nil {
		return nil, err
	}
	// Stunden und Bahnhöfe aus einem Durchgang
	spalten, gruppen := "toUInt8(grouping(t)) AS je_bahnhof, t, h, toUInt32(eva) AS station", "GROUPING SETS ((t, h), (eva))"
	if g.Bahnhof != "" {
		spalten, gruppen = "toUInt8(0) AS je_bahnhof, t, h, toUInt32(0) AS station", "t, h"
	}
	je := map[uint32]GleisBahnhof{}
	if err := d.zeilen(ctx, abfrageGleiswechsel, "SELECT "+spalten+", sum(halte), sum(wechsel) FROM "+quelle+" GROUP BY "+gruppen+" ORDER BY je_bahnhof, t, h, station", par, func(rows driver.Rows) error {
		var jeBahnhof uint8
		var t string
		var h *uint8
		var eva uint32
		var halte, wechsel uint64
		if err := rows.Scan(&jeBahnhof, &t, &h, &eva, &halte, &wechsel); err != nil {
			return err
		}
		if jeBahnhof == 1 {
			je[eva] = GleisBahnhof{Halte: halte, Wechsel: wechsel, Prozent: prozentVon(wechsel, halte)}
		} else if h != nil { // ohne Zeit zählt ein Halt nur für den Bahnhof
			g.Halte += halte
			g.Wechsel += wechsel
			g.Stunden = append(g.Stunden, GleisStunde{Tag: t, Stunde: int(*h), Halte: halte, Wechsel: wechsel, Prozent: prozentVon(wechsel, halte)})
		}
		return nil
	}); err != nil {
		return nil, err
	}
	g.Prozent, g.Gefunden = prozentVon(g.Wechsel, g.Halte), g.Halte > 0
	if g.Bahnhof == "" && g.Halte > 0 {
		if err := d.zeilen(ctx, abfrageGleiswechselNamen, "SELECT toUInt32(assumeNotNull(eva)) AS e, argMax(name, abgerufen) FROM netex_bahnhof WHERE eva IS NOT NULL GROUP BY e", nil, func(rows driver.Rows) error {
			var eva uint32
			var name string
			err := rows.Scan(&eva, &name)
			if b, ok := je[eva]; ok && name != "" && b.Halte >= uint64(d.e.GleiswechselMinHalte) {
				b.Bahnhof = name
				g.Bahnhoefe = append(g.Bahnhoefe, b)
			}
			return err
		}); err != nil {
			return nil, err
		}
		slices.SortFunc(g.Bahnhoefe, func(x, y GleisBahnhof) int {
			return cmp.Or(cmp.Compare(y.Prozent, x.Prozent), cmp.Compare(y.Halte, x.Halte), strings.Compare(x.Bahnhof, y.Bahnhof))
		})
		g.Bahnhoefe = g.Bahnhoefe[:min(len(g.Bahnhoefe), d.e.GleiswechselAnzahl)]
	}
	g.Hinweis = "Gleisangaben der DB (IRIS); ein Halt zählt als Wechsel, wenn das zuletzt gemeldete Gleis vom geplanten abweicht."
	if g.Bahnhof != "" && !g.Gefunden {
		g.Hinweis = fmt.Sprintf("Für %s liegen im Zeitraum keine Gleisangaben der DB (IRIS) vor.", g.Bahnhof)
	}
	d.inSpeicher(schluessel, g, von, bis)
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
