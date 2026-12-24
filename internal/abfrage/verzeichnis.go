// Package abfrage beantwortet Fragen des Abfrage-Editors aus der Faktentabelle ankunft.
package abfrage

import (
	_ "embed"
	"fmt"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/gattung"
)

//go:embed verzeichnis.toml
var verzeichnisTOML string

// Kennzahl ist eine Größe, die der Editor je Zelle berechnet.
type Kennzahl struct {
	Schluessel   string `toml:"schluessel" json:"schluessel"`
	Name         string `toml:"name" json:"name"`
	Einheit      string `toml:"einheit" json:"einheit"`
	HoeherBesser bool   `toml:"hoeher_besser" json:"hoeher_besser"`
	Erklaerung   string `toml:"erklaerung" json:"erklaerung"`
	Ausdruck     string `toml:"ausdruck" json:"-"`
	Satz         string `toml:"satz" json:"satz"`
	// AusdruckVerdichtet berechnet die Kennzahl über die verdichteten Tabellen (leer: nur ankunft)
	AusdruckVerdichtet string `toml:"ausdruck_verdichtet" json:"-"`
}

// Dimension zerlegt die Halte in Stufen.
type Dimension struct {
	Schluessel string   `toml:"schluessel" json:"schluessel"`
	Name       string   `toml:"name" json:"name"`
	Werte      string   `toml:"werte" json:"werte"` // liste: Werte aus der Tabelle; stufen: feste Stufen
	Ausdruck   string   `toml:"ausdruck" json:"-"`
	Spalten    []string `toml:"spalten" json:"-"` // gelesene Spalten von ankunft (leer: nur ankunft)
	Stufen     []string `toml:"stufen" json:"stufen,omitempty"`
	Zusatz     string   `toml:"zusatz" json:"-"` // Ausdruck mit Hinweisen zu einem Wert in der Auswahl, etwa Bundesland und Richtungen
	// ZusatzSpalten nennt die Spalten, die zusatz liest; mit ihnen darf der Zusatz aus einer verdichteten Tabelle kommen
	ZusatzSpalten []string `toml:"zusatz_spalten" json:"-"`
	// Suche über Halte: Ein Wort findet den Wert auch, wenn es in einer dieser Spalten eines Halts steht, an dem
	// der Wert vorkommt (Linie über Halt oder Gemeinde). suche_zeigen nennt den gezeigten Halt, suche_orte wie viele.
	SucheAuch   []string `toml:"suche_auch" json:"-"`
	SucheZeigen string   `toml:"suche_zeigen" json:"-"`
	SucheOrte   int      `toml:"suche_orte" json:"-"`
	// NameEnde trennt im Wert den Namen vom Zusatz (Linie: „RE5 · National Express“); die Suche wertet einen Treffer
	// auf den ganzen Namen davor am höchsten. Leer: der ganze Wert ist der Name.
	NameEnde string `toml:"name_ende" json:"-"`
	// LinieVor trennt im Wert den Namen der Linie vom Rest („ICE 42 618“: Leerzeichen, „RE4 · DB Regio NRW“: „ · “).
	// Bedingungen grenzen damit zusätzlich die Spalte linie ein, nach der ankunft sortiert ist (vorfilter)
	LinieVor string `toml:"linie_vor" json:"-"`
	// SucheImNamen: Mindestens ein Wort der Suche muss im Wert selbst stehen. „ICE Fulda“ findet die ICE in Fulda, „Köln
	// Hbf“ keine Züge, nur weil sie dort halten
	SucheImNamen bool   `toml:"suche_im_namen" json:"-"`
	SucheHinweis string `toml:"suche_hinweis" json:"suche_hinweis,omitempty"` // Platzhalter im Suchfeld
	Sortierung   string `toml:"sortierung" json:"sortierung"`
	Erklaerung   string `toml:"erklaerung" json:"erklaerung"`
}

