package datenbank

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Ein Tag steht in zwei Fassungen da. ankunft und die verdichteten Tabellen halten die endgültigen Fahrten; der Faktenschreiber
// hängt in jeder Runde die neuen an. <tabelle>_aktuell hält den ganzen Tag, so wie er jetzt bekannt ist: die endgültigen Fahrten und
// vorläufig die, die noch unterwegs sind oder gerade erst ankamen. Auswertungen lesen <tabelle>_aktuell.
//
// Ein Tag wechselt dort immer als Ganzes. Jede Runde baut ihn daneben fertig (die Teile der endgültigen Fahrten nur als Verweis auf
// dieselben Dateien, dazu die vorläufigen Zeilen) und tauscht dann die Partition. Bricht sie vorher ab, gilt der Tag von davor.
// Welcher Fahrplan zählt und bis wohin die endgültigen Fahrten stehen, sagt der Stand in ankunft_lauf; er kommt nach den Zeilen, und
// steht er auf null, sind alle endgültigen Zeilen des Tages Reste, die die nächste Runde ersetzt.
var (
	abfrageAktuellAnlegen = Benenne("aktuelle_anlegen")
	abfrageAktuellGleich  = Benenne("aktuelle_abgleichen")
	abfrageOffenBau       = Benenne("offene_bauen")
	abfrageFesteBau       = Benenne("endgueltige_bauen")
)

// faktenTabellen sind ankunft und die verdichteten Tabellen.
func faktenTabellen() []string {
	t := []string{"ankunft"}
	for _, v := range Verdichtungen {
		t = append(t, v.Tabelle)
	}
	return t
}

// Offen ist der Name der vorläufigen Zeilen einer Faktentabelle (Bautabellen, Metriken), Aktuell die Tabelle mit den ganzen Tagen.
func Offen(tabelle string) string   { return tabelle + "_offen" }
func Aktuell(tabelle string) string { return tabelle + "_aktuell" }

// aufbau beschreibt <tabelle>_aktuell neben ihrer Faktentabelle.
type aufbau struct {
	engine      string // der Faktentabelle, mit Einstellungen
	da          bool   // <tabelle>_aktuell gibt es
	eigeneDaten bool   // sie ist eine echte Tabelle, keine Sicht (vor Version 0.18.18)
	gleich      bool   // gleiche Spalten in derselben Reihenfolge
	schluessel  bool   // gleiche Partitionen und Sortierung
	eigeneSicht bool   // eine Sicht auf diese Datenbank
}

func (a aufbau) passt() bool { return a.eigeneDaten && a.gleich && a.schluessel }

func (c *ClickHouse) aufbauVon(ctx context.Context, t string) (aufbau, error) {
	spalten := func(t string) string {
		return "(SELECT toString(groupArray((name, type))) FROM (SELECT name, type FROM system.columns WHERE database = currentDatabase() AND table = '" + t + "' ORDER BY position))"
	}
	schluessel := func(t string) string {
		return "(SELECT toString(groupArray((partition_key, sorting_key))) FROM system.tables WHERE database = currentDatabase() AND name = '" + t + "')"
	}
	engine := func(t string) string {
		return "(SELECT any(engine_full) FROM system.tables WHERE database = currentDatabase() AND name = '" + t + "')"
	}
	var a aufbau
	var bisher string
	var gleich, gleicherSchluessel, sicht uint8
	x := Aktuell(t)
	if err := c.conn.QueryRow(ctx, abfrageAktuellAnlegen, "SELECT assumeNotNull("+engine(t)+"), assumeNotNull("+engine(x)+"), "+spalten(t)+" = "+spalten(x)+", "+schluessel(t)+" = "+schluessel(x)+
		// eine Sicht nennt ihre Datenbank beim Namen; nach einem Umbenennen (deploy/zweit/neuaufbau.sh) läse sie die falsche
		", startsWith(assumeNotNull("+engine(x)+"), concat('Merge(\\'', currentDatabase(), '\\','))").Scan(&a.engine, &bisher, &gleich, &gleicherSchluessel, &sicht); err != nil {
		return a, fmt.Errorf("Aufbau von %s lässt sich nicht lesen: %w", x, err)
	}
	a.da, a.eigeneDaten = bisher != "", bisher != "" && !strings.HasPrefix(bisher, "Merge(")
	a.gleich, a.schluessel, a.eigeneSicht = gleich == 1, gleicherSchluessel == 1, sicht == 1
	return a, nil
}

