package abfrage

import (
	"context"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/oepnvnet/server/internal/datenbank"
)

// Ursachen im Zusammenhang (A3): Pünktlichkeit, Verspätung und Ausfälle nach Wetterwarnung (Ereignis und Schwere
// des DWD am Halt), nach Ferien und Schulzeit und je Bundesland mit und ohne Warnung, über die letzten
// editor.zahlen_tage Tage bis zum gewählten.

// ZusammenhangZeile ist eine Gruppe.
type ZusammenhangZeile struct {
	Wert       string   `json:"wert"`
	Halte      uint64   `json:"halte"`
	Puenktlich *float64 `json:"puenktlich"` // Prozent der Halte mit Echtzeit höchstens Toleranz
	Mittel     *float64 `json:"mittel"`     // mittlere Verspätung, Minuten
	Ausfall    *float64 `json:"ausfall"`    // Prozent der Halte ausgefallen oder ausgelassen
}

// LandWetter vergleicht ein Bundesland mit und ohne Warnung.
type LandWetter struct {
	Land     string   `json:"land"`
	Ohne     *float64 `json:"ohne"`
	Mit      *float64 `json:"mit"`
	HalteMit uint64   `json:"halte_mit"`
}

// WocheZelle ist eine Stunde eines Wochentags (1 Montag … 7 Sonntag) über alle Tage des Zeitraums (A4).
type WocheZelle struct {
	Wochentag  int      `json:"wochentag"`
	Stunde     int      `json:"stunde"`
	Halte      uint64   `json:"halte"`
	Puenktlich *float64 `json:"puenktlich"`
}

// Zusammenhang ist die Antwort.
type Zusammenhang struct {
	Von         string              `json:"von"` // erster Tag des Zeitraums mit Echtzeit
	Bis         string              `json:"bis"`
	ToleranzMin int                 `json:"toleranz_min"`
	Ereignisse  []ZusammenhangZeile `json:"ereignisse"` // „keine Warnung“ zuerst
	Schwere     []ZusammenhangZeile `json:"schwere"`
	Tagesart    []ZusammenhangZeile `json:"tagesart"`
	Laender     []LandWetter        `json:"laender"`
	Woche       []WocheZelle        `json:"woche"`   // Zellen mit mindestens editor.woche_min_halte Halten
	TageJe      map[int]int         `json:"tage_je"` // Zahl der Tage je Wochentag

	abGefragt string // wie in ZugVerlauf
}

var (
	abfrageZusammenhangWarnung = datenbank.Benenne("zusammenhang_warnung")
	abfrageZusammenhangLand    = datenbank.Benenne("zusammenhang_land")
)

