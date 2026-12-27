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

// VerbindungLinie ist eine Linie, die am gewählten Bahnhof hält: laut Fahrplan (gleich an welchem Tag) mit ihren
// Werten dort im gewählten Zeitraum.
type VerbindungLinie struct {
	Linie          string   `json:"linie"`
	Verkehrsmittel string   `json:"verkehrsmittel"` // aus den Ankünften; leer ohne Fahrt im Zeitraum
	Gattung        string   `json:"gattung"`        // Dimension gattung, etwa ICE, RE, S-Bahn, Bus
	Bereich        string   `json:"bereich"`        // Dimension bereich: Fern- oder Nahverkehr
	Fernverkehr    bool     `json:"fernverkehr"`
	FahrtenPlan    uint64   `json:"fahrten_plan"` // Fahrten mit Halt am Bahnhof in der ganzen Fahrplanversion
	Fahrten        uint64   `json:"fahrten"`      // davon im gewählten Zeitraum mit Ankunft
	Puenktlichkeit *float64 `json:"puenktlichkeit"`
	Mittel         *float64 `json:"mittel"`
	Ausfall        *float64 `json:"ausfall"`
	Richtungen     []string `json:"richtungen"` // die häufigsten Ziele laut Fahrplan
	Erste          string   `json:"erste"`      // früheste und späteste Ankunft im Zeitraum, HH:MM in editor.zeitzone
	Letzte         string   `json:"letzte"`
	Ziele          int      `json:"ziele"` // Halte, die die Linie ohne Umstieg erreicht (ohne den Bahnhof)
}

// VerbindungKante ist ein Stück Strecke einer Linie zwischen zwei aufeinanderfolgenden Halten.
type VerbindungKante struct {
	A       int          `json:"a"`
	B       int          `json:"b"`
	L       int          `json:"l"`             // Nummer in Verbindungen.Linien
	Fahrten uint64       `json:"fahrten"`       // Fahrten laut Fahrplan
	Weg     [][2]float64 `json:"weg,omitempty"` // [lon, lat] von Halt A nach B; leer: gerade
}

// Verbindungen sind die Linien am Bahnhof und ihre ganzen Laufwege: alle Halte, die ohne Umstieg erreichbar sind,
// und die Strecken je Linie.
type Verbindungen struct {
	Linien  []VerbindungLinie `json:"linien"`
	Halte   []NetzHalt        `json:"halte"`
	Kanten  []VerbindungKante `json:"kanten"`
	Gekappt bool              `json:"gekappt"` // mehr Linien, Halte oder Strecken als die Grenzen, gezeigt die häufigsten
}

var (
	abfrageVerbindungenPlan  = datenbank.Benenne("verbindungen_plan")
	abfrageVerbindungenWerte = datenbank.Benenne("verbindungen_werte")
)

