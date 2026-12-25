package abfrage

import (
	"context"
	"math"
	"slices"
	"strings"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/oepnvnet/server/internal/datenbank"
)

// Strecke in der Sicht „Zahlen“: je Gattung, wie weit ihre Fahrten laut Plan fuhren, dazu die Pünktlichkeit nach Länge
// der Fahrt und nach Lage des Halts in der Fahrt. Die Länge jeder Fahrt rechnet die Auskunft einmal je Fahrplan
// (rekonstruktion.FahrtStrecke: Gleise und Straßen aus OpenStreetMap, sonst Luftlinie); hier kommen nur die Fahrten des
// Tages aus ClickHouse dazu.

// FahrtLaenge ist die geplante Länge einer Fahrt, mit dem Hash ihrer trip_id gefunden.
type FahrtLaenge func(hash uint64) (meter, wegMeter float64, dauerS int32, ok bool)

// MitStrecken gibt den Zahlen die Längen der Fahrten; bereit meldet, ob sie zum aktuellen Fahrplan gerechnet sind.
func (d *Dienst) MitStrecken(bereit func() bool, laenge FahrtLaenge) {
	d.streckeBereit, d.fahrtLaenge = bereit, laenge
}

// ZahlenStrecke ergänzt eine Gattung um ihre Strecke. Kilometer laut Plan; null, wenn keine Fahrt eine Länge hat.
type ZahlenStrecke struct {
	KmGeplant     *float64 `json:"km_geplant"`      // alle Fahrten mit Länge, auch ausgefallene
	KmGefahren    *float64 `json:"km_gefahren"`     // ohne ausgefallene Fahrten; teilweise ausgefallene nach dem Anteil bedienter Halte
	FahrtKmMittel *float64 `json:"fahrt_km_mittel"` // mittlere Länge einer Fahrt
	FahrtKmMedian *float64 `json:"fahrt_km_median"`
	HaltAbstandKm *float64 `json:"halt_abstand_km"` // mittlerer Abstand aufeinanderfolgender Halte: km_geplant / (Halte − Fahrten)
	TempoKmh      *float64 `json:"tempo_kmh"`       // Reisegeschwindigkeit laut Plan: km_geplant / Fahrzeit laut Plan
	// Anteil der Kilometer, die entlang Gleis oder Straße gemessen sind (Prozent); der Rest ist Luftlinie
	KmWegAnteil       *float64 `json:"km_weg_anteil"`
	FahrtenMitStrecke uint64   `json:"fahrten_mit_strecke"` // Fahrten, die der aktuelle Fahrplan kennt
}

// ZahlenLaengenStufe ist die Pünktlichkeit der Fahrten einer Länge (alle Gattungen).
type ZahlenLaengenStufe struct {
	VonKm          float64  `json:"von_km"` // ab dieser Länge
	BisKm          *float64 `json:"bis_km"` // unter dieser Länge; null: offen nach oben
	Fahrten        uint64   `json:"fahrten"`
	Halte          uint64   `json:"halte"`
	MitEchtzeit    uint64   `json:"mit_echtzeit"`
	Puenktlichkeit *float64 `json:"puenktlichkeit"` // wie bei den Gattungen: Halte mit Echtzeit höchstens Toleranz spät
}

// ZahlenDrittel ist die Pünktlichkeit an den Halten eines Drittels der Fahrt (nach Zahl der Halte).
type ZahlenDrittel struct {
	Drittel        string   `json:"drittel"` // anfang, mitte, ende
	MitEchtzeit    uint64   `json:"mit_echtzeit"`
	Puenktlichkeit *float64 `json:"puenktlichkeit"`
	Mittel         *float64 `json:"mittel"` // mittlere Verspätung der gefahrenen Halte mit Echtzeit, Minuten
}

var (
	abfrageZahlenFahrten = datenbank.Benenne("zahlen_fahrten")
	abfrageZahlenDrittel = datenbank.Benenne("zahlen_drittel")
)

// streckeJe sammelt die Fahrten einer Gattung.
type streckeJe struct {
	m, w, gefahren, sekunden float64
	halte, fahrten           uint64
	laengen                  []float64
}

