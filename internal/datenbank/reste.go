package datenbank

import (
	"context"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/cespare/xxhash/v2"
)

// Ein Bündel des Verarbeiters geht Tabelle für Tabelle hinaus, die Stelle in den Rohdaten zuletzt. Endet er dazwischen, stehen Zeilen
// da, die er nach dem Neustart noch einmal schreibt. In den Tabellen mit ReplacingMergeTree fallen sie beim Zusammenführen weg, in
// denen mit MergeTree blieben sie doppelt. Darum sieht er nach jedem Start nach, ob es Zeilen nach seiner Stelle gibt (Reste), und
// schreibt so weit nur, was noch fehlt (SchreibeNeue). Danach kostet es nichts mehr.

var (
	abfrageReste    = Benenne("reste_suchen")
	abfrageNurNeues = Benenne("nur_neues_schreiben")
)

// Reste sagt, wo nach einem Abbruch schon Zeilen einer Quelle stehen können.
type Reste struct {
	Bis  time.Time // Abrufzeit der jüngsten; Nullzeit: keine
	Seit time.Time // sie stehen in Teilen, die ClickHouse seither schrieb
}

// spielraumTeile: um so viel dürfen die Uhren von Verarbeiter und ClickHouse auseinandergehen.
const spielraumTeile = 10 * time.Minute

// behaeltAlles meldet, ob eine Tabelle gleiche Zeilen mehrfach behält und ihre Abrufzeit nennt.
func behaeltAlles(tabelle string) bool {
	return slices.Contains(rohTabellen, tabelle)
}

// rohTabellen sind alle Tabellen des Verarbeiters mit der Engine MergeTree.
var rohTabellen = func() (t []string) {
	for _, a := range Anweisungen() {
		name, ok := strings.CutPrefix(a, "CREATE TABLE IF NOT EXISTS ")
		name, _, _ = strings.Cut(name, " ")
		if ok && strings.Contains(a, "ENGINE = MergeTree") && slices.Contains(Spalten[name], "abgerufen") {
			t = append(t, name)
		}
	}
	return t
}()

// neueTeile beschränkt eine Abfrage auf Teile, die etwas enthalten, was seit seit dazukam. Ein ganzer Durchgang läse sonst monatelange
// Aufzeichnung. Jedes Einfügen bekommt eine höhere Nummer als alle davor, und der Name eines Teils nennt an dritter Stelle seine höchste,
// auch nach dem Zusammenführen. Eine Liste der Namen selbst wäre schon überholt, wenn ClickHouse währenddessen zusammenführt.
func neueTeile(tabelle string, seit time.Time) string {
	return fmt.Sprintf("toUInt64(splitByChar('_', _part)[3]) > (SELECT toUInt64(max(max_block_number)) FROM system.parts WHERE database = currentDatabase() AND table = '%s' AND active AND modification_time < toDateTime(%d))",
		tabelle, max(0, seit.Add(-spielraumTeile).Unix()))
}

// ms schreibt eine Zeit so genau, wie die Spalten sie halten.
func ms(t time.Time) string {
	return fmt.Sprintf("fromUnixTimestamp64Milli(toInt64(%d))", max(0, t.UnixMilli()))
}

// derQuelle beschränkt auf Zeilen einer Quelle; iris_aenderung hat nur eine und nennt sie nicht.
func derQuelle(tabelle, quelle string) string {
	if !slices.Contains(Spalten[tabelle], "quelle") {
		return "1"
	}
	return "quelle = '" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(quelle) + "'"
}

// Reste sucht Zeilen von quelle ab der letzten gemerkten Stelle. ordner ist der Name, unter dem die Stelle steht.
func (c *ClickHouse) Reste(ctx context.Context, ordner, quelle string) (Reste, error) {
	var letzte, aktualisiert int64
	if err := c.conn.QueryRow(ctx, abfrageReste, "SELECT toUnixTimestamp64Milli(argMax(letzte_zeit, aktualisiert)), toInt64(toUnixTimestamp(max(aktualisiert))) FROM verarbeitung_stand WHERE quelle = ?", ordner).Scan(&letzte, &aktualisiert); err != nil {
		return Reste{}, fmt.Errorf("Letzte Stelle von %s lässt sich nicht lesen: %w", ordner, err)
	}
	r := Reste{Seit: time.Unix(aktualisiert, 0)}
	var teile []string
	for _, t := range rohTabellen {
		if !slices.Contains(Spalten[t], "quelle") && quelle != "iris" {
			continue
		}
		teile = append(teile, fmt.Sprintf("SELECT toUnixTimestamp64Milli(toDateTime64(max(abgerufen), 3)) AS t FROM %s WHERE %s AND abgerufen >= %s AND %s", t, derQuelle(t, quelle), ms(time.UnixMilli(letzte)), neueTeile(t, r.Seit)))
	}
	var bis int64
	if err := c.conn.QueryRow(ctx, abfrageReste, "SELECT max(t) FROM ("+strings.Join(teile, " UNION ALL ")+")").Scan(&bis); err != nil {
		return Reste{}, fmt.Errorf("Zeilen von %s nach der letzten Stelle lassen sich nicht suchen: %w", quelle, err)
	}
	if bis > 0 {
		r.Bis = time.UnixMilli(bis)
	}
	return r, nil
}

