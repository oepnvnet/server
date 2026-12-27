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
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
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
	abfrageZahlenSpitze    = datenbank.Benenne("zahlen_spitze")
	abfrageZahlenVerlauf   = datenbank.Benenne("zahlen_verlauf")
)

// zahlenVon ist der erste Tag im Verlauf der Sicht „Zahlen“ zu tag.
func (d *Dienst) zahlenVon(tag string) string {
	t, err := time.Parse(time.DateOnly, tag)
	if err != nil {
		return ""
	}
	return t.AddDate(0, 0, 1-d.e.ZahlenTage).Format(time.DateOnly)
}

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
		neu := *z // die Zahlen des Tages bleiben, die Anlagen sind von jetzt
		err := d.nebeneinander(ctx, []func(context.Context) error{func(ctx context.Context) (err error) { neu.Anlagen, err = d.anlagenJetzt(ctx); return }})
		return &neu, err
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
	z := &Zahlen{Tag: tag, ToleranzMin: a.toleranz, Gattungen: []ZahlenGattung{}, Klassen: []ZahlenKlasse{}, Tage: []ZahlenTag{},
		GattungOrdnung: gattung.Stufen, BereichOrdnung: bereich.Stufen, LaengenStufen: []ZahlenLaengenStufe{}}
	f := zahlenFrage{d: d, a: a, mittel: mittel, gattung: gattung, bereich: bereich,
		par: append([]any{clickhouse.Named("tag", tag), clickhouse.Named("zahlen_tage", d.e.ZahlenTage)}, a.tolPar...)}
	var fahrten *fahrtenDesTages
	err = d.nebeneinander(ctx, []func(context.Context) error{
		func(ctx context.Context) (err error) { z.Gattungen, err = f.gattungen(ctx); return },
		func(ctx context.Context) (err error) {
			fahrten, err = d.zahlenFahrten(ctx, gattung, f.par)
			return
		},
		func(ctx context.Context) (err error) { z.Klassen, err = f.klassen(ctx); return },
		func(ctx context.Context) (err error) { return f.umfang(ctx, z) },
		func(ctx context.Context) (err error) { z.Groesste, err = f.groesste(ctx); return },
		func(ctx context.Context) (err error) { z.Tage, err = f.verlauf(ctx); return },
		func(ctx context.Context) (err error) { return d.zahlenQuellen(ctx, z) },
		func(ctx context.Context) (err error) { z.Anlagen, err = d.anlagenJetzt(ctx); return },
		func(ctx context.Context) (err error) { z.Drittel, err = d.zahlenDrittel(ctx, f.par); return },
	})
	if err != nil {
		return nil, err
	}
	fahrten.ergaenze(z)
	if fahrten.vollstaendig { // sonst fehlten die Längen einen Tag lang
		d.inSpeicher(schluessel, z, d.zahlenVon(tag), tag)
	}
	return z, nil
}

// zahlenFrage sind die Abfragen zu einem Tag. Was die verdichteten Tabellen tragen, kommt von dort: Über ankunft kostet jede
// Abfrage einen Durchgang durch rund 16 Mio. Zeilen, zusammen waren das auf den zwei Kernen der Datenbank 4 bis 9 s.
type zahlenFrage struct {
	d                *Dienst
	a                *ausschnitt
	mittel           *Kennzahl
	gattung, bereich *Dimension
	par              []any
}

const (
	zahlenGefahren    = "echtzeit = 1 AND status = 'gefahren'"
	zahlenAusgefallen = "status IN ('ausgefallen', 'ausgelassen')"
)

// zeilen führt eine Abfrage aus und gibt je Zeile an lies weiter.
func (d *Dienst) zeilen(ctx context.Context, name *datenbank.Abfrage, sql string, par []any, lies func(driver.Rows) error) error {
	rows, err := d.l.Zeilen(d.grenzen(ctx), name, sql, par...)
	if err != nil {
		return uebersetze(err)
	}
	defer rows.Close()
	for rows.Next() {
		if err := lies(rows); err != nil {
			return uebersetze(err)
		}
	}
	if err := rows.Err(); err != nil {
		return uebersetze(err)
	}
	return nil
}

