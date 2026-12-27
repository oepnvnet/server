package abfrage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
)

// Leser führt Abfragen aus (nur lesender ClickHouse-Benutzer oder eine Fälschung in Tests).
type Leser interface {
	Zeilen(ctx context.Context, a *datenbank.Abfrage, sql string, werte ...any) (driver.Rows, error)
}

// Zelle ist eine Zeile der Antwort: Stufen der Dimensionen und Kennzahl.
type Zelle struct {
	Stufen      []string `json:"stufen"`
	Wert        *float64 `json:"wert"`
	Halte       uint64   `json:"halte"`
	MitEchtzeit uint64   `json:"mit_echtzeit"`
	WenigDaten  bool     `json:"wenig_daten"`
}

// Antwort ist das Ergebnis einer Frage.
type Antwort struct {
	Frage       Frage        `json:"frage"`
	Kennzahl    *Kennzahl    `json:"kennzahl"`
	Dimensionen []*Dimension `json:"dimensionen"`
	Zellen      []Zelle      `json:"zellen"`
	Gesamt      *Zelle       `json:"gesamt"`
	Kernsatz    string       `json:"kernsatz"`
	Hinweise    []string     `json:"hinweise"`
	SQL         string       `json:"sql"`
	Von         string       `json:"von"`
	Bis         string       `json:"bis"`
	ToleranzMin int          `json:"toleranz_min"`
	Gekappt     bool         `json:"gekappt"`
}

// Wert ist ein Vorschlag für eine Auswahl.
type Wert struct {
	Wert    string `json:"wert"`
	Halte   uint64 `json:"halte"`
	Zusatz  string `json:"zusatz,omitempty"`
	Treffer string `json:"treffer,omitempty"` // passende Halte, wenn der Wert über einen Halt gefunden wurde
	Anzeige string `json:"anzeige,omitempty"` // Züge: wie auf der Anzeige („ICE 618“ für „ICE 42 618“), wenn es abweicht
}

// WerteFrage fragt Vorschläge für eine Dimension; Zeitraum und Bedingungen der Frage schränken sie ein.
type WerteFrage struct {
	Dimension string `json:"dimension"`
	Suche     string `json:"suche"`
	Frage     Frage  `json:"frage"`
}

// ErrBelegt meldet, dass editor.warten lang alle editor.gleichzeitig Plätze belegt waren.
var ErrBelegt = &Fehler{Text: "Gerade fragen viele gleichzeitig. Versuch es gleich noch einmal.", Art: "belegt"}

// Dienst beantwortet Fragen mit Grenzen je Abfrage und einem Zwischenspeicher.
type Dienst struct {
	v         *Verzeichnis
	l         Leser
	e         einstellungen.Editor
	statistik einstellungen.Statistik // Auswertung der Nutzung (MitStatistik)
	// Längen der Fahrten aus der Auskunft für die Zahlen (MitStrecken); nil: ohne
	streckeBereit func() bool
	fahrtLaenge   FahrtLaenge
	jetzt         func() time.Time
	platz         chan struct{}
	teilBilder    teilSpeicher // Vorschaubilder der Teilen-Links
	mu            sync.Mutex
	allgemein     map[string]gemerkt  // Antworten von Frage, /erkunden und /muster
	belegt        int                 // Größe aller Antworten in allgemein als JSON
	tage          map[string]tagStand // Stand je Tag (ankunft_lauf), siehe reifeVon
	tageBis       time.Time           // bis dahin gilt er, danach neu lesen
	beiwerk       *uint64             // Stand des Beiwerks, zu dem alles im Speicher gehört (pruefeBeiwerk), nil: noch keiner
	beiwerkSeit   time.Time           // seit wann, Nullzeit: seit Beginn
	leih          leihStand           // Leihfahrzeuge der Karte (/karte/leihen)
	u             *Ursachen
	gleis         *gleisWege // Wege auf den Gleisen für die Karte (MitGleisen), nil: ohne Streckendatei
	strasse       *gleisWege // Wege der Busse auf Straßen (MitStrassen), nil: ohne Datei
}

