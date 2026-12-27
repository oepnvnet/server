package datenbank

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/oepnvnet/server/internal/einstellungen"
)

// ClickHouse ist das Ziel in einer ClickHouse-Datenbank.
type ClickHouse struct {
	conn verbindung

	basisMu       sync.Mutex
	verdichtBasis map[string]uint64 // Zeilen je verdichteter Tabelle und Tag nach dem letzten Zusammenfassen

	bauMu            sync.Mutex                   // hält, wer verdichtete Tabellen schreibt: eine Runde des Faktenschreibers oder ein Tag von FuelleNach
	abbruch          func(anweisung string) error // nur in Tests: bricht vor einer Anweisung an den Fakten ab
	vergleicheEinmal sync.Once                    // raeumeVergleicheAuf
	nachVersucht     map[string]uint64            // nachgefüllte Tage je Tabelle mit dem Abdruck, der herauskommen sollte (unter FuelleNach allein)
}

var (
	abfrageDatenbankAnlegen = Benenne("datenbank_anlegen")
	abfrageSchema           = Benenne("schema")
	abfrageStand            = Benenne("verarbeitung_stand")
	abfrageLoeschen         = Benenne("loeschen")
	abfrageGTFSVersionen    = Benenne("gtfs_versionen")
	abfrageGTFSInhalte      = Benenne("gtfs_inhalte")
)

func optionen(e einstellungen.ClickHouse, passwort, datenbank string) *clickhouse.Options {
	return &clickhouse.Options{
		Addr:        []string{e.Adresse},
		Auth:        clickhouse.Auth{Database: datenbank, Username: e.Benutzer, Password: passwort},
		DialTimeout: e.Zeitlimit.D(),
		ReadTimeout: e.Zeitlimit.D(),
		Compression: &clickhouse.Compression{Method: clickhouse.CompressionLZ4},
	}
}

// Verbinde öffnet die Verbindung, legt Datenbank, Tabellen und Sichten an und prüft sie.
func Verbinde(ctx context.Context, e einstellungen.ClickHouse, passwort string) (*ClickHouse, error) {
	verbindungsfehler := func(err error) error {
		return fmt.Errorf("ClickHouse unter %s ist nicht erreichbar oder lehnt den Zugang ab: %w. Läuft der Container clickhouse? Stimmen clickhouse.benutzer und CLICKHOUSE_PASSWORT?", e.Adresse, err)
	}
	roh, err := clickhouse.Open(optionen(e, passwort, "default"))
	if err != nil {
		return nil, verbindungsfehler(err)
	}
	vor := verbindung{roh}
	if err := roh.Ping(ctx); err != nil {
		vor.Close()
		return nil, verbindungsfehler(err)
	}
	if err := vor.Exec(ctx, abfrageDatenbankAnlegen, "CREATE DATABASE IF NOT EXISTS "+e.Datenbank); err != nil {
		vor.Close()
		return nil, fmt.Errorf("Datenbank %s lässt sich nicht anlegen: %w. Rechte des Benutzers %s prüfen.", e.Datenbank, err, e.Benutzer)
	}
	vor.Close()

	roh, err = clickhouse.Open(optionen(e, passwort, e.Datenbank))
	if err != nil {
		return nil, verbindungsfehler(err)
	}
	conn := verbindung{roh}
	for _, a := range Anweisungen() {
		if err := conn.Exec(ctx, abfrageSchema, a); err != nil {
			conn.Close()
			kopf := strings.SplitN(a, "\n", 2)[0]
			return nil, fmt.Errorf("Schema lässt sich nicht anlegen (%s): %w", kopf, err)
		}
	}
	c := &ClickHouse{conn: conn}
	if err := c.legeAktuelleAn(ctx); err != nil {
		conn.Close()
		return nil, err
	}
	return c, nil
}

func (c *ClickHouse) Schliesse() error { return c.conn.Close() }

