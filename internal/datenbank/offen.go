package datenbank

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
)

// Ein Tag steht in drei Tabellen. ankunft und die verdichteten Tabellen halten die endgültigen Fahrten; der Faktenschreiber hängt in
// jeder Runde die neuen an. <tabelle>_offen hält die vorläufigen Zeilen der Fahrten, die noch unterwegs sind oder gerade erst ankamen.
// <tabelle>_aktuell hält beides zusammen, den ganzen Tag, so wie er jetzt bekannt ist. Auswertungen lesen <tabelle>_aktuell.
//
// Ein Tag wechselt dort immer als Ganzes. Jede Runde baut ihn daneben fertig (die Teile der beiden anderen nur als Verweis auf dieselben
// Dateien) und tauscht dann die Partition. Bricht sie vorher ab, gilt der Tag von davor.
//
// Welcher Fahrplan zählt und bis wohin die endgültigen Fahrten stehen, sagt der Stand in ankunft_lauf; er kommt zuletzt. Bis zu drei
// Fassungen des Dienstes lesen ihn nacheinander, auch ältere nach einem Weg zurück. Deshalb gilt immer:
//
//   - bis = 0 heißt, es gibt keine endgültige Zeile. Ältere Versionen hängen dann ab null an.
//   - Zählen die endgültigen Zeilen eines Tages nicht (er entsteht gerade neu, oder jemand hat es verlangt), trägt der Fahrplan im Stand
//     NeuMarke. Diese Version nimmt den Fahrplan davor; ältere sehen einen anderen Fahrplan als ihren und ersetzen den ganzen Tag.
//   - <tabelle>_offen bleibt gepflegt, obwohl Auswertungen sie nicht lesen: Eine ältere Version setzt den Tag aus ihr und den
//     endgültigen Zeilen zusammen, und diese baut daraus <tabelle>_aktuell. So geht bei keinem Wechsel eine Zeile verloren.
var (
	abfrageAktuellAnlegen = Benenne("aktuelle_anlegen")
	abfrageAktuellGleich  = Benenne("aktuelle_abgleichen")
	abfrageOffenBau       = Benenne("offene_bauen")
	abfrageFesteBau       = Benenne("endgueltige_bauen")
)

// NeuMarke steht im Stand hinter dem Fahrplan eines Tages, dessen endgültige Zeilen nicht zählen; bis ist dann neuBis.
const NeuMarke = " (neu)"

var neuBis = time.Unix(1, 0) // nicht null, siehe oben

// faktenTabellen sind ankunft und die verdichteten Tabellen.
func faktenTabellen() []string {
	t := []string{"ankunft"}
	for _, v := range Verdichtungen {
		t = append(t, v.Tabelle)
	}
	return t
}

// Offen heißt die Tabelle mit den vorläufigen Zeilen zu einer Faktentabelle, Aktuell die mit den ganzen Tagen.
func Offen(tabelle string) string   { return tabelle + "_offen" }
func Aktuell(tabelle string) string { return tabelle + "_aktuell" }

// aufbau beschreibt eine Tabelle neben der Faktentabelle, zu der sie gehört.
type aufbau struct {
	engine      string // der Faktentabelle, mit Einstellungen
	da          bool   // es gibt sie
	eigeneDaten bool   // sie ist eine echte Tabelle, keine Sicht (<tabelle>_aktuell bis 25.12.2026)
	gleich      bool   // gleiche Spalten in derselben Reihenfolge
	schluessel  bool   // gleiche Partitionen und Sortierung
	eigeneSicht bool   // eine Sicht auf diese Datenbank
}

func (a aufbau) passt() bool { return a.eigeneDaten && a.gleich && a.schluessel }

// ohneZusammenfuehren ist die Engine der Faktentabelle, die Teile nie zusammenführt: Jeder Tag kommt fertig herein und wird als
// Ganzes ersetzt. Seine Teile noch einmal zu schreiben wäre umsonst und belegte den Platz doppelt.
func (a aufbau) ohneZusammenfuehren() string {
	return a.engine + map[bool]string{true: ", ", false: " SETTINGS "}[strings.Contains(a.engine, " SETTINGS ")] +
		"max_bytes_to_merge_at_max_space_in_pool = 1, max_bytes_to_merge_at_min_space_in_pool = 1"
}