// gattungen liefert je Gattung Halte und Pünktlichkeit am Tag; die Fahrten ergänzt fahrtenDesTages.
func (f zahlenFrage) gattungen(ctx context.Context) ([]ZahlenGattung, error) {
	t, spaet := f.d.tabelleFuer(&ausschnitt{}, []*Kennzahl{f.a.k, f.mittel}, []*Dimension{f.gattung, f.bereich}), "countIf("+zahlenGefahren+" AND verspaetung_s > @toleranz)"
	if t.spalten != nil {
		spaet = "arraySum(arraySlice(sumForEach(verteilung), @toleranz_min + 2))"
	}
	aus := []ZahlenGattung{}
	err := f.d.zeilen(ctx, abfrageZahlenGattungen, "SELECT toString("+f.gattung.Ausdruck+") AS g, toString(any("+f.bereich.Ausdruck+")), "+t.halte+", "+t.mit+", "+alsZahl(t.ausdruck(f.a.k))+", "+alsZahl(t.ausdruck(f.mittel))+
		", "+spaet+" FROM "+t.name+" WHERE tag = @tag GROUP BY g", f.par, func(rows driver.Rows) error {
		var x ZahlenGattung
		if err := rows.Scan(&x.Gattung, &x.Bereich, &x.Halte, &x.MitEchtzeit, &x.Puenktlichkeit, &x.Mittel, &x.Verspaetet); err != nil {
			return err
		}
		x.Puenktlichkeit, x.Mittel = endlich(x.Puenktlichkeit), endlich(x.Mittel)
		aus = append(aus, x)
		return nil
	})
	rang := func(g string) int {
		if i := slices.Index(f.gattung.Stufen, g); i >= 0 {
			return i
		}
		return len(f.gattung.Stufen)
	}
	slices.SortFunc(aus, func(x, y ZahlenGattung) int {
		return cmp.Or(cmp.Compare(rang(x.Gattung), rang(y.Gattung)), cmp.Compare(x.Gattung, y.Gattung))
	})
	return aus, err
}

// klassen zählt die gefahrenen Halte je Stufe der Verspätung: pünktlich bis zur Toleranz, dann editor.zahlen_klassen_min,
// darüber offen.
func (f zahlenFrage) klassen(ctx context.Context) ([]ZahlenKlasse, error) {
	grenzen := []int{f.a.toleranz}
	for _, k := range f.d.e.ZahlenKlassenMin {
		if k > grenzen[len(grenzen)-1] {
			grenzen = append(grenzen, k)
		}
	}
	je := make([]uint64, len(grenzen)+1)
	// verteilung zählt einzelne Minuten bis datenbank.VerteilungBis; Grenzen darüber kennt nur ankunft
	if f.d.e.Verdichten && grenzen[len(grenzen)-1] <= datenbank.VerteilungBis {
		if err := f.d.zeilen(ctx, abfrageZahlenStufen, "SELECT sumForEach(verteilung) FROM ankunft_tag_aktuell WHERE tag = @tag", f.par, func(rows driver.Rows) error {
			var v []uint64
			if err := rows.Scan(&v); err != nil {
				return err
			}
			for minute, n := range v {
				stufe, _ := slices.BinarySearch(grenzen, minute)
				je[stufe] += n
			}
			return nil
		}); err != nil {
			return nil, err
		}
	} else {
		var stufe strings.Builder
		stufe.WriteString("multiIf(")
		for i, g := range grenzen {
			fmt.Fprintf(&stufe, "verspaetung_s <= %d, %d, ", g*60, i)
		}
		fmt.Fprintf(&stufe, "%d)", len(grenzen))
		if err := f.d.zeilen(ctx, abfrageZahlenStufen, "SELECT "+stufe.String()+" AS k, count() FROM ankunft_aktuell WHERE tag = @tag AND "+zahlenGefahren+" GROUP BY k ORDER BY k", f.par, func(rows driver.Rows) error {
			var k uint8
			var n uint64
			err := rows.Scan(&k, &n)
			if int(k) < len(je) {
				je[k] = n
			}
			return err
		}); err != nil {
			return nil, err
		}
	}
	var aus []ZahlenKlasse
	for i, n := range je {
		k := ZahlenKlasse{Bis: -1, Halte: n}
		if i > 0 {
			k.Von = grenzen[i-1]
		}
		if i < len(grenzen) {
			k.Bis = grenzen[i]
		}
		aus = append(aus, k)
	}
	return aus, nil
}

