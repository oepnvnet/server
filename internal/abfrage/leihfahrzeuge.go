package abfrage

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/oepnvnet/server/internal/datenbank"
)

// Leihräder und Roller aus GBFS (gbfs_fahrzeug). Die Tabelle hält Änderungen: eine Zeile, wenn ein Fahrzeug
// auftaucht, sich ändert oder verschwindet (vorhanden = 0). Der Bestand zu einem Zeitpunkt ist je Fahrzeug die
// jüngste Zeile im Rückblick editor.leih_rueckblick; frei heißt vorhanden, nicht reserviert, nicht defekt. Systeme, die
// leihStumm lang nichts meldeten, zählen nicht.
// Ob Rad oder Roller, entscheiden die Muster in editor.leih_arten über Anbieter und Fahrzeugtyp.

// LeihArt zählt freie Fahrzeuge einer Art.
type LeihArt struct {
	Art      string `json:"art"`
	Mehrzahl string `json:"mehrzahl"`
	Anzahl   uint64 `json:"anzahl"`
}

// LeihZelle ist ein Feld des Rasters auf der Karte.
type LeihZelle struct {
	Lat    float64   `json:"lat"`
	Lon    float64   `json:"lon"`
	Gesamt uint64    `json:"gesamt"`
	Arten  []LeihArt `json:"arten"`
}

// LeihBestand ist der Bestand an einem Ort oder in einem Ausschnitt zu einem Zeitpunkt.
type LeihBestand struct {
	Zeit     string      `json:"zeit"`
	UmkreisM int         `json:"umkreis_m,omitempty"`
	Gesamt   uint64      `json:"gesamt"`
	Arten    []LeihArt   `json:"arten"`
	Anbieter []string    `json:"anbieter,omitempty"`
	Zellen   []LeihZelle `json:"zellen,omitempty"`
}

// LeihStunde ist der Bestand am Bahnhof zu einer Stunde.
type LeihStunde struct {
	Stunde int       `json:"stunde"`
	Gesamt uint64    `json:"gesamt"`
	Arten  []LeihArt `json:"arten"`
}

// LeihBahnhof ist das Tagesprofil an einem Bahnhof (letzter Tag des Zeitraums).
type LeihBahnhof struct {
	Bahnhof  string       `json:"bahnhof"`
	Tag      string       `json:"tag"`
	UmkreisM int          `json:"umkreis_m"`
	Stunden  []LeihStunde `json:"stunden"`
}

// Leihfrage: Zeitpunkt mit Punkt (Detail) oder Ausschnitt (Karte), oder Zeitraum mit Bahnhof (Überblick).
type Leihfrage struct {
	Zeit    string    `json:"zeit"`
	Lat     float64   `json:"lat"`
	Lon     float64   `json:"lon"`
	Rahmen  []float64 `json:"rahmen"` // West, Süd, Ost, Nord
	Von     string    `json:"von"`
	Bis     string    `json:"bis"`
	Bahnhof string    `json:"bahnhof"`
}

type leihZeile struct {
	zla, zlo    float64
	system, typ string
	n           uint64
}

// leihArt ordnet Anbieter und Typ einer Art aus editor.leih_arten zu ("Name|Mehrzahl|muster,muster").
func (d *Dienst) leihArt(system, typ string) (string, string) {
	text := strings.ToLower(system + " " + typ)
	for _, a := range d.e.LeihArten {
		teile := strings.SplitN(a, "|", 3)
		if len(teile) != 3 {
			continue
		}
		for _, m := range strings.Split(teile[2], ",") {
			if m = strings.TrimSpace(strings.ToLower(m)); m != "" && strings.Contains(text, m) {
				return teile[0], teile[1]
			}
		}
	}
	teile := strings.SplitN(d.e.LeihSonst, "|", 2)
	if len(teile) == 2 {
		return teile[0], teile[1]
	}
	return d.e.LeihSonst, d.e.LeihSonst
}

var abfrageLeihBestand = datenbank.Benenne("leih_bestand")

