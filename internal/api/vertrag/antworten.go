// Package vertrag beschreibt die öffentliche API unter /api/v1: Fragen (Endpunkte), ihre Parameter und ihre Antworten.
// Aus dieser einen Beschreibung entstehen die Prüfung der Parameter im Server, die OpenAPI-Datei, die Befehle von oepnv
// und die Werkzeuge des MCP-Servers. Das Paket kennt weder Datenbank noch Fahrplan, damit oepnv klein bleibt.
//
// Die Namen sind deutsch wie die Adressen der Seite, ohne Umlaute, mit der Einheit am Ende (verspaetung_min,
// puenktlich_prozent). Ein Feld ist null, wenn der Wert unbekannt ist. Felder kommen dazu, keines fällt weg und keines
// ändert seinen Sinn; alles andere wäre /api/v2.
package vertrag

import "time"

// Suche ist die Antwort auf /api/v1/suche.
type Suche struct {
	Treffer []Treffer `json:"treffer" doc:"Die besten Treffer zuerst"`
	Weiter  *string   `json:"weiter" doc:"Adresse der nächsten Seite, null auf der letzten"`
	Herkunft
}

// Treffer ist ein Ort, ein Halt, eine Linie oder ein Zug.
type Treffer struct {
	Art            string   `json:"art" doc:"ort, halt, linie oder zug" enum:"ort,halt,linie,zug"`
	Name           string   `json:"name" doc:"Diesen Namen in den anderen Abfragen angeben, als Parameter ort, halt, linie oder zug"`
	Ort            string   `json:"ort,omitempty" doc:"Stadt oder Gemeinde (nur Halte)"`
	Kreis          string   `json:"kreis,omitempty" doc:"Landkreis oder kreisfreie Stadt (nur Orte)"`
	Land           string   `json:"land,omitempty" doc:"Bundesland (nur Orte)"`
	Betreiber      string   `json:"betreiber,omitempty" doc:"Verkehrsunternehmen (Linien und Züge)"`
	Verkehrsmittel string   `json:"verkehrsmittel,omitempty" doc:"Linien und Züge" enum:"zug,sbahn,stadtbahn,bus,faehre,sonst"`
	Von            string   `json:"von,omitempty" doc:"Erster Halt (nur Züge)"`
	Nach           string   `json:"nach,omitempty" doc:"Letzter Halt (nur Züge)"`
	Lat            *float64 `json:"lat,omitempty" doc:"Geografische Breite (nur Halte)"`
	Lon            *float64 `json:"lon,omitempty" doc:"Geografische Länge (nur Halte)"`
}

// Halt ist ein Bahnhof oder eine Haltestelle.
type Halt struct {
	Name string   `json:"name" doc:"Name des Halts"`
	Ort  string   `json:"ort,omitempty" doc:"Stadt oder Gemeinde"`
	Lat  *float64 `json:"lat" doc:"Geografische Breite"`
	Lon  *float64 `json:"lon" doc:"Geografische Länge"`
}

// Abfahrten ist die Antwort auf /api/v1/abfahrten.
type Abfahrten struct {
	Halt      Halt      `json:"halt" doc:"Der Halt, für den die Antwort gilt"`
	Richtung  string    `json:"richtung" doc:"Ob es Abfahrten oder Ankünfte sind" enum:"abfahrt,ankunft"`
	Ab        time.Time `json:"ab" doc:"Ab diesem Zeitpunkt"`
	Bis       time.Time `json:"bis" doc:"Bis zu diesem Zeitpunkt"`
	Abfahrten []Abfahrt `json:"abfahrten" doc:"Nach der geplanten Zeit sortiert"`
	Weiter    *string   `json:"weiter" doc:"Adresse der nächsten Seite, null auf der letzten"`
	Hinweise  []string  `json:"hinweise" doc:"Etwa andere Halte, die auch gemeint sein können"`
	Herkunft
}

