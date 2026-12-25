package datenbank

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

var (
	abfrageAnkunftPartition   = Benenne("ankunft_partition")
	abfrageAnkunftUmbau       = Benenne("ankunft_umbau")
	abfrageAnkunftTagLoeschen = Benenne("ankunft_tag_loeschen")
	abfrageAnkunftLaufStand   = Benenne("ankunft_lauf_stand")
)

// TeileAnkunftNachTagen stellt eine ankunft mit anderer Partitionierung (bis 07.10.2026 je Monat) auf eine
// Partition je Tag um: neue Tabelle, Zeilen aus ankunft FINAL, Tausch, alte Tabelle löschen. Nur aufrufen,
// solange niemand in ankunft schreibt (Start der Auskunft, vor dem Faktenschreiber).
func (c *ClickHouse) TeileAnkunftNachTagen(ctx context.Context, log *slog.Logger) error {
	var schluessel string
	if err := c.conn.QueryRow(ctx, abfrageAnkunftPartition, "SELECT partition_key FROM system.tables WHERE database = currentDatabase() AND name = 'ankunft'").Scan(&schluessel); err != nil {
		return fmt.Errorf("Partitionierung von ankunft lässt sich nicht lesen: %w", err)
	}
	if schluessel == "tag" {
		return nil
	}
	log.Info("Faktentabelle ankunft wird auf eine Partition je Tag umgestellt", "bisher", schluessel)
	beginn := time.Now()
	schritte := []string{
		"DROP TABLE IF EXISTS ankunft_umbau SYNC",
		"CREATE TABLE ankunft_umbau AS ankunft ENGINE = ReplacingMergeTree(geschrieben) PARTITION BY tag ORDER BY (tag, verkehrsmittel, linie, fahrt, pos)",
		"INSERT INTO ankunft_umbau SELECT * FROM ankunft FINAL SETTINGS max_partitions_per_insert_block = 0",
		"EXCHANGE TABLES ankunft AND ankunft_umbau",
		"DROP TABLE ankunft_umbau SYNC",
	}
	for _, s := range schritte {
		if err := c.conn.Exec(ctx, abfrageAnkunftUmbau, s); err != nil {
			return fmt.Errorf("Umstellen von ankunft auf Tagespartitionen fehlgeschlagen (%s): %w. Die bisherige Tabelle bleibt bis zum Tausch unverändert; die Auskunft versucht es beim nächsten Start erneut.", s, err)
		}
	}
	log.Info("Faktentabelle ankunft umgestellt", "sekunden", int(time.Since(beginn).Seconds()))
	return c.legeOffeneAn(ctx)
}

// LoescheAnkunftTag entfernt die Zeilen eines Tages aus ankunft und den verdichteten Tabellen (DROP PARTITION, sofort von der Platte) und
// setzt seinen Stand in ankunft_lauf zurück, damit der Faktenschreiber den Tag neu schreibt.
func (c *ClickHouse) LoescheAnkunftTag(ctx context.Context, tag time.Time) error {
	if err := c.pruefeAnkunftTage(ctx); err != nil {
		return err
	}
	c.bauMu.Lock()
	defer c.bauMu.Unlock()
	if err := c.loescheEndgueltige(ctx, tag); err != nil {
		return err
	}
	if err := c.leereOffene(ctx, tag); err != nil {
		return err
	}
	return c.SetzeAnkunftStand(ctx, tag, "", time.Unix(0, 0), false, 0)
}