// legeAktuelleAn sorgt beim Start jedes Dienstes dafür, dass es <tabelle>_aktuell gibt: Fehlt sie, entsteht sie als Sicht auf die
// Faktentabelle, damit Auswertungen gleich laufen. Eine echte Tabelle daraus macht nur, wer Fakten schreibt (RichteAktuelleEin).
// Mehrere Dienste starten oft zugleich: Eine Sicht entsteht darum in einer einzigen Anweisung.
func (c *ClickHouse) legeAktuelleAn(ctx context.Context) error {
	for _, t := range faktenTabellen() {
		a, err := c.aufbauVon(ctx, t)
		if err != nil {
			return err
		}
		if a.eigeneDaten || a.eigeneSicht && a.gleich {
			continue
		}
		if err := c.conn.Exec(ctx, abfrageAktuellAnlegen, "CREATE OR REPLACE TABLE "+Aktuell(t)+" AS "+t+" ENGINE = Merge(currentDatabase(), '^"+t+"(_offen)?$')"); err != nil {
			return fmt.Errorf("%s lässt sich nicht anlegen: %w", Aktuell(t), err)
		}
	}
	return nil
}

// RichteAktuelleEin macht aus jeder <tabelle>_aktuell, die noch eine Sicht ist oder nicht mehr zum Aufbau ihrer Faktentabelle passt,
// eine echte Tabelle mit allen Tagen, räumt Reste abgebrochener Runden weg und gleicht die abgeschlossenen Tage ab. Nur der Dienst,
// der Fakten schreibt, ruft es auf, vor der ersten Runde. Vorläufige Zeilen offener Tage kommen aus den früheren Tabellen
// <tabelle>_offen mit, soweit sie passen; sonst baut die erste Runde sie auf.
func (c *ClickHouse) RichteAktuelleEin(ctx context.Context) error {
	if err := c.raeumeBautabellenAuf(ctx); err != nil {
		return err
	}
	c.bauMu.Lock()
	defer c.bauMu.Unlock()
	return c.richteAktuelleEin(ctx)
}

func (c *ClickHouse) richteAktuelleEin(ctx context.Context) error {
	umgestellt := false
	for _, t := range faktenTabellen() {
		a, err := c.aufbauVon(ctx, t)
		if err != nil {
			return err
		}
		if a.passt() {
			continue
		}
		if err := c.baueAktuelle(ctx, t, a); err != nil {
			return err
		}
		umgestellt = true
	}
	if umgestellt {
		for _, t := range faktenTabellen() {
			if err := c.conn.Exec(ctx, abfrageAktuellAnlegen, "DROP TABLE IF EXISTS "+Offen(t)+" SYNC"); err != nil {
				return fmt.Errorf("%s lässt sich nicht löschen: %w", Offen(t), err)
			}
		}
	}
	return c.gleicheAktuelleAb(ctx)
}