// Abfahrt ist eine Abfahrt oder Ankunft an einem Halt.
type Abfahrt struct {
	Geplant        time.Time  `json:"geplant" doc:"Zeit laut Fahrplan"`
	Tatsaechlich   *time.Time `json:"tatsaechlich" doc:"So kam es; liegt die Zeit noch vor uns, die Vorhersage. null ohne Echtzeit"`
	VerspaetungMin *int       `json:"verspaetung_min" doc:"Minuten später als geplant, negativ früher. null ohne Echtzeit"`
	Status         string     `json:"status" doc:"faehrt, faellt_aus (die ganze Fahrt), haelt_nicht (nur dieser Halt entfällt) oder unbekannt (keine Echtzeit)" enum:"faehrt,faellt_aus,haelt_nicht,unbekannt"`
	Zug            string     `json:"zug" doc:"Wie auf der Anzeige: ICE 618, im Nahverkehr die Linie"`
	Linie          string     `json:"linie" doc:"Name der Linie mit Betreiber, für den Parameter linie"`
	Verkehrsmittel string     `json:"verkehrsmittel" doc:"Art des Verkehrsmittels" enum:"zug,sbahn,stadtbahn,bus,faehre,sonst"`
	Ziel           string     `json:"ziel" doc:"Letzter Halt, bei Ankünften der erste"`
	EndetIn        *string    `json:"endet_in" doc:"Fährt heute nur bis zu diesem Halt statt bis zum Ziel, sonst null"`
	BeginntIn      *string    `json:"beginnt_in" doc:"Bei Ankünften: Fährt heute erst ab diesem Halt, sonst null"`
	Ueber          []string   `json:"ueber" doc:"Die nächsten Halte, bei Ankünften die vorigen"`
	Gleis          *string    `json:"gleis" doc:"Gleis laut Fahrplan, nur an Bahnhöfen der Bahn"`
	GleisNeu       *string    `json:"gleis_neu" doc:"Neues Gleis, wenn es sich geändert hat"`
	Fahrt          string     `json:"fahrt" doc:"Kennung für /api/v1/fahrt. Sie gilt, bis ein neuer Fahrplan kommt"`
}

// Kennzahlen beschreiben, wie pünktlich gefahren wurde.
type Kennzahlen struct {
	PuenktlichProzent    *float64 `json:"puenktlich_prozent" doc:"Anteil der Halte, die pünktlich erreicht wurden. Ausgefallene zählen als unpünktlich"`
	VerspaetungMittelMin *float64 `json:"verspaetung_mittel_min" doc:"Mittlere Verspätung der gefahrenen Halte in Minuten"`
	AusgefallenProzent   *float64 `json:"ausgefallen_prozent" doc:"Anteil der Halte, die ausfielen"`
	Halte                uint64   `json:"halte" doc:"Halte laut Fahrplan"`
	HalteMitEchtzeit     uint64   `json:"halte_mit_echtzeit" doc:"Davon mit Echtzeit; nur sie gehen in die Anteile ein"`
}

// Puenktlichkeit ist die Antwort auf /api/v1/puenktlichkeit.
type Puenktlichkeit struct {
	Gefragt          Auswahl    `json:"gefragt" doc:"Wofür die Zahlen gelten; leer für ganz Deutschland"`
	Von              string     `json:"von" doc:"Erster Tag" format:"date"`
	Bis              string     `json:"bis" doc:"Letzter Tag" format:"date"`
	PuenktlichBisMin int        `json:"puenktlich_bis_min" doc:"Bis zu so vielen Minuten Verspätung gilt ein Halt als pünktlich"`
	Gesamt           Kennzahlen `json:"gesamt" doc:"Der ganze Zeitraum"`
	Je               string     `json:"je" doc:"Wonach werte aufgeteilt ist, leer ohne Aufteilung" enum:",stunde,wochentag,tag"`
	Werte            []Teil     `json:"werte" doc:"Je Stunde, Wochentag oder Tag, in der Reihenfolge der Zeit"`
	Hinweise         []string   `json:"hinweise" doc:"Was man beim Lesen der Zahlen wissen muss"`
	Herkunft
}

// Auswahl nennt, wofür Zahlen gelten.
type Auswahl struct {
	Ort            string `json:"ort,omitempty" doc:"Stadt oder Gemeinde"`
	Halt           string `json:"halt,omitempty" doc:"Bahnhof oder Haltestelle"`
	Linie          string `json:"linie,omitempty" doc:"Linie mit Betreiber"`
	Zug            string `json:"zug,omitempty" doc:"Zug mit Nummer"`
	Verkehrsmittel string `json:"verkehrsmittel,omitempty" doc:"Verkehrsmittel"`
}

// Teil sind die Kennzahlen einer Stunde, eines Wochentags oder eines Tages.
type Teil struct {
	Wert string `json:"wert" doc:"07:00 (Stunde ab 7 Uhr), Montag oder 2026-12-15"`
	Kennzahlen
}