// umfang zählt ausgelassene Halte, Bahnhöfe und Linien des Tages.
func (f zahlenFrage) umfang(ctx context.Context, z *Zahlen) error {
	sql := "SELECT countIf(echtzeit = 1 AND " + zahlenAusgefallen + "), uniqExact(station_name), uniqExact(linie, betreiber) FROM ankunft_aktuell WHERE tag = @tag"
	if f.d.e.Verdichten {
		sql = "SELECT (SELECT sum(ausfaelle) FROM ankunft_tag_aktuell WHERE tag = @tag), (SELECT uniqExact(station_name) FROM ankunft_bahnhof_aktuell WHERE tag = @tag)," +
			" (SELECT uniqExact(linie, betreiber) FROM ankunft_linie_aktuell WHERE tag = @tag)"
	}
	return f.d.zeilen(ctx, abfrageZahlenTag, sql, f.par, func(rows driver.Rows) error { return rows.Scan(&z.Ausgelassen, &z.Bahnhoefe, &z.Linien) })
}

// zahlenOhneEnde: Größere Verspätungen speichert die Auskunft als diesen Wert (16 Bit), er ist keine Angabe.
const zahlenOhneEnde = 32767

// groesste sucht die größte Verspätung des Tages (bis editor.zahlen_spitze_max_min, darüber gelten Werte als Fehler). Erst
// der größte Wert, dann seine Zeile: So liest die Datenbank Halt und Linie nur für ihn.
func (f zahlenFrage) groesste(ctx context.Context) (g *ZahlenSpitze, err error) {
	wo := " FROM ankunft_aktuell WHERE tag = @tag AND " + zahlenGefahren + " AND verspaetung_s "
	par := append(slices.Clone(f.par), clickhouse.Named("zone", f.d.e.Zeitzone), clickhouse.Named("spitze_max", min(f.d.e.ZahlenSpitzeMaxMin*60, zahlenOhneEnde-1)))
	err = f.d.zeilen(ctx, abfrageZahlenSpitze, "SELECT toInt64(verspaetung_s), toString("+f.gattung.Ausdruck+"), toString(station_name), formatDateTime(soll_an, '%H:%i', @zone)"+
		wo+"= (SELECT max(verspaetung_s)"+wo+"<= @spitze_max) ORDER BY soll_an, station_name LIMIT 1", par, func(rows driver.Rows) error {
		var s int64
		var x ZahlenSpitze
		if err := rows.Scan(&s, &x.Gattung, &x.Halt, &x.Zeit); err != nil {
			return err
		}
		if s > 0 {
			x.Minuten = float64(s) / 60
			g = &x
		}
		return nil
	})
	return g, err
}

// verlauf liefert die letzten editor.zahlen_tage Tage.
func (f zahlenFrage) verlauf(ctx context.Context) ([]ZahlenTag, error) {
	aus := []ZahlenTag{}
	err := f.d.zeilen(ctx, abfrageZahlenVerlauf, f.d.verlaufSQL(alsZahl(rohTabelle.ausdruck(f.a.k)), alsZahl(rohTabelle.ausdruck(f.mittel)), f.a, f.mittel, zahlenAusgefallen), f.par, func(rows driver.Rows) error {
		var x ZahlenTag
		if err := rows.Scan(&x.Tag, &x.Fahrten, &x.Halte, &x.MitEchtzeit, &x.Puenktlichkeit, &x.Mittel, &x.Ausgefallen); err != nil {
			return err
		}
		x.Puenktlichkeit, x.Mittel = endlich(x.Puenktlichkeit), endlich(x.Mittel)
		aus = append(aus, x)
		return nil
	})
	return aus, err
}

// anlagenJetzt ist zahlenAnlagen aus dem Speicher: Die Ausfälle zählen bis jetzt, gleich nach welchem Tag jemand fragt.
func (d *Dienst) anlagenJetzt(ctx context.Context) (*ZahlenAnlagen, error) {
	if x, ok := d.ausSpeicher("zahlen-anlagen").(*ZahlenAnlagen); ok {
		return x, nil
	}
	x, err := d.zahlenAnlagen(ctx)
	if err == nil {
		heute := d.ortsTag(d.jetzt())
		d.inSpeicher("zahlen-anlagen", x, heute, heute)
	}
	return x, err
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