// fahrtenDesTages fasst die Fahrten eines Tages zusammen: gezählt je Gattung, ihre Strecke und die Pünktlichkeit nach Länge.
type fahrtenDesTages struct {
	gezaehlt     map[string][2]uint64 // je Gattung Fahrten und davon mit Ausfall
	je           map[string]*streckeJe
	stufen       []ZahlenLaengenStufe // leer ohne Längen
	vollstaendig bool                 // false: Die Auskunft rechnet die Längen noch
}

// zahlenFahrten geht einmal durch die Fahrten des Tages. Der Hash der Kennung reicht als Schlüssel: Er findet auch die Länge,
// und die Datenbank braucht ein Drittel der Zeit wie mit dem Text.
func (d *Dienst) zahlenFahrten(ctx context.Context, gattung *Dimension, par []any) (*fahrtenDesTages, error) {
	t := &fahrtenDesTages{gezaehlt: map[string][2]uint64{}, je: map[string]*streckeJe{}, vollstaendig: d.fahrtLaenge == nil}
	laenge := d.fahrtLaenge
	if laenge != nil && d.streckeBereit != nil && d.streckeBereit() {
		t.vollstaendig = true
	} else {
		laenge = nil
	}
	grenzen := make([]float64, len(d.e.ZahlenStreckeStufenKm))
	for i, g := range d.e.ZahlenStreckeStufenKm {
		grenzen[i] = float64(g)
	}
	stufen := make([]ZahlenLaengenStufe, len(grenzen)+1)
	gut := make([]uint64, len(stufen))
	for i := range stufen {
		if i > 0 {
			stufen[i].VonKm = grenzen[i-1]
		}
		if i < len(grenzen) {
			b := grenzen[i]
			stufen[i].BisKm = &b
		}
	}
	// eine Fahrt hat eine Linie: erst je Fahrt deren Spalten, dann die Gattung daraus, statt für jeden Halt
	var spalten strings.Builder
	for _, s := range gattung.Spalten {
		spalten.WriteString(", any(" + s + ") AS " + s)
	}
	err := d.zeilen(ctx, abfrageZahlenFahrten, "SELECT k, toString("+gattung.Ausdruck+"), halte, mit, puenktlich, aus FROM (SELECT cityHash64(fahrt) AS k"+spalten.String()+", count() AS halte, countIf(echtzeit = 1) AS mit,"+
		" countIf("+zahlenGefahren+" AND verspaetung_s <= @toleranz) AS puenktlich, countIf("+zahlenAusgefallen+") AS aus"+
		" FROM ankunft_aktuell WHERE tag = @tag GROUP BY k)", par, func(rows driver.Rows) error {
		var hash, halte, mit, puenktlich, aus uint64
		var g string
		if err := rows.Scan(&hash, &g, &halte, &mit, &puenktlich, &aus); err != nil {
			return err
		}
		n := t.gezaehlt[g]
		n[0]++
		if aus > 0 {
			n[1]++
		}
		t.gezaehlt[g] = n
		if laenge == nil {
			return nil
		}
		meter, wegM, dauer, ok := laenge(hash)
		if !ok {
			return nil
		}
		s := t.je[g]
		if s == nil {
			s = &streckeJe{}
			t.je[g] = s
		}
		km := meter / 1000
		s.m += km
		s.w += wegM / 1000
		s.gefahren += km * float64(halte-min(aus, halte)) / float64(max(halte, 1))
		s.sekunden += float64(max(dauer, 0))
		s.halte += halte
		s.fahrten++
		s.laengen = append(s.laengen, km)
		i, genau := slices.BinarySearch(grenzen, km) // eine Grenze gehört zur Stufe darüber: 5 km zählt zu „5 bis 20“
		if genau {
			i++
		}
		stufen[i].Fahrten++
		stufen[i].Halte += halte
		stufen[i].MitEchtzeit += mit
		gut[i] += puenktlich
		return nil
	})
	if err != nil || laenge == nil {
		return t, err
	}
	for i := range stufen {
		if stufen[i].MitEchtzeit > 0 {
			stufen[i].Puenktlichkeit = rund1(100 * float64(gut[i]) / float64(stufen[i].MitEchtzeit))
		}
	}
	t.stufen = stufen
	return t, nil
}

