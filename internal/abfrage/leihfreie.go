package abfrage

import (
	"context"
	"math"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/oepnvnet/server/internal/datenbank"
)

// Freie Leihfahrzeuge im Speicher. gbfs_fahrzeug bekommt nur bei Änderungen eine Zeile: Ein Rad, das tagelang steht, zeigt
// sich nur in einem langen Rückblick (editor.leih_rueckblick). Den liest der Dienst einmal nach dem Start und danach nur die
// neuen Zeilen, auch solche mit einer älteren Abrufzeit, die später dazukamen.

const (
	// leihStumm: Ein Feed, der so lang nichts meldet, ist ausgefallen; seine Fahrzeuge zählen nicht mehr.
	leihStumm = 24 * time.Hour
	// leihScheibe: So viele Zeilen fasst eine Abfrage beim ersten Lesen zusammen. Lime vergibt für jedes Fahrzeug ständig neue
	// Kennungen (300.000 am Tag allein in Frankfurt); 6 Millionen Zeilen am Stück belegten 390 MB.
	leihScheibe = 2_000_000
)

type leihFrei struct {
	system, typ string
	lat, lon    float64
	station     uint64 // Hash aus System und Station, 0: steht frei
	zeit        time.Time
}

type leihFreie struct {
	freie   map[uint64]leihFrei  // je Hash aus System und Kennung
	stunden map[int64]leihStunde // je Stunde der Abrufzeit, was davon gelesen ist
	systeme map[string]time.Time // je System die jüngste Meldung
}

// leihStunde fasst die Zeilen einer Stunde zusammen; kommt eine dazu, ändert sich n.
type leihStunde struct{ n, summe uint64 }

// stumm meldet, ob der Feed des Systems seit leihStumm schweigt.
func (l *leihFreie) stumm(system string, jetzt time.Time) bool {
	return l.systeme[system].Before(jetzt.Add(-leihStumm))
}

var (
	abfrageLeihStunden = datenbank.Benenne("karte_leih_stunden")
	abfrageLeihSysteme = datenbank.Benenne("karte_leih_systeme")
	abfrageLeihErste   = datenbank.Benenne("karte_leih_erste")
	abfrageLeihNeue    = datenbank.Benenne("karte_leih_neue")
)

const (
	leihHash    = "cityHash64(system, fahrzeug_id)"
	leihIstFrei = "vorhanden = 1 AND reserviert = 0 AND defekt = 0 AND ifNull(lat, 0) != 0"
	// Die Aliasse heißen anders als die Spalten: Eine Bedingung über system träfe sonst das any(system).
	leihSpalten = "SELECT k, toString(sy), toString(s.1), toFloat64(s.2), toFloat64(s.3), s.4, s.5, zuletzt FROM (SELECT " + leihHash + " AS k, any(system) AS sy," +
		" argMax((typ, ifNull(lat, 0), ifNull(lon, 0), if(station_id = '', 0, cityHash64(system, station_id)), toUInt8(" + leihIstFrei + ")), abgerufen) AS s, max(abgerufen) AS zuletzt FROM gbfs_fahrzeug WHERE "
)

