package datenbank

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// VerteilungBis ist die letzte Minute, die verteilung einzeln zählt.
const VerteilungBis = 60

// verteilungStelle ist die Stelle eines Halts in verteilung, ab 0.
const verteilungStelle = "least(61, greatest(0, toInt32(ceil(verspaetung_s / 60))))"

// zaehlwerte sind die Spalten der verdichteten Tabellen nach den Schlüsseln (Reihenfolge wie im Schema).
// verteilung: je gefahrenem Halt mit Echtzeit eine 1 an der Stelle der angefangenen Verspätungsminute
// (0 bis VerteilungBis, danach eine Stelle für mehr); sumForEach legt Felder verschiedener Länge stellenweise zusammen.
const zaehlwerte = `count(), countIf(echtzeit = 1), countIf(echtzeit = 1 AND status = 'gefahren'),
  sumIf(toInt64(verspaetung_s), echtzeit = 1 AND status = 'gefahren'),
  countIf(echtzeit = 1 AND status IN ('ausgefallen', 'ausgelassen')),
  sumForEach(if(echtzeit = 1 AND status = 'gefahren',
    arrayPushBack(arrayWithConstant(` + verteilungStelle + `, toUInt64(0)), toUInt64(1)),
    CAST([] AS Array(UInt64))))`

// fahrtenwerte stehen in ankunft_tag zwischen dem Schlüssel und den Zählwerten: Fahrten und ausgefallene Fahrten
// je Tag, jeweils einzeln gezählt. Teile eines Tages lassen sich addieren, weil der Faktenschreiber jede Fahrt in
// genau einer Runde schreibt (alle Halte auf einmal, sobald die Fahrt vorbei ist).
const fahrtenwerte = `uniqExact(fahrt), uniqExactIf(fahrt, status IN ('ausgefallen', 'ausgelassen'))`

// summenSpalten addieren sich über die Teile eines Tages; verteilung addiert sich stellenweise (sumForEach).
// Alle übrigen Spalten außerhalb der Gruppierung hängen am Schlüssel und stehen als any() da.
// zusammenfassenMindestens: unter so vielen Zeilen je Tag fasst eine Runde nie zusammen (ankunft_tag hat nach dem
// Zusammenfassen eine Zeile, sonst entstünde jede Runde eine Bautabelle); der abgeschlossene Tag wird trotzdem
// zusammengefasst.
var zusammenfassenMindestens uint64 = 10_000 // Variable für Tests

var summenSpalten = map[string]bool{"fahrten": true, "fahrten_ausgefallen": true, "halte": true, "mit": true,
	"gefahren": true, "verspaetung_summe": true, "ausfaelle": true}

var (
	abfrageVerdichten          = Benenne("verdichten")
	abfrageVerdichtenRunde     = Benenne("verdichten_runde")
	abfrageVerdichtenZusammen  = Benenne("verdichten_zusammenfassen")
	abfrageVerdichtungStand    = Benenne("verdichtung_stand")
	abfrageVerdichtungTage     = Benenne("verdichtung_abweichend")
	abfrageVerdichtungDoppelte = Benenne("verdichtung_doppelte")
	abfrageVerdichtungBau      = Benenne("verdichtung_bautabellen")
)

// mitDrittel ergänzt die Zeilen aus ankunft um das Drittel der Fahrt, in dem der Halt liegt (0, 1, 2). Dafür müssen alle
// Halte einer Fahrt dabei sein, siehe fahrtenwerte. Der Hash statt der Kennung halbiert den Speicher der Sortierung.
const mitDrittel = `(SELECT tag, echtzeit, status, verspaetung_s, multiIf(pos * 3 < n, 0, pos * 3 < 2 * n, 1, 2) AS drittel
  FROM (SELECT tag, echtzeit, status, verspaetung_s, pos, max(pos) OVER (PARTITION BY cityHash64(fahrt)) + 1 AS n FROM %s))`

// MitDrittel ergänzt Zeilen aus ankunft um die Spalte drittel; von ist der Teil nach FROM.
func MitDrittel(von string) string { return fmt.Sprintf(mitDrittel, von) }

