package datenbank

import (
	"context"
	"fmt"
	"time"
)

// Nachfüllen hält ankunft_drittel und gleis_tag auf dem Stand ihrer Quellen, einen Tag nach dem anderen und neben den Runden
// des Faktenschreibers. Es holt Tage nach, die eine neue Tabelle noch nicht kennt, und heilt Tage, die eine ältere Fassung
// ohne diese Tabellen geschrieben oder geschlossen hat.

var (
	abfrageNachfuellenStand = Benenne("nachfuellen_stand")
	abfrageNachfuellenBau   = Benenne("nachfuellen_bauen")
	abfrageNachfuellenOffen = Benenne("nachfuellen_offen")
)

// SummenAbdruck fasst die Zählwerte aller gewählten Zeilen einer verdichteten Tabelle zusammen. Zwei verdichtete Tabellen
// desselben Tages haben denselben Abdruck; weicht er ab, fehlen einer Halte, sie hat welche zu viel oder alte.
const SummenAbdruck = "cityHash64(sum(halte), sum(mit), sum(gefahren), sum(verspaetung_summe), sum(ausfaelle), sumForEach(verteilung))"

// Nachschritt ist ein nachgefüllter Tag.
type Nachschritt struct {
	Tabelle string
	Tag     time.Time
	Dauer   time.Duration
}

// abweichendVomTag liefert die Tage, an denen tabelle andere Summen hat als ankunft_tag (beide endgültig oder beide
// vorläufig), die jüngsten zuerst. ankunft_tag führt jede Fassung seit 0.4 mit.
func (c *ClickHouse) abweichendVomTag(ctx context.Context, tabelle, tagtabelle string) (map[string]uint64, []time.Time, error) {
	rows, err := c.conn.Query(ctx, abfrageNachfuellenStand, "SELECT tag, sumIf(x, soll = 1) AS s, sumIf(x, soll = 0) AS i FROM (SELECT tag, 1 AS soll, "+SummenAbdruck+" AS x FROM "+tagtabelle+" GROUP BY tag"+
		" UNION ALL SELECT tag, 0, "+SummenAbdruck+" FROM "+tabelle+" GROUP BY tag) GROUP BY tag HAVING s != i ORDER BY tag DESC")
	if err != nil {
		return nil, nil, fmt.Errorf("%s lässt sich nicht mit %s vergleichen: %w", tabelle, tagtabelle, err)
	}
	defer rows.Close()
	soll, tage := map[string]uint64{}, []time.Time(nil)
	for rows.Next() {
		var t time.Time
		var s, i uint64
		if err := rows.Scan(&t, &s, &i); err != nil {
			return nil, nil, err
		}
		soll[tagText(t)] = s
		tage = append(tage, t)
	}
	return soll, tage, rows.Err()
}

// FuelleNach baut die Tage neu, deren Inhalt nicht mehr zur Quelle passt: erst ankunft_drittel (endgültige und vorläufige
// Zeilen), dann gleis_tag, die jüngsten zuerst. Immer läuft nur ein Tag, auf einem Kern und nie, während eine Runde des
// Faktenschreibers verdichtet. Nach jedem ruft es nach auf, dort lässt sich warten oder abbrechen. ganz prüft gleis_tag über alle Tage.
func (c *ClickHouse) FuelleNach(ctx context.Context, zone string, ganz bool, nach func(Nachschritt) error) (int, error) {
	n := 0
	schritt := func(tabelle string, tag time.Time, baue func() error) error {
		beginn := time.Now()
		c.bauMu.Lock()
		err := baue()
		c.bauMu.Unlock()
		if err != nil {
			return err
		}
		n++
		return nach(Nachschritt{tabelle, tag, time.Since(beginn)})
	}
	for _, v := range Verdichtungen {
		if !v.Nachfuellen {
			continue
		}
		for _, art := range []func(string) string{func(t string) string { return t }, Offen} {
			c.bauMu.Lock() // zwischen den Runden: Mitten in einer hätte eine Tabelle die neuen Zeilen schon und die andere nicht
			soll, tage, err := c.abweichendVomTag(ctx, art(v.Tabelle), art("ankunft_tag"))
			c.bauMu.Unlock()
			if err != nil {
				return n, err
			}
			for _, tag := range tage {
				// Half das Neubauen schon einmal nicht, liegt es an ankunft_tag; das heilt der Faktenschreiber
				merke, s := art(v.Tabelle)+" "+tagText(tag), soll[tagText(tag)]
				if alt, ok := c.nachVersucht[merke]; ok && alt == s {
					continue
				}
				if err := schritt(art(v.Tabelle), tag, func() error {
					return c.tauscheIn(ctx, abfrageNachfuellenBau, tag, v.Tabelle, art(v.Tabelle), v.auswahl(art("ankunft")+" FINAL WHERE tag = '"+tagText(tag)+"'")+" SETTINGS max_threads = 1")
				}); err != nil {
					return n, err
				}
				if c.nachVersucht == nil {
					c.nachVersucht = map[string]uint64{}
				}
				c.nachVersucht[merke] = s
			}
		}
	}
	staende, err := c.gleisStaende(ctx, ganz)
	if err != nil {
		return n, err
	}
	for _, s := range staende {
		if err := schritt("gleis_tag", s.tag, func() error { return c.baueGleistag(ctx, zone, s) }); err != nil {
			return n, err
		}
	}
	return n, nil
}

// WarteNachgefuellt wartet, bis ankunft_drittel und gleis_tag jeden Tag vor gestern kennen, höchstens so lang. Andere schwere
// Arbeit im Hintergrund beginnt danach; nebeneinander bräuchten beide die zwei Kerne der Datenbank.
func (c *ClickHouse) WarteNachgefuellt(ctx context.Context, hoechstens time.Duration) error {
	ctx, stop := context.WithTimeout(ctx, hoechstens)
	defer stop()
	for {
		var fehlen uint64
		if err := c.conn.QueryRow(ctx, abfrageNachfuellenOffen, "SELECT (SELECT uniqExact(tag) FROM ankunft_tag WHERE tag < today() - 1 AND tag NOT IN (SELECT tag FROM ankunft_drittel))"+
			" + (SELECT uniqExact(betriebstag) FROM iris_plan WHERE betriebstag < today() - 1 AND betriebstag NOT IN (SELECT tag FROM gleis_tag))").Scan(&fehlen); err != nil {
			return err
		}
		if fehlen == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Second):
		}
	}
}
