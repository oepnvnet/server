package abfrage

import (
	"cmp"
	"context"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/frische"
)

// Ebenen der Live-Karte aus der Aufzeichnung: Aufzüge und Rolltreppen außer Betrieb (GET /karte/aufzuege) und freie
// Leihfahrzeuge (GET /karte/leihen/{z}/{x}/{y}).

const (
	// LeihKachel: Leihfahrzeuge kommen in Kacheln dieser Zoomstufe, die Karte zeigt sie ab LeihKarteAbZoom.
	LeihKachel      = 12
	LeihKarteAbZoom = 14
	// leihAlter: so alt darf der Bestand sein; die Quellen kommen alle fünf Minuten.
	leihAlter = 5 * time.Minute
)

// AufzugAus ist ein Aufzug oder eine Rolltreppe außer Betrieb.
type AufzugAus struct {
	Typ          string   `json:"typ"`
	Beschreibung string   `json:"beschreibung"`
	Grund        string   `json:"grund,omitempty"`
	Seit         string   `json:"seit,omitempty"` // RFC 3339; fehlt, wenn die Anlage schon vor der Aufzeichnung stand
	Bahnhof      string   `json:"bahnhof"`
	Halte        []string `json:"halte"` // Namen des Bahnhofs auf der Karte und der Tafel
	Lon          float64  `json:"lon"`
	Lat          float64  `json:"lat"`
}

// AufzuegeAus liefert, was gerade außer Betrieb ist.
func (d *Dienst) AufzuegeAus(ctx context.Context) ([]AufzugAus, error) {
	alle, err := d.AnlagenAus(ctx, Anlagenfrage{Zeit: d.jetzt().Format(time.RFC3339)})
	if err != nil {
		return nil, err
	}
	aus := make([]AufzugAus, 0, len(alle))
	for _, a := range alle {
		x := AufzugAus{Typ: a.Typ, Beschreibung: a.Beschreibung, Grund: a.Erlaeuterung, Bahnhof: a.Bahnhof, Halte: d.v.stationsnamen(a.Bahnhof), Lon: grad5(a.Lon), Lat: grad5(a.Lat)}
		if !a.SeitBeginn {
			x.Seit = a.Seit
		}
		aus = append(aus, x)
	}
	return aus, nil
}

func grad5(v float64) float64 { return math.Round(v*1e5) / 1e5 }

// LeihFahrzeug ist ein freies Fahrzeug oder eine Station mit freien Fahrzeugen.
type LeihFahrzeug struct {
	Art      string  `json:"art"` // Rad, Roller, Auto …, nach editor.leih_arten
	Anbieter string  `json:"anbieter"`
	Station  string  `json:"station,omitempty"`
	N        uint32  `json:"n"`
	Lon      float64 `json:"lon"`
	Lat      float64 `json:"lat"`
}

// leihStand hält den ganzen Bestand, nach Kacheln geordnet: rund 60.000 Einträge, wenige Megabyte.
type leihStand struct {
	mu      sync.Mutex
	zeit    time.Time
	kacheln map[[2]int32][]LeihFahrzeug
}

var (
	abfrageLeihFrei      = datenbank.Benenne("karte_leih_frei")
	abfrageLeihStationen = datenbank.Benenne("karte_leih_stationen")
)

// anbieterMarken: Teil der Adresse des Feeds → Name, unter dem Leute den Anbieter kennen.
var anbieterMarken = [][2]string{
	{"ridedott", "Dott"}, {"lime", "Lime"}, {"voi", "Voi"}, {"bolt", "Bolt"}, {"nextbike", "nextbike"}, {"callabike", "Call a Bike"}, {"donkey", "Donkey Republic"},
	{"zeus", "Zeus"}, {"stadtmobil", "stadtmobil"}, {"teilauto", "teilAuto"}, {"flinkster", "Flinkster"}, {"getaround", "Getaround"}, {"yoio", "yoio"}, {"swabi", "swabi"},
	{"hopp", "Hopp"}, {"naturenergie", "naturenergie sharing"}, {"gruene-flotte", "Grüne Flotte"}, {"mikar", "mikar"}, {"deer", "deer"}, {"esel.ac", "Esel"},
}

