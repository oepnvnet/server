package abfrage

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/oepnvnet/server/internal/datenbank"
)

// Auswertung der Aufzüge und Rolltreppen seit Beginn der Aufzeichnung: die Zahlen in der Sicht „Zahlen“ und die Seite
// „Aufzüge und Rolltreppen“. Beide rechnen aus denselben Ausfällen (anlagenAusfaelle); Quellen, Status, Typen, Grenzen
// und Schritte stehen in editor.anlagen_*.

// anlagenAusfall ist ein Ausfall einer Anlage von beginn bis ende (Unix-Sekunden); beendet sagt, ob ende gilt.
// erste: Der Ausfall stand schon in der ersten Meldung der Anlage, sein Beginn liegt vor der Aufzeichnung.
type anlagenAusfall struct {
	id, typ, bahnhof, beschreibung, grund string
	beginn, ende                          int64
	beendet, erste                        bool
}

// anlagenBasis sind die gelesenen Daten, aus denen Sicht „Zahlen“ und Seite rechnen.
type anlagenBasis struct {
	alle    []anlagenAusfall
	gesamt  map[string]int            // Anlagen je Typ (Schlüssel der Quelle)
	bestand map[string]map[string]int // Bahnhof → Typ → Zahl der Anlagen dort
	aktuell map[string]string         // je Anlage der jüngste gemeldete Grund
	seit    int64                     // erste Meldung der Aufzeichnung (Unix-Sekunden), 0 wenn unbekannt
}

var (
	abfrageAnlagenBestand      = datenbank.Benenne("anlagen_bestand")
	abfrageAnlagenAusfaelle    = datenbank.Benenne("anlagen_ausfaelle")
	abfrageAnlagenAusfallGrund = datenbank.Benenne("anlagen_ausfall_grund")
	abfrageAnlagenBeginn       = datenbank.Benenne("anlagen_beginn")
)

