package abfrage

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/oepnvnet/server/internal/datenbank"
)

// NetzHalt ist ein Halt der Auswahl mit Lage und Kennzahlen. Steige eines Halts (eigene Kennungen, gleicher Name)
// zählen zusammen; Station ist der Name.
type NetzHalt struct {
	Station        string   `json:"station"`
	Name           string   `json:"name"`
	Lat            float64  `json:"lat"`
	Lon            float64  `json:"lon"`
	Halte          uint64   `json:"halte"` // Ankünfte im Zeitraum; 0: liegt nur auf dem Laufweg laut Fahrplan
	Puenktlichkeit *float64 `json:"puenktlichkeit"`
	Mittel         *float64 `json:"mittel"`
}

// NetzKante verbindet zwei aufeinanderfolgende Halte (Nummern in Netz.Halte, A < B), gleich in welcher Richtung.
type NetzKante struct {
	A       int          `json:"a"`
	B       int          `json:"b"`
	Fahrten uint64       `json:"fahrten"`
	Weg     [][2]float64 `json:"weg,omitempty"` // [lon, lat] von Halt A nach B auf Gleis oder Verlauf; leer: gerade
}

// Netz ist die Auswahl auf der Karte: ihre Halte und, bei Linien und Zügen, die Strecken dazwischen.
type Netz struct {
	Halte   []NetzHalt  `json:"halte"`
	Kanten  []NetzKante `json:"kanten"`
	Gekappt bool        `json:"gekappt"` // mehr Halte oder Strecken als die Grenzen, gezeigt die meistbefahrenen
}

// netzHalt fasst die Steige eines Halts zusammen: gleicher Name. Der Fahrplan nennt Halte mit demselben Namen.
const netzHalt = "station_name"

