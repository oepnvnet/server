package vertrag

import "slices"

// Basis ist der Anfang aller Adressen der API.
const Basis = "/api/v1"

// Seite ist die öffentliche Adresse, an die sich oepnv ohne andere Angabe wendet.
const Seite = "https://oepnv.net"

// Verkehrsmittel sind die Werte des Parameters verkehrsmittel.
var Verkehrsmittel = []string{"zug", "sbahn", "stadtbahn", "bus", "faehre", "sonst"}

// Typ ist die Art eines Parameters.
type Typ string

const (
	Text   Typ = "text"
	Zahl   Typ = "zahl"
	Wahl   Typ = "wahl"
	Tag    Typ = "tag"  // JJJJ-MM-TT, heute oder gestern
	Moment Typ = "zeit" // Zeitpunkt, auch jetzt
)

// Parameter ist eine Angabe einer Frage.
type Parameter struct {
	Name     string
	Typ      Typ
	Pflicht  bool
	Text     string   // was er bedeutet, ein Satz
	Beispiel string   // ein Wert, der funktioniert
	Vorgabe  string   // gilt, wenn er fehlt; leer: keine
	Werte    []string // erlaubte Werte (Wahl)
	Min, Max int      // Grenzen (Zahl)
}

// Endpunkt ist eine Frage an die API.
type Endpunkt struct {
	Name      string // Adresse unter Basis und Befehl von oepnv
	Frage     string // was man damit fragt, als Überschrift
	Text      string // Beschreibung für Menschen und für KI-Programme
	Parameter []Parameter
	Antwort   any      // leere Antwort, für das Schema
	Stelle    []string // Parameter, die oepnv auch ohne ihren Namen annimmt, in dieser Reihenfolge
	Beispiel  []string // Name, Wert, Name, Wert: ein Aufruf, der funktioniert
	Rechnet   bool     // antwortet 202, solange die Rechnung läuft
	Titel     string   // Titel des Werkzeugs im MCP-Server
}

// Pfad ist die Adresse des Endpunkts.
func (e *Endpunkt) Pfad() string { return Basis + "/" + e.Name }

func (e *Endpunkt) parameter(name string) *Parameter {
	for i := range e.Parameter {
		if e.Parameter[i].Name == name {
			return &e.Parameter[i]
		}
	}
	return nil
}

// Finde liefert den Endpunkt mit dem Namen, nil ohne Treffer.
func Finde(name string) *Endpunkt {
	i := slices.IndexFunc(Endpunkte, func(e *Endpunkt) bool { return e.Name == name })
	if i < 0 {
		return nil
	}
	return Endpunkte[i]
}

const (
	textOrt   = "Stadt oder Gemeinde, etwa Köln"
	textHalt  = "Bahnhof oder Haltestelle, etwa Köln Hbf"
	textLinie = "Linie, am besten mit Betreiber wie in der Suche: RE5 · National Express"
	textZug   = "Zug mit Nummer, wie auf der Anzeige: ICE 618"
)

func blatt(vorgabe string) []Parameter {
	return []Parameter{
		{Name: "anzahl", Typ: Zahl, Text: "So viele Einträge je Seite", Vorgabe: vorgabe, Min: 1, Max: 200, Beispiel: vorgabe},
		{Name: "ab_eintrag", Typ: Zahl, Text: "Überspringt so viele Einträge. weiter in der Antwort nennt die nächste Seite", Vorgabe: "0", Min: 0, Max: 10000, Beispiel: "0"},
	}
}

