package abfrage

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/oepnvnet/server/internal/datenbank"
)

// Aufzüge und Rolltreppen aus den Statusmeldungen (anlage, anlage_status): wie lange eine Anlage im Zeitraum
// außer Betrieb war und welche zu einem Zeitpunkt ausfielen. Welche Quellen zählen, welche Status einen
// Ausfall bedeuten, wie die Typen heißen und wie weit ein Bahnhof reicht, steht in editor.anlagen_*.

// Anlage ist ein Aufzug oder eine Rolltreppe mit ihrem Verlauf im Zeitraum.
type Anlage struct {
	ID             string  `json:"id"`
	Typ            string  `json:"typ"` // Name aus editor.anlagen_typen, etwa „Aufzug“
	Beschreibung   string  `json:"beschreibung"`
	Bahnhof        string  `json:"bahnhof"`
	Lat            float64 `json:"lat"`
	Lon            float64 `json:"lon"`
	Zuletzt        string  `json:"zuletzt"` // „an“, „aus“ oder „unbekannt“ am Ende des Zeitraums
	AusfallStunden float64 `json:"ausfall_stunden"`
	Ausfaelle      uint64  `json:"ausfaelle"` // Wechsel in einen Ausfall-Status
	// Seit: mit Zuletzt „aus“ die erste Meldung des laufenden Ausfalls (RFC 3339), auch vor dem Zeitraum;
	// SeitBeginn: der Ausfall lief schon bei der ersten Meldung der Aufzeichnung, Seit ist dann nur eine Grenze
	Seit       string `json:"seit,omitempty"`
	SeitBeginn bool   `json:"seit_beginn,omitempty"`
}

// AnlagenTyp zählt die Anlagen eines Typs.
type AnlagenTyp struct {
	Typ            string  `json:"typ"`
	Mehrzahl       string  `json:"mehrzahl"`
	Gesamt         int     `json:"gesamt"`
	MitAusfall     int     `json:"mit_ausfall"`
	ZuletztAus     int     `json:"zuletzt_aus"`
	AusfallStunden float64 `json:"ausfall_stunden"` // Summe über alle Anlagen des Typs
}

// Anlagen ist die Antwort für einen Zeitraum, bundesweit oder um einen Bahnhof.
type Anlagen struct {
	Bahnhof  string       `json:"bahnhof,omitempty"`
	UmkreisM int          `json:"umkreis_m,omitempty"`
	Bis      string       `json:"bis"` // Ende des Zeitraums (höchstens jetzt), RFC 3339
	Typen    []AnlagenTyp `json:"typen"`
	Anlagen  []Anlage     `json:"anlagen,omitempty"` // nur mit Bahnhof, Ausfälle zuerst
	Hinweis  string       `json:"hinweis"`
	Gefunden bool         `json:"gefunden"` // mit Bahnhof: Anlagen im Umkreis vorhanden
	Quellen  []string     `json:"quellen"`
}

// AnlageAus ist eine Anlage, die zu einem Zeitpunkt außer Betrieb war.
type AnlageAus struct {
	Anlage
	Erlaeuterung string `json:"erlaeuterung"`
}

// Anlagenfrage für einen Zeitpunkt (Ebene der Lage).
type Anlagenfrage struct {
	Zeit string `json:"zeit"` // RFC 3339
}

// anlagenTypen zerlegt editor.anlagen_typen ("SCHLÜSSEL|Name|Mehrzahl").
func (d *Dienst) anlagenTypen() (schluessel []string, name, mehrzahl map[string]string) {
	name, mehrzahl = map[string]string{}, map[string]string{}
	for _, t := range d.e.AnlagenTypen {
		teile := strings.Split(t, "|")
		if len(teile) != 3 {
			continue // die Prüfung der Einstellungen meldet das beim Start
		}
		schluessel = append(schluessel, teile[0])
		name[teile[0]], mehrzahl[teile[0]] = teile[1], teile[2]
	}
	return
}

var abfrageAnlagenStammdaten = datenbank.Benenne("anlagen_stammdaten")

