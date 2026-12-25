package zusammenhang

import (
	"context"
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"math"
	"slices"
	"strings"
	"time"
)

// Ein gerechneter Tag ist nur so gut wie die Umweltdaten, die damals da waren: Nachträge kommen später, der DWD berichtigt
// Werte, Spiele werden verlegt. Darum prüft jede Runde je Tag zweierlei: ob die Daten vollständig sind, und ob ihr
// Fingerabdruck noch der ist, mit dem der Tag gerechnet wurde.

// umweltstand sagt für eine Frage je Tag, wann sich zuletzt etwas geändert hat (billig, für alle Tage auf einmal), und auf
// Nachfrage den Fingerabdruck der Werte und ob sie reichen. bezug ist der Fingerabdruck der Zuordnung von Gemeinden zu
// Stationen, für alle Tage derselbe: Bekommt eine Gemeinde eine andere Station, rechnen sie neu.
type umweltstand struct {
	bezug     uint64
	geaendert func(tag time.Time) time.Time
	stand     func(ctx context.Context, tag time.Time) (fingerabdruck uint64, vollstaendig bool, err error)
}

func (l *Lauf) umwelt(ctx context.Context, f frage, von time.Time) (umweltstand, error) {
	switch {
	case slices.Contains(f.quellen, "openligadb"):
		return l.spielstand(ctx)
	case messnetze[f.quellen[0]].stationen > 0:
		return l.wetterstand(ctx, f, von)
	}
	// der Kalender steckt in den Fakten
	return umweltstand{geaendert: func(time.Time) time.Time { return time.Time{} },
		stand: func(context.Context, time.Time) (uint64, bool, error) { return 0, true, nil }}, nil
}

// Ein Wettertag beginnt zwei Stunden vor Mitternacht UTC (Mitternacht in Deutschland) und reicht bis 6 Uhr UTC des nächsten
// Tags: Die Nacht danach gehört zum Betriebstag. So viele der 192 Werte im Abstand von zehn Minuten muss eine Station
// gemeldet haben, um zu zählen; am Ende eines UTC-Tags fehlen manchmal drei.
const mindestensJeStation = 155