// leihBestand liest die freien Fahrzeuge im Rahmen zum Zeitpunkt; mit Umkreis nur die um den Punkt, mit Zelle
// gerundet auf ein Raster dieser Größe in Grad.
func (d *Dienst) leihBestand(ctx context.Context, zeit time.Time, rahmen [4]float64, lat, lon, umkreis, zelle float64) ([]leihZeile, error) {
	ab := zeit.Add(-d.e.LeihRueckblick.D())
	feld := "toFloat64(0), toFloat64(0)"
	if zelle > 0 {
		feld = "round(assumeNotNull(la) / @zelle) * @zelle, round(assumeNotNull(lo) / @zelle) * @zelle"
	}
	// Die jüngste Zeile je Fahrzeug in der Reihenfolge der Tabelle: Das hält nur die Kennungen im Speicher, 14 Tage um den
	// Frankfurter Hauptbahnhof belegen 29 MB.
	sql := "SELECT " + feld + ", toString(sys), toString(t), count() FROM (SELECT system AS sys, typ AS t, lat AS la, lon AS lo, vorhanden = 1 AND reserviert = 0 AND defekt = 0 AS f" +
		" FROM gbfs_fahrzeug WHERE abgerufen BETWEEN toDateTime64(@ab, 3, 'UTC') AND toDateTime64(@zeit, 3, 'UTC')" +
		" AND " + leihHash + " IN (SELECT " + leihHash + " FROM gbfs_fahrzeug WHERE abgerufen BETWEEN toDateTime64(@ab, 3, 'UTC') AND toDateTime64(@zeit, 3, 'UTC')" +
		" AND lon BETWEEN @w AND @o AND lat BETWEEN @s AND @n)" +
		" AND system IN (SELECT system FROM gbfs_fahrzeug WHERE abgerufen BETWEEN toDateTime64(@stumm, 3, 'UTC') AND toDateTime64(@zeit, 3, 'UTC') GROUP BY system)" +
		" ORDER BY quelle DESC, system DESC, fahrzeug_id DESC, abgerufen DESC LIMIT 1 BY quelle, system, fahrzeug_id)" +
		" WHERE f AND la IS NOT NULL AND lo BETWEEN @w AND @o AND la BETWEEN @s AND @n"
	par := []any{clickhouse.Named("ab", ab.UTC().Format(zeitFormat)), clickhouse.Named("stumm", zeit.Add(-leihStumm).UTC().Format(zeitFormat)), clickhouse.Named("zeit", zeit.UTC().Format(zeitFormat)),
		clickhouse.Named("w", rahmen[0]), clickhouse.Named("s", rahmen[1]), clickhouse.Named("o", rahmen[2]), clickhouse.Named("n", rahmen[3]), clickhouse.Named("zelle", zelle)}
	if umkreis > 0 {
		sql += " AND geoDistance(assumeNotNull(lo), assumeNotNull(la), @lon, @lat) <= @umkreis"
		par = append(par, clickhouse.Named("lat", lat), clickhouse.Named("lon", lon), clickhouse.Named("umkreis", umkreis))
	}
	sql += " GROUP BY 1, 2, 3, 4"
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageLeihBestand, sql, par...)
	if err != nil {
		return nil, uebersetze(err)
	}
	defer rows.Close()
	var aus []leihZeile
	for rows.Next() {
		var z leihZeile
		if err := rows.Scan(&z.zla, &z.zlo, &z.system, &z.typ, &z.n); err != nil {
			return nil, uebersetze(err)
		}
		aus = append(aus, z)
	}
	if err := rows.Err(); err != nil {
		return nil, uebersetze(err)
	}
	return aus, nil
}

// summiere zählt Zeilen je Art in der Reihenfolge von editor.leih_arten, die übrigen zuletzt.
func (d *Dienst) summiere(zeilen []leihZeile) ([]LeihArt, uint64) {
	je := map[string]*LeihArt{}
	var gesamt uint64
	for _, z := range zeilen {
		name, mehr := d.leihArt(z.system, z.typ)
		a := je[name]
		if a == nil {
			a = &LeihArt{Art: name, Mehrzahl: mehr}
			je[name] = a
		}
		a.Anzahl += z.n
		gesamt += z.n
	}
	rang := map[string]int{}
	for i, a := range d.e.LeihArten {
		rang[strings.SplitN(a, "|", 2)[0]] = i + 1
	}
	arten := make([]LeihArt, 0, len(je))
	for _, a := range je {
		arten = append(arten, *a)
	}
	sort.Slice(arten, func(i, j int) bool {
		ri, rj := rang[arten[i].Art], rang[arten[j].Art]
		if ri == 0 {
			ri = len(rang) + 1
		}
		if rj == 0 {
			rj = len(rang) + 1
		}
		return ri < rj
	})
	return arten, gesamt
}

