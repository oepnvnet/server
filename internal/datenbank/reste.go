package datenbank

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Ein Bündel des Verarbeiters geht Tabelle für Tabelle hinaus, die Stelle in den Rohdaten zuletzt. Endet er dazwischen, stehen Zeilen
// da, die er nach dem Neustart noch einmal schreibt. In den Tabellen mit ReplacingMergeTree fallen sie beim Zusammenführen weg, in
// denen mit MergeTree blieben sie doppelt. Darum sieht er nach jedem Start nach, ob es Zeilen nach seiner Stelle gibt (Reste), und
// schreibt so weit nur, was noch fehlt (SchreibeNeue). Danach kostet es nichts mehr.
//
// Eine Antwort darf dieselbe Zeile mehrmals bringen, etwa einen Halt mit 60, 120 und wieder 60 Sekunden, alle mit derselben Abrufzeit.
// Fehlt danach die dritte, ändert das manche Auswertung: Die Ausfälle der Aufzüge und die freien Leihräder nehmen bei gleicher Abrufzeit
// die letzte Zeile, und die Änderungen je Stunde zählen alle. (Die Zeitleiste und damit Fakten und Statistik nicht: Sie ordnet Angaben
// derselben Zeit nach ihrem Wert, die größte Verspätung gilt.) Darum zählt der Vergleich mit: Er ergänzt eine Zeile so oft, wie die
// Antwort sie bringt.
//
// Eine Antwort erkennt der Vergleich an Quelle und Abrufzeit. Bekämen zwei Antworten einer Quelle dieselbe Millisekunde und endete der
// Verarbeiter genau zwischen ihnen, hielte er gleiche Zeilen der zweiten für schon geschrieben. Der Sammler fragt je Quelle eine Adresse
// nach der anderen und nimmt die Zeit nach jeder Antwort neu, darum kommt das praktisch nicht vor.

var (
	abfrageReste    = Benenne("reste_suchen")
	abfrageNurNeues = Benenne("nur_neues_schreiben")
)

// Reste sagt, wo nach einem Abbruch schon Zeilen einer Quelle stehen können.
type Reste struct {
	Bis  time.Time // Abrufzeit der jüngsten; Nullzeit: keine
	Seit time.Time // sie stehen in Teilen, die ClickHouse seither schrieb
}

// spielraumTeile: So weit vor der letzten Stelle sucht Reste noch nach Teilen. Bricht ein Verarbeiter ab, holt der nächste einen Teil
// nach und bricht wieder ab, sind die Reste des ersten älter als die Stelle des zweiten. Lag mehr als ein Tag dazwischen, bleiben sie
// doppelt.
const spielraumTeile = 24 * time.Hour

// nebenAlter: So lange nach ihrem Entstehen gilt eine Vergleichstabelle als liegen geblieben; ein Vergleich dauert Sekunden.
var nebenAlter = time.Hour

const nebenName = "_neustart_"

// nebenMuster ist der ganze Name einer Vergleichstabelle, wie SchreibeNeue ihn vergibt.
var nebenMuster = regexp.MustCompile("^([a-z_]+)" + nebenName + "[0-9a-f]{16}$")