// anlagenStammdaten liest die jüngsten Angaben je Anlage, optional nur im Umkreis eines Punkts.
func (d *Dienst) anlagenStammdaten(ctx context.Context, umLat, umLon float64, umkreis int) (map[string]*Anlage, error) {
	typen, name, _ := d.anlagenTypen()
	sql := "SELECT a.anlage_id, a.typ, a.beschreibung, ifNull(a.lat, 0), ifNull(a.lon, 0), ifNull(n.name, '') FROM (" +
		"SELECT anlage_id, argMax(typ, abgerufen) AS typ, argMax(beschreibung, abgerufen) AS beschreibung, argMax(lat, abgerufen) AS lat," +
		" argMax(lon, abgerufen) AS lon, argMax(bahnhof, abgerufen) AS bahnhof, argMax(vorhanden, abgerufen) AS vorhanden" +
		" FROM anlage WHERE quelle IN (@quellen) GROUP BY anlage_id) AS a" +
		" LEFT JOIN (SELECT stada, argMax(name, abgerufen) AS name FROM netex_bahnhof WHERE stada != '' GROUP BY stada) AS n ON n.stada = a.bahnhof" +
		" WHERE a.vorhanden = 1 AND toString(a.typ) IN (@typen)"
	par := []any{clickhouse.Named("quellen", d.e.AnlagenQuellen), clickhouse.Named("typen", typen)}
	if umkreis > 0 {
		sql += " AND a.lat IS NOT NULL AND geoDistance(a.lon, a.lat, @lon, @lat) <= @umkreis"
		par = append(par, clickhouse.Named("lat", umLat), clickhouse.Named("lon", umLon), clickhouse.Named("umkreis", float64(umkreis)))
	}
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageAnlagenStammdaten, sql, par...)
	if err != nil {
		return nil, uebersetze(err)
	}
	defer rows.Close()
	aus := map[string]*Anlage{}
	for rows.Next() {
		a := &Anlage{Zuletzt: "unbekannt"}
		if err := rows.Scan(&a.ID, &a.Typ, &a.Beschreibung, &a.Lat, &a.Lon, &a.Bahnhof); err != nil {
			return nil, uebersetze(err)
		}
		a.Typ = name[a.Typ]
		aus[a.ID] = a
	}
	if err := rows.Err(); err != nil {
		return nil, uebersetze(err)
	}
	return aus, nil
}

// zeitfenster: Beginn des ersten und Ende des letzten Tags in Ortszeit, das Ende höchstens jetzt (UTC).
func (d *Dienst) zeitfenster(von, bis string) (time.Time, time.Time, error) {
	zone, err := time.LoadLocation(d.e.Zeitzone)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	a, _ := time.ParseInLocation(time.DateOnly, von, zone)
	b, _ := time.ParseInLocation(time.DateOnly, bis, zone)
	ende := b.AddDate(0, 0, 1)
	if j := d.jetzt(); ende.After(j) {
		ende = j
	}
	return a.UTC(), ende.UTC(), nil
}

const zeitFormat = "2006-01-02 15:04:05.000"