// Netz liefert die Halte der Auswahl mit Pünktlichkeit und Verspätung und die Strecken zwischen aufeinanderfolgenden
// Halten mit ihrem Weg. Die Strecken kommen aus dem Fahrplan (Laufwege der Fahrten, die die Auswahl berühren), damit
// auch Halte erscheinen, die eine laufende Fahrt noch vor sich hat. Wählt der Filter eine Dimension aus
// editor.netz_laufweg_dimensionen (Linie, Zug), zeigt das Netz den ganzen Laufweg; sonst (Bahnhof, Ort) nur die Halte
// der Auswahl und die Strecken zwischen ihnen.
func (d *Dienst) Netz(ctx context.Context, kf Kartenfrage) (*Netz, error) {
	if len(kf.Filter) == 0 {
		return nil, eingabe("Für die Karte fehlt eine Auswahl. Links einen Bahnhof, einen Ort, eine Linie oder einen Zug wählen.")
	}
	roh, _ := json.Marshal(kf)
	schluessel := "netz|" + string(roh)
	if n := d.ausSpeicher(schluessel); n != nil {
		return n.(*Netz), nil
	}
	a, err := d.ausschnitt("puenktlichkeit", kf.ToleranzMin, kf.Von, kf.Bis, kf.Filter)
	if err != nil {
		return nil, err
	}
	mittel, ok := d.v.Kennzahl("mittel")
	if !ok {
		return nil, eingabe("Die Kennzahl „mittel“ fehlt im Verzeichnis. Das Verzeichnis des Editors prüfen.")
	}
	if err := d.belegeWartend(ctx); err != nil {
		return nil, err
	}
	defer d.frei()
	wo, par, err := d.wo(a, "")
	if err != nil {
		return nil, err
	}
	bedingung := strings.Join(wo, " AND ")
	werte, err := d.netzWerte(ctx, bedingung, a, mittel, par)
	if err != nil {
		return nil, err
	}
	// Linie oder Zug: alle Fahrten laut Fahrplan, gleich an welchem Tag; sonst die Fahrten der Ankünfte im Zeitraum
	fahrten, verlauf := ankunftFahrten("''", bedingung), "" // verlauf: Fahrten für die Verläufe (leer: dieselben)
	if f, dim, ok := laufwegFilter(kf.Filter); ok {
		pv, err := d.planVersion(ctx)
		if err != nil {
			return nil, err
		}
		ausdruck, ok := d.v.Dimension(dim)
		linie, ok2 := d.v.Dimension("linie")
		if !ok || !ok2 {
			return nil, eingabe("Die Dimensionen „%s“ und „linie“ fehlen im Verzeichnis. Das Verzeichnis des Editors prüfen.", dim)
		}
		par = append(par, clickhouse.Named("pv", pv), clickhouse.Named("netz_werte", f.Werte), clickhouse.Named("namen_von", d.namenVon(a.bis)))
		// Fahrten, die in den Ankünften so heißen, und die übrigen Fahrten ihrer Linien (auch künftige); dazu Fahrten,
		// die laut Fahrplan so heißen
		inAnkunft := "SELECT fahrt FROM ankunft_aktuell WHERE tag BETWEEN @namen_von AND @bis AND quelle = @plan AND toString(" + ausdruck.Ausdruck + ") IN (@netz_werte)"
		l := "toString(" + linie.Ausdruck + ")"
		if dim == "linie" {
			// Name erst umbenennen: ClickHouse sähe in WHERE sonst den Alias '' AS l
			ausAnkunft := "t.route_id IN (SELECT route_id FROM gtfs_fahrt WHERE quelle = @plan AND version = @pv AND trip_id IN (" + inAnkunft + "))"
			vorab := ausAnkunft + " OR t.route_id IN (" + planLinienMitNamen + ")"
			fahrten = "SELECT fahrt, '' AS l FROM (SELECT fahrt, l AS name FROM (" + planFahrten(ausAnkunft+" OR "+planLinie+" IN (@netz_werte)", vorab, l) + ")) WHERE name IN (@netz_werte)"
			verlauf = planKandidaten(vorab)
		} else {
			// vorab: der Zug endet auf „ Nummer“ (planZug), das prüft gtfs_fahrt allein
			vorab := "t.trip_id IN (" + inAnkunft + ") OR (t.short_name != '' AND arrayExists(w -> endsWith(w, concat(' ', t.short_name)), @netz_werte))"
			fahrten = "SELECT fahrt, '' AS l FROM (" + planFahrten("t.trip_id IN ("+inAnkunft+") OR "+planZug+" IN (@netz_werte)", vorab, l) + ")"
			verlauf = planKandidaten(vorab)
		}
	}
	plan, err := d.planNetz(ctx, fahrten, verlauf, par)
	if err != nil {
		return nil, err
	}
	wege, err := d.planWege(ctx, plan)
	if err != nil {
		return nil, err
	}
	laufweg := slices.ContainsFunc(kf.Filter, func(f Filter) bool { return slices.Contains(d.e.NetzLaufwegDimensionen, f.Dimension) })
	n := &Netz{Kanten: []NetzKante{}}
	var nummer map[string]int
	var gekapptH bool
	n.Halte, nummer, gekapptH = d.baueHalte(plan.halte, werte, !laufweg)
	n.Gekappt = plan.gekappt || gekapptH
	for k, f := range plan.kanten {
		ia, okA := nummer[k.x]
		ib, okB := nummer[k.y]
		if okA && okB {
			x, y := k.x, k.y
			if ia > ib {
				ia, ib, x, y = ib, ia, y, x
			}
			n.Kanten = append(n.Kanten, NetzKante{A: ia, B: ib, Fahrten: f, Weg: wegFuer(wege, x, y)})
		}
	}
	slices.SortFunc(n.Kanten, func(x, y NetzKante) int {
		return cmp.Or(cmp.Compare(y.Fahrten, x.Fahrten), cmp.Compare(x.A, y.A), cmp.Compare(x.B, y.B))
	})
	if len(n.Kanten) > d.e.NetzMaxKanten {
		n.Kanten, n.Gekappt = n.Kanten[:d.e.NetzMaxKanten], true
	}
	d.inSpeicher(schluessel, n, a.bis.Format(time.DateOnly))
	return n, nil
}

