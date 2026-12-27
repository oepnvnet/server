package rekonstruktion

import (
	"context"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
)

// Bahntafel: Abfahrten oder Ankünfte eines Bahnhofs (alle Halte und Steige mit dem Namen der Station) ab einem
// Zeitpunkt, wie am Gleis. Für „jetzt“ und spätere Zeiten gilt der Wissensstand von jetzt (Prognose), für
// vergangene Zeiten das, was geschah (Ist), oder auf Wunsch der Stand zur gewählten Zeit („wie die Tafel es
// zeigte“). Gleise kommen aus IRIS, zugeordnet über Zugnummer und Soll-Minute.

// irisSchluessel ist Zugnummer und Soll-Minute (Unix-Sekunden / 60).
type irisSchluessel struct {
	zug    string
	minute int64
}

// TafelZeile ist ein Zug auf der Tafel.
type TafelZeile struct {
	Soll        time.Time  `json:"soll"`
	Ist         *time.Time `json:"ist,omitempty"`
	Verspaetung *float64   `json:"verspaetung_min,omitempty"`
	Linie       string     `json:"linie"`
	Nummer      string     `json:"nummer,omitempty"`
	Fahrt       string     `json:"fahrt"`       // Kennung für /karte/fahrzeug
	LinieSeite  string     `json:"linie_seite"` // Name für /linie/<Name> und /karte/linie
	Zug         string     `json:"zug"`         // wie auf der Anzeige: „ICE 556“, im Nahverkehr die Linie
	Verkehr     string     `json:"verkehr"`
	Richtung    string     `json:"richtung"`             // Ziel bei Abfahrten, Herkunft bei Ankünften
	ZielName    string     `json:"ziel_name"`            // richtung ausgeschrieben: „Mönchengladbach Hbf/Europaplatz“ statt „MG Hbf /Europaplatz“
	EndetIn     string     `json:"endet_in,omitempty"`   // Abfahrt: die Fahrt endet vor dem Ziel, hier ihr letzter Halt
	BeginntIn   string     `json:"beginnt_in,omitempty"` // Ankunft: die Fahrt beginnt nach ihrer Herkunft, hier ihr erster Halt
	Ueber       []string   `json:"ueber"`                // die nächsten (Abfahrt) bzw. vorigen (Ankunft) Halte
	Steig       string     `json:"steig"`                // Name des Halts im Fahrplan
	Gleis       string     `json:"gleis,omitempty"`
	GleisIst    string     `json:"gleis_ist,omitempty"` // abweichendes Gleis laut IRIS
	Status      string     `json:"status"`              // planmäßig, ausgefallen, halt_entfaellt, ohne_echtzeit
}

// Tafel ist die Antwort für einen Bahnhof.
type Tafel struct {
	Bahnhof  string       `json:"bahnhof"`
	Art      string       `json:"art"` // ab oder an
	Zeit     time.Time    `json:"zeit"`
	Bis      *time.Time   `json:"bis,omitempty"` // mit bis gefragt: alle Fahrten mit Soll ab zeit und vor bis
	Wissen   string       `json:"wissen"`        // ist, stand oder jetzt
	Zeilen   []TafelZeile `json:"zeilen"`
	Gekuerzt bool         `json:"gekuerzt"` // nach der letzten Zeile gibt es im Fenster weitere; weiter mit zeit = deren Soll oder mit bis
	Gleise   bool         `json:"gleise"`   // IRIS kennt den Bahnhof (mindestens ein Gleis gefunden)
	Fahrplan string       `json:"fahrplan"`
	Hinweise []string     `json:"hinweise"`
}

// Gleisquelle liefert Gleise aus IRIS je Zugnummer und Soll-Minute (CHQuelle).
type Gleisquelle interface {
	TafelGleise(ctx context.Context, von, bis Datum, zuege []string) (map[irisSchluessel][2]string, error)
}

var abfrageTafelGleise = datenbank.Benenne("tafel_gleise")