func (d *Dienst) leihZeit(s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, eingabe("zeit = %q ist kein Zeitpunkt. Form wie 2026-10-07T08:00:00Z angeben.", s)
	}
	if j := d.jetzt(); t.After(j) {
		t = j
	}
	return t.UTC().Truncate(time.Minute), nil
}

// rahmenUm ist das Rechteck, das den Kreis um einen Punkt einschließt.
func rahmenUm(lat, lon, meter float64) [4]float64 {
	dLat := meter / 111_000
	dLon := meter / (111_000 * math.Max(0.1, math.Cos(lat*math.Pi/180)))
	return [4]float64{lon - dLon, lat - dLat, lon + dLon, lat + dLat}
}

// LeihPunkt liefert die freien Leihfahrzeuge im Umkreis editor.leih_umkreis um einen Punkt zum Zeitpunkt.
func (d *Dienst) LeihPunkt(ctx context.Context, f Leihfrage) (*LeihBestand, error) {
	zeit, err := d.leihZeit(f.Zeit)
	if err != nil {
		return nil, err
	}
	if f.Lat < -90 || f.Lat > 90 || f.Lon < -180 || f.Lon > 180 || (f.Lat == 0 && f.Lon == 0) {
		return nil, eingabe("lat und lon fehlen oder liegen außerhalb der Erde. Einen Punkt auf der Karte wählen.")
	}
	schluessel := fmt.Sprintf("leih-punkt|%s|%.5f|%.5f", zeit.Format(time.RFC3339), f.Lat, f.Lon)
	if b := d.ausSpeicher(schluessel); b != nil {
		return b.(*LeihBestand), nil
	}
	if err := d.belegeWartend(ctx); err != nil {
		return nil, err
	}
	defer d.frei()
	um := float64(d.e.LeihUmkreis)
	zeilen, err := d.leihBestand(ctx, zeit, rahmenUm(f.Lat, f.Lon, um), f.Lat, f.Lon, um, 0)
	if err != nil {
		return nil, err
	}
	b := &LeihBestand{Zeit: zeit.Format(time.RFC3339), UmkreisM: d.e.LeihUmkreis}
	b.Arten, b.Gesamt = d.summiere(zeilen)
	anbieter := map[string]bool{}
	for _, z := range zeilen {
		anbieter[anbieterName(z.system)] = true
	}
	for a := range anbieter {
		b.Anbieter = append(b.Anbieter, a)
	}
	sort.Strings(b.Anbieter)
	d.inSpeicher(schluessel, b, d.ortsTag(zeit), d.ortsTag(zeit))
	return b, nil
}

// anbieterName macht aus der Adresse des GBFS-Feeds einen kurzen Namen: den Host ohne Vorsilben und Endung.
func anbieterName(system string) string {
	s := strings.TrimPrefix(strings.TrimPrefix(system, "https://"), "http://")
	if i := strings.Index(s, "/"); i > 0 {
		s = s[:i]
	}
	for weiter := true; weiter; {
		weiter = false
		for _, v := range []string{"www.", "api.", "gbfs.", "data.", "partners."} {
			if strings.HasPrefix(s, v) {
				s, weiter = strings.TrimPrefix(s, v), true
			}
		}
	}
	if i := strings.LastIndex(s, "."); i > 0 {
		s = s[:i]
	}
	return s
}