// laufwegFilter erkennt eine Auswahl mit genau einer Linie oder einem Zug (ist) und nennt ihre Dimension; weitere
// Filter (etwa Gattung) gelten für die Werte an den Halten.
func laufwegFilter(filter []Filter) (Filter, string, bool) {
	var treffer []Filter
	for _, f := range filter {
		if f.Operator == "ist" && (f.Dimension == "linie" || f.Dimension == "zugnummer") {
			treffer = append(treffer, f)
		}
	}
	if len(treffer) != 1 {
		return Filter{}, "", false
	}
	return treffer[0], treffer[0].Dimension, true
}

var abfrageNetzWerte = datenbank.Benenne("netz_werte")

// netzWerte liefert je Halt (Name) die Werte der Ankünfte, die bedingung erfüllen.
func (d *Dienst) netzWerte(ctx context.Context, bedingung string, a *ausschnitt, mittel *Kennzahl, par []any) (map[string]NetzHalt, error) {
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageNetzWerte, "SELECT "+netzHalt+" AS h, toFloat64(avg(lat)), toFloat64(avg(lon)), count() AS n, "+
		alsZahl(rohTabelle.ausdruck(a.k))+", "+alsZahl(rohTabelle.ausdruck(mittel))+
		" FROM ankunft_aktuell WHERE "+bedingung+" AND lat != 0 GROUP BY h ORDER BY n DESC LIMIT @netz_halte",
		append(par, clickhouse.Named("netz_halte", d.e.NetzMaxHalte))...)
	if err != nil {
		return nil, uebersetze(err)
	}
	defer rows.Close()
	werte := map[string]NetzHalt{}
	for rows.Next() {
		var h NetzHalt
		if err := rows.Scan(&h.Name, &h.Lat, &h.Lon, &h.Halte, &h.Puenktlichkeit, &h.Mittel); err != nil {
			return nil, uebersetze(err)
		}
		h.Station, h.Puenktlichkeit, h.Mittel = h.Name, endlich(h.Puenktlichkeit), endlich(h.Mittel)
		werte[h.Name] = h
	}
	if err := rows.Err(); err != nil {
		return nil, uebersetze(err)
	}
	return werte, nil
}

// planHalt ist ein Halt auf den Laufwegen: Lage im Mittel seiner Steige, Fahrten, die dort halten.
type planHalt struct {
	lat, lon float64
	steige   int
	fahrten  uint64
}

// planKante ist ein Paar aufeinanderfolgender Halte (x vor y im Alphabet) einer Linie l.
type planKante struct{ x, y, l string }

// verlaufSchluessel nennt einen Verlauf: Version der Verläufe und shape_id.
type verlaufSchluessel struct{ version, shape string }

// musterHalt ist ein Halt eines Fahrtmusters: Name, Station (parent_station, sonst stop_id; Schlüssel der
// Streckendatei) und Lage des Steigs.
type musterHalt struct {
	name, station string
	lat, lon      float64
}

// planMuster ist ein Fahrtmuster einer Linie: die Halte in Reihenfolge, ein Verlauf und die Zahl der Fahrten.
type planMuster struct {
	l       string
	fahrten uint64
	shape   verlaufSchluessel
	halte   []musterHalt
}

// planErgebnis sind die Laufwege aus dem Fahrplan: Halte nach Namen, Strecken je Linie mit der Zahl der Fahrten und
// die Muster, aus denen beides stammt.
type planErgebnis struct {
	halte   map[string]*planHalt
	kanten  map[planKante]uint64
	muster  []planMuster
	gekappt bool
}

