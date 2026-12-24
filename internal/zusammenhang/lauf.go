package zusammenhang

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
)

// DB liest und schreibt ClickHouse (*datenbank.ClickHouse).
type DB interface {
	Schreibe(ctx context.Context, tabelle string, zeilen [][]any) error
	Loesche(ctx context.Context, tabelle, bedingung string, werte ...any) error
	Zeilen(ctx context.Context, a *datenbank.Abfrage, sql string, werte ...any) (driver.Rows, error)
}

var (
	abfrageOffen     = datenbank.Benenne("zusammenhaenge_offen")
	abfrageMessnetz  = datenbank.Benenne("zusammenhaenge_messnetz")
	abfrageTag       = datenbank.Benenne("zusammenhaenge_tag")
	abfrageTageswert = datenbank.Benenne("zusammenhaenge_tageswerte")
	abfrageQuellen   = datenbank.Benenne("zusammenhaenge_quellen")
	abfrageVorhanden = datenbank.Benenne("zusammenhaenge_vorhanden")
	abfrageStand     = datenbank.Benenne("zusammenhaenge_stand")
)

// Alle Abfragen laufen neben der öffentlichen Seite.
const sparsam = " SETTINGS max_threads = 2, max_memory_usage = 1500000000, priority = 10"

// Vergleich ist ein Anteil später Halte mit und ohne Ereignis: Prozent, der Unterschied in Prozentpunkten mit dem Bereich, in
// dem er mit 95 % Sicherheit liegt.
type Vergleich struct {
	Mit            float64 `json:"mit"`
	Ohne           float64 `json:"ohne"`
	Unterschied    float64 `json:"unterschied"`
	Von            float64 `json:"von"`
	Bis            float64 `json:"bis"`
	Tage           int     `json:"tage"`
	Vergleichstage int     `json:"vergleichstage"`
}

// Teilwert ist ein Stück einer Aussage: Stärke des Regens (Stufe), Stunde vor oder nach dem Anstoß, Entfernung zum Stadion in
// km (ab), Tageszeit (ab Uhr, drei Stunden).
type Teilwert struct {
	Name string `json:"name,omitempty"`
	Wert int    `json:"wert"`
	Vergleich
}

// Quelle ist die Namensnennung, die eine Seite mit der Aussage zeigen muss.
type Quelle struct {
	Name        string `json:"name"`
	Lizenz      string `json:"lizenz"`
	Bedingungen string `json:"bedingungen,omitempty"`
}

// Aussage ist ein Unterschied, der alle Regeln erfüllt.
type Aussage struct {
	Frage string `json:"frage"` // regen, sturm, frost, schnee, spiel, ferien, feiertag
	Art   string `json:"art"`   // bus, stadtbahn, sbahn, zug
	Vergleich
	Grundlage string                `json:"grundlage"` // womit verglichen wird
	Haelften  []Vergleich           `json:"haelften"`  // früher gefunden, später bestätigt
	Teile     map[string][]Teilwert `json:"teile,omitempty"`
	Quellen   []Quelle              `json:"quellen"`
}

// Antwort ist der Inhalt von GET /muster/zusammenhaenge.
type Antwort struct {
	Stand       time.Time `json:"stand"`
	Von         string    `json:"von"`
	Bis         string    `json:"bis"`
	ToleranzMin int       `json:"toleranz_min"` // später als so viele Minuten zählt als zu spät
	Aussagen    []Aussage `json:"aussagen"`
}

// Lauf rechnet im Verarbeiter: Tageswerte für jeden abgeschlossenen Tag, dessen Umweltdaten da sind, danach die Aussagen.
type Lauf struct {
	e         einstellungen.Einstellungen
	db        DB
	log       *slog.Logger
	jetzt     func() time.Time
	fragen    []frage
	tol       int64
	netze     map[string]int // Mindestzahl der Stationen je Quelle
	gerechnet bool
}

