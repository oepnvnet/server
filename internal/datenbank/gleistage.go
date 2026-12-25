package datenbank

import (
	"context"
	"fmt"
	"time"
)

// gleis_tag zählt je Betriebstag, Station (EVA) und Stunde die Halte mit Gleisangabe aus IRIS und die mit anderem Gleis als
// geplant. Aus iris_plan und iris_aenderung gerechnet kostet das je Tag rund 3 Mio. Zeilen; vier Wochen dauerten auf dem
// Server 18 s und belegten 1 GiB.

var (
	abfrageGleistageStand = Benenne("gleistage_stand")
	abfrageGleistageBau   = Benenne("gleistage_bauen")
	abfrageGleistageWeg   = Benenne("gleistage_leeren")
)

// GleisOhneStunde steht in gleis_tag.stunde, wenn IRIS zum Halt keine Zeit nennt.
const GleisOhneStunde = 255

// GleisHalte liefert je Halt eva, soll und ob das Gleis wechselte: geplant ist das Gleis der Abfahrt, sonst der Ankunft, es
// gilt die jüngste Angabe. wo grenzt beide Tabellen ein (Spalten betriebstag und eva).
func GleisHalte(wo string) string {
	return "(SELECT p.eva AS eva, p.soll AS soll, c.gl != '' AND c.gl != if(p.gab != '', p.gab, p.gan) AS wechsel FROM" +
		" (SELECT eva, iris_id, argMax(gleis_an, abgerufen) AS gan, argMax(gleis_ab, abgerufen) AS gab, argMax(coalesce(soll_ab, soll_an), abgerufen) AS soll FROM iris_plan WHERE " + wo + " GROUP BY eva, iris_id) AS p" +
		" LEFT JOIN (SELECT eva, iris_id, argMaxIf(ist_gleis, abgerufen, ist_gleis != '') AS gl FROM iris_aenderung WHERE " + wo + " GROUP BY eva, iris_id) AS c USING (eva, iris_id)" +
		" WHERE if(p.gab != '', p.gab, p.gan) != '')"
}

// gleiseLebend: So viele Tage zurück prüft jeder Lauf den Inhalt. Ältere prüft nur ein ganzer Lauf: Er liest für 80 Tage rund
// 200 Mio. Zeilen.
const gleiseLebend = 3

type gleisStand struct {
	tag             time.Time
	plan, aenderung uint64 // Abdruck des Inhalts; plan 0: IRIS hat den Tag nicht mehr
}

// gleisStaende liefert die Tage, deren Inhalt in iris_plan oder iris_aenderung nicht der ist, aus dem gleis_tag entstand, die
// jüngsten zuerst; ganz prüft alle, sonst nur die letzten Tage und solche, die gleis_tag fehlen. Der Abdruck summiert die
// Zeilen einzeln: Eine neue Fassung ändert ihn auch dann, wenn ClickHouse sie schon mit der alten zusammengelegt hat und die
// Zahl der Zeilen gleich blieb. Das Zusammenlegen allein ändert ihn auch, dann entsteht der Tag einmal umsonst neu.
func (c *ClickHouse) gleisStaende(ctx context.Context, ganz bool) ([]gleisStand, error) {
	wo := ""
	if !ganz {
		wo = fmt.Sprintf(" WHERE betriebstag >= today() - %d OR betriebstag IN (SELECT betriebstag FROM iris_plan GROUP BY betriebstag HAVING betriebstag NOT IN (SELECT tag FROM gleis_tag))", gleiseLebend)
	}
	rows, err := c.conn.Query(ctx, abfrageGleistageStand, `SELECT tag, sum(p) AS plan, sum(a) AS aenderung FROM (
  SELECT betriebstag AS tag, sum(cityHash64(eva, iris_id, abgerufen, gleis_an, gleis_ab, ifNull(toUnixTimestamp64Milli(coalesce(soll_ab, soll_an)), 0))) AS p, toUInt64(0) AS a, toUInt64(0) AS gp, toUInt64(0) AS ga FROM iris_plan`+wo+` GROUP BY tag
  UNION ALL SELECT betriebstag, 0, sum(cityHash64(eva, iris_id, abgerufen, ist_gleis)), 0, 0 FROM iris_aenderung`+wo+` GROUP BY betriebstag
  UNION ALL SELECT tag, 0, 0, any(plan_abdruck), any(aenderung_abdruck) FROM gleis_tag`+map[bool]string{false: fmt.Sprintf(" WHERE tag >= today() - %d", gleiseLebend)}[ganz]+` GROUP BY tag)
GROUP BY tag HAVING plan != sum(gp) OR (plan > 0 AND aenderung != sum(ga)) ORDER BY tag DESC SETTINGS max_threads = 1`)
	if err != nil {
		return nil, fmt.Errorf("Stand der Gleiswechsel je Tag lässt sich nicht lesen: %w", err)
	}
	defer rows.Close()
	var staende []gleisStand
	for rows.Next() {
		var s gleisStand
		if err := rows.Scan(&s.tag, &s.plan, &s.aenderung); err != nil {
			return nil, err
		}
		staende = append(staende, s)
	}
	return staende, rows.Err()
}

// baueGleistag baut einen Tag in gleis_tag neu oder entfernt ihn, wenn IRIS ihn nicht mehr hat. Der Abdruck stammt von vor
// dem Bauen: Kommt währenddessen etwas dazu, passt er beim nächsten Lauf nicht mehr. Die Zeile mit eva 0 steht für den Tag
// selbst, auch wenn kein Halt ein Gleis nennt.
func (c *ClickHouse) baueGleistag(ctx context.Context, zone string, s gleisStand) error {
	d := tagText(s.tag)
	if s.plan == 0 {
		if err := c.conn.Exec(ctx, abfrageGleistageWeg, "ALTER TABLE gleis_tag DROP PARTITION '"+d+"'"); err != nil {
			return fmt.Errorf("Gleiswechsel des %s lassen sich nicht löschen: %w", d, err)
		}
		return nil
	}
	return c.tauschePartition(ctx, abfrageGleistageBau, s.tag, "gleis_tag", fmt.Sprintf("SELECT toDate('%s'), e, h, n, w, %d, %d FROM ("+
		"SELECT eva AS e, if(soll IS NULL, %d, toHour(assumeNotNull(soll), %s)) AS h, count() AS n, countIf(wechsel) AS w FROM %s GROUP BY e, h UNION ALL SELECT 0, %d, 0, 0) SETTINGS max_threads = 1",
		d, s.plan, s.aenderung, GleisOhneStunde, zitiere(zone), GleisHalte("betriebstag = '"+d+"'"), GleisOhneStunde))
}
