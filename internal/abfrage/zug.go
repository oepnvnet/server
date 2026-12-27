package abfrage

import (
	"context"
	"math"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/oepnvnet/server/internal/datenbank"
)

// Zug und Linie für die Seiten /zug/<Name> und /linie/<Name> der Oberfläche: je Tag, wie pünktlich der Zug (oder die
// Linie) war, und je Halt in der Reihenfolge der Fahrt, wie viel Verspätung er dort hatte und wie viel seit dem vorigen
// Halt dazukam. Ohne Zeitraum die letzten editor.zug_tage Tage bis gestern.

// ZugTag ist ein Tag eines Zugs oder einer Linie.
type ZugTag struct {
	Tag                 string   `json:"tag"`
	PuenktlichAnteil    *float64 `json:"puenktlich_anteil"`     // Prozent der Halte mit Echtzeit höchstens Toleranz spät; null ohne Echtzeit
	Ausfaelle           uint64   `json:"ausfaelle"`             // ausgefallene oder ausgelassene Halte
	VerspaetungZielMin  *float64 `json:"verspaetung_ziel_min"`  // mittlere Verspätung am letzten Halt mit Echtzeit; null ohne Echtzeit
	Fahrten             uint64   `json:"fahrten"`               // Fahrten an diesem Tag
	FahrtenOhneEchtzeit uint64   `json:"fahrten_ohne_echtzeit"` // davon ohne jede Echtzeit
}

// ZugHalt ist ein Halt in der Reihenfolge der Fahrt.
type ZugHalt struct {
	Name             string   `json:"name"`
	Folge            int      `json:"folge"`   // 0, 1, 2 … in der Reihenfolge der Fahrt
	SollAn           string   `json:"soll_an"` // häufigste Zeit laut Plan (HH:MM, Ortszeit); am ersten Halt die Abfahrt
	MittelAnMin      *float64 `json:"mittel_an_min"`
	P90AnMin         *float64 `json:"p90_an_min"`
	ZuwachsMin       *float64 `json:"zuwachs_min"` // Mittel hier minus Mittel am vorigen Halt; null am ersten Halt
	PuenktlichAnteil *float64 `json:"puenktlich_anteil"`
	Ausfaelle        uint64   `json:"ausfaelle"`
	Fahrten          uint64   `json:"fahrten"` // Fahrten, die hier hielten oder halten sollten
}

// ZugVerlauf ist die Antwort von GET /zug und GET /linie.
type ZugVerlauf struct {
	Name        string    `json:"name"`
	Zug         string    `json:"zug,omitempty"` // nur GET /zug: wie auf der Anzeige („ICE 618“ für „ICE 42 618“)
	Linie       string    `json:"linie"`
	Betreiber   string    `json:"betreiber"`
	Richtung    string    `json:"richtung"` // Ziel der Fahrten; bei einer Linie das der Hauptrichtung, deren Halte folgen
	Von         string    `json:"von"`
	Bis         string    `json:"bis"`
	ToleranzMin int       `json:"toleranz_min"`
	Tage        []ZugTag  `json:"tage"`
	Halte       []ZugHalt `json:"halte"`

	abGefragt string // erster Tag der Frage; Von liegt später, wenn die Aufzeichnung erst dann beginnt
}

// Zugfrage nennt einen Zug („S19 32005“, Wert der Dimension zugnummer) oder eine Linie („RE4 · DB Regio NRW“, Wert der
// Dimension linie) und den Zeitraum (beide leer: die letzten editor.zug_tage Tage bis gestern).
type Zugfrage struct {
	Name     string
	Von, Bis string
}

var (
	abfrageZugTage  = datenbank.Benenne("zug_tage")
	abfrageZugHalte = datenbank.Benenne("zug_halte")
	abfrageZugZiel  = datenbank.Benenne("zug_ziel")
)

// zugZeitraum liefert den Zeitraum einer Zugfrage: ohne Angabe die letzten editor.zug_tage Tage bis gestern.
func (d *Dienst) zugZeitraum(f Zugfrage) (string, string, error) {
	if f.Von == "" && f.Bis == "" {
		gestern := d.jetzt().In(mustZone(d.e.Zeitzone)).AddDate(0, 0, -1)
		return gestern.AddDate(0, 0, -(d.e.ZugTage - 1)).Format(time.DateOnly), gestern.Format(time.DateOnly), nil
	}
	if f.Von == "" {
		f.Von = f.Bis
	}
	return d.musterZeitraum(Musterfrage{Von: f.Von, Bis: f.Bis})
}