func NeuerLauf(e einstellungen.Einstellungen, db DB, log *slog.Logger) *Lauf {
	l := &Lauf{e: e, db: db, log: log, jetzt: time.Now, fragen: fragen(), tol: int64(e.Editor.ToleranzVorgabe.D().Seconds()), netze: map[string]int{}}
	for q, n := range messnetze {
		l.netze[q] = n.stationen
	}
	return l
}

// Starte rechnet bis ctx endet; im Abstand umwelt.takt prüft es, ob ein Tag dazugekommen ist (in der Regel einmal am Tag).
func (l *Lauf) Starte(ctx context.Context) {
	for ctx.Err() == nil {
		if err := l.Runde(ctx); err != nil && ctx.Err() == nil {
			l.log.Error("Zusammenhänge nicht gerechnet; nächster Versuch nach umwelt.takt", "fehler", err)
		}
		t := time.NewTimer(l.e.Umwelt.Takt.D())
		select {
		case <-ctx.Done():
		case <-t.C:
		}
		t.Stop()
	}
}

// Runde holt fehlende Tage nach und rechnet die Aussagen neu, wenn sich etwas geändert hat.
func (l *Lauf) Runde(ctx context.Context) error {
	beginn, neu := l.jetzt(), 0
	for _, f := range l.fragen {
		tage, err := l.offen(ctx, f)
		if err != nil {
			return err
		}
		var da map[time.Time]bool
		if len(tage) > 0 {
			if da, err = l.vorhanden(ctx, f); err != nil {
				return err
			}
		}
		for _, t := range tage {
			if err := l.rechneTag(ctx, f, t.tag, t.fakten, da[t.tag]); err != nil {
				return err
			}
			neu++
		}
	}
	if neu == 0 && l.gerechnet {
		return nil
	}
	a, verworfen, err := l.aussagen(ctx)
	if err != nil {
		return err
	}
	inhalt, err := json.Marshal(a)
	if err != nil {
		return err
	}
	gruende, err := json.Marshal(verworfen)
	if err != nil {
		return err
	}
	if err := l.db.Schreibe(ctx, "zusammenhang_aussage", [][]any{{a.Stand, string(inhalt), string(gruende)}}); err != nil {
		return err
	}
	l.gerechnet = true
	l.log.Info("Zusammenhänge gerechnet", "tage_neu", neu, "aussagen", len(a.Aussagen), "verworfen", verworfen, "sekunden", int(l.jetzt().Sub(beginn).Seconds()))
	return nil
}

func (l *Lauf) fassung(f frage) uint32 { return f.fassung*100_000 + uint32(l.tol) }

type offenerTag struct{ tag, fakten time.Time }

// offen liefert die abgeschlossenen Tage, die für f fehlen oder deren Fakten seitdem neu geschrieben wurden, sobald die
// Umweltdaten des Tages vollständig sind.
func (l *Lauf) offen(ctx context.Context, f frage) ([]offenerTag, error) {
	rows, err := l.db.Zeilen(ctx, abfrageOffen, "SELECT a.tag, a.geschrieben FROM (SELECT tag, geschrieben FROM ankunft_lauf FINAL WHERE abgeschlossen = 1 AND tag >= toDate(?)) AS a"+
		" LEFT JOIN (SELECT tag, fakten FROM zusammenhang_lauf FINAL WHERE frage = ? AND fassung = ?) AS z ON z.tag = a.tag WHERE z.fakten != a.geschrieben ORDER BY a.tag",
		l.e.Umwelt.Ab, f.name, l.fassung(f))
	if err != nil {
		return nil, fmt.Errorf("Offene Tage lassen sich nicht lesen: %w", err)
	}
	defer rows.Close()
	var tage []offenerTag
	for rows.Next() {
		var t offenerTag
		if err := rows.Scan(&t.tag, &t.fakten); err != nil {
			return nil, err
		}
		tage = append(tage, t)
	}
	if err := rows.Err(); err != nil || len(tage) == 0 {
		return nil, err
	}
	bereit, err := l.bereit(ctx, f, tage[0].tag)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(tage, func(t offenerTag) bool { return !bereit(t.tag) }), nil
}