// BehaeltAlles meldet, ob eine Tabelle gleiche Zeilen mehrfach behält und ihre Abrufzeit nennt.
func BehaeltAlles(tabelle string) bool {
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

// raeumeVergleicheAuf löscht Vergleichstabellen, die ein beendeter Verarbeiter liegen ließ, und nur die: Eine von Hand angelegte
// Tabelle mit ähnlichem Namen bleibt. Sie stören niemanden, darum hält ein Fehler
// nichts auf.
func (c *ClickHouse) raeumeVergleicheAuf(ctx context.Context) {
	namen, err := c.texte(ctx, abfrageReste, fmt.Sprintf("SELECT name FROM system.tables WHERE database = currentDatabase() AND name LIKE '%%\\_neustart\\_%%' AND metadata_modification_time <= now() - %d", int(nebenAlter.Seconds())))
	for _, n := range namen {
		if m := nebenMuster.FindStringSubmatch(n); m != nil && BehaeltAlles(m[1]) {
			err = errors.Join(err, c.conn.Exec(ctx, abfrageReste, "DROP TABLE IF EXISTS "+n+" SYNC"))
		}
	}
	if err != nil {
		slog.Warn("Liegen gebliebene Vergleichstabellen nicht gelöscht; der nächste Start versucht es wieder", "fehler", err)
	}
}

// Reste sucht Zeilen von quelle ab der letzten gemerkten Stelle. ordner ist der Name, unter dem die Stelle steht, format das der Quelle.
func (c *ClickHouse) Reste(ctx context.Context, ordner, quelle, format string) (Reste, error) {
	c.vergleicheEinmal.Do(func() { c.raeumeVergleicheAuf(ctx) })
	var letzte, aktualisiert int64
	if err := c.conn.QueryRow(ctx, abfrageReste, "SELECT toUnixTimestamp64Milli(argMax(letzte_zeit, aktualisiert)), toInt64(toUnixTimestamp(max(aktualisiert))) FROM verarbeitung_stand WHERE quelle = ?", ordner).Scan(&letzte, &aktualisiert); err != nil {
		return Reste{}, fmt.Errorf("Letzte Stelle von %s lässt sich nicht lesen: %w", ordner, err)
	}
	r := Reste{Seit: time.Unix(aktualisiert, 0)}
	var teile []string
	for _, t := range rohTabellen {
		if !slices.Contains(Spalten[t], "quelle") && format != "iris" {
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
// Zeilen gehören zu einer Quelle. wievielte nennt zu jeder Zeile, zum wievielten Mal ihre Antwort sie bringt, ab 1: Steht sie weniger oft
// da, kommt sie dazu.
func (c *ClickHouse) SchreibeNeue(ctx context.Context, tabelle string, zeilen [][]any, wievielte []uint32, seit time.Time) (schonDa uint64, err error) {
	if len(zeilen) == 0 || !BehaeltAlles(tabelle) {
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
	fehler := func(err error) error {
		return fmt.Errorf("Zeilen für %s lassen sich nicht mit den vorhandenen vergleichen: %w", tabelle, err)
	}
	// Jeder Vergleich hat seine eigene Tabelle: Eine Quelle und ihr Nachtrag schreiben vielleicht zugleich
	neben := fmt.Sprintf("%s%s%016x", tabelle, nebenName, rand.Uint64())
	if err := c.conn.Exec(ctx, abfrageNurNeues, "CREATE TABLE "+neben+" AS "+tabelle+" ENGINE = MergeTree ORDER BY tuple()"); err != nil {
		return 0, fehler(err)
	}
	defer func() { // auch wenn der Verarbeiter gerade endet
		ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer stop()
		if weg := c.conn.Exec(ctx, abfrageNurNeues, "DROP TABLE IF EXISTS "+neben+" SYNC"); weg != nil {
			slog.Warn("Vergleichstabelle nicht gelöscht; ein späterer Start räumt sie weg", "tabelle", neben, "fehler", weg)
		}
	}()
	if err := c.conn.Exec(ctx, abfrageNurNeues, "ALTER TABLE "+neben+" ADD COLUMN wievielte UInt32"); err != nil {
		return 0, fehler(err)
	}
	s := strings.Join(spalten, ", ")
	b, err := c.conn.roh.PrepareBatch(ctx, "INSERT INTO "+neben+" ("+s+", wievielte)")
	if err != nil {
		return 0, fehler(err)
	}
	for i, z := range zeilen {
		if err := b.Append(append(slices.Clone(z), wievielte[i])...); err != nil {
			b.Abort()
			return 0, fmt.Errorf("Zeile %d für %s passt nicht zum Schema: %w", i, tabelle, err)
		}
	}
	if err := b.Send(); err != nil {
		return 0, fehler(err)
	}
	// ClickHouse vergleicht selbst: So sind die Typen auf beiden Seiten dieselben. Als Text, weil ein Hash über NULL keiner ist
	abdruck := "cityHash64(toString(tuple(" + s + ")))"
	mit := " FROM (SELECT *, " + abdruck + " AS _h FROM " + neben + ") AS x LEFT JOIN (SELECT " + abdruck + " AS _h, count() AS _da" + da + " GROUP BY _h) AS y ON y._h = x._h"
	if err := c.conn.QueryRow(ctx, abfrageNurNeues, "SELECT countIf(wievielte <= _da)"+mit).Scan(&schonDa); err != nil {
		return 0, fehler(err)
	}
	if schonDa == uint64(len(zeilen)) {
		return schonDa, nil
	}
	if err := c.conn.Exec(ctx, abfrageNurNeues, "INSERT INTO "+tabelle+" ("+s+") SELECT "+s+mit+" WHERE wievielte > _da SETTINGS max_threads = 1"); err != nil { // ein Kern hält die Reihenfolge
		return 0, fehler(err)
	}
	return schonDa, nil
}