// AnlagenIm liefert Ausfälle der Aufzüge und Rolltreppen im Zeitraum: bundesweit je Typ, mit Bahnhof dazu
// jede Anlage im Umkreis editor.anlagen_umkreis.
func (d *Dienst) AnlagenIm(ctx context.Context, f Musterfrage) (*Anlagen, error) {
	von, bis, err := d.musterZeitraum(f)
	if err != nil {
		return nil, err
	}
	start, ende, err := d.zeitfenster(von, bis)
	if err != nil {
		return nil, err
	}
	schluessel := "anlagen|" + von + "|" + bis + "|" + f.Bahnhof + "|" + ende.Truncate(time.Minute).Format(time.RFC3339)
	if a := d.ausSpeicher(schluessel); a != nil {
		return a.(*Anlagen), nil
	}
	if err := d.belegeWartend(ctx); err != nil {
		return nil, err
	}
	defer d.frei()
	antwort := &Anlagen{Bis: ende.Format(time.RFC3339), Quellen: d.e.AnlagenQuellen}
	var lat, lon float64
	umkreis := 0
	if b := strings.TrimSpace(f.Bahnhof); b != "" {
		antwort.Bahnhof, antwort.UmkreisM, umkreis = b, d.e.AnlagenUmkreis, d.e.AnlagenUmkreis
		if lat, lon, err = d.bahnhofLage(ctx, b, von, bis); err != nil {
			return nil, err
		}
	}
	stamm, err := d.anlagenStammdaten(ctx, lat, lon, umkreis)
	if err != nil {
		return nil, err
	}
	if len(stamm) > 0 {
		if err := d.anlagenVerlauf(ctx, stamm, start, ende); err != nil {
			return nil, err
		}
	}
	typen, name, mehrzahl := d.anlagenTypen()
	je := map[string]*AnlagenTyp{}
	for _, t := range typen {
		je[name[t]] = &AnlagenTyp{Typ: name[t], Mehrzahl: mehrzahl[t]}
	}
	for _, a := range stamm {
		t := je[a.Typ]
		if t == nil {
			continue
		}
		t.Gesamt++
		t.AusfallStunden += a.AusfallStunden
		if a.AusfallStunden > 0 {
			t.MitAusfall++
		}
		if a.Zuletzt == "aus" {
			t.ZuletztAus++
		}
		if umkreis > 0 {
			antwort.Anlagen = append(antwort.Anlagen, *a)
		}
	}
	for _, t := range typen {
		antwort.Typen = append(antwort.Typen, *je[name[t]])
	}
	sort.Slice(antwort.Anlagen, func(i, j int) bool {
		x, y := antwort.Anlagen[i], antwort.Anlagen[j]
		if x.AusfallStunden != y.AusfallStunden {
			return x.AusfallStunden > y.AusfallStunden
		}
		if x.Typ != y.Typ {
			return x.Typ < y.Typ
		}
		if x.Beschreibung != y.Beschreibung {
			return x.Beschreibung < y.Beschreibung
		}
		return x.ID < y.ID // zwei gleich beschriebene Aufzüge (Berlin Hbf) tauschten sonst die Plätze
	})
	antwort.Gefunden = len(stamm) > 0
	antwort.Hinweis = fmt.Sprintf("Gerechnet aus den Statuswechseln bis %s Uhr.", ende.In(mustZone(d.e.Zeitzone)).Format("02.01. 15:04"))
	if umkreis > 0 && !antwort.Gefunden {
		antwort.Hinweis = fmt.Sprintf("Im Umkreis von %d m um %s melden die Quellen keine Aufzüge oder Rolltreppen.", umkreis, antwort.Bahnhof)
	}
	d.inSpeicher(schluessel, antwort, von, bis)
	return antwort, nil
}

var abfrageBahnhofLage = datenbank.Benenne("bahnhof_lage")

// bahnhofLage liefert die mittlere Lage eines Bahnhofs (Name wie in der Auswahl) aus den Ankünften des Zeitraums,
// je Schlüssel von ankunft_bahnhof einmal gezählt: ein offener Tag hat dort mehrere Zeilen je Schlüssel (Teilsummen
// der Runden des Faktenschreibers). Meint der Name mehrere Städte, gilt die mit den meisten Zeilen.
func (d *Dienst) bahnhofLage(ctx context.Context, bahnhof, von, bis string) (float64, float64, error) {
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageBahnhofLage, "SELECT toFloat64(avg(b_lat)), toFloat64(avg(b_lon)), count() FROM"+
		" (SELECT any(station_name) AS b_name, any(lat) AS b_lat, any(lon) AS b_lon FROM ankunft_bahnhof_aktuell"+
		" WHERE station_name IN (@bahnhof) AND tag BETWEEN toDate(@von) AND toDate(@bis) AND lat != 0 GROUP BY "+datenbank.VerdichtungsGruppen("ankunft_bahnhof")+") GROUP BY b_name ORDER BY count() DESC, b_name LIMIT 1",
		clickhouse.Named("bahnhof", d.v.stationsnamen(bahnhof)), clickhouse.Named("von", von), clickhouse.Named("bis", bis))
	if err != nil {
		return 0, 0, uebersetze(err)
	}
	defer rows.Close()
	var lat, lon float64
	var n uint64
	if rows.Next() {
		if err := rows.Scan(&lat, &lon, &n); err != nil {
			return 0, 0, uebersetze(err)
		}
	}
	if n == 0 {
		return 0, 0, eingabe("Den Bahnhof %q gibt es im Zeitraum nicht in den Ankünften. Einen Bahnhof aus der Suche wählen.", bahnhof)
	}
	return lat, lon, nil
}