// Zug liefert den Verlauf eines Zugs: alle Fahrten mit dieser Linie und Nummer im Zeitraum.
func (d *Dienst) Zug(ctx context.Context, f Zugfrage) (*ZugVerlauf, error) {
	name := strings.TrimSpace(f.Name)
	i := strings.LastIndex(name, " ")
	if i <= 0 || i == len(name)-1 {
		return nil, eingabe("name = %q ist kein Zug. Linie und Nummer angeben, etwa „S19 32005“.", f.Name)
	}
	// Die Nummer hat nie ein Leerzeichen (15.12.2026: keine unter 14,5 Mio. Halten). Linie und Nummer einzeln treffen
	// den Primärschlüssel von ankunft besser als der zusammengesetzte Wert der Dimension.
	return d.zugVerlauf(ctx, "zug", f, name, "linie = @linie AND zugnummer = @nummer",
		[]any{clickhouse.Named("linie", name[:i]), clickhouse.Named("nummer", name[i+1:])}, false)
}

// Linie liefert den Verlauf einer Linie: je Tag alle Fahrten, die Halte in der Richtung mit den meisten Fahrten.
func (d *Dienst) Linie(ctx context.Context, f Zugfrage) (*ZugVerlauf, error) {
	name := strings.TrimSpace(f.Name)
	linie, betreiber, ok := strings.Cut(name, " · ")
	if !ok || linie == "" {
		return nil, eingabe("name = %q ist keine Linie. Linie und Betreiber angeben, etwa „RE4 · DB Regio NRW“.", f.Name)
	}
	return d.zugVerlauf(ctx, "linie", f, name, "linie = @linie AND betreiber = @betreiber",
		[]any{clickhouse.Named("linie", linie), clickhouse.Named("betreiber", betreiber)}, true)
}