func (c *ClickHouse) Schreibe(ctx context.Context, tabelle string, zeilen [][]any) error {
	return c.schreibeNach(ctx, tabelle, tabelle, zeilen)
}

// schreibeNach schreibt Zeilen mit den Spalten von tabelle in ziel, eine Tabelle mit demselben Aufbau.
func (c *ClickHouse) schreibeNach(ctx context.Context, tabelle, ziel string, zeilen [][]any) error {
	spalten, ok := Spalten[tabelle]
	if !ok {
		return fmt.Errorf("Tabelle %s ist unbekannt", tabelle)
	}
	if len(zeilen) == 0 {
		return nil
	}
	kennung := tabelle // Name in den Metriken: vorläufige Zeilen getrennt von den endgültigen
	if ziel != tabelle && tabelle == "ankunft" {
		kennung = Offen(tabelle)
	}
	m := einfuegenFuer(kennung)
	beginn := time.Now()
	b, err := c.conn.roh.PrepareBatch(ctx, "INSERT INTO "+ziel+" ("+strings.Join(spalten, ", ")+")")
	if err != nil {
		return fmt.Errorf("Einfügen in %s lässt sich nicht vorbereiten: %w", tabelle, err)
	}
	for i, z := range zeilen {
		if err := b.Append(z...); err != nil {
			b.Abort()
			return fmt.Errorf("Zeile %d für %s passt nicht zum Schema: %w", i, tabelle, err)
		}
	}
	if err := b.Send(); err != nil {
		return fmt.Errorf("Einfügen in %s fehlgeschlagen: %w", tabelle, err)
	}
	m.dauer.Observe(time.Since(beginn).Seconds())
	m.zeilen.Add(float64(len(zeilen)))
	return nil
}

func (c *ClickHouse) Stand(ctx context.Context, quelle string) (time.Time, uint64, bool, error) {
	var (
		tag time.Time
		nr  uint64
	)
	err := c.conn.QueryRow(ctx, abfrageStand, "SELECT tag, datensatz FROM verarbeitung_stand FINAL WHERE quelle = ?", quelle).Scan(&tag, &nr)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, 0, false, nil
	}
	if err != nil {
		return time.Time{}, 0, false, fmt.Errorf("Verarbeitungsstand von %s lässt sich nicht lesen: %w", quelle, err)
	}
	return tag, nr, true, nil
}

// SetzeStand sichert den Fortschritt einer Quelle: Tag, letzte verarbeitete Datensatznummer und die Zeit dieses
// Datensatzes (letzte, Nullzeit beim Neuaufbau).
func (c *ClickHouse) SetzeStand(ctx context.Context, quelle string, tag time.Time, nr uint64, letzte time.Time) error {
	return c.Schreibe(ctx, "verarbeitung_stand", [][]any{{quelle, tag, nr, time.Now().UTC(), letzte.UTC()}})
}

var abfrageDatenstand = Benenne("datenstand")

// Datenstand liefert je Quelle die Zeit des jüngsten verarbeiteten Datensatzes, so wie der Verarbeiter ihn zuletzt
// gesichert hat. Quellen ohne diese Angabe (Stand vor der Spalte letzte_zeit) fehlen.
func (c *ClickHouse) Datenstand(ctx context.Context) (map[string]time.Time, error) {
	rows, err := c.conn.Query(ctx, abfrageDatenstand, "SELECT quelle, argMax(letzte_zeit, aktualisiert) AS t FROM verarbeitung_stand GROUP BY quelle HAVING t > 0")
	if err != nil {
		return nil, fmt.Errorf("Datenstand je Quelle lässt sich nicht lesen: %w", err)
	}
	defer rows.Close()
	m := map[string]time.Time{}
	for rows.Next() {
		var (
			q string
			t time.Time
		)
		if err := rows.Scan(&q, &t); err != nil {
			return nil, err
		}
		m[q] = t
	}
	return m, rows.Err()
}