func NeuerDienst(v *Verzeichnis, l Leser, e einstellungen.Editor) *Dienst {
	return &Dienst{v: v, l: l, e: e, statistik: einstellungen.Vorgaben().Statistik, jetzt: time.Now, platz: make(chan struct{}, e.Gleichzeitig), allgemein: map[string]gemerkt{}, tage: map[string]tagStand{}, u: ursachenKatalog}
}

// Stationen übersetzt zwischen den Namen der Halte in den Fakten und im Fahrplan (rekonstruktion.Auskunft): Gleichnamige
// Halte verschiedener Städte tragen in den Fakten ihre Stadt („Marienplatz (München)“), im Fahrplan nicht.
type Stationen interface {
	// NamenZu liefert die Namen in den Fakten; „Marienplatz“ meint alle Städte.
	NamenZu(name string) []string
	// StationenZu liefert die Namen im Fahrplan und die IDs der Stationen (leer: alle mit diesem Namen).
	StationenZu(name string) (namen, ids []string)
	// Beiwerk steigt, wenn sich Namen, Fahrplan oder Längen ändern; NamenStehen: Die Namen zum Fahrplan sind da.
	Beiwerk() uint64
	NamenStehen() bool
	// MitLuecken: Der Tag (JJJJ-MM-TT) ist vorbei, seine Echtzeit lud aber noch nicht vollständig.
	MitLuecken(tag string) bool
}

// MitStationen gibt dem Dienst die Namen der Halte. Aufruf vor der ersten Anfrage.
func (d *Dienst) MitStationen(s Stationen) { d.v.stationen = s }

// stationsnamen liefert zu Namen von Halten ihre Namen in den Fakten.
func (v *Verzeichnis) stationsnamen(namen ...string) []string {
	if v.stationen == nil {
		return namen
	}
	var aus []string
	for _, n := range namen {
		for _, x := range v.stationen.NamenZu(n) {
			if !slices.Contains(aus, x) {
				aus = append(aus, x)
			}
		}
	}
	return aus
}

func (d *Dienst) frei() { <-d.platz }

// grenzen setzt Zeit- und Speichergrenze je Abfrage (der Benutzer editor erlaubt höchstens diese Werte).
func (d *Dienst) grenzen(ctx context.Context) context.Context {
	s := clickhouse.Settings{
		"max_execution_time": int(d.e.MaxDauer.D().Seconds()),
		"max_memory_usage":   d.e.MaxSpeicher,
	}
	if n, ok := datenbank.KerneAus(ctx); ok { // Fragen der API
		s["max_threads"] = n
	}
	return clickhouse.Context(ctx, clickhouse.WithSettings(s))
}

// uebersetze macht aus Fehlern der Datenbank verständliche Meldungen.
func uebersetze(err error) error {
	var fe *Fehler
	if errors.As(err, &fe) {
		return err
	}
	var ex *clickhouse.Exception
	if errors.As(err, &ex) && (ex.Code == 159 || ex.Code == 241 || ex.Code == 396 || ex.Code == 158) {
		return &Fehler{Text: "Das sind zu viele Daten auf einmal. Wähl einen kürzeren Zeitraum oder grenze die Auswahl ein.", Art: "grenze"}
	}
	return &Fehler{Text: "Das hat gerade nicht geklappt. Versuch es in ein paar Minuten noch einmal.", Art: "datenbank"}
}

var abfrageEditorFrage = datenbank.Benenne("editor_frage")