// ErsetzeAnkunftTag setzt die vorbereiteten vorläufigen Zeilen (BeginneOffene, SchreibeOffene) an die Stelle aller Zeilen des Tages:
// Erst entstehen die verdichteten daraus, dann tauschen die vorläufigen, dann gehen die endgültigen, und der Stand beginnt von
// vorn. Scheitert es vor dem Tausch, bleibt der Tag, wie er war; scheitert es danach, zählt er doppelt, bis es noch einmal läuft.
func (c *ClickHouse) ErsetzeAnkunftTag(ctx context.Context, tag time.Time, verdichten bool) error {
	if err := c.pruefeAnkunftTage(ctx); err != nil {
		return err
	}
	c.bauMu.Lock()
	defer c.bauMu.Unlock()
	bauen, tauschen, raeumen := offeneSchritte(tag, verdichten, ganzerTagScheiben)
	if err := c.fuehreAus(ctx, tag, bauen, tauschen); err != nil {
		return err
	}
	if err := c.loescheEndgueltige(ctx, tag); err != nil {
		return err
	}
	if err := c.SetzeAnkunftStand(ctx, tag, "", time.Unix(0, 0), false, 0); err != nil {
		return err
	}
	return c.fuehreAus(ctx, tag, raeumen)
}

func (c *ClickHouse) pruefeAnkunftTage(ctx context.Context) error {
	var schluessel string
	if err := c.conn.QueryRow(ctx, abfrageAnkunftPartition, "SELECT partition_key FROM system.tables WHERE database = currentDatabase() AND name = 'ankunft'").Scan(&schluessel); err != nil {
		return fmt.Errorf("Partitionierung von ankunft lässt sich nicht lesen: %w", err)
	}
	if schluessel != "tag" {
		return fmt.Errorf("ankunft ist noch nach %q partitioniert. Die Auskunft neu starten, sie stellt die Tabelle auf Tage um.", schluessel)
	}
	return nil
}

// loescheEndgueltige entfernt einen Tag aus ankunft und den verdichteten Tabellen (Aufruf mit gehaltenem c.bauMu).
func (c *ClickHouse) loescheEndgueltige(ctx context.Context, tag time.Time) error {
	d := tag.UTC().Format(time.DateOnly)
	if err := c.conn.Exec(ctx, abfrageAnkunftTagLoeschen, "ALTER TABLE ankunft DROP PARTITION '"+d+"'"); err != nil {
		return fmt.Errorf("Der %s lässt sich nicht aus ankunft löschen: %w", d, err)
	}
	// die verdichteten Tabellen rechnen die neu geschriebenen Zeilen Runde für Runde ein; sie beginnen leer
	for _, v := range Verdichtungen {
		if err := c.conn.Exec(ctx, abfrageAnkunftTagLoeschen, "ALTER TABLE "+v.Tabelle+" DROP PARTITION '"+d+"'"); err != nil {
			return fmt.Errorf("Der %s lässt sich nicht aus %s löschen: %w", d, v.Tabelle, err)
		}
	}
	c.vergissBasis(tag)
	return nil
}

// SetzeAnkunftStand schreibt den Stand eines Tages in ankunft_lauf; geschrieben liegt mindestens eine Sekunde nach dem
// letzten Stand, sonst entschiede argMax zwischen zwei Ständen derselben Sekunde zufällig.
func (c *ClickHouse) SetzeAnkunftStand(ctx context.Context, tag time.Time, fahrplan string, bis time.Time, abgeschlossen bool, zeilen uint64) error {
	var letzter time.Time
	if err := c.conn.QueryRow(ctx, abfrageAnkunftLaufStand, "SELECT max(geschrieben) FROM ankunft_lauf WHERE tag = ?", tag).Scan(&letzter); err != nil {
		return fmt.Errorf("Stand des %s lässt sich nicht lesen: %w", tag.UTC().Format(time.DateOnly), err)
	}
	jetzt := time.Now().UTC().Truncate(time.Second)
	if !jetzt.After(letzter) {
		jetzt = letzter.Add(time.Second)
	}
	fertig := uint8(0)
	if abgeschlossen {
		fertig = 1
	}
	return c.Schreibe(ctx, "ankunft_lauf", [][]any{{tag, fahrplan, bis.UTC(), fertig, zeilen, jetzt}})
}