func spaltenVon(t string) string {
	return "(SELECT toString(groupArray((name, type))) FROM (SELECT name, type FROM system.columns WHERE database = currentDatabase() AND table = '" + t + "' ORDER BY position))"
}

// aufbauVon beschreibt x neben der Faktentabelle t.
func (c *ClickHouse) aufbauVon(ctx context.Context, t, x string) (aufbau, error) {
	schluessel := func(t string) string {
		return "(SELECT toString(groupArray((partition_key, sorting_key))) FROM system.tables WHERE database = currentDatabase() AND name = '" + t + "')"
	}
	engine := func(t string) string {
		return "(SELECT any(engine_full) FROM system.tables WHERE database = currentDatabase() AND name = '" + t + "')"
	}
	var a aufbau
	var bisher string
	var gleich, gleicherSchluessel, sicht uint8
	if err := c.conn.QueryRow(ctx, abfrageAktuellAnlegen, "SELECT assumeNotNull("+engine(t)+"), assumeNotNull("+engine(x)+"), "+spaltenVon(t)+" = "+spaltenVon(x)+", "+schluessel(t)+" = "+schluessel(x)+
		// eine Sicht nennt ihre Datenbank beim Namen; nach einem Umbenennen (deploy/zweit/neuaufbau.sh) läse sie die falsche
		", startsWith(assumeNotNull("+engine(x)+"), concat('Merge(\\'', currentDatabase(), '\\','))").Scan(&a.engine, &bisher, &gleich, &gleicherSchluessel, &sicht); err != nil {
		return a, fmt.Errorf("Aufbau von %s lässt sich nicht lesen: %w", x, err)
	}
	a.da, a.eigeneDaten = bisher != "", bisher != "" && !strings.HasPrefix(bisher, "Merge(")
	a.gleich, a.schluessel, a.eigeneSicht = gleich == 1, gleicherSchluessel == 1, sicht == 1
	return a, nil
}

// legeAktuelleAn sorgt beim Start jedes Dienstes dafür, dass es <tabelle>_offen und <tabelle>_aktuell gibt. Fehlt die zweite, entsteht
// sie als Sicht, damit Auswertungen gleich laufen; eine echte Tabelle daraus macht nur, wer Fakten schreibt (RichteAktuelleEin).
// Mehrere Dienste starten oft zugleich: Jede entsteht darum in einer einzigen Anweisung.
func (c *ClickHouse) legeAktuelleAn(ctx context.Context) error {
	for _, t := range faktenTabellen() {
		o, err := c.aufbauVon(ctx, t, Offen(t))
		if err != nil {
			return err
		}
		a, err := c.aufbauVon(ctx, t, Aktuell(t))
		if err != nil {
			return err
		}
		var schritte []string
		if !o.da {
			schritte = append(schritte, "CREATE TABLE IF NOT EXISTS "+Offen(t)+" AS "+t+" ENGINE = "+o.ohneZusammenfuehren())
		}
		if !a.eigeneDaten && !(a.eigeneSicht && a.gleich) {
			schritte = append(schritte, "CREATE OR REPLACE TABLE "+Aktuell(t)+" AS "+t+" ENGINE = Merge(currentDatabase(), '^"+t+"(_offen)?$')")
		}
		if err := c.richte(ctx, schritte...); err != nil {
			return err
		}
	}
	return nil
}

// richte führt Anweisungen zum Aufbau der Tabellen der Reihe nach aus.
func (c *ClickHouse) richte(ctx context.Context, schritte ...string) error {
	for _, s := range schritte {
		if err := c.breche(s); err != nil {
			return err
		}
		if err := c.conn.Exec(ctx, abfrageAktuellAnlegen, s); err != nil {
			return fmt.Errorf("Tabellen der aktuellen Tage lassen sich nicht einrichten (%s): %w", strings.Join(strings.Fields(s)[:min(5, len(strings.Fields(s)))], " "), err)
		}
	}
	return nil
}

func (c *ClickHouse) breche(anweisung string) error {
	if c.abbruch == nil {
		return nil
	}
	return c.abbruch(anweisung)
}

// RichteAktuelleEin macht aus jeder <tabelle>_aktuell, die noch eine Sicht ist oder nicht mehr zum Aufbau ihrer Faktentabelle passt,
// eine echte Tabelle mit denselben Zeilen, räumt Bautabellen abgebrochener Runden weg und bringt in Ordnung, was eine andere Version oder
// ein Abbruch hinterließ. Nur der Dienst, der Fakten schreibt, ruft es auf, vor der ersten Runde.
func (c *ClickHouse) RichteAktuelleEin(ctx context.Context) error {
	if err := c.raeumeBautabellenAuf(ctx); err != nil {
		return err
	}
	c.bauMu.Lock()
	defer c.bauMu.Unlock()
	return c.richteAktuelleEin(ctx)
}