// Frage beantwortet eine Frage; gleiche Fragen kommen aus dem Zwischenspeicher (siehe inSpeicher).
func (d *Dienst) Frage(ctx context.Context, f Frage) (*Antwort, error) {
	schluessel, _ := json.Marshal(f)
	if a, ok := d.ausSpeicher("frage|" + string(schluessel)).(*Antwort); ok {
		return a, nil
	}
	g, err := d.v.Baue(f, d.e, d.jetzt())
	if err != nil {
		return nil, err
	}
	// wartet wie jede andere Abfrage höchstens editor.warten auf einen Platz: ohne Warten scheiterte die Pünktlichkeit
	// eines Vorschaubilds, sobald die Orte daneben die übrigen Plätze belegten (#45)
	if err := d.belegeWartend(ctx); err != nil {
		return nil, err
	}
	defer d.frei()
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageEditorFrage, g.SQL, g.Parameter...)
	if err != nil {
		return nil, uebersetze(err)
	}
	defer rows.Close()
	a := &Antwort{Frage: f, Kennzahl: g.Kennzahl, Dimensionen: g.Dimensionen, SQL: g.SQL, Von: g.Von.Format("2006-01-02"),
		Bis: g.Bis.Format("2006-01-02"), ToleranzMin: g.ToleranzMin, Zellen: []Zelle{}}
	lies := func(scan func(...any) error) (Zelle, error) {
		stufen := make([]string, len(g.Dimensionen))
		ziel := make([]any, 0, len(stufen)+3)
		for i := range stufen {
			ziel = append(ziel, &stufen[i])
		}
		var z Zelle
		ziel = append(ziel, &z.Wert, &z.Halte, &z.MitEchtzeit)
		if err := scan(ziel...); err != nil {
			return z, err
		}
		z.Stufen = stufen
		if z.Wert != nil && (math.IsNaN(*z.Wert) || math.IsInf(*z.Wert, 0)) { // etwa Quantil ohne Werte
			z.Wert = nil
		}
		z.WenigDaten = z.MitEchtzeit < uint64(d.e.Mindestfahrten)
		return z, nil
	}
	for rows.Next() {
		z, err := lies(rows.Scan)
		if err != nil {
			return nil, uebersetze(err)
		}
		a.Zellen = append(a.Zellen, z)
	}
	if err := rows.Err(); err != nil {
		return nil, uebersetze(err)
	}
	switch {
	case len(g.Dimensionen) == 0 && len(a.Zellen) == 1:
		a.Gesamt, a.Zellen = &a.Zellen[0], []Zelle{}
	case len(g.Dimensionen) > 0:
		if z, err := lies(rows.Totals); err == nil {
			a.Gesamt = &z
		}
	}
	a.Gekappt = len(a.Zellen) >= d.e.MaxZeilen
	a.Kernsatz, a.Hinweise = kernsatz(a, g, d.e)
	d.inSpeicher("frage|"+string(schluessel), a, a.Von, a.Bis)
	return a, nil
}

func zahl(x float64) string { return strings.ReplaceAll(strconv.FormatFloat(x, 'f', -1, 64), ".", ",") }

func tausender(n uint64) string {
	s := strconv.FormatUint(n, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "." + s[i:]
	}
	return s
}