var abfrageAnlagenVerlauf = datenbank.Benenne("anlagen_verlauf")

// anlagenVerlauf rechnet je Anlage Ausfallzeit, Zahl der Ausfälle und den Status am Ende des Zeitraums.
// Jede Meldung gilt bis zur nächsten; die letzte bis zum Ende des Zeitraums.
func (d *Dienst) anlagenVerlauf(ctx context.Context, stamm map[string]*Anlage, start, ende time.Time) error {
	ids := make([]string, 0, len(stamm))
	for id := range stamm {
		ids = append(ids, id)
	}
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageAnlagenVerlauf, "SELECT anlage_id,"+
		" toFloat64(sumIf(dateDiff('millisecond', greatest(ab, toDateTime64(@start, 3, 'UTC')), least(naechste, toDateTime64(@ende, 3, 'UTC'))), status IN (@aus) AND naechste > toDateTime64(@start, 3, 'UTC'))) / 3600000,"+
		" countIf(status IN (@aus) AND vorher NOT IN (@aus) AND naechste > toDateTime64(@start, 3, 'UTC')),"+
		" toString(argMax(status, ab)), toString(minIf(ab, status IN (@aus) AND ab > letzt_an)), any(letzt_an) < toDateTime64('2000-01-01 00:00:00', 3, 'UTC') FROM ("+
		"SELECT anlage_id, abgerufen AS ab, status, lagInFrame(status, 1, '') OVER w AS vorher,"+
		" leadInFrame(abgerufen, 1, toDateTime64(@ende, 3, 'UTC')) OVER w AS naechste,"+
		" maxIf(abgerufen, status NOT IN (@aus)) OVER w AS letzt_an"+
		" FROM anlage_status WHERE quelle IN (@quellen) AND anlage_id IN (@ids) AND abgerufen < toDateTime64(@ende, 3, 'UTC')"+
		" WINDOW w AS (PARTITION BY anlage_id ORDER BY abgerufen ROWS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING)) GROUP BY anlage_id",
		clickhouse.Named("start", start.Format(zeitFormat)), clickhouse.Named("ende", ende.Format(zeitFormat)),
		clickhouse.Named("aus", d.e.AnlagenAusfall), clickhouse.Named("quellen", d.e.AnlagenQuellen), clickhouse.Named("ids", ids))
	if err != nil {
		return uebersetze(err)
	}
	defer rows.Close()
	ausfall := map[string]bool{}
	for _, s := range d.e.AnlagenAusfall {
		ausfall[s] = true
	}
	betrieb := map[string]bool{}
	for _, s := range d.e.AnlagenBetrieb {
		betrieb[s] = true
	}
	for rows.Next() {
		var id, zuletzt, seit string
		var stunden float64
		var n uint64
		var vonBeginn bool
		if err := rows.Scan(&id, &stunden, &n, &zuletzt, &seit, &vonBeginn); err != nil {
			return uebersetze(err)
		}
		a := stamm[id]
		if a == nil {
			continue
		}
		a.AusfallStunden, a.Ausfaelle = stunden, n
		switch {
		case ausfall[zuletzt]:
			a.Zuletzt, a.Seit, a.SeitBeginn = "aus", seitZeit(seit), vonBeginn
		case betrieb[zuletzt]:
			a.Zuletzt = "an"
		}
	}
	if err := rows.Err(); err != nil {
		return uebersetze(err)
	}
	return nil
}

var abfrageAnlagenAus = datenbank.Benenne("anlagen_aus")