func (l *Lauf) wetterstand(ctx context.Context, f frage, von time.Time) (umweltstand, error) {
	leer := umweltstand{}
	neueste := map[string]time.Time{} // je Tag der neueste Abruf einer der Quellen
	bezug, zuordnung := true, fnv.New64a()
	for _, q := range f.quellen {
		rows, err := l.db.Zeilen(ctx, abfrageMessnetz, "SELECT toString(toDate(zeit)), max(abgerufen) FROM umwelt_punkt WHERE quelle = ? AND groesse = ? AND zeit >= toDateTime(toDate(?), 'UTC') GROUP BY 1"+sparsam,
			q, messnetze[q].groesse, von.Format(time.DateOnly))
		if err != nil {
			return leer, fmt.Errorf("Stand von %s lässt sich nicht lesen: %w", q, err)
		}
		for rows.Next() {
			var tag string
			var t time.Time
			if err := rows.Scan(&tag, &t); err != nil {
				rows.Close()
				return leer, err
			}
			if t.After(neueste[tag]) {
				neueste[tag] = t
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return leer, err
		}
		// Die Zuordnung der Gemeinden muss aus der ganzen Liste der Stationen entstanden sein
		n, h, err := l.zaehle(ctx, "SELECT uniqExact(ort), groupBitXor(cityHash64(ags, ort)) FROM umwelt_bezug FINAL WHERE quelle = ?", q)
		if err != nil {
			return leer, err
		}
		bezug = bezug && n >= uint64(l.netze[q])
		binary.Write(zuordnung, binary.LittleEndian, h)
	}
	return umweltstand{
		bezug: zuordnung.Sum64(),
		geaendert: func(tag time.Time) time.Time {
			var n time.Time
			for i := -1; i <= 1; i++ {
				if t := neueste[tag.AddDate(0, 0, i).Format(time.DateOnly)]; t.After(n) {
					n = t
				}
			}
			return n
		},
		stand: func(ctx context.Context, tag time.Time) (uint64, bool, error) {
			h, genug := fnv.New64a(), bezug
			for _, q := range f.quellen {
				vor, nach, mindestens := 2, 30, mindestensJeStation
				if q == "dwd_schnee" { // ein Wert am Tag
					vor, nach, mindestens = 0, 24, 1
				}
				stationen, summe, err := l.zaehle(ctx, "SELECT countIf(n >= ?), groupBitXor(h) FROM (SELECT ort, count() AS n, groupBitXor(cityHash64(ort, zeit, w)) AS h FROM"+
					" (SELECT ort, zeit, argMax(wert, abgerufen) AS w FROM umwelt_punkt WHERE quelle = ? AND groesse = ? AND zeit >= toDateTime(toDate(?), 'UTC') - INTERVAL ? HOUR AND zeit < toDateTime(toDate(?), 'UTC') + INTERVAL ? HOUR GROUP BY ort, zeit) GROUP BY ort)"+sparsam,
					mindestens, q, messnetze[q].groesse, tag.Format(time.DateOnly), vor, tag.Format(time.DateOnly), nach)
				if err != nil {
					return 0, false, err
				}
				genug = genug && stationen >= uint64(l.netze[q])
				binary.Write(h, binary.LittleEndian, summe)
			}
			return h.Sum64(), genug, nil
		},
	}, nil
}

// zaehle liest eine Zeile mit zwei Zahlen.
func (l *Lauf) zaehle(ctx context.Context, sql string, werte ...any) (a, b uint64, err error) {
	rows, err := l.db.Zeilen(ctx, abfrageMessnetz, sql, werte...)
	if err != nil {
		return 0, 0, fmt.Errorf("Umweltdaten lassen sich nicht zählen: %w", err)
	}
	defer rows.Close()
	if rows.Next() {
		if err := rows.Scan(&a, &b); err != nil {
			return 0, 0, err
		}
	}
	return a, b, rows.Err()
}

// spielOffen: So lange wartet ein Tag darauf, dass OpenLigaDB seine Spiele als beendet nennt. Danach zählt das Stadion an
// diesem Tag weder mit noch ohne Spiel (abgebrochen, oder niemand hat das Ergebnis eingetragen).
const spielOffen = 7 * 24 * time.Hour

// spielstand prüft den Spielplan: alle vier Wettbewerbe mit einer ganzen Saison, die Spiele des Tages beendet. Der
// Fingerabdruck umfasst die Spiele desselben Wochentags im selben Abschnitt, denn sie bestimmen, was womit verglichen wird.
func (l *Lauf) spielstand(ctx context.Context) (umweltstand, error) {
	leer := umweltstand{}
	rows, err := l.db.Zeilen(ctx, abfrageMessnetz, "SELECT liga, saison, uniqExactIf(kennung, abgerufen = neu), max(abgerufen) FROM (SELECT daten['liga'] AS liga, daten['saison'] AS saison, kennung, abgerufen,"+
		" max(abgerufen) OVER (PARTITION BY liga, saison) AS neu FROM umwelt_ereignis WHERE quelle = 'openligadb' AND art = 'spiel') GROUP BY liga, saison")
	if err != nil {
		return leer, fmt.Errorf("Spielpläne lassen sich nicht zählen: %w", err)
	}
	defer rows.Close()
	je := map[string]uint64{} // liga|saison → Spiele im neuesten Abruf
	var neueste time.Time
	for rows.Next() {
		var liga, saison string
		var n uint64
		var t time.Time
		if err := rows.Scan(&liga, &saison, &n, &t); err != nil {
			return leer, err
		}
		je[liga+"|"+saison] = n
		if t.After(neueste) {
			neueste = t
		}
	}
	if err := rows.Err(); err != nil {
		return leer, err
	}
	type spiel struct {
		kennung, stadion string
		lat, lon         float64
		tag              time.Time
		stunde, beendet  uint8
	}
	var spiele []spiel
	sr, err := l.db.Zeilen(ctx, abfrageMessnetz, letzteSpiele+" ORDER BY kennung")
	if err != nil {
		return leer, fmt.Errorf("Spiele lassen sich nicht lesen: %w", err)
	}
	defer sr.Close()
	for sr.Next() {
		var s spiel
		if err := sr.Scan(&s.kennung, &s.stadion, &s.lat, &s.lon, &s.tag, &s.stunde, &s.beendet); err != nil {
			return leer, err
		}
		spiele = append(spiele, s)
	}
	if err := sr.Err(); err != nil {
		return leer, err
	}
	return umweltstand{
		geaendert: func(time.Time) time.Time { return neueste },
		stand: func(_ context.Context, tag time.Time) (uint64, bool, error) {
			saison := tag.Year()
			if tag.Month() < time.July {
				saison--
			}
			for liga, n := range spielplan {
				if je[fmt.Sprintf("%s|%d", liga, saison)] < n {
					return 0, false, nil
				}
			}
			von, bis := abschnittGrenzen(tag)
			var teile []string
			for _, s := range spiele {
				if s.tag.Before(von) || s.tag.After(bis) || s.tag.Weekday() != tag.Weekday() {
					continue
				}
				amTag := s.tag.Equal(tag)
				if amTag && s.beendet == 0 && l.jetzt().Sub(tag) < spielOffen {
					return 0, false, nil
				}
				// ob ein anderes Spiel schon beendet ist, ändert an diesem Tag nichts
				teile = append(teile, fmt.Sprintf("%s|%d|%d|%d|%t", s.stadion, math.Float64bits(s.lat), math.Float64bits(s.lon), s.stunde, amTag && s.beendet == 1), s.tag.Format(time.DateOnly))
			}
			h := fnv.New64a()
			h.Write([]byte(strings.Join(teile, "\n")))
			return h.Sum64(), true, nil
		},
	}, nil
}