// Zusammenhang wertet die Tage bis tag aus (leer: heute).
func (d *Dienst) Zusammenhang(ctx context.Context, tag string) (*Zusammenhang, error) {
	if tag == "" {
		tag = d.ortsTag(d.jetzt())
	}
	t, err := time.Parse(time.DateOnly, tag)
	if err != nil {
		return nil, eingabe("Der Tag %q ist kein Datum. Form wie 2026-10-09 verwenden.", tag)
	}
	von := t.AddDate(0, 0, -(d.e.ZahlenTage - 1)).Format(time.DateOnly)
	schluessel := "zusammenhang|" + tag
	if z, ok := d.ausSpeicher(schluessel).(*Zusammenhang); ok {
		return z, nil
	}
	if err := d.belegeWartend(ctx); err != nil {
		return nil, err
	}
	defer d.frei()
	gefragt := von // wie in zugVerlauf
	if von, err = d.abErstemTag(ctx, von, tag); err != nil {
		return nil, err
	}
	tol := int64(d.e.ToleranzVorgabe.D().Seconds())
	z := &Zusammenhang{abGefragt: gefragt, Von: von, Bis: tag, ToleranzMin: int(tol / 60), Ereignisse: []ZusammenhangZeile{}, Schwere: []ZusammenhangZeile{}, Tagesart: []ZusammenhangZeile{}, Laender: []LandWetter{}}
	tolMin := min(tol/60, 60) // die Verteilung in ankunft_linie zählt in ganzen Minuten; 61 steht für „mehr“
	par := []any{clickhouse.Named("von", von), clickhouse.Named("bis", tag), clickhouse.Named("tol", tol), clickhouse.Named("tol_min", tolMin), clickhouse.Named("min", d.e.ZusammenhangMinHalte)}
	q := d.zusammenhangQuellen()
	werte, quelle := q.werte, q.quelle
	gruppen := []struct {
		ausdruck string
		ziel     *[]ZusammenhangZeile
	}{
		{"if(toString(wetter_ereignis) = '', 'keine Warnung', toString(wetter_ereignis))", &z.Ereignisse},
		{"if(toString(wetter) IN ('', 'keine'), 'keine Warnung', toString(wetter))", &z.Schwere},
		{"toString(tagesart)", &z.Tagesart},
	}
	for _, g := range gruppen {
		rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageZusammenhangWarnung, "SELECT "+g.ausdruck+" AS w, "+werte+quelle+" GROUP BY w HAVING "+q.halte+" >= @min ORDER BY w = 'keine Warnung' DESC, "+q.halte+" DESC", par...)
		if err != nil {
			return nil, uebersetze(err)
		}
		for rows.Next() {
			var x ZusammenhangZeile
			if err := rows.Scan(&x.Wert, &x.Halte, &x.Puenktlich, &x.Mittel, &x.Ausfall); err != nil {
				rows.Close()
				return nil, uebersetze(err)
			}
			x.Puenktlich, x.Mittel, x.Ausfall = endlich(x.Puenktlich), endlich(x.Mittel), endlich(x.Ausfall)
			*g.ziel = append(*g.ziel, x)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, uebersetze(err)
		}
	}
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageZusammenhangLand, q.land, par...)
	if err != nil {
		return nil, uebersetze(err)
	}
	defer rows.Close()
	for rows.Next() {
		var x LandWetter
		if err := rows.Scan(&x.Land, &x.Ohne, &x.Mit, &x.HalteMit); err != nil {
			return nil, uebersetze(err)
		}
		x.Ohne, x.Mit = endlich(x.Ohne), endlich(x.Mit)
		z.Laender = append(z.Laender, x)
	}
	if err := rows.Err(); err != nil {
		return nil, uebersetze(err)
	}
	if err := d.woche(ctx, z, par, q.woche); err != nil {
		return nil, err
	}
	d.inSpeicher(schluessel, z, gefragt, tag)
	return z, nil
}

var abfrageZusammenhangWoche = datenbank.Benenne("zusammenhang_woche")

// woche füllt die Wärmekarte Wochentag × Stunde und die Zahl der Tage je Wochentag (A4). Ein Tag zählt nur für
// seinen eigenen Wochentag: Fahrten nach Mitternacht fallen in den nächsten Wochentag, ihr Betriebstag nicht.
func (d *Dienst) woche(ctx context.Context, z *Zusammenhang, par []any, sql string) error {
	z.Woche, z.TageJe = []WocheZelle{}, map[int]int{}
	par = append(par, clickhouse.Named("min_woche", d.e.WocheMinHalte))
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageZusammenhangWoche, sql, par...)
	if err != nil {
		return uebersetze(err)
	}
	defer rows.Close()
	for rows.Next() {
		var wt, st uint8
		var x WocheZelle
		var tage uint64
		if err := rows.Scan(&wt, &st, &x.Halte, &x.Puenktlich, &tage); err != nil {
			return uebersetze(err)
		}
		x.Wochentag, x.Stunde, x.Puenktlich = int(wt), int(st), endlich(x.Puenktlich)
		z.TageJe[x.Wochentag] = max(z.TageJe[x.Wochentag], int(tage))
		if x.Halte >= uint64(d.e.WocheMinHalte) {
			z.Woche = append(z.Woche, x)
		}
	}
	if err := rows.Err(); err != nil {
		return uebersetze(err)
	}
	return nil
}

// zusammenhangSQL fasst die Teile der Abfragen von Zusammenhang zusammen, die von der Quelle abhängen.
type zusammenhangSQL struct {
	werte, quelle string // Kennzahlen und FROM-Teil der Gruppen nach Ereignis, Schwere und Tagesart
	halte         string // Ausdruck der Halte einer Gruppe (für Mindestzahl und Reihenfolge)
	land          string // Pünktlichkeit je Bundesland ohne und mit Wetterereignis
	woche         string // Wärmekarte Wochentag × Stunde
}