// Endpunkte sind alle Fragen, in der Reihenfolge der Beschreibung.
var Endpunkte = []*Endpunkt{
	{
		Name: "suche", Titel: "Halte, Orte, Linien und Züge finden", Frage: "Wie heißt der Halt, der Ort, die Linie oder der Zug?",
		Text: "Findet Halte, Orte, Linien und Züge in Deutschland und nennt sie so, wie die anderen Abfragen sie verstehen. " +
			"Zuerst fragen, wenn ein Name nicht sicher ist. Züge findet die Suche nur mit ihrer Nummer (ICE 618).",
		Parameter: append([]Parameter{
			{Name: "text", Typ: Text, Pflicht: true, Text: "Gesuchter Name, auch nur der Anfang und ohne Umlaute", Beispiel: "koeln h"},
			{Name: "art", Typ: Wahl, Text: "Nur Treffer dieser Art", Werte: []string{"ort", "halt", "linie", "zug"}, Beispiel: "halt"},
		}, blatt("10")...),
		Antwort: Suche{}, Stelle: []string{"text"}, Beispiel: []string{"text", "koeln h", "anzahl", "3"},
	},
	{
		Name: "abfahrten", Titel: "Abfahrten eines Halts", Frage: "Was fährt an einem Halt, jetzt oder früher?",
		Text: "Abfahrten oder Ankünfte eines Halts mit geplanter und tatsächlicher Zeit, Verspätung, Ausfällen und Gleis. " +
			"Ohne zeit ab jetzt, mit einer Zeit in der Vergangenheit so, wie es wirklich war.",
		Parameter: append([]Parameter{
			{Name: "halt", Typ: Text, Pflicht: true, Text: textHalt, Beispiel: "Köln Hbf"},
			{Name: "zeit", Typ: Moment, Text: "Ab wann, etwa 2026-12-18T08:00 (deutsche Zeit) oder mit Zeitzone 2026-12-18T08:00:00+01:00", Vorgabe: "jetzt", Beispiel: "2026-12-18T08:00"},
			{Name: "richtung", Typ: Wahl, Text: "Abfahrten oder Ankünfte", Werte: []string{"abfahrt", "ankunft"}, Vorgabe: "abfahrt", Beispiel: "abfahrt"},
			{Name: "verkehrsmittel", Typ: Wahl, Text: "Nur dieses Verkehrsmittel. stadtbahn sind U-Bahn, Stadtbahn und Straßenbahn", Werte: Verkehrsmittel, Beispiel: "zug"},
			{Name: "stunden", Typ: Zahl, Text: "So viele Stunden ab zeit", Vorgabe: "2", Min: 1, Max: 4, Beispiel: "2"},
		}, blatt("20")...),
		Antwort: Abfahrten{}, Stelle: []string{"halt"}, Beispiel: []string{"halt", "Köln Hbf", "zeit", "2026-12-18T08:00", "verkehrsmittel", "zug", "anzahl", "3"},
	},
	{
		Name: "puenktlichkeit", Titel: "Pünktlichkeit auswerten", Frage: "Wie pünktlich ist ein Ort, ein Halt, eine Linie oder ein Zug?",
		Text: "Anteil pünktlicher Halte, mittlere Verspätung und Ausfälle über einen Zeitraum, auf Wunsch je Stunde, Wochentag oder Tag. " +
			"Die Angaben lassen sich verbinden, etwa linie und halt. Ganz ohne Angabe gilt die Antwort für ganz Deutschland.",
		Parameter: []Parameter{
			{Name: "ort", Typ: Text, Text: textOrt, Beispiel: "Köln"},
			{Name: "halt", Typ: Text, Text: textHalt, Beispiel: "Köln Hbf"},
			{Name: "linie", Typ: Text, Text: textLinie, Beispiel: "RE5 · National Express"},
			{Name: "zug", Typ: Text, Text: textZug, Beispiel: "ICE 618"},
			{Name: "verkehrsmittel", Typ: Wahl, Text: "Nur dieses Verkehrsmittel", Werte: Verkehrsmittel, Beispiel: "zug"},
			{Name: "von", Typ: Tag, Text: "Erster Tag, JJJJ-MM-TT. Ohne Angabe sechs Tage vor bis", Beispiel: "2026-12-17"},
			{Name: "bis", Typ: Tag, Text: "Letzter Tag, JJJJ-MM-TT", Vorgabe: "gestern", Beispiel: "2026-12-18"},
			{Name: "je", Typ: Wahl, Text: "Teilt den Zeitraum auf", Werte: []string{"stunde", "wochentag", "tag"}, Beispiel: "stunde"},
			{Name: "puenktlich_bis_min", Typ: Zahl, Text: "Bis zu so vielen Minuten Verspätung gilt ein Halt als pünktlich", Vorgabe: "5", Min: 1, Max: 60, Beispiel: "5"},
		},
		Antwort: Puenktlichkeit{}, Stelle: []string{"ort"}, Beispiel: []string{"linie", "RE5 · National Express", "von", "2026-12-17", "bis", "2026-12-20", "je", "tag"},
	},
	{
		Name: "fahrt", Titel: "Eine Fahrt mit allen Halten", Frage: "Wie lief eine einzelne Fahrt, Halt für Halt?",
		Text: "Alle Halte einer Fahrt mit geplanten und tatsächlichen Zeiten. Entweder zug und tag angeben oder die Kennung fahrt aus den Abfahrten.",
		Parameter: []Parameter{
			{Name: "zug", Typ: Text, Text: textZug, Beispiel: "ICE 618"},
			{Name: "tag", Typ: Tag, Text: "Tag der Fahrt, JJJJ-MM-TT", Vorgabe: "heute", Beispiel: "2026-12-18"},
			{Name: "fahrt", Typ: Text, Text: "Kennung aus /api/v1/abfahrten, statt zug und tag", Beispiel: "20261218-3oru0elcvisay"},
		},
		Antwort: Fahrt{}, Stelle: []string{"zug", "tag"}, Beispiel: []string{"zug", "ICE 618", "tag", "2026-12-18"},
	},
	{
		Name: "reise", Titel: "Wie verlässlich eine Reise ist", Frage: "Wann fährt man am besten von A nach B?",
		Text: "Fährt die Verbindungen von A nach B an vergangenen Tagen nach und sagt, wie oft man pünktlich ankam und wie oft der Anschluss platzte. " +
			"Keine Fahrplanauskunft für morgen. Die Rechnung kann eine Minute und länger dauern; bis dahin kommt Status 202 mit fertig: false.",
		Parameter: []Parameter{
			{Name: "von", Typ: Text, Pflicht: true, Text: "Start: Bahnhof, Haltestelle oder Koordinate (50.943,6.959)", Beispiel: "Köln Hbf"},
			{Name: "nach", Typ: Text, Pflicht: true, Text: "Ziel: Bahnhof, Haltestelle oder Koordinate", Beispiel: "Bonn Hbf"},
			{Name: "ab_stunde", Typ: Zahl, Text: "Abfahrten ab dieser Stunde", Vorgabe: "6", Min: 0, Max: 23, Beispiel: "7"},
			{Name: "bis_stunde", Typ: Zahl, Text: "Abfahrten vor dieser Stunde", Vorgabe: "9", Min: 1, Max: 24, Beispiel: "9"},
			{Name: "tage", Typ: Wahl, Text: "An welchen Tagen", Werte: []string{"werktag", "samstag", "sonntag", "alle"}, Vorgabe: "werktag", Beispiel: "werktag"},
		},
		Antwort: Reise{}, Stelle: []string{"von", "nach"}, Beispiel: []string{"von", "Köln Hbf", "nach", "Bonn Hbf", "ab_stunde", "7", "bis_stunde", "8"}, Rechnet: true,
	},
	{
		Name: "aufzuege", Titel: "Aufzüge und Rolltreppen", Frage: "Welche Aufzüge und Rolltreppen stehen still?",
		Text: "Aufzüge und Rolltreppen an Bahnhöfen der Bahn: mit halt alle an diesem Bahnhof, ohne halt die, die gerade in Deutschland stillstehen.",
		Parameter: append([]Parameter{
			{Name: "halt", Typ: Text, Text: "Bahnhof, etwa Köln Hbf", Beispiel: "Köln Hbf"},
			{Name: "art", Typ: Wahl, Text: "Nur Aufzüge oder nur Rolltreppen", Werte: []string{"aufzug", "rolltreppe"}, Beispiel: "aufzug"},
		}, blatt("50")...),
		Antwort: Aufzuege{}, Stelle: []string{"halt"}, Beispiel: []string{"halt", "Köln Hbf", "art", "aufzug", "anzahl", "3"},
	},
	{
		Name: "daten", Titel: "Zeitraum, Quellen und Lizenzen", Frage: "Seit wann gibt es Daten, woher kommen sie und wie nennt man sie?",
		Text:    "Der Zeitraum der Daten, für wie viele Halte es Echtzeit gibt, und die Quellen mit Lizenz und Namensnennung.",
		Antwort: Daten{}, Beispiel: nil,
	},
}
