package datenbank

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Fahrten eines offenen Tages, die noch unterwegs sind oder gerade erst ankamen, stehen vorläufig in eigenen Tabellen
// (<tabelle>_offen): der Faktenschreiber ersetzt ihre Zeilen in jeder Runde ganz (Tausch der Partition des Tages) und
// schreibt eine Fahrt erst nach ankunft, wenn sie endgültig vorbei ist. Jede Fahrt steht so in genau einer der beiden
// Tabellen. Auswertungen lesen beide zusammen über <tabelle>_aktuell (Merge-Tabelle, ohne eigene Daten).
var (
	abfrageOffenAnlegen = Benenne("offene_anlegen")
	abfrageOffenBau     = Benenne("offene_bauen")
	abfrageOffenLeeren  = Benenne("offene_leeren")
)

// faktenTabellen sind ankunft und die verdichteten Tabellen.
func faktenTabellen() []string {
	t := []string{"ankunft"}
	for _, v := range Verdichtungen {
		t = append(t, v.Tabelle)
	}
	return t
}

// Offen heißt die Tabelle mit den vorläufigen Zeilen zu einer Faktentabelle, Aktuell die gemeinsame Sicht auf beide.
func Offen(tabelle string) string   { return tabelle + "_offen" }
func Aktuell(tabelle string) string { return tabelle + "_aktuell" }

// legeOffeneAn legt zu jeder Faktentabelle die Tabelle der vorläufigen Zeilen und die gemeinsame Sicht an. Passt der
// Aufbau nicht mehr zur Faktentabelle (neue Spalte, andere Partitionierung), entstehen beide neu; die nächste Runde des
// Faktenschreibers füllt die vorläufigen Zeilen wieder. Verarbeiter und Auskunft starten oft zugleich: Jede Tabelle
// entsteht darum in einer einzigen Anweisung und nur, wenn sie fehlt oder nicht passt.
func (c *ClickHouse) legeOffeneAn(ctx context.Context) error {
	for _, t := range faktenTabellen() {
		var bauplan, engine string // bauplan nur für den Vergleich in der Abfrage
		var offenPasst, aktuellPasst uint8
		// Spalten mit Typ in Reihenfolge; ohne die Tabelle leer
		spalten := func(t string) string {
			return "(SELECT toString(groupArray((name, type))) FROM (SELECT name, type FROM system.columns WHERE database = currentDatabase() AND table = '" + t + "' ORDER BY position))"
		}
		schluessel := func(t string) string {
			return "(SELECT toString(groupArray((partition_key, sorting_key))) FROM system.tables WHERE database = currentDatabase() AND name = '" + t + "')"
		}
		if err := c.conn.QueryRow(ctx, abfrageOffenAnlegen, "SELECT "+spalten(t)+" AS s, (SELECT any(engine_full) FROM system.tables WHERE database = currentDatabase() AND name = '"+t+"'),"+
			" s = "+spalten(Offen(t))+" AND "+schluessel(t)+" = "+schluessel(Offen(t))+", s = "+spalten(Aktuell(t))+
			// die Sicht nennt ihre Datenbank beim Namen; nach einem Umbenennen (deploy/zweit/neuaufbau.sh) läse sie die falsche
			" AND startsWith((SELECT any(engine_full) FROM system.tables WHERE database = currentDatabase() AND name = '"+Aktuell(t)+"'), concat('Merge(\\'', currentDatabase(), '\\','))").Scan(&bauplan, &engine, &offenPasst, &aktuellPasst); err != nil {
			return fmt.Errorf("Aufbau von %s lässt sich nicht lesen: %w", Offen(t), err)
		}
		var schritte []string
		if offenPasst == 0 {
			// die Zeilen leben nur bis zur nächsten Runde: ihre Teile zusammenzuführen wäre umsonst (gilt auch für die Bautabellen)
			ohneMerges := "max_bytes_to_merge_at_max_space_in_pool = 1, max_bytes_to_merge_at_min_space_in_pool = 1"
			if strings.Contains(engine, " SETTINGS ") {
				engine += ", " + ohneMerges
			} else {
				engine += " SETTINGS " + ohneMerges
			}
			schritte = append(schritte, "CREATE OR REPLACE TABLE "+Offen(t)+" AS "+t+" ENGINE = "+engine)
		}
		if aktuellPasst == 0 {
			schritte = append(schritte, "CREATE OR REPLACE TABLE "+Aktuell(t)+" AS "+t+" ENGINE = Merge(currentDatabase(), '^"+t+"(_offen)?$')")
		}
		for _, s := range schritte {
			if err := c.conn.Exec(ctx, abfrageOffenAnlegen, s); err != nil {
				return fmt.Errorf("Vorläufige Fakten zu %s lassen sich nicht anlegen (%s): %w", t, strings.Join(strings.Fields(s)[:5], " "), err)
			}
		}
	}
	return nil
}

// offeneScheiben: in so vielen Teilen entstehen die verdichteten vorläufigen Tabellen. Am Stück belegte die größte Abfrage
// am Dienstag, 15.12.2026, um 17:30 Uhr 1,2 GiB, und das alle paar Minuten neben den Abfragen der Seite.
const offeneScheiben = 4