// Verbindungen liefert alle Linien, die laut Fahrplan editor.netz_fahrplan am gewählten Bahnhof halten (gleich an
// welchem Tag; höchstens editor.ansicht_verbindungen_anzahl, Fernverkehr zuerst, geordnet nach den Gattungen aus
// auskunft.gattungen), mit Pünktlichkeit, Verspätung, Ausfällen und Zeiten aus den Ankünften im gewählten Zeitraum,
// dazu die Laufwege dieser Linien mit ihren Halten und Strecken. Mit nur_linien nur die Linien, die im Zeitraum dort
// ankamen, ohne Laufwege und ohne den Fahrplan (fahrten_plan und ziele bleiben 0, halte und kanten leer).
func (d *Dienst) Verbindungen(ctx context.Context, kf Kartenfrage) (*Verbindungen, error) {
	var namen []string
	for _, f := range kf.Filter {
		if f.Dimension == "bahnhof" && f.Operator == "ist" {
			namen = append(namen, f.Werte...)
		}
	}
	if len(namen) == 0 {
		return nil, eingabe("Für die Verbindungen fehlt ein Bahnhof. Links einen Bahnhof wählen.")
	}
	roh, _ := json.Marshal(kf)
	schluessel := "verbindungen|" + string(roh)
	if v := d.ausSpeicher(schluessel); v != nil {
		return v.(*Verbindungen), nil
	}
	a, err := d.ausschnitt("puenktlichkeit", kf.ToleranzMin, kf.Von, kf.Bis, kf.Filter)
	if err != nil {
		return nil, err
	}
	mittel, ok1 := d.v.Kennzahl("mittel")
	ausfall, ok2 := d.v.Kennzahl("ausfall")
	linie, ok3 := d.v.Dimension("linie")
	gattung, ok4 := d.v.Dimension("gattung")
	bereich, ok5 := d.v.Dimension("bereich")
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || len(bereich.Stufen) == 0 {
		return nil, eingabe("Die Kennzahlen „mittel“ und „ausfall“ oder die Dimensionen „linie“, „gattung“ und „bereich“ fehlen im Verzeichnis. Das Verzeichnis des Editors prüfen.")
	}
	if err := d.belegeWartend(ctx); err != nil {
		return nil, err
	}
	defer d.frei()
	wo, par, err := d.wo(a, "")
	if err != nil {
		return nil, err
	}
	// Namen und Stationen im Fahrplan; IDs nur, wenn jeder gewählte Halt welche nennt
	imPlan, ids := []string{}, []string{}
	for i, n := range namen {
		plan, je := []string{n}, []string(nil)
		if d.v.stationen != nil {
			plan, je = d.v.stationen.StationenZu(n)
		}
		imPlan = append(imPlan, plan...)
		if len(je) == 0 || i > 0 && len(ids) == 0 {
			ids = ids[:0]
			continue
		}
		ids = append(ids, je...)
	}
	pv := ""
	if !kf.NurLinien {
		if pv, err = d.planVersion(ctx); err != nil {
			return nil, err
		}
	}
	bedingung := strings.Join(wo, " AND ")
	l := "toString(" + linie.Ausdruck + ")"
	vm := "verkehrsmittel" // lesbarer Name aus der Dimension, sonst die Spalte; je Linie das häufigste
	if dim, ok := d.v.Dimension("verkehrsmittel"); ok {
		vm = dim.Ausdruck
	}
	par = append(par, clickhouse.Named("zone", d.e.Zeitzone), clickhouse.Named("plan", d.e.NetzFahrplan), clickhouse.Named("pv", pv),
		clickhouse.Named("halt_namen", imPlan), clickhouse.Named("halt_ids", ids), clickhouse.Named("fern", bereich.Stufen[0]), clickhouse.Named("anzahl_mehr", d.e.AnsichtVerbindungenAnzahl+1),
		clickhouse.Named("namen_von", d.namenVon(a.bis)))
	// Fahrten des Fahrplans mit Halt am Bahnhof (Name wie station_name in ankunft)
	amHalt := "t.inhalt IN (SELECT inhalt FROM gtfs_fahrtinhalt WHERE quelle = @plan AND stop_id IN" +
		" (SELECT stop_id FROM gtfs_haltestelle WHERE quelle = @plan AND version = @pv AND name IN (@halt_namen) AND (empty(@halt_ids) OR stop_id IN (@halt_ids) OR parent_station IN (@halt_ids))))"

	// 1. Linien laut Fahrplan, benannt wie in den Ankünften; Gattung und Bereich mit den Ausdrücken der Dimensionen auf
	// Name und route_type
	je := map[string]*VerbindungLinie{}
	if !kf.NurLinien {
		if err := d.linienLautPlan(ctx, je, gattung, bereich, amHalt, l, par); err != nil {
			return nil, err
		}
	}
	// 2. Werte im Zeitraum aus den Ankünften; Linien ohne Eintrag im Fahrplan (andere Fassung) kommen dazu
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageVerbindungenWerte, "SELECT "+l+" AS l, toString(arrayElement(topK(1)("+vm+"), 1)), toString(arrayElement(topK(1)("+gattung.Ausdruck+"), 1)),"+
		" toString(arrayElement(topK(1)("+bereich.Ausdruck+"), 1)), uniqExact(tag, fahrt) AS f, "+
		alsZahl(rohTabelle.ausdruck(a.k))+", "+alsZahl(rohTabelle.ausdruck(mittel))+", "+alsZahl(rohTabelle.ausdruck(ausfall))+
		", "+haeufigste(3, "richtung")+", ifNull(min(formatDateTime(soll_an, '%H:%i', @zone)), ''), ifNull(max(formatDateTime(soll_an, '%H:%i', @zone)), '')"+
		" FROM ankunft_aktuell WHERE "+bedingung+" GROUP BY l ORDER BY f DESC LIMIT @anzahl_mehr", par...)
	if err != nil {
		return nil, uebersetze(err)
	}
	for rows.Next() {
		var w VerbindungLinie
		if err := rows.Scan(&w.Linie, &w.Verkehrsmittel, &w.Gattung, &w.Bereich, &w.Fahrten, &w.Puenktlichkeit, &w.Mittel, &w.Ausfall, &w.Richtungen, &w.Erste, &w.Letzte); err != nil {
			rows.Close()
			return nil, uebersetze(err)
		}
		x := je[w.Linie]
		if x == nil {
			x = &VerbindungLinie{Linie: w.Linie, Gattung: w.Gattung, Bereich: w.Bereich, Richtungen: w.Richtungen}
			je[w.Linie] = x
		}
		x.Verkehrsmittel, x.Fahrten, x.Erste, x.Letzte = w.Verkehrsmittel, w.Fahrten, w.Erste, w.Letzte
		x.Puenktlichkeit, x.Mittel, x.Ausfall = endlich(w.Puenktlichkeit), endlich(w.Mittel), endlich(w.Ausfall)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, uebersetze(err)
	}

	// Fernverkehr zuerst, dann nach Gattung in der Reihenfolge der Einstellung, darin die meisten Fahrten
	rang := func(g string) int {
		if i := slices.Index(gattung.Stufen, g); i >= 0 {
			return i
		}
		return len(gattung.Stufen)
	}
	v := &Verbindungen{Linien: []VerbindungLinie{}, Halte: []NetzHalt{}, Kanten: []VerbindungKante{}}
	for _, x := range je {
		x.Fernverkehr = x.Bereich == bereich.Stufen[0]
		if passtFilter(kf.Filter, "gattung", x.Gattung) && passtFilter(kf.Filter, "bereich", x.Bereich) {
			v.Linien = append(v.Linien, *x)
		}
	}
	slices.SortFunc(v.Linien, func(x, y VerbindungLinie) int {
		fern := func(z VerbindungLinie) int {
			if z.Fernverkehr {
				return 0
			}
			return 1
		}
		return cmp.Or(cmp.Compare(fern(x), fern(y)), cmp.Compare(rang(x.Gattung), rang(y.Gattung)), cmp.Compare(y.Fahrten, x.Fahrten),
			cmp.Compare(y.FahrtenPlan, x.FahrtenPlan), strings.Compare(x.Linie, y.Linie))
	})
	if len(v.Linien) > d.e.AnsichtVerbindungenAnzahl {
		v.Linien, v.Gekappt = v.Linien[:d.e.AnsichtVerbindungenAnzahl], true
	}
	if len(v.Linien) == 0 || kf.NurLinien {
		d.inSpeicher(schluessel, v, a.von.Format(time.DateOnly), a.bis.Format(time.DateOnly))
		return v, nil
	}
	nummer, liste := map[string]int{}, make([]string, len(v.Linien))
	for i, x := range v.Linien {
		nummer[x.Linie], liste[i] = i, x.Linie
	}
	par = append(par, clickhouse.Named("linien", liste))

	// 3. Werte an den Halten: Ankünfte dieser Linien im Zeitraum auf Fahrten über den Bahnhof; Laufwege: alle Fahrten
	// dieser Linien über den Bahnhof laut Fahrplan
	werte, err := d.netzWerte(ctx, "tag BETWEEN @von AND @bis AND (tag, fahrt) IN (SELECT tag, fahrt FROM ankunft_aktuell WHERE "+bedingung+" AND "+l+" IN (@linien))", a, mittel, par)
	if err != nil {
		return nil, err
	}
	plan, err := d.planNetz(ctx, "SELECT fahrt, l FROM ("+planFahrten(amHalt, amHalt, l)+") WHERE l IN (@linien)", planKandidaten(amHalt), par)
	if err != nil {
		return nil, err
	}
	halte, halt, gekapptH := d.baueHalte(plan.halte, werte, false)
	v.Halte, v.Gekappt = halte, v.Gekappt || plan.gekappt || gekapptH
	wege, err := d.planWege(ctx, plan)
	if err != nil {
		return nil, err
	}
	erreicht := make([]map[int]bool, len(v.Linien))
	for k, f := range plan.kanten {
		ia, okA := halt[k.x]
		ib, okB := halt[k.y]
		il, okL := nummer[k.l]
		if !okA || !okB || !okL {
			continue
		}
		x, y := k.x, k.y
		if ia > ib {
			ia, ib, x, y = ib, ia, y, x
		}
		v.Kanten = append(v.Kanten, VerbindungKante{A: ia, B: ib, L: il, Fahrten: f, Weg: wegFuer(wege, x, y)})
		if erreicht[il] == nil {
			erreicht[il] = map[int]bool{}
		}
		erreicht[il][ia], erreicht[il][ib] = true, true
	}
	slices.SortFunc(v.Kanten, func(x, y VerbindungKante) int {
		return cmp.Or(cmp.Compare(y.Fahrten, x.Fahrten), cmp.Compare(x.L, y.L), cmp.Compare(x.A, y.A), cmp.Compare(x.B, y.B))
	})
	if len(v.Kanten) > d.e.NetzMaxKanten {
		v.Kanten, v.Gekappt = v.Kanten[:d.e.NetzMaxKanten], true
	}
	for i := range v.Linien {
		if n := len(erreicht[i]); n > 0 {
			v.Linien[i].Ziele = n - 1 // ohne den Bahnhof selbst
		}
	}
	d.inSpeicher(schluessel, v, a.von.Format(time.DateOnly), a.bis.Format(time.DateOnly))
	return v, nil
}

