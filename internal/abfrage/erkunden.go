package abfrage

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/zwischenspeicher"
)

// Erkundung ist eine Anfrage der Seite /erkunden: ein Ausschnitt (Zeitraum, Filter) und welche Teile
// gebraucht werden.
type Erkundung struct {
	Kennzahl    string   `json:"kennzahl"`
	ToleranzMin int      `json:"toleranz_min"`
	Von         string   `json:"von"`
	Bis         string   `json:"bis"`
	Filter      []Filter `json:"filter"`
	Kacheln     []string `json:"kacheln"`
	Verlauf     bool     `json:"verlauf"`
	Listen      []Liste  `json:"listen"`
	Stunden     int      `json:"stunden"` // die letzten Stunden statt von/bis (Frage.Stunden)
}

// Liste fragt die Werte einer Dimension mit ihrer Kennzahl.
type Liste struct {
	Dimension   string `json:"dimension"`
	Suche       string `json:"suche"`
	Anzahl      int    `json:"anzahl"`
	Reihenfolge string `json:"reihenfolge"` // schlechteste, beste, meiste
}

// Eintrag ist ein Wert einer Bestenliste oder ein Punkt des Verlaufs.
type Eintrag struct {
	Wert        string   `json:"wert"`
	Zusatz      string   `json:"zusatz,omitempty"`
	Treffer     string   `json:"treffer,omitempty"` // passende Halte, wenn der Wert über einen Halt gefunden wurde
	Anzeige     string   `json:"anzeige,omitempty"` // Züge: wie auf der Anzeige („ICE 618“ für „ICE 42 618“), wenn es abweicht
	Kennzahl    *float64 `json:"kennzahl"`
	Halte       uint64   `json:"halte"`
	MitEchtzeit uint64   `json:"mit_echtzeit"`
	WenigDaten  bool     `json:"wenig_daten"`
}

// ListeErgebnis sind die Einträge einer Bestenliste und die Zahl aller Werte im Ausschnitt.
type ListeErgebnis struct {
	Dimension string    `json:"dimension"`
	Eintraege []Eintrag `json:"eintraege"`
	Werte     uint64    `json:"werte"`
}

// Kachel ist der Wert einer Kennzahl für den ganzen Ausschnitt.
type Kachel struct {
	Kennzahl string   `json:"kennzahl"`
	Wert     *float64 `json:"wert"`
}

// Erkundet ist die Antwort auf eine Erkundung.
type Erkundet struct {
	Kacheln      []Kachel        `json:"kacheln"`
	Halte        uint64          `json:"halte"`
	MitEchtzeit  uint64          `json:"mit_echtzeit"`
	Verlauf      []Eintrag       `json:"verlauf"`
	VerlaufStufe string          `json:"verlauf_stufe"` // tag oder stunde
	Listen       []ListeErgebnis `json:"listen"`
	Kernsatz     string          `json:"kernsatz"`
	Hinweise     []string        `json:"hinweise"`
	Von          string          `json:"von"`
	Bis          string          `json:"bis"`
	ToleranzMin  int             `json:"toleranz_min"`
}

// ausschnitt prüft Kennzahl, Toleranz, Zeitraum und Filter und liefert die gemeinsamen Teile.
type ausschnitt struct {
	k        *Kennzahl
	toleranz int
	von, bis time.Time
	tolPar   []any
	frage    Frage
}

func (d *Dienst) ausschnitt(kennzahl string, toleranzMin int, von, bis string, filter []Filter, stunden ...int) (*ausschnitt, error) {
	k, ok := d.v.Kennzahl(kennzahl)
	if !ok {
		return nil, eingabe("Die Kennzahl %q gibt es nicht. Eine Kennzahl aus der Liste wählen.", kennzahl)
	}
	a := &ausschnitt{k: k, toleranz: toleranzMin, frage: Frage{Kennzahl: kennzahl, Von: von, Bis: bis, Filter: filter}}
	if len(stunden) > 0 {
		a.frage.Stunden = stunden[0]
	}
	if a.toleranz <= 0 {
		a.toleranz = int(d.e.ToleranzVorgabe.D().Minutes())
	}
	if a.toleranz > 60 {
		return nil, eingabe("Die Toleranz von %d Minuten ist zu groß. Höchstens 60 Minuten wählen.", a.toleranz)
	}
	_, _, v, b, err := d.v.bedingungen(a.frage, d.e, d.jetzt())
	if err != nil {
		return nil, err
	}
	a.von, a.bis = v, b
	a.tolPar = []any{clickhouse.Named("toleranz", a.toleranz*60), clickhouse.Named("toleranz_min", a.toleranz)}
	return a, nil
}

// tabelle ist die Quelle einer Teilabfrage: ankunft oder eine verdichtete Tabelle (datenbank.Verdichtungen), jeweils
// samt den vorläufigen Zeilen des laufenden Tages (datenbank.Aktuell). Von einer Fahrt, die noch unterwegs ist, stehen
// dort nur die Halte bis jetzt: Wer die ganze Fahrt braucht (Ziel, Lage des Halts in der Fahrt), liest ankunft.
type tabelle struct {
	name       string
	spalten    []string // nil: alle Spalten von ankunft
	halte, mit string   // Ausdrücke für Halte und Halte mit Echtzeit
}

var rohTabelle = tabelle{datenbank.Aktuell("ankunft"), nil, "count()", "countIf(echtzeit = 1)"}

