package abfrage

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/pelletier/go-toml/v2"
)

// Muster beantworten die Leitfragen der Normalansicht: warum es hakt (Ursachen aus IRIS), wo Verspätung
// entsteht (Zuwachs zwischen zwei Halten) und wie viel Puffer man an einem Bahnhof zum Umsteigen braucht.

//go:embed ursachen.toml
var ursachenTOML string

// UrsachenGruppe fasst IRIS-Codes in Alltagssprache zusammen.
type UrsachenGruppe struct {
	Schluessel string `toml:"schluessel"`
	Name       string `toml:"name"`
	Satz       string `toml:"satz"` // ergänzt „Wenn es hakte, …“
	Erklaerung string `toml:"erklaerung"`
	Codes      []int  `toml:"codes"`
}

// UrsachenCode ist ein IRIS-Code mit Text.
type UrsachenCode struct {
	Nr   int    `toml:"nr"`
	Text string `toml:"text"`
}

// Ursachen ist der Katalog aus ursachen.toml.
type Ursachen struct {
	Gruppen []UrsachenGruppe `toml:"gruppe"`
	Codes   []UrsachenCode   `toml:"code"`
	gruppe  map[int]int
	text    map[int]string
}

// ursachenKatalog ist der eingebettete Katalog; ein Fehler darin fällt beim Start und im Test auf.
var ursachenKatalog = func() *Ursachen {
	u, err := LadeUrsachen()
	if err != nil {
		panic(err)
	}
	return u
}()

// LadeUrsachen liest den eingebetteten Katalog; jeder Code gehört höchstens zu einer Gruppe.
func LadeUrsachen() (*Ursachen, error) {
	var u Ursachen
	if err := toml.Unmarshal([]byte(ursachenTOML), &u); err != nil {
		return nil, fmt.Errorf("Der Katalog der Ursachen ist nicht lesbar: %w", err)
	}
	u.gruppe, u.text = map[int]int{}, map[int]string{}
	for i, g := range u.Gruppen {
		for _, c := range g.Codes {
			if j, ok := u.gruppe[c]; ok {
				return nil, fmt.Errorf("Ursachen-Code %d steht in den Gruppen %s und %s. Jeder Code gehört in eine Gruppe.", c, u.Gruppen[j].Schluessel, g.Schluessel)
			}
			u.gruppe[c] = i
		}
	}
	for _, c := range u.Codes {
		u.text[c.Nr] = c.Text
	}
	return &u, nil
}

// Musterfrage wählt Zeitraum und, für den Puffer, einen Bahnhof.
type Musterfrage struct {
	Von     string `json:"von"`
	Bis     string `json:"bis"`
	Bahnhof string `json:"bahnhof"`
	Linie   string `json:"linie"` // Wert der Dimension linie, etwa „RE4 · DB Regio NRW“; grenzt die Entstehung auf diese Linie ein
	// Filter ist die Auswahl der Seite (Bahnhof, Ort, Linie, Zug …): die Entstehung zeigt dann nur Abschnitte, die in
	// der Auswahl ankommen, auf Fahrten, die sie berühren
	Filter []Filter `json:"filter"`
	// Stunden (1 bis StundenMax): statt von/bis die letzten Stunden bis jetzt wie bei Erkunden (Frage.Stunden). Nur
	// Gleiswechsel, Ursachen und Entstehung kennen es; die anderen Muster lehnen es ab.
	Stunden int `json:"stunden"`
}

// musterFenster ist der Zeitraum einer Musterfrage: ganze Tage, mit Stunden zusätzlich die Zeit von ab bis vor ende
// (UTC). Tage begrenzen das Lesen nach Partitionen, ab und ende schneiden die Stunden genau.
type musterFenster struct {
	von, bis string
	ab, ende time.Time
	stunden  int
}

