package datenbank

import (
	"context"
	"fmt"
)

// RadolanZelleSQL ist derselbe Ausdruck für ClickHouse (Spalten lat und lon in Grad); er liefert die Zelle als Zahl,
// außerhalb des Rasters einen Wert, den keine Zelle hat. Abfragen verbinden damit Halte und umwelt_punkt (ort ist die
// Zelle als Text). Gleich gerechnet wie umwelt.RadolanZelle.
const RadolanZelleSQL = `if(` +
	`(6370.04 * (1 + sin(radians(60))) / (1 + sin(radians(lat))) * cos(radians(lat)) * sin(radians(lon - 10)) + 523.4622) BETWEEN 0 AND 899.999 AND ` +
	`(-6370.04 * (1 + sin(radians(60))) / (1 + sin(radians(lat))) * cos(radians(lat)) * cos(radians(lon - 10)) + 4658.6447) BETWEEN 0 AND 899.999, ` +
	`toUInt32(floor(-6370.04 * (1 + sin(radians(60))) / (1 + sin(radians(lat))) * cos(radians(lat)) * cos(radians(lon - 10)) + 4658.6447)) * 900 + ` +
	`toUInt32(floor(6370.04 * (1 + sin(radians(60))) / (1 + sin(radians(lat))) * cos(radians(lat)) * sin(radians(lon - 10)) + 523.4622)), 4294967295)`

var abfrageRadolanZellen = Benenne("umwelt_radolan_zellen")

// RadolanZellen liefert die RADOLAN-Zellen, in denen in den letzten tage Tagen ein Halt der Fakten lag.
func (c *ClickHouse) RadolanZellen(ctx context.Context, tage int) (map[int]struct{}, error) {
	z, err := c.radolanZellen(ctx, "SELECT DISTINCT round(lat, 4) AS lat, round(lon, 4) AS lon FROM ankunft_bahnhof WHERE tag >= today() - ?", tage)
	if err != nil || len(z) > 0 {
		return z, err
	}
	return c.radolanZellen(ctx, "SELECT DISTINCT round(lat, 4) AS lat, round(lon, 4) AS lon FROM gtfs_haltestelle")
}

func (c *ClickHouse) radolanZellen(ctx context.Context, orte string, werte ...any) (map[int]struct{}, error) {
	rows, err := c.conn.Query(ctx, abfrageRadolanZellen, "SELECT DISTINCT toUInt32("+RadolanZelleSQL+") FROM ("+orte+") SETTINGS max_threads = 2", werte...)
	if err != nil {
		return nil, fmt.Errorf("Rasterzellen mit Halt lassen sich nicht lesen: %w", err)
	}
	defer rows.Close()
	z := map[int]struct{}{}
	for rows.Next() {
		var n uint32
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		if n < 900*900 {
			z[int(n)] = struct{}{}
		}
	}
	return z, rows.Err()
}
