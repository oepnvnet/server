package abfrage

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/oepnvnet/server/internal/datenbank"
)

// Zahlen für die Sicht „Zahlen“: was an einem Tag fuhr (je Gattung), wie spät, wie die Tage der Aufzeichnung
// verliefen und wie es den Aufzügen und Rolltreppen geht. Grenzen und Stufen stehen in editor.zahlen_*.

// ZahlenGattung ist eine Gattung an einem Tag.
type ZahlenGattung struct {
	Gattung        string   `json:"gattung"`
	Bereich        string   `json:"bereich"`
	Fahrten        uint64   `json:"fahrten"`
	Halte          uint64   `json:"halte"`
	MitEchtzeit    uint64   `json:"mit_echtzeit"`
	Puenktlichkeit *float64 `json:"puenktlichkeit"`
	Mittel         *float64 `json:"mittel"`
	Verspaetet     uint64   `json:"verspaetet"`  // Halte mit Echtzeit über der Toleranz
	Ausgefallen    uint64   `json:"ausgefallen"` // Fahrten mit mindestens einem ausgefallenen Halt
	ZahlenStrecke
}

// ZahlenKlasse ist eine Stufe der Verspätung: Halte mit Echtzeit bis Bis Minuten (0: pünktlich; -1: offen nach oben).
type ZahlenKlasse struct {
	Von   int    `json:"von_min"`
	Bis   int    `json:"bis_min"`
	Halte uint64 `json:"halte"`
}

// ZahlenTag fasst einen Tag der Aufzeichnung zusammen.
type ZahlenTag struct {
	Tag            string   `json:"tag"`
	Fahrten        uint64   `json:"fahrten"`
	Halte          uint64   `json:"halte"`
	MitEchtzeit    uint64   `json:"mit_echtzeit"`
	Puenktlichkeit *float64 `json:"puenktlichkeit"`
	Mittel         *float64 `json:"mittel"`
	Ausgefallen    uint64   `json:"ausgefallen"`
}

// ZahlenAnlagen beschreibt Ausfälle von Aufzügen und Rolltreppen seit Beginn der Aufzeichnung.
type ZahlenAnlagen struct {
	Typen []struct {
		Typ      string `json:"typ"`
		Mehrzahl string `json:"mehrzahl"`
		Gesamt   int    `json:"gesamt"`
		Aus      int    `json:"aus"` // gerade außer Betrieb
	} `json:"typen"`
	// gerade außer Betrieb, je Stufe der Dauer (editor.zahlen_dauer_stunden: bis 1 h, bis 6 h …, darüber)
	SeitStufen []ZahlenStufe `json:"seit_stufen"`
	SeitBeginn int           `json:"seit_beginn"` // schon zu Beginn der Aufzeichnung außer Betrieb, Dauer unbekannt
	SeitMitte  *float64      `json:"seit_mitte_h"`
	// beendete Ausfälle: Zahl, Hälfte (Median) und drei Viertel nach so vielen Stunden wieder in Betrieb
	Beendet        int           `json:"beendet"`
	DauerMitte     *float64      `json:"dauer_mitte_h"`
	DauerViertel   *float64      `json:"dauer_dreiviertel_h"`
	DauerStufen    []ZahlenStufe `json:"dauer_stufen"`
	Bahnhoefe      []ZahlenOrt   `json:"bahnhoefe"` // die mit den meisten Ausfällen
	Ausfaelle      int           `json:"ausfaelle"` // alle Ausfälle seit Beginn der Aufzeichnung
	AnlagenMitAus  int           `json:"anlagen_mit_ausfall"`
	AufzeichnungAb string        `json:"aufzeichnung_ab"`
	AnlagenKennzahlen
	// je Typ: Ausfälle seit Beginn der Aufzeichnung und Hälfte der beendeten Ausfälle nach so vielen Stunden behoben
	AusfaelleJeTyp []ZahlenTypAusfaelle `json:"ausfaelle_je_typ"`
	// Ranglisten der Bahnhöfe: je Art (alle, Aufzug, Rolltreppe) absolut und relativ
	BahnhofListen []BahnhofListe `json:"bahnhof_listen"`
}

// ZahlenTypAusfaelle fasst die Ausfälle eines Typs zusammen.
type ZahlenTypAusfaelle struct {
	Typ        string   `json:"typ"`
	Ausfaelle  int      `json:"ausfaelle"`
	Beendet    int      `json:"beendet"`
	DauerMitte *float64 `json:"dauer_mitte_h"`
}