// schluessel unterscheidet Fenster im Zwischenspeicher; mit Stunden wechselt es mit jeder Stunde.
func (m musterFenster) schluessel() string {
	if m.stunden == 0 {
		return m.von + "|" + m.bis
	}
	return fmt.Sprintf("%s|%s|%d|%d", m.von, m.bis, m.stunden, m.ab.Unix())
}

// filterSchluessel macht aus der Auswahl einen Teil des Schlüssels im Zwischenspeicher.
func filterSchluessel(f []Filter) string {
	if len(f) == 0 {
		return ""
	}
	b, _ := json.Marshal(f)
	return string(b)
}

// musterZeitraum liefert die Tage einer Musterfrage für Muster ohne Stunden.
func (d *Dienst) musterZeitraum(f Musterfrage) (string, string, error) {
	if f.Stunden != 0 {
		return "", "", eingabe("stunden gibt es nur für Gleiswechsel, Ursachen und Entstehung. von und bis angeben.")
	}
	m, err := d.musterFensterVon(f)
	return m.von, m.bis, err
}

// musterFensterVon liefert den Zeitraum einer Musterfrage, mit Stunden wie bedingungen: ab dem Beginn der Stunde
// Stunden-1 vor der laufenden (Ortszeit) bis zum Ende der laufenden.
func (d *Dienst) musterFensterVon(f Musterfrage) (musterFenster, error) {
	if f.Stunden != 0 {
		if f.Stunden < 1 || f.Stunden > StundenMax {
			return musterFenster{}, eingabe("stunden = %d liegt außerhalb von 1 bis %d.", f.Stunden, StundenMax)
		}
		jetzt := d.jetzt().In(mustZone(d.e.Zeitzone))
		stunde := time.Date(jetzt.Year(), jetzt.Month(), jetzt.Day(), jetzt.Hour(), 0, 0, 0, jetzt.Location())
		ab := stunde.Add(-time.Duration(f.Stunden-1) * time.Hour)
		return musterFenster{von: ab.Format(time.DateOnly), bis: jetzt.Format(time.DateOnly), ab: ab.UTC(), ende: stunde.Add(time.Hour).UTC(), stunden: f.Stunden}, nil
	}
	von, err := time.Parse(time.DateOnly, f.Von)
	if err != nil {
		return musterFenster{}, eingabe("von = %q ist kein Tag. Form JJJJ-MM-TT angeben, etwa 2026-10-07.", f.Von)
	}
	bis := von
	if f.Bis != "" {
		if bis, err = time.Parse(time.DateOnly, f.Bis); err != nil || bis.Before(von) {
			return musterFenster{}, eingabe("bis = %q ist kein Tag ab %s. Form JJJJ-MM-TT angeben.", f.Bis, f.Von)
		}
	}
	if tage := int(bis.Sub(von).Hours()/24) + 1; tage > d.e.MaxZeitraumTage {
		return musterFenster{}, eingabe("Der Zeitraum umfasst %d Tage, höchstens %d sind möglich (editor.max_zeitraum_tage). Einen kürzeren Zeitraum wählen.", tage, d.e.MaxZeitraumTage)
	}
	return musterFenster{von: von.Format(time.DateOnly), bis: bis.Format(time.DateOnly)}, nil
}

// CodeAnteil ist ein IRIS-Code mit der Zahl der Züge, die ihn gemeldet bekamen.
type CodeAnteil struct {
	Nr    int    `json:"nr"`
	Text  string `json:"text"`
	Zuege uint64 `json:"zuege"`
}

// UrsacheAnteil ist eine Gruppe mit Anteil an allen Nennungen.
type UrsacheAnteil struct {
	Schluessel string       `json:"schluessel"`
	Name       string       `json:"name"`
	Satz       string       `json:"satz"`
	Erklaerung string       `json:"erklaerung"`
	Zuege      uint64       `json:"zuege"`
	Anteil     float64      `json:"anteil"`
	Codes      []CodeAnteil `json:"codes"`
}