// Vorlage ist eine vorbereitete Frage mit Satz und Bausteinen.
type Vorlage struct {
	Schluessel string `toml:"schluessel" json:"schluessel"`
	Titel      string `toml:"titel" json:"titel"`
	Beispiel   string `toml:"beispiel" json:"beispiel"`
	Satz       string `toml:"satz" json:"satz"`
	Erklaerung string `toml:"erklaerung" json:"erklaerung"`
	Frage      Frage  `toml:"frage" json:"frage"`
}

// Verzeichnis hält Kennzahlen, Dimensionen und Vorlagen.
type Verzeichnis struct {
	stationen Stationen // MitStationen, nil: Namen gelten, wie sie sind

	Kennzahlen  []Kennzahl  `toml:"kennzahl" json:"kennzahlen"`
	Dimensionen []Dimension `toml:"dimension" json:"dimensionen"`
	Vorlagen    []Vorlage   `toml:"vorlage" json:"vorlagen"`
	// GattungBereich ordnet jeder Gattung ihren Bereich zu (auskunft.gattungen), für die Schnellwahl der Seite
	GattungBereich map[string]string `toml:"-" json:"gattung_bereich"`
	kennzahl       map[string]*Kennzahl
	dimension      map[string]*Dimension
	gattungen      gattung.Regeln
	kuerzel        map[string][]kuerzel // je Dimension die Kürzel aus editor.such_kuerzel
}

// zugAnzeige nennt den Wert der Dimension zugnummer („ICE 42 618“), wie der Zug auf der Anzeige steht („ICE 618“); leer,
// wenn der Wert schon so heißt.
func (v *Verzeichnis) zugAnzeige(wert string) string {
	i := strings.LastIndex(wert, " ")
	if i <= 0 {
		return ""
	}
	if z := v.gattungen.Zugname(wert[:i], 2, wert[i+1:]); z != wert[:i] && z != wert {
		return z
	}
	return ""
}

// kuerzel ist ein Kürzel aus editor.such_kuerzel und die Werte, die es meint („BVG“ → Berliner Verkehrsbetriebe).
type kuerzel struct {
	name  string
	werte []string
}

// kuerzelTreffer liefert die Werte der Dimension, deren Kürzel mit dem Suchtext beginnt (ohne Leerzeichen, ohne
// Groß- und Kleinschreibung), je Wert das Kürzel. „BV“ findet so schon beim Tippen die BVG.
func (v *Verzeichnis) kuerzelTreffer(dim, text string) map[string]string {
	t := strings.ToLower(strings.Join(strings.Fields(text), ""))
	if t == "" {
		return nil
	}
	var aus map[string]string
	for _, k := range v.kuerzel[dim] {
		if !strings.HasPrefix(strings.ToLower(strings.ReplaceAll(k.name, " ", "")), t) {
			continue
		}
		if aus == nil {
			aus = map[string]string{}
		}
		for _, w := range k.werte {
			if _, ok := aus[w]; !ok {
				aus[w] = k.name
			}
		}
	}
	return aus
}

