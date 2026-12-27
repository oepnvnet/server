package umwelt

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
)

// DB liest und schreibt ClickHouse (*datenbank.ClickHouse).
type DB interface {
	Schreibe(ctx context.Context, tabelle string, zeilen [][]any) error
	Zeilen(ctx context.Context, a *datenbank.Abfrage, sql string, werte ...any) (driver.Rows, error)
	Loesche(ctx context.Context, tabelle, bedingung string, werte ...any) error
}

var (
	abfrageMitten     = datenbank.Benenne("umwelt_gemeindemitten")
	abfrageOrte       = datenbank.Benenne("umwelt_orte")
	abfrageBezug      = datenbank.Benenne("umwelt_bezug")
	abfrageHand       = datenbank.Benenne("umwelt_hand")
	abfrageSonneStand = datenbank.Benenne("umwelt_sonne_stand")
)

// Nicht öffentlich: Gesundheitsdaten zeigt keine Seite, bis der Betreiber das Ergebnis gesehen hat (17.12.2026).
var nichtOeffentlich = map[string]bool{"rki": true}

// Lauf ist der Umweltlauf im Verarbeiter: einmal am Tag Kalender, Tageslicht, Zuordnung der Messorte, Tabellen von
// Hand und die Herkunft der Quellen. Er liest nur ankunft (Mitten der Gemeinden) und umwelt_ort.
type Lauf struct {
	e      einstellungen.Einstellungen
	db     DB
	log    *slog.Logger
	kal    Feiertage
	zone   *time.Location
	jetzt  func() time.Time
	fertig string // Tag der letzten vollständigen Runde
}

func NeuerLauf(e einstellungen.Einstellungen, db DB, log *slog.Logger, kal Feiertage) (*Lauf, error) {
	zone, err := time.LoadLocation(e.Verarbeiter.Zeitzone)
	if err != nil {
		return nil, err
	}
	return &Lauf{e: e, db: db, log: log, kal: kal, zone: zone, jetzt: time.Now}, nil
}

// Starte rechnet bis ctx endet, im Abstand umwelt.takt; jede Runde prüft, ob der Tag schon gerechnet ist.
func (l *Lauf) Starte(ctx context.Context) {
	for ctx.Err() == nil {
		if err := l.Runde(ctx); err != nil && ctx.Err() == nil {
			l.log.Error("Umweltlauf unterbrochen; nächster Versuch nach umwelt.takt", "fehler", err)
		}
		t := time.NewTimer(l.e.Umwelt.Takt.D())
		select {
		case <-ctx.Done():
		case <-t.C:
		}
		t.Stop()
	}
}

// Runde rechnet alles für heute, wenn es noch nicht gerechnet ist.
func (l *Lauf) Runde(ctx context.Context) error {
	jetzt := l.jetzt().In(l.zone)
	heute := time.Date(jetzt.Year(), jetzt.Month(), jetzt.Day(), 0, 0, 0, 0, time.UTC)
	if l.fertig == heute.Format(time.DateOnly) {
		return nil
	}
	ab, err := time.Parse(time.DateOnly, l.e.Umwelt.Ab)
	if err != nil {
		return err
	}
	bis := heute.AddDate(0, 0, l.e.Umwelt.KalenderVorlaufTage)
	geschrieben := sekunde(l.jetzt())
	beginn := time.Now()

	if err := l.db.Schreibe(ctx, "umwelt_quelle", l.quellen(geschrieben)); err != nil {
		return err
	}
	tage, err := Kalender(ctx, l.kal, ab, bis)
	if err != nil {
		return err
	}
	var zk [][]any
	for _, k := range tage {
		zk = append(zk, []any{"kalender", k.Tag, k.Land, k.Merkmal, k.Wert, k.Text, geschrieben})
	}
	if err := l.db.Schreibe(ctx, "umwelt_kalender", zk); err != nil {
		return err
	}
	mitten, err := l.gemeindemitten(ctx)
	if err != nil {
		return err
	}
	nSonne, err := l.sonne(ctx, mitten, ab, bis, geschrieben)
	if err != nil {
		return err
	}
	nBezug, err := l.bezug(ctx, mitten, geschrieben)
	if err != nil {
		return err
	}
	nHand, err := l.hand(ctx, geschrieben)
	if err != nil {
		return err
	}
	zahlen, err := Kreiszahlen(l.e.Umwelt.Tabellen)
	if err != nil {
		return err
	}
	var zp [][]any
	for _, k := range zahlen {
		zp = append(zp, []any{"inkar", k.Merkmal, "kreis", k.Kreis, k.Wert, k.Stand, geschrieben})
	}
	orte, err := Gemeindezahlen(l.e.Umwelt.Tabellen)
	if err != nil {
		return err
	}
	for _, g := range orte {
		zp = append(zp, []any{"osm", g.Merkmal, "gemeinde", g.AGS, g.Wert, g.Stand, geschrieben})
	}
	if err := l.db.Schreibe(ctx, "umwelt_profil", zp); err != nil {
		return err
	}
	l.fertig = heute.Format(time.DateOnly)
	l.log.Info("Umweltlauf fertig", "kalender", len(zk), "gemeinden", len(mitten), "sonne", nSonne, "bezug", nBezug, "hand", nHand, "profil", len(zp),
		"sekunden", int(time.Since(beginn).Seconds()))
	return nil
}