// UrsachenAntwort zählt je Gruppe die Züge mit dieser Begründung (ein Zug kann mehrere haben).
type UrsachenAntwort struct {
	Von     string          `json:"von"`
	Bis     string          `json:"bis"`
	Stunden int             `json:"stunden,omitempty"` // mit Stunden gefragt: die letzten Stunden statt ganzer Tage
	Bahnhof string          `json:"bahnhof,omitempty"` // leer: bundesweit
	Nennung uint64          `json:"nennungen"`
	Gruppen []UrsacheAnteil `json:"gruppen"`
	Hinweis string          `json:"hinweis"`
}

var abfrageUrsachen = datenbank.Benenne("ursachen")

// Ursachen zählt die Begründungen aus IRIS (DB-Züge) im Zeitraum.
func (d *Dienst) Ursachen(ctx context.Context, f Musterfrage) (*UrsachenAntwort, error) {
	fenster, err := d.musterFensterVon(f)
	if err != nil {
		return nil, err
	}
	von, bis := fenster.von, fenster.bis
	b := strings.TrimSpace(f.Bahnhof)
	schluessel := "ursachen|" + fenster.schluessel() + "|" + b
	if a, ok := d.ausSpeicher(schluessel).(*UrsachenAntwort); ok {
		return a, nil
	}
	if err := d.belegeWartend(ctx); err != nil {
		return nil, err
	}
	defer d.frei()
	par := []any{clickhouse.Named("zone", d.e.Zeitzone), clickhouse.Named("von", von), clickhouse.Named("bis", bis)}
	eingrenzung := ""
	if fenster.stunden > 0 { // die letzten Stunden: nach der Zeit der Meldung
		eingrenzung = " AND abgerufen >= @ab AND abgerufen < @ende"
		par = append(par, clickhouse.Named("ab", fenster.ab), clickhouse.Named("ende", fenster.ende))
	}
	if b != "" { // nur Meldungen der IRIS-Stationen dieses Bahnhofs (wie bei den Gleiswechseln)
		lat, lon, err := d.bahnhofLage(ctx, b, von, bis)
		if err != nil {
			return nil, err
		}
		evas, err := d.evasFuer(ctx, b, lat, lon)
		if err != nil {
			return nil, err
		}
		if len(evas) == 0 {
			a := &UrsachenAntwort{Von: von, Bis: bis, Stunden: fenster.stunden, Bahnhof: b, Gruppen: []UrsacheAnteil{},
				Hinweis: fmt.Sprintf("Für %s liegen keine Begründungen der DB (IRIS) vor; sie gibt es nur für Bahnhöfe der DB.", b)}
			d.inSpeicher(schluessel, a, bis)
			return a, nil
		}
		eingrenzung += " AND eva IN (@evas)"
		par = append(par, clickhouse.Named("evas", evas))
	}
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageUrsachen, "SELECT toUInt16(code) AS c, uniqExact(iris_id) AS n FROM iris_meldung WHERE typ = 'd' AND code IS NOT NULL"+
		" AND toDate(abgerufen, @zone) BETWEEN toDate(@von) AND toDate(@bis)"+eingrenzung+" GROUP BY c", par...)
	if err != nil {
		return nil, uebersetze(err)
	}
	defer rows.Close()
	je := map[int]uint64{}
	for rows.Next() {
		var c uint16
		var n uint64
		if err := rows.Scan(&c, &n); err != nil {
			return nil, uebersetze(err)
		}
		je[int(c)] = n
	}
	if err := rows.Err(); err != nil {
		return nil, uebersetze(err)
	}
	a := &UrsachenAntwort{Von: von, Bis: bis, Stunden: fenster.stunden, Bahnhof: b, Hinweis: "Begründungen der DB für ihre Züge (IRIS); andere Verkehrsunternehmen melden keine Ursachen. Ein Zug kann mehrere Begründungen haben."}
	if b != "" {
		a.Hinweis = fmt.Sprintf("Begründungen der DB für ihre Züge in %s (IRIS); andere Verkehrsunternehmen melden keine Ursachen. Ein Zug kann mehrere Begründungen haben.", b)
	}
	gruppen := make([]UrsacheAnteil, len(d.u.Gruppen))
	for i, g := range d.u.Gruppen {
		gruppen[i] = UrsacheAnteil{Schluessel: g.Schluessel, Name: g.Name, Satz: g.Satz, Erklaerung: g.Erklaerung}
	}
	sonst := UrsacheAnteil{Schluessel: "sonstige", Name: "Sonstige Gründe", Satz: "kamen meist sonstige Gründe zusammen", Erklaerung: "Begründungen, die keiner Gruppe zugeordnet sind."}
	for c, n := range je {
		ca := CodeAnteil{Nr: c, Text: d.u.text[c], Zuege: n}
		if ca.Text == "" {
			ca.Text = fmt.Sprintf("Code %d", c)
		}
		ziel := &sonst
		if i, ok := d.u.gruppe[c]; ok {
			ziel = &gruppen[i]
		}
		ziel.Zuege += n
		ziel.Codes = append(ziel.Codes, ca)
		a.Nennung += n
	}
	if sonst.Zuege > 0 {
		gruppen = append(gruppen, sonst)
	}
	for i := range gruppen {
		g := &gruppen[i]
		if a.Nennung > 0 {
			g.Anteil = float64(g.Zuege) / float64(a.Nennung) * 100
		}
		sort.Slice(g.Codes, func(x, y int) bool { return g.Codes[x].Zuege > g.Codes[y].Zuege })
	}
	sort.SliceStable(gruppen, func(x, y int) bool { return gruppen[x].Zuege > gruppen[y].Zuege })
	for _, g := range gruppen {
		if g.Zuege > 0 {
			a.Gruppen = append(a.Gruppen, g)
		}
	}
	d.inSpeicher(schluessel, a, bis)
	return a, nil
}