// verdichteteTabellen in Reihenfolge der Größe, die kleinste zuerst.
var verdichteteTabellen = []tabelle{
	{datenbank.Aktuell("ankunft_linie"), []string{"tag", "stunde", "wochentag", "linie", "betreiber", "route_type", "verkehrsmittel", "bundesland", "landkreis", "tagesart", "feiertag", "ferien", "wetter", "wetter_ereignis", "echtzeit_quelle", "echtzeit"}, "sum(halte)", "sum(mit)"},
	{datenbank.Aktuell("ankunft_bahnhof"), []string{"tag", "wochentag", "station", "station_name", "bundesland", "landkreis", "gemeinde", "tagesart", "feiertag", "ferien", "wetter", "wetter_ereignis", "linie", "betreiber", "route_type", "verkehrsmittel", "echtzeit_quelle", "echtzeit", "lat", "lon"}, "sum(halte)", "sum(mit)"},
}

// tabelleFuer wählt die kleinste Tabelle, die alle Spalten der Filter, der Dimensionen und der übrigen Teile
// hat und alle Kennzahlen kennt; sonst ankunft.
func (d *Dienst) tabelleFuer(a *ausschnitt, kennzahlen []*Kennzahl, dims []*Dimension, weitere ...string) tabelle {
	if !d.e.Verdichten {
		return rohTabelle
	}
	for _, k := range kennzahlen {
		if k.AusdruckVerdichtet == "" {
			return rohTabelle
		}
	}
	noetig := append([]string{"tag"}, weitere...)
	if a.frage.Stunden > 0 { // die letzten Stunden brauchen die Spalte stunde
		noetig = append(noetig, "stunde")
	}
	for _, f := range a.frage.Filter {
		if dim, ok := d.v.Dimension(f.Dimension); ok {
			dims = append(dims, dim)
		}
	}
	for _, dim := range dims {
		if len(dim.Spalten) == 0 {
			return rohTabelle
		}
		noetig = append(noetig, dim.Spalten...)
	}
	for _, t := range verdichteteTabellen {
		if !slices.ContainsFunc(noetig, func(s string) bool { return !slices.Contains(t.spalten, s) }) {
			return t
		}
	}
	return rohTabelle
}

// spaltenDerFilter liefert die Spalten, die die Filter der Frage lesen; ok false, wenn ein Filter eine Dimension ohne
// Spaltenangabe nutzt (dann bleibt nur ankunft).
func (d *Dienst) spaltenDerFilter(filter []Filter) (spalten []string, ok bool) {
	for _, f := range filter {
		dim, gibt := d.v.Dimension(f.Dimension)
		if !gibt || len(dim.Spalten) == 0 {
			return nil, false
		}
		spalten = append(spalten, dim.Spalten...)
	}
	return spalten, true
}

// tabelleMitSpalten wählt die kleinste verdichtete Tabelle, die alle Spalten (und tag) hat; sonst ankunft.
func (d *Dienst) tabelleMitSpalten(noetig ...string) tabelle {
	if !d.e.Verdichten {
		return rohTabelle
	}
	noetig = append(noetig, "tag")
	for _, t := range verdichteteTabellen {
		if !slices.ContainsFunc(noetig, func(s string) bool { return !slices.Contains(t.spalten, s) }) {
			return t
		}
	}
	return rohTabelle
}

// ausdruck liefert die Kennzahl für die Tabelle.
func (t tabelle) ausdruck(k *Kennzahl) string {
	if t.spalten == nil {
		return k.Ausdruck
	}
	return k.AusdruckVerdichtet
}

// wo liefert die Bedingungen ohne die Filter auf eine Dimension (leer: alle Filter).
func (d *Dienst) wo(a *ausschnitt, ohne string) ([]string, []any, error) {
	f := a.frage
	if ohne != "" {
		f.Filter = slices.DeleteFunc(slices.Clone(f.Filter), func(x Filter) bool { return x.Dimension == ohne })
	}
	wo, par, _, _, err := d.v.bedingungen(f, d.e, d.jetzt())
	return wo, append(par, a.tolPar...), err
}

// belegeWartend wartet bis editor.warten auf einen freien Platz.
func (d *Dienst) belegeWartend(ctx context.Context) error {
	t := time.NewTimer(d.e.Warten.D())
	defer t.Stop()
	select {
	case d.platz <- struct{}{}:
		return nil
	case <-t.C:
		return ErrBelegt
	case <-ctx.Done():
		return ctx.Err()
	}
}

// alsZahl macht einen Kennzahl-Ausdruck einheitlich lesbar (Zählungen sind UInt64, Anteile Float64).
func alsZahl(ausdruck string) string { return "CAST((" + ausdruck + ") AS Nullable(Float64))" }

func endlich(x *float64) *float64 {
	if x != nil && (math.IsNaN(*x) || math.IsInf(*x, 0)) {
		return nil
	}
	return x
}

var (
	abfrageErkundenVerlauf   = datenbank.Benenne("erkunden_verlauf")
	abfrageErkundenRangliste = datenbank.Benenne("erkunden_rangliste")
)