func sekunde(t time.Time) time.Time { return t.UTC().Truncate(time.Second) }

func (l *Lauf) quellen(geschrieben time.Time) [][]any {
	var z [][]any
	namen := l.e.QuellenNamen()
	sort.Strings(namen)
	for _, n := range namen {
		q := l.e.Quellen[n]
		if q.Lizenz == "" {
			continue
		}
		z = append(z, []any{n, n, q.Lizenz, q.Namensnennung, q.Bedingungen, uint8(map[bool]uint8{true: 0, false: 1}[nichtOeffentlich[n]]), geschrieben})
	}
	z = append(z,
		[]any{"kalender", "kalender", "gerechnet; Feiertage und Schulferien: OpenHolidays API", "OpenHolidays API", "https://www.openholidaysapi.org/", uint8(1), geschrieben},
		[]any{"inkar", "inkar", "dl-de/by-2.0", "BBSR Bonn 2025 (INKAR, Ausgabe 07/2025), Auswahl, gerundet", "https://www.inkar.de/", uint8(1), geschrieben},
		[]any{"osm", "osm", "ODbL 1.0", "© OpenStreetMap-Mitwirkende; Gemeinden © GeoBasis-DE / BKG (dl-de/by-2-0)", "https://www.openstreetmap.org/copyright", uint8(1), geschrieben})
	for _, t := range []string{"streiks", "messen", "konzerte", "semester"} {
		z = append(z, []any{"hand_" + t, t, "eigene Zusammenstellung", "oepnv.net nach öffentlichen Angaben (Quelle je Zeile)", "", uint8(1), geschrieben})
	}
	return z
}

// gemeindemitte ist die Mitte der Halte einer Gemeinde.
type gemeindemitte struct {
	ags      string
	lat, lon float64
	halte    uint64
}

func (l *Lauf) gemeindemitten(ctx context.Context) ([]gemeindemitte, error) {
	rows, err := l.db.Zeilen(ctx, abfrageMitten, "SELECT ags, avg(lat), avg(lon), count() FROM ankunft WHERE tag >= today() - ? AND tag < today() "+
		"AND length(ags) = 8 GROUP BY ags ORDER BY ags SETTINGS max_threads = 2, max_memory_usage = 2000000000", min(l.e.Umwelt.BezugTage, 2))
	if err != nil {
		return nil, fmt.Errorf("Mitten der Gemeinden lassen sich nicht lesen: %w", err)
	}
	defer rows.Close()
	var m []gemeindemitte
	for rows.Next() {
		var g gemeindemitte
		if err := rows.Scan(&g.ags, &g.lat, &g.lon, &g.halte); err != nil {
			return nil, err
		}
		m = append(m, g)
	}
	return m, rows.Err()
}