// Abschnitt ist ein Stück zwischen zwei Halten, auf dem Verspätung neu entsteht.
type Abschnitt struct {
	Von     string     `json:"von"`
	Nach    string     `json:"nach"`
	Minuten float64    `json:"minuten"` // Summe der neu entstandenen Minuten
	Faelle  uint64     `json:"faelle"`  // Fahrten, die hier mindestens editor.muster_schwelle verloren
	Lage    [4]float32 `json:"lage"`    // lon, lat von; lon, lat nach
}

var abfrageEntstehung = datenbank.Benenne("entstehung")

// Entstehung liefert die Abschnitte, auf denen Züge (editor.muster_verkehrsmittel) am meisten Verspätung
// dazubekommen: Verspätung am Halt minus Verspätung am vorigen Halt derselben Fahrt.
func (d *Dienst) Entstehung(ctx context.Context, f Musterfrage) ([]Abschnitt, error) {
	fenster, err := d.musterFensterVon(f)
	if err != nil {
		return nil, err
	}
	von, bis := fenster.von, fenster.bis
	schluessel := "entstehung|" + fenster.schluessel() + "|" + f.Linie + "|" + filterSchluessel(f.Filter)
	if a, ok := d.ausSpeicher(schluessel).([]Abschnitt); ok {
		return a, nil
	}
	if err := d.belegeWartend(ctx); err != nil {
		return nil, err
	}
	defer d.frei()
	sql := `SELECT vorher, station_name, round(sum(z) / 60) AS minuten, count() AS faelle, any(vlon), any(vlat), any(lon), any(lat)
FROM (
  SELECT station_name, lat, lon, soll_an, verspaetung_s - lagInFrame(verspaetung_s, 1) OVER w AS z,
    lagInFrame(station_name, 1) OVER w AS vorher, lagInFrame(lat, 1) OVER w AS vlat, lagInFrame(lon, 1) OVER w AS vlon,
    row_number() OVER w2 AS nr
  FROM ankunft_aktuell
  WHERE tag BETWEEN toDate(@von) AND toDate(@bis) AND echtzeit = 1 AND status = 'gefahren' AND %s
  WINDOW w AS (PARTITION BY tag, fahrt ORDER BY pos ROWS BETWEEN 1 PRECEDING AND CURRENT ROW), w2 AS (PARTITION BY tag, fahrt ORDER BY pos)
)
WHERE nr > 1 AND z >= @schwelle AND vorher != station_name
GROUP BY vorher, station_name ORDER BY minuten DESC LIMIT @anzahl`
	// ohne Linie die Verkehrsmittel aus editor.muster_verkehrsmittel, mit Linie genau diese Linie (jedes Verkehrsmittel)
	auswahl, par := "verkehrsmittel IN (@vm)", []any{clickhouse.Named("vm", d.e.MusterVerkehrsmittel)}
	if l := strings.TrimSpace(f.Linie); l != "" {
		dim := d.v.dimension["linie"]
		if dim == nil {
			return nil, eingabe("Die Dimension Linie fehlt im Verzeichnis. Das Verzeichnis des Editors prüfen.")
		}
		auswahl, par = "("+dim.Ausdruck+") = @linie", []any{clickhouse.Named("linie", l)}
	}
	abfrage := fmt.Sprintf(sql, auswahl)
	par = append(par, clickhouse.Named("von", von), clickhouse.Named("bis", bis))
	if len(f.Filter) > 0 {
		// Auswahl: Fahrten, die sie berühren (Linie, Zug, Halt am Ort); gezählt werden Abschnitte, deren Ankunft in ihr liegt
		wo, fpar, _, _, err := d.v.bedingungen(Frage{Von: von, Bis: bis, Filter: f.Filter}, d.e, d.jetzt())
		if err != nil {
			return nil, err
		}
		abfrage, par = fmt.Sprintf(sqlAuswahl, strings.Join(wo, " AND "), strings.Join(wo, " AND ")), fpar
	}
	if fenster.stunden > 0 {
		// die letzten Stunden: Abschnitte, deren Ankunft laut Plan im Fenster liegt; der Halt davor darf früher sein
		abfrage = strings.Replace(abfrage, "WHERE nr > 1 AND", "WHERE nr > 1 AND soll_an >= @ab AND soll_an < @ende AND", 1)
		par = append(par, clickhouse.Named("ab", fenster.ab), clickhouse.Named("ende", fenster.ende))
	}
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageEntstehung, abfrage, append(par,
		clickhouse.Named("schwelle", int(d.e.MusterSchwelle.D().Seconds())), clickhouse.Named("anzahl", d.e.MusterAnzahl))...)
	if err != nil {
		return nil, uebersetze(err)
	}
	defer rows.Close()
	aus := []Abschnitt{}
	for rows.Next() {
		var a Abschnitt
		if err := rows.Scan(&a.Von, &a.Nach, &a.Minuten, &a.Faelle, &a.Lage[0], &a.Lage[1], &a.Lage[2], &a.Lage[3]); err != nil {
			return nil, uebersetze(err)
		}
		aus = append(aus, a)
	}
	if err := rows.Err(); err != nil {
		return nil, uebersetze(err)
	}
	d.inSpeicher(schluessel, aus, bis)
	return aus, nil
}