// Erkunde beantwortet eine Erkundung; die Teile laufen nebeneinander.
func (d *Dienst) Erkunde(ctx context.Context, er Erkundung) (*Erkundet, error) {
	schluessel, _ := json.Marshal(er)
	if a := d.ausSpeicher("erkunden|" + string(schluessel)); a != nil {
		return a.(*Erkundet), nil
	}
	a, err := d.ausschnitt(er.Kennzahl, er.ToleranzMin, er.Von, er.Bis, er.Filter, er.Stunden)
	if err != nil {
		return nil, err
	}
	if len(er.Kacheln) > len(d.v.Kennzahlen) || len(er.Listen) > len(d.v.Dimensionen) {
		return nil, eingabe("Die Anfrage verlangt mehr Kacheln oder Listen, als es Kennzahlen und Dimensionen gibt.")
	}
	aus := &Erkundet{Von: a.von.Format("2006-01-02"), Bis: a.bis.Format("2006-01-02"), ToleranzMin: a.toleranz,
		Kacheln: []Kachel{}, Verlauf: []Eintrag{}, Listen: make([]ListeErgebnis, len(er.Listen)), Hinweise: []string{}}
	var aufgaben []func(context.Context) error

	// Kacheln: alle Kennzahlen in einer Abfrage, dazu Halte und Halte mit Echtzeit
	kacheln := []*Kennzahl{a.k}
	for _, s := range er.Kacheln {
		k, ok := d.v.Kennzahl(s)
		if !ok {
			return nil, eingabe("Die Kennzahl %q gibt es nicht.", s)
		}
		if !slices.Contains(kacheln, k) {
			kacheln = append(kacheln, k)
		}
	}
	aufgaben = append(aufgaben, func(ctx context.Context) error {
		wo, par, err := d.wo(a, "")
		if err != nil {
			return err
		}
		t := d.tabelleFuer(a, kacheln, nil)
		var spalten []string
		for _, k := range kacheln {
			spalten = append(spalten, alsZahl(t.ausdruck(k)))
		}
		werte := make([]*float64, len(kacheln))
		ziel := make([]any, 0, len(werte)+2)
		for i := range werte {
			ziel = append(ziel, &werte[i])
		}
		ziel = append(ziel, &aus.Halte, &aus.MitEchtzeit)
		if err := d.eineZeile(ctx, "SELECT "+strings.Join(spalten, ", ")+", "+t.halte+", "+t.mit+" FROM "+t.name+" WHERE "+strings.Join(wo, " AND "), par, ziel); err != nil {
			return err
		}
		for i, k := range kacheln {
			aus.Kacheln = append(aus.Kacheln, Kachel{Kennzahl: k.Schluessel, Wert: endlich(werte[i])})
		}
		return nil
	})

	// Verlauf je Tag, bei kurzen Zeiträumen je Stunde
	if er.Verlauf {
		stufe, ausdruck, spalte := "tag", "toString(tag)", "tag"
		if tage := int(a.bis.Sub(a.von).Hours()/24) + 1; tage <= d.e.VerlaufStundenTage || a.frage.Stunden > 0 {
			stufe, ausdruck, spalte = "stunde", "concat(toString(tag), ' ', leftPad(toString(stunde), 2, '0'))", "stunde"
		}
		aus.VerlaufStufe = stufe
		aufgaben = append(aufgaben, func(ctx context.Context) error {
			wo, par, err := d.wo(a, "")
			if err != nil {
				return err
			}
			t := d.tabelleFuer(a, []*Kennzahl{a.k}, nil, spalte)
			e, _, err := d.eintraege(ctx, abfrageErkundenVerlauf, "SELECT "+ausdruck+" AS w, '' AS z, "+alsZahl(t.ausdruck(a.k))+" AS wert, "+t.halte+" AS anz_halte, "+t.mit+" AS anz_mit, toUInt64(0) FROM "+t.name+" WHERE "+
				strings.Join(wo, " AND ")+" GROUP BY w ORDER BY w", par)
			aus.Verlauf = e
			return err
		})
	}

	// Bestenlisten; jede ohne die Filter auf ihre eigene Dimension, damit Alternativen sichtbar bleiben
	for i, l := range er.Listen {
		dim, ok := d.v.Dimension(l.Dimension)
		if !ok {
			return nil, eingabe("Die Dimension %q gibt es nicht. Eine Dimension aus der Liste wählen.", l.Dimension)
		}
		n := l.Anzahl
		if n <= 0 {
			n = d.e.ListeAnzahl
		}
		n = min(n, d.e.ListeMax)
		ordnung := "anz_halte DESC"
		schlecht := "wert ASC"
		if !a.k.HoeherBesser {
			schlecht = "wert DESC"
		}
		switch l.Reihenfolge {
		case "", "schlechteste":
			ordnung = "(anz_mit >= @mindest) DESC, " + schlecht + " NULLS LAST, anz_halte DESC"
		case "beste":
			ordnung = "(anz_mit >= @mindest) DESC, " + strings.NewReplacer("ASC", "DESC", "DESC", "ASC").Replace(schlecht) + " NULLS LAST, anz_halte DESC"
		case "meiste":
		default:
			return nil, eingabe("Die Reihenfolge %q ist unbekannt. „schlechteste“, „beste“ oder „meiste“ wählen.", l.Reihenfolge)
		}
		aufgaben = append(aufgaben, func(ctx context.Context) error {
			wo, par, err := d.wo(a, dim.Schluessel)
			if err != nil {
				return err
			}
			s, err := d.neueSuche(dim, l.Suche)
			if err != nil {
				return err
			}
			// Bedingungen der Frage für die Suche über Halte und die Treffer (beide lesen ankunft)
			woRoh, parRoh, err := d.wo(a, dim.Schluessel)
			if err != nil {
				return err
			}
			suche, reihe := "", ordnung
			if !s.leer() {
				bed, spar := s.bedingung(woRoh, rohTabelle.name)
				suche = " HAVING " + bed
				par = append(par, spar...)
				reihe = s.reihenfolge(ordnung) // Treffer im Namen zuerst („RE Kassel“: RE-Linien)
			}
			par = append(par, clickhouse.Named("anzahl", n), clickhouse.Named("mindest", d.e.Mindestfahrten))
			t := d.tabelleFuer(a, []*Kennzahl{a.k}, []*Dimension{dim})
			e, gesamt, err := d.eintraege(ctx, abfrageErkundenRangliste, "SELECT toString("+dim.Ausdruck+") AS w, '' AS z, "+alsZahl(t.ausdruck(a.k))+" AS wert, "+t.halte+" AS anz_halte, "+t.mit+" AS anz_mit, count() OVER () AS werte FROM "+t.name+" WHERE "+
				strings.Join(wo, " AND ")+" GROUP BY w"+suche+" ORDER BY "+reihe+" LIMIT @anzahl", par)
			if err == nil && dim.Zusatz != "" && len(e) > 0 {
				// Zusatz (etwa topK der Bundesländer) nur für die gezeigten Werte: über alle Werte kostet er Gigabytes
				err = d.zusaetze(ctx, dim, wo, par, e)
			}
			if err == nil && len(e) > 0 {
				werte := make([]string, len(e))
				for k, x := range e {
					werte[k] = x.Wert
				}
				var orte map[string]string
				if orte, err = d.orte(ctx, s, woRoh, parRoh, werte, rohTabelle); err == nil {
					for k := range e {
						e[k].Treffer = orte[e[k].Wert]
					}
				}
			}
			if dim.Schluessel == "zugnummer" {
				for k := range e {
					e[k].Anzeige = d.v.zugAnzeige(e[k].Wert)
				}
			}
			aus.Listen[i] = ListeErgebnis{Dimension: dim.Schluessel, Eintraege: e, Werte: gesamt}
			return err
		})
	}

	if err := d.nebeneinander(ctx, aufgaben); err != nil {
		return nil, err
	}
	aus.Kernsatz, aus.Hinweise = d.erkundungsSatz(a, aus)
	d.inSpeicher("erkunden|"+string(schluessel), aus, aus.Von, aus.Bis)
	return aus, nil
}