// sonne schreibt je Kreis und Tag Aufgang, Untergang, Ende der Dämmerung und Tageslicht in Minuten nach Mitternacht
// Ortszeit (umwelt_gebiet, quelle kalender), für die Tage nach dem letzten geschriebenen.
func (l *Lauf) sonne(ctx context.Context, mitten []gemeindemitte, ab, bis, geschrieben time.Time) (int, error) {
	rows, err := l.db.Zeilen(ctx, abfrageSonneStand, "SELECT max(zeit) FROM umwelt_gebiet WHERE quelle = 'kalender' AND groesse = 'sonnenaufgang_min'")
	if err != nil {
		return 0, err
	}
	var letzte time.Time
	for rows.Next() {
		if err := rows.Scan(&letzte); err != nil {
			rows.Close()
			return 0, err
		}
	}
	rows.Close()
	if !letzte.IsZero() && !letzte.Before(ab) {
		ab = time.Date(letzte.Year(), letzte.Month(), letzte.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, 1)
	}
	// Kreismitte: nach Halten gewichtete Mitte der Gemeinden
	type summe struct{ lat, lon, n float64 }
	kreise := map[string]*summe{}
	for _, g := range mitten {
		k := kreise[g.ags[:5]]
		if k == nil {
			k = &summe{}
			kreise[g.ags[:5]] = k
		}
		k.lat += g.lat * float64(g.halte)
		k.lon += g.lon * float64(g.halte)
		k.n += float64(g.halte)
	}
	minuten := func(t time.Time, tag time.Time) float32 {
		o := t.In(l.zone)
		mitternacht := time.Date(tag.Year(), tag.Month(), tag.Day(), 0, 0, 0, 0, l.zone)
		return float32(math.Round(o.Sub(mitternacht).Minutes()))
	}
	var z [][]any
	n := 0
	for kreis, s := range kreise {
		if s.n == 0 {
			continue
		}
		lat, lon := s.lat/s.n, s.lon/s.n
		for t := ab; !t.After(bis); t = t.AddDate(0, 0, 1) {
			auf, unter, d, ok := Sonne(t, lat, lon)
			if !ok {
				continue
			}
			for g, w := range map[string]float32{"sonnenaufgang_min": minuten(auf, t), "sonnenuntergang_min": minuten(unter, t),
				"daemmerung_ende_min": minuten(d, t), "tageslicht_min": float32(math.Round(unter.Sub(auf).Minutes()))} {
				z = append(z, []any{"kalender", g, "kreis", kreis, t, uint32(86400), w, geschrieben})
			}
			if len(z) >= 100000 {
				if err := l.db.Schreibe(ctx, "umwelt_gebiet", z); err != nil {
					return n, err
				}
				n += len(z)
				z = z[:0]
			}
		}
	}
	n += len(z)
	return n, l.db.Schreibe(ctx, "umwelt_gebiet", z)
}

// bezugGroesse nennt je Quelle die Messgröße, für die ihre Orte da sind. Nur Orte, die sie in den letzten 30 Tagen der
// Aufzeichnung gemeldet haben, kommen in Frage: Die Listen des DWD nennen auch geschlossene Stationen, beim Schnee mehr als
// die Hälfte, und nicht jede misst alles.
var bezugGroesse = map[string]string{"dwd_zehn_tu": "temperatur_c", "dwd_zehn_rr": "niederschlag_mm", "dwd_zehn_ff": "wind_ms", "dwd_zehn_fx": "boe_ms",
	"dwd_schnee": "schneehoehe_cm", "pegelonline": "wasserstand_cm", "uba_luft": "no2_ug_m3", "bfs_odl": "gammadosis_usv_h"}

// bisherigerBezug liefert je Gemeinde den Messort der letzten Runde.
func (l *Lauf) bisherigerBezug(ctx context.Context, quelle string) (map[string]string, error) {
	rows, err := l.db.Zeilen(ctx, abfrageBezug, "SELECT toString(ags), ort FROM umwelt_bezug FINAL WHERE quelle = ?", quelle)
	if err != nil {
		return nil, fmt.Errorf("Zuordnung der Gemeinden zu %s lässt sich nicht lesen: %w", quelle, err)
	}
	defer rows.Close()
	m := map[string]string{}
	for rows.Next() {
		var ags, ort string
		if err := rows.Scan(&ags, &ort); err != nil {
			return nil, err
		}
		m[ags] = ort
	}
	return m, rows.Err()
}

