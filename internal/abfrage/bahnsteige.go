package abfrage

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/oepnvnet/server/internal/datenbank"
)

// Bahnsteige eines Bahnhofs aus NeTEx (OpenStation, DB InfraGO): Höhe, Länge, Breite, Dach, Licht und
// Barrierefreiheit je Bahnsteig, dazu seine Gleise und Abschnitte. Der Bahnhof findet seine NeTEx-Einträge wie die
// Gleiswechsel über die EVA-Nummern (evasFuer). Es gelten die Zeilen der jüngsten Abrufzeit je Bahnhof.

// Bahnsteig ist ein Bahnsteig mit seinen Angaben; leere Texte und null heißen „nicht angegeben“.
type Bahnsteig struct {
	Name           string   `json:"name"`
	Art            string   `json:"art"` // railIslandPlatform (Mittelbahnsteig), railPlatform (Seitenbahnsteig) …
	Gleise         []string `json:"gleise"`
	Abschnitte     []string `json:"abschnitte"`
	HoeheCm        *uint16  `json:"hoehe_cm"`
	LaengeM        *float32 `json:"laenge_m"`
	BreiteM        *float32 `json:"breite_m"`
	Lage           string   `json:"lage"` // outdoors, covered, indoors, mixed
	Licht          string   `json:"licht"`
	Stufenfrei     string   `json:"stufenfrei"` // true, false, partial, unknown
	Rollstuhl      string   `json:"rollstuhl"`
	Leitsystem     string   `json:"leitsystem"`
	Ansagen        string   `json:"ansagen"`
	Anzeigen       string   `json:"anzeigen"`
	EbenerEinstieg string   `json:"ebener_einstieg"`
	Wetterschutz   bool     `json:"wetterschutz"`
}

// Bahnsteige ist die Antwort für einen Bahnhof.
type Bahnsteige struct {
	Bahnhof  string      `json:"bahnhof"`
	Gefunden bool        `json:"gefunden"`
	Hinweis  string      `json:"hinweis"`
	Steige   []Bahnsteig `json:"steige"`
}

var abfrageBahnsteigeAm = datenbank.Benenne("bahnsteige_am")

// BahnsteigeAm liefert die Bahnsteige des Bahnhofs der Frage.
func (d *Dienst) BahnsteigeAm(ctx context.Context, f Musterfrage) (*Bahnsteige, error) {
	von, bis, err := d.musterZeitraum(f)
	if err != nil {
		return nil, err
	}
	b := strings.TrimSpace(f.Bahnhof)
	if b == "" {
		return nil, eingabe("Bahnhof fehlt. Einen Bahnhof aus der Suche wählen, etwa „Hamburg Hbf“.")
	}
	schluessel := "bahnsteige|" + von + "|" + bis + "|" + b
	if s := d.ausSpeicher(schluessel); s != nil {
		return s.(*Bahnsteige), nil
	}
	if err := d.belegeWartend(ctx); err != nil {
		return nil, err
	}
	defer d.frei()
	ant := &Bahnsteige{Bahnhof: b, Steige: []Bahnsteig{}}
	lat, lon, err := d.bahnhofLage(ctx, b, von, bis)
	if err != nil {
		return nil, err
	}
	evas, err := d.evasFuer(ctx, b, lat, lon)
	if err != nil {
		return nil, err
	}
	if len(evas) == 0 {
		ant.Hinweis = fmt.Sprintf("Für %s liegen keine Angaben zu Bahnsteigen vor. Sie kommen von der DB InfraGO und gibt es nur für Bahnhöfe der DB.", b)
		d.inSpeicher(schluessel, ant, von, bis)
		return ant, nil
	}
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageBahnsteigeAm, `WITH b AS (SELECT stopplace_id FROM netex_bahnhof WHERE stopplace_id IN (SELECT stopplace_id FROM netex_bahnhof WHERE eva IN (@evas))
    GROUP BY stopplace_id HAVING argMax(vorhanden, abgerufen) = 1),
  j AS (SELECT stopplace_id, max(abgerufen) AS ab FROM netex_steig WHERE stopplace_id IN (SELECT stopplace_id FROM b) GROUP BY stopplace_id)
SELECT s.name, s.art, s.gleise, s.abschnitte, s.hoehe_cm, s.laenge_m, s.breite_m, s.lage, s.licht, s.stufenfrei, s.rollstuhl,
  s.leitsystem, s.ansagen, s.anzeigen, s.ebener_einstieg, s.wetterschutz
FROM netex_steig AS s INNER JOIN j ON j.stopplace_id = s.stopplace_id AND j.ab = s.abgerufen`, clickhouse.Named("evas", evas))
	if err != nil {
		return nil, uebersetze(err)
	}
	defer rows.Close()
	for rows.Next() {
		var x Bahnsteig
		var schutz uint8
		if err := rows.Scan(&x.Name, &x.Art, &x.Gleise, &x.Abschnitte, &x.HoeheCm, &x.LaengeM, &x.BreiteM, &x.Lage, &x.Licht, &x.Stufenfrei,
			&x.Rollstuhl, &x.Leitsystem, &x.Ansagen, &x.Anzeigen, &x.EbenerEinstieg, &schutz); err != nil {
			return nil, uebersetze(err)
		}
		x.Wetterschutz = schutz == 1
		ant.Steige = append(ant.Steige, x)
	}
	if err := rows.Err(); err != nil {
		return nil, uebersetze(err)
	}
	slices.SortStableFunc(ant.Steige, func(a, c Bahnsteig) int { return vergleicheGleise(a, c) })
	ant.Gefunden = len(ant.Steige) > 0
	if ant.Gefunden {
		ant.Hinweis = "Angaben der DB InfraGO (OpenStation, NeTEx), Höhe über Schienenoberkante."
	} else {
		ant.Hinweis = fmt.Sprintf("Die DB InfraGO nennt für %s noch keine Bahnsteige. Die Angaben kommen einmal am Tag.", b)
	}
	d.inSpeicher(schluessel, ant, von, bis)
	return ant, nil
}

// vergleicheGleise ordnet nach der ersten Gleisnummer (Zahl vor Buchstabe), Bahnsteige ohne Gleis ans Ende.
func vergleicheGleise(a, b Bahnsteig) int {
	ka, kb := gleisSchluessel(a), gleisSchluessel(b)
	if ka.ohne != kb.ohne {
		if ka.ohne {
			return 1
		}
		return -1
	}
	if ka.n != kb.n {
		return ka.n - kb.n
	}
	return strings.Compare(ka.rest, kb.rest)
}

type gleisKey struct {
	ohne bool
	n    int
	rest string
}

func gleisSchluessel(s Bahnsteig) gleisKey {
	g := s.Name
	if len(s.Gleise) > 0 {
		g = s.Gleise[0]
	}
	i := strings.IndexFunc(g, func(r rune) bool { return r >= '0' && r <= '9' })
	if i < 0 {
		return gleisKey{ohne: true, rest: g}
	}
	j := i
	for j < len(g) && g[j] >= '0' && g[j] <= '9' {
		j++
	}
	n, _ := strconv.Atoi(g[i:j])
	return gleisKey{n: n, rest: g}
}