// nebeneinander führt Aufgaben mit höchstens editor.parallel_je_anfrage zugleich aus; der erste Fehler gilt.
func (d *Dienst) nebeneinander(ctx context.Context, aufgaben []func(context.Context) error) error {
	ctx, abbruch := context.WithCancel(ctx)
	defer abbruch()
	sem := make(chan struct{}, max(1, min(d.e.ParallelJeAnfrage, d.e.Gleichzeitig)))
	var wg sync.WaitGroup
	var mu sync.Mutex
	var erster error
	for _, f := range aufgaben {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			if err := d.belegeWartend(ctx); err != nil {
				mu.Lock()
				erster = cmpFehler(erster, err)
				mu.Unlock()
				abbruch()
				return
			}
			defer d.frei()
			if err := sicher(func() error { return f(d.grenzen(ctx)) }); err != nil {
				mu.Lock()
				erster = cmpFehler(erster, err)
				mu.Unlock()
				abbruch()
			}
		}()
	}
	wg.Wait()
	if erster != nil {
		var fe *Fehler
		if !errors.As(erster, &fe) && !errors.Is(erster, context.Canceled) {
			slog.Warn("Abfrage für /erkunden fehlgeschlagen", "fehler", erster) // Grund für Betreiber, die Seite bekommt eine verständliche Meldung
		}
		return uebersetze(erster)
	}
	return nil
}

// sicher ruft f in einer eigenen Goroutine auf: Ein Absturz dort wird ein Fehler dieser Frage, statt den Dienst zu beenden.
func sicher(f func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("Abfrage abgestürzt", "fehler", r, "stapel", string(debug.Stack()))
			err = fmt.Errorf("Absturz: %v", r)
		}
	}()
	return f()
}

func cmpFehler(alt, neu error) error {
	if alt != nil {
		return alt
	}
	return neu
}

var abfrageZusaetze = datenbank.Benenne("zusaetze")

// zusaetze ergänzt den Zusatz der Dimension für die Einträge.
func (d *Dienst) zusaetze(ctx context.Context, dim *Dimension, wo []string, par []any, e []Eintrag) error {
	werte := make([]string, len(e))
	for i, x := range e {
		werte[i] = x.Wert
	}
	rows, err := d.l.Zeilen(ctx, abfrageZusaetze, "SELECT toString("+dim.Ausdruck+") AS w, "+dim.Zusatz+" FROM ankunft_aktuell WHERE "+strings.Join(wo, " AND ")+
		" AND toString("+dim.Ausdruck+") IN (@gezeigt) GROUP BY w", append(slices.Clone(par), clickhouse.Named("gezeigt", werte))...)
	if err != nil {
		return err
	}
	defer rows.Close()
	zusatz := map[string]string{}
	for rows.Next() {
		var w, z string
		if err := rows.Scan(&w, &z); err != nil {
			return err
		}
		zusatz[w] = z
	}
	for i := range e {
		e[i].Zusatz = zusatz[e[i].Wert]
	}
	return rows.Err()
}

var abfrageErkundenKennzahlen = datenbank.Benenne("erkunden_kennzahlen")

// eineZeile liest eine Zeile in ziel.
func (d *Dienst) eineZeile(ctx context.Context, sql string, par []any, ziel []any) error {
	rows, err := d.l.Zeilen(ctx, abfrageErkundenKennzahlen, sql, par...)
	if err != nil {
		return err
	}
	defer rows.Close()
	if rows.Next() {
		if err := rows.Scan(ziel...); err != nil {
			return err
		}
	}
	return rows.Err()
}