// sqlPlan liest die Laufwege aus dem Fahrplan: je Linie und Fahrtmuster (inhalt) die Halte in Reihenfolge, für die
// Fahrten aus %[1]s (Abfrage mit den Spalten fahrt und l, siehe ankunftFahrten und planFahrten). z zählt die Fahrten je
// Muster. %[2]s wählt die trip_id, deren Verläufe gelesen werden: dieselben Fahrten oder eine billige Obermenge
// (planKandidaten), damit die Auswahl der Fahrten nicht zweimal läuft.
// Dazu je Muster ein Verlauf (shape) der Fahrten aus gtfs_fahrtverlauf, verknüpft über die trip_id: der Rohspeicher
// packt Zips neu, die Version der Verläufe kann deshalb von der des Fahrplans abweichen.
const sqlPlan = `SELECT p.l, p.inhalt, p.z, i.stop_sequence, h.name, h.station, h.lat, h.lon, p.shape, p.sversion
FROM gtfs_fahrtinhalt AS i
INNER JOIN (
  SELECT t.inhalt AS inhalt, any(t.version) AS version, a.l AS l, count() AS z,
    minIf(v.shape_id, v.shape_id != '') AS shape, argMinIf(v.version, v.shape_id, v.shape_id != '') AS sversion
  FROM gtfs_fahrt AS t
  INNER JOIN (%[1]s) AS a ON a.fahrt = t.trip_id
  LEFT JOIN (SELECT trip_id, shape_id, version FROM gtfs_fahrtverlauf
    WHERE quelle = @plan AND trip_id IN (%[2]s)) AS v ON v.trip_id = t.trip_id
  WHERE t.quelle = @plan
  GROUP BY inhalt, l
) AS p ON p.inhalt = i.inhalt
INNER JOIN (SELECT version, stop_id, name, if(parent_station != '', parent_station, stop_id) AS station, lat, lon
  FROM gtfs_haltestelle WHERE quelle = @plan AND lat != 0) AS h ON h.version = p.version AND h.stop_id = i.stop_id
WHERE i.quelle = @plan
ORDER BY p.l, p.inhalt, i.stop_sequence
LIMIT @netz_planzeilen`

// ankunftFahrten wählt die Fahrten, deren Ankünfte bedingung erfüllen, mit der Linie l (Ausdruck auf ankunft).
func ankunftFahrten(l, bedingung string) string {
	return "SELECT DISTINCT fahrt, " + l + " AS l FROM ankunft_aktuell WHERE " + bedingung + " AND quelle = @plan"
}

// planLinie und planZug bilden Linie und Zug aus dem Fahrplan wie die Auskunft sie in ankunft schreibt (Kurzname,
// sonst Langname; Betreiber) und die Dimensionen linie und zugnummer sie zeigen.
const (
	planLinie = "concat(if(r.short_name != '', r.short_name, r.long_name), ' · ', b.name)"
	planZug   = "concat(if(r.short_name != '', r.short_name, r.long_name), ' ', t.short_name)"
)

// planVerbund verbindet gtfs_fahrt t mit gtfs_linie r und gtfs_betreiber b.
const planVerbund = " FROM gtfs_fahrt AS t" +
	" INNER JOIN gtfs_linie AS r ON r.quelle = t.quelle AND r.version = t.version AND r.route_id = t.route_id" +
	" LEFT JOIN gtfs_betreiber AS b ON b.quelle = r.quelle AND b.version = r.version AND b.agency_id = r.agency_id"

// planFahrten wählt alle Fahrten der Fahrplanversion @pv, die bedingung erfüllen (Spalten von t, r, b), unabhängig
// vom Tag, auch Fahrten, die noch bevorstehen; Spalten fahrt, l, linie (Name ohne Betreiber), route_type, headsign.
// Der Name l folgt den Ankünften, wo die Auskunft die Gattung aus IRIS ergänzt („25“ heißt dort „ICE 25“): dieselbe
// Fahrt in den Ankünften von @namen_von bis @bis (editor.netz_namen_tage), sonst der häufigste Name der Fahrten
// derselben Linie (route_id) dort, sonst der Name laut Fahrplan. ankunftL ist der Linienausdruck auf ankunft.
//
// vorab ist eine Bedingung nur auf gtfs_fahrt t, die alle Fahrten der bedingung umfasst: Sie grenzt die rund 2,9 Mio.
// Fahrten des Fahrplans ein, bevor Linie und Betreiber dazukommen, und wählt die Fahrten für die Namen aus den
// Ankünften. Den häufigsten Namen je Linie liefert eine Fensterfunktion über dieselben Zeilen. (11.10.2026: vorher
// verband die Abfrage den ganzen Fahrplan viermal mit Linie und Betreiber, je 0,2 s; Netz einer Linie 3–3,6 s.)
func planFahrten(bedingung, vorab, ankunftL string) string {
	// vorab nennt nur Spalten von t: ClickHouse prüft es beim Lesen von gtfs_fahrt, vor dem Verbinden
	wo := " WHERE t.quelle = @plan AND t.version = @pv AND (" + vorab + ")"
	if bedingung != vorab {
		wo += " AND (" + bedingung + ")"
	}
	innen := "SELECT t.trip_id AS fahrt, t.route_id AS route, " + planLinie + " AS pl, ta.l AS al, t.headsign AS headsign, r.route_type AS route_type" +
		planVerbund +
		" LEFT JOIN (SELECT fahrt AS id, any(" + ankunftL + ") AS l FROM ankunft_aktuell WHERE tag BETWEEN @namen_von AND @bis AND quelle = @plan" +
		" AND fahrt IN (" + planKandidaten(vorab) + ") GROUP BY fahrt) AS ta ON ta.id = t.trip_id" + wo
	return "SELECT DISTINCT fahrt, l, arrayElement(splitByString(' · ', l), 1) AS linie, route_type, headsign FROM (" +
		"SELECT fahrt, if(al != '', al, if(lm != '', lm, pl)) AS l, route_type, headsign FROM (" +
		"SELECT x.fahrt AS fahrt, x.al AS al, x.pl AS pl, x.route_type AS route_type, x.headsign AS headsign," +
		" arrayElement(topKIf(1)(x.al, x.al != '') OVER (PARTITION BY x.route), 1) AS lm FROM (" + innen + ") AS x))"
}