// Fahrt ist die Antwort auf /api/v1/fahrt.
type Fahrt struct {
	Fahrt          string     `json:"fahrt" doc:"Kennung der Fahrt"`
	Tag            string     `json:"tag" doc:"Tag, zu dem die Fahrt im Fahrplan gehört" format:"date"`
	Zug            string     `json:"zug" doc:"Wie auf der Anzeige: ICE 618, im Nahverkehr die Linie"`
	Linie          string     `json:"linie" doc:"Name der Linie mit Betreiber, für den Parameter linie"`
	Verkehrsmittel string     `json:"verkehrsmittel" doc:"Art des Verkehrsmittels" enum:"zug,sbahn,stadtbahn,bus,faehre,sonst"`
	Von            string     `json:"von" doc:"Erster Halt"`
	Nach           string     `json:"nach" doc:"Letzter Halt"`
	FaelltAus      bool       `json:"faellt_aus" doc:"Die ganze Fahrt fällt aus"`
	Echtzeit       bool       `json:"echtzeit" doc:"Ob es Echtzeit zu dieser Fahrt gibt"`
	Halte          []Fahrhalt `json:"halte" doc:"Alle Halte in der Reihenfolge der Fahrt"`
	Weitere        []string   `json:"weitere" doc:"Kennungen anderer Fahrten desselben Zugs an diesem Tag"`
	Herkunft
}

// Fahrhalt ist ein Halt einer Fahrt.
type Fahrhalt struct {
	Name       string  `json:"name" doc:"Name des Halts"`
	Lat        float64 `json:"lat" doc:"Geografische Breite"`
	Lon        float64 `json:"lon" doc:"Geografische Länge"`
	Ankunft    *Zeiten `json:"ankunft" doc:"null am ersten Halt"`
	Abfahrt    *Zeiten `json:"abfahrt" doc:"null am letzten Halt"`
	HaeltNicht bool    `json:"haelt_nicht" doc:"Dieser Halt entfällt ganz"`
	Gleis      *string `json:"gleis" doc:"Gleis laut Fahrplan, nur an Bahnhöfen der Bahn"`
	GleisNeu   *string `json:"gleis_neu" doc:"Neues Gleis, wenn es sich geändert hat"`
}

// Zeiten sind geplante und tatsächliche Zeit an einem Halt.
type Zeiten struct {
	Geplant        time.Time  `json:"geplant" doc:"Zeit laut Fahrplan"`
	Tatsaechlich   *time.Time `json:"tatsaechlich" doc:"So kam es; liegt die Zeit noch vor uns, die Vorhersage. null ohne Echtzeit"`
	VerspaetungMin *int       `json:"verspaetung_min" doc:"Minuten später als geplant, negativ früher. null ohne Echtzeit"`
	Entfaellt      bool       `json:"entfaellt" doc:"Diese Ankunft oder Abfahrt entfällt, etwa wo ein Zug vorzeitig endet"`
}

// Reise ist die Antwort auf /api/v1/reise.
type Reise struct {
	Fertig       bool         `json:"fertig" doc:"false (Status 202): Wir rechnen noch. Dieselbe Adresse nach Retry-After Sekunden noch einmal abrufen"`
	Anteil       float64      `json:"anteil" doc:"So viel ist gerechnet, 0 bis 1"`
	Von          string       `json:"von" doc:"Start, wie wir ihn verstanden haben"`
	Nach         string       `json:"nach" doc:"Ziel, wie wir es verstanden haben"`
	Tage         []string     `json:"tage" doc:"Tage, an denen wir die Reise nachgefahren sind"`
	Verbindungen []Verbindung `json:"verbindungen" doc:"Nach der Abfahrt sortiert"`
	Hinweise     []string     `json:"hinweise" doc:"Was man beim Lesen der Zahlen wissen muss"`
	Herkunft
}

// Verbindung ist eine Abfahrt über alle Tage.
type Verbindung struct {
	Ab                    string   `json:"ab" doc:"Abfahrt laut Fahrplan, HH:MM"`
	Zuege                 []string `json:"zuege" doc:"Womit man fährt, in der Reihenfolge der Reise. Fährt an manchen Tagen ein Zug derselben Linie mit anderer Nummer, steht hier die häufigste"`
	UmstiegIn             []string `json:"umstieg_in" doc:"Halte, an denen man umsteigt"`
	DauerGeplantMin       int      `json:"dauer_geplant_min" doc:"Fahrzeit laut Fahrplan"`
	DauerMeistMin         *int     `json:"dauer_meist_min" doc:"Fahrzeit an einem gewöhnlichen Tag (Median). null, wenn man nie ankam"`
	DauerHoechstensMin    *int     `json:"dauer_hoechstens_min" doc:"Fahrzeit am schlechtesten Tag. null, wenn man nie ankam"`
	Tage                  int      `json:"tage" doc:"Tage, von denen wir wissen, wie es ausging"`
	PuenktlichTage        int      `json:"puenktlich_tage" doc:"Tage, an denen man höchstens 5 Minuten später ankam als geplant"`
	AnschlussVerpasstTage int      `json:"anschluss_verpasst_tage" doc:"Tage, an denen der Umstieg nicht klappte"`
	NichtAngekommenTage   int      `json:"nicht_angekommen_tage" doc:"Tage, an denen man mit Bus und Bahn nicht ankam"`
	Rang                  int      `json:"rang" doc:"1 ist die verlässlichste Verbindung; was an weniger als der Hälfte der Tage fuhr, steht hinten"`
}