// eintraege liest Zeilen (w, z, wert, halte, mit, werte) und liefert die Einträge und die Zahl aller Werte.
func (d *Dienst) eintraege(ctx context.Context, name *datenbank.Abfrage, sql string, par []any) ([]Eintrag, uint64, error) {
	rows, err := d.l.Zeilen(ctx, name, sql, par...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	e := []Eintrag{}
	var gesamt uint64
	for rows.Next() {
		var x Eintrag
		var werte uint64
		if err := rows.Scan(&x.Wert, &x.Zusatz, &x.Kennzahl, &x.Halte, &x.MitEchtzeit, &werte); err != nil {
			return nil, 0, err
		}
		x.Kennzahl = endlich(x.Kennzahl)
		x.WenigDaten = x.MitEchtzeit < uint64(d.e.Mindestfahrten)
		gesamt = max(gesamt, werte)
		e = append(e, x)
	}
	return e, gesamt, rows.Err()
}

// erkundungsSatz fasst den Ausschnitt zusammen und nennt je Liste den schlechtesten Wert mit genug Daten.
func (d *Dienst) erkundungsSatz(a *ausschnitt, aus *Erkundet) (string, []string) {
	zeitraum := fmt.Sprintf("vom %s bis %s", a.von.Format("02.01.2006"), a.bis.Format("02.01.2006"))
	if a.von.Equal(a.bis) {
		zeitraum = "am " + a.von.Format("02.01.2006")
	}
	if aus.Halte == 0 {
		return "Im Ausschnitt gibt es keine Halte.", []string{"Filter lockern oder den Zeitraum ändern; der Datenstand steht oben auf der Seite."}
	}
	var wert *float64
	for _, k := range aus.Kacheln {
		if k.Kennzahl == a.k.Schluessel {
			wert = k.Wert
		}
	}
	if wert == nil {
		return fmt.Sprintf("Im Ausschnitt gibt es %s Halte %s, aber keine davon mit Echtzeit.", tausender(aus.Halte), zeitraum),
			[]string{"Die Kennzahl braucht Echtzeit. Den Anteil zeigt die Kachel „Anteil mit Echtzeit“."}
	}
	satz := strings.NewReplacer("{wert}", zahl(*wert), "{toleranz}", strconv.Itoa(a.toleranz)).Replace(a.k.Satz)
	satz = strings.ToUpper(satz[:1]) + satz[1:] + fmt.Sprintf(" (%s Halte %s).", tausender(aus.Halte), zeitraum)
	var schlecht []string
	for _, l := range aus.Listen {
		if len(schlecht) == 2 {
			break
		}
		var s *Eintrag
		for i := range l.Eintraege {
			x := &l.Eintraege[i]
			if x.WenigDaten || x.Kennzahl == nil {
				continue
			}
			if s == nil || (*x.Kennzahl < *s.Kennzahl) == a.k.HoeherBesser && *x.Kennzahl != *s.Kennzahl {
				s = x
			}
		}
		if s != nil && len(l.Eintraege) > 1 {
			schlecht = append(schlecht, fmt.Sprintf("%s (%s %s)", s.Wert, zahl(*s.Kennzahl), a.k.Einheit))
		}
	}
	if len(schlecht) > 0 {
		satz += " Am schlechtesten: " + strings.Join(schlecht, ", ") + "."
	}
	var hinweise []string
	if aus.MitEchtzeit*10 < aus.Halte*8 {
		hinweise = append(hinweise, fmt.Sprintf("Nur %d %% der Halte hatten Echtzeit; die Zahlen beschreiben diesen Teil.", aus.MitEchtzeit*100/aus.Halte))
	}
	return satz, hinweise
}

// Bahnhof ist ein Punkt der Karte.
type Bahnhof struct {
	Name        string   `json:"name"`
	Lat         float32  `json:"lat"`
	Lon         float32  `json:"lon"`
	Kennzahl    *float64 `json:"kennzahl"`
	Halte       uint64   `json:"halte"`
	MitEchtzeit uint64   `json:"mit_echtzeit"`
}

// Kartenfrage ist ein Ausschnitt für die Karte oder den Pivot.
type Kartenfrage struct {
	Kennzahl    string   `json:"kennzahl"`
	ToleranzMin int      `json:"toleranz_min"`
	Von         string   `json:"von"`
	Bis         string   `json:"bis"`
	Filter      []Filter `json:"filter"`
	Dimensionen []string `json:"dimensionen"` // nur Pivot
	Stunden     int      `json:"stunden"`     // die letzten Stunden statt von/bis (Frage.Stunden)
	NurLinien   bool     `json:"nur_linien"`  // nur /erkunden/verbindungen: ohne Laufwege
}

var abfrageErkundenKarte = datenbank.Benenne("erkunden_karte")

// Karte liefert die Bahnhöfe des Ausschnitts mit der Kennzahl, die mit den meisten Halten zuerst.
func (d *Dienst) Karte(ctx context.Context, kf Kartenfrage) ([]Bahnhof, error) {
	schluessel, _ := json.Marshal(kf)
	if b := d.ausSpeicher("karte|" + string(schluessel)); b != nil {
		return b.([]Bahnhof), nil
	}
	a, err := d.ausschnitt(kf.Kennzahl, kf.ToleranzMin, kf.Von, kf.Bis, kf.Filter, kf.Stunden)
	if err != nil {
		return nil, err
	}
	b := []Bahnhof{}
	err = d.nebeneinander(ctx, []func(context.Context) error{func(ctx context.Context) error {
		wo, par, err := d.wo(a, "")
		if err != nil {
			return err
		}
		par = append(par, clickhouse.Named("grenze", d.e.KarteMaxBahnhoefe))
		t := d.tabelleFuer(a, []*Kennzahl{a.k}, nil, "station", "station_name", "lat", "lon")
		rows, err := d.l.Zeilen(ctx, abfrageErkundenKarte, "SELECT any(station_name), any(lat), any(lon), "+alsZahl(t.ausdruck(a.k))+" AS wert, "+t.halte+" AS anz_halte, "+t.mit+" "+
			"FROM "+t.name+" WHERE "+strings.Join(wo, " AND ")+" GROUP BY station ORDER BY anz_halte DESC LIMIT @grenze", par...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var x Bahnhof
			if err := rows.Scan(&x.Name, &x.Lat, &x.Lon, &x.Kennzahl, &x.Halte, &x.MitEchtzeit); err != nil {
				return err
			}
			x.Kennzahl = endlich(x.Kennzahl)
			b = append(b, x)
		}
		return rows.Err()
	}})
	if err != nil {
		return nil, err
	}
	d.inSpeicher("karte|"+string(schluessel), b, a.von.Format(time.DateOnly), a.bis.Format(time.DateOnly))
	return b, nil
}

var abfrageErkundenPivot = datenbank.Benenne("erkunden_pivot")

// Pivot schreibt die vorsummierten Zeilen des Ausschnitts als CSV: Dimensionen, Zählwerte und je Zeile
// abgeleitete Kennzahlen, die der Pivot gewichtet zusammenfasst.
func (d *Dienst) Pivot(ctx context.Context, kf Kartenfrage, w io.Writer) error {
	a, err := d.ausschnitt("puenktlichkeit", kf.ToleranzMin, kf.Von, kf.Bis, kf.Filter, kf.Stunden)
	if err != nil {
		return err
	}
	if len(kf.Dimensionen) == 0 {
		return eingabe("Für den Pivot mindestens eine Dimension wählen.")
	}
	var spalten, gruppen, kopf []string
	var dims []*Dimension
	for i, s := range kf.Dimensionen {
		if !slices.Contains(d.e.PivotDimensionen, s) {
			return eingabe("Die Dimension %q ist im Pivot nicht vorgesehen. Erlaubt: %s.", s, strings.Join(d.e.PivotDimensionen, ", "))
		}
		dim, ok := d.v.Dimension(s)
		if !ok {
			return eingabe("Die Dimension %q gibt es nicht.", s)
		}
		spalten = append(spalten, fmt.Sprintf("toString(%s) AS d%d", dim.Ausdruck, i))
		gruppen = append(gruppen, fmt.Sprintf("d%d", i))
		kopf = append(kopf, dim.Name)
		dims = append(dims, dim)
	}
	k, _ := d.v.Kennzahl("puenktlichkeit")
	t := d.tabelleFuer(a, []*Kennzahl{k}, dims)
	zaehl := "count(), countIf(echtzeit = 1), countIf(echtzeit = 1 AND status = 'gefahren' AND verspaetung_s <= @toleranz), countIf(echtzeit = 1 AND status = 'gefahren'), " +
		"sumIf(toInt64(verspaetung_s), echtzeit = 1 AND status = 'gefahren'), countIf(echtzeit = 1 AND status IN ('ausgefallen', 'ausgelassen'))"
	if t.spalten != nil {
		zaehl = "sum(halte), sum(mit), arraySum(arraySlice(sumForEach(verteilung), 1, @toleranz_min + 1)), sum(gefahren), sum(verspaetung_summe), sum(ausfaelle)"
	}
	var zeilen [][]string
	err = d.nebeneinander(ctx, []func(context.Context) error{func(ctx context.Context) error {
		wo, par, err := d.wo(a, "")
		if err != nil {
			return err
		}
		par = append(par, clickhouse.Named("grenze", d.e.PivotMaxZeilen+1))
		rows, err := d.l.Zeilen(ctx, abfrageErkundenPivot, "SELECT "+strings.Join(spalten, ", ")+", "+zaehl+
			" FROM "+t.name+" WHERE "+strings.Join(wo, " AND ")+" GROUP BY "+strings.Join(gruppen, ", ")+" LIMIT @grenze", par...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			stufen := make([]string, len(gruppen))
			var halte, mit, puenktlich, gefahren, ausfaelle uint64
			var summe int64
			ziel := make([]any, 0, len(stufen)+6)
			for i := range stufen {
				ziel = append(ziel, &stufen[i])
			}
			if err := rows.Scan(append(ziel, &halte, &mit, &puenktlich, &gefahren, &summe, &ausfaelle)...); err != nil {
				return err
			}
			anteil := func(z, n uint64, faktor float64) string {
				if n == 0 {
					return ""
				}
				return strconv.FormatFloat(faktor*float64(z)/float64(n), 'f', 2, 64)
			}
			mittel := ""
			if gefahren > 0 {
				mittel = strconv.FormatFloat(float64(summe)/float64(gefahren)/60, 'f', 2, 64)
			}
			zeilen = append(zeilen, append(stufen, strconv.FormatUint(halte, 10), strconv.FormatUint(mit, 10), strconv.FormatUint(puenktlich, 10),
				strconv.FormatUint(gefahren, 10), strconv.FormatUint(ausfaelle, 10), anteil(puenktlich, mit, 100), mittel, anteil(ausfaelle, mit, 100)))
		}
		return rows.Err()
	}})
	if err != nil {
		return err
	}
	if len(zeilen) > d.e.PivotMaxZeilen {
		return eingabe("Der Ausschnitt ergibt mehr als %s Zeilen für den Pivot. Weniger Dimensionen wählen, den Zeitraum verkürzen oder Filter setzen.", tausender(uint64(d.e.PivotMaxZeilen)))
	}
	c := csv.NewWriter(w)
	c.Write(append(kopf, PivotSpalten...))
	c.WriteAll(zeilen)
	return c.Error()
}

// PivotSpalten heißen die Zählwerte und Kennzahlen im Pivot (Reihenfolge wie in Pivot).
var PivotSpalten = []string{"Halte", "Halte mit Echtzeit", "pünktlich", "gefahren", "ausgefallen", "Pünktlichkeit %", "Verspätung min", "Ausfallquote %"}

// ausSpeicher liefert eine noch gültige Antwort aus dem Zwischenspeicher des Editors oder nil.
func (d *Dienst) ausSpeicher(schluessel string) any {
	d.pruefeBeiwerk()
	d.mu.Lock()
	defer d.mu.Unlock()
	if s, ok := d.allgemein[schluessel]; ok && d.jetzt().Before(s.bis) {
		speicherAbfrage.Zugriff(true)
		return s.wert
	}
	speicherAbfrage.Zugriff(false)
	return nil
}

// pruefeBeiwerk verwirft alles, wenn sich Namen, Fahrplan oder Längen der Fahrten geändert haben, und meldet, ob eine Antwort lange
// gelten darf: nicht, solange die Namen fehlen, und nicht in den ersten Minuten danach, denn bis dahin endet vielleicht noch eine
// Rechnung von davor.
func (d *Dienst) pruefeBeiwerk() bool {
	s := d.v.stationen
	if s == nil {
		return true
	}
	stand, stehen := s.Beiwerk(), s.NamenStehen()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.beiwerk == nil || *d.beiwerk != stand {
		if d.beiwerk != nil {
			clear(d.allgemein)
			d.belegt, d.beiwerkSeit = 0, d.jetzt()
			d.teilBilder.leere()
		}
		d.beiwerk = &stand
	}
	return stehen && (d.beiwerkSeit.IsZero() || d.jetzt().Sub(d.beiwerkSeit) >= festNach)
}

var speicherAbfrage = zwischenspeicher.Neu("abfrage")

// inSpeicher legt eine Antwort über die Tage von bis bis (JJJJ-MM-TT in Ortszeit) ab, je nachdem, wie weit sie sind (reifeVon):
// editor.zwischenspeicher, naheLang oder editor.zwischenspeicher_fest lang. Übersteigen alle Antworten
// editor.zwischenspeicher_max_mb, fallen die ältesten heraus.
func (d *Dienst) inSpeicher(schluessel string, wert any, von, bis string) {
	if d.e.Zwischenspeicher <= 0 {
		return
	}
	r := d.reifeVon(von, bis)
	roh, _ := json.Marshal(wert)
	d.mu.Lock()
	defer d.mu.Unlock()
	jetzt, dauer := d.jetzt(), d.e.Zwischenspeicher.D()
	switch r {
	case fest:
		dauer = d.e.ZwischenspeicherFest.D()
	case nahe:
		dauer = d.naheLang()
	}
	if alt, ok := d.allgemein[schluessel]; ok {
		d.belegt -= alt.groesse
	}
	groesse := len(roh) + len(schluessel) // im Arbeitsspeicher 0,7- bis 1,6-mal so viel (gemessen 09.10.2026)
	d.allgemein[schluessel] = gemerkt{wert: wert, bis: jetzt.Add(dauer), seit: jetzt, groesse: groesse, reife: r}
	d.belegt += groesse
	d.raeumeAuf(jetzt)
}

// raeumeAuf entfernt abgelaufene Antworten und danach die ältesten, solange alle zusammen
// editor.zwischenspeicher_max_mb übersteigen. Aufruf mit gehaltenem d.mu.
func (d *Dienst) raeumeAuf(jetzt time.Time) {
	for k, s := range d.allgemein {
		if jetzt.After(s.bis) {
			d.belegt -= s.groesse
			delete(d.allgemein, k)
		}
	}
	grenze := d.e.ZwischenspeicherMaxMB << 20
	if d.belegt <= grenze {
		return
	}
	alle := make([]string, 0, len(d.allgemein))
	for k := range d.allgemein {
		alle = append(alle, k)
	}
	slices.SortFunc(alle, func(x, y string) int { return d.allgemein[x].seit.Compare(d.allgemein[y].seit) })
	for _, k := range alle {
		if d.belegt <= grenze {
			break
		}
		d.belegt -= d.allgemein[k].groesse
		delete(d.allgemein, k)
	}
}

// reife sagt, wie weit die Tage einer Antwort sind.
type reife int

const (
	offen reife = iota // mindestens ein Tag bekommt noch Zeilen
	nahe               // alle Tage sind abgeschlossen oder editor.zwischenspeicher_nachlauf vorbei; Nachzügler sind noch möglich
	fest               // der Faktenschreiber hat jeden Tag abgeschlossen
)

// tagStand ist der Stand eines Tages in ankunft_lauf.
type tagStand struct {
	seit time.Time // zuletzt geschrieben
	zu   bool      // abgeschlossen
	nahe bool      // editor.zwischenspeicher_nachlauf über sein Ende hinaus geschrieben
}

// istFest meldet, ob sich an den Tagen von bis bis (JJJJ-MM-TT) nichts mehr ändert. Nur dann bekommt eine Antwort eine lange
// Lebensdauer.
func (d *Dienst) istFest(von, bis string) bool { return d.reifeVon(von, bis) == fest }

// reifeVon prüft jeden Tag des Zeitraums, denn ein Tag in der Mitte kann länger offen sein als der letzte. Tage vor editor.ab_tag zählen
// nicht: Aus ihnen gibt es keine Fakten. Ein Tag danach, der in ankunft_lauf noch fehlt, ist offen. Der Stand gilt
// editor.zwischenspeicher lang.
func (d *Dienst) reifeVon(von, bis string) reife {
	if !d.pruefeBeiwerk() {
		return offen
	}
	if von == "" || d.e.ZwischenspeicherFest.D() <= d.e.Zwischenspeicher.D() || bis >= d.ortsTag(d.jetzt()) {
		return offen
	}
	d.mu.Lock()
	veraltet := !d.jetzt().Before(d.tageBis)
	d.mu.Unlock()
	if veraltet {
		d.ladeTage()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	t, err := time.Parse(time.DateOnly, max(von, d.e.AbTag))
	if err != nil {
		return offen
	}
	r, tag := fest, t.Format(time.DateOnly)
	if tag > bis {
		return offen
	}
	for ; tag <= bis; tag = t.Format(time.DateOnly) {
		switch x := d.tage[tag]; {
		case x.zu && d.jetzt().Sub(x.seit) >= festNach+d.naheLang():
		case x.zu || x.nahe:
			r = nahe
		default:
			return offen
		}
		t = t.AddDate(0, 0, 1)
	}
	return r
}

// festNach: Was vor dem Abschluss eines Tages zu lesen begann, ist so lange danach beantwortet und bleibt noch höchstens naheLang im
// Speicher. Erst dann gilt der Tag als fest. Sonst bekäme eine Antwort mit dem Stand von vorher die lange Lebensdauer.
const festNach = 5 * time.Minute

// naheLang ist die Lebensdauer im Speicher für Zeiträume, die nahe sind. Der Faktenschreiber schließt gestern erst um Mitternacht ab;
// ohne diese Stufe rechnete der Dienst jede Frage nach gestern den ganzen Tag nach jeder Runde neu.
func (d *Dienst) naheLang() time.Duration {
	return min(max(d.e.Zwischenspeicher.D(), time.Hour), d.e.ZwischenspeicherFest.D())
}

var abfrageLadeFertig = datenbank.Benenne("lade_fertig")

func (d *Dienst) ladeTage() {
	// ohne eigene Frist: grenzen setzt max_execution_time, eine Frist im Kontext erhöhte sie über die Grenze des Nutzers
	ctx := context.Background()
	neu := map[string]tagStand{}
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageLadeFertig, "SELECT toString(tag), max(geschrieben), toUInt8(argMax(abgeschlossen, geschrieben) = 1),"+
		" toUInt8(argMax(bis, geschrieben) >= addSeconds(toDateTime(addDays(tag, 1), @zone), @nachlauf)) FROM ankunft_lauf GROUP BY tag",
		clickhouse.Named("zone", d.e.Zeitzone), clickhouse.Named("nachlauf", int64(d.e.ZwischenspeicherNachlauf.D().Seconds())))
	if err == nil {
		for rows.Next() {
			var t string
			var x tagStand
			var zu, nahe uint8
			if err = rows.Scan(&t, &x.seit, &zu, &nahe); err != nil {
				break
			}
			x.zu, x.nahe = zu == 1, nahe == 1
			neu[t] = x
		}
		if err == nil {
			err = rows.Err()
		}
		rows.Close()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.tageBis = d.jetzt().Add(d.e.Zwischenspeicher.D())
	if err != nil { // ohne neuen Stand bleibt der alte
		slog.Warn("Zwischenspeicher: Stand der Tage (ankunft_lauf) nicht lesbar; er gilt bis zum nächsten Versuch weiter wie zuletzt gelesen", "fehler", err)
		return
	}
	for t, alt := range d.tage {
		// zum Neuschreiben zurückgesetzt, vielleicht schon neu geschrieben, etwa von einer anderen Auskunft
		if x := neu[t]; alt.zu && (!x.zu || x.seit.After(alt.seit)) || alt.nahe && !alt.zu && !x.nahe && !x.zu {
			d.vergissFeste()
			break
		}
	}
	d.tage = neu
}

// VergissTag verwirft alle Antworten, die eine Runde überdauern, und liest den Stand beim nächsten Mal neu; der Faktenschreiber
// meldet so jeden Tag, den er für fakten-neu gelöscht hat.
func (d *Dienst) VergissTag(tag string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.vergissFeste()
	d.tage[tag] = tagStand{}
	d.tageBis = time.Time{}
}

// NeueFakten verwirft alle offenen Antworten; der Faktenschreiber meldet so jede Runde. Ohne das zeigte der laufende Tag
// bis zu editor.zwischenspeicher lang den Stand der Runde davor.
func (d *Dienst) NeueFakten() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for k, s := range d.allgemein {
		if s.reife == offen {
			d.belegt -= s.groesse
			delete(d.allgemein, k)
		}
	}
}

// vergissFeste entfernt alle Antworten, die eine Runde überdauern, und die Vorschaubilder. Aufruf mit gehaltenem d.mu.
func (d *Dienst) vergissFeste() {
	d.teilBilder.leere()
	for k, s := range d.allgemein {
		if s.reife != offen {
			d.belegt -= s.groesse
			delete(d.allgemein, k)
		}
	}
}

// ortsTag ist der Kalendertag von t in editor.zeitzone als JJJJ-MM-TT.
func (d *Dienst) ortsTag(t time.Time) string {
	return t.In(mustZone(d.e.Zeitzone)).Format(time.DateOnly)
}

type gemerkt struct {
	wert    any
	bis     time.Time // gültig bis
	seit    time.Time // abgelegt um, für die Reihenfolge beim Aufräumen
	groesse int       // Schlüssel und Antwort als JSON in Byte
	reife   reife     // so weit waren die Tage der Antwort
}
