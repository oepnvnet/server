package rekonstruktion

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/oepnvnet/server/internal/datenbank"
)

// Meldung ist eine Störungsmeldung aus GTFS-RT zu einer Fahrt oder Linie.
type Meldung struct {
	ID               string
	Beginn, Ende     *time.Time
	Kopf, Text       string
	Ursache, Wirkung uint16 // GTFS-RT cause und effect
}

// Quelle liefert Fahrplan, Echtzeit und Meldungen (ClickHouse oder eine Fälschung in Tests).
type Quelle interface {
	NeuesteVersion(ctx context.Context, quelle string) (string, error)
	LadeFahrplan(ctx context.Context, quelle, version string, zone *time.Location) (*Fahrplan, error)
	LadeEchtzeit(ctx context.Context, p *Fahrplan, z *Zeitleiste, plan Echtzeitplan) error
	// EchtzeitUmfang beschreibt, woraus LadeEchtzeit den Tag d baut: Zeilen und Fassungen fremder Fahrpläne. Gleicher Text: Es kam
	// nichts dazu.
	EchtzeitUmfang(ctx context.Context, p *Fahrplan, d Datum, plan Echtzeitplan) (string, error)
	Meldungen(ctx context.Context, quellen, fahrten, linien []string, von, bis time.Time) ([]Meldung, error)
}

// CHQuelle liest aus ClickHouse.
type CHQuelle struct {
	CH *datenbank.ClickHouse
	// FahrplanStand (auskunft.fahrplan_stand): Fahrplan und Gattungen wie an diesem Tag; Nullzeit: heute
	FahrplanStand time.Time
}

const ohneZeit = math.MinInt32