// bereit sagt je Tag ab von, ob die Umweltdaten der Frage da sind.
func (l *Lauf) bereit(ctx context.Context, f frage, von time.Time) (func(time.Time) bool, error) {
	zaehle := func(sql string, werte ...any) (map[string]uint64, error) {
		rows, err := l.db.Zeilen(ctx, abfrageMessnetz, sql+sparsam, werte...)
		if err != nil {
			return nil, fmt.Errorf("Umweltdaten der Frage %s lassen sich nicht zählen: %w", f.name, err)
		}
		defer rows.Close()
		m := map[string]uint64{}
		for rows.Next() {
			var k string
			var n uint64
			if err := rows.Scan(&k, &n); err != nil {
				return nil, err
			}
			m[k] = n
		}
		return m, rows.Err()
	}
	var pruefe []func(time.Time) bool
	for _, q := range f.quellen {
		n, ok := messnetze[q]
		if !ok {
			continue
		}
		bezug, err := zaehle("SELECT quelle, count() FROM umwelt_bezug WHERE quelle = ? GROUP BY quelle", q)
		if err != nil {
			return nil, err
		}
		orte, err := zaehle("SELECT toString(toDate(zeit)), uniqExact(ort) FROM umwelt_punkt WHERE quelle = ? AND groesse = ? AND zeit >= toDateTime(toDate(?), 'UTC') GROUP BY 1", q, n.groesse, von.Format(time.DateOnly))
		if err != nil {
			return nil, err
		}
		pruefe = append(pruefe, func(t time.Time) bool {
			genug := func(t time.Time) bool { return orte[t.Format(time.DateOnly)] >= uint64(l.netze[q]) }
			// die Nacht danach gehört zum Betriebstag; Schnee gibt es einmal am Tag
			return bezug[q] > 0 && genug(t) && (q == "dwd_schnee" || genug(t.AddDate(0, 0, 1)))
		})
	}
	if slices.Contains(f.quellen, "openligadb") {
		spiele, err := zaehle("SELECT 'spiele', count() FROM umwelt_ereignis WHERE quelle = 'openligadb' AND art = 'spiel' AND beginn >= toDateTime(toDate(?), 'UTC')", von.Format(time.DateOnly))
		if err != nil {
			return nil, err
		}
		pruefe = append(pruefe, func(time.Time) bool { return spiele["spiele"] > 0 })
	}
	return func(t time.Time) bool {
		for _, p := range pruefe {
			if !p(t) {
				return false
			}
		}
		return true
	}, nil
}

// vorhanden liefert die Tage, von denen schon Zeilen da sind: Reste eines Abbruchs oder einer älteren Rechnung.
func (l *Lauf) vorhanden(ctx context.Context, f frage) (map[time.Time]bool, error) {
	rows, err := l.db.Zeilen(ctx, abfrageVorhanden, "SELECT DISTINCT tag FROM zusammenhang_tag WHERE frage = ?", f.name)
	if err != nil {
		return nil, fmt.Errorf("Tageswerte der Frage %s lassen sich nicht lesen: %w", f.name, err)
	}
	defer rows.Close()
	m := map[time.Time]bool{}
	for rows.Next() {
		var t time.Time
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		m[t] = true
	}
	return m, rows.Err()
}