// ZahlenStufe zählt Ausfälle bis Bis Stunden (0: offen nach oben).
type ZahlenStufe struct {
	Bis    int `json:"bis_h"`
	Anzahl int `json:"anzahl"`
}

// ZahlenOrt ist ein Bahnhof mit Ausfällen.
type ZahlenOrt struct {
	Bahnhof   string  `json:"bahnhof"`
	Ausfaelle int     `json:"ausfaelle"`
	Anlagen   int     `json:"anlagen"` // davon betroffene Anlagen
	Aus       int     `json:"aus"`     // gerade außer Betrieb
	Stunden   float64 `json:"stunden"` // Ausfallstunden zusammen
}

// Zahlen ist die Antwort der Sicht „Zahlen“.
type Zahlen struct {
	Tag            string          `json:"tag"`
	ToleranzMin    int             `json:"toleranz_min"`
	Gattungen      []ZahlenGattung `json:"gattungen"`
	Klassen        []ZahlenKlasse  `json:"klassen"`
	Ausgelassen    uint64          `json:"ausgelassen"` // Halte mit Echtzeit, die ausfielen oder ausgelassen wurden
	Groesste       *ZahlenSpitze   `json:"groesste"`
	Bahnhoefe      uint64          `json:"bahnhoefe"` // bediente Halte (Namen) am Tag
	Linien         uint64          `json:"linien"`
	Tage           []ZahlenTag     `json:"tage"`
	Anlagen        *ZahlenAnlagen  `json:"anlagen"`
	Quellen        []ZahlenQuelle  `json:"quellen"` // Abdeckung je Echtzeitquelle (B1)
	GattungOrdnung []string        `json:"gattung_ordnung"`
	BereichOrdnung []string        `json:"bereich_ordnung"`
	// Pünktlichkeit nach Länge der Fahrt (editor.zahlen_strecke_stufen_km), alle Gattungen; leer ohne Längen
	LaengenStufen []ZahlenLaengenStufe `json:"laengen_stufen"`
	Drittel       []ZahlenDrittel      `json:"drittel"` // Pünktlichkeit nach Lage des Halts in der Fahrt
}

// ZahlenSpitze ist die größte Verspätung des Tages: Gattung und Halt, ohne Linie und Zugnummer.
type ZahlenSpitze struct {
	Minuten float64 `json:"minuten"`
	Gattung string  `json:"gattung"`
	Halt    string  `json:"halt"`
	Zeit    string  `json:"zeit"` // geplante Ankunft, HH:MM
}

// tageTabelle trägt je Betriebstag eine Zeile mit den Zählwerten und den einzeln gezählten Fahrten (datenbank.Verdichtungen).
var tageTabelle = tabelle{datenbank.Aktuell("ankunft_tag"), []string{"tag"}, "sum(halte)", "sum(mit)"}

// verlaufSQL liefert die Abfrage für den Verlauf der letzten editor.zahlen_tage Tage. Mit editor.verdichten kommen
// die Werte aus ankunft_tag (eine Zeile je Tag). Ohne die verdichteten Tabellen zählt die Abfrage über ankunft; die
// exakte Zählung der Fahrten braucht dort für viele Tage mehr Speicher, als editor.max_speicher erlaubt.
func (d *Dienst) verlaufSQL(rohP, rohM string, a *ausschnitt, mittel *Kennzahl, ausgefallen string) string {
	if !d.e.Verdichten {
		return "SELECT toString(tag), uniqExact(fahrt), count(), countIf(echtzeit = 1), " + rohP + ", " + rohM + ", uniqExactIf(fahrt, " + ausgefallen + ")" +
			" FROM ankunft_aktuell WHERE tag BETWEEN toDate(@tag) - (@zahlen_tage - 1) AND toDate(@tag) GROUP BY tag ORDER BY tag"
	}
	p, m := alsZahl(tageTabelle.ausdruck(a.k)), alsZahl(tageTabelle.ausdruck(mittel))
	return "SELECT toString(tag), sum(fahrten), sum(halte), sum(mit), " + p + ", " + m + ", sum(fahrten_ausgefallen)" +
		" FROM ankunft_tag_aktuell WHERE tag BETWEEN toDate(@tag) - (@zahlen_tage - 1) AND toDate(@tag) GROUP BY tag ORDER BY tag"
}

var (
	abfrageZahlenGattungen = datenbank.Benenne("zahlen_gattungen")
	abfrageZahlenStufen    = datenbank.Benenne("zahlen_stufen")
	abfrageZahlenTag       = datenbank.Benenne("zahlen_tag")
	abfrageZahlenVerlauf   = datenbank.Benenne("zahlen_verlauf")
)