// anlagenAusfaelle liest alle Ausfälle der Aufzüge und Rolltreppen, die Zahl der Anlagen je Typ und Bahnhof und je Anlage
// den letzten gemeldeten Grund.
func (d *Dienst) anlagenAusfaelle(ctx context.Context) (*anlagenBasis, error) {
	var err error
	alle, gesamt, aktuell := []anlagenAusfall(nil), map[string]int{}, map[string]string{}
	bestand := map[string]map[string]int{}
	seit := int64(0)
	typen, _, _ := d.anlagenTypen()
	par := []any{clickhouse.Named("quellen", d.e.AnlagenQuellen), clickhouse.Named("typen", typen), clickhouse.Named("ausfall", d.e.AnlagenAusfall)}
	const stamm = "SELECT anlage_id, argMax(typ, abgerufen) AS typ, argMax(bahnhof, abgerufen) AS bahnhof, argMax(beschreibung, abgerufen) AS beschreibung," +
		" argMax(vorhanden, abgerufen) AS vorhanden" +
		" FROM anlage WHERE quelle IN (@quellen) GROUP BY anlage_id HAVING vorhanden = 1 AND toString(typ) IN (@typen)"
	// Bestand je Typ und Bahnhof
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageAnlagenBestand, "SELECT toString(t.typ), ifNull(n.name, ''), count() FROM ("+stamm+") AS t"+
		" LEFT JOIN (SELECT stada, argMax(name, abgerufen) AS name FROM netex_bahnhof WHERE stada != '' GROUP BY stada) AS n ON n.stada = t.bahnhof GROUP BY t.typ, n.name", par...)
	if err != nil {
		return nil, uebersetze(err)
	}
	for rows.Next() {
		var t, b string
		var n uint64
		if err := rows.Scan(&t, &b, &n); err != nil {
			rows.Close()
			return nil, uebersetze(err)
		}
		gesamt[t] += int(n)
		if b != "" {
			if bestand[b] == nil {
				bestand[b] = map[string]int{}
			}
			bestand[b][t] += int(n)
		}
	}
	rows.Close()
	// Ausfälle: Wechsel des Zustands je Anlage, dann je Ausfall Beginn und Ende
	rows, err = d.l.Zeilen(d.grenzen(ctx), abfrageAnlagenAusfaelle, `WITH
  s AS (SELECT anlage_id, abgerufen, toInt8(status IN (@ausfall)) AS aus, erlaeuterung AS erl FROM anlage_status
        WHERE quelle IN (@quellen) AND vorhanden = 1 AND anlage_id IN (SELECT anlage_id FROM (`+stamm+`))),
  w AS (SELECT anlage_id, abgerufen, aus, erl, lagInFrame(aus, 1, toInt8(-1)) OVER (PARTITION BY anlage_id ORDER BY abgerufen ROWS BETWEEN 1 PRECEDING AND CURRENT ROW) AS vorher FROM s),
  k AS (SELECT anlage_id, abgerufen, aus, erl, vorher = -1 AS erste FROM w WHERE aus != vorher),
  e AS (SELECT anlage_id, abgerufen AS beginn, aus, erl, erste,
          leadInFrame(abgerufen) OVER (PARTITION BY anlage_id ORDER BY abgerufen ROWS BETWEEN CURRENT ROW AND 1 FOLLOWING) AS ende,
          leadInFrame(toUInt8(1), 1, toUInt8(0)) OVER (PARTITION BY anlage_id ORDER BY abgerufen ROWS BETWEEN CURRENT ROW AND 1 FOLLOWING) AS beendet FROM k),
  t AS (`+stamm+`),
  n AS (SELECT stada, argMax(name, abgerufen) AS name FROM netex_bahnhof WHERE stada != '' GROUP BY stada)
SELECT e.anlage_id, toString(t.typ), ifNull(n.name, ''), toString(t.beschreibung), toString(e.erl), toInt64(toUnixTimestamp(e.beginn)), toInt64(toUnixTimestamp(e.ende)), e.beendet, e.erste
FROM e INNER JOIN t ON t.anlage_id = e.anlage_id LEFT JOIN n ON n.stada = t.bahnhof WHERE e.aus = 1`, par...)
	if err != nil {
		return nil, uebersetze(err)
	}
	defer rows.Close()
	for rows.Next() {
		var x anlagenAusfall
		var beendet uint8
		if err := rows.Scan(&x.id, &x.typ, &x.bahnhof, &x.beschreibung, &x.grund, &x.beginn, &x.ende, &beendet, &x.erste); err != nil {
			return nil, uebersetze(err)
		}
		x.beendet = beendet == 1
		alle = append(alle, x)
	}
	if err := rows.Err(); err != nil {
		return nil, uebersetze(err)
	}
	// der jüngste gemeldete Grund je Anlage: bei einem laufenden Ausfall gilt er, nicht der vom Beginn
	g, err := d.l.Zeilen(d.grenzen(ctx), abfrageAnlagenAusfallGrund, "SELECT anlage_id, toString(argMax(erlaeuterung, abgerufen)) AS erl FROM anlage_status WHERE quelle IN (@quellen) AND vorhanden = 1 GROUP BY anlage_id", par...)
	if err != nil {
		return nil, uebersetze(err)
	}
	defer g.Close()
	for g.Next() {
		var id, erl string
		if err := g.Scan(&id, &erl); err != nil {
			return nil, uebersetze(err)
		}
		aktuell[id] = erl
	}
	if err := g.Err(); err != nil {
		return nil, uebersetze(err)
	}
	// Beginn der Aufzeichnung: die erste Meldung; ohne sie der erste Ausfall
	f, err := d.l.Zeilen(d.grenzen(ctx), abfrageAnlagenBeginn, "SELECT toInt64(toUnixTimestamp(min(abgerufen))) FROM anlage_status WHERE quelle IN (@quellen)", par[0])
	if err != nil {
		return nil, uebersetze(err)
	}
	defer f.Close()
	if f.Next() {
		if err := f.Scan(&seit); err != nil {
			return nil, uebersetze(err)
		}
	}
	if seit == 0 {
		for _, x := range alle {
			if seit == 0 || x.beginn < seit {
				seit = x.beginn
			}
		}
	}
	return &anlagenBasis{alle: alle, gesamt: gesamt, bestand: bestand, aktuell: aktuell, seit: seit}, nil
}

// uebersetze2 reicht nil durch und übersetzt jeden anderen Fehler.
func uebersetze2(err error) error {
	if err == nil {
		return nil
	}
	return uebersetze(err)
}