// Verdichtung baut eine verdichtete Tabelle. Schluessel ist der SELECT-Teil vor den Zählwerten; Vorwerte sind Zählwerte
// zwischen Schlüssel und den gemeinsamen Zählwerten (nur ankunft_tag); Quelle ergänzt die Zeilen aus ankunft (leer: wie sie sind).
// Nachfuellen: Fehlende und abweichende Tage baut FuelleNach nach den ersten Fakten, nicht der Abgleich beim Start.
type Verdichtung struct {
	Tabelle, Schluessel, Vorwerte, Gruppen, Quelle string
	Nachfuellen                                    bool
}

// Verdichtungen sind alle verdichteten Tabellen.
var Verdichtungen = []Verdichtung{
	{Tabelle: "ankunft_tag", Schluessel: "tag", Vorwerte: fahrtenwerte, Gruppen: "tag"},
	{Tabelle: "ankunft_drittel", Schluessel: "tag, drittel", Gruppen: "tag, drittel", Quelle: mitDrittel, Nachfuellen: true},
	{Tabelle: "ankunft_linie", Schluessel: "tag, stunde, wochentag, linie, betreiber, route_type, verkehrsmittel, bundesland, landkreis, tagesart, feiertag, ferien, wetter, wetter_ereignis, echtzeit_quelle, echtzeit",
		Gruppen: "tag, stunde, wochentag, linie, betreiber, route_type, verkehrsmittel, bundesland, landkreis, tagesart, feiertag, ferien, wetter, wetter_ereignis, echtzeit_quelle, echtzeit"},
	{Tabelle: "ankunft_bahnhof", Schluessel: "tag, wochentag, station, any(station_name), any(bundesland), any(landkreis), any(gemeinde), any(tagesart), any(feiertag), any(ferien), wetter, wetter_ereignis, linie, betreiber, route_type, verkehrsmittel, echtzeit_quelle, echtzeit, any(lat), any(lon)",
		Gruppen: "tag, wochentag, station, wetter, wetter_ereignis, linie, betreiber, route_type, verkehrsmittel, echtzeit_quelle, echtzeit"},
}

// auswahl ist die Abfrage, die eine Tabelle aus Zeilen von ankunft baut; von ist der Teil nach FROM, etwa "ankunft WHERE tag = …".
func (v Verdichtung) auswahl(von string) string {
	werte := zaehlwerte
	if v.Vorwerte != "" {
		werte = v.Vorwerte + ", " + zaehlwerte
	}
	if v.Quelle != "" {
		von = fmt.Sprintf(v.Quelle, von)
	}
	return "SELECT " + v.Schluessel + ", " + werte + " FROM " + von + " GROUP BY " + v.Gruppen
}

// VerdichtungsGruppen liefert die Gruppierung einer verdichteten Tabelle: eine Zeile je Wert dieser Spalten und Tag,
// sobald der Tag zusammengefasst ist. Wer Zeilen zählt oder mittelt statt zu summieren, gruppiert vorher danach.
func VerdichtungsGruppen(tabelle string) string {
	for _, v := range Verdichtungen {
		if v.Tabelle == tabelle {
			return v.Gruppen
		}
	}
	panic("VerdichtungsGruppen: " + tabelle + " ist keine verdichtete Tabelle")
}

// zusammenfassung liefert den SELECT-Teil, der die Zeilen einer verdichteten Tabelle zu einer Zeile je Schlüssel
// zusammenlegt (Reihenfolge wie Spalten).
func zusammenfassung(tabelle, gruppen string) string {
	g := strings.Split(gruppen, ", ")
	var teile []string
	for _, s := range Spalten[tabelle] {
		switch {
		case slices.Contains(g, s):
			teile = append(teile, s)
		case s == "verteilung":
			teile = append(teile, "sumForEach(verteilung)")
		case summenSpalten[s]:
			teile = append(teile, "sum("+s+")")
		default:
			teile = append(teile, "any("+s+")")
		}
	}
	return strings.Join(teile, ", ")
}

func tagText(tag time.Time) string { return tag.Format(time.DateOnly) }

// Verdichtungsbericht sagt, was eine Runde an den verdichteten Tabellen eines Tages getan hat.
type Verdichtungsbericht struct {
	Zusammengefasst []string // Tabellen, deren Tag zu einer Zeile je Schlüssel zusammengelegt wurde
	NeuGebaut       []string // Tabellen, deren Tag nicht zu ankunft passte und neu aus ankunft FINAL entstand
	Doppelte        bool     // ankunft hatte doppelte Zeilen (abgebrochene Runde) und wurde bereinigt
}