// sqlAuswahl rechnet die Entstehung auf den Fahrten der Auswahl: erst je Fahrt die Zunahme zum vorigen Halt, dann
// nur Ankünfte in der Auswahl (zweimal die Bedingungen der Auswahl: Fahrten und Ankünfte).
const sqlAuswahl = `SELECT vorher, station_name, round(sum(z) / 60) AS minuten, count() AS faelle, any(vlon), any(vlat), any(lon), any(lat)
FROM (
  SELECT *, verspaetung_s - lagInFrame(verspaetung_s, 1) OVER w AS z,
    lagInFrame(station_name, 1) OVER w AS vorher, lagInFrame(lat, 1) OVER w AS vlat, lagInFrame(lon, 1) OVER w AS vlon,
    row_number() OVER w2 AS nr
  FROM ankunft_aktuell
  WHERE tag BETWEEN @von AND @bis AND echtzeit = 1 AND status = 'gefahren' AND (tag, fahrt) IN (SELECT tag, fahrt FROM ankunft_aktuell WHERE %s)
  WINDOW w AS (PARTITION BY tag, fahrt ORDER BY pos ROWS BETWEEN 1 PRECEDING AND CURRENT ROW), w2 AS (PARTITION BY tag, fahrt ORDER BY pos)
)
WHERE nr > 1 AND z >= @schwelle AND vorher != station_name AND %s
GROUP BY vorher, station_name ORDER BY minuten DESC LIMIT @anzahl`