// rechneTag schreibt die Tageswerte einer Frage für einen Tag; ersetze: vorher die alten Zeilen löschen.
func (l *Lauf) rechneTag(ctx context.Context, f frage, tag, fakten time.Time, ersetze bool) error {
	t := tag.Format(time.DateOnly)
	rows, err := l.db.Zeilen(ctx, abfrageTag, f.sql+sparsam, clickhouse.Named("tag", t), clickhouse.Named("tol", l.tol))
	if err != nil {
		return fmt.Errorf("Frage %s am %s: %w", f.name, t, err)
	}
	defer rows.Close()
	var zeilen [][]any
	for rows.Next() {
		var ort, art string
		var band, tagart, teil uint8
		var alle, echt, gefahren, spaet uint32
		var stationen uint16
		if err := rows.Scan(&ort, &art, &band, &tagart, &teil, &alle, &echt, &gefahren, &spaet, &stationen); err != nil {
			return err
		}
		zeilen = append(zeilen, []any{f.name, art, ort, band, tagart, tag, teil, alle, echt, gefahren, spaet, stationen})
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("Frage %s am %s: %w", f.name, t, err)
	}
	if ersetze {
		if err := l.db.Loesche(ctx, "zusammenhang_tag", "frage = ? AND tag = toDate(?)", f.name, t); err != nil {
			return err
		}
	}
	if err := l.db.Schreibe(ctx, "zusammenhang_tag", zeilen); err != nil {
		return err
	}
	return l.db.Schreibe(ctx, "zusammenhang_lauf", [][]any{{f.name, tag, l.fassung(f), fakten, l.jetzt().UTC().Truncate(time.Second)}})
}

var arten = []string{"bus", "stadtbahn", "sbahn", "zug"}

// aussagen prüft jede Frage je Verkehrsmittel. verworfen nennt je Frage und Verkehrsmittel den Grund.
func (l *Lauf) aussagen(ctx context.Context) (Antwort, map[string]string, error) {
	a := Antwort{Stand: l.jetzt().UTC().Truncate(time.Second), ToleranzMin: int(l.tol / 60), Aussagen: []Aussage{}}
	verworfen := map[string]string{}
	quellen, err := l.quellen(ctx)
	if err != nil {
		return a, nil, err
	}
	type fall struct {
		f     frage
		art   string
		p     pruefung
		teile map[string][]Teilwert
	}
	var faelle []*fall
	var p []float64
	var test []*fall
	for _, f := range l.fragen {
		for _, art := range arten {
			x := &fall{f: f, art: art}
			tage, teile, err := l.pruefe(ctx, f, art, &x.p)
			if err != nil {
				return a, nil, err
			}
			x.teile = teile
			for _, q := range f.quellen {
				if _, ok := quellen[q]; !ok {
					x.p.nichtOeffentlich = append(x.p.nichtOeffentlich, q)
				}
			}
			if len(tage) > 0 {
				v, b := datum(tage[0]), datum(tage[len(tage)-1])
				if a.Von == "" || v < a.Von {
					a.Von = v
				}
				a.Bis = max(a.Bis, b)
			}
			faelle = append(faelle, x)
			if x.p.genugTage() == "" {
				p, test = append(p, x.p.erste.P), append(test, x)
			}
		}
	}
	for i, ok := range benjaminiHochberg(p, falscherkennung) {
		test[i].p.besteht = ok
	}
	for _, x := range faelle {
		if g := x.p.verworfen(); g != "" {
			verworfen[x.f.name+"/"+x.art] = g
			continue
		}
		s := Aussage{Frage: x.f.name, Art: x.art, Vergleich: vergleich(x.p.ganz), Grundlage: x.f.vergleich,
			Haelften: []Vergleich{vergleich(x.p.erste), vergleich(x.p.zweite)}, Teile: x.teile}
		for _, q := range x.f.quellen {
			if !slices.Contains(s.Quellen, quellen[q]) {
				s.Quellen = append(s.Quellen, quellen[q])
			}
		}
		a.Aussagen = append(a.Aussagen, s)
	}
	return a, verworfen, nil
}

func datum(tag int) string { return time.Unix(int64(tag)*86400, 0).UTC().Format(time.DateOnly) }