// AnlagenVerlauf zählt je Schritt, wie viele Anlagen außer Betrieb waren, getrennt nach Typ (Reihenfolge wie Typen).
type AnlagenVerlauf struct {
	Von      int64   `json:"von"`       // Unix-Sekunden des ersten Punkts
	Bis      int64   `json:"bis"`       // Zeitpunkt des letzten Punkts (jetzt)
	SchrittS int64   `json:"schritt_s"` // Abstand der Punkte; der letzte Punkt liegt bei „jetzt“ und kann näher liegen
	Aus      [][]int `json:"aus"`       // je Typ ein Wert je Punkt
}

// AnlagenGrund zählt Ausfälle mit demselben Grund.
type AnlagenGrund struct {
	Grund   string `json:"grund"`
	Aktuell int    `json:"aktuell"` // gerade außer Betrieb
	Alle    int    `json:"alle"`    // alle Ausfälle seit Beginn der Aufzeichnung
}

// AnlagenKennzahlen sind die Zahlen, die über die Zeit und die Gründe der Ausfälle berichten.
type AnlagenKennzahlen struct {
	Verlauf    AnlagenVerlauf `json:"verlauf"`
	NeuStunden int            `json:"neu_stunden"` // so lange zurück zählen „neu“ und „behoben“ (editor.anlagen_neu_stunden)
	Neu        int            `json:"neu"`         // in diesem Zeitraum ausgefallen
	Behoben    int            `json:"behoben"`     // in diesem Zeitraum wieder in Betrieb
	Gruende    []AnlagenGrund `json:"gruende"`
	Beginn     []int          `json:"beginn_je_stunde"` // Ausfälle, die in dieser Stunde des Tages begannen (Ortszeit), ohne die schon vor der Aufzeichnung
	Ende       []int          `json:"ende_je_stunde"`   // beendete Ausfälle nach Stunde des Tages
}

// grundText ist der Grund eines Ausfalls auf Deutsch: bei laufenden Ausfällen der jüngste gemeldete.
func (d *Dienst) grundText(x anlagenAusfall, aktuell map[string]string) string {
	g := x.grund
	if !x.beendet && aktuell[x.id] != "" {
		g = aktuell[x.id]
	}
	if strings.TrimSpace(g) == "" {
		return "ohne Angabe"
	}
	return d.anlagenGrund(g)
}

// anlagenKennzahlen rechnet Verlauf, Neu und Behoben, Gründe und Stundenverteilung aus den Ausfällen.
func (d *Dienst) anlagenKennzahlen(alle []anlagenAusfall, aktuell map[string]string, typen []string) AnlagenKennzahlen {
	jetzt := d.jetzt().Unix()
	k := AnlagenKennzahlen{NeuStunden: d.e.AnlagenNeuStunden, Beginn: make([]int, 24), Ende: make([]int, 24), Gruende: []AnlagenGrund{}}
	zone := mustZone(d.e.Zeitzone)
	grenze := jetzt - int64(d.e.AnlagenNeuStunden)*3600
	jeGrund := map[string]*AnlagenGrund{}
	for _, x := range alle {
		g := d.grundText(x, aktuell)
		z := jeGrund[g]
		if z == nil {
			z = &AnlagenGrund{Grund: g}
			jeGrund[g] = z
		}
		z.Alle++
		if !x.beendet {
			z.Aktuell++
		}
		if !x.erste {
			k.Beginn[time.Unix(x.beginn, 0).In(zone).Hour()]++
			if x.beginn >= grenze {
				k.Neu++
			}
		}
		if x.beendet {
			k.Ende[time.Unix(x.ende, 0).In(zone).Hour()]++
			if x.ende >= grenze {
				k.Behoben++
			}
		}
	}
	for _, z := range jeGrund {
		k.Gruende = append(k.Gruende, *z)
	}
	sort.Slice(k.Gruende, func(i, j int) bool {
		a, b := k.Gruende[i], k.Gruende[j]
		return cmp.Or(cmp.Compare(b.Aktuell, a.Aktuell), cmp.Compare(b.Alle, a.Alle), strings.Compare(a.Grund, b.Grund)) < 0
	})
	k.Verlauf = d.ausfallVerlauf(alle, typen, jetzt)
	return k
}