// Puffer beschreibt, wie viel Verspätung Züge an einem Bahnhof mitbringen.
type Puffer struct {
	Bahnhof   string  `json:"bahnhof"`
	Faelle    uint64  `json:"faelle"`    // Ankünfte mit Echtzeit
	Mitte     float64 `json:"mitte"`     // Minuten, die die Hälfte der Züge höchstens zu spät war
	Puffer    float64 `json:"puffer"`    // Minuten, die editor.puffer_prozent der Züge höchstens zu spät waren
	Selten    float64 `json:"selten"`    // Minuten, die 95 % der Züge höchstens zu spät waren
	Prozent   int     `json:"prozent"`   // editor.puffer_prozent
	Ausfaelle uint64  `json:"ausfaelle"` // ausgefallene oder ausgelassene Halte
}

var abfragePufferAm = datenbank.Benenne("puffer_am")

// PufferAm berechnet für einen Bahnhof, wie viel Umstiegspuffer in editor.puffer_prozent der Fälle reicht.
func (d *Dienst) PufferAm(ctx context.Context, f Musterfrage) (*Puffer, error) {
	von, bis, err := d.musterZeitraum(f)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(f.Bahnhof) == "" {
		return nil, eingabe("Bahnhof fehlt. Einen Bahnhof aus der Suche wählen, etwa „Köln Hbf“.")
	}
	if err := d.belegeWartend(ctx); err != nil {
		return nil, err
	}
	defer d.frei()
	anteil := float64(d.e.PufferProzent) / 100
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfragePufferAm, "SELECT countIf(status = 'gefahren'), quantilesExactIf(0.5, @anteil, 0.95)(toFloat64(greatest(verspaetung_s, 0)), status = 'gefahren'),"+
		" countIf(status IN ('ausgefallen', 'ausgelassen')) FROM ankunft_aktuell WHERE tag BETWEEN toDate(@von) AND toDate(@bis) AND station_name IN (@bahnhof)"+
		" AND echtzeit = 1 AND verkehrsmittel IN (@vm)",
		clickhouse.Named("anteil", anteil), clickhouse.Named("von", von), clickhouse.Named("bis", bis), clickhouse.Named("bahnhof", d.v.stationsnamen(f.Bahnhof)),
		clickhouse.Named("vm", d.e.MusterVerkehrsmittel))
	if err != nil {
		return nil, uebersetze(err)
	}
	defer rows.Close()
	p := &Puffer{Bahnhof: f.Bahnhof, Prozent: d.e.PufferProzent}
	if rows.Next() {
		var q []float64
		if err := rows.Scan(&p.Faelle, &q, &p.Ausfaelle); err != nil {
			return nil, uebersetze(err)
		}
		if len(q) == 3 {
			p.Mitte, p.Puffer, p.Selten = q[0]/60, q[1]/60, q[2]/60
		}
	}
	if err := rows.Err(); err != nil {
		return nil, uebersetze(err)
	}
	if p.Faelle == 0 {
		return nil, eingabe("Am Bahnhof %q gibt es im Zeitraum keine Zugankünfte mit Echtzeit. Einen anderen Bahnhof oder Zeitraum wählen.", f.Bahnhof)
	}
	return p, nil
}
