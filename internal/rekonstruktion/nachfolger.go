package rekonstruktion

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/oepnvnet/server/internal/datenbank"
)

// Echtzeit älterer Tage: DELFI veröffentlicht jede Woche einen neuen Fahrplan und vergibt dabei die meisten trip_ids neu.
// Die Auskunft hält nur den neuesten; die Echtzeit eines Tages davor nennt noch die alten IDs. Am 24.12.2026 fand so nur
// ein gutes Drittel der Fahrten des 18.12. ihre Sollfahrt (68.179 von 190.000). Welche Halte zu welchen Zeiten eine Fahrt
// hat, steht über alle Fassungen unter demselben Schlüssel (gtfs_fahrt.inhalt): Darüber findet eine alte Fahrt ihre
// Nachfolgerin, zusammen 94 % (#19).

var (
	abfrageFassungAmTag     = datenbank.Benenne("fassung_am_tag")
	abfrageNachfolgerAlt    = datenbank.Benenne("nachfolger_alt")
	abfrageNachfolgerInhalt = datenbank.Benenne("nachfolger_inhalt")
)

// alteFahrt ist eine Fahrt der alten Fassung, deren trip_id der geladene Fahrplan nicht kennt.
type alteFahrt struct {
	hash, inhalt  uint64 // cityHash64 der trip_id, Schlüssel des Inhalts
	linie, nummer string
}