// VerdichteAnkunft baut alle verdichteten Tabellen eines Tages aus ankunft FINAL neu: erst in eine Bautabelle, dann
// Tausch der Partition. Leser sehen immer einen vollständigen Tag. Die Runden des Faktenschreibers nutzen
// VerdichteRunde; der Neuaufbau ist der Weg, wenn ein Tag nicht mehr zu ankunft passt.
func (c *ClickHouse) VerdichteAnkunft(ctx context.Context, tag time.Time) error {
	for _, v := range Verdichtungen {
		if err := c.verdichteTabelle(ctx, tag, v); err != nil {
			return err
		}
	}
	return c.GleicheAktuelleAb(ctx)
}

// verdichteTabelle baut eine verdichtete Tabelle für einen Tag neu (Bautabelle, Tausch der Partition).
func (c *ClickHouse) verdichteTabelle(ctx context.Context, tag time.Time, v Verdichtung) error {
	return c.tauschePartition(ctx, abfrageVerdichten, tag, v.Tabelle, v.auswahl("ankunft FINAL WHERE tag = '"+tagText(tag)+"'"))
}

// tauschePartition füllt eine frische Bautabelle mit dem Ergebnis von auswahl und tauscht damit die Partition des
// Tages. Die Bautabelle entsteht jedes Mal neu, so folgt sie neuen Spalten der Zieltabelle; die Spalten stehen
// ausdrücklich im INSERT. Ein leeres Ergebnis leert den Tag. Je Tag eine eigene Bautabelle (<tabelle>_bau_JJJJMMTT):
// zwei Schreiber verschiedener Tage, etwa Tests nebeneinander, kommen sich nicht in die Quere.
func (c *ClickHouse) tauschePartition(ctx context.Context, a *Abfrage, tag time.Time, tabelle, auswahl string) error {
	bau := tabelle + "_bau_" + tagID(tag)
	schritte := []string{
		"DROP TABLE IF EXISTS " + bau + " SYNC",
		"CREATE TABLE " + bau + " AS " + tabelle,
		"INSERT INTO " + bau + " (" + strings.Join(Spalten[tabelle], ", ") + ") " + auswahl,
		setzeEin(tabelle, bau, tag),
		"DROP TABLE " + bau + " SYNC",
	}
	for _, s := range schritte {
		if err := c.conn.Exec(ctx, a, s); err != nil {
			return fmt.Errorf("Verdichten von ankunft für den %s (%s) fehlgeschlagen: %w", tag.Format("02.01.2006"), strings.Join(strings.Fields(s)[:3], " "), err)
		}
	}
	return nil
}

// VerdichteRunde rechnet die Zeilen einer Runde des Faktenschreibers (alle Zeilen des Tages mit geschrieben = runde)
// in die verdichteten Tabellen ein: je Tabelle ein INSERT … SELECT über nur diese Zeilen. Danach prüft sie den Tag
// wie PruefeVerdichtung. Ohne runde (Nullzeit) prüft sie nur.
func (c *ClickHouse) VerdichteRunde(ctx context.Context, tag, runde time.Time, abgeschlossen, genau bool, faktor float64) (Verdichtungsbericht, error) {
	c.bauMu.Lock()
	defer c.bauMu.Unlock()
	if !runde.IsZero() {
		von := "ankunft WHERE tag = '" + tagText(tag) + "' AND geschrieben = '" + runde.UTC().Format(time.DateTime) + "'"
		for _, v := range Verdichtungen {
			sql := "INSERT INTO " + v.Tabelle + " (" + strings.Join(Spalten[v.Tabelle], ", ") + ") " + v.auswahl(von)
			if err := c.conn.Exec(ctx, abfrageVerdichtenRunde, sql); err != nil {
				return Verdichtungsbericht{}, fmt.Errorf("Neue Zeilen des %s lassen sich nicht in %s einrechnen: %w", tag.Format("02.01.2006"), v.Tabelle, err)
			}
		}
	}
	return c.pruefeVerdichtung(ctx, tag, abgeschlossen, genau, faktor)
}

// verdichtungsstand: Zeilen des Tages in ankunft, je verdichteter Tabelle die Summe von halte (muss gleich sein)
// und die Zahl ihrer Zeilen.
type verdichtungsstand struct {
	ankunft       uint64
	halte, zeilen map[string]uint64
}