// AnlagenAus liefert die Anlagen, die zum Zeitpunkt außer Betrieb waren, mit Beginn des laufenden Ausfalls.
func (d *Dienst) AnlagenAus(ctx context.Context, f Anlagenfrage) ([]AnlageAus, error) {
	zeit, err := time.Parse(time.RFC3339, f.Zeit)
	if err != nil {
		return nil, eingabe("zeit = %q ist kein Zeitpunkt. Form wie 2026-10-07T08:00:00Z angeben.", f.Zeit)
	}
	if j := d.jetzt(); zeit.After(j) {
		zeit = j
	}
	zeit = zeit.UTC().Truncate(time.Minute)
	schluessel := "anlagen-aus|" + zeit.Format(time.RFC3339)
	if a := d.ausSpeicher(schluessel); a != nil {
		return a.([]AnlageAus), nil
	}
	if err := d.belegeWartend(ctx); err != nil {
		return nil, err
	}
	defer d.frei()
	stamm, err := d.anlagenStammdaten(ctx, 0, 0, 0)
	if err != nil {
		return nil, err
	}
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageAnlagenAus, "SELECT anlage_id, toString(any(zuletzt)), toString(minIf(ab, status IN (@aus) AND ab > letzt_an)), any(letzt_an) < toDateTime64('2000-01-01 00:00:00', 3, 'UTC'),"+
		" any(erl) FROM (SELECT anlage_id, abgerufen AS ab, status,"+
		" argMax(status, abgerufen) OVER p AS zuletzt, argMax(erlaeuterung, abgerufen) OVER p AS erl,"+
		" maxIf(abgerufen, status NOT IN (@aus)) OVER p AS letzt_an"+
		" FROM anlage_status WHERE quelle IN (@quellen) AND abgerufen <= toDateTime64(@zeit, 3, 'UTC')"+
		" WINDOW p AS (PARTITION BY anlage_id)) WHERE zuletzt IN (@aus) GROUP BY anlage_id",
		clickhouse.Named("aus", d.e.AnlagenAusfall), clickhouse.Named("quellen", d.e.AnlagenQuellen), clickhouse.Named("zeit", zeit.Format(zeitFormat)))
	if err != nil {
		return nil, uebersetze(err)
	}
	defer rows.Close()
	aus := []AnlageAus{}
	for rows.Next() {
		var id, status, seit, erl string
		var vonBeginn bool
		if err := rows.Scan(&id, &status, &seit, &vonBeginn, &erl); err != nil {
			return nil, uebersetze(err)
		}
		a := stamm[id]
		if a == nil || a.Lat == 0 {
			continue
		}
		x := AnlageAus{Anlage: *a, Erlaeuterung: d.anlagenGrund(erl)}
		x.Zuletzt, x.Seit, x.SeitBeginn = "aus", seitZeit(seit), vonBeginn
		aus = append(aus, x)
	}
	if err := rows.Err(); err != nil {
		return nil, uebersetze(err)
	}
	sort.Slice(aus, func(i, j int) bool { return aus[i].Seit < aus[j].Seit })
	d.inSpeicher(schluessel, aus, d.ortsTag(zeit), d.ortsTag(zeit))
	return aus, nil
}

// seitZeit liest den Beginn eines Ausfalls aus ClickHouse (UTC) als RFC 3339; leer ohne Beginn.
func seitZeit(s string) string {
	if t, err := time.Parse("2006-01-02 15:04:05.999", s); err == nil && t.Year() > 2000 {
		return t.Format(time.RFC3339)
	}
	return ""
}

// anlagenGrund übersetzt die Erläuterung der Quelle nach editor.anlagen_gruende; unbekannte bleiben, wie sie sind.
func (d *Dienst) anlagenGrund(erl string) string {
	for _, g := range d.e.AnlagenGruende {
		if teile := strings.SplitN(g, "|", 2); len(teile) == 2 && strings.EqualFold(teile[0], erl) {
			return teile[1]
		}
	}
	return erl
}

func mustZone(name string) *time.Location {
	z, err := time.LoadLocation(name)
	if err != nil {
		return time.UTC
	}
	return z
}