// linienLautPlan füllt je mit den Linien, die laut Fahrplan am Bahnhof halten, gleich an welchem Tag.
func (d *Dienst) linienLautPlan(ctx context.Context, je map[string]*VerbindungLinie, gattung, bereich *Dimension, amHalt, l string, par []any) error {
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageVerbindungenPlan, "SELECT l, toString(arrayElement(topK(1)("+gattung.Ausdruck+"), 1)), toString(arrayElement(topK(1)("+bereich.Ausdruck+"), 1)) AS bb,"+
		" count() AS f, "+haeufigste(3, "headsign")+" FROM ("+planFahrten(amHalt, amHalt, l)+") GROUP BY l ORDER BY bb = @fern DESC, f DESC, l LIMIT @anzahl_mehr", par...)
	if err != nil {
		return uebersetze(err)
	}
	for rows.Next() {
		x := &VerbindungLinie{}
		if err := rows.Scan(&x.Linie, &x.Gattung, &x.Bereich, &x.FahrtenPlan, &x.Richtungen); err != nil {
			rows.Close()
			return uebersetze(err)
		}
		je[x.Linie] = x
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return uebersetze(err)
	}
	return nil
}

// passtFilter prüft einen Wert gegen die Filter auf eine Dimension (ist: einer der Werte, ist_nicht: keiner).
func passtFilter(filter []Filter, dimension, wert string) bool {
	for _, f := range filter {
		if f.Dimension != dimension {
			continue
		}
		if (f.Operator == "ist_nicht") == slices.Contains(f.Werte, wert) {
			return false
		}
	}
	return true
}

// haeufigste liefert die n häufigsten Werte des Ausdrucks, bei Gleichstand nach Namen (topK wählt bei Gleichstand
// zufällig: dieselbe Abfrage nannte mal „Flensburg“, mal „Frankfurt (Main) Hauptbahnhof“).
func haeufigste(n int, ausdruck string) string {
	return fmt.Sprintf("arraySlice(arrayMap(p -> p.1, arraySort(p -> (-p.2, p.1), arrayZip(mapKeys(sumMap(map(toString(%[2]s), toUInt64(1)))), mapValues(sumMap(map(toString(%[2]s), toUInt64(1))))))), 1, %[1]d)", n, ausdruck)
}