// SchreibeNeue ist Schreibe ohne die Zeilen, die in Teilen seit seit schon genauso dastehen, und liefert, wie viele das waren. Alle
// Zeilen gehören zu einer Quelle.
func (c *ClickHouse) SchreibeNeue(ctx context.Context, tabelle string, zeilen [][]any, seit time.Time) (schonDa uint64, err error) {
	if len(zeilen) == 0 || !behaeltAlles(tabelle) {
		return 0, c.Schreibe(ctx, tabelle, zeilen)
	}
	spalten := Spalten[tabelle]
	quelle, um := "", slices.Index(spalten, "abgerufen")
	if i := slices.Index(spalten, "quelle"); i >= 0 {
		quelle, _ = zeilen[0][i].(string)
	}
	var von, bis time.Time
	for _, z := range zeilen {
		t, ok := z[um].(time.Time)
		if !ok {
			return 0, fmt.Errorf("Tabelle %s: abgerufen ist %T statt einer Zeit", tabelle, z[um])
		}
		if von.IsZero() || t.Before(von) {
			von = t
		}
		if t.After(bis) {
			bis = t
		}
	}
	da := fmt.Sprintf(" FROM %s WHERE %s AND abgerufen BETWEEN %s AND %s AND %s", tabelle, derQuelle(tabelle, quelle), ms(von), ms(bis), neueTeile(tabelle, seit))
	var n uint64
	if err := c.conn.QueryRow(ctx, abfrageNurNeues, "SELECT count()"+da).Scan(&n); err != nil {
		return 0, fmt.Errorf("Vorhandene Zeilen in %s lassen sich nicht zählen: %w", tabelle, err)
	}
	if n == 0 {
		return 0, c.Schreibe(ctx, tabelle, zeilen)
	}
	// ClickHouse vergleicht selbst: So sind die Typen auf beiden Seiten dieselben. Als Text, weil ein Hash über NULL keiner ist
	s := strings.Join(spalten, ", ")
	abdruck := "cityHash64(toString(tuple(" + s + ")))"
	summe := xxhash.Sum64String(quelle)
	neben := tabelle + "_neustart_" + hex.EncodeToString([]byte{byte(summe >> 24), byte(summe >> 16), byte(summe >> 8), byte(summe)})
	exec := func(sql string) error {
		if err := c.conn.Exec(ctx, abfrageNurNeues, sql); err != nil {
			return fmt.Errorf("Zeilen für %s lassen sich nicht mit den vorhandenen vergleichen: %w", tabelle, err)
		}
		return nil
	}
	if err := exec("CREATE OR REPLACE TABLE " + neben + " AS " + tabelle + " ENGINE = MergeTree ORDER BY tuple()"); err != nil {
		return 0, err
	}
	if err := c.schreibeNach(ctx, tabelle, neben, zeilen); err != nil {
		return 0, err
	}
	if err := c.conn.QueryRow(ctx, abfrageNurNeues, "SELECT count() FROM "+neben+" WHERE "+abdruck+" IN (SELECT "+abdruck+da+")").Scan(&schonDa); err != nil {
		return 0, fmt.Errorf("Zeilen für %s lassen sich nicht mit den vorhandenen vergleichen: %w", tabelle, err)
	}
	if schonDa < uint64(len(zeilen)) {
		if err := exec("INSERT INTO " + tabelle + " (" + s + ") SELECT " + s + " FROM " + neben + " WHERE " + abdruck + " NOT IN (SELECT " + abdruck + da + ")"); err != nil {
			return 0, err
		}
	}
	return schonDa, exec("DROP TABLE " + neben + " SYNC")
}