func (c *ClickHouse) richteAktuelleEin(ctx context.Context) error {
	for _, t := range faktenTabellen() {
		o, err := c.aufbauVon(ctx, t, Offen(t))
		if err != nil {
			return err
		}
		if !o.passt() {
			if err := c.erneuereOffene(ctx, t, o); err != nil {
				return err
			}
		}
	}
	for _, t := range faktenTabellen() {
		a, err := c.aufbauVon(ctx, t, Aktuell(t))
		if err != nil {
			return err
		}
		if !a.passt() {
			if err := c.baueAktuelle(ctx, t, a); err != nil {
				return err
			}
		}
	}
	if err := c.klaereStaende(ctx); err != nil {
		return err
	}
	if err := c.gleicheOffeneTage(ctx); err != nil {
		return err
	}
	return c.gleicheAktuelleAb(ctx)
}

// erneuereOffene passt <tabelle>_offen an einen neuen Aufbau der Faktentabelle an und nimmt die Zeilen mit: Kennt der geltende Fahrplan
// einen Tag nicht mehr, sind sie die einzigen.
func (c *ClickHouse) erneuereOffene(ctx context.Context, t string, o aufbau) error {
	bau := Offen(t) + "_bau"
	schritte := append([]string{"DROP TABLE IF EXISTS " + bau + " SYNC"}, "CREATE TABLE "+bau+" AS "+t+" ENGINE = "+o.ohneZusammenfuehren())
	if !o.da {
		return c.richte(ctx, append(schritte, "RENAME TABLE "+bau+" TO "+Offen(t))...)
	}
	spalten, err := c.texte(ctx, abfrageAktuellAnlegen, "SELECT name FROM system.columns WHERE database = currentDatabase() AND table = '"+t+"' AND name IN"+
		" (SELECT name FROM system.columns WHERE database = currentDatabase() AND table = '"+Offen(t)+"') ORDER BY position")
	if err != nil {
		return fmt.Errorf("Spalten von %s lassen sich nicht lesen: %w", Offen(t), err)
	}
	n := strings.Join(spalten, ", ")
	return c.richte(ctx, append(schritte, "INSERT INTO "+bau+" ("+n+") SELECT "+n+" FROM "+Offen(t)+" SETTINGS max_partitions_per_insert_block = 0",
		"EXCHANGE TABLES "+Offen(t)+" AND "+bau, "DROP TABLE "+bau+" SYNC")...)
}

// baueAktuelle baut <tabelle>_aktuell aus den endgültigen und vorläufigen Zeilen. An abgeschlossenen Tagen zählen nur die endgültigen;
// ältere Versionen ließen dort manchmal vorläufige liegen. Getauscht wird erst, wenn jeder Tag alle Zeilen hat.
func (c *ClickHouse) baueAktuelle(ctx context.Context, t string, a aufbau) error {
	bau, ziel := Aktuell(t)+"_bau", Aktuell(t)
	if err := c.richte(ctx, "DROP TABLE IF EXISTS "+bau+" SYNC", "CREATE TABLE "+bau+" AS "+t+" ENGINE = "+a.ohneZusammenfuehren()); err != nil {
		return err
	}
	teile := "FROM system.parts WHERE database = currentDatabase() AND active AND (table = '" + t + "' OR table = '" + Offen(t) +
		"' AND toDate(partition) NOT IN (SELECT tag FROM ankunft_lauf GROUP BY tag HAVING argMax(abgeschlossen, geschrieben) = 1))"
	tage, err := c.texte(ctx, abfrageAktuellAnlegen, "SELECT DISTINCT concat('ALTER TABLE "+bau+" ATTACH PARTITION ID \\'', partition_id, '\\' FROM ', table) AS s "+teile+" ORDER BY s")
	if err != nil {
		return fmt.Errorf("Tage von %s lassen sich nicht lesen: %w", t, err)
	}
	if err := c.richte(ctx, tage...); err != nil {
		return err
	}
	fehlt, err := c.texte(ctx, abfrageAktuellAnlegen, "SELECT partition_id FROM (SELECT partition_id, toInt64(sum(rows)) AS n "+teile+" GROUP BY partition_id"+
		" UNION ALL SELECT partition_id, -toInt64(sum(rows)) FROM system.parts WHERE database = currentDatabase() AND active AND table = '"+bau+"' GROUP BY partition_id) GROUP BY partition_id HAVING sum(n) != 0")
	if err != nil {
		return fmt.Errorf("Zeilen von %s lassen sich nicht vergleichen: %w", bau, err)
	}
	if len(fehlt) > 0 {
		return fmt.Errorf("%s bleibt, wie sie ist: In der neuen Tabelle fehlen Zeilen an den Tagen %s.", ziel, strings.Join(fehlt, ", "))
	}
	if !a.da {
		return c.richte(ctx, "RENAME TABLE "+bau+" TO "+ziel)
	}
	return c.richte(ctx, "EXCHANGE TABLES "+ziel+" AND "+bau, "DROP TABLE "+bau+" SYNC")
}