// ausfallVerlauf zählt je Punkt die Ausfälle, die zu diesem Zeitpunkt liefen. Die Punkte beginnen mit dem ersten
// Ausfall (auf ganze Schritte gerundet) und enden bei jetzt; wären es mehr als editor.anlagen_verlauf_punkte, wird der
// Schritt ein Vielfaches des eingestellten.
func (d *Dienst) ausfallVerlauf(alle []anlagenAusfall, typen []string, jetzt int64) AnlagenVerlauf {
	v := AnlagenVerlauf{Aus: make([][]int, len(typen))}
	for i := range v.Aus {
		v.Aus[i] = []int{}
	}
	if len(alle) == 0 {
		return v
	}
	schritt := max(int64(d.e.AnlagenVerlaufSchritt.D().Seconds()), 1)
	erster := alle[0].beginn
	for _, x := range alle {
		erster = min(erster, x.beginn)
	}
	von := erster / schritt * schritt
	// Punkte: von bis jetzt in ganzen Schritten plus der Punkt bei jetzt; zu viele, dann Vielfache des eingestellten Schritts
	grund := schritt
	for (jetzt-von)/schritt+2 > int64(d.e.AnlagenVerlaufPunkte) && schritt < jetzt-von+grund {
		schritt += grund
		von = erster / schritt * schritt
	}
	v.Von, v.SchrittS = von, schritt
	je := map[string]int{}
	for i, t := range typen {
		je[t] = i
	}
	// ein Ereignis je Beginn (+1) und Ende (−1), nach Zeit geordnet, dann in einem Durchlauf über die Punkte
	type ereignis struct {
		t   int64
		typ int
		d   int
	}
	var ev []ereignis
	for _, x := range alle {
		i, ok := je[x.typ]
		if !ok {
			continue
		}
		ev = append(ev, ereignis{x.beginn, i, 1})
		if x.beendet {
			ev = append(ev, ereignis{x.ende, i, -1})
		}
	}
	slices.SortFunc(ev, func(a, b ereignis) int { return cmp.Compare(a.t, b.t) })
	var zeiten []int64
	for t := von; t <= jetzt; t += schritt {
		zeiten = append(zeiten, t)
	}
	if len(zeiten) == 0 || zeiten[len(zeiten)-1] < jetzt {
		zeiten = append(zeiten, jetzt) // der letzte Punkt zeigt den Stand von jetzt
	}
	v.Bis = zeiten[len(zeiten)-1]
	stand, j := make([]int, len(typen)), 0
	for _, t := range zeiten {
		for j < len(ev) && ev[j].t <= t {
			stand[ev[j].typ] += ev[j].d
			j++
		}
		for i := range typen {
			v.Aus[i] = append(v.Aus[i], stand[i])
		}
	}
	return v
}

// AnlageZeile ist ein Ausfall oder eine Anlage in den Listen der Seite.
type AnlageZeile struct {
	ID           string  `json:"id"`
	Typ          string  `json:"typ"`
	Bahnhof      string  `json:"bahnhof"`
	Beschreibung string  `json:"beschreibung"`
	Grund        string  `json:"grund"`
	Seit         int64   `json:"seit,omitempty"`        // Beginn des Ausfalls (Unix-Sekunden)
	SeitBeginn   bool    `json:"seit_beginn,omitempty"` // schon vor der Aufzeichnung außer Betrieb, Beginn unbekannt
	Ende         int64   `json:"ende,omitempty"`
	Stunden      float64 `json:"stunden"`
	Ausfaelle    int     `json:"ausfaelle"` // Ausfälle dieser Anlage seit Beginn der Aufzeichnung
	Aus          bool    `json:"aus"`       // gerade außer Betrieb
}

// AnlagenUebersicht ist die Antwort für die Seite „Aufzüge und Rolltreppen“: alle Zahlen der Sicht „Zahlen“ und dazu
// die Listen der Anlagen.
type AnlagenUebersicht struct {
	Stand string `json:"stand"` // RFC 3339
	*ZahlenAnlagen
	Aus        []AnlageZeile `json:"aus"` // gerade außer Betrieb, die am längsten zuerst
	AusGesamt  int           `json:"aus_gesamt"`
	Laengste   []AnlageZeile `json:"laengste"`   // beendete Ausfälle, die längsten zuerst
	Haeufigste []AnlageZeile `json:"haeufigste"` // Anlagen mit den meisten Ausfällen
	Netz       []string      `json:"netz"`       // Bahnhöfe der Listen, zu denen die Auswertung Ankünfte kennt
}