// LeihKarte liefert den Bestand im Ausschnitt als Raster mit editor.leih_raster Feldern über die Breite.
func (d *Dienst) LeihKarte(ctx context.Context, f Leihfrage) (*LeihBestand, error) {
	zeit, err := d.leihZeit(f.Zeit)
	if err != nil {
		return nil, err
	}
	if len(f.Rahmen) != 4 || f.Rahmen[2] <= f.Rahmen[0] || f.Rahmen[3] <= f.Rahmen[1] {
		return nil, eingabe("rahmen braucht West, Süd, Ost und Nord in Grad. Die Karte neu laden.")
	}
	r := [4]float64{f.Rahmen[0], f.Rahmen[1], f.Rahmen[2], f.Rahmen[3]}
	breite := (r[2] - r[0]) * 111 * math.Cos((r[1]+r[3])/2*math.Pi/180)
	if breite > float64(d.e.LeihMaxBreiteKm) {
		return nil, eingabe("Der Ausschnitt ist %.0f km breit; Leihfahrzeuge zeigt die Karte bis %d km. Hineinzoomen.", breite, d.e.LeihMaxBreiteKm)
	}
	zelle := (r[2] - r[0]) / float64(d.e.LeihRaster)
	schluessel := fmt.Sprintf("leih-karte|%s|%.4f|%.4f|%.4f|%.4f", zeit.Format(time.RFC3339), r[0], r[1], r[2], r[3])
	if b := d.ausSpeicher(schluessel); b != nil {
		return b.(*LeihBestand), nil
	}
	if err := d.belegeWartend(ctx); err != nil {
		return nil, err
	}
	defer d.frei()
	zeilen, err := d.leihBestand(ctx, zeit, r, 0, 0, 0, zelle)
	if err != nil {
		return nil, err
	}
	b := &LeihBestand{Zeit: zeit.Format(time.RFC3339)}
	b.Arten, b.Gesamt = d.summiere(zeilen)
	felder := map[[2]float64][]leihZeile{}
	for _, z := range zeilen {
		k := [2]float64{z.zla, z.zlo}
		felder[k] = append(felder[k], z)
	}
	for k, z := range felder {
		c := LeihZelle{Lat: k[0], Lon: k[1]}
		c.Arten, c.Gesamt = d.summiere(z)
		b.Zellen = append(b.Zellen, c)
	}
	sort.Slice(b.Zellen, func(i, j int) bool { return b.Zellen[i].Gesamt > b.Zellen[j].Gesamt })
	d.inSpeicher(schluessel, b, d.ortsTag(zeit), d.ortsTag(zeit))
	return b, nil
}

// LeihAmBahnhof liefert den Bestand im Umkreis des Bahnhofs zu den Stunden editor.leih_stunden am letzten Tag.
func (d *Dienst) LeihAmBahnhof(ctx context.Context, f Leihfrage) (*LeihBahnhof, error) {
	_, bis, err := d.musterZeitraum(Musterfrage{Von: f.Von, Bis: f.Bis})
	if err != nil {
		return nil, err
	}
	b := strings.TrimSpace(f.Bahnhof)
	if b == "" {
		return nil, eingabe("Bahnhof fehlt. Einen Bahnhof aus der Suche wählen, etwa „Köln Hbf“.")
	}
	schluessel := "leih-bahnhof|" + bis + "|" + b + "|" + d.jetzt().UTC().Truncate(time.Hour).Format(time.RFC3339)
	if a := d.ausSpeicher(schluessel); a != nil {
		return a.(*LeihBahnhof), nil
	}
	if err := d.belegeWartend(ctx); err != nil {
		return nil, err
	}
	defer d.frei()
	lat, lon, err := d.bahnhofLage(ctx, b, bis, bis)
	if err != nil {
		return nil, err
	}
	zone, err := time.LoadLocation(d.e.Zeitzone)
	if err != nil {
		return nil, err
	}
	tag, _ := time.ParseInLocation(time.DateOnly, bis, zone)
	um := float64(d.e.LeihUmkreis)
	aus := &LeihBahnhof{Bahnhof: b, Tag: bis, UmkreisM: d.e.LeihUmkreis, Stunden: []LeihStunde{}}
	for _, h := range d.e.LeihStunden {
		t := time.Date(tag.Year(), tag.Month(), tag.Day(), h, 0, 0, 0, zone)
		if t.After(d.jetzt()) {
			continue
		}
		zeilen, err := d.leihBestand(ctx, t, rahmenUm(lat, lon, um), lat, lon, um, 0)
		if err != nil {
			return nil, err
		}
		s := LeihStunde{Stunde: h}
		s.Arten, s.Gesamt = d.summiere(zeilen)
		aus.Stunden = append(aus.Stunden, s)
	}
	d.inSpeicher(schluessel, aus, bis, bis)
	return aus, nil
}