func (c *ClickHouse) verdichtungsstand(ctx context.Context, tag time.Time) (verdichtungsstand, error) {
	d := "tag = '" + tagText(tag) + "'"
	teile := []string{"(SELECT count() FROM ankunft WHERE " + d + ")"}
	for _, v := range Verdichtungen {
		teile = append(teile, "(SELECT sum(halte) FROM "+v.Tabelle+" WHERE "+d+")", "(SELECT count() FROM "+v.Tabelle+" WHERE "+d+")")
	}
	werte := make([]uint64, len(teile))
	ziele := make([]any, len(teile))
	for i := range werte {
		ziele[i] = &werte[i]
	}
	if err := c.conn.QueryRow(ctx, abfrageVerdichtungStand, "SELECT "+strings.Join(teile, ", ")).Scan(ziele...); err != nil {
		return verdichtungsstand{}, fmt.Errorf("Stand der verdichteten Tabellen für den %s lässt sich nicht lesen: %w", tag.Format("02.01.2006"), err)
	}
	s := verdichtungsstand{ankunft: werte[0], halte: map[string]uint64{}, zeilen: map[string]uint64{}}
	for i, v := range Verdichtungen {
		s.halte[v.Tabelle], s.zeilen[v.Tabelle] = werte[1+2*i], werte[2+2*i]
	}
	return s, nil
}

// PruefeVerdichtung hält die verdichteten Tabellen eines Tages richtig und klein:
//   - Weicht die Summe von halte einer Tabelle von den Zeilen in ankunft ab (abgebrochene Runde, Neustart, neue
//     Tabelle), entsteht die Tabelle für den Tag neu aus ankunft FINAL. Hat ankunft doppelte Zeilen, legt
//     OPTIMIZE … FINAL sie vorher zusammen.
//   - genau vergleicht mit count() FINAL statt count(): Nach einer abgebrochenen Runde schreibt die nächste dieselben
//     Fahrten noch einmal; bis ClickHouse sie zusammenlegt, stimmen count() und die Summen überein, obwohl beide
//     die Fahrten doppelt zählen. Der Faktenschreiber verlangt das für die erste Runde mit Zeilen nach einem Start
//     oder Fehler (rund 0,5 s für einen Tag mit 16 Mio. Zeilen).
//   - Sonst fasst sie eine Tabelle zu einer Zeile je Schlüssel zusammen, wenn sie seit dem letzten Zusammenfassen
//     auf faktor-mal so viele Zeilen gewachsen ist (mindestens faktor mal zusammenfassenMindestens), wenn der Tag
//     abgeschlossen ist und noch Teile hat, oder wenn der Stand nach dem letzten Zusammenfassen unbekannt ist (erste
//     Runde nach dem Start).
//
// Leser summieren die Zählwerte; zwischen zwei Zusammenfassungen stehen je Schlüssel mehrere Zeilen mit Teilsummen.
func (c *ClickHouse) PruefeVerdichtung(ctx context.Context, tag time.Time, abgeschlossen, genau bool, faktor float64) (Verdichtungsbericht, error) {
	c.bauMu.Lock()
	defer c.bauMu.Unlock()
	return c.pruefeVerdichtung(ctx, tag, abgeschlossen, genau, faktor)
}