// leseFreie bringt den Bestand auf den Stand der Tabelle. Zeilen kommen nicht immer nach ihrer Abrufzeit an: Der Verarbeiter
// holt eine Lücke nach, oder ein Abruf ist erst halb geschrieben. Welche Stunden neue Zeilen haben, zeigt darum ihre Zahl; ab
// der ersten davon liest er neu. Weil von dort an alle Zeilen dabei sind, gilt je Fahrzeug die jüngste, gleich in welcher
// Reihenfolge sie kamen. Aufruf mit gehaltenem d.leih.mu.
func (d *Dienst) leseFreie(ctx context.Context) error {
	jetzt := d.jetzt()
	ab := jetzt.Add(-d.e.LeihRueckblick.D()).Truncate(time.Hour)
	stunden, err := d.leihStunden(ctx, ab)
	if err != nil {
		return err
	}
	von := int64(math.MaxInt64)
	for h, x := range stunden {
		if d.leih.stunden[h] != x {
			von = min(von, h)
		}
	}
	ganz := d.leih.freie == nil || von < jetzt.Add(-leihStumm).Unix()/3600 // weit zurück lohnt nur alles, in Scheiben
	for h, x := range d.leih.stunden {
		if h >= ab.Unix()/3600 && stunden[h].n < x.n { // Zeilen sind weg, etwa nach einem Neuaufbau
			ganz = true
		}
	}
	switch {
	case ganz:
		if err := d.leseFreieGanz(ctx, ab); err != nil {
			return err
		}
	case von < math.MaxInt64:
		if err := d.nimmFreie(ctx, abfrageLeihNeue, &d.leih.leihFreie, leihSpalten+"abgerufen >= toDateTime64(@von, 3, 'UTC') GROUP BY k)", clickhouse.Named("von", time.Unix(von*3600, 0).UTC().Format(zeitFormat))); err != nil {
			return err
		}
	}
	d.leih.stunden = stunden // gezählt vor dem Lesen: Was seither kam, fällt beim nächsten Mal auf
	for k, x := range d.leih.freie {
		if x.zeit.Before(ab) {
			delete(d.leih.freie, k)
		}
	}
	return nil
}

// leihStunden zählt die Zeilen je Stunde der Abrufzeit (Unix-Stunden).
func (d *Dienst) leihStunden(ctx context.Context, ab time.Time) (map[int64]leihStunde, error) {
	aus := map[int64]leihStunde{}
	return aus, d.zeilen(ctx, abfrageLeihStunden, "SELECT intDiv(toUnixTimestamp64Milli(abgerufen), 3600000) AS h, count(), toUInt64(sum(toUnixTimestamp64Milli(abgerufen))) FROM gbfs_fahrzeug WHERE abgerufen >= toDateTime64(@ab, 3, 'UTC') GROUP BY h",
		[]any{clickhouse.Named("ab", ab.UTC().Format(zeitFormat))}, func(rows driver.Rows) error {
			var h int64
			var x leihStunde
			err := rows.Scan(&h, &x.n, &x.summe)
			aus[h] = x
			return err
		})
}

// leseFreieGanz liest den ganzen Rückblick, in Scheiben nach System (die Tabelle ist danach geordnet) und bei großen Systemen
// nach der Kennung. Je Scheibe zählt erst, welche Fahrzeuge zuletzt frei waren; nur sie kommen mit allen Angaben.
func (d *Dienst) leseFreieGanz(ctx context.Context, ab time.Time) error {
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageLeihSysteme, "SELECT toString(system), count(), max(abgerufen) FROM gbfs_fahrzeug WHERE abgerufen >= toDateTime64(@ab, 3, 'UTC') GROUP BY system ORDER BY system",
		clickhouse.Named("ab", ab.UTC().Format(zeitFormat)))
	if err != nil {
		return uebersetze(err)
	}
	defer rows.Close()
	neu := leihFreie{freie: map[uint64]leihFrei{}, systeme: map[string]time.Time{}}
	type scheibe struct {
		systeme     []string
		zeilen      uint64
		teil, teile uint64
	}
	var scheiben []scheibe
	for rows.Next() {
		var system string
		var n uint64
		var zuletzt time.Time
		if err := rows.Scan(&system, &n, &zuletzt); err != nil {
			return uebersetze(err)
		}
		neu.sieh(system, zuletzt)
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
		wo := "abgerufen >= toDateTime64(@ab, 3, 'UTC') AND system IN (@systeme) AND cityHash64(fahrzeug_id) % @teile = @teil"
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
		var frei uint8
		var x leihFrei
		if err := rows.Scan(&k, &x.system, &x.typ, &x.lat, &x.lon, &x.station, &frei, &x.zeit); err != nil {
			return uebersetze(err)
		}
		l.sieh(x.system, x.zeit)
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

func (l *leihFreie) sieh(system string, zeit time.Time) {
	if zeit.After(l.systeme[system]) {
		l.systeme[system] = zeit
	}
}