// anbieterMarke nennt den Anbieter eines Feeds; ohne bekannte Marke den Namen des Systems in der Adresse.
func anbieterMarke(system string) string {
	s := strings.ToLower(system)
	for _, m := range anbieterMarken {
		if strings.Contains(s, m[0]) {
			return m[1]
		}
	}
	if i := strings.LastIndex(s, "/"); i > 0 && strings.Contains(s, "mobidata") {
		return strings.ReplaceAll(s[i+1:], "_", " ")
	}
	return anbieterName(system)
}

// leihKacheln liefert den Bestand, höchstens leihAlter alt. Scheitert das Lesen, gilt der vorige weiter.
func (d *Dienst) leihKacheln(ctx context.Context) (map[[2]int32][]LeihFahrzeug, error) {
	d.leih.mu.Lock()
	defer d.leih.mu.Unlock()
	if d.leih.kacheln != nil && d.jetzt().Sub(d.leih.zeit) < leihAlter {
		return d.leih.kacheln, nil
	}
	k, err := d.liesLeihBestand(ctx)
	if err != nil {
		if d.leih.kacheln != nil && d.jetzt().Sub(d.leih.zeit) < 12*leihAlter {
			return d.leih.kacheln, nil
		}
		return nil, err
	}
	d.leih.kacheln, d.leih.zeit = k, d.jetzt()
	return k, nil
}

func (d *Dienst) liesLeihBestand(ctx context.Context) (map[[2]int32][]LeihFahrzeug, error) {
	if err := d.belegeWartend(ctx); err != nil {
		return nil, err
	}
	defer d.frei()
	aus := map[[2]int32][]LeihFahrzeug{}
	lege := func(f LeihFahrzeug) {
		x, y := leihKachelVon(f.Lat, f.Lon)
		f.Lat, f.Lon = grad5(f.Lat), grad5(f.Lon)
		aus[[2]int32{x, y}] = append(aus[[2]int32{x, y}], f)
	}
	// Stationen mit freien Fahrzeugen. Virtuelle Stationen (Parkflächen der Roller) zählen auch: Ihre Fahrzeuge stehen dort.
	stationen := map[uint64]bool{}
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageLeihStationen, `SELECT toString(s.sy), s.name, s.lat, s.lon, toUInt32(f.n), f.k FROM (
  SELECT cityHash64(system, station_id) AS k, any(system) AS sy, argMax(name, abgerufen) AS name, ifNull(argMax(lat, abgerufen), 0) AS lat, ifNull(argMax(lon, abgerufen), 0) AS lon, argMax(vorhanden, abgerufen) AS da
  FROM gbfs_station GROUP BY k) AS s
INNER JOIN (SELECT cityHash64(system, station_id) AS k, argMax(ifNull(fahrzeuge, 0), abgerufen) AS n, argMax(vorhanden, abgerufen) AS da, argMax(ausleihe, abgerufen) AS auf
  FROM gbfs_station_status WHERE abgerufen > toDateTime64(@stationen_ab, 3, 'UTC') GROUP BY k) AS f ON f.k = s.k
WHERE s.da = 1 AND f.da = 1 AND f.auf = 1 AND f.n > 0 AND s.lat != 0`, clickhouse.Named("stationen_ab", d.jetzt().AddDate(0, 0, -30).UTC().Format(zeitFormat)))
	if err != nil {
		return nil, uebersetze(err)
	}
	defer rows.Close()
	for rows.Next() {
		var system string
		var f LeihFahrzeug
		var k uint64
		if err := rows.Scan(&system, &f.Station, &f.Lat, &f.Lon, &f.N, &k); err != nil {
			return nil, uebersetze(err)
		}
		f.Art, _ = d.leihArt(system, "")
		f.Anbieter, f.Station = anbieterMarke(system), strings.TrimSpace(f.Station)
		stationen[k] = true
		lege(f)
	}
	if err := rows.Err(); err != nil {
		return nil, uebersetze(err)
	}
	// Freie Fahrzeuge der letzten editor.leih_rueckblick. Nach dem Hash zusammengefasst statt nach dem Text: Ein Anbieter
	// vergibt für jedes Fahrzeug ständig neue Kennungen (360.000 am Tag), als Text kostete das über 600 MB.
	freie, err := d.l.Zeilen(d.grenzen(ctx), abfrageLeihFrei, `SELECT toString(sy), toString(s.3), toFloat64(s.1), toFloat64(s.2), s.4 FROM (
  SELECT any(system) AS sy, argMax((ifNull(lat, 0), ifNull(lon, 0), typ, if(station_id = '', 0, cityHash64(system, station_id)), vorhanden = 1 AND reserviert = 0 AND defekt = 0), abgerufen) AS s
  FROM gbfs_fahrzeug WHERE abgerufen > toDateTime64(@ab, 3, 'UTC') GROUP BY cityHash64(system, fahrzeug_id))
WHERE s.5 = 1 AND s.1 != 0`, clickhouse.Named("ab", d.jetzt().Add(-d.e.LeihRueckblick.D()).UTC().Format(zeitFormat)))
	if err != nil {
		return nil, uebersetze(err)
	}
	defer freie.Close()
	for freie.Next() {
		var system, typ string
		f := LeihFahrzeug{N: 1}
		var station uint64
		if err := freie.Scan(&system, &typ, &f.Lat, &f.Lon, &station); err != nil {
			return nil, uebersetze(err)
		}
		if station != 0 && stationen[station] {
			continue // die Station zählt es schon
		}
		f.Art, _ = d.leihArt(system, typ)
		f.Anbieter = anbieterMarke(system)
		lege(f)
	}
	if err := freie.Err(); err != nil {
		return nil, uebersetze(err)
	}
	for _, l := range aus { // feste Reihenfolge: gleicher Bestand gibt dieselbe Antwort (ETag)
		slices.SortFunc(l, func(a, b LeihFahrzeug) int {
			return cmp.Or(cmp.Compare(b.N, a.N), cmp.Compare(a.Lat, b.Lat), cmp.Compare(a.Lon, b.Lon), cmp.Compare(a.Anbieter, b.Anbieter))
		})
	}
	return aus, nil
}