// AnlagenUebersicht liefert die Seite „Aufzüge und Rolltreppen“.
func (d *Dienst) AnlagenUebersicht(ctx context.Context) (*AnlagenUebersicht, error) {
	jetzt := d.jetzt()
	schluessel := "anlagen-uebersicht|" + jetzt.Truncate(time.Minute).Format(time.RFC3339)
	if u, ok := d.ausSpeicher(schluessel).(*AnlagenUebersicht); ok {
		return u, nil
	}
	if err := d.belegeWartend(ctx); err != nil {
		return nil, err
	}
	defer d.frei()
	basis, err := d.anlagenAusfaelle(ctx)
	if err != nil {
		return nil, err
	}
	alle, aktuell := basis.alle, basis.aktuell
	_, name, _ := d.anlagenTypen()
	u := &AnlagenUebersicht{Stand: jetzt.Format(time.RFC3339), ZahlenAnlagen: d.anlagenZahlen(basis), Aus: []AnlageZeile{}, Laengste: []AnlageZeile{}, Haeufigste: []AnlageZeile{}, Netz: []string{}}
	je := map[string]*AnlageZeile{}
	zeile := func(x anlagenAusfall) AnlageZeile {
		z := AnlageZeile{ID: x.id, Typ: name[x.typ], Bahnhof: x.bahnhof, Beschreibung: x.beschreibung, Grund: d.grundText(x, aktuell), Seit: x.beginn, SeitBeginn: x.erste, Aus: !x.beendet}
		ende := jetzt.Unix()
		if x.beendet {
			ende, z.Ende = x.ende, x.ende
		}
		z.Stunden = float64(ende-x.beginn) / 3600
		return z
	}
	for _, x := range alle {
		z := je[x.id]
		if z == nil {
			z = &AnlageZeile{ID: x.id, Typ: name[x.typ], Bahnhof: x.bahnhof, Beschreibung: x.beschreibung}
			je[x.id] = z
		}
		z.Ausfaelle++
		ende := jetzt.Unix()
		if x.beendet {
			ende = x.ende
		}
		z.Stunden += float64(ende-x.beginn) / 3600
		z.Aus = z.Aus || !x.beendet
		if !x.beendet {
			u.Aus = append(u.Aus, zeile(x))
		} else if !x.erste {
			u.Laengste = append(u.Laengste, zeile(x))
		}
	}
	for _, z := range je {
		if z.Ausfaelle > 1 || z.Aus {
			u.Haeufigste = append(u.Haeufigste, *z)
		}
	}
	// Ausfälle je Anlage in die Zeilen der Listen übernehmen
	for i := range u.Aus {
		u.Aus[i].Ausfaelle = je[u.Aus[i].ID].Ausfaelle
	}
	for i := range u.Laengste {
		u.Laengste[i].Ausfaelle = je[u.Laengste[i].ID].Ausfaelle
	}
	u.AusGesamt = len(u.Aus)
	// die am längsten stehen zuerst; ohne bekannten Beginn (vor der Aufzeichnung) vorn, denn sie stehen mindestens so lange
	sort.Slice(u.Aus, func(i, j int) bool {
		a, b := u.Aus[i], u.Aus[j]
		if a.SeitBeginn != b.SeitBeginn {
			return a.SeitBeginn
		}
		return cmp.Or(cmp.Compare(a.Seit, b.Seit), strings.Compare(a.Bahnhof, b.Bahnhof), strings.Compare(a.ID, b.ID)) < 0
	})
	if len(u.Aus) > d.e.AnlagenListeMax {
		u.Aus = u.Aus[:d.e.AnlagenListeMax]
	}
	sort.Slice(u.Laengste, func(i, j int) bool {
		a, b := u.Laengste[i], u.Laengste[j]
		return cmp.Or(cmp.Compare(b.Stunden, a.Stunden), strings.Compare(a.Bahnhof, b.Bahnhof), strings.Compare(a.ID, b.ID)) < 0
	})
	u.Laengste = u.Laengste[:min(len(u.Laengste), d.e.AnlagenTop)]
	sort.Slice(u.Haeufigste, func(i, j int) bool {
		a, b := u.Haeufigste[i], u.Haeufigste[j]
		return cmp.Or(cmp.Compare(b.Ausfaelle, a.Ausfaelle), cmp.Compare(b.Stunden, a.Stunden), strings.Compare(a.ID, b.ID)) < 0
	})
	u.Haeufigste = u.Haeufigste[:min(len(u.Haeufigste), d.e.AnlagenTop)]
	if u.Netz, err = d.bahnhoefeImNetz(ctx, u); err != nil {
		return nil, err
	}
	d.inSpeicher(schluessel, u, d.ortsTag(jetzt), d.ortsTag(jetzt))
	return u, nil
}