// versionenBis: nur GTFS-Versionen, die davor abgerufen waren, zählen; mit FahrplanStand das Ende dieses Tages (UTC).
func (q CHQuelle) versionenBis() time.Time {
	if q.FahrplanStand.IsZero() {
		return time.Date(2200, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	return q.FahrplanStand.AddDate(0, 0, 1)
}

var abfrageNeuesteVersion = datenbank.Benenne("neueste_version")

func (q CHQuelle) NeuesteVersion(ctx context.Context, quelle string) (string, error) {
	rows, err := q.CH.Zeilen(ctx, abfrageNeuesteVersion, "SELECT version FROM gtfs_version WHERE quelle = ? AND abgerufen < ? ORDER BY abgerufen DESC LIMIT 1", quelle, q.versionenBis())
	if err != nil {
		return "", fmt.Errorf("GTFS-Versionen von %s lassen sich nicht lesen: %w", quelle, err)
	}
	defer rows.Close()
	if !rows.Next() {
		if !q.FahrplanStand.IsZero() {
			return "", fmt.Errorf("Für %s liegt bis zum %s keine GTFS-Version in ClickHouse. Einen späteren Tag für auskunft.fahrplan_stand wählen.", quelle, q.FahrplanStand.Format(time.DateOnly))
		}
		return "", fmt.Errorf("Für %s liegt noch keine GTFS-Version in ClickHouse. Verarbeiter prüfen (format = \"gtfs\").", quelle)
	}
	var v string
	return v, rows.Scan(&v)
}

var abfrageVersionVor = datenbank.Benenne("version_vor")

// VersionVor nennt die Fahrplanversion, die vor version die neueste war; leer: keine.
func (q CHQuelle) VersionVor(ctx context.Context, quelle, version string) (string, error) {
	rows, err := q.CH.Zeilen(ctx, abfrageVersionVor, `SELECT version FROM gtfs_version WHERE quelle = ? AND version != ?
		AND abgerufen < (SELECT min(abgerufen) FROM gtfs_version WHERE quelle = ? AND version = ?) ORDER BY abgerufen DESC LIMIT 1`, quelle, version, quelle, version)
	if err != nil {
		return "", fmt.Errorf("Die Fahrplanversion vor %s lässt sich nicht lesen: %w", version, err)
	}
	defer rows.Close()
	if !rows.Next() {
		return "", rows.Err()
	}
	var v string
	return v, rows.Scan(&v)
}

var (
	abfrageFahrplanHaltestellen      = datenbank.Benenne("fahrplan_haltestellen")
	abfrageFahrplanLinien            = datenbank.Benenne("fahrplan_linien")
	abfrageFahrplanKalender          = datenbank.Benenne("fahrplan_kalender")
	abfrageFahrplanKalenderAusnahmen = datenbank.Benenne("fahrplan_kalender_ausnahmen")
	abfrageFahrplanFahrten           = datenbank.Benenne("fahrplan_fahrten")
	abfrageFahrplanFahrtinhalte      = datenbank.Benenne("fahrplan_fahrtinhalte")
)

func (q CHQuelle) LadeFahrplan(ctx context.Context, quelle, version string, zone *time.Location) (*Fahrplan, error) {
	fehler := func(was string, err error) error {
		return fmt.Errorf("%s von %s (Version %s) lassen sich nicht laden: %w", was, quelle, version, err)
	}
	p := &Fahrplan{Quelle: quelle, Version: version, Zone: zone}

	// Halte
	rows, err := q.CH.Zeilen(ctx, abfrageFahrplanHaltestellen, "SELECT stop_id, cityHash64(stop_id), name, lat, lon, parent_station FROM gtfs_haltestelle FINAL WHERE quelle = ? AND version = ?", quelle, version)
	if err != nil {
		return nil, fehler("Haltestellen", err)
	}
	haltNachHash := map[uint64]int32{}
	var eltern []string
	for rows.Next() {
		var h Halt
		var hash uint64
		var parent string
		if err := rows.Scan(&h.ID, &hash, &h.Name, &h.Lat, &h.Lon, &parent); err != nil {
			rows.Close()
			return nil, fehler("Haltestellen", err)
		}
		haltNachHash[hash] = int32(len(p.Halte))
		p.Halte = append(p.Halte, h)
		eltern = append(eltern, parent)
	}
	rows.Close()
	nachID := make(map[string]int32, len(p.Halte))
	for i, h := range p.Halte {
		nachID[h.ID] = int32(i)
	}
	for i, e := range eltern {
		p.Halte[i].Station = -1
		if s, ok := nachID[e]; ok && e != "" {
			p.Halte[i].Station = s
		}
	}

	// Linien
	rows, err = q.CH.Zeilen(ctx, abfrageFahrplanLinien, `SELECT l.route_id, if(l.short_name != '', l.short_name, l.long_name), l.route_type, ifNull(b.name, '')
FROM (SELECT route_id, short_name, long_name, route_type, agency_id FROM gtfs_linie FINAL WHERE quelle = ? AND version = ?) AS l
LEFT JOIN (SELECT agency_id, any(name) AS name FROM gtfs_betreiber FINAL WHERE quelle = ? AND version = ? GROUP BY agency_id) AS b ON b.agency_id = l.agency_id`,
		quelle, version, quelle, version)
	if err != nil {
		return nil, fehler("Linien", err)
	}
	linieNach := map[string]int32{}
	for rows.Next() {
		var l Linie
		if err := rows.Scan(&l.ID, &l.Name, &l.Typ, &l.Betreiber); err != nil {
			rows.Close()
			return nil, fehler("Linien", err)
		}
		linieNach[l.ID] = int32(len(p.Linien))
		p.Linien = append(p.Linien, l)
	}
	rows.Close()
	if _, ok := linieNach[""]; !ok {
		linieNach[""] = int32(len(p.Linien))
		p.Linien = append(p.Linien, Linie{Name: "unbekannte Linie"})
	}

	// Kalender
	kalNach := map[string]int32{}
	kalender := func(id string) int32 {
		k, ok := kalNach[id]
		if !ok {
			k = int32(len(p.Kalender))
			kalNach[id] = k
			p.Kalender = append(p.Kalender, Kalender{ID: id, Von: 1 << 30})
		}
		return k
	}
	rows, err = q.CH.Zeilen(ctx, abfrageFahrplanKalender, "SELECT service_id, tage, von, bis FROM gtfs_kalender FINAL WHERE quelle = ? AND version = ?", quelle, version)
	if err != nil {
		return nil, fehler("Kalender", err)
	}
	for rows.Next() {
		var id string
		var tage uint8
		var von, bis time.Time
		if err := rows.Scan(&id, &tage, &von, &bis); err != nil {
			rows.Close()
			return nil, fehler("Kalender", err)
		}
		k := &p.Kalender[kalender(id)]
		k.Tage, k.Von, k.Bis = tage, DatumAus(von), DatumAus(bis)
	}
	rows.Close()
	rows, err = q.CH.Zeilen(ctx, abfrageFahrplanKalenderAusnahmen, "SELECT service_id, datum, art FROM gtfs_kalender_ausnahme FINAL WHERE quelle = ? AND version = ?", quelle, version)
	if err != nil {
		return nil, fehler("Kalenderausnahmen", err)
	}
	for rows.Next() {
		var id string
		var d time.Time
		var art uint8
		if err := rows.Scan(&id, &d, &art); err != nil {
			rows.Close()
			return nil, fehler("Kalenderausnahmen", err)
		}
		k := &p.Kalender[kalender(id)]
		if art == 1 {
			k.Plus = append(k.Plus, DatumAus(d))
		} else {
			k.Minus = append(k.Minus, DatumAus(d))
		}
	}
	rows.Close()

	// Fahrten, gruppiert nach ihrem Inhalt (gtfs_fahrtinhalt). Fahrten mit gleichen Halten und Zeiten
	// teilen einen Inhalt; er wird einmal gelesen und geordnet.
	rows, err = q.CH.Zeilen(ctx, abfrageFahrplanFahrten, "SELECT trip_id, cityHash64(trip_id), route_id, service_id, headsign, short_name, inhalt FROM gtfs_fahrt FINAL WHERE quelle = ? AND version = ?", quelle, version)
	if err != nil {
		return nil, fehler("Fahrten", err)
	}
	type fahrtMitHash struct {
		f    Fahrt
		hash uint64
	}
	nachInhalt := map[uint64][]fahrtMitHash{}
	for rows.Next() {
		var f Fahrt
		var hash, inhalt uint64
		var linie, service string
		if err := rows.Scan(&f.ID, &hash, &linie, &service, &f.Ziel, &f.Nummer, &inhalt); err != nil {
			rows.Close()
			return nil, fehler("Fahrten", err)
		}
		f.Nummer = ZugNummer(f.Nummer)
		l, ok := linieNach[linie]
		if !ok {
			l = linieNach[""]
		}
		f.Linie, f.Kalender = l, kalender(service)
		if inhalt != 0 { // 0: Fahrt ohne Halte
			nachInhalt[inhalt] = append(nachInhalt[inhalt], fahrtMitHash{f, hash})
		}
	}
	rows.Close()

	// Halte: gestreamt in der Reihenfolge des Primärschlüssels. groupArray je Fahrt belegte in
	// ClickHouse ein Vielfaches (Reserve je Array bei über 100.000 Fahrten je Abfrage).
	rows, err = q.CH.Zeilen(ctx, abfrageFahrplanFahrtinhalte, `SELECT inhalt, stop_sequence, cityHash64(stop_id),
		ifNull(an_sek, toInt32(-2147483648)), ifNull(ab_sek, toInt32(-2147483648))
		FROM gtfs_fahrtinhalt WHERE quelle = ? AND inhalt IN (SELECT inhalt FROM gtfs_fahrt WHERE quelle = ? AND version = ?)
		ORDER BY muster, inhalt, stop_sequence`, quelle, quelle, version)
	if err != nil {
		return nil, fehler("Halte der Fahrten", err)
	}
	var hashes []uint64
	var (
		aktuell uint64
		seq     []uint32
		stops   []uint64
		an, ab  []int32
	)
	fertig := func() {
		if len(seq) == 0 {
			return
		}
		if fahrten, ok := nachInhalt[aktuell]; ok {
			if halte, s2, a2, b2, ok := ordneFahrt(seq, stops, an, ab, haltNachHash); ok {
				fs := make([]Fahrt, len(fahrten))
				for i, f := range fahrten {
					fs[i] = f.f
					hashes = append(hashes, f.hash)
				}
				p.FuegeFahrten(fs, halte, s2, a2, b2) // gleicher Inhalt: eine Folge von Positionen
			}
		}
		seq, stops, an, ab = seq[:0], stops[:0], an[:0], ab[:0]
	}
	for rows.Next() {
		var schluessel, stop uint64
		var sq uint32
		var x, y int32
		if err := rows.Scan(&schluessel, &sq, &stop, &x, &y); err != nil {
			rows.Close()
			return nil, fehler("Halte der Fahrten", err)
		}
		if schluessel != aktuell {
			fertig()
			aktuell = schluessel
		}
		seq, stops, an, ab = append(seq, sq), append(stops, stop), append(an, x), append(ab, y)
	}
	fertig()
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, fehler("Halte der Fahrten", err)
	}
	if len(p.Fahrten) == 0 {
		return nil, fmt.Errorf("Der Fahrplan %s (Version %s) enthält keine Fahrten mit Halten. Verarbeitung der Quelle prüfen.", quelle, version)
	}
	p.Straffe()
	p.Indexe(hashes)
	p.ZieleErgaenzen()
	return p, nil
}

// ordneFahrt sortiert die Halte einer Fahrt, entfernt doppelte Zeilen und füllt fehlende Zeiten
// linear auf. Eine Fahrt ohne Zeit am ersten oder letzten Halt oder mit unbekanntem Halt fällt weg.
func ordneFahrt(seq []uint32, stops []uint64, an, ab []int32, haltNach map[uint64]int32) ([]int32, []uint32, []int32, []int32, bool) {
	idx := make([]int, len(seq))
	for i := range idx {
		idx[i] = i
	}
	slices.SortFunc(idx, func(a, b int) int { return int(int64(seq[a]) - int64(seq[b])) })
	var h []int32
	var s []uint32
	var a, b []int32
	for _, i := range idx {
		if len(s) > 0 && s[len(s)-1] == seq[i] {
			continue
		}
		halt, ok := haltNach[stops[i]]
		if !ok {
			return nil, nil, nil, nil, false
		}
		x, y := an[i], ab[i]
		if x == ohneZeit {
			x = y
		}
		if y == ohneZeit {
			y = x
		}
		h, s, a, b = append(h, halt), append(s, seq[i]), append(a, x), append(b, y)
	}
	if len(h) < 2 || a[0] == ohneZeit || a[len(a)-1] == ohneZeit {
		return nil, nil, nil, nil, false
	}
	for i := 1; i < len(a); i++ {
		if a[i] != ohneZeit {
			continue
		}
		j := i
		for a[j] == ohneZeit {
			j++
		}
		for k := i; k < j; k++ {
			v := b[i-1] + (a[j]-b[i-1])*int32(k-i+1)/int32(j-i+1)
			a[k], b[k] = v, v
		}
	}
	return h, s, a, b, true
}

var abfrageLadeEchtzeit = datenbank.Benenne("lade_echtzeit")

// LadeEchtzeit lädt neue Echtzeit aller Quellen des Plans in die Zeitleiste: direkte Quellen über die
// Trip-ID, fremde über die Zuordnung (zuordnung.go).
func (q CHQuelle) LadeEchtzeit(ctx context.Context, p *Fahrplan, z *Zeitleiste, plan Echtzeitplan) error {
	z.SetzeVorrang(plan.Namen())
	for _, eq := range plan.Quellen {
		if eq.IRIS {
			if err := q.ladeIRIS(ctx, p, z, eq); err != nil {
				return err
			}
			continue
		}
		if !eq.Direkt {
			if err := q.ladeFremd(ctx, p, z, eq, plan.Regeln); err != nil {
				return err
			}
			continue
		}
		quelle := eq.Name
		if err := q.ladeNachfolger(ctx, p, z, quelle, plan.Regeln.Fassung); err != nil {
			return err
		}
		ab, gelesen := time.Unix(int64(z.ladeAb(quelle)), 0).UTC(), z.gelesenBis(quelle)
		hoechste := gelesen
		rows, err := q.CH.Zeilen(ctx, abfrageLadeEchtzeit, `SELECT cityHash64(trip_id), stop_sequence, toUInt32(toUnixTimestamp(abgerufen)),
			ifNull(toUnixTimestamp(an_zeit), toUInt32(0)), ifNull(toUnixTimestamp(ab_zeit), toUInt32(0)), halt_status, fahrt_status
			FROM echtzeit_aenderung WHERE quelle = ? AND start_datum = ? AND abgerufen >= ? ORDER BY trip_id`,
			quelle, z.Datum.Zeit(), ab)
		if err != nil {
			return fmt.Errorf("Echtzeit von %s für den %s lässt sich nicht laden: %w", quelle, z.Datum, err)
		}
		var (
			aktuell  uint64
			seq, t   []uint32
			an, abz  []int64
			hst, fst []uint8
		)
		fertig := func() {
			if len(seq) == 0 {
				return
			}
			f, ok := p.FahrtNachHash(aktuell)
			if !ok {
				f, ok = z.nachfolger[aktuell]
			}
			if ok {
				z.fuegeNach(p, quelle, gelesen, f, seq, t, an, abz, hst, fst)
			} else {
				z.mu.Lock()
				for _, x := range t {
					if x > gelesen {
						z.unpassend++
					}
				}
				z.mu.Unlock()
			}
			seq, t, an, abz, hst, fst = seq[:0], t[:0], an[:0], abz[:0], hst[:0], fst[:0]
		}
		for rows.Next() {
			var hash uint64
			var sq, zeit, x, y uint32
			var h, f uint8
			if err := rows.Scan(&hash, &sq, &zeit, &x, &y, &h, &f); err != nil {
				rows.Close()
				return fmt.Errorf("Echtzeit von %s für den %s ist nicht lesbar: %w", quelle, z.Datum, err)
			}
			if hash != aktuell {
				fertig()
				aktuell = hash
			}
			hoechste = max(hoechste, zeit)
			seq, t, an, abz, hst, fst = append(seq, sq), append(t, zeit), append(an, int64(x)), append(abz, int64(y)), append(hst, h), append(fst, f)
		}
		fertig()
		err = rows.Err()
		rows.Close()
		if err != nil {
			return fmt.Errorf("Echtzeit von %s für den %s: %w", quelle, z.Datum, err)
		}
		z.merkeGelesen(quelle, hoechste)
		if err := q.ladeFahrtStatus(ctx, p, z, quelle); err != nil {
			return err
		}
	}
	return nil
}

var abfrageEchtzeitUmfang = datenbank.Benenne("echtzeit_umfang")

// EchtzeitUmfang zählt je Quelle und Tabelle die Zeilen des Tages und nennt die letzte Abrufzeit. Die Tabellen sind nach Quelle und
// Tag sortiert, das kostet rund 0,3 s. Der Betriebstag in IRIS ist der Kalendertag, an dem der Lauf beginnt; ladeIRIS liest auch den
// Folgetag, denn dort beginnen die Fahrten nach 24 Uhr. Dessen übrige Züge melden noch, wenn der Tag schließen soll; es zählen nur
// Läufe, die vor der letzten Ankunft eines Zugs des Tages begannen (der Beginn steht in der iris_id). iris_plan zählt mit FINAL: Sonst
// änderte schon das Zusammenlegen alter Zeilen die Zahl.
//
// Dazu kommen die Fassungen der Fahrpläne, mit denen das Laden zuordnet: Holt der Verarbeiter auf, kommt eine vielleicht erst nach der
// Echtzeit. Er trägt sie ein, wenn ihr Inhalt da ist.
func (q CHQuelle) EchtzeitUmfang(ctx context.Context, p *Fahrplan, d Datum, plan Echtzeitplan) (string, error) {
	var teile []string
	var quellen, direkte []string
	ende := ""
	for _, eq := range plan.Quellen {
		if eq.IRIS {
			ende = time.Unix(d.Basis(p.Zone)+int64(irisEnde(p, d, eq.Klassen)), 0).In(p.Zone).Format("0601021504")
			const lauf = ` WHERE betriebstag = @tag OR betriebstag = @folgetag AND NOT (length(splitByChar('-', iris_id)[-2] AS beginn) = 10 AND beginn > @ende)`
			teile = append(teile, `SELECT 'iris_aenderung' AS was, toString(count()), toString(max(abgerufen)) FROM iris_aenderung`+lauf,
				`SELECT 'iris_plan' AS was, toString(count()), toString(groupBitXor(cityHash64(eva, iris_id, abgerufen))) FROM iris_plan FINAL`+lauf)
			continue
		}
		if quellen = append(quellen, eq.Name); eq.Direkt {
			direkte = append(direkte, eq.Name)
		}
	}
	je := func(tabelle, namen string) string {
		return `SELECT concat('` + tabelle + ` ', quelle) AS was, toString(count()), toString(max(abgerufen)) FROM ` + tabelle + ` WHERE quelle IN (` + namen + `) AND start_datum = @tag GROUP BY quelle`
	}
	teile = append(teile, je("echtzeit_aenderung", "@quellen"), je("echtzeit_fahrt_aenderung", "@direkte"))
	fehler := func(err error) error {
		return fmt.Errorf("Die Zeilen der Echtzeit für den %s lassen sich nicht zählen: %w", d, err)
	}
	rows, err := q.CH.Zeilen(ctx, abfrageEchtzeitUmfang, strings.Join(teile, " UNION ALL "), clickhouse.Named("tag", d.Zeit()), clickhouse.Named("folgetag", (d+1).Zeit()),
		clickhouse.Named("ende", ende), clickhouse.Named("quellen", append([]string{""}, quellen...)), clickhouse.Named("direkte", append([]string{""}, direkte...)))
	if err != nil {
		return "", fehler(err)
	}
	defer rows.Close()
	var zeilen []string
	for rows.Next() {
		var was, zahl, letzte string
		if err := rows.Scan(&was, &zahl, &letzte); err != nil {
			return "", fehler(err)
		}
		zeilen = append(zeilen, was+" "+zahl+" "+letzte)
	}
	if err := rows.Err(); err != nil {
		return "", fehler(err)
	}
	slices.Sort(zeilen) // UNION ALL liefert in beliebiger Folge
	fassungen, err := q.echtzeitFassungen(ctx, p, d, plan)
	if err != nil {
		return "", fehler(err)
	}
	return strings.Join(append(zeilen, fassungen...), "\n"), nil
}

var abfrageEchtzeitFassungen = datenbank.Benenne("echtzeit_fassungen")

// echtzeitFassungen nennt die Fassungen, die ladeFremd für Halte und Fahrten und ladeNachfolger für alte Kennungen am Tag d nehmen.
func (q CHQuelle) echtzeitFassungen(ctx context.Context, p *Fahrplan, d Datum, plan Echtzeitplan) ([]string, error) {
	stichtag := time.Unix(d.Basis(p.Zone), 0).Add(plan.Regeln.Fassung)
	var aus []string
	for _, eq := range plan.Quellen {
		if eq.IRIS {
			continue
		}
		if eq.Direkt {
			v, err := q.fassungAm(ctx, p.Quelle, stichtag.UTC())
			if err != nil {
				return nil, err
			}
			aus = append(aus, eq.Name+" "+v)
			continue
		}
		for _, x := range [][2]string{{eq.Halte, ""}, {eq.Fahrten, eq.Strom}} { // wie in ordneZu
			if x[0] == "" {
				continue
			}
			v, err := q.fassungenAm(ctx, x[0], x[1], stichtag)
			if err != nil {
				return nil, err
			}
			aus = append(aus, fmt.Sprintf("%s %s %q %q", eq.Name, x[0], x[1], v))
		}
	}
	return aus, nil
}

// fassungenAm liefert die Fassungen aus fassungenSQL.
func (q CHQuelle) fassungenAm(ctx context.Context, quelle, strom string, stichtag time.Time) (aus []string, err error) {
	rows, err := q.CH.Zeilen(ctx, abfrageEchtzeitFassungen, "WITH "+fassungenSQL+" SELECT * FROM versionen", clickhouse.Named("quelle", quelle), clickhouse.Named("strom", strom), q.stichtagParam(stichtag))
	if err != nil {
		return nil, fmt.Errorf("Fassungen von %s lassen sich nicht lesen: %w", quelle, err)
	}
	defer rows.Close()
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		aus = append(aus, v)
	}
	slices.Sort(aus)
	return aus, rows.Err()
}