func vergleich(s Schaetzung) Vergleich {
	r := func(x float64) float64 { return math.Round(x*10) / 10 }
	return Vergleich{Mit: r(s.Mit), Ohne: r(s.Ohne), Unterschied: r(s.Unterschied), Von: r(s.Von), Bis: r(s.Bis), Tage: s.Ereignistage, Vergleichstage: s.Vergleichstage}
}

// quellen liefert die Namensnennung der Quellen, die eine Seite zeigen darf.
func (l *Lauf) quellen(ctx context.Context) (map[string]Quelle, error) {
	rows, err := l.db.Zeilen(ctx, abfrageQuellen, "SELECT toString(quelle), namensnennung, lizenz, bedingungen FROM umwelt_quelle FINAL WHERE oeffentlich = 1")
	if err != nil {
		return nil, fmt.Errorf("Quellen lassen sich nicht lesen: %w", err)
	}
	defer rows.Close()
	m := map[string]Quelle{}
	for rows.Next() {
		var k string
		var q Quelle
		if err := rows.Scan(&k, &q.Name, &q.Lizenz, &q.Bedingungen); err != nil {
			return nil, err
		}
		m[k] = q
	}
	return m, rows.Err()
}

// lies gibt die Tageswerte einer Frage und eines Verkehrsmittels in der Reihenfolge der Schichten an nimm.
func (l *Lauf) lies(ctx context.Context, f frage, art string, nimm func(zeile)) error {
	rows, err := l.db.Zeilen(ctx, abfrageTageswert, "SELECT toString(ort), band, tagart, tag, teil, alle, echt, halte, spaet, stationen FROM zusammenhang_tag"+
		" WHERE frage = ? AND art = ? ORDER BY ort, band, tagart, tag, teil"+sparsam, f.name, art)
	if err != nil {
		return fmt.Errorf("Tageswerte der Frage %s lassen sich nicht lesen: %w", f.name, err)
	}
	defer rows.Close()
	for rows.Next() {
		var z zeile
		var tag time.Time
		var alle, echt, gefahren, spaet uint32
		if err := rows.Scan(&z.ort, &z.band, &z.tagart, &tag, &z.teil, &alle, &echt, &gefahren, &spaet, &z.stationen); err != nil {
			return err
		}
		z.tag = int(tag.Unix() / 86400)
		z.z = Zaehler{float64(alle), float64(echt), float64(gefahren), float64(spaet)}
		nimm(z)
	}
	return rows.Err()
}

// gehoert sagt, ob die Zeile zum Teil t gehört.
func (t teil) gehoert(z zeile) bool {
	return (t.ort == nil || t.ort(z.ort)) && (t.band == nil || t.band(z.band)) && (z.teil == 0 || t.mit(z))
}