var abfrageBahnhoefeImNetz = datenbank.Benenne("bahnhoefe_im_netz")

// bahnhoefeImNetz nennt von den Bahnhöfen der Listen die, zu denen die Ankünfte der letzten editor.anlagen_netz_tage
// Tage etwas wissen: nur dort führt der Link zur Auswertung des Bahnhofs ins Leere.
func (d *Dienst) bahnhoefeImNetz(ctx context.Context, u *AnlagenUebersicht) ([]string, error) {
	set := map[string]bool{}
	for _, l := range [][]AnlageZeile{u.Aus, u.Laengste, u.Haeufigste} {
		for _, z := range l {
			if z.Bahnhof != "" {
				set[z.Bahnhof] = true
			}
		}
	}
	for _, b := range u.ZahlenAnlagen.Bahnhoefe {
		set[b.Bahnhof] = true
	}
	namen := make([]string, 0, len(set))
	for n := range set {
		namen = append(namen, n)
	}
	if len(namen) == 0 {
		return []string{}, nil
	}
	// die Quellen der Aufzüge nennen Bahnhöfe anders als die Fakten („Mainz Hbf“, „Mainz, Hauptbahnhof“): gefragt sind die
	// Namen in den Fakten, zurück kommen die der Aufzüge
	zu := map[string][]string{}
	for _, n := range namen {
		for _, f := range d.v.stationsnamen(n) {
			zu[f] = append(zu[f], n)
		}
	}
	namen = slices.Sorted(maps.Keys(zu))
	ab := d.ortsTag(d.jetzt().AddDate(0, 0, -d.e.AnlagenNetzTage))
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageBahnhoefeImNetz, "SELECT DISTINCT station_name FROM ankunft_bahnhof_aktuell WHERE tag >= toDate(@ab) AND station_name IN (@namen)",
		clickhouse.Named("ab", ab), clickhouse.Named("namen", namen))
	if err != nil {
		return nil, uebersetze(err)
	}
	defer rows.Close()
	aus := []string{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, uebersetze(err)
		}
		aus = append(aus, zu[n]...)
	}
	sort.Strings(aus)
	return slices.Compact(aus), uebersetze2(rows.Err())
}

// BahnhofZeile ist ein Bahnhof in einer Rangliste, gerechnet für alle Anlagen oder für einen Typ.
type BahnhofZeile struct {
	Bahnhof   string  `json:"bahnhof"`
	Anlagen   int     `json:"anlagen"`   // Anlagen dort (des Typs)
	Betroffen int     `json:"betroffen"` // davon mindestens einmal ausgefallen
	Ausfaelle int     `json:"ausfaelle"` // alle Ausfälle seit Beginn der Aufzeichnung
	Aus       int     `json:"aus"`       // gerade außer Betrieb
	Stunden   float64 `json:"stunden"`   // Ausfallstunden zusammen
	JeAnlage  float64 `json:"je_anlage"` // Ausfälle je Anlage
	ZeitAus   float64 `json:"zeit_aus"`  // Anteil der Zeit, die eine Anlage dort im Mittel außer Betrieb war, in Prozent
}

// BahnhofListe ist eine Rangliste: Art ist „alle“ oder der Name des Typs, Mass „absolut“ oder „relativ“.
type BahnhofListe struct {
	Art    string         `json:"art"`
	Mass   string         `json:"mass"`
	Min    int            `json:"min"` // relativ: nur Bahnhöfe mit so vielen Anlagen (editor.anlagen_bahnhof_min)
	Zeilen []BahnhofZeile `json:"zeilen"`
}