// TafelGleise liefert je Zugnummer und Soll-Minute (Abfahrt und Ankunft getrennt) das geplante Gleis und ein
// abweichendes Gleis aus den Änderungen.
func (q CHQuelle) TafelGleise(ctx context.Context, von, bis Datum, zuege []string) (map[irisSchluessel][2]string, error) {
	aus := map[irisSchluessel][2]string{}
	if len(zuege) == 0 {
		return aus, nil
	}
	rows, err := q.CH.Zeilen(datenbank.BegrenzeKerne(ctx), abfrageTafelGleise, `WITH p AS (SELECT eva, iris_id, argMax(zugnummer, abgerufen) AS zug,
    ifNull(toInt64(toUnixTimestamp(argMax(soll_ab, abgerufen))), 0) AS sab, ifNull(toInt64(toUnixTimestamp(argMax(soll_an, abgerufen))), 0) AS san,
    argMax(gleis_ab, abgerufen) AS gab, argMax(gleis_an, abgerufen) AS gan
  FROM iris_plan WHERE betriebstag BETWEEN ? AND ? AND zugnummer IN (?) GROUP BY eva, iris_id),
c AS (SELECT eva, iris_id, argMaxIf(ist_gleis, abgerufen, ist_gleis != '') AS gl FROM iris_aenderung
  WHERE betriebstag BETWEEN ? AND ? AND (eva, iris_id) IN (SELECT eva, iris_id FROM p) GROUP BY eva, iris_id)
SELECT p.zug, p.sab, p.san, p.gab, p.gan, ifNull(c.gl, '') FROM p LEFT JOIN c USING (eva, iris_id)`,
		von.Zeit(), bis.Zeit(), zuege, von.Zeit(), bis.Zeit())
	if err != nil {
		return nil, fmt.Errorf("Gleise aus IRIS lassen sich nicht lesen: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var zug, gab, gan, gl string
		var sab, san int64
		if err := rows.Scan(&zug, &sab, &san, &gab, &gan, &gl); err != nil {
			return nil, err
		}
		zug = ZugNummer(zug)
		if sab > 0 && gab != "" {
			aus[irisSchluessel{zug, sab / 60}] = [2]string{gab, gl}
		}
		if san > 0 && gan != "" {
			aus[irisSchluessel{"an:" + zug, san / 60}] = [2]string{gan, gl}
		}
	}
	return aus, rows.Err()
}

// Bahntafel liefert die Tafel des Bahnhofs name (Name der Station) ab t; art ab oder an; wissen leer (Vorgabe),
// ist oder stand; verkehr die Verkehrsklassen (zug, sbahn, stadtbahn, bus, faehre, sonst), nil für alle.
//
// Ohne ende stehen vorn verspätete Fahrten von vor t, die noch nicht weg sind, dann auskunft.tafel_zeilen Fahrten mit Soll
// ab t; die letzte Minute ist vollständig. Mit ende stehen alle Fahrten mit Soll ab t und vor ende da, ohne Rücksicht
// darauf, wann sie fuhren.
func (a *Auskunft) Bahntafel(ctx context.Context, name string, t, ende time.Time, art, wissen string, verkehr map[string]bool) (*Tafel, error) {
	if art != "ab" && art != "an" {
		return nil, EingabeFehler{fmt.Errorf("Die Art %q gibt es nicht. ab (Abfahrten) oder an (Ankünfte) wählen.", art)}
	}
	if !ende.IsZero() && (!ende.After(t) || ende.Sub(t) > a.e.TafelFenster.D()) {
		return nil, EingabeFehler{fmt.Errorf("bis muss nach zeit liegen, höchstens %.0f Minuten danach (auskunft.tafel_fenster).", a.e.TafelFenster.D().Minutes())}
	}
	a.mu.RLock()
	p := a.p
	a.mu.RUnlock()
	if p == nil {
		return nil, ErrNichtBereit
	}
	station := map[int32]bool{}
	idx := p.index()
	for _, s := range a.stationenMitNamen(p, name) {
		station[s] = true
	}
	if len(station) == 0 {
		return nil, EingabeFehler{fmt.Errorf("Den Bahnhof %q kennt der Fahrplan nicht. Den Namen aus der Suche wählen.", name)}
	}
	a.vermisstNamen(ctx)
	jetzt := a.jetzt()
	var bisWissen uint32
	switch {
	case wissen == "ist":
		bisWissen = Ist
	case wissen == "stand":
		bisWissen = uint32(min(t.Unix(), jetzt.Unix()))
	case wissen == "" && t.Before(jetzt.Add(-a.e.TafelNachlauf.D())):
		wissen, bisWissen = "ist", Ist
	case wissen == "":
		wissen, bisWissen = "jetzt", uint32(jetzt.Unix())
	default:
		return nil, EingabeFehler{fmt.Errorf("Der Wissensstand %q passt nicht. ist (was geschah) oder stand (wie die Tafel es zeigte) wählen, oder leer lassen.", wissen)}
	}
	von, bis := t.Unix()-int64(a.e.TafelRueckschau.D().Seconds()), t.Unix()+int64(a.e.TafelFenster.D().Seconds())
	grenze := t.Unix() - int64(a.e.TafelNachlauf.D().Seconds()) // was davor (Ist) fuhr, ist weg
	if !ende.IsZero() {
		von, bis, grenze = t.Unix(), ende.Unix()-1, math.MinInt64
	}
	puffer := int64(a.e.VerspaetungPuffer.D().Seconds())
	tafel := &Tafel{Bahnhof: name, Art: art, Zeit: t.In(a.zone), Wissen: wissen, Zeilen: []TafelZeile{}, Fahrplan: p.Quelle + " " + p.Version, Hinweise: []string{}}
	if !ende.IsZero() {
		e := ende.In(a.zone)
		tafel.Bis = &e
	}
	erster, letzter := DatumAus(unixZeit(von).In(a.zone))-1, DatumAus(unixZeit(bis).In(a.zone))
	var l Lage
	var kandidaten []tagFahrt
	orte := make([]int32, 0, len(station))
	for s := range station {
		orte = append(orte, s)
	}
	for tag := erster; tag <= letzter; tag++ {
		if p.Gueltig(tag) != nil {
			continue
		}
		z, err := a.tag(ctx, p, tag)
		if err != nil {
			return nil, err
		}
		basis := tag.Basis(p.Zone)
		fahrten := p.Aktiv(tag)
		if idx != nil { // nur die Fahrten, die den Bahnhof im Fenster bedienen können; Reihenfolge wie Aktiv
			kandidaten = idx.fahrtenAmOrt(p, orte, tag, basis, von, bis, p.aktivBits(tag), kandidaten[:0])
			kandidaten = ordneTagFahrten(kandidaten)
			fahrten = fahrten[:0:0]
			for _, k := range kandidaten {
				fahrten = append(fahrten, k.fahrt)
			}
		}
		for _, f := range fahrten {
			if p.Fahrten[f].OhneSollzeiten || (verkehr != nil && !verkehr[Verkehrsklasse(p.Linien[p.Fahrten[f].Linie].Typ)]) {
				continue
			}
			erste, letzte := p.Spanne(f)
			if basis+int64(letzte)+puffer < von || basis+int64(erste)-puffer > bis {
				continue
			}
			s, e := p.Positionen(f)
			treffer := -1
			for i := s; i < e; i++ {
				if station[ort(p, p.HaltIdx[i])] && ((art == "ab" && i < e-1) || (art == "an" && i > s)) {
					treffer = int(i - s)
					break
				}
			}
			if treffer < 0 {
				continue
			}
			k := s + int32(treffer)
			soll := basis + int64(p.Ab[k])
			if art == "an" {
				soll = basis + int64(p.An[k])
			}
			if soll < von || soll > bis {
				continue
			}
			z.Lage(p, f, basis, bisWissen, &l)
			x := a.tafelZeile(p, f, treffer, soll, art, &l)
			x.Fahrt, x.LinieSeite = p.fahrzeugID(tag, f), linieSeite(p.Linien[p.Fahrten[f].Linie])
			if eff := x.Soll.Unix(); (x.Ist != nil && x.Ist.Unix() < grenze) || (x.Ist == nil && eff < grenze) {
				continue
			}
			tafel.Zeilen = append(tafel.Zeilen, x)
		}
	}
	sort.SliceStable(tafel.Zeilen, func(i, j int) bool { return tafel.Zeilen[i].Soll.Before(tafel.Zeilen[j].Soll) })
	tafel.Zeilen = ohneDoppelte(tafel.Zeilen)
	if ende.IsZero() {
		tafel.Zeilen, tafel.Gekuerzt = ersteZeilen(tafel.Zeilen, t, a.e.TafelZeilen)
	}
	a.tafelGleise(ctx, tafel, erster, letzter)
	if len(tafel.Zeilen) == 0 {
		tafel.Hinweise = append(tafel.Hinweise, fmt.Sprintf("Zwischen %s und %s fährt hier laut Fahrplan nichts.", unixZeit(von).In(a.zone).Format("15:04"), unixZeit(bis).In(a.zone).Format("15:04")))
	}
	return tafel, nil
}

// ersteZeilen kürzt die nach Soll geordneten Zeilen auf n mit Soll ab t und die übrigen in deren letzter Minute. Zeilen
// mit Soll vor t (Verspätete) zählen nicht mit: An großen Bahnhöfen verdrängten sie sonst die pünktlichen.
func ersteZeilen(z []TafelZeile, t time.Time, n int) ([]TafelZeile, bool) {
	ab := sort.Search(len(z), func(i int) bool { return !z[i].Soll.Before(t) })
	if len(z)-ab <= n {
		return z, false
	}
	letzte := z[ab+n-1].Soll.Unix() / 60
	i := ab + n
	for i < len(z) && z[i].Soll.Unix()/60 == letzte {
		i++
	}
	return z[:i], i < len(z)
}

// ohneDoppelte fasst Zeilen mit gleicher Soll-Minute, Linie und Richtung zusammen: DELFI führt manche Züge
// doppelt (etwa „470“ und „60470“). Es bleibt die Zeile mit Echtzeit, sonst die erste.
func ohneDoppelte(z []TafelZeile) []TafelZeile {
	type schluessel struct {
		minute          int64
		linie, richtung string
	}
	stelle := map[schluessel]int{}
	aus := z[:0]
	for _, x := range z {
		k := schluessel{x.Soll.Unix() / 60, x.Linie, x.Richtung}
		if i, ok := stelle[k]; ok {
			if aus[i].Ist == nil && x.Ist != nil {
				aus[i] = x
			}
			continue
		}
		stelle[k] = len(aus)
		aus = append(aus, x)
	}
	return aus
}

// faehrtVonBis liefert den ersten und den letzten Halt des Stücks, das die Fahrt um Halt i herum durchfährt: Es beginnt, wo
// sie zuletzt abfährt, ohne angekommen zu sein, und endet, wo sie ankommt und nicht weiterfährt. Fallen Halte am Rand ganz
// aus, zählt der nächste bediente. Ausgefallene Fahrten und Halte, die sie auslässt, behalten ihren ganzen Weg.
func (l *Lage) faehrtVonBis(i int) (von, bis int) {
	n := len(l.Bedient)
	if l.Ausgefallen || !l.Bedient[i] {
		return 0, n - 1
	}
	von, bis = i, i
	for k := i + 1; k < n && !l.AbAus[bis]; k++ {
		if l.Bedient[k] && !l.AnAus[k] {
			bis = k
		}
	}
	for k := i - 1; k >= 0 && !l.AnAus[von]; k-- {
		if l.Bedient[k] && !l.AbAus[k] {
			von = k
		}
	}
	return von, bis
}

// tafelZeile baut die Zeile einer Fahrt am Halt pos.
func (a *Auskunft) tafelZeile(p *Fahrplan, f int32, pos int, soll int64, art string, l *Lage) TafelZeile {
	s, e := p.Positionen(f)
	x := p.Fahrten[f]
	z := TafelZeile{Soll: unixZeit(soll).In(a.zone), Linie: p.Linien[x.Linie].Name, Nummer: x.Nummer, Verkehr: Verkehrsklasse(p.Linien[x.Linie].Typ),
		Steig: p.Halte[p.HaltIdx[s+int32(pos)]].Name, Status: "planmäßig", Ueber: []string{}}
	ende := p.HaltIdx[e-1]
	if art == "an" {
		ende = p.HaltIdx[s]
	}
	z.Richtung, z.ZielName, z.Zug = p.Halte[ort(p, ende)].Name, a.zielName(p, ende), a.zugname(p, f)
	schritt := 1
	if art == "an" {
		schritt = -1
	}
	von, bis := l.faehrtVonBis(pos)
	if teil := p.HaltIdx[s+int32(bis)]; art == "ab" && bis > pos && ort(p, teil) != ort(p, ende) {
		z.EndetIn = a.zielName(p, teil)
	}
	if teil := p.HaltIdx[s+int32(von)]; art == "an" && von < pos && ort(p, teil) != ort(p, ende) {
		z.BeginntIn = a.zielName(p, teil)
	}
	for i := pos + schritt; i >= von && i <= bis && len(z.Ueber) < a.e.TafelUeber; i += schritt {
		if h := p.HaltIdx[s+int32(i)]; l.Bedient[i] && h != ende {
			if n := p.Halte[ort(p, h)].Name; n != z.Richtung && (len(z.Ueber) == 0 || z.Ueber[len(z.Ueber)-1] != n) {
				z.Ueber = append(z.Ueber, n)
			}
		}
	}
	if art == "an" {
		for i, j := 0, len(z.Ueber)-1; i < j; i, j = i+1, j-1 {
			z.Ueber[i], z.Ueber[j] = z.Ueber[j], z.Ueber[i]
		}
	}
	switch {
	case l.Ausgefallen:
		z.Status = "ausgefallen"
	case !l.Bedient[pos], art == "ab" && l.AbAus[pos], art == "an" && l.AnAus[pos]:
		z.Status = "halt_entfaellt"
	case !l.Echtzeit:
		z.Status = "ohne_echtzeit"
	default:
		ist := l.Ab[pos]
		if art == "an" {
			ist = l.An[pos]
		}
		it := unixZeit(ist).In(a.zone)
		v := runde(float64(ist-soll) / 60)
		z.Ist, z.Verspaetung = &it, &v
	}
	return z
}

// tafelGleise ergänzt die Gleise aus IRIS; ohne Gleisquelle oder bei einem Fehler bleibt die Spalte leer.
func (a *Auskunft) tafelGleise(ctx context.Context, t *Tafel, von, bis Datum) {
	gq, ok := a.q.(Gleisquelle)
	if !ok || len(t.Zeilen) == 0 {
		return
	}
	var zuege []string // roh und bereinigt: IRIS schreibt Nummern ohne führende Nullen
	for _, z := range t.Zeilen {
		if z.Nummer != "" {
			zuege = append(zuege, z.Nummer, ZugNummer(z.Nummer))
		}
	}
	g, err := gq.TafelGleise(ctx, von, bis, zuege)
	if err != nil {
		a.log.Warn("Gleise für die Tafel nicht gelesen", "bahnhof", t.Bahnhof, "fehler", err)
		vermisst(ctx)
		t.Hinweise = append(t.Hinweise, "Die Gleise ließen sich gerade nicht laden; die Tafel zeigt Zeiten und Züge.")
		return
	}
	for i := range t.Zeilen {
		z := &t.Zeilen[i]
		if z.Nummer == "" {
			continue
		}
		zug := ZugNummer(z.Nummer)
		if t.Art == "an" {
			zug = "an:" + zug
		}
		if x, ok := g[irisSchluessel{zug, z.Soll.Unix() / 60}]; ok {
			z.Gleis = x[0]
			if x[1] != "" && x[1] != x[0] {
				z.GleisIst = x[1]
			}
			t.Gleise = true
		}
	}
}