// bezug schreibt je Punktquelle aus umwelt.bezug_umkreis und Gemeinde den nächsten Messort (umwelt_bezug).
func (l *Lauf) bezug(ctx context.Context, mitten []gemeindemitte, geschrieben time.Time) (int, error) {
	var m []Punkt
	for _, g := range mitten {
		m = append(m, Punkt{g.ags, g.lat, g.lon})
	}
	quellen := make([]string, 0, len(l.e.Umwelt.BezugUmkreis))
	for q := range l.e.Umwelt.BezugUmkreis {
		quellen = append(quellen, q)
	}
	sort.Strings(quellen)
	n := 0
	for _, q := range quellen {
		if q == "dwd_pollen" {
			k, err := l.pollenbezug(ctx, m, geschrieben)
			if err != nil {
				return n, err
			}
			n += k
			continue
		}
		sql, werte := "SELECT ort, lat, lon FROM umwelt_ort FINAL WHERE quelle = ? AND isFinite(lat) AND lat != 0", []any{q}
		if g, ok := bezugGroesse[q]; ok {
			sql += " AND ort IN (SELECT ort FROM umwelt_punkt WHERE quelle = ? AND groesse = ? AND zeit > (SELECT max(zeit) FROM umwelt_punkt WHERE quelle = ? AND groesse = ?) - INTERVAL 30 DAY)"
			werte = append(werte, q, g, q, g)
		}
		switch q {
		case "dwd_uv":
			sql += " AND ifNull(hoehe_m, 0) < 1000" // Zugspitze und Großer Arber gelten nicht für die Orte im Tal
		case "uba_luft":
			sql += " AND daten['art'] = 'Hintergrund'" // Stationen an Hauptstraßen und Fabriken messen nur ihre Umgebung
		}
		rows, err := l.db.Zeilen(ctx, abfrageOrte, sql, werte...)
		if err != nil {
			return n, err
		}
		var orte []Punkt
		for rows.Next() {
			var p Punkt
			var lat, lon float32
			if err := rows.Scan(&p.Kennung, &lat, &lon); err != nil {
				rows.Close()
				return n, err
			}
			p.Lat, p.Lon = float64(lat), float64(lon)
			orte = append(orte, p)
		}
		rows.Close()
		if len(orte) == 0 {
			continue
		}
		bisher, err := l.bisherigerBezug(ctx, q)
		if err != nil {
			return n, err
		}
		var z [][]any
		for ags, b := range Zuordnung(m, orte, float64(l.e.Umwelt.BezugUmkreis[q]), bisher) {
			z = append(z, []any{q, ags, b.Ort, uint32(math.Round(b.Abstand)), geschrieben})
		}
		if err := l.db.Schreibe(ctx, "umwelt_bezug", z); err != nil {
			return n, err
		}
		n += len(z)
	}
	return n, nil
}

// pollenbezug ordnet jede Gemeinde dem Pollengebiet zu, in dem sie liegt (umwelt.bezug_umkreis: weitester Abstand zum Rand).
func (l *Lauf) pollenbezug(ctx context.Context, mitten []Punkt, geschrieben time.Time) (int, error) {
	if !l.e.Quellen["dwd_pollen"].Aktiv {
		return 0, nil
	}
	gebiete, err := Pollengebiete()
	if err != nil {
		return 0, err
	}
	var z [][]any
	for _, m := range mitten {
		if k, d, ok := ImPollengebiet(gebiete, m.Lat, m.Lon, float64(l.e.Umwelt.BezugUmkreis["dwd_pollen"])); ok {
			z = append(z, []any{"dwd_pollen", m.Kennung, k, uint32(math.Round(d)), geschrieben})
		}
	}
	return len(z), l.db.Schreibe(ctx, "umwelt_bezug", z)
}

func (l *Lauf) hand(ctx context.Context, geschrieben time.Time) (int, error) {
	var z [][]any
	namen := make([]string, 0, len(Handtabellen))
	for t := range Handtabellen {
		namen = append(namen, t)
	}
	sort.Strings(namen)
	for _, name := range namen {
		t, err := LeseTabelle(l.e.Umwelt.Tabellen, name, Handtabellen[name]...)
		if err != nil {
			return 0, err
		}
		e, err := HandEreignisse(t, l.zone)
		if err != nil {
			return 0, err
		}
		for _, x := range e {
			z = append(z, x.Zeile(geschrieben))
		}
	}
	if err := l.db.Schreibe(ctx, "umwelt_ereignis", z); err != nil {
		return 0, err
	}
	// Was die Tabellen nicht mehr nennen (gestrichen oder mit anderem Beginn, der zur Kennung gehört), verschwindet auch hier
	rows, err := l.db.Zeilen(ctx, abfrageHand, "SELECT count() FROM umwelt_ereignis FINAL WHERE startsWith(quelle, 'hand_') AND abgerufen < ?", geschrieben)
	if err != nil {
		return 0, fmt.Errorf("Ereignisse der Tabellen von Hand lassen sich nicht zählen: %w", err)
	}
	defer rows.Close()
	var alt uint64
	if rows.Next() {
		if err := rows.Scan(&alt); err != nil {
			return 0, err
		}
	}
	if err := rows.Err(); err != nil || alt == 0 {
		return len(z), err
	}
	return len(z), l.db.Loesche(ctx, "umwelt_ereignis", "startsWith(quelle, 'hand_') AND abgerufen < ?", geschrieben)
}