func (c *ClickHouse) pruefeVerdichtung(ctx context.Context, tag time.Time, abgeschlossen, genau bool, faktor float64) (Verdichtungsbericht, error) {
	var b Verdichtungsbericht
	s, err := c.verdichtungsstand(ctx, tag)
	if err != nil {
		return b, err
	}
	if genau {
		if b.Doppelte, err = c.bereinigeAnkunft(ctx, tag, s.ankunft); err != nil {
			return b, err
		}
		if b.Doppelte {
			if s, err = c.verdichtungsstand(ctx, tag); err != nil {
				return b, err
			}
		}
	}
	var falsch []string
	for _, v := range Verdichtungen {
		if s.halte[v.Tabelle] != s.ankunft {
			falsch = append(falsch, v.Tabelle)
		}
	}
	if len(falsch) > 0 && !genau {
		if b.Doppelte, err = c.bereinigeAnkunft(ctx, tag, s.ankunft); err != nil {
			return b, err
		}
	}
	if len(falsch) > 0 {
		for _, v := range Verdichtungen {
			if slices.Contains(falsch, v.Tabelle) {
				if err := c.verdichteTabelle(ctx, tag, v); err != nil {
					return b, err
				}
			}
		}
		b.NeuGebaut = falsch
	}
	for _, v := range Verdichtungen {
		if slices.Contains(falsch, v.Tabelle) {
			continue
		}
		basis, bekannt := c.basis(v.Tabelle, tag)
		n := s.zeilen[v.Tabelle]
		if n == 0 || (bekannt && n <= basis) || (bekannt && !abgeschlossen && float64(n) < faktor*float64(max(basis, zusammenfassenMindestens))) {
			continue
		}
		if err := c.tauschePartition(ctx, abfrageVerdichtenZusammen, tag, v.Tabelle, "SELECT "+zusammenfassung(v.Tabelle, v.Gruppen)+
			" FROM "+v.Tabelle+" WHERE tag = '"+tagText(tag)+"' GROUP BY "+v.Gruppen); err != nil {
			return b, err
		}
		b.Zusammengefasst = append(b.Zusammengefasst, v.Tabelle)
	}
	if len(b.NeuGebaut)+len(b.Zusammengefasst) > 0 {
		if s, err = c.verdichtungsstand(ctx, tag); err != nil {
			return b, err
		}
		for _, t := range slices.Concat(b.NeuGebaut, b.Zusammengefasst) {
			c.merkeBasis(t, tag, s.zeilen[t])
		}
	}
	if b.Doppelte || len(b.NeuGebaut)+len(b.Zusammengefasst) > 0 {
		// Leser sehen die aktuellen Tabellen. Einen offenen Tag setzt die Runde selbst neu ein; einen abgeschlossenen fasst sonst
		// niemand mehr an, etwa beim Abgleich nach dem Start.
		return b, c.gleicheAktuelleAb(ctx)
	}
	return b, nil
}

// BereinigeTag legt doppelte Zeilen eines Tages in ankunft zusammen, wenn es welche gibt. VerdichteRunde macht das mit genau selbst; wer
// nicht verdichtet, ruft es nach der ersten Runde mit Zeilen nach einem Start oder Fehler auf.
func (c *ClickHouse) BereinigeTag(ctx context.Context, tag time.Time) error {
	c.bauMu.Lock()
	defer c.bauMu.Unlock()
	var n uint64
	if err := c.conn.QueryRow(ctx, abfrageVerdichtungDoppelte, "SELECT count() FROM ankunft WHERE tag = '"+tagText(tag)+"'").Scan(&n); err != nil {
		return fmt.Errorf("Zeilen des %s in ankunft lassen sich nicht zählen: %w", tagText(tag), err)
	}
	_, err := c.bereinigeAnkunft(ctx, tag, n)
	return err
}

// bereinigeAnkunft prüft ankunft eines Tages auf doppelte Zeilen (eine Runde schrieb Fahrten und brach vor dem
// Stand ab, die nächste schrieb sie noch einmal) und legt sie zusammen. Danach zählt count() wieder dasselbe wie
// count() FINAL, die Prüfung der verdichteten Tabellen braucht kein FINAL.
func (c *ClickHouse) bereinigeAnkunft(ctx context.Context, tag time.Time, zeilen uint64) (bool, error) {
	var final uint64
	d := tagText(tag)
	if err := c.conn.QueryRow(ctx, abfrageVerdichtungDoppelte, "SELECT count() FROM ankunft FINAL WHERE tag = '"+d+"'").Scan(&final); err != nil {
		return false, fmt.Errorf("Zeilen des %s in ankunft lassen sich nicht zählen: %w", d, err)
	}
	if final == zeilen {
		return false, nil
	}
	if err := c.conn.Exec(ctx, abfrageVerdichtungDoppelte, "OPTIMIZE TABLE ankunft PARTITION '"+d+"' FINAL"); err != nil {
		return true, fmt.Errorf("Doppelte Zeilen des %s in ankunft lassen sich nicht zusammenlegen: %w", d, err)
	}
	return true, nil
}