// ganzerTagScheiben: Nach einem Fahrplanwechsel steht der ganze Tag vorläufig, bis zu fünfmal so viele Zeilen (ErsetzeAnkunftTag).
const ganzerTagScheiben = 20

func offenBau(tabelle string, tag time.Time) string {
	return Offen(tabelle) + "_bau_" + tag.Format("20060102")
}

// BeginneOffene legt die Bautabelle für die vorläufigen Zeilen eines Tages frisch an.
func (c *ClickHouse) BeginneOffene(ctx context.Context, tag time.Time) error {
	bau := offenBau("ankunft", tag)
	for _, s := range []string{"DROP TABLE IF EXISTS " + bau + " SYNC", "CREATE TABLE " + bau + " AS " + Offen("ankunft")} {
		if err := c.conn.Exec(ctx, abfrageOffenBau, s); err != nil {
			return fmt.Errorf("Bautabelle für die vorläufigen Fakten des %s lässt sich nicht anlegen: %w", tagText(tag), err)
		}
	}
	return nil
}

// SchreibeOffene schreibt vorläufige Zeilen (Reihenfolge wie Spalten["ankunft"]) in die Bautabelle des Tages.
func (c *ClickHouse) SchreibeOffene(ctx context.Context, tag time.Time, zeilen [][]any) error {
	return c.schreibeNach(ctx, "ankunft", offenBau("ankunft", tag), zeilen)
}

// TauscheOffene ersetzt die vorläufigen Zeilen des Tages durch die der Bautabelle, mit verdichten auch die der
// verdichteten Tabellen. Leser sehen je Tabelle den alten oder den neuen Stand, nie einen halben.
func (c *ClickHouse) TauscheOffene(ctx context.Context, tag time.Time, verdichten bool) error {
	c.bauMu.Lock()
	defer c.bauMu.Unlock()
	bauen, tauschen, raeumen := offeneSchritte(tag, verdichten, offeneScheiben)
	return c.fuehreAus(ctx, tag, bauen, tauschen, raeumen)
}

// fuehreAus führt Anweisungen an den vorläufigen Zeilen eines Tages der Reihe nach aus.
func (c *ClickHouse) fuehreAus(ctx context.Context, tag time.Time, schritte ...[]string) error {
	for _, s := range slices.Concat(schritte...) {
		if err := c.conn.Exec(ctx, abfrageOffenBau, s); err != nil {
			return fmt.Errorf("Vorläufige Fakten des %s lassen sich nicht ersetzen (%s): %w", tagText(tag), strings.Join(strings.Fields(s)[:3], " "), err)
		}
	}
	return nil
}

// offeneSchritte nennt die Anweisungen, die aus der Bautabelle eines Tages seine vorläufigen Zeilen machen: verdichten, tauschen
// (nur Verweise auf fertige Teile, dauert Millisekunden) und aufräumen.
func offeneSchritte(tag time.Time, verdichten bool, scheiben int) (bauen, tauschen, raeumen []string) {
	quelle := offenBau("ankunft", tag)
	nimm := func(tabelle string) {
		bau := offenBau(tabelle, tag)
		tauschen = append(tauschen, "ALTER TABLE "+Offen(tabelle)+" REPLACE PARTITION ID '"+tag.Format("20060102")+"' FROM "+bau)
		raeumen = append(raeumen, "DROP TABLE IF EXISTS "+bau+" SYNC")
	}
	nimm("ankunft")
	if verdichten {
		for _, v := range Verdichtungen {
			bau := offenBau(v.Tabelle, tag)
			bauen = append(bauen, "DROP TABLE IF EXISTS "+bau+" SYNC", "CREATE TABLE "+bau+" AS "+Offen(v.Tabelle))
			einfuegen := "INSERT INTO " + bau + " (" + strings.Join(Spalten[v.Tabelle], ", ") + ") "
			von := quelle + " WHERE tag = '" + tagText(tag) + "'"
			const ende = " SETTINGS max_threads = 2"
			if !slices.Contains(strings.Split(v.Gruppen, ", "), "linie") {
				bauen = append(bauen, einfuegen+v.auswahl(von)+ende)
				nimm(v.Tabelle)
				continue
			}
			// nach Linien in Scheiben: die Schlüssel jeder Scheibe sind andere, das Ergebnis ist dasselbe
			for i := range scheiben {
				bauen = append(bauen, einfuegen+v.auswahl(fmt.Sprintf("%s AND cityHash64(linie) %% %d = %d", von, scheiben, i))+ende)
			}
			nimm(v.Tabelle)
		}
	}
	return bauen, tauschen, raeumen
}

// LeereOffene entfernt die vorläufigen Zeilen eines Tages.
func (c *ClickHouse) LeereOffene(ctx context.Context, tag time.Time) error {
	c.bauMu.Lock()
	defer c.bauMu.Unlock()
	return c.leereOffene(ctx, tag)
}

func (c *ClickHouse) leereOffene(ctx context.Context, tag time.Time) error {
	for _, t := range faktenTabellen() {
		if err := c.conn.Exec(ctx, abfrageOffenLeeren, "ALTER TABLE "+Offen(t)+" DROP PARTITION '"+tagText(tag)+"'"); err != nil {
			return fmt.Errorf("Vorläufige Fakten des %s lassen sich nicht aus %s löschen: %w", tagText(tag), Offen(t), err)
		}
	}
	return nil
}