// bahnhofListen rechnet je Art (alle, jeder Typ) die Rangliste absolut (meiste Ausfälle) und relativ (größter Anteil der
// Zeit außer Betrieb, nur Bahnhöfe mit mindestens editor.anlagen_bahnhof_min Anlagen). Relativ bezieht die Ausfälle auf
// die Zahl der Anlagen und die beobachtete Zeit, damit große und kleine Bahnhöfe vergleichbar sind.
func (d *Dienst) bahnhofListen(b *anlagenBasis, typen []string, name map[string]string) []BahnhofListe {
	jetzt := d.jetzt().Unix()
	beobachtet := float64(jetzt-b.seit) / 3600
	type summe struct {
		ausfaelle, aus int
		stunden        float64
		betroffen      map[string]bool
	}
	je := map[string]map[string]*summe{} // Bahnhof → Typ → Summe
	for _, x := range b.alle {
		if x.bahnhof == "" {
			continue
		}
		if je[x.bahnhof] == nil {
			je[x.bahnhof] = map[string]*summe{}
		}
		s := je[x.bahnhof][x.typ]
		if s == nil {
			s = &summe{betroffen: map[string]bool{}}
			je[x.bahnhof][x.typ] = s
		}
		ende := jetzt
		if x.beendet {
			ende = x.ende
		}
		s.ausfaelle++
		s.stunden += float64(ende-x.beginn) / 3600
		s.betroffen[x.id] = true
		if !x.beendet {
			s.aus++
		}
	}
	arten := append([]string{""}, typen...)
	var listen []BahnhofListe
	for _, art := range arten {
		var zeilen []BahnhofZeile
		for bahnhof, nach := range je {
			z := BahnhofZeile{Bahnhof: bahnhof}
			betroffen := map[string]bool{}
			for _, t := range typen {
				if art != "" && t != art {
					continue
				}
				z.Anlagen += b.bestand[bahnhof][t]
				if s := nach[t]; s != nil {
					z.Ausfaelle += s.ausfaelle
					z.Aus += s.aus
					z.Stunden += s.stunden
					for id := range s.betroffen {
						betroffen[id] = true
					}
				}
			}
			z.Betroffen = len(betroffen)
			if z.Ausfaelle == 0 || z.Anlagen == 0 {
				continue
			}
			z.JeAnlage = float64(z.Ausfaelle) / float64(z.Anlagen)
			if beobachtet > 0 {
				z.ZeitAus = 100 * z.Stunden / (float64(z.Anlagen) * beobachtet)
			}
			zeilen = append(zeilen, z)
		}
		bezeichnung := "alle"
		if art != "" {
			bezeichnung = name[art]
		}
		absolut := slices.Clone(zeilen)
		sort.Slice(absolut, func(i, j int) bool {
			x, y := absolut[i], absolut[j]
			return cmp.Or(cmp.Compare(y.Ausfaelle, x.Ausfaelle), cmp.Compare(y.Stunden, x.Stunden), strings.Compare(x.Bahnhof, y.Bahnhof)) < 0
		})
		relativ := slices.DeleteFunc(slices.Clone(zeilen), func(z BahnhofZeile) bool { return z.Anlagen < d.e.AnlagenBahnhofMin })
		sort.Slice(relativ, func(i, j int) bool {
			x, y := relativ[i], relativ[j]
			return cmp.Or(cmp.Compare(y.ZeitAus, x.ZeitAus), cmp.Compare(y.JeAnlage, x.JeAnlage), strings.Compare(x.Bahnhof, y.Bahnhof)) < 0
		})
		kappe := func(l []BahnhofZeile) []BahnhofZeile {
			if l == nil {
				return []BahnhofZeile{}
			}
			return l[:min(len(l), d.e.ZahlenBahnhoefe)]
		}
		listen = append(listen, BahnhofListe{Art: bezeichnung, Mass: "absolut", Min: 1, Zeilen: kappe(absolut)},
			BahnhofListe{Art: bezeichnung, Mass: "relativ", Min: d.e.AnlagenBahnhofMin, Zeilen: kappe(relativ)})
	}
	return listen
}