// ergaenze trägt Fahrten und Strecke in die Gattungen ein und die Stufen der Länge in z.
func (t *fahrtenDesTages) ergaenze(z *Zahlen) {
	if t.stufen != nil {
		z.LaengenStufen = t.stufen
	}
	for i := range z.Gattungen {
		x := &z.Gattungen[i]
		n := t.gezaehlt[x.Gattung]
		x.Fahrten, x.Ausgefallen = n[0], n[1]
		s := t.je[x.Gattung]
		if s == nil || s.fahrten == 0 {
			continue
		}
		slices.Sort(s.laengen)
		x.KmGeplant, x.KmGefahren = rund1(s.m), rund1(s.gefahren)
		x.FahrtKmMittel, x.FahrtKmMedian = rund1(s.m/float64(s.fahrten)), rund1(median(s.laengen))
		if s.halte > s.fahrten {
			x.HaltAbstandKm = rund2(s.m / float64(s.halte-s.fahrten))
		}
		if s.sekunden > 0 {
			x.TempoKmh = rund1(s.m / (s.sekunden / 3600))
		}
		if s.m > 0 {
			x.KmWegAnteil = rund1(100 * s.w / s.m)
		}
		x.FahrtenMitStrecke = s.fahrten
	}
}

// zahlenDrittel liefert die Pünktlichkeit je Drittel der Fahrt: Position des Halts gegen die Zahl der Halte der Fahrt. Hat
// ankunft_drittel nicht dieselben Summen wie ankunft_tag (der Tag fehlt noch ganz oder zum Teil, oder eine ältere Fassung hat
// ihn geschrieben), rechnet die Abfrage über ankunft; datenbank.FuelleNach holt ihn nach.
func (d *Dienst) zahlenDrittel(ctx context.Context, par []any) ([]ZahlenDrittel, error) {
	const kopf = "SELECT toUInt8(drittel) AS k, "
	const verdichtet = kopf + "sum(mit), arraySum(arraySlice(sumForEach(verteilung), 1, @toleranz_min + 1)), sum(verspaetung_summe) / sum(gefahren) / 60 FROM ankunft_drittel_aktuell WHERE tag = @tag" +
		" AND (SELECT " + datenbank.SummenAbdruck + " FROM ankunft_drittel_aktuell WHERE tag = @tag) = (SELECT " + datenbank.SummenAbdruck + " FROM ankunft_tag_aktuell WHERE tag = @tag) GROUP BY k ORDER BY k"
	roh := kopf + "countIf(echtzeit = 1), countIf(" + zahlenGefahren + " AND verspaetung_s <= @toleranz), avgIf(verspaetung_s, " + zahlenGefahren + ") / 60 FROM " +
		datenbank.MitDrittel("ankunft_aktuell WHERE tag = @tag") + " GROUP BY k ORDER BY k"
	namen := []string{"anfang", "mitte", "ende"}
	aus := []ZahlenDrittel{}
	lies := func(rows driver.Rows) error {
		var k uint8
		var mit, gut uint64
		var mittel float64
		if err := rows.Scan(&k, &mit, &gut, &mittel); err != nil {
			return err
		}
		x := ZahlenDrittel{Drittel: namen[min(int(k), 2)], MitEchtzeit: mit}
		if mit > 0 {
			x.Puenktlichkeit = rund1(100 * float64(gut) / float64(mit))
		}
		if !math.IsNaN(mittel) && !math.IsInf(mittel, 0) {
			x.Mittel = rund1(mittel)
		}
		aus = append(aus, x)
		return nil
	}
	if d.e.Verdichten {
		if err := d.zeilen(ctx, abfrageZahlenDrittel, verdichtet, par, lies); err != nil || len(aus) > 0 {
			return aus, err
		}
	}
	return aus, d.zeilen(ctx, abfrageZahlenDrittel, roh, par, lies)
}

func median(sortiert []float64) float64 {
	n := len(sortiert)
	if n%2 == 1 {
		return sortiert[n/2]
	}
	return (sortiert[n/2-1] + sortiert[n/2]) / 2
}

func rund2(x float64) *float64 {
	r := math.Round(x*100) / 100
	return &r
}