// pruefe rechnet eine Frage für ein Verkehrsmittel: erst die Tage mit Ereignis und die Haltestellen, dann im zweiten Gang die
// Schätzungen über alles, beide Hälften und die Teile.
func (l *Lauf) pruefe(ctx context.Context, f frage, art string, p *pruefung) ([]int, map[string][]Teilwert, error) {
	alleTage, jeTag := map[int]bool{}, map[int]float64{}
	type tagOrt struct {
		tag int
		ort string
	}
	stationen := map[tagOrt]uint16{}
	if err := l.lies(ctx, f, art, func(z zeile) {
		alleTage[z.tag] = true
		if z.teil > 0 && f.haupt.gehoert(z) {
			jeTag[z.tag] += z.z.Halte
			k := tagOrt{z.tag, z.ort}
			stationen[k] = max(stationen[k], z.stationen)
		}
	}); err != nil {
		return nil, nil, err
	}
	var tage []int
	for t := range alleTage {
		tage = append(tage, t)
	}
	slices.Sort(tage)
	ereignistage := zaehlende(jeTag)
	if len(ereignistage) == 0 {
		return tage, nil, nil
	}
	jeTagStationen := map[int]int{}
	for k, n := range stationen {
		jeTagStationen[k.tag] += int(n)
		p.stationen = max(p.stationen, jeTagStationen[k.tag])
	}

	// Hälften nach den Tagen mit Ereignis: Die frühere findet, die spätere bestätigt
	mitte := ereignistage[(len(ereignistage)-1)/2]
	i, _ := slices.BinarySearch(tage, mitte+1)
	saat := uint64(len(f.name))<<8 + uint64(len(art))
	type lauf struct {
		t teil
		r *rechner
	}
	haupt := []lauf{{f.haupt, neuerRechner(tage, f.gruppe, saat)}, {f.haupt, neuerRechner(tage[:i], f.gruppe, saat+1)}, {f.haupt, neuerRechner(tage[i:], f.gruppe, saat+2)}}
	laeufe := slices.Clone(haupt)
	teile := map[string][]*rechner{}
	for name, ts := range f.teile {
		for _, t := range ts {
			r := neuerRechner(tage, f.gruppe, saat+3)
			teile[name] = append(teile[name], r)
			laeufe = append(laeufe, lauf{t, r})
		}
	}
	// Schicht: gleicher Ort, Band, Tagesart und Zeitabschnitt. Die Zeilen kommen nach Tagen sortiert an.
	var offen []zeile
	schliesse := func() {
		if len(offen) == 0 {
			return
		}
		for _, x := range laeufe {
			var zellen []Zelle
			for _, z := range offen {
				if !x.t.gehoert(z) {
					continue
				}
				if n := len(zellen); n == 0 || zellen[n-1].Tag != z.tag {
					zellen = append(zellen, Zelle{Tag: z.tag})
				}
				c := &zellen[len(zellen)-1]
				if z.teil == 0 {
					c.Ohne.plus(z.z)
				} else {
					c.Mit.plus(z.z)
				}
			}
			x.r.schicht(zellen)
		}
		offen = offen[:0]
	}
	gleich := func(a, b zeile) bool {
		return a.ort == b.ort && a.band == b.band && a.tagart == b.tagart && abschnitt(a.tag) == abschnitt(b.tag)
	}
	if err := l.lies(ctx, f, art, func(z zeile) {
		if len(offen) > 0 && !gleich(offen[0], z) {
			schliesse()
		}
		offen = append(offen, z)
	}); err != nil {
		return nil, nil, err
	}
	schliesse()
	p.ganz, p.okG = haupt[0].r.ergebnis()
	p.erste, p.okE = haupt[1].r.ergebnis()
	p.zweite, p.okZ = haupt[2].r.ergebnis()
	aus := map[string][]Teilwert{}
	for name, rs := range teile {
		for i, r := range rs {
			// ein Teil mit zu wenigen Tagen fehlt, statt zu raten
			if s, ok := r.ergebnis(); ok && s.Ereignistage >= minEreignistage && s.Vergleichstage >= minVergleichstage {
				aus[name] = append(aus[name], Teilwert{Name: f.teile[name][i].name, Wert: f.teile[name][i].wert, Vergleich: vergleich(s)})
			}
		}
	}
	return tage, aus, nil
}

// Neueste liest die letzte Antwort; nil, solange keine gerechnet ist.
func Neueste(ctx context.Context, db interface {
	Zeilen(ctx context.Context, a *datenbank.Abfrage, sql string, werte ...any) (driver.Rows, error)
}) (*Antwort, error) {
	rows, err := db.Zeilen(ctx, abfrageStand, "SELECT inhalt FROM zusammenhang_aussage ORDER BY stand DESC LIMIT 1")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, rows.Err()
	}
	var inhalt string
	if err := rows.Scan(&inhalt); err != nil {
		return nil, err
	}
	a := &Antwort{}
	if err := json.NewDecoder(strings.NewReader(inhalt)).Decode(a); err != nil {
		return nil, fmt.Errorf("Zusammenhänge vom %s sind nicht lesbar: %w", strconv.Quote(inhalt[:min(len(inhalt), 40)]), err)
	}
	return a, nil
}