// Zahlen liefert die Kennzahlen eines Tages (leer: heute) und den Verlauf der letzten editor.zahlen_tage Tage.
func (d *Dienst) Zahlen(ctx context.Context, tag string) (*Zahlen, error) {
	if tag == "" {
		tag = d.ortsTag(d.jetzt())
	}
	if _, err := time.Parse(time.DateOnly, tag); err != nil {
		return nil, eingabe("Der Tag %q ist kein Datum. Form wie 2026-10-09 verwenden.", tag)
	}
	schluessel := "zahlen|" + tag
	if z, ok := d.ausSpeicher(schluessel).(*Zahlen); ok {
		return z, nil
	}
	a, err := d.ausschnitt("puenktlichkeit", 0, tag, tag, nil)
	if err != nil {
		return nil, err
	}
	mittel, ok1 := d.v.Kennzahl("mittel")
	gattung, ok2 := d.v.Dimension("gattung")
	bereich, ok3 := d.v.Dimension("bereich")
	if !ok1 || !ok2 || !ok3 {
		return nil, eingabe("Die Kennzahl „mittel“ oder die Dimensionen „gattung“ und „bereich“ fehlen im Verzeichnis. Das Verzeichnis des Editors prüfen.")
	}
	if err := d.belegeWartend(ctx); err != nil {
		return nil, err
	}
	defer d.frei()
	z := &Zahlen{Tag: tag, ToleranzMin: a.toleranz, Gattungen: []ZahlenGattung{}, Klassen: []ZahlenKlasse{}, Tage: []ZahlenTag{},
		GattungOrdnung: gattung.Stufen, BereichOrdnung: bereich.Stufen}
	par := append([]any{clickhouse.Named("tag", tag), clickhouse.Named("zahlen_tage", d.e.ZahlenTage)}, a.tolPar...)
	p, m := alsZahl(rohTabelle.ausdruck(a.k)), alsZahl(rohTabelle.ausdruck(mittel))
	gefahren := "echtzeit = 1 AND status = 'gefahren'"
	ausgefallen := "status IN ('ausgefallen', 'ausgelassen')"

	// je Gattung am Tag
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageZahlenGattungen, "SELECT toString("+gattung.Ausdruck+") AS g, toString(any("+bereich.Ausdruck+")), uniqExact(fahrt), count(), countIf(echtzeit = 1), "+p+", "+m+
		", countIf("+gefahren+" AND verspaetung_s > @toleranz), uniqExactIf(fahrt, "+ausgefallen+")"+
		" FROM ankunft_aktuell WHERE tag = @tag GROUP BY g", par...)
	if err != nil {
		return nil, uebersetze(err)
	}
	for rows.Next() {
		var x ZahlenGattung
		if err := rows.Scan(&x.Gattung, &x.Bereich, &x.Fahrten, &x.Halte, &x.MitEchtzeit, &x.Puenktlichkeit, &x.Mittel, &x.Verspaetet, &x.Ausgefallen); err != nil {
			rows.Close()
			return nil, uebersetze(err)
		}
		x.Puenktlichkeit, x.Mittel = endlich(x.Puenktlichkeit), endlich(x.Mittel)
		z.Gattungen = append(z.Gattungen, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, uebersetze(err)
	}
	rang := func(g string) int {
		if i := slices.Index(gattung.Stufen, g); i >= 0 {
			return i
		}
		return len(gattung.Stufen)
	}
	slices.SortFunc(z.Gattungen, func(x, y ZahlenGattung) int { return cmp.Compare(rang(x.Gattung), rang(y.Gattung)) })

	// Stufen der Verspätung: pünktlich bis zur Toleranz, dann editor.zahlen_klassen_min, darüber offen
	grenzen := []int{a.toleranz}
	for _, k := range d.e.ZahlenKlassenMin {
		if k > grenzen[len(grenzen)-1] {
			grenzen = append(grenzen, k)
		}
	}
	var stufe strings.Builder
	stufe.WriteString("multiIf(")
	for i, g := range grenzen {
		fmt.Fprintf(&stufe, "verspaetung_s <= %d, %d, ", g*60, i)
	}
	fmt.Fprintf(&stufe, "%d)", len(grenzen))
	rows, err = d.l.Zeilen(d.grenzen(ctx), abfrageZahlenStufen, "SELECT "+stufe.String()+" AS k, count() FROM ankunft_aktuell WHERE tag = @tag AND "+gefahren+" GROUP BY k ORDER BY k", par...)
	if err != nil {
		return nil, uebersetze(err)
	}
	je := map[int]uint64{}
	for rows.Next() {
		var k uint8
		var n uint64
		if err := rows.Scan(&k, &n); err != nil {
			rows.Close()
			return nil, uebersetze(err)
		}
		je[int(k)] = n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, uebersetze(err)
	}
	for i := 0; i <= len(grenzen); i++ {
		k := ZahlenKlasse{Bis: -1, Halte: je[i]}
		if i > 0 {
			k.Von = grenzen[i-1]
		}
		if i < len(grenzen) {
			k.Bis = grenzen[i]
		}
		z.Klassen = append(z.Klassen, k)
	}

	// Ausfälle, Umfang und größte Verspätung des Tages (bis editor.zahlen_spitze_max_min, darüber gelten Werte als Fehler)
	spitze := gefahren + " AND verspaetung_s <= @spitze_max"
	rows, err = d.l.Zeilen(d.grenzen(ctx), abfrageZahlenTag, "SELECT countIf(echtzeit = 1 AND "+ausgefallen+"), uniqExact(station_name), uniqExact(linie, betreiber),"+
		" toInt64(maxIf(verspaetung_s, "+spitze+")), argMaxIf(toString("+gattung.Ausdruck+"), verspaetung_s, "+spitze+"),"+
		" argMaxIf(station_name, verspaetung_s, "+spitze+"), argMaxIf(formatDateTime(soll_an, '%H:%i', @zone), verspaetung_s, "+spitze+")"+
		" FROM ankunft_aktuell WHERE tag = @tag", append(par, clickhouse.Named("zone", d.e.Zeitzone), clickhouse.Named("spitze_max", d.e.ZahlenSpitzeMaxMin*60))...)
	if err != nil {
		return nil, uebersetze(err)
	}
	if rows.Next() {
		var s int64
		var g, h, zeit string
		if err := rows.Scan(&z.Ausgelassen, &z.Bahnhoefe, &z.Linien, &s, &g, &h, &zeit); err != nil {
			rows.Close()
			return nil, uebersetze(err)
		}
		if s > 0 {
			z.Groesste = &ZahlenSpitze{Minuten: float64(s) / 60, Gattung: g, Halt: h, Zeit: zeit}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, uebersetze(err)
	}

	// Verlauf der letzten Tage
	rows, err = d.l.Zeilen(d.grenzen(ctx), abfrageZahlenVerlauf, d.verlaufSQL(p, m, a, mittel, ausgefallen), par...)
	if err != nil {
		return nil, uebersetze(err)
	}
	for rows.Next() {
		var x ZahlenTag
		if err := rows.Scan(&x.Tag, &x.Fahrten, &x.Halte, &x.MitEchtzeit, &x.Puenktlichkeit, &x.Mittel, &x.Ausgefallen); err != nil {
			rows.Close()
			return nil, uebersetze(err)
		}
		x.Puenktlichkeit, x.Mittel = endlich(x.Puenktlichkeit), endlich(x.Mittel)
		z.Tage = append(z.Tage, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, uebersetze(err)
	}

	if err := d.zahlenQuellen(ctx, z); err != nil {
		return nil, err
	}
	if z.Anlagen, err = d.zahlenAnlagen(ctx); err != nil {
		return nil, err
	}
	z.LaengenStufen = []ZahlenLaengenStufe{}
	vollstaendig, err := d.zahlenStrecken(ctx, z, gattung.Ausdruck, par)
	if err != nil {
		return nil, err
	}
	if vollstaendig { // ohne die Längen (Auskunft rechnet noch) nicht merken, sonst fehlten sie einen Tag lang
		d.inSpeicher(schluessel, z, tag)
	}
	return z, nil
}

// zahlenAnlagen bildet Ausfälle der Aufzüge und Rolltreppen aus den Statuswechseln (anlage_status): ein Ausfall
// beginnt mit dem Wechsel in einen Status aus editor.anlagen_ausfall und endet mit dem nächsten Wechsel heraus.
func (d *Dienst) zahlenAnlagen(ctx context.Context) (*ZahlenAnlagen, error) {
	basis, err := d.anlagenAusfaelle(ctx)
	if err != nil {
		return nil, err
	}
	return d.anlagenZahlen(basis), nil
}

// anlagenZahlen rechnet aus den Ausfällen die Zahlen der Sicht „Zahlen“ und der Seite „Aufzüge und Rolltreppen“.
func (d *Dienst) anlagenZahlen(b *anlagenBasis) *ZahlenAnlagen {
	alle, gesamt, aktuell := b.alle, b.gesamt, b.aktuell
	typen, name, mehrzahl := d.anlagenTypen()
	za := &ZahlenAnlagen{SeitStufen: []ZahlenStufe{}, DauerStufen: []ZahlenStufe{}, Bahnhoefe: []ZahlenOrt{}}
	jetzt := d.jetzt().Unix()
	stufen := d.e.ZahlenDauerStunden
	stufeVon := func(h float64) int {
		for i, g := range stufen {
			if h <= float64(g) {
				return i
			}
		}
		return len(stufen)
	}
	za.SeitStufen, za.DauerStufen = make([]ZahlenStufe, len(stufen)+1), make([]ZahlenStufe, len(stufen)+1)
	for i, g := range stufen {
		za.SeitStufen[i].Bis, za.DauerStufen[i].Bis = g, g
	}
	aus := map[string]int{}
	var seit, dauer []float64
	ort := map[string]*ZahlenOrt{}
	betroffen, jeOrt := map[string]bool{}, map[string]map[string]bool{}
	for _, x := range alle {
		betroffen[x.id] = true
		ende := jetzt
		if x.beendet {
			ende = x.ende
		}
		h := float64(ende-x.beginn) / 3600
		if x.bahnhof != "" {
			o := ort[x.bahnhof]
			if o == nil {
				o = &ZahlenOrt{Bahnhof: x.bahnhof}
				ort[x.bahnhof], jeOrt[x.bahnhof] = o, map[string]bool{}
			}
			o.Ausfaelle++
			o.Stunden += h
			jeOrt[x.bahnhof][x.id] = true
			if !x.beendet {
				o.Aus++
			}
		}
		switch {
		case !x.beendet:
			aus[x.typ]++
			if x.erste {
				za.SeitBeginn++ // Beginn vor der Aufzeichnung: Dauer unbekannt
				continue
			}
			seit = append(seit, h)
			za.SeitStufen[stufeVon(h)].Anzahl++
		case !x.erste:
			dauer = append(dauer, h)
			za.DauerStufen[stufeVon(h)].Anzahl++
		}
	}
	za.Ausfaelle, za.AnlagenMitAus, za.Beendet = len(alle), len(betroffen), len(dauer)
	za.SeitMitte = quantil(seit, .5)
	za.DauerMitte, za.DauerViertel = quantil(dauer, .5), quantil(dauer, .75)
	for _, t := range typen {
		za.Typen = append(za.Typen, struct {
			Typ      string `json:"typ"`
			Mehrzahl string `json:"mehrzahl"`
			Gesamt   int    `json:"gesamt"`
			Aus      int    `json:"aus"`
		}{name[t], mehrzahl[t], gesamt[t], aus[t]})
	}
	for b, o := range ort {
		o.Anlagen = len(jeOrt[b])
		za.Bahnhoefe = append(za.Bahnhoefe, *o)
	}
	sort.Slice(za.Bahnhoefe, func(i, j int) bool {
		x, y := za.Bahnhoefe[i], za.Bahnhoefe[j]
		return cmp.Or(cmp.Compare(y.Ausfaelle, x.Ausfaelle), cmp.Compare(y.Stunden, x.Stunden), strings.Compare(x.Bahnhof, y.Bahnhof)) < 0
	})
	za.Bahnhoefe = za.Bahnhoefe[:min(len(za.Bahnhoefe), d.e.ZahlenBahnhoefe)]
	za.AnlagenKennzahlen = d.anlagenKennzahlen(alle, aktuell, typen)
	za.BahnhofListen = d.bahnhofListen(b, typen, name)
	for _, t := range typen {
		je := ZahlenTypAusfaelle{Typ: name[t]}
		var h []float64
		for _, x := range alle {
			if x.typ != t {
				continue
			}
			je.Ausfaelle++
			if x.beendet && !x.erste {
				h = append(h, float64(x.ende-x.beginn)/3600)
			}
		}
		je.Beendet, je.DauerMitte = len(h), quantil(h, .5)
		za.AusfaelleJeTyp = append(za.AusfaelleJeTyp, je)
	}
	return za
}

// quantil liefert den Wert, unter dem der Anteil q der Werte liegt; ohne Werte nil.
func quantil(w []float64, q float64) *float64 {
	if len(w) == 0 {
		return nil
	}
	s := slices.Clone(w)
	slices.Sort(s)
	v := s[min(len(s)-1, int(q*float64(len(s))))]
	return &v
}