// ladeNachfolger sucht zu den Fahrten mit Echtzeit am Tag von z, deren trip_id der Fahrplan p nicht kennt, die Fahrten
// in p, und merkt sie in z. Galt an dem Tag schon p oder ist nichts bekannt, geschieht nichts. fassung: so lange nach
// Beginn des Betriebstags muss die alte Fassung vorgelegen haben (wie bei fremden Quellen).
func (q CHQuelle) ladeNachfolger(ctx context.Context, p *Fahrplan, z *Zeitleiste, quelle string, fassung time.Duration) error {
	if z.nachfolgerGeladen {
		return nil
	}
	stichtag := time.Unix(z.Datum.Basis(p.Zone), 0).Add(fassung).UTC()
	damals, err := q.fassungAm(ctx, p.Quelle, stichtag)
	if err != nil {
		return err
	}
	z.nachfolgerGeladen = true
	if damals == "" || damals == p.Version {
		return nil
	}
	// Beide Abfragen rechnen mit Hashes statt mit trip_ids und überlassen das Zuordnen Go: in einer einzigen brauchte
	// ClickHouse am 24.12.2026 über 1,4 GB, so je rund 80 MB.
	const mitEchtzeit = `cityHash64(trip_id) IN (SELECT cityHash64(trip_id) FROM echtzeit_aenderung WHERE quelle = @quelle AND start_datum = @tag
		UNION ALL SELECT cityHash64(trip_id) FROM echtzeit_fahrt_aenderung WHERE quelle = @quelle AND start_datum = @tag)`
	par := []any{clickhouse.Named("plan", p.Quelle), clickhouse.Named("damals", damals), clickhouse.Named("heute", p.Version),
		clickhouse.Named("quelle", quelle), clickhouse.Named("tag", z.Datum.Zeit())}
	fehler := func(err error) error {
		return fmt.Errorf("Nachfolger der Fahrten vom %s lassen sich nicht laden: %w", z.Datum, err)
	}
	rows, err := q.CH.Zeilen(ctx, abfrageNachfolgerAlt, `SELECT a.h, a.inhalt, if(l.short_name != '', l.short_name, l.long_name), a.short_name
		FROM (SELECT cityHash64(trip_id) AS h, inhalt, route_id, short_name FROM gtfs_fahrt WHERE quelle = @plan AND version = @damals AND inhalt != 0 AND `+mitEchtzeit+`) AS a
		LEFT JOIN (SELECT route_id, short_name, long_name FROM gtfs_linie WHERE quelle = @plan AND version = @damals) AS l ON l.route_id = a.route_id`, par...)
	if err != nil {
		return fehler(err)
	}
	var alle []alteFahrt
	for rows.Next() {
		var f alteFahrt
		if err := rows.Scan(&f.hash, &f.inhalt, &f.linie, &f.nummer); err != nil {
			rows.Close()
			return fehler(err)
		}
		if _, ok := p.FahrtNachHash(f.hash); !ok {
			alle = append(alle, f)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(alle) == 0 {
		if err != nil {
			return fehler(err)
		}
		return nil
	}
	gesucht := make(map[uint64]bool, len(alle))
	for _, f := range alle {
		gesucht[f.inhalt] = true
	}
	faehrt := z.faehrtAm(p)
	// Inhalt → Fahrten des Tages im geladenen Fahrplan. Wer schon in der alten Fassung unter derselben ID stand, folgt keiner
	// anderen: Er hat seine eigene Echtzeit, oder es gab an dem Tag keine.
	kandidaten := map[uint64][]int32{}
	if rows, err = q.CH.Zeilen(ctx, abfrageNachfolgerInhalt, `SELECT inhalt, cityHash64(trip_id) FROM gtfs_fahrt WHERE quelle = @plan AND version = @heute
		AND cityHash64(trip_id) NOT IN (SELECT cityHash64(trip_id) FROM gtfs_fahrt WHERE quelle = @plan AND version = @damals) AND inhalt IN
		(SELECT inhalt FROM gtfs_fahrt WHERE quelle = @plan AND version = @damals AND `+mitEchtzeit+`)`, par...); err != nil {
		return fehler(err)
	}
	defer rows.Close()
	for rows.Next() {
		var inhalt, hash uint64
		if err := rows.Scan(&inhalt, &hash); err != nil {
			return fehler(err)
		}
		if f, ok := p.FahrtNachHash(hash); ok && gesucht[inhalt] && faehrt(f) {
			kandidaten[inhalt] = append(kandidaten[inhalt], f)
		}
	}
	if err := rows.Err(); err != nil {
		return fehler(err)
	}
	z.setzeNachfolger(p, alle, kandidaten)
	return nil
}

// fassungAm liefert die Fahrplanfassung, die am Stichtag vorlag; vor der ersten die erste, ohne Fassung leer.
func (q CHQuelle) fassungAm(ctx context.Context, quelle string, stichtag time.Time) (string, error) {
	rows, err := q.CH.Zeilen(ctx, abfrageFassungAmTag, "SELECT version FROM gtfs_version WHERE quelle = @quelle ORDER BY abgerufen <= @tag DESC, if(abgerufen <= @tag, -1, 1) * toUnixTimestamp(abgerufen) LIMIT 1",
		clickhouse.Named("quelle", quelle), clickhouse.Named("tag", stichtag))
	if err != nil {
		return "", fmt.Errorf("Die Fassung von %s am %s lässt sich nicht lesen: %w", quelle, stichtag.Format(time.DateOnly), err)
	}
	defer rows.Close()
	var v string
	if rows.Next() {
		if err := rows.Scan(&v); err != nil {
			return "", err
		}
	}
	return v, rows.Err()
}

// faehrtAm meldet, ob eine Fahrt am Tag von z verkehrt. Auch Fahrten, die der Tag wegen einer gleichen weglässt, zählen: ihre
// Echtzeit gilt für die andere (traeger).
func (z *Zeitleiste) faehrtAm(p *Fahrplan) func(int32) bool {
	heute := p.aktivBits(z.Datum)
	doppelt := map[int32]bool{}
	for _, fs := range p.doppelteAm(z.Datum) {
		for _, f := range fs {
			doppelt[f] = true
		}
	}
	return func(f int32) bool { return heute.hat(f) || doppelt[f] }
}

// setzeNachfolger wählt zu jeder alten Fahrt eine gleichen Inhalts mit demselben Liniennamen, die noch keiner anderen
// folgt; gleiche Fahrtnummer geht vor. Zwei Wagen mit gleichem Inhalt bekommen so zwei Fahrten.
func (z *Zeitleiste) setzeNachfolger(p *Fahrplan, alle []alteFahrt, kandidaten map[uint64][]int32) {
	slices.SortFunc(alle, func(a, b alteFahrt) int { return cmp.Compare(a.hash, b.hash) }) // jede Ladung gleich
	for _, k := range kandidaten {                                                         // nach ID, nicht nach der Stelle im Fahrplan: Die hängt vom Laden ab
		slices.SortFunc(k, func(f, g int32) int { return cmp.Compare(p.Fahrten[f].ID, p.Fahrten[g].ID) })
	}
	vergeben := map[int32]bool{}
	zu := make(map[uint64]int32, len(alle))
	for _, gleicheNummer := range []bool{true, false} {
		for _, alt := range alle {
			if _, ok := zu[alt.hash]; ok {
				continue
			}
			for _, f := range kandidaten[alt.inhalt] {
				if vergeben[f] || gleicheNummer && p.Fahrten[f].Nummer != ZugNummer(alt.nummer) || !gleicheLinie(p.Linien[p.Fahrten[f].Linie].Name, alt.linie) {
					continue
				}
				zu[alt.hash], vergeben[f] = f, true
				break
			}
		}
	}
	z.mu.Lock()
	z.nachfolger = zu
	z.mu.Unlock()
}

// gleicheLinie vergleicht Liniennamen; im geladenen Fahrplan steht vor manchen die Gattung aus IRIS („ICE 19“ für „19“).
func gleicheLinie(neu, alt string) bool {
	return neu == alt || strings.HasSuffix(neu, " "+alt)
}
