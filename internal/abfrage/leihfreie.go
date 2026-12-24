package abfrage

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/oepnvnet/server/internal/datenbank"
)

// Freie Leihfahrzeuge im Speicher. gbfs_fahrzeug bekommt nur bei Änderungen eine Zeile: Ein Rad, das tagelang steht, zeigt
// sich nur in einem langen Rückblick (editor.leih_rueckblick). Den liest der Dienst einmal nach dem Start und danach nur die
// neuen Zeilen.

const (
	// leihStumm: Ein Feed, der so lang nichts meldet, ist ausgefallen; seine Fahrzeuge zählen nicht mehr.
	leihStumm = 24 * time.Hour
	// leihScheibe: So viele Zeilen fasst eine Abfrage beim ersten Lesen zusammen. Lime vergibt für jedes Fahrzeug ständig neue
	// Kennungen (300.000 am Tag allein in Frankfurt); 6 Millionen Zeilen am Stück belegten 390 MB.
	leihScheibe = 2_000_000
	// leihUeberlappung: So weit vor dem letzten Stand beginnt das Nachlesen, falls ein Abruf erst halb geschrieben war.
	leihUeberlappung = 2 * time.Minute
)

type leihFrei struct {
	system, typ string
	lat, lon    float64
	station     uint64 // Hash aus System und Station, 0: steht frei
	zeit        time.Time
}

type leihFreie struct {
	freie   map[uint64]leihFrei  // je Hash aus System und Kennung
	bis     map[string]time.Time // je Quelle die jüngste gelesene Zeile; Quellen laufen verschieden weit hinterher
	systeme map[string]time.Time // je System die jüngste Meldung
}

var (
	abfrageLeihSysteme = datenbank.Benenne("karte_leih_systeme")
	abfrageLeihErste   = datenbank.Benenne("karte_leih_erste")
	abfrageLeihNeue    = datenbank.Benenne("karte_leih_neue")
)

const (
	leihHash    = "cityHash64(system, fahrzeug_id)"
	leihIstFrei = "vorhanden = 1 AND reserviert = 0 AND defekt = 0 AND ifNull(lat, 0) != 0"
	// Die Aliasse heißen anders als die Spalten: Eine Bedingung über system träfe sonst das any(system).
	leihSpalten = "SELECT k, toString(qu), toString(sy), toString(s.1), toFloat64(s.2), toFloat64(s.3), s.4, s.5, zuletzt FROM (SELECT " + leihHash + " AS k, any(quelle) AS qu, any(system) AS sy," +
		" argMax((typ, ifNull(lat, 0), ifNull(lon, 0), if(station_id = '', 0, cityHash64(system, station_id)), toUInt8(" + leihIstFrei + ")), abgerufen) AS s, max(abgerufen) AS zuletzt FROM gbfs_fahrzeug WHERE "
)

// leseFreie bringt den Bestand auf den Stand der Tabelle. Aufruf mit gehaltenem d.leih.mu.
func (d *Dienst) leseFreie(ctx context.Context) error {
	ab := d.jetzt().Add(-d.e.LeihRueckblick.D())
	if d.leih.freie == nil {
		if err := d.leseFreieGanz(ctx, ab); err != nil {
			return err
		}
	} else {
		var teile []string
		var par []any
		quellen := slices.Sorted(maps.Keys(d.leih.bis))
		for i, q := range quellen {
			teile = append(teile, fmt.Sprintf("(quelle = @q%d AND abgerufen > toDateTime64(@b%d, 3, 'UTC'))", i, i))
			par = append(par, clickhouse.Named(fmt.Sprintf("q%d", i), q), clickhouse.Named(fmt.Sprintf("b%d", i), d.leih.bis[q].Add(-leihUeberlappung).UTC().Format(zeitFormat)))
		}
		teile = append(teile, "(quelle NOT IN (@quellen) AND abgerufen > toDateTime64(@ab, 3, 'UTC'))")
		par = append(par, clickhouse.Named("quellen", append(quellen, "")), clickhouse.Named("ab", ab.UTC().Format(zeitFormat)))
		if err := d.nimmFreie(ctx, abfrageLeihNeue, &d.leih.leihFreie, leihSpalten+strings.Join(teile, " OR ")+" GROUP BY k)", par...); err != nil {
			return err
		}
	}
	stumm := d.jetzt().Add(-leihStumm)
	for k, x := range d.leih.freie {
		if x.zeit.Before(ab) {
			delete(d.leih.freie, k)
		}
	}
	for s, zuletzt := range d.leih.systeme {
		if zuletzt.Before(stumm) {
			delete(d.leih.systeme, s)
			maps.DeleteFunc(d.leih.freie, func(_ uint64, x leihFrei) bool { return x.system == s })
		}
	}
	return nil
}