func (c *ClickHouse) baueAktuelle(ctx context.Context, t string, a aufbau) error {
	bau, ziel := Aktuell(t)+"_bau", Aktuell(t)
	// Jeder Tag kommt fertig herein und wird als Ganzes ersetzt: Seine Teile hier noch einmal zusammenzuführen wäre umsonst und
	// belegte den Platz doppelt. Das gilt auch für die Bautabellen.
	engine := a.engine + map[bool]string{true: ", ", false: " SETTINGS "}[strings.Contains(a.engine, " SETTINGS ")] +
		"max_bytes_to_merge_at_max_space_in_pool = 1, max_bytes_to_merge_at_min_space_in_pool = 1"
	schritte := []string{"DROP TABLE IF EXISTS " + bau + " SYNC", "CREATE TABLE " + bau + " AS " + t + " ENGINE = " + engine}
	for _, x := range []struct{ von, wo string }{
		{t, ""},
		{Offen(t), " AND toDate(partition) NOT IN (SELECT tag FROM ankunft_lauf GROUP BY tag HAVING argMax(abgeschlossen, geschrieben) = 1)" +
			" AND (SELECT toString(groupArray((name, type))) FROM (SELECT name, type FROM system.columns WHERE database = currentDatabase() AND table = '" + t + "' ORDER BY position))" +
			" = (SELECT toString(groupArray((name, type))) FROM (SELECT name, type FROM system.columns WHERE database = currentDatabase() AND table = '" + Offen(t) + "' ORDER BY position))"},
	} {
		ids, err := c.texte(ctx, abfrageAktuellAnlegen, "SELECT DISTINCT partition_id FROM system.parts WHERE database = currentDatabase() AND active AND table = '"+x.von+"'"+x.wo+" ORDER BY partition_id")
		if err != nil {
			return fmt.Errorf("Tage von %s lassen sich nicht lesen: %w", x.von, err)
		}
		for _, id := range ids {
			schritte = append(schritte, "ALTER TABLE "+bau+" ATTACH PARTITION ID '"+id+"' FROM "+x.von)
		}
	}
	if a.da {
		schritte = append(schritte, "EXCHANGE TABLES "+ziel+" AND "+bau, "DROP TABLE "+bau+" SYNC")
	} else {
		schritte = append(schritte, "RENAME TABLE "+bau+" TO "+ziel)
	}
	for _, s := range schritte {
		if err := c.conn.Exec(ctx, abfrageAktuellAnlegen, s); err != nil {
			return fmt.Errorf("%s lässt sich nicht einrichten (%s): %w", ziel, strings.Join(strings.Fields(s)[:3], " "), err)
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
// zweimal auf der Platte). Offene Tage setzt der Faktenschreiber in jeder Runde neu zusammen.
func (c *ClickHouse) GleicheAktuelleAb(ctx context.Context) error {
	c.bauMu.Lock()
	defer c.bauMu.Unlock()
	return c.gleicheAktuelleAb(ctx)
}

func (c *ClickHouse) gleicheAktuelleAb(ctx context.Context) error {
	for _, t := range faktenTabellen() {
		a, err := c.aufbauVon(ctx, t)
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

func tagID(tag time.Time) string                    { return tag.Format("20060102") }
func offenBau(tabelle string, tag time.Time) string { return Offen(tabelle) + "_bau_" + tagID(tag) }
func festeBau(tabelle string, tag time.Time) string { return tabelle + "_fest_bau_" + tagID(tag) }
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
		if c.abbruch != nil {
			if err := c.abbruch(s); err != nil {
				return err
			}
		}
		if err := c.conn.Exec(ctx, a, s); err != nil {
			return fmt.Errorf("Fakten des %s (%s): %w", tagText(tag), strings.Join(strings.Fields(s)[:3], " "), err)
		}
	}
	return nil
}

// BeginneOffene legt die Bautabelle für die vorläufigen Zeilen eines Tages frisch an.
func (c *ClickHouse) BeginneOffene(ctx context.Context, tag time.Time) error {
	c.bauMu.Lock()
	defer c.bauMu.Unlock()
	if a, err := c.aufbauVon(ctx, "ankunft"); err != nil {
		return err
	} else if !a.passt() { // Ein anderer Dienst mit älterer Version hat inzwischen wieder Sichten daraus gemacht
		if err := c.richteAktuelleEin(ctx); err != nil {
			return err
		}
	}
	return c.fuehreAus(ctx, abfrageOffenBau, tag, baueFrisch(offenBau("ankunft", tag), Aktuell("ankunft"))...)
}

// SchreibeOffene schreibt vorläufige Zeilen (Reihenfolge wie Spalten["ankunft"]) in die Bautabelle des Tages.
func (c *ClickHouse) SchreibeOffene(ctx context.Context, tag time.Time, zeilen [][]any) error {
	return c.schreibeNach(ctx, "ankunft", offenBau("ankunft", tag), zeilen)
}

// TauscheOffene setzt in <tabelle>_aktuell den Tag aus den endgültigen Fahrten und den vorläufigen Zeilen der Bautabelle neu ein, mit
// verdichten auch in den verdichteten Tabellen. Alles entsteht vorher; der Tausch dauert Millisekunden. Leser sehen je Tabelle den
// Tag von vorher oder den neuen, nie einen halben und nie beide.
func (c *ClickHouse) TauscheOffene(ctx context.Context, tag time.Time, verdichten bool) error {
	c.bauMu.Lock()
	defer c.bauMu.Unlock()
	roh := offenBau("ankunft", tag)
	var bauen, tauschen, raeumen []string
	if verdichten {
		for _, v := range Verdichtungen {
			bau := offenBau(v.Tabelle, tag)
			bauen = append(bauen, baueFrisch(bau, Aktuell(v.Tabelle))...)
			bauen = append(bauen, v.verdichteNach(bau, roh, tag)...)
			bauen = append(bauen, haengeAn(bau, v.Tabelle, tag))
			tauschen, raeumen = append(tauschen, setzeEin(Aktuell(v.Tabelle), bau, tag)), append(raeumen, "DROP TABLE IF EXISTS "+bau+" SYNC")
		}
	}
	bauen = append(bauen, haengeAn(roh, "ankunft", tag)) // zuletzt: verdichtet werden oben nur die vorläufigen
	tauschen, raeumen = append(tauschen, setzeEin(Aktuell("ankunft"), roh, tag)), append(raeumen, "DROP TABLE IF EXISTS "+roh+" SYNC")
	return c.fuehreAus(ctx, abfrageOffenBau, tag, slices.Concat(bauen, tauschen, raeumen)...)
}

// BeginneFeste legt die Bautabelle für alle endgültigen Fahrten eines Tages frisch an, der ganz neu entsteht: am ersten Tag, nach
// einem Fahrplanwechsel oder für fakten-neu.
func (c *ClickHouse) BeginneFeste(ctx context.Context, tag time.Time) error {
	if err := c.pruefeAnkunftTage(ctx); err != nil {
		return err
	}
	return c.fuehreAus(ctx, abfrageFesteBau, tag, baueFrisch(festeBau("ankunft", tag), "ankunft")...)
}

// SchreibeFeste schreibt endgültige Zeilen in die Bautabelle des Tages.
func (c *ClickHouse) SchreibeFeste(ctx context.Context, tag time.Time, zeilen [][]any) error {
	return c.schreibeNach(ctx, "ankunft", festeBau("ankunft", tag), zeilen)
}

// TauscheFeste ersetzt die endgültigen Fahrten des Tages durch die der Bautabelle, mit verdichten auch in den verdichteten Tabellen.
// Vor dem ersten Tausch steht der Stand des Tages auf fahrplan und null: Bricht es dazwischen ab, weiß die nächste Runde, dass die
// Zeilen nicht zählen, und beginnt von vorn. <tabelle>_aktuell behält so lange den Tag von vorher.
func (c *ClickHouse) TauscheFeste(ctx context.Context, tag time.Time, fahrplan string, verdichten bool) error {
	c.bauMu.Lock()
	defer c.bauMu.Unlock()
	roh := festeBau("ankunft", tag)
	bauen, tauschen, raeumen := []string(nil), []string{setzeEin("ankunft", roh, tag)}, []string{"DROP TABLE IF EXISTS " + roh + " SYNC"}
	for _, v := range Verdichtungen {
		bau := festeBau(v.Tabelle, tag)
		bauen = append(bauen, baueFrisch(bau, v.Tabelle)...)
		if verdichten { // sonst leer: Reste des alten Tages gehen trotzdem
			bauen = append(bauen, v.verdichteNach(bau, roh, tag)...)
		}
		tauschen, raeumen = append(tauschen, setzeEin(v.Tabelle, bau, tag)), append(raeumen, "DROP TABLE IF EXISTS "+bau+" SYNC")
	}
	if err := c.fuehreAus(ctx, abfrageFesteBau, tag, bauen...); err != nil {
		return err
	}
	if err := c.SetzeAnkunftStand(ctx, tag, fahrplan, time.Unix(0, 0), false, 0); err != nil {
		return err
	}
	c.vergissBasis(tag)
	return c.fuehreAus(ctx, abfrageFesteBau, tag, slices.Concat(tauschen, raeumen)...)
}