// kernsatz fasst die Antwort in einem Satz zusammen; Zellen mit wenig Daten zählen nicht.
func kernsatz(a *Antwort, g *Gebaut, e einstellungen.Editor) (string, []string) {
	var hinweise []string
	if a.Gesamt == nil || a.Gesamt.Halte == 0 {
		return "Für diese Frage gibt es im Zeitraum keine Halte.", []string{"Bedingungen prüfen, etwa die Schreibweise von Bahnhof oder Linie (Vorschläge erscheinen beim Tippen), oder den Zeitraum ändern; der Datenstand steht oben auf der Seite."}
	}
	if a.Gesamt.Wert == nil {
		return fmt.Sprintf("Für diese Frage gibt es %s Halte, aber keine davon mit Echtzeit.", tausender(a.Gesamt.Halte)), []string{"Die Kennzahl braucht Echtzeit. Den Anteil zeigt die Kennzahl „Anteil mit Echtzeit“."}
	}
	satz := strings.NewReplacer("{wert}", zahl(*a.Gesamt.Wert), "{toleranz}", strconv.Itoa(g.ToleranzMin)).Replace(g.Kennzahl.Satz)
	zeitraum := fmt.Sprintf("vom %s bis %s", g.Von.Format("02.01.2006"), g.Bis.Format("02.01.2006"))
	if g.Von.Equal(g.Bis) {
		zeitraum = "am " + g.Von.Format("02.01.2006")
	}
	satz = strings.ToUpper(satz[:1]) + satz[1:] + fmt.Sprintf(" (%s Halte %s).", tausender(a.Gesamt.Halte), zeitraum)
	if len(a.Zellen) > 1 {
		var best, schlecht *Zelle
		wenig := 0
		for i := range a.Zellen {
			z := &a.Zellen[i]
			if z.WenigDaten || z.Wert == nil {
				wenig++
				continue
			}
			if best == nil || (*z.Wert > *best.Wert) == g.Kennzahl.HoeherBesser && *z.Wert != *best.Wert {
				best = z
			}
			if schlecht == nil || (*z.Wert < *schlecht.Wert) == g.Kennzahl.HoeherBesser && *z.Wert != *schlecht.Wert {
				schlecht = z
			}
		}
		if best != nil && schlecht != nil && best != schlecht {
			satz += fmt.Sprintf(" Am besten: %s (%s %s), am schlechtesten: %s (%s %s).",
				strings.Join(best.Stufen, " · "), zahl(*best.Wert), g.Kennzahl.Einheit, strings.Join(schlecht.Stufen, " · "), zahl(*schlecht.Wert), g.Kennzahl.Einheit)
		}
		if wenig > 0 {
			if wenig == 1 {
				hinweise = append(hinweise, fmt.Sprintf("1 Zelle hat weniger als %d Halte mit Echtzeit; sie ist schraffiert und fließt nicht in den Satz ein.", e.Mindestfahrten))
			} else {
				hinweise = append(hinweise, fmt.Sprintf("%d Zellen haben weniger als %d Halte mit Echtzeit; sie sind schraffiert und fließen nicht in den Satz ein.", wenig, e.Mindestfahrten))
			}
		}
	}
	if a.Gesamt.MitEchtzeit*10 < a.Gesamt.Halte*8 {
		hinweise = append(hinweise, fmt.Sprintf("Nur %d %% der Halte hatten Echtzeit; die Zahlen beschreiben diesen Teil.", a.Gesamt.MitEchtzeit*100/a.Gesamt.Halte))
	}
	if a.Gekappt {
		hinweise = append(hinweise, fmt.Sprintf("Die Antwort zeigt die ersten %d Zeilen. Eine Bedingung setzen, um den Rest zu sehen.", e.MaxZeilen))
	}
	return satz, hinweise
}

var abfrageEditorWerte = datenbank.Benenne("editor_werte")