// leseFreieGanz liest den ganzen Rückblick, in Scheiben nach System (die Tabelle ist danach geordnet) und bei großen Systemen
// nach der Kennung. Je Scheibe zählt erst, welche Fahrzeuge zuletzt frei waren; nur sie kommen mit allen Angaben.
func (d *Dienst) leseFreieGanz(ctx context.Context, ab time.Time) error {
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageLeihSysteme, "SELECT toString(system), toString(any(quelle)), count(), max(abgerufen) FROM gbfs_fahrzeug WHERE abgerufen > toDateTime64(@ab, 3, 'UTC') GROUP BY system ORDER BY system",
		clickhouse.Named("ab", ab.UTC().Format(zeitFormat)))
	if err != nil {
		return uebersetze(err)
	}
	defer rows.Close()
	neu := leihFreie{freie: map[uint64]leihFrei{}, bis: map[string]time.Time{}, systeme: map[string]time.Time{}}
	type scheibe struct {
		systeme     []string
		zeilen      uint64
		teil, teile uint64
	}
	var scheiben []scheibe
	stumm := d.jetzt().Add(-leihStumm)
	for rows.Next() {
		var system, quelle string
		var n uint64
		var zuletzt time.Time
		if err := rows.Scan(&system, &quelle, &n, &zuletzt); err != nil {
			return uebersetze(err)
		}
		neu.sieh(quelle, system, zuletzt)
		if zuletzt.Before(stumm) {
			continue
		}
		if teile := (n + leihScheibe - 1) / leihScheibe; teile > 1 {
			for i := range teile {
				scheiben = append(scheiben, scheibe{[]string{system}, leihScheibe, i, teile})
			}
			continue
		}
		if l := len(scheiben); l > 0 && scheiben[l-1].zeilen+n <= leihScheibe {
			scheiben[l-1].systeme, scheiben[l-1].zeilen = append(scheiben[l-1].systeme, system), scheiben[l-1].zeilen+n
			continue
		}
		scheiben = append(scheiben, scheibe{[]string{system}, n, 0, 1})
	}
	if err := rows.Err(); err != nil {
		return uebersetze(err)
	}
	for _, s := range scheiben {
		wo := "abgerufen > toDateTime64(@ab, 3, 'UTC') AND system IN (@systeme) AND cityHash64(fahrzeug_id) % @teile = @teil"
		sql := leihSpalten + wo + " AND " + leihHash + " IN (SELECT k FROM (SELECT " + leihHash + " AS k, argMax(toUInt8(" + leihIstFrei + "), abgerufen) AS f FROM gbfs_fahrzeug WHERE " + wo + " GROUP BY k) WHERE f = 1) GROUP BY k)"
		if err := d.nimmFreie(ctx, abfrageLeihErste, &neu, sql, clickhouse.Named("ab", ab.UTC().Format(zeitFormat)), clickhouse.Named("systeme", s.systeme), clickhouse.Named("teil", s.teil), clickhouse.Named("teile", s.teile)); err != nil {
			return err
		}
	}
	d.leih.leihFreie = neu
	return nil
}

// nimmFreie übernimmt je Fahrzeug den jüngsten Stand: freie kommen dazu, alle übrigen fallen weg.
func (d *Dienst) nimmFreie(ctx context.Context, name *datenbank.Abfrage, l *leihFreie, sql string, par ...any) error {
	rows, err := d.l.Zeilen(d.grenzen(ctx), name, sql, par...)
	if err != nil {
		return uebersetze(err)
	}
	defer rows.Close()
	texte := map[string]string{} // wenige Systeme und Typen, viele Fahrzeuge
	einmal := func(s string) string {
		if x, ok := texte[s]; ok {
			return x
		}
		texte[s] = s
		return s
	}
	for rows.Next() {
		var k uint64
		var quelle string
		var frei uint8
		var x leihFrei
		if err := rows.Scan(&k, &quelle, &x.system, &x.typ, &x.lat, &x.lon, &x.station, &frei, &x.zeit); err != nil {
			return uebersetze(err)
		}
		l.sieh(quelle, x.system, x.zeit)
		if frei == 0 {
			delete(l.freie, k)
			continue
		}
		x.system, x.typ = einmal(x.system), einmal(x.typ)
		l.freie[k] = x
	}
	if err := rows.Err(); err != nil {
		return uebersetze(err)
	}
	return nil
}

func (l *leihFreie) sieh(quelle, system string, zeit time.Time) {
	if zeit.After(l.bis[quelle]) {
		l.bis[quelle] = zeit
	}
	if zeit.After(l.systeme[system]) {
		l.systeme[system] = zeit
	}
}