// zugVerlauf rechnet Tage und Halte für die Fahrten, die wo erfüllen. hauptrichtung: die Halte nur der Fahrten zum
// häufigsten Ziel (eine Linie fährt in zwei Richtungen, ein Zug in einer).
func (d *Dienst) zugVerlauf(ctx context.Context, art string, f Zugfrage, name, wo string, par []any, hauptrichtung bool) (*ZugVerlauf, error) {
	von, bis, err := d.zugZeitraum(f)
	if err != nil {
		return nil, err
	}
	schluessel := art + "|" + von + "|" + bis + "|" + name
	if v, ok := d.ausSpeicher(schluessel).(*ZugVerlauf); ok {
		return v, nil
	}
	if err := d.belegeWartend(ctx); err != nil {
		return nil, err
	}
	defer d.frei()
	tol := int64(d.e.ToleranzVorgabe.D().Seconds())
	par = append(par, clickhouse.Named("von", von), clickhouse.Named("bis", bis), clickhouse.Named("tol", tol), clickhouse.Named("zone", d.e.Zeitzone))
	ctx = d.grenzen(ctx)
	gefragt := von // ob die Antwort fest ist, hängt auch an Tagen, zu denen es noch keine Zahlen gibt
	if von, err = d.abErstemTag(ctx, von, bis); err != nil {
		return nil, err
	}
	v := &ZugVerlauf{abGefragt: gefragt, Name: name, Von: von, Bis: bis, ToleranzMin: int(tol / 60), Tage: []ZugTag{}, Halte: []ZugHalt{}}
	if art == "zug" {
		if v.Zug = d.v.zugAnzeige(name); v.Zug == "" {
			v.Zug = name
		}
	}
	zeitraum := "tag BETWEEN toDate(@von) AND toDate(@bis) AND " + wo

	// Ziel der Fahrten, Linie und Betreiber; mit hauptrichtung gelten die Halte nur für dieses Ziel
	rows, err := d.l.Zeilen(ctx, abfrageZugZiel, "SELECT ziel, uniqExact(tag, fahrt) AS n, any(linie), any(betreiber) FROM"+
		" (SELECT tag, fahrt, linie, betreiber, argMax(station_name, pos) OVER (PARTITION BY tag, fahrt) AS ziel FROM ankunft WHERE "+zeitraum+")"+
		" GROUP BY ziel ORDER BY n DESC, ziel LIMIT 1", par...)
	if err != nil {
		return nil, uebersetze(err)
	}
	var n uint64
	if rows.Next() {
		if err := rows.Scan(&v.Richtung, &n, &v.Linie, &v.Betreiber); err != nil {
			rows.Close()
			return nil, uebersetze(err)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, uebersetze(err)
	}
	if n == 0 {
		return nil, &Fehler{Text: "Für „" + name + "“ gibt es vom " + von + " bis " + bis + " keine Fahrten. Einen Namen aus der Suche wählen oder den Zeitraum ändern.", Art: "unbekannt"}
	}

	rows, err = d.l.Zeilen(ctx, abfrageZugTage, "SELECT toString(tag), sum(gut), sum(mit), sum(aus), avgIf(ziel_v, hat) / 60, count(), countIf(mit = 0) FROM"+
		" (SELECT tag, fahrt, countIf(echtzeit = 1) AS mit, countIf(echtzeit = 1 AND status = 'gefahren' AND verspaetung_s <= @tol) AS gut,"+
		" countIf(status IN ('ausgefallen', 'ausgelassen')) AS aus, argMaxIf(verspaetung_s, pos, echtzeit = 1 AND status = 'gefahren') AS ziel_v,"+
		" countIf(echtzeit = 1 AND status = 'gefahren') > 0 AS hat"+
		" FROM ankunft WHERE "+zeitraum+" GROUP BY tag, fahrt) GROUP BY tag ORDER BY tag", par...)
	if err != nil {
		return nil, uebersetze(err)
	}
	for rows.Next() {
		var t ZugTag
		var gut, mit uint64
		var ziel float64
		if err := rows.Scan(&t.Tag, &gut, &mit, &t.Ausfaelle, &ziel, &t.Fahrten, &t.FahrtenOhneEchtzeit); err != nil {
			rows.Close()
			return nil, uebersetze(err)
		}
		if mit > 0 {
			t.PuenktlichAnteil = rund1(100 * float64(gut) / float64(mit))
		}
		if !math.IsNaN(ziel) && !math.IsInf(ziel, 0) && t.FahrtenOhneEchtzeit < t.Fahrten {
			t.VerspaetungZielMin = rund1(ziel)
		}
		v.Tage = append(v.Tage, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, uebersetze(err)
	}

	richtung := ""
	if hauptrichtung {
		richtung = " WHERE ziel = @ziel"
		par = append(par, clickhouse.Named("ziel", v.Richtung))
	}
	// Reihenfolge: mittlere Sekunden seit der ersten Abfahrt der Fahrt laut Plan; Fahrten derselben Linie beginnen an
	// verschiedenen Halten, die Position in der Fahrt allein ordnet sie nicht
	rows, err = d.l.Zeilen(ctx, abfrageZugHalte, "SELECT station_name, avg(ab_start), topK(1)(formatDateTime(soll_an, '%H:%i', @zone))[1],"+
		" if(countIf(g) = 0, NULL, avgIf(verspaetung_s, g) / 60), if(countIf(g) = 0, NULL, quantileIf(0.9)(verspaetung_s, g) / 60),"+
		" if(countIf(echtzeit = 1) = 0, NULL, 100 * countIf(g AND verspaetung_s <= @tol) / countIf(echtzeit = 1)),"+
		" countIf(status IN ('ausgefallen', 'ausgelassen')), uniqExact(tag, fahrt) FROM"+
		" (SELECT tag, fahrt, station_name, soll_an, status, echtzeit, verspaetung_s, echtzeit = 1 AND status = 'gefahren' AS g,"+
		" dateDiff('second', min(soll_an) OVER (PARTITION BY tag, fahrt), soll_an) AS ab_start,"+
		" argMax(station_name, pos) OVER (PARTITION BY tag, fahrt) AS ziel FROM ankunft WHERE "+zeitraum+")"+richtung+
		" GROUP BY station_name ORDER BY avg(ab_start), station_name", par...)
	if err != nil {
		return nil, uebersetze(err)
	}
	defer rows.Close()
	for rows.Next() {
		var h ZugHalt
		var abStart float64
		if err := rows.Scan(&h.Name, &abStart, &h.SollAn, &h.MittelAnMin, &h.P90AnMin, &h.PuenktlichAnteil, &h.Ausfaelle, &h.Fahrten); err != nil {
			return nil, uebersetze(err)
		}
		h.Folge = len(v.Halte)
		h.MittelAnMin, h.P90AnMin, h.PuenktlichAnteil = rundeZeiger(h.MittelAnMin), rundeZeiger(h.P90AnMin), rundeZeiger(h.PuenktlichAnteil)
		if k := len(v.Halte); k > 0 && h.MittelAnMin != nil && v.Halte[k-1].MittelAnMin != nil {
			h.ZuwachsMin = rund1(*h.MittelAnMin - *v.Halte[k-1].MittelAnMin)
		}
		v.Halte = append(v.Halte, h)
	}
	if err := rows.Err(); err != nil {
		return nil, uebersetze(err)
	}
	d.inSpeicher(schluessel, v, gefragt, bis)
	return v, nil
}

func rund1(x float64) *float64 {
	r := math.Round(x*10) / 10
	return &r
}

func rundeZeiger(x *float64) *float64 {
	if x = endlich(x); x == nil {
		return nil
	}
	return rund1(*x)
}