// Werte liefert Vorschläge für eine Dimension, die meistbefahrenen zuerst. Zeitraum und Bedingungen der Frage
// gelten mit: Ist eine Linie gewählt, erscheinen nur ihre Bahnhöfe.
func (d *Dienst) Werte(ctx context.Context, wf WerteFrage) ([]Wert, error) {
	dim, ok := d.v.Dimension(wf.Dimension)
	if !ok {
		return nil, eingabe("Die Dimension %q gibt es nicht.", wf.Dimension)
	}
	s, err := d.neueSuche(dim, wf.Suche)
	if err != nil {
		return nil, err
	}
	kz := d.v.kuerzelTreffer(dim.Schluessel, wf.Suche) // Wert → Kürzel, das ihn meint (editor.such_kuerzel)
	if dim.Werte == "stufen" {
		w := []Wert{}
		for _, st := range dim.Stufen {
			if k, ok := kz[st]; ok {
				w = append(w, Wert{Wert: st, Zusatz: k})
			} else if s.imNamen(st) {
				w = append(w, Wert{Wert: st})
			}
		}
		return w, nil
	}
	wo, par, _, _, err := d.v.bedingungen(wf.Frage, d.e, d.jetzt())
	if err != nil {
		return nil, err
	}
	if err := d.belegeWartend(ctx); err != nil {
		return nil, err
	}
	defer d.frei()
	// erst die Werte, dann der Zusatz nur für die gezeigten: über alle Werte (Bahnhöfe: rund 500.000) sprengt er die Grenzen.
	// Gelesen wird die kleinste Tabelle mit allen nötigen Spalten: ankunft_bahnhof hat je Tag rund 12-mal weniger Zeilen
	// als ankunft und liefert dieselbe Zahl der Halte (11.10.2026: Suche beim Tippen 0,2 s, über 30 Tage bis 3,3 s).
	filterSpalten, mitFiltern := d.spaltenDerFilter(wf.Frage.Filter)
	tab, ortTab, zusatzTab := rohTabelle, rohTabelle, rohTabelle
	if mitFiltern && len(dim.Spalten) > 0 {
		basis := append(slices.Clone(filterSpalten), dim.Spalten...)
		tab = d.tabelleMitSpalten(append(slices.Clone(basis), s.dim.SucheAuch...)...)
		if s.dim.SucheZeigen != "" {
			ortTab = d.tabelleMitSpalten(append(append(slices.Clone(basis), s.dim.SucheAuch...), s.dim.SucheZeigen)...)
		}
		if len(dim.ZusatzSpalten) > 0 {
			zusatzTab = d.tabelleMitSpalten(append(slices.Clone(basis), dim.ZusatzSpalten...)...)
		}
	}
	bed, spar := s.bedingung(wo, tab.name)
	reihe := s.reihenfolge("n DESC", "w") // bei Gleichstand nach Namen: jede Abfrage gleich
	if len(kz) > 0 {                      // die Werte eines Kürzels gelten als Treffer und stehen vorn
		bed, reihe = "("+bed+") OR w IN (@kuerzel_werte)", "w IN (@kuerzel_werte) DESC, "+reihe
		spar = append(spar, clickhouse.Named("kuerzel_werte", slices.Sorted(maps.Keys(kz))))
	}
	nur := slices.Clone(wo)
	if v := s.vorab(); v != "" && len(kz) == 0 {
		nur = append(nur, v)
	}
	sql := "SELECT toString(" + dim.Ausdruck + ") AS w, " + tab.halte + " AS n FROM " + tab.name + " WHERE " + strings.Join(nur, " AND ") +
		" GROUP BY w HAVING " + bed + " ORDER BY " + reihe + " LIMIT @grenze"
	frage := par
	par = append(append(slices.Clone(par), spar...), clickhouse.Named("grenze", d.e.MaxVorschlaege))
	ctx = d.grenzen(ctx)
	rows, err := d.l.Zeilen(ctx, abfrageEditorWerte, sql, par...)
	if err != nil {
		return nil, uebersetze(err)
	}
	defer rows.Close()
	w := []Wert{}
	for rows.Next() {
		var x Wert
		if err := rows.Scan(&x.Wert, &x.Halte); err != nil {
			return nil, uebersetze(err)
		}
		w = append(w, x)
	}
	if err := rows.Err(); err != nil {
		return nil, uebersetze(err)
	}
	werte := make([]string, len(w))
	for i, x := range w {
		werte[i] = x.Wert
	}
	if linien := dim.linienAus(werte); linien != nil { // Halte und Zusatz nur aus den Zeilen dieser Linien
		wo, frage = append(slices.Clone(wo), "linie IN (@linien_gezeigt)"), append(slices.Clone(frage), clickhouse.Named("linien_gezeigt", linien))
	}
	orte, err := d.orte(ctx, s, wo, frage, werte, ortTab)
	if err != nil {
		return nil, err
	}
	zusatz, err := d.zusatzFuer(ctx, dim, wo, frage, werte, zusatzTab)
	if err != nil {
		return nil, err
	}
	for i := range w {
		w[i].Treffer, w[i].Zusatz = orte[w[i].Wert], zusatz[w[i].Wert]
		if dim.Schluessel == "zugnummer" {
			w[i].Anzeige = d.v.zugAnzeige(w[i].Wert)
		}
		if k, ok := kz[w[i].Wert]; ok && w[i].Zusatz == "" {
			w[i].Zusatz = k
		}
	}
	return w, nil
}

var abfrageEditorZusatz = datenbank.Benenne("editor_zusatz")