// leihKachelVon liefert die Web-Mercator-Kachel (XYZ) der Zoomstufe LeihKachel, in der die Stelle liegt.
func leihKachelVon(lat, lon float64) (int32, int32) {
	n := float64(int(1) << LeihKachel)
	r := max(-85.0511, min(85.0511, lat)) * math.Pi / 180
	x := (lon + 180) / 360 * n
	y := (1 - math.Log(math.Tan(r)+1/math.Cos(r))/math.Pi) / 2 * n
	return int32(max(0, min(n-1, x))), int32(max(0, min(n-1, y)))
}

// KartenEbenen nennt die Ebenen, die dieser Dienst liefert, für /karte/konfig.
func KartenEbenen() map[string]any {
	return map[string]any{"aufzuege": true, "leihen": map[string]int{"ab_zoom": LeihKarteAbZoom, "kachel_zoom": LeihKachel}}
}

func (d *Dienst) kartenRouten(mux *frische.Mux) {
	mux.HandleFunc("GET /karte/aufzuege", frische.Minute, func(w http.ResponseWriter, r *http.Request) {
		a, err := d.AufzuegeAus(r.Context())
		if err != nil {
			fehlerAntwort(w, err)
			return
		}
		schreibe(w, http.StatusOK, map[string]any{"anlagen": a})
	})
	mux.HandleFunc("GET /karte/leihen/{z}/{x}/{y}", frische.Minute, func(w http.ResponseWriter, r *http.Request) {
		x, e1 := strconv.Atoi(r.PathValue("x"))
		y, e2 := strconv.Atoi(r.PathValue("y"))
		if r.PathValue("z") != strconv.Itoa(LeihKachel) || e1 != nil || e2 != nil || x < 0 || y < 0 || x >= 1<<LeihKachel || y >= 1<<LeihKachel {
			fehlerAntwort(w, eingabe("Die Kachel %s/%s/%s gibt es nicht. Leihfahrzeuge kommen in Zoomstufe %d.", r.PathValue("z"), r.PathValue("x"), r.PathValue("y"), LeihKachel))
			return
		}
		k, err := d.leihKacheln(r.Context())
		if err != nil {
			fehlerAntwort(w, err)
			return
		}
		l := k[[2]int32{int32(x), int32(y)}]
		if l == nil {
			l = []LeihFahrzeug{}
		}
		schreibe(w, http.StatusOK, map[string]any{"fahrzeuge": l})
	})
}