// planKandidaten wählt die trip_id der Fahrplanversion, die vorab erfüllen (eine billige Obermenge der Fahrten).
func planKandidaten(vorab string) string {
	return "SELECT t.trip_id FROM gtfs_fahrt AS t WHERE t.quelle = @plan AND t.version = @pv AND (" + vorab + ")"
}

// planLinienMitNamen wählt die route_id der Linien, die laut Fahrplan einen der Namen @netz_werte tragen (klein:
// nur Linien und Betreiber, ohne Fahrten).
const planLinienMitNamen = "SELECT r.route_id FROM gtfs_linie AS r" +
	" LEFT JOIN gtfs_betreiber AS b ON b.quelle = r.quelle AND b.version = r.version AND b.agency_id = r.agency_id" +
	" WHERE r.quelle = @plan AND r.version = @pv AND " + planLinie + " IN (@netz_werte)"

// namenVon ist der erste Tag, aus dessen Ankünften die Namen der Fahrten kommen (editor.netz_namen_tage bis bis).
func (d *Dienst) namenVon(bis time.Time) string {
	return bis.AddDate(0, 0, -(d.e.NetzNamenTage - 1)).Format(time.DateOnly)
}

var abfragePlanVersion = datenbank.Benenne("plan_version")

// planVersion liefert die neueste Version des Fahrplans editor.netz_fahrplan.
func (d *Dienst) planVersion(ctx context.Context) (string, error) {
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfragePlanVersion, "SELECT version FROM gtfs_version WHERE quelle = @plan ORDER BY abgerufen DESC LIMIT 1",
		clickhouse.Named("plan", d.e.NetzFahrplan))
	if err != nil {
		return "", uebersetze(err)
	}
	defer rows.Close()
	v := ""
	if rows.Next() {
		if err := rows.Scan(&v); err != nil {
			return "", uebersetze(err)
		}
	}
	if err := rows.Err(); err != nil {
		return "", uebersetze(err)
	}
	if v == "" {
		return "", eingabe("Vom Fahrplan %s ist noch keine Version verarbeitet. Später erneut versuchen oder editor.netz_fahrplan prüfen.", d.e.NetzFahrplan)
	}
	return v, nil
}

var abfragePlanNetz = datenbank.Benenne("plan_netz")