// zusatzFuer berechnet den Zusatz der Dimension (etwa Bundesland und Richtungen) für die gezeigten Werte.
func (d *Dienst) zusatzFuer(ctx context.Context, dim *Dimension, wo []string, par []any, werte []string, tab tabelle) (map[string]string, error) {
	if dim.Zusatz == "" || len(werte) == 0 {
		return nil, nil
	}
	rows, err := d.l.Zeilen(ctx, abfrageEditorZusatz, "SELECT toString("+dim.Ausdruck+") AS w, "+dim.Zusatz+" AS z FROM "+tab.name+" WHERE "+strings.Join(wo, " AND ")+
		" AND toString("+dim.Ausdruck+") IN (@gezeigt) GROUP BY w", append(slices.Clone(par), clickhouse.Named("gezeigt", werte))...)
	if err != nil {
		return nil, uebersetze(err)
	}
	defer rows.Close()
	aus := map[string]string{}
	for rows.Next() {
		var w, z string
		if err := rows.Scan(&w, &z); err != nil {
			return nil, uebersetze(err)
		}
		aus[w] = z
	}
	return aus, rows.Err()
}

var abfrageEditorDatenstand = datenbank.Benenne("editor_datenstand")

// ersterTagProzent: Ab so vielen Prozent der Halte mit Echtzeit zählt ein Tag als aufgezeichnet. Die Tabelle beginnt mit dem
// Fahrplan: Am 24.12.2026 hatte sie die Tage ab dem 5.12., aufgezeichnet wurde seit dem 17.12. (davor 0 bis 1 %, danach
// 31 bis 82 %).
const ersterTagProzent = 5

var abfrageErsterTag = datenbank.Benenne("erster_tag")

// ersterTag liefert den ersten Betriebstag mit Echtzeit (JJJJ-MM-TT); leer, solange es keinen gibt oder ohne
// editor.verdichten.
func (d *Dienst) ersterTag(ctx context.Context) (string, error) {
	if !d.e.Verdichten {
		return "", nil
	}
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageErsterTag, "SELECT if(count() = 0, '', toString(min(tag))) FROM"+
		" (SELECT tag FROM ankunft_tag GROUP BY tag HAVING sum(mit) * 100 >= sum(halte) * @prozent AND sum(halte) > 0)", clickhouse.Named("prozent", ersterTagProzent))
	if err != nil {
		return "", uebersetze(err)
	}
	defer rows.Close()
	var tag string
	if rows.Next() {
		if err := rows.Scan(&tag); err != nil {
			return "", uebersetze(err)
		}
	}
	return tag, rows.Err()
}

// abErstemTag schiebt den Beginn eines Zeitraums auf den ersten Tag mit Echtzeit, wenn er davor liegt und der Zeitraum
// noch danach endet: So nennt eine Antwort die Tage, auf denen sie beruht.
func (d *Dienst) abErstemTag(ctx context.Context, von, bis string) (string, error) {
	erster, err := d.ersterTag(ctx)
	if err == nil && erster > von && erster <= bis {
		von = erster
	}
	return von, err
}

// Datenstand liefert den ersten Betriebstag mit Echtzeit und den letzten in der Faktentabelle.
func (d *Dienst) Datenstand(ctx context.Context) (string, string, error) {
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageEditorDatenstand, "SELECT if(count() = 0, '', toString(min(tag))), if(count() = 0, '', toString(max(tag))) FROM"+
		" (SELECT tag FROM ankunft_lauf WHERE zeilen > 0 UNION ALL SELECT max(tag) FROM "+datenbank.Aktuell("ankunft")+" HAVING count() > 0)")
	if err != nil {
		return "", "", uebersetze(err)
	}
	defer rows.Close()
	var von, bis string
	if rows.Next() {
		if err := rows.Scan(&von, &bis); err != nil {
			return "", "", uebersetze(err)
		}
	}
	if err := rows.Err(); err != nil {
		return von, bis, err
	}
	if von != "" {
		von, err = d.abErstemTag(ctx, von, bis)
	}
	return von, bis, err
}