// klaereStaende bringt die Stände offener Tage in die Form, die oben beschrieben ist. Versionen bis 0.18.18 setzten nach einem
// Fahrplanwechsel einen Stand ohne Fahrplan und auf null, und brach die nächste Runde ab, standen trotzdem endgültige Zeilen da. Den
// Fahrplan nennen die Zeilen selbst; mit ihm entsteht der Tag auch, wenn der geltende ihn nicht mehr kennt.
func (c *ClickHouse) klaereStaende(ctx context.Context) error {
	tage, err := c.texte(ctx, abfrageAktuellGleich, "SELECT toString(tag) FROM ankunft_lauf GROUP BY tag"+
		" HAVING argMax(abgeschlossen, geschrieben) = 0 AND (argMax(fahrplan, geschrieben) = '' OR toUnixTimestamp(argMax(bis, geschrieben)) = 0) ORDER BY tag")
	if err != nil {
		return fmt.Errorf("Stände offener Tage lassen sich nicht lesen: %w", err)
	}
	for _, d := range tage {
		tag, err := time.Parse(time.DateOnly, d)
		if err != nil {
			return err
		}
		var fahrplan, ausZeilen string
		var endgueltig uint64
		if err := c.conn.QueryRow(ctx, abfrageAktuellGleich, "SELECT assumeNotNull((SELECT argMax(fahrplan, geschrieben) FROM ankunft_lauf WHERE tag = '"+d+"')),"+
			" assumeNotNull((SELECT argMax(toString(fahrplan), geschrieben) FROM ankunft_aktuell WHERE tag = '"+d+"')), assumeNotNull((SELECT count() FROM ankunft WHERE tag = '"+d+"'))").Scan(&fahrplan, &ausZeilen, &endgueltig); err != nil {
			return fmt.Errorf("Fahrplan des %s lässt sich nicht lesen: %w", d, err)
		}
		if ausZeilen == "" { // keine Zeile: Der Tag beginnt ohnehin von vorn
			continue
		}
		switch {
		case endgueltig > 0:
			if fahrplan == "" {
				fahrplan = ausZeilen
			}
			err = c.SetzeAnkunftStand(ctx, tag, strings.TrimSuffix(fahrplan, NeuMarke)+NeuMarke, neuBis, false, 0)
		case fahrplan == "":
			err = c.SetzeAnkunftStand(ctx, tag, ausZeilen, time.Unix(0, 0), false, 0)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// abdruck nennt zwei Abfragen: eine Zahl zu den Halten in roh (Aufbau wie ankunft) und dieselbe zu den Zeilen in verdichtet. Sie sind
// gleich, wenn jeder Schlüssel in beiden dieselben Zählwerte hat, auch dieselbe Verteilung; die Zahl der Halte allein sähe nicht, wenn es
// andere Fahrten sind. Jeder Zählwert zählt mal dem Hash des Schlüssels und einer eigenen großen Zahl (sonst glichen sich zwei Werte
// aus), und Summen laufen bei 2^64 über. So braucht es kein Gruppieren.
func (v Verdichtung) abdruck(roh, verdichtet string) (string, string) {
	summe := func(halte, mit, gefahren, ausfaelle, verspaetung, verteilung, fahrten, ausgefallen string) string {
		s := "WITH cityHash64(" + v.Gruppen + ") AS h SELECT sum(h * (" + halte + " + 11400714819323198485 * " + mit + " + 14029467366897019727 * " + gefahren +
			" + 1609587929392839161 * " + ausfaelle + " + 9650029242287828579 * toUInt64(" + verspaetung + ")) + " + verteilung + ")"
		if v.Vorwerte != "" {
			s += " + 11400714819323198485 * " + fahrten + " + 14029467366897019727 * " + ausgefallen
		}
		return s + " FROM "
	}
	if v.Quelle != "" {
		roh = fmt.Sprintf(v.Quelle, roh)
	}
	const gefahren = "(echtzeit = 1 AND status = 'gefahren')"
	const aus = "status IN ('ausgefallen', 'ausgelassen')"
	return summe("1", "(echtzeit = 1)", gefahren, "(echtzeit = 1 AND "+aus+")", "if("+gefahren+", verspaetung_s, 0)",
			"if("+gefahren+", cityHash64(h, toUInt64(1 + "+verteilungStelle+")), 0)", "uniqExact(fahrt)", "uniqExactIf(fahrt, "+aus+")") + roh,
		summe("halte", "mit", "gefahren", "ausfaelle", "verspaetung_summe",
			"arraySum((n, i) -> n * cityHash64(h, toUInt64(i)), verteilung, arrayEnumerate(verteilung))", "sum(fahrten)", "sum(fahrten_ausgefallen)") + verdichtet
}

// gleicheOffeneTage baut an offenen Tagen verdichtete aktuelle Tabellen neu, die nicht dieselben Halte zählen wie ankunft_aktuell (abdruck): Bricht
// ein Dienst zwischen den Tauschen ab, nennt sonst eine Antwort zwei Stände, bis die nächste Runde durchläuft.
func (c *ClickHouse) gleicheOffeneTage(ctx context.Context) error {
	tage, err := c.texte(ctx, abfrageAktuellGleich, "SELECT toString(tag) FROM ankunft_lauf GROUP BY tag HAVING argMax(abgeschlossen, geschrieben) = 0 ORDER BY tag")
	if err != nil {
		return fmt.Errorf("Offene Tage lassen sich nicht lesen: %w", err)
	}
	for _, d := range tage {
		tag, err := time.Parse(time.DateOnly, d)
		if err != nil {
			return err
		}
		var summe uint64 // 0: Der Dienst verdichtet nicht
		if err := c.conn.QueryRow(ctx, abfrageAktuellGleich, "SELECT sum(halte) FROM "+Aktuell("ankunft_tag")+" WHERE tag = '"+d+"'").Scan(&summe); err != nil {
			return err
		}
		for _, v := range Verdichtungen {
			if summe == 0 {
				break
			}
			x, y := v.abdruck(Aktuell("ankunft")+" WHERE tag = '"+d+"'", Aktuell(v.Tabelle)+" WHERE tag = '"+d+"'")
			var roh, verdichtet uint64
			if err := c.conn.QueryRow(ctx, abfrageAktuellGleich, "SELECT assumeNotNull(("+x+")), assumeNotNull(("+y+")) SETTINGS max_threads = 2").Scan(&roh, &verdichtet); err != nil {
				return fmt.Errorf("Aktuelle Tabellen des %s lassen sich nicht vergleichen: %w", d, err)
			}
			if roh == verdichtet {
				continue
			}
			bau := aktuellBau(v.Tabelle, tag)
			if err := c.fuehreAus(ctx, abfrageAktuellGleich, tag, slices.Concat(baueFrisch(bau, Aktuell(v.Tabelle)), v.verdichteNach(bau, Aktuell("ankunft"), tag),
				[]string{setzeEin(Aktuell(v.Tabelle), bau, tag), "DROP TABLE IF EXISTS " + bau + " SYNC"})...); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *ClickHouse) texte(ctx context.Context, a *Abfrage, sql string) ([]string, error) {
	rows, err := c.conn.Query(ctx, a, sql)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var aus []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		aus = append(aus, s)
	}
	return aus, rows.Err()
}

// GleicheAktuelleAb setzt in <tabelle>_aktuell jeden abgeschlossenen Tag neu ein, dessen Dateien nicht mehr dieselben sind wie in der
// Faktentabelle: nach einem Nachfüllen, einem Weg zurück oder wenn ClickHouse dort Teile zusammengeführt hat (sonst läge der Tag
// zweimal auf der Platte). Offene Tage setzt der Faktenschreiber in jeder Runde neu zusammen. Einen Tag mit weniger Halten setzt es
// nie ein: Dann fehlt etwas in der Faktentabelle, und die Leser behalten, was da ist.
func (c *ClickHouse) GleicheAktuelleAb(ctx context.Context) error {
	c.bauMu.Lock()
	defer c.bauMu.Unlock()
	return c.gleicheAktuelleAb(ctx)
}

func (c *ClickHouse) gleicheAktuelleAb(ctx context.Context) error {
	halte := func(t, id string) (n uint64, err error) { // doppelte Zeilen einmal; in verdichteten Tabellen die Summe
		sql := "SELECT sum(halte) FROM " + t + " WHERE _partition_id = '" + id + "'"
		if t == "ankunft" || t == Aktuell("ankunft") {
			sql = "SELECT count() FROM " + t + " FINAL WHERE _partition_id = '" + id + "'"
		}
		return n, c.conn.QueryRow(ctx, abfrageAktuellGleich, sql).Scan(&n)
	}
	bleibt := map[string]bool{} // Tage, an denen ankunft Halte fehlen; sie kommt zuerst
	for _, t := range faktenTabellen() {
		a, err := c.aufbauVon(ctx, t, Aktuell(t))
		if err != nil {
			return err
		}
		if !a.passt() { // noch eine Sicht: zeigt die Faktentabelle selbst
			continue
		}
		inhalt := func(t string) string {
			return "SELECT partition_id, cityHash64(arraySort(groupArray(hash_of_all_files))) AS h FROM system.parts WHERE database = currentDatabase() AND active AND table = '" + t + "' GROUP BY partition_id"
		}
		ids, err := c.texte(ctx, abfrageAktuellGleich, "SELECT partition_id FROM (SELECT partition_id, h, 1 AS art FROM ("+inhalt(t)+") UNION ALL SELECT partition_id, h, 2 FROM ("+inhalt(Aktuell(t))+"))"+
			" GROUP BY partition_id HAVING sumIf(h, art = 1) != sumIf(h, art = 2)"+
			" AND partition_id NOT IN (SELECT toString(toYYYYMMDD(tag)) FROM ankunft_lauf GROUP BY tag HAVING argMax(abgeschlossen, geschrieben) = 0 AND argMax(fahrplan, geschrieben) != '') ORDER BY partition_id")
		if err != nil {
			return fmt.Errorf("%s lässt sich nicht mit %s vergleichen: %w", Aktuell(t), t, err)
		}
		for _, id := range ids {
			if bleibt[id] {
				continue
			}
			var n [3]uint64 // endgültig, für Leser, ankunft
			for i, x := range []string{t, Aktuell(t), "ankunft"} {
				if n[i], err = halte(x, id); err != nil {
					return fmt.Errorf("Halte des Tages %s in %s lassen sich nicht zählen: %w", id, x, err)
				}
			}
			if n[0] < n[1] && (t == "ankunft" || n[0] != n[2]) {
				bleibt[id] = bleibt[id] || t == "ankunft"
				slog.Warn("Ein abgeschlossener Tag hat weniger endgültige Halte, als Leser sehen; er bleibt für sie, wie er ist. fakten-neu schreibt ihn neu", "tabelle", t, "tag", id, "endgueltig", n[0], "leser", n[1])
				continue
			}
			if err := c.breche("REPLACE PARTITION " + t); err != nil {
				return err
			}
			if err := c.conn.Exec(ctx, abfrageAktuellGleich, "ALTER TABLE "+Aktuell(t)+" REPLACE PARTITION ID '"+id+"' FROM "+t); err != nil {
				return fmt.Errorf("Tag %s von %s lässt sich nicht einsetzen: %w", id, Aktuell(t), err)
			}
		}
	}
	return nil
}

// offeneScheiben: in so vielen Teilen entstehen die verdichteten Tabellen aus vielen Zeilen. Am Stück belegte die größte Abfrage
// der vorläufigen Zeilen am Dienstag, 15.12.2026, um 17:30 Uhr 1,2 GiB, und das alle paar Minuten neben den Abfragen der Seite.
const offeneScheiben = 4

func tagID(tag time.Time) string                      { return tag.Format("20060102") }
func offenBau(tabelle string, tag time.Time) string   { return Offen(tabelle) + "_bau_" + tagID(tag) }
func aktuellBau(tabelle string, tag time.Time) string { return Aktuell(tabelle) + "_bau_" + tagID(tag) }
func festeBau(tabelle string, tag time.Time) string   { return tabelle + "_fest_bau_" + tagID(tag) }
func setzeEin(ziel, von string, tag time.Time) string {
	return "ALTER TABLE " + ziel + " REPLACE PARTITION ID '" + tagID(tag) + "' FROM " + von
}
func haengeAn(ziel, von string, tag time.Time) string {
	return "ALTER TABLE " + ziel + " ATTACH PARTITION ID '" + tagID(tag) + "' FROM " + von
}
func baueFrisch(bau, wie string) []string {
	return []string{"DROP TABLE IF EXISTS " + bau + " SYNC", "CREATE TABLE " + bau + " AS " + wie}
}

// verdichteNach nennt die Anweisungen, die Zeilen aus quelle (Aufbau wie ankunft, nur dieser Tag) verdichtet in bau schreiben.
func (v Verdichtung) verdichteNach(bau, quelle string, tag time.Time) (aus []string) {
	einfuegen := "INSERT INTO " + bau + " (" + strings.Join(Spalten[v.Tabelle], ", ") + ") "
	von := quelle + " WHERE tag = '" + tagText(tag) + "'"
	const ende = " SETTINGS max_threads = 2"
	if !slices.Contains(strings.Split(v.Gruppen, ", "), "linie") {
		return []string{einfuegen + v.auswahl(von) + ende}
	}
	for i := range offeneScheiben { // nach Linien in Scheiben: die Schlüssel jeder Scheibe sind andere, das Ergebnis ist dasselbe
		aus = append(aus, einfuegen+v.auswahl(fmt.Sprintf("%s AND cityHash64(linie) %% %d = %d", von, offeneScheiben, i))+ende)
	}
	return aus
}

// fuehreAus führt Anweisungen zu einem Tag der Reihe nach aus.
func (c *ClickHouse) fuehreAus(ctx context.Context, a *Abfrage, tag time.Time, schritte ...string) error {
	for _, s := range schritte {
		if err := c.breche(s); err != nil {
			return err
		}
		if err := c.conn.Exec(ctx, a, s); err != nil {
			return fmt.Errorf("Fakten des %s (%s): %w", tagText(tag), strings.Join(strings.Fields(s)[:3], " "), err)
		}
	}
	return nil
}

// stelleSicher richtet die aktuellen Tabellen ein, wenn sie es nicht sind: Ein anderer Dienst mit älterer Version macht beim Start wieder
// Sichten daraus (Aufruf mit gehaltenem c.bauMu).
func (c *ClickHouse) stelleSicher(ctx context.Context) error {
	if a, err := c.aufbauVon(ctx, "ankunft", Aktuell("ankunft")); err != nil || a.passt() {
		return err
	}
	return c.richteAktuelleEin(ctx)
}

// BeginneOffene legt die Bautabelle für die vorläufigen Zeilen eines Tages frisch an.
func (c *ClickHouse) BeginneOffene(ctx context.Context, tag time.Time) error {
	c.bauMu.Lock()
	defer c.bauMu.Unlock()
	if err := c.stelleSicher(ctx); err != nil {
		return err
	}
	return c.fuehreAus(ctx, abfrageOffenBau, tag, baueFrisch(offenBau("ankunft", tag), Offen("ankunft"))...)
}

// SchreibeOffene schreibt vorläufige Zeilen (Reihenfolge wie Spalten["ankunft"]) in die Bautabelle des Tages.
func (c *ClickHouse) SchreibeOffene(ctx context.Context, tag time.Time, zeilen [][]any) error {
	return c.schreibeNach(ctx, "ankunft", offenBau("ankunft", tag), zeilen)
}

// TauscheOffene setzt in <tabelle>_aktuell den Tag aus den endgültigen Fahrten und den vorläufigen Zeilen der Bautabelle neu ein, mit
// verdichten auch in den verdichteten Tabellen, und danach die vorläufigen allein in <tabelle>_offen. Alles entsteht vorher; der Tausch
// dauert Millisekunden. Leser sehen je Tabelle den Tag von vorher oder den neuen, nie einen halben und nie beide.
func (c *ClickHouse) TauscheOffene(ctx context.Context, tag time.Time, verdichten bool) error {
	c.bauMu.Lock()
	defer c.bauMu.Unlock()
	var bauen, ganz, offen, raeumen []string
	setze := func(t string) {
		vorlaeufig, alle := offenBau(t, tag), aktuellBau(t, tag)
		bauen = append(append(bauen, baueFrisch(alle, Aktuell(t))...), haengeAn(alle, t, tag), haengeAn(alle, vorlaeufig, tag))
		ganz, offen = append(ganz, setzeEin(Aktuell(t), alle, tag)), append(offen, setzeEin(Offen(t), vorlaeufig, tag))
		raeumen = append(raeumen, "DROP TABLE IF EXISTS "+alle+" SYNC", "DROP TABLE IF EXISTS "+vorlaeufig+" SYNC")
	}
	if verdichten {
		for _, v := range Verdichtungen {
			bauen = append(bauen, baueFrisch(offenBau(v.Tabelle, tag), Offen(v.Tabelle))...)
			bauen = append(bauen, v.verdichteNach(offenBau(v.Tabelle, tag), offenBau("ankunft", tag), tag)...)
			setze(v.Tabelle)
		}
	}
	setze("ankunft")
	return c.fuehreAus(ctx, abfrageOffenBau, tag, slices.Concat(bauen, ganz, offen, raeumen)...)
}

// BeginneFeste legt die Bautabelle für alle endgültigen Fahrten eines Tages frisch an, der ganz neu entsteht: am ersten Tag, nach
// einem Fahrplanwechsel oder für fakten-neu.
func (c *ClickHouse) BeginneFeste(ctx context.Context, tag time.Time) error {
	if err := c.pruefeAnkunftTage(ctx); err != nil {
		return err
	}
	c.bauMu.Lock()
	defer c.bauMu.Unlock()
	if err := c.stelleSicher(ctx); err != nil {
		return err
	}
	return c.fuehreAus(ctx, abfrageFesteBau, tag, baueFrisch(festeBau("ankunft", tag), "ankunft")...)
}

// SchreibeFeste schreibt endgültige Zeilen in die Bautabelle des Tages.
func (c *ClickHouse) SchreibeFeste(ctx context.Context, tag time.Time, zeilen [][]any) error {
	return c.schreibeNach(ctx, "ankunft", festeBau("ankunft", tag), zeilen)
}

// TauscheFeste ersetzt die endgültigen Fahrten des Tages durch die der Bautabelle, mit verdichten auch in den verdichteten Tabellen.
// Vor dem ersten Tausch trägt der Stand des Tages den Fahrplan mit NeuMarke: Bricht es dazwischen ab, weiß die nächste Runde, dass die
// Zeilen nicht zählen, und beginnt von vorn. <tabelle>_aktuell behält so lange den Tag von vorher, und <tabelle>_offen bekommt ihn ganz,
// bevor seine endgültigen Zeilen gehen: Dort fände ihn auch eine ältere Version.
func (c *ClickHouse) TauscheFeste(ctx context.Context, tag time.Time, fahrplan string, verdichten bool) error {
	c.bauMu.Lock()
	defer c.bauMu.Unlock()
	roh := festeBau("ankunft", tag)
	bauen, tauschen, raeumen := []string(nil), []string{setzeEin("ankunft", roh, tag)}, []string{"DROP TABLE IF EXISTS " + roh + " SYNC"}
	behalten := []string{setzeEin(Offen("ankunft"), Aktuell("ankunft"), tag)}
	for _, v := range Verdichtungen {
		bau := festeBau(v.Tabelle, tag)
		bauen = append(bauen, baueFrisch(bau, v.Tabelle)...)
		if verdichten { // sonst leer: Reste des alten Tages gehen trotzdem
			bauen = append(bauen, v.verdichteNach(bau, roh, tag)...)
		}
		tauschen, raeumen = append(tauschen, setzeEin(v.Tabelle, bau, tag)), append(raeumen, "DROP TABLE IF EXISTS "+bau+" SYNC")
		behalten = append(behalten, setzeEin(Offen(v.Tabelle), Aktuell(v.Tabelle), tag))
	}
	if err := c.fuehreAus(ctx, abfrageFesteBau, tag, bauen...); err != nil {
		return err
	}
	if err := c.breche("Stand"); err != nil {
		return err
	}
	if err := c.SetzeAnkunftStand(ctx, tag, fahrplan+NeuMarke, neuBis, false, 0); err != nil {
		return err
	}
	c.vergissBasis(tag)
	return c.fuehreAus(ctx, abfrageFesteBau, tag, slices.Concat(behalten, tauschen, raeumen)...)
}