// Loesche entfernt Zeilen einer Quelle für einen Neuaufbau. bedingung ist eine SQL-Bedingung
// mit Platzhaltern, werte die zugehörigen Werte.
func (c *ClickHouse) Loesche(ctx context.Context, tabelle, bedingung string, werte ...any) error {
	if _, ok := Spalten[tabelle]; !ok {
		return fmt.Errorf("Tabelle %s ist unbekannt", tabelle)
	}
	if err := c.conn.Exec(ctx, abfrageLoeschen, "DELETE FROM "+tabelle+" WHERE "+bedingung, werte...); err != nil {
		return fmt.Errorf("Löschen in %s fehlgeschlagen: %w", tabelle, err)
	}
	return nil
}

// AlsText liefert das Ergebnis einer Abfrage als Tabelle aus Text (erste Zeile: Spaltennamen),
// für den Messbericht.
func (c *ClickHouse) AlsText(ctx context.Context, a *Abfrage, sql string) ([][]string, error) {
	rows, err := c.conn.Query(ctx, a, sql)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	typen := rows.ColumnTypes()
	kopf := make([]string, len(typen))
	for i, t := range typen {
		kopf[i] = t.Name()
	}
	ergebnis := [][]string{kopf}
	for rows.Next() {
		werte := make([]any, len(typen))
		for i, t := range typen {
			werte[i] = reflect.New(t.ScanType()).Interface()
		}
		if err := rows.Scan(werte...); err != nil {
			return nil, err
		}
		zeile := make([]string, len(werte))
		for i, w := range werte {
			zeile[i] = alsText(reflect.ValueOf(w).Elem().Interface())
		}
		ergebnis = append(ergebnis, zeile)
	}
	return ergebnis, rows.Err()
}

// GTFSVersionen liefert quelle|strom|version aller gespeicherten GTFS-Versionen.
func (c *ClickHouse) GTFSVersionen(ctx context.Context) ([]string, error) {
	rows, err := c.conn.Query(ctx, abfrageGTFSVersionen, "SELECT DISTINCT concat(quelle, '|', strom, '|', version) FROM gtfs_version")
	if err != nil {
		return nil, fmt.Errorf("Bekannte GTFS-Versionen lassen sich nicht lesen: %w", err)
	}
	defer rows.Close()
	var v []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		v = append(v, s)
	}
	return v, rows.Err()
}

// GTFSInhalte liefert die gespeicherten Fahrtinhalte (Hashes) einer GTFS-Quelle.
func (c *ClickHouse) GTFSInhalte(ctx context.Context, quelle string) (map[uint64]struct{}, error) {
	rows, err := c.conn.Query(ctx, abfrageGTFSInhalte, "SELECT DISTINCT inhalt FROM gtfs_fahrtinhalt WHERE quelle = ?", quelle)
	if err != nil {
		return nil, fmt.Errorf("Gespeicherte Fahrtinhalte von %s lassen sich nicht lesen: %w", quelle, err)
	}
	defer rows.Close()
	b := map[uint64]struct{}{}
	for rows.Next() {
		var h uint64
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		b[h] = struct{}{}
	}
	return b, rows.Err()
}

// alsText formatiert einen Wert für Berichte: Daten als JJJJ-MM-TT, Zeitpunkte in UTC ohne Zonenangabe.
func alsText(v any) string {
	switch t := v.(type) {
	case time.Time:
		t = t.UTC()
		if t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 && t.Nanosecond() == 0 {
			return t.Format(time.DateOnly)
		}
		return t.Format("2006-01-02 15:04:05")
	case *time.Time:
		if t == nil {
			return ""
		}
		return alsText(*t)
	}
	return fmt.Sprint(v)
}

// Zeilen führt eine Abfrage aus und liefert die Zeilen zum typisierten Lesen (Auskunft). a benennt die Stelle für
// die Metriken.
func (c *ClickHouse) Zeilen(ctx context.Context, a *Abfrage, sql string, werte ...any) (driver.Rows, error) {
	return c.conn.Query(ctx, a, sql, werte...)
}