// AbweichendeTage liefert die Tage, an denen eine verdichtete Tabelle nicht zu ankunft passt: die Summe von halte
// weicht von den Zeilen in ankunft ab, auch wenn eine Seite den Tag gar nicht hat. Der Faktenschreiber prüft damit
// beim Start alle Tage (Abbruch, Neustart) und baut nur diese neu, bevor er die laufenden Fakten schreibt. Tabellen mit
// Nachfuellen zählen nicht: Ein Tag, der nur dort fehlt, ließe ihn sonst auch alle übrigen noch einmal zusammenfassen.
func (c *ClickHouse) AbweichendeTage(ctx context.Context) ([]time.Time, error) {
	if err := c.raeumeBautabellenAuf(ctx); err != nil {
		return nil, err
	}
	pruefen := slices.DeleteFunc(slices.Clone(Verdichtungen), func(v Verdichtung) bool { return v.Nachfuellen })
	nullen := make([]string, len(pruefen))
	var bed []string
	for i := range pruefen {
		nullen[i] = fmt.Sprintf("toUInt64(0) AS h%d", i)
		bed = append(bed, fmt.Sprintf("sum(a) != sum(h%d)", i))
	}
	teile := []string{"SELECT tag, count() AS a, " + strings.Join(nullen, ", ") + " FROM ankunft GROUP BY tag"}
	for i, v := range pruefen {
		w := make([]string, len(pruefen))
		for j := range w {
			w[j] = "toUInt64(0)"
		}
		w[i] = "sum(halte)"
		teile = append(teile, "SELECT tag, toUInt64(0), "+strings.Join(w, ", ")+" FROM "+v.Tabelle+" GROUP BY tag")
	}
	sql := "SELECT tag FROM (" + strings.Join(teile, " UNION ALL ") + ") GROUP BY tag HAVING " + strings.Join(bed, " OR ") + " ORDER BY tag"
	rows, err := c.conn.Query(ctx, abfrageVerdichtungTage, sql)
	if err != nil {
		return nil, fmt.Errorf("Abgleich der verdichteten Tabellen mit ankunft lässt sich nicht lesen: %w", err)
	}
	defer rows.Close()
	var tage []time.Time
	for rows.Next() {
		var t time.Time
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		tage = append(tage, t)
	}
	return tage, rows.Err()
}

// Zeilen je verdichteter Tabelle und Tag nach dem letzten Zusammenfassen oder Neuaufbau (nur im Speicher; nach
// einem Neustart fasst die erste Runde eines offenen Tages zusammen und kennt den Stand wieder).
func basisSchluessel(tabelle string, tag time.Time) string { return tabelle + " " + tagText(tag) }

func (c *ClickHouse) basis(tabelle string, tag time.Time) (uint64, bool) {
	c.basisMu.Lock()
	defer c.basisMu.Unlock()
	n, ok := c.verdichtBasis[basisSchluessel(tabelle, tag)]
	return n, ok
}

func (c *ClickHouse) merkeBasis(tabelle string, tag time.Time, n uint64) {
	c.basisMu.Lock()
	defer c.basisMu.Unlock()
	if c.verdichtBasis == nil {
		c.verdichtBasis = map[string]uint64{}
	}
	c.verdichtBasis[basisSchluessel(tabelle, tag)] = n
}

func (c *ClickHouse) vergissBasis(tag time.Time) {
	c.basisMu.Lock()
	defer c.basisMu.Unlock()
	for _, v := range Verdichtungen {
		delete(c.verdichtBasis, basisSchluessel(v.Tabelle, tag))
	}
}

// raeumeBautabellenAuf löscht Bautabellen, die ein Abbruch zwischen Bauen und Tausch liegen ließ (Start des
// Faktenschreibers, bevor er baut).
func (c *ClickHouse) raeumeBautabellenAuf(ctx context.Context) error {
	rows, err := c.conn.Query(ctx, abfrageVerdichtungBau, "SELECT name FROM system.tables WHERE database = currentDatabase() AND match(name, '^ankunft_[a-z_]+_bau(_[0-9]{8})?$')")
	if err != nil {
		return fmt.Errorf("Bautabellen der Verdichtung lassen sich nicht lesen: %w", err)
	}
	var namen []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return err
		}
		namen = append(namen, n)
	}
	rows.Close()
	for _, n := range namen {
		if err := c.conn.Exec(ctx, abfrageVerdichtungBau, "DROP TABLE IF EXISTS "+n+" SYNC"); err != nil {
			return fmt.Errorf("Bautabelle %s lässt sich nicht löschen: %w", n, err)
		}
	}
	return nil
}
