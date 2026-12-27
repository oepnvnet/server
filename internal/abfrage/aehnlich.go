package abfrage

import (
	"context"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/oepnvnet/server/internal/datenbank"
)

// AehnlicherOrt ist ein Vorschlag zu einem Namen, unter dem es keinen Ort gibt.
type AehnlicherOrt struct {
	Name  string `json:"name"` // Ziel von /ort/<Name>
	Art   string `json:"art"`  // gemeinde oder bahnhof
	Land  string `json:"land"` // Bundesland
	Halte uint64 `json:"halte"`
}

var abfrageAehnlicheOrte = datenbank.Benenne("aehnliche_orte")

// vergleichbar schreibt einen Namen klein, ohne Umlaute und Satzzeichen (SQL-Ausdruck), damit „Muehldorf (Oberbay)“ und
// „Mühldorf a.Inn“ gleich beginnen.
func vergleichbar(ausdruck string) string {
	a := "lowerUTF8(" + ausdruck + ")"
	for _, u := range [][2]string{{"ä", "ae"}, {"ö", "oe"}, {"ü", "ue"}, {"ß", "ss"}} {
		a = "replaceAll(" + a + ", '" + u[0] + "', '" + u[1] + "')"
	}
	return "trimBoth(replaceRegexpAll(" + a + ", '[^\\\\p{L}\\\\p{N}]+', ' '))"
}

// AehnlicheOrte schlägt Gemeinden und Bahnhöfe des letzten vollen Tages vor, deren Name name nahekommt: zuerst Namen, die
// mit ihm beginnen („Titisee“ → Titisee-Neustadt), dann solche, die mit seinem ersten Wort beginnen („Mühldorf (Oberbay)“
// → Mühldorf a.Inn), dann ähnlich geschriebene („Münhcen“ → München). Darin Gemeinden vor Bahnhöfen, große vor kleinen.
func (d *Dienst) AehnlicheOrte(ctx context.Context, name string) ([]AehnlicherOrt, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 200 {
		return nil, eingabe("Einen Ort angeben, etwa /orte/aehnlich?name=Titisee.")
	}
	schluessel := "aehnlich|" + strings.ToLower(name)
	if o := d.ausSpeicher(schluessel); o != nil {
		return o.([]AehnlicherOrt), nil
	}
	if err := d.belegeWartend(ctx); err != nil {
		return nil, err
	}
	defer d.frei()
	gestern := d.jetzt().In(mustZone(d.e.Zeitzone)).AddDate(0, 0, -1).Format(time.DateOnly)
	je := func(art, spalte string) string {
		return "SELECT '" + art + "' AS art, toString(" + spalte + ") AS name, anyHeavy(toString(bundesland)) AS land, sum(halte) AS n FROM ankunft_bahnhof" +
			" WHERE tag = toDate(@gestern) AND " + spalte + " NOT IN ('', 'unbekannt') GROUP BY name"
	}
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageAehnlicheOrte, "WITH "+vergleichbar("@name")+" AS q, splitByChar(' ', q)[1] AS wort"+
		" SELECT name, art, land, n, "+vergleichbar("name")+" AS v, ngramDistance(v, q) AS abstand,"+
		" multiIf(startsWith(v, q), 0, length(wort) >= 4 AND startsWith(concat(v, ' '), concat(wort, ' ')), 1, 2) AS stufe"+
		" FROM ("+je("gemeinde", "gemeinde")+" UNION ALL "+je("bahnhof", "station_name")+")"+
		" WHERE stufe < 2 OR abstand <= @hoechstens"+
		" ORDER BY stufe, if(stufe = 2, round(abstand, 1), 0), art = 'gemeinde' DESC, n DESC, name LIMIT @anzahl",
		clickhouse.Named("name", name), clickhouse.Named("gestern", gestern), clickhouse.Named("hoechstens", d.e.AehnlichAbstand), clickhouse.Named("anzahl", d.e.AehnlichAnzahl))
	if err != nil {
		return nil, uebersetze(err)
	}
	defer rows.Close()
	aus := []AehnlicherOrt{}
	for rows.Next() {
		var o AehnlicherOrt
		var v string
		var abstand float32
		var stufe uint8
		if err := rows.Scan(&o.Name, &o.Art, &o.Land, &o.Halte, &v, &abstand, &stufe); err != nil {
			return nil, uebersetze(err)
		}
		aus = append(aus, o)
	}
	if err := rows.Err(); err != nil {
		return nil, uebersetze(err)
	}
	d.inSpeicher(schluessel, aus, gestern, gestern)
	return aus, nil
}
