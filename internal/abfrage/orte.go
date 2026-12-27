package abfrage

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/oepnvnet/server/internal/datenbank"
)

// Ort ist eine Gemeinde mit ihren Kennzahlen für die Karte im Expertenmodus: Großstädte, Säulen in 3D und Fähnchen.
// Der Standort ist ihr Bahnhof mit den meisten Halten.
type Ort struct {
	Name           string   `json:"name"`
	Bahnhof        string   `json:"bahnhof"`
	Lat            float32  `json:"lat"`
	Lon            float32  `json:"lon"`
	Puenktlichkeit *float64 `json:"puenktlichkeit"`
	Mittel         *float64 `json:"mittel"`
	Ausfall        *float64 `json:"ausfall"`
	Halte          uint64   `json:"halte"`
	MitEchtzeit    uint64   `json:"mit_echtzeit"`
}

// eigeneStadt ist die Form, in der Fakten bis Dezember 2026 kreisfreie Städte mit Namensvettern nennen: „Essen (Kreisfreie
// Stadt Essen)“. Seither heißt die Stadt „Essen“, und nur die Namensvettern tragen ihren Kreis (grenzen.NeueGebiete).
var eigeneStadt = regexp.MustCompile(`^(.+) \((?:Kreisfreie Stadt|Stadtkreis) (.+)\)$`)

func ohneEigeneStadt(gemeinde string) string {
	if m := eigeneStadt.FindStringSubmatch(gemeinde); m != nil && m[1] == m[2] {
		return m[1]
	}
	return gemeinde
}

// gemeindenamen liefert zu Gemeinden beide Formen des Namens, für Fakten von vorher und nachher und für alte Links.
func gemeindenamen(namen []string) []string {
	aus := slices.Clone(namen)
	for _, n := range namen {
		k := ohneEigeneStadt(n)
		for _, x := range []string{k, k + " (Kreisfreie Stadt " + k + ")", k + " (Stadtkreis " + k + ")"} {
			if !slices.Contains(aus, x) && (k != n || !strings.HasSuffix(n, ")")) {
				aus = append(aus, x)
			}
		}
	}
	return aus
}

var (
	abfrageOrteGemeinden = datenbank.Benenne("orte_gemeinden")
	abfrageOrteStandort  = datenbank.Benenne("orte_standort")
)

// Orte liefert die Gemeinden des Ausschnitts mit Pünktlichkeit, mittlerer Verspätung und Ausfallquote, die mit den
// meisten Halten zuerst, höchstens editor.orte_anzahl.
func (d *Dienst) Orte(ctx context.Context, kf Kartenfrage) ([]Ort, error) {
	schluessel, _ := json.Marshal(kf)
	if o := d.ausSpeicher("orte|" + string(schluessel)); o != nil {
		return o.([]Ort), nil
	}
	a, err := d.ausschnitt("puenktlichkeit", kf.ToleranzMin, kf.Von, kf.Bis, kf.Filter, kf.Stunden)
	if err != nil {
		return nil, err
	}
	var kennzahlen []*Kennzahl
	for _, s := range []string{"puenktlichkeit", "mittel", "ausfall"} {
		k, ok := d.v.Kennzahl(s)
		if !ok {
			return nil, eingabe("Die Kennzahl %q fehlt im Verzeichnis; die Orte brauchen sie.", s)
		}
		kennzahlen = append(kennzahlen, k)
	}
	wo, par, err := d.wo(a, "")
	if err != nil {
		return nil, err
	}
	wo = append(wo, "toString(gemeinde) NOT IN ('', 'unbekannt')") // unbekannt: außerhalb der Gemeindegrenzen, meist im Ausland
	par = append(par, clickhouse.Named("grenze", d.e.OrteAnzahl))
	t := d.tabelleFuer(a, kennzahlen, nil, "gemeinde", "station", "station_name", "lat", "lon")
	bedingung := strings.Join(wo, " AND ")
	var orte []Ort
	lage := map[string]Ort{}
	err = d.nebeneinander(ctx, []func(context.Context) error{
		func(ctx context.Context) error {
			rows, err := d.l.Zeilen(ctx, abfrageOrteGemeinden, "SELECT toString(gemeinde) AS g, "+alsZahl(t.ausdruck(kennzahlen[0]))+", "+alsZahl(t.ausdruck(kennzahlen[1]))+", "+
				alsZahl(t.ausdruck(kennzahlen[2]))+", "+t.halte+" AS anz_halte, "+t.mit+" FROM "+t.name+" WHERE "+bedingung+
				" GROUP BY g ORDER BY anz_halte DESC, g LIMIT @grenze", par...)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var o Ort
				if err := rows.Scan(&o.Name, &o.Puenktlichkeit, &o.Mittel, &o.Ausfall, &o.Halte, &o.MitEchtzeit); err != nil {
					return err
				}
				o.Puenktlichkeit, o.Mittel, o.Ausfall = endlich(o.Puenktlichkeit), endlich(o.Mittel), endlich(o.Ausfall)
				orte = append(orte, o)
			}
			return rows.Err()
		},
		// Standort: je Gemeinde der Bahnhof mit den meisten Halten (bei Gleichstand der Name zuerst im Alphabet)
		func(ctx context.Context) error {
			rows, err := d.l.Zeilen(ctx, abfrageOrteStandort, "SELECT g, argMax(name, (h, -cityHash64(name))), argMax(la, (h, -cityHash64(name))), argMax(lo, (h, -cityHash64(name))) FROM ("+
				"SELECT toString(gemeinde) AS g, any(station_name) AS name, any(lat) AS la, any(lon) AS lo, "+t.halte+" AS h FROM "+t.name+" WHERE "+bedingung+
				" GROUP BY g, station) GROUP BY g", par...)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var o Ort
				if err := rows.Scan(&o.Name, &o.Bahnhof, &o.Lat, &o.Lon); err != nil {
					return err
				}
				lage[o.Name] = o
			}
			return rows.Err()
		},
	})
	if err != nil {
		return nil, err
	}
	fertig := make([]Ort, 0, len(orte))
	for _, o := range orte {
		l, ok := lage[o.Name]
		if !ok {
			continue // ohne Bahnhof keine Lage auf der Karte
		}
		o.Bahnhof, o.Lat, o.Lon = l.Bahnhof, l.Lat, l.Lon
		o.Name = ohneEigeneStadt(o.Name)
		fertig = append(fertig, o)
	}
	d.inSpeicher("orte|"+string(schluessel), fertig, a.von.Format(time.DateOnly), a.bis.Format(time.DateOnly))
	return fertig, nil
}