// zusammenhangQuellen wählt die Quelle: mit editor.verdichten die Tabelle ankunft_linie (je Tag, Stunde, Linie,
// Bundesland eine Zeile, Pünktlichkeit aus der Verteilung je Minute), sonst ankunft. Beide Wege liefern dieselben
// Zahlen. Gemessen am 19.11.2026: 18 Mio. Zeilen in ankunft_linie gegen 651 Mio. in ankunft; die Abfragen über 60 Tage
// brauchen 0,1 bis 0,2 s statt 6 bis 13 s.
func (d *Dienst) zusammenhangQuellen() zusammenhangSQL {
	if !d.e.Verdichten {
		const quelle = " FROM (SELECT *, echtzeit = 1 AND status = 'gefahren' AS g FROM ankunft_aktuell WHERE tag BETWEEN toDate(@von) AND toDate(@bis) AND toString(tagesart) NOT LIKE 'ohne Kalender%')"
		return zusammenhangSQL{
			werte: "count(), if(countIf(g) = 0, NULL, 100 * countIf(g AND verspaetung_s <= @tol) / countIf(g)), if(countIf(g) = 0, NULL, avgIf(verspaetung_s, g) / 60)," +
				" if(countIf(echtzeit = 1) = 0, NULL, 100 * countIf(echtzeit = 1 AND status IN ('ausgefallen', 'ausgelassen')) / countIf(echtzeit = 1))",
			quelle: quelle,
			halte:  "count()",
			land: "SELECT toString(bundesland) AS l," +
				" if(countIf(g AND toString(wetter_ereignis) = '') = 0, NULL, 100 * countIf(g AND toString(wetter_ereignis) = '' AND verspaetung_s <= @tol) / countIf(g AND toString(wetter_ereignis) = ''))," +
				" if(countIf(g AND toString(wetter_ereignis) != '') = 0, NULL, 100 * countIf(g AND toString(wetter_ereignis) != '' AND verspaetung_s <= @tol) / countIf(g AND toString(wetter_ereignis) != ''))," +
				" countIf(toString(wetter_ereignis) != '')" + quelle + " GROUP BY l HAVING countIf(toString(wetter_ereignis) != '') >= @min AND l != 'unbekannt' ORDER BY l",
			woche: "SELECT wochentag, stunde, count(), if(countIf(g) = 0, NULL, 100 * countIf(g AND verspaetung_s <= @tol) / countIf(g)), uniqExactIf(tag, toDayOfWeek(tag) = wochentag)" +
				quelle + " GROUP BY wochentag, stunde ORDER BY wochentag, stunde",
		}
	}
	const wo = " FROM ankunft_linie_aktuell WHERE tag BETWEEN toDate(@von) AND toDate(@bis) AND toString(tagesart) NOT LIKE 'ohne Kalender%'"
	const puenktlich = "arraySum(arraySlice(sumForEach(verteilung), 1, @tol_min + 1))"
	return zusammenhangSQL{
		werte: "sum(halte), if(sum(gefahren) = 0, NULL, 100 * " + puenktlich + " / sum(gefahren)), if(sum(gefahren) = 0, NULL, sum(verspaetung_summe) / sum(gefahren) / 60)," +
			" if(sum(mit) = 0, NULL, 100 * sum(ausfaelle) / sum(mit))",
		quelle: wo,
		halte:  "sum(halte)",
		// erst je Land und Ereignis-Ja/Nein zusammenfassen (die Verteilung braucht sumForEach), dann die beiden Spalten bilden
		land: "SELECT l, if(sumIf(g, NOT hat) = 0, NULL, 100 * sumIf(p, NOT hat) / sumIf(g, NOT hat)), if(sumIf(g, hat) = 0, NULL, 100 * sumIf(p, hat) / sumIf(g, hat)), sumIf(h, hat)" +
			" FROM (SELECT toString(bundesland) AS l, toString(wetter_ereignis) != '' AS hat, sum(halte) AS h, sum(gefahren) AS g, " + puenktlich + " AS p" +
			wo + " GROUP BY l, hat) GROUP BY l HAVING sumIf(h, hat) >= @min AND l != 'unbekannt' ORDER BY l",
		woche: "SELECT wochentag, stunde, sum(halte), if(sum(gefahren) = 0, NULL, 100 * " + puenktlich + " / sum(gefahren)), uniqExactIf(tag, toDayOfWeek(tag) = wochentag)" +
			wo + " GROUP BY wochentag, stunde ORDER BY wochentag, stunde",
	}
}