// planNetz liest die Laufwege der Fahrten aus fahrten (ankunftFahrten oder planFahrten) aus dem Fahrplan
// editor.netz_fahrplan: Halte (nach Namen), Strecken je Linie mit der Zahl der Fahrten und die Fahrtmuster. gekappt:
// mehr Zeilen als editor.netz_max_planzeilen, die Laufwege sind dann unvollständig.
// verlauf wählt die trip_id für die Verläufe (leer: die Fahrten selbst).
func (d *Dienst) planNetz(ctx context.Context, fahrten, verlauf string, par []any) (*planErgebnis, error) {
	if verlauf == "" {
		verlauf = "SELECT fahrt FROM (" + fahrten + ")"
	}
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfragePlanNetz, fmt.Sprintf(sqlPlan, fahrten, verlauf),
		append(par, clickhouse.Named("plan", d.e.NetzFahrplan), clickhouse.Named("netz_planzeilen", d.e.NetzMaxPlanzeilen))...)
	if err != nil {
		return nil, uebersetze(err)
	}
	defer rows.Close()
	e := &planErgebnis{halte: map[string]*planHalt{}, kanten: map[planKante]uint64{}}
	var (
		vorI   uint64
		vorS   uint32
		zeilen int
		m      *planMuster
	)
	for rows.Next() {
		var ln, shape, sversion string
		var h musterHalt
		var inhalt, z uint64
		var seq uint32
		if err := rows.Scan(&ln, &inhalt, &z, &seq, &h.name, &h.station, &h.lat, &h.lon, &shape, &sversion); err != nil {
			return nil, uebersetze(err)
		}
		zeilen++
		if m == nil || ln != m.l || inhalt != vorI {
			e.muster = append(e.muster, planMuster{l: ln, fahrten: z, shape: verlaufSchluessel{sversion, shape}})
			m = &e.muster[len(e.muster)-1]
		} else if seq == vorS {
			continue // doppelte Zeile, bevor die Tabelle zusammengeführt ist
		}
		vorI, vorS = inhalt, seq
		ph := e.halte[h.name]
		if ph == nil {
			ph = &planHalt{}
			e.halte[h.name] = ph
		}
		ph.lat += h.lat
		ph.lon += h.lon
		ph.steige++
		if n := len(m.halte); n == 0 || m.halte[n-1].name != h.name {
			ph.fahrten += z
			if n > 0 {
				vor := m.halte[n-1].name
				e.kanten[planKante{min(vor, h.name), max(vor, h.name), ln}] += z
			}
			m.halte = append(m.halte, h)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, uebersetze(err)
	}
	for _, h := range e.halte {
		h.lat /= float64(h.steige)
		h.lon /= float64(h.steige)
	}
	e.gekappt = zeilen >= d.e.NetzMaxPlanzeilen
	return e, nil
}

// baueHalte vereinigt die Halte der Laufwege mit den Werten aus den Ankünften (nurWerte: nur Halte mit Ankünften in
// der Auswahl), die meistbefahrenen zuerst, höchstens editor.netz_max_halte. Lage aus dem Fahrplan, sonst aus den
// Ankünften.
func (d *Dienst) baueHalte(plan map[string]*planHalt, werte map[string]NetzHalt, nurWerte bool) ([]NetzHalt, map[string]int, bool) {
	type eintrag struct {
		h       NetzHalt
		fahrten uint64
	}
	var alle []eintrag
	for name, w := range werte {
		e := eintrag{h: w}
		if p, ok := plan[name]; ok {
			e.h.Lat, e.h.Lon, e.fahrten = p.lat, p.lon, p.fahrten
		}
		alle = append(alle, e)
	}
	if !nurWerte {
		for name, p := range plan {
			if _, ok := werte[name]; !ok {
				alle = append(alle, eintrag{h: NetzHalt{Station: name, Name: name, Lat: p.lat, Lon: p.lon}, fahrten: p.fahrten})
			}
		}
	}
	slices.SortFunc(alle, func(x, y eintrag) int {
		return cmp.Or(cmp.Compare(y.h.Halte, x.h.Halte), cmp.Compare(y.fahrten, x.fahrten), strings.Compare(x.h.Name, y.h.Name))
	})
	gekappt := len(alle) > d.e.NetzMaxHalte
	if gekappt {
		alle = alle[:d.e.NetzMaxHalte]
	}
	halte, nummer := make([]NetzHalt, len(alle)), make(map[string]int, len(alle))
	for i, e := range alle {
		halte[i], nummer[e.h.Name] = e.h, i
	}
	return halte, nummer, gekappt
}