// LadeVerzeichnis liest das eingebettete Verzeichnis; Tageszeiten, Klassen und Gattungen kommen aus den Einstellungen.
func LadeVerzeichnis(e einstellungen.Editor, g gattung.Regeln) (*Verzeichnis, error) {
	var v Verzeichnis
	if err := toml.Unmarshal([]byte(verzeichnisTOML), &v); err != nil {
		return nil, fmt.Errorf("Das Verzeichnis des Editors ist nicht lesbar: %w", err)
	}
	var faelle, stufen []string
	for _, s := range e.Tageszeiten {
		name, von, bis, err := einstellungen.TageszeitStufe(s)
		if err != nil {
			return nil, err
		}
		bedingung := fmt.Sprintf("stunde >= %d AND stunde < %d", von, bis)
		if bis < von {
			bedingung = fmt.Sprintf("(stunde >= %d OR stunde < %d)", von, bis)
		}
		name = strings.ReplaceAll(name, "'", "") // Namen stammen aus den Einstellungen; ohne Apostroph bleibt der Ausdruck gültig
		faelle = append(faelle, bedingung, "'"+name+"'")
		stufen = append(stufen, name)
	}
	tageszeit := "multiIf(" + strings.Join(append(faelle, "'ohne Zuordnung'"), ", ") + ")"
	verspaetung, verspaetungStufen := klassen(e.Verspaetungsklassen, "verspaetung_s",
		[][2]string{{"echtzeit = 0", "ohne Echtzeit"}, {"status IN ('ausgefallen', 'ausgelassen')", "Ausfall"}, {"verspaetung_s < 0", "zu früh"}},
		"bis %d min", "%d–%d min", "über %d min")
	vorlauf, vorlaufStufen := klassen(e.Vorlaufklassen, "vorlauf_s",
		[][2]string{{"echtzeit = 0", "ohne Echtzeit"}, {"vorlauf_s IS NULL", "keine Abweichung gemeldet"}, {"vorlauf_s < 0", "erst danach gemeldet"}},
		"bis %d min vorher", "%d–%d min vorher", "über %d min vorher")
	betreiber, verbund, verbuende, err := gebiete(e)
	if err != nil {
		return nil, err
	}
	v.kennzahl, v.dimension = map[string]*Kennzahl{}, map[string]*Dimension{}
	for i := range v.Kennzahlen {
		v.kennzahl[v.Kennzahlen[i].Schluessel] = &v.Kennzahlen[i]
	}
	for i := range v.Dimensionen {
		d := &v.Dimensionen[i]
		switch d.Ausdruck {
		case "{tageszeit}":
			d.Ausdruck, d.Stufen = tageszeit, stufen
		case "{gattung}":
			d.Ausdruck, d.Stufen = g.SQLGattung("linie", "route_type"), g.Gattungen()
			v.GattungBereich = g.BereichJe()
		case "{bereich}":
			d.Ausdruck, d.Stufen = g.SQLBereich("linie", "route_type"), g.Bereiche()
		case "{verspaetungsklasse}":
			d.Ausdruck, d.Stufen = verspaetung, verspaetungStufen
		case "{vorlaufklasse}":
			d.Ausdruck, d.Stufen = vorlauf, vorlaufStufen
		case "{betreiber}":
			d.Ausdruck = betreiber
		case "{verbund}":
			d.Ausdruck, d.Stufen = verbund, verbuende
		}
		v.dimension[d.Schluessel] = d
	}
	v.gattungen = g
	v.kuerzel = map[string][]kuerzel{}
	for _, s := range e.SuchKuerzel {
		dim, k, werte, err := einstellungen.KuerzelEintrag(s)
		if err != nil {
			return nil, fmt.Errorf("editor.such_kuerzel: %w", err)
		}
		if v.dimension[dim] == nil {
			return nil, fmt.Errorf("editor.such_kuerzel: Eintrag %q nennt die Dimension %q, die es im Verzeichnis nicht gibt. Eine Dimension wie betreiber oder linie eintragen.", s, dim)
		}
		v.kuerzel[dim] = append(v.kuerzel[dim], kuerzel{k, werte})
	}
	for _, d := range e.ListenDimensionen {
		if v.dimension[d] == nil {
			return nil, fmt.Errorf("editor.listen_dimensionen nennt %q, diese Dimension gibt es im Verzeichnis nicht. Eine Dimension wie linie oder betreiber eintragen.", d)
		}
	}
	for _, vl := range v.Vorlagen {
		if v.kennzahl[vl.Frage.Kennzahl] == nil {
			return nil, fmt.Errorf("Die Vorlage %s nutzt die unbekannte Kennzahl %s.", vl.Schluessel, vl.Frage.Kennzahl)
		}
		for _, d := range vl.Frage.Dimensionen {
			if v.dimension[d] == nil {
				return nil, fmt.Errorf("Die Vorlage %s nutzt die unbekannte Dimension %s.", vl.Schluessel, d)
			}
		}
	}
	return &v, nil
}