var abfrageLadeFremd = datenbank.Benenne("lade_fremd")

// ladeFremd lädt neue Echtzeit einer fremden Quelle und ordnet sie zu: erst die Fahrten mit neuen
// Zeilen, dann je Stapel von zuordnung_stapel Fahrten deren Zeilen (ein ganzer Tag gtfs.de hat über
// 40 Mio. Zeilen; jede Abfrage bleibt kurz, auch wenn die Zuordnung eines Stapels dauert).
func (q CHQuelle) ladeFremd(ctx context.Context, p *Fahrplan, z *Zeitleiste, eq Echtzeitquelle, r Zuordnungsregeln) error {
	ab := time.Unix(int64(z.ladeAb(eq.Name)), 0).UTC()
	var fahrten []string
	var hoechste uint32
	rows, err := q.CH.Zeilen(ctx, abfrageLadeFremd, `SELECT trip_id, toUInt32(toUnixTimestamp(max(abgerufen))) FROM echtzeit_aenderung
		WHERE quelle = ? AND start_datum = ? AND abgerufen >= ? GROUP BY trip_id ORDER BY trip_id`, eq.Name, z.Datum.Zeit(), ab)
	if err != nil {
		return fmt.Errorf("Echtzeit von %s für den %s lässt sich nicht laden: %w", eq.Name, z.Datum, err)
	}
	for rows.Next() {
		var trip string
		var t uint32
		if err := rows.Scan(&trip, &t); err != nil {
			rows.Close()
			return fmt.Errorf("Echtzeit von %s für den %s ist nicht lesbar: %w", eq.Name, z.Datum, err)
		}
		fahrten, hoechste = append(fahrten, trip), max(hoechste, t)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return fmt.Errorf("Echtzeit von %s für den %s: %w", eq.Name, z.Datum, err)
	}
	stapel := slices.Collect(slices.Chunk(fahrten, max(r.Stapel, 1)))
	// der nächste Stapel kommt aus ClickHouse, während der aktuelle zugeordnet wird
	type geladen struct {
		neu map[string][]fremdeZeile
		err error
	}
	vorab := make(chan geladen, 1)
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		defer close(vorab)
		for _, teil := range stapel {
			neu, err := q.fremdeZeilen(ctx, eq.Name, z.Datum, ab, teil)
			select {
			case vorab <- geladen{neu, err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	for i := range stapel {
		g, ok := <-vorab
		if !ok {
			return ctx.Err()
		}
		if g.err != nil {
			return g.err
		}
		neu := g.neu
		bis := uint32(0) // Stand erst nach dem letzten Stapel, und nur so weit, wie die Liste der Fahrten reicht
		if i == len(stapel)-1 {
			bis = hoechste
		}
		if err := z.ordneZu(ctx, p, eq, r, neu, bis, q); err != nil {
			return fmt.Errorf("Zuordnung der Echtzeit von %s für den %s: %w", eq.Name, z.Datum, err)
		}
	}
	return nil
}

var abfrageFremdeZeilen = datenbank.Benenne("fremde_zeilen")

// fremdeZeilen lädt die neuen Zeilen einiger Fahrten einer fremden Quelle, auch die, die seit der Liste der Fahrten ankamen: Die Zuordnung
// soll alles kennen. Der Stand der Quelle bleibt bei der Liste; das nächste Laden liest sie noch einmal, samt denen der anderen Fahrten.
func (q CHQuelle) fremdeZeilen(ctx context.Context, quelle string, tag Datum, ab time.Time, fahrten []string) (map[string][]fremdeZeile, error) {
	rows, err := q.CH.Zeilen(ctx, abfrageFremdeZeilen, `SELECT trip_id, route_id, stop_id, stop_sequence, toUInt32(toUnixTimestamp(abgerufen)),
		ifNull(toUnixTimestamp(an_zeit), toUInt32(0)), ifNull(toUnixTimestamp(ab_zeit), toUInt32(0)),
		an_verspaetung, ab_verspaetung, halt_status, fahrt_status
		FROM echtzeit_aenderung WHERE quelle = ? AND start_datum = ? AND abgerufen >= ? AND trip_id IN (?)`, quelle, tag.Zeit(), ab, fahrten)
	if err != nil {
		return nil, fmt.Errorf("Echtzeit von %s für den %s lässt sich nicht laden: %w", quelle, tag, err)
	}
	defer rows.Close()
	neu := map[string][]fremdeZeile{}
	for rows.Next() {
		var trip string
		var x fremdeZeile
		var an, abz uint32
		var anV, abV *int32
		if err := rows.Scan(&trip, &x.route, &x.stop, &x.seq, &x.t, &an, &abz, &anV, &abV, &x.hst, &x.fst); err != nil {
			return nil, fmt.Errorf("Echtzeit von %s für den %s ist nicht lesbar: %w", quelle, tag, err)
		}
		x.an, x.ab = int64(an), int64(abz)
		if anV != nil {
			x.anV, x.mitAnV = *anV, true
		}
		if abV != nil {
			x.abV, x.mitAbV = *abV, true
		}
		neu[trip] = append(neu[trip], x)
	}
	return neu, rows.Err()
}

// fassungenSQL wählt je Strom einer GTFS-Quelle die Fassung, die zum Stichtag galt: die neueste, die bis dahin
// abgerufen war, sonst die früheste danach. Manche Quellen (gtfs.de) vergeben IDs von Halten und Fahrten mit jeder
// Fassung neu; die Echtzeit eines vergangenen Tages passt nur zu ihrer eigenen. Parameter @quelle, @strom, @stichtag.
const fassungenSQL = `versionen AS (SELECT argMax(version, rang) FROM (SELECT strom, version,
		if(min(abgerufen) <= @stichtag, toInt64(toUnixTimestamp(min(abgerufen))), -toInt64(toUnixTimestamp(min(abgerufen)))) AS rang
		FROM gtfs_version WHERE quelle = @quelle AND position(strom, @strom) > 0 GROUP BY strom, version) GROUP BY strom)`

// stichtagParam: ohne Stichtag gilt die neueste Fassung, mit FahrplanStand die neueste dieses Tages (wie bei SollFahrten).
func (q CHQuelle) stichtagParam(t time.Time) any {
	if t.IsZero() {
		t = q.versionenBis()
	}
	return clickhouse.Named("stichtag", t.UTC())
}

var abfrageFremdeHalte = datenbank.Benenne("fremde_halte")

// FremdeHalte liefert Haltestellen einer GTFS-Quelle aus den Fassungen, die zum Stichtag galten (je ID eine Zeile,
// bei mehreren Angaben stets dieselbe; Nullzeit: neueste Fassung).
func (q CHQuelle) FremdeHalte(ctx context.Context, quelle string, ids []string, stichtag time.Time) ([]FremderHalt, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := q.CH.Zeilen(ctx, abfrageFremdeHalte, `WITH `+fassungenSQL+`
		SELECT stop_id, tupleElement(h, 1), tupleElement(h, 2), tupleElement(h, 3) FROM (SELECT stop_id, min((name, lat, lon)) AS h
		FROM gtfs_haltestelle WHERE quelle = @quelle AND version IN versionen AND stop_id IN (@ids) GROUP BY stop_id)`,
		clickhouse.Named("quelle", quelle), clickhouse.Named("strom", ""), q.stichtagParam(stichtag), clickhouse.Named("ids", ids))
	if err != nil {
		return nil, fmt.Errorf("Haltestellen von %s lassen sich nicht laden: %w", quelle, err)
	}
	defer rows.Close()
	var aus []FremderHalt
	for rows.Next() {
		var h FremderHalt
		if err := rows.Scan(&h.ID, &h.Name, &h.Lat, &h.Lon); err != nil {
			return nil, err
		}
		aus = append(aus, h)
	}
	return aus, rows.Err()
}

var abfrageFremdeLinien = datenbank.Benenne("fremde_linien")

// FremdeLinien liefert Liniennamen (route_short_name) einer GTFS-Quelle aus der Fassung je Strom, die zum
// Stichtag galt (Nullzeit: neueste).
func (q CHQuelle) FremdeLinien(ctx context.Context, quelle, strom string, routeIDs []string, stichtag time.Time) (map[string]string, error) {
	aus := map[string]string{}
	if len(routeIDs) == 0 {
		return aus, nil
	}
	rows, err := q.CH.Zeilen(ctx, abfrageFremdeLinien, `WITH `+fassungenSQL+`
		SELECT route_id, min(short_name) FROM gtfs_linie WHERE quelle = @quelle AND version IN versionen AND route_id IN (@routen) GROUP BY route_id`,
		clickhouse.Named("quelle", quelle), clickhouse.Named("strom", strom), q.stichtagParam(stichtag), clickhouse.Named("routen", routeIDs))
	if err != nil {
		return nil, fmt.Errorf("Linien von %s lassen sich nicht laden: %w", quelle, err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		aus[id] = name
	}
	return aus, rows.Err()
}

var abfrageSollFahrten = datenbank.Benenne("soll_fahrten")

// SollFahrten liefert die Sollfahrten einer GTFS-Quelle (neueste Version je Strom, höchstens vom Tag FahrplanStand) zu Liniennamen, je Inhalt
// und Linie einmal. behalte entscheidet je Fahrt, ob sie in das Ergebnis kommt; so bleibt der Speicher klein.
func (q CHQuelle) SollFahrten(ctx context.Context, quelle string, linien []string, behalte func(*FremdeFahrt) bool) ([]*FremdeFahrt, error) {
	if len(linien) == 0 {
		return nil, nil
	}
	rows, err := q.CH.Zeilen(ctx, abfrageSollFahrten, `WITH `+fassungenSQL+`,
		l AS (SELECT version AS l_version, route_id AS l_route, any(short_name) AS l_name FROM gtfs_linie
		      WHERE quelle = @quelle AND version IN versionen AND short_name IN (@linien) GROUP BY version, route_id),
		f AS (SELECT DISTINCT g.inhalt AS f_inhalt, l.l_name AS f_linie FROM gtfs_fahrt AS g
		      INNER JOIN l ON l.l_version = g.version AND l.l_route = g.route_id
		      WHERE g.quelle = @quelle AND g.version IN versionen AND g.inhalt != 0)
		SELECT f.f_inhalt, f.f_linie, h.stop_sequence, h.stop_id, ifNull(h.an_sek, toInt32(-2147483648)), ifNull(h.ab_sek, toInt32(-2147483648))
		FROM gtfs_fahrtinhalt AS h INNER JOIN f ON f.f_inhalt = h.inhalt
		WHERE h.quelle = @quelle AND h.inhalt IN (SELECT f_inhalt FROM f)
		ORDER BY f.f_inhalt, f.f_linie, h.stop_sequence`,
		clickhouse.Named("strom", ""), q.stichtagParam(time.Time{}), clickhouse.Named("quelle", quelle), clickhouse.Named("linien", linien))
	if err != nil {
		return nil, fmt.Errorf("Sollfahrten von %s lassen sich nicht laden: %w", quelle, err)
	}
	defer rows.Close()
	var aus []*FremdeFahrt
	var akt *FremdeFahrt
	var aktInhalt uint64
	fertig := func() {
		if akt != nil && behalte(akt) {
			aus = append(aus, akt)
		}
	}
	for rows.Next() {
		var inhalt uint64
		var linie string
		var h FremdeHaltzeit
		if err := rows.Scan(&inhalt, &linie, &h.Seq, &h.StopID, &h.An, &h.Ab); err != nil {
			return nil, err
		}
		if akt == nil || inhalt != aktInhalt || linie != akt.Linie {
			fertig()
			akt, aktInhalt = &FremdeFahrt{Linie: linie}, inhalt
		}
		if n := len(akt.Halte); n > 0 && akt.Halte[n-1].Seq == h.Seq {
			continue // doppelte Zeile vor dem Zusammenführen der Teile
		}
		akt.Halte = append(akt.Halte, h)
	}
	fertig()
	return aus, rows.Err()
}

var abfrageFremdeFahrten = datenbank.Benenne("fremde_fahrten")

// FremdeFahrten liefert Sollfahrten einer GTFS-Quelle aus der Fassung je Strom, die zum Stichtag galt (Nullzeit:
// neueste); strom (leer: alle) wählt Ströme, deren Adresse ihn enthält. Steht eine Trip-ID in mehreren Fassungen,
// gilt stets dieselbe (kleinste Fassung).
func (q CHQuelle) FremdeFahrten(ctx context.Context, quelle, strom string, tripIDs []string, stichtag time.Time) (map[string]*FremdeFahrt, error) {
	aus := map[string]*FremdeFahrt{}
	if len(tripIDs) == 0 {
		return aus, nil
	}
	rows, err := q.CH.Zeilen(ctx, abfrageFremdeFahrten, `WITH `+fassungenSQL+`,
		f AS (SELECT fahrt, tupleElement(m, 1) AS f_version, tupleElement(m, 2) AS f_inhalt, tupleElement(m, 3) AS f_linie
		      FROM (SELECT trip_id AS fahrt, min((version, inhalt, route_id)) AS m FROM gtfs_fahrt
		      WHERE quelle = @quelle AND version IN versionen AND trip_id IN (@trips) GROUP BY trip_id))
		SELECT f.fahrt, l.l_name, h.stop_sequence, h.stop_id, ifNull(h.an_sek, toInt32(-2147483648)), ifNull(h.ab_sek, toInt32(-2147483648))
		FROM gtfs_fahrtinhalt AS h
		INNER JOIN f ON f.f_inhalt = h.inhalt
		LEFT JOIN (SELECT version AS l_version, route_id AS l_route, min(short_name) AS l_name FROM gtfs_linie WHERE quelle = @quelle AND version IN versionen GROUP BY version, route_id) AS l
		  ON l.l_version = f.f_version AND l.l_route = f.f_linie
		WHERE h.quelle = @quelle AND h.inhalt IN (SELECT f_inhalt FROM f)
		ORDER BY f.fahrt, h.stop_sequence`,
		clickhouse.Named("quelle", quelle), clickhouse.Named("strom", strom), q.stichtagParam(stichtag), clickhouse.Named("trips", tripIDs))
	if err != nil {
		return nil, fmt.Errorf("Fahrten von %s lassen sich nicht laden: %w", quelle, err)
	}
	defer rows.Close()
	for rows.Next() {
		var trip, linie string
		var h FremdeHaltzeit
		if err := rows.Scan(&trip, &linie, &h.Seq, &h.StopID, &h.An, &h.Ab); err != nil {
			return nil, err
		}
		f := aus[trip]
		if f == nil {
			f = &FremdeFahrt{Linie: linie}
			aus[trip] = f
		}
		if n := len(f.Halte); n > 0 && f.Halte[n-1].Seq == h.Seq {
			continue // doppelte Zeile vor dem Zusammenführen der Teile
		}
		f.Halte = append(f.Halte, h)
	}
	return aus, rows.Err()
}

var abfrageMeldungen = datenbank.Benenne("meldungen")

func (q CHQuelle) Meldungen(ctx context.Context, quellen, fahrten, linien []string, von, bis time.Time) ([]Meldung, error) {
	if len(fahrten) == 0 && len(linien) == 0 {
		return nil, nil
	}
	rows, err := q.CH.Zeilen(ctx, abfrageMeldungen, `SELECT meldung_id, beginn, ende, kopf, text, ursache, wirkung FROM meldung FINAL
		WHERE quelle IN (?) AND (hasAny(fahrten, ?) OR hasAny(linien, ?))
		AND (beginn IS NULL OR beginn <= ?) AND (ende IS NULL OR ende >= ?) AND abgerufen <= ?
		ORDER BY beginn LIMIT 50`, quellen, append(fahrten, ""), append(linien, ""), bis, von, bis)
	if err != nil {
		return nil, fmt.Errorf("Meldungen lassen sich nicht laden: %w", err)
	}
	defer rows.Close()
	var m []Meldung
	for rows.Next() {
		var x Meldung
		if err := rows.Scan(&x.ID, &x.Beginn, &x.Ende, &x.Kopf, &x.Text, &x.Ursache, &x.Wirkung); err != nil {
			return nil, err
		}
		m = append(m, x)
	}
	return m, rows.Err()
}
