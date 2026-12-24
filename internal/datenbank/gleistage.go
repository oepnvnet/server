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

// VerdichteGleise baut die Tage in gleis_tag neu, zu denen seit dem letzten Mal Zeilen dazukamen, die jüngsten zuerst, und
// entfernt Tage, die IRIS nicht mehr hat. Eine geschrumpfte Zahl in iris_plan ist nur das Zusammenlegen gleicher Zeilen.
func (c *ClickHouse) VerdichteGleise(ctx context.Context, zone string) (tage []time.Time, err error) {
	rows, err := c.conn.Query(ctx, abfrageGleistageStand, `SELECT tag, sum(p) AS plan, sum(a) AS aenderung FROM (
  SELECT betriebstag AS tag, count() AS p, toUInt64(0) AS a, toUInt64(0) AS gp, toUInt64(0) AS ga FROM iris_plan GROUP BY tag
  UNION ALL SELECT betriebstag, 0, count(), 0, 0 FROM iris_aenderung GROUP BY betriebstag
  UNION ALL SELECT tag, 0, 0, any(plan_zeilen), any(aenderung_zeilen) FROM gleis_tag GROUP BY tag)
GROUP BY tag HAVING plan > sum(gp) OR (plan > 0 AND aenderung != sum(ga)) OR (plan = 0 AND sum(gp) > 0) ORDER BY tag DESC SETTINGS max_threads = 1`)
	if err != nil {
		return nil, fmt.Errorf("Stand der Gleiswechsel je Tag lässt sich nicht lesen: %w", err)
	}
	type stand struct {
		tag             time.Time
		plan, aenderung uint64
	}
	var offen []stand
	for rows.Next() {
		var s stand
		if err := rows.Scan(&s.tag, &s.plan, &s.aenderung); err != nil {
			rows.Close()
			return nil, err
		}
		offen = append(offen, s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, s := range offen {
		d := tagText(s.tag)
		if s.plan == 0 {
			if err := c.conn.Exec(ctx, abfrageGleistageWeg, "ALTER TABLE gleis_tag DROP PARTITION '"+d+"'"); err != nil {
				return tage, fmt.Errorf("Gleiswechsel des %s lassen sich nicht löschen: %w", d, err)
			}
			continue
		}
		auswahl := fmt.Sprintf("SELECT toDate('%s'), eva, if(soll IS NULL, %d, toHour(assumeNotNull(soll), %s)) AS h, count(), countIf(wechsel), %d, %d FROM %s GROUP BY eva, h SETTINGS max_threads = 1",
			d, GleisOhneStunde, zitiere(zone), s.plan, s.aenderung, GleisHalte("betriebstag = '"+d+"'"))
		if err := c.tauschePartition(ctx, abfrageGleistageBau, s.tag, "gleis_tag", auswahl); err != nil {
			return tage, err
		}
		tage = append(tage, s.tag)
	}
	return tage, nil
}