// Aufzuege ist die Antwort auf /api/v1/aufzuege.
type Aufzuege struct {
	Stand         time.Time `json:"stand" doc:"So aktuell sind die Meldungen"`
	Halt          *Halt     `json:"halt" doc:"Der Bahnhof, null für ganz Deutschland"`
	Gesamt        int       `json:"gesamt" doc:"Aufzüge und Rolltreppen zusammen"`
	AusserBetrieb int       `json:"ausser_betrieb" doc:"Davon stehen gerade still"`
	Anlagen       []Anlage  `json:"anlagen" doc:"Am Bahnhof alle, für ganz Deutschland nur die, die stillstehen"`
	Weiter        *string   `json:"weiter" doc:"Adresse der nächsten Seite, null auf der letzten"`
	Herkunft
}

// Anlage ist ein Aufzug oder eine Rolltreppe.
type Anlage struct {
	Kennung      string     `json:"kennung" doc:"Nummer der Anlage bei der Bahn"`
	Art          string     `json:"art" doc:"aufzug oder rolltreppe" enum:"aufzug,rolltreppe"`
	Halt         string     `json:"halt" doc:"Bahnhof"`
	Beschreibung string     `json:"beschreibung" doc:"Wo sie steht, etwa zu Gleis 10/11"`
	InBetrieb    *bool      `json:"in_betrieb" doc:"null, wenn es keine Meldung gibt"`
	AusSeit      *time.Time `json:"aus_seit" doc:"Seit wann sie stillsteht; null, wenn sie läuft oder der Beginn unbekannt ist"`
}

// Daten ist die Antwort auf /api/v1/daten.
type Daten struct {
	Von            string      `json:"von" doc:"Erster Tag mit Echtzeit" format:"date"`
	Bis            string      `json:"bis" doc:"Letzter Tag" format:"date"`
	Nennung        string      `json:"nennung" doc:"Diesen Text nennen, wenn du die Daten zeigst oder weitergibst; er nennt auch die Lizenz und alle Quellen"`
	Quellen        []Quelle    `json:"quellen" doc:"Woher die Daten kommen und unter welcher Lizenz"`
	Verkehrsmittel []Abdeckung `json:"verkehrsmittel" doc:"Für wie viele Halte es in den letzten sieben Tagen Echtzeit gab, je Verkehrsmittel"`
	Laender        []Abdeckung `json:"laender" doc:"Dasselbe je Bundesland"`
}

// Quelle ist eine Datenquelle mit ihrer Lizenz.
type Quelle struct {
	Name      string     `json:"name" doc:"Wer die Daten bereitstellt"`
	Inhalt    string     `json:"inhalt" doc:"Was wir daraus nehmen"`
	Lizenz    string     `json:"lizenz" doc:"Lizenz, die der Anbieter nennt"`
	LizenzURL string     `json:"lizenz_url,omitempty" doc:"Text der Lizenz" format:"uri"`
	Nennung   string     `json:"nennung,omitempty" doc:"So nennt man die Quelle; fehlt, wenn die Lizenz keine Nennung verlangt"`
	URL       string     `json:"url" doc:"Seite des Anbieters" format:"uri"`
	Stand     *time.Time `json:"stand" doc:"Jüngste Daten dieser Quelle, null bei festen Beständen"`
}

// Abdeckung ist der Anteil der Halte mit Echtzeit.
type Abdeckung struct {
	Name            string   `json:"name" doc:"Verkehrsmittel oder Bundesland"`
	Halte           uint64   `json:"halte" doc:"Halte laut Fahrplan"`
	EchtzeitProzent *float64 `json:"echtzeit_prozent" doc:"Anteil mit Echtzeit"`
}

// Fehler ist jede Antwort mit Status 400 und höher.
type Fehler struct {
	Fehler    string `json:"fehler" doc:"Was nicht stimmt"`
	Hilfe     string `json:"hilfe" doc:"Was jetzt hilft"`
	Art       string `json:"art" doc:"Für Programme" enum:"eingabe,nicht_gefunden,zu_viele,nicht_bereit,intern"`
	Parameter string `json:"parameter,omitempty" doc:"Der Parameter, an dem es liegt"`

	Warten int `json:"-"` // Sekunden für Retry-After
}

func (f *Fehler) Error() string { return f.Fehler + " " + f.Hilfe }

// Status ist der HTTP-Status zur Art des Fehlers.
func (f *Fehler) Status() int {
	switch f.Art {
	case "eingabe":
		return 400
	case "nicht_gefunden":
		return 404
	case "zu_viele":
		return 429
	case "nicht_bereit":
		return 503
	}
	return 500
}