// klassen baut einen multiIf-Ausdruck aus Obergrenzen in Minuten über die Sekunden-Spalte spalte.
// vorweg sind Sonderfälle (Bedingung, Name), die zuerst greifen; erste, mitte und letzte formen die Namen.
// Die Stufen stehen in Reihenfolge der Klassen, Sonderfälle am Ende (der dritte als erste Stufe).
func klassen(grenzen []int, spalte string, vorweg [][2]string, erste, mitte, letzte string) (string, []string) {
	var faelle, stufen []string
	for _, v := range vorweg {
		faelle = append(faelle, v[0], "'"+v[1]+"'")
	}
	for i, g := range grenzen {
		name := fmt.Sprintf(erste, g)
		if i > 0 {
			name = fmt.Sprintf(mitte, grenzen[i-1], g)
		}
		faelle = append(faelle, fmt.Sprintf("%s <= %d", spalte, g*60), "'"+name+"'")
		stufen = append(stufen, name)
	}
	rest := fmt.Sprintf(letzte, 0)
	if len(grenzen) > 0 {
		rest = fmt.Sprintf(letzte, grenzen[len(grenzen)-1])
	}
	stufen = append(stufen, rest)
	if len(vorweg) > 2 {
		stufen = append([]string{vorweg[2][1]}, stufen...)
	}
	for i := min(len(vorweg), 2) - 1; i >= 0; i-- { // Ausfall vor ohne Echtzeit
		stufen = append(stufen, vorweg[i][1])
	}
	return "multiIf(" + strings.Join(append(faelle, "'"+rest+"'"), ", ") + ")", stufen
}

// Kennzahl findet eine Kennzahl über ihren Schlüssel.
func (v *Verzeichnis) Kennzahl(s string) (*Kennzahl, bool) {
	k, ok := v.kennzahl[s]
	return k, ok
}

// Dimension findet eine Dimension über ihren Schlüssel.
func (v *Verzeichnis) Dimension(s string) (*Dimension, bool) {
	d, ok := v.dimension[s]
	return d, ok
}

// gebiete baut die Ausdrücke für Betreiber mit Anzeigenamen (editor.betreiber_namen) und Verkehrsverbund
// (editor.verbuende): ein Kreis gehört zum ersten Verbund, der ihn nennt. Die Namen stammen aus den Einstellungen;
// dort sind Apostrophe ausgeschlossen, damit bleiben die Ausdrücke gültig.
func gebiete(e einstellungen.Editor) (betreiber, verbund string, verbuende []string, err error) {
	betreiber = "betreiber"
	if len(e.BetreiberNamen) > 0 {
		var von, zu []string
		for _, s := range e.BetreiberNamen {
			f, a, err := einstellungen.BetreiberName(s)
			if err != nil {
				return "", "", nil, err
			}
			von, zu = append(von, "'"+f+"'"), append(zu, "'"+a+"'")
		}
		betreiber = "transform(toString(betreiber), [" + strings.Join(von, ", ") + "], [" + strings.Join(zu, ", ") + "], toString(betreiber))"
	}
	// Linien ohne genanntes Unternehmen tragen die Kennung aus dem Fahrplan („unbekannt (Bus8)“): hier ein Wert für alle
	betreiber = "if(startsWith(toString(betreiber), '" + einstellungen.BetreiberUnbekanntVorsatz + "'), 'unbekannt', " + betreiber + ")"
	gesehen := map[string]bool{}
	var faelle []string
	for _, s := range e.Verbuende {
		k, name, kreise, err := einstellungen.VerbundEintrag(s)
		if err != nil {
			return "", "", nil, err
		}
		var frei []string
		for _, kr := range kreise {
			if !gesehen[kr] {
				gesehen[kr] = true
				frei = append(frei, "'"+kr+"'")
			}
		}
		if len(frei) == 0 {
			continue
		}
		wert := name + " (" + k + ")"
		faelle = append(faelle, "landkreis IN ("+strings.Join(frei, ", ")+")", "'"+wert+"'")
		verbuende = append(verbuende, wert)
	}
	verbund = "multiIf(" + strings.Join(append(faelle, "''"), ", ") + ")"
	if len(faelle) == 0 {
		verbund = "''"
	}
	return betreiber, verbund, verbuende, nil
}
