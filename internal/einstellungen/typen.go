// Package einstellungen lädt, prüft und beschreibt alle Einstellungen des Sammlers.
package einstellungen

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Dauer ist eine Zeitspanne, die in der Konfiguration als Text steht, etwa "10s", "5m" oder "6h".
type Dauer time.Duration

// D liefert die Zeitspanne als time.Duration.
func (d Dauer) D() time.Duration { return time.Duration(d) }

func (d *Dauer) UnmarshalText(b []byte) error {
	v, err := time.ParseDuration(string(b))
	if err != nil {
		return fmt.Errorf("%q ist keine gültige Zeitspanne. Beispiele: 10s, 5m, 6h", string(b))
	}
	*d = Dauer(v)
	return nil
}

func (d Dauer) MarshalText() ([]byte, error) { return []byte(time.Duration(d).String()), nil }

type Einstellungen struct {
	Rohspeicher      Rohspeicher       `toml:"rohspeicher"`
	Abruf            Abruf             `toml:"abruf"`
	Status           Status            `toml:"status"`
	Speicher         Speicher          `toml:"speicher"`
	Benachrichtigung Benachrichtigung  `toml:"benachrichtigung"`
	ClickHouse       ClickHouse        `toml:"clickhouse"`
	Verarbeiter      Verarbeiter       `toml:"verarbeiter"`
	Auskunft         Auskunft          `toml:"auskunft"`
	Editor           Editor            `toml:"editor"`
	API              API               `toml:"api"`
	Statistik        Statistik         `toml:"statistik"`
	Gleise           Gleise            `toml:"gleise"`
	Strassen         Gleise            `toml:"strassen"` // wie gleise, für Busse auf dem Straßennetz (Dienst strassen)
	Umwelt           Umwelt            `toml:"umwelt"`
	Waechter         Waechter          `toml:"waechter"`
	Quellen          map[string]Quelle `toml:"quellen"`
}

// Waechter steuert den Dienst waechter: Er liest die Störungen, die Prometheus feststellt (Regeln mit dem Label mail="ja"),
// und meldet über benachrichtigung.ziele jeden Beginn und jedes Ende einmal.
type Waechter struct {
	Name       string `toml:"name"`       // steht vor jedem Betreff
	Prometheus string `toml:"prometheus"` // Adresse, etwa http://prometheus:9090
	Takt       Dauer  `toml:"takt"`       // so oft wird nachgesehen
	Ordner     string `toml:"ordner"`     // Stand der offenen Störungen und die Datei pause
	// UmbauSperre: Datei, die ein Ausrollen mit flock hält; so lange gibt es keine Meldungen, höchstens UmbauHoechstens
	UmbauSperre     string `toml:"umbau_sperre"`
	UmbauHoechstens Dauer  `toml:"umbau_hoechstens"`
	Nachlauf        Dauer  `toml:"nachlauf"`        // so lange nach Ausrollen, Wartung oder Start der VM noch keine Meldungen
	EntwarnungNach  Dauer  `toml:"entwarnung_nach"` // so lange muss eine Störung weg sein, bevor sie als behoben gilt
	// PrometheusFehltNach: so lange darf Prometheus schweigen, bevor das selbst eine Meldung wird
	PrometheusFehltNach Dauer `toml:"prometheus_fehlt_nach"`
}

// Umwelt steuert die Arbeiten an den Umweltdaten im Verarbeiter, die nicht aus dem Rohspeicher kommen: berechneter
// Kalender, Tabellen von Hand, Zuordnung der Messorte zu Gemeinden und die Angaben zu Lizenz und Namensnennung je
// Quelle. Die Tabellen umwelt_* beschreibt docs/betrieb.md, Abschnitt „Umweltdaten“.
type Umwelt struct {
	Aktiv bool   `toml:"aktiv"` // Umweltlauf im Verarbeiter; aus: die Parser der Umweltquellen laufen trotzdem, sobald Rohdaten da sind
	Ab    string `toml:"ab"`    // Werte vor diesem Tag (JJJJ-MM-TT) verwerfen die Parser; Beginn der Fakten
	Takt  Dauer  `toml:"takt"`  // so oft prüft der Umweltlauf, ob etwas neu zu rechnen ist
	// KalenderVorlaufTage: so viele Tage über heute hinaus rechnet der Kalender (Fahrplanwechsel, Zahltage, Brückentage)
	KalenderVorlaufTage int `toml:"kalender_vorlauf_tage"`
	// BezugTage: Haltestellen der letzten so vielen Tage (höchstens zwei) bestimmen die Mitte jeder Gemeinde
	BezugTage int `toml:"bezug_tage"`
	// BezugUmkreis: je Quelle mit Messorten der weiteste Abstand in Metern zwischen Gemeindemitte und nächstem Messort
	BezugUmkreis map[string]int `toml:"bezug_umkreis"`
	// Tabellen: Ordner mit den Tabellen von Hand (CSV); leer: die im Programm eingebauten Tabellen
	Tabellen string `toml:"tabellen"`
}

// API sind die Grenzen der öffentlichen API unter /api/v1 und des MCP-Servers unter /mcp. Sie schützen die Seite: Ein
// Programm darf fragen, aber nie einen Besucher warten lassen.
type API struct {
	Aktiv              bool   `toml:"aktiv"`               // API und MCP-Server antworten
	IPKopf             string `toml:"ip_kopf"`             // Kopfzeile mit der Adresse des Besuchers (die erste zählt); leer: Adresse der Verbindung
	JeMinute           int    `toml:"je_minute"`           // Fragen je Besucher und Minute
	TeuerJeMinute      int    `toml:"teuer_je_minute"`     // davon Fragen an die Datenbank oder nach Tagen, die nicht im Speicher liegen
	ReisenJeStunde     int    `toml:"reisen_je_stunde"`    // neue Rechnungen von /api/v1/reise je Besucher und Stunde
	Gleichzeitig       int    `toml:"gleichzeitig"`        // so viele leichte Fragen beantwortet die API zugleich, über alle Besucher
	TeuerGleichzeitig  int    `toml:"teuer_gleichzeitig"`  // so viele teure dazu
	ReisenGleichzeitig int    `toml:"reisen_gleichzeitig"` // so viele Reisen der API rechnen zugleich; die der Seite gehen vor
	Warten             Dauer  `toml:"warten"`              // so lange wartet eine Frage auf einen Platz, dann 429
	ReiseWarten        Dauer  `toml:"reise_warten"`        // so lange wartet /api/v1/reise auf das Ergebnis, dann 202
	ReiseFrist         Dauer  `toml:"reise_frist"`         // so lange rechnet die API höchstens am Stück an einer Reise; fertige Tage bleiben
	Besucher           int    `toml:"besucher"`            // so viele Besucher merkt sich die API (nur im Arbeitsspeicher, ohne Adresse)
	MaxTage            int    `toml:"max_tage"`            // längster Zeitraum von /api/v1/puenktlichkeit
	Kerne              int    `toml:"kerne"`               // so viele Kerne nutzt ClickHouse für eine Frage der API
	SpeicherMB         int    `toml:"speicher_mb"`         // Antworten im Zwischenspeicher der API, höchstens so viele MB; 0: aus
}

// Statistik steuert, wie die öffentlichen Seiten gezählt und ausgewertet werden (Paket nutzung): Besucher, Suchen, gefragte
// Verbindungen, Abfahrtstafeln, geteilte Links. Gezählt wird ohne Cookies und ohne gespeicherte Adressen.
type Statistik struct {
	Aktiv           bool     `toml:"aktiv"`             // zählt die Nutzung der öffentlichen Seiten
	Takt            Dauer    `toml:"takt"`              // so oft schreibt der Zähler seine Summen in die Datenbank
	IPKopf          string   `toml:"ip_kopf"`           // Kopfzeile, in der der Proxy die Adresse des Besuchers setzt; leer: Adresse der Verbindung
	Bots            string   `toml:"bots"`              // Muster (Regex) für Browserkennungen von Robotern und Link-Vorschauen: zählen nicht als Besucher
	Mobil           string   `toml:"mobil"`             // Muster (Regex) für Browserkennungen von Mobilgeräten
	DNT             bool     `toml:"dnt"`               // Besucher mit „Do Not Track“ oder Global Privacy Control nicht zählen
	Ereignisse      []string `toml:"ereignisse"`        // Arten, die die Seite melden darf
	SchluesselMax   int      `toml:"schluessel_max"`    // Zeichen je gezähltem Namen
	JeMinute        int      `toml:"je_minute"`         // Meldungen je Besucher und Minute
	SchluesselJeTag int      `toml:"schluessel_je_tag"` // verschiedene Namen je Art und Tag; weitere zählen als „andere“
	Aufbewahrung    int      `toml:"aufbewahrung_tage"` // so lange bleiben die Summen in der Datenbank
	Tage            int      `toml:"tage"`              // Zeitraum der Auswertung in der Sicht „Zahlen“
	Top             int      `toml:"top"`               // Zeilen je Rangliste
	MinBesucher     int      `toml:"min_besucher"`      // ein Name erscheint erst, wenn so viele verschiedene Besucher ihn nutzten
	DauerStufen     []int    `toml:"dauer_stufen"`      // Antwortzeiten in Sekunden: Grenzen der Klassen (bis 1 s, 1 bis 5 s …), aufsteigend
	OhneDauer       []string `toml:"ohne_dauer"`        // Anfragen, deren Antwortzeit nicht zählt: Anfang des Musters, etwa "GET /assets/"
	Verteilungen    []string `toml:"verteilungen"`      // Arten, die die Auswertung vollständig zeigt statt als Rangliste, etwa stunde
}

// Gleise steuert den Dienst gleise: Gleisnetz aus OpenStreetMap (ODbL) und Strecken der Abschnitte darauf. Dieselbe
// Form steuert unter [strassen] das Straßennetz für Busse.
type Gleise struct {
	Aktiv            bool     `toml:"aktiv"`             // Dienst gleise rechnet Strecken
	Schluessel       string   `toml:"schluessel"`        // OSM-Merkmal der Wege, deren Werte arten nennt: railway (Gleise), highway (Straßen)
	OSMURLs          []string `toml:"osm_urls"`          // OSM-Auszüge als PBF (Geofabrik): Deutschland und Nachbarländer
	Pfad             string   `toml:"pfad"`              // Verzeichnis für Auszug und Streckendatei
	Datei            string   `toml:"datei"`             // Name der Streckendatei im Verzeichnis
	NetzDatei        string   `toml:"netz_datei"`        // Name des gespeicherten Gleisnetzes im Verzeichnis
	AuszuegeBehalten bool     `toml:"auszuege_behalten"` // OSM-Auszüge nach dem Lesen behalten (sonst gelöscht; das Netz steht in netz_datei)
	OSMAlter         Dauer    `toml:"osm_alter"`         // Auszug höchstens so alt, sonst neu laden
	Takt             Dauer    `toml:"takt"`              // so oft prüfen, ob Fahrplan oder Auszug neu sind
	Zeitlimit        Dauer    `toml:"zeitlimit"`         // Zeitgrenze für das Laden des Auszugs
	Arten            []string `toml:"arten"`             // Werte von railway, die als Gleis zählen
	OhneService      []string `toml:"ohne_service"`      // Werte von service, die nicht zählen (Abstellgleise)
	Klassen          []string `toml:"klassen"`           // Verkehrsklassen, deren Abschnitte auf Gleise gelegt werden
	Fang             int      `toml:"fang"`              // Meter um den Bahnsteig, in denen ein Gleis in Frage kommt
	Kandidaten       int      `toml:"kandidaten"`        // so viele nächste Gleise je Bahnsteig
	Umweg            int      `toml:"umweg"`             // Prozent der Luftlinie, die der Weg auf dem Gleis höchstens lang ist
	FangGewicht      int      `toml:"fang_gewicht"`      // Abstand Bahnsteig–Gleis zählt so viel mal wie Weg auf dem Gleis
	Toleranzen       []int    `toml:"toleranzen"`        // Meter je Stufe der Vereinfachung, fein zuerst
	Kerne            int      `toml:"kerne"`             // so viele Kerne lesen den Auszug und legen Abschnitte
	Bericht          string   `toml:"bericht"`           // CSV der Abschnitte ohne Strecke im Verzeichnis (leer: keiner)
	PruefeTypen      []int    `toml:"pruefe_typen"`      // route_type, deren Linien auf Gleisen fahren müssen (leer: keine Prüfung)
	PruefeArten      []string `toml:"pruefe_arten"`      // Werte von railway, die für die Prüfung als Gleis zählen
	PruefeAbstand    int      `toml:"pruefe_abstand"`    // Meter: Halt gilt als am Gleis
	PruefeAnteil     int      `toml:"pruefe_anteil"`     // Prozent der Halte, die mindestens am Gleis liegen müssen
	ErsatzTyp        int      `toml:"ersatz_typ"`        // route_type für Linien, die die Prüfung nicht bestehen
	TypJeArt         []string `toml:"typ_je_art"`        // "Gleisart|route_type": liegen genug Halte an dieser Gleisart, bekommt die Linie diesen Typ
	BerichtSuche     int      `toml:"bericht_suche"`     // Meter: so weit sucht der Bericht das nächste Gleis
}

// Auskunft beschreibt die Rekonstruktion von Reisen (Teilprojekt 2).
// Editor steuert Faktenschreiber und Abfrage-Editor (Teilprojekt 3).
type Editor struct {
	Aktiv                    bool     `toml:"aktiv"`                     // Faktenschreiber und /editor an
	Schreibtakt              Dauer    `toml:"schreibtakt"`               // Fakten so oft schreiben: abgeschlossene Fahrten endgültig, laufende vorläufig
	ClickHouseBenutzer       string   `toml:"clickhouse_benutzer"`       // nur lesender Benutzer für Abfragen (Kennwort CLICKHOUSE_EDITOR_PASSWORT)
	MaxDauer                 Dauer    `toml:"max_dauer"`                 // Zeitgrenze je Abfrage in ClickHouse
	MaxSpeicher              int64    `toml:"max_speicher"`              // Speichergrenze je Abfrage in Byte
	Gleichzeitig             int      `toml:"gleichzeitig"`              // höchstens so viele Abfragen zugleich
	Zwischenspeicher         Dauer    `toml:"zwischenspeicher"`          // Antworten je Frage so lange wiederverwenden
	ZwischenspeicherFest     Dauer    `toml:"zwischenspeicher_fest"`     // Antworten zu festen Tagen so lange wiederverwenden
	ZwischenspeicherNachlauf Dauer    `toml:"zwischenspeicher_nachlauf"` // Antworten bleiben eine Stunde im Speicher, sobald der Faktenschreiber so lange über das Ende ihrer Tage hinaus geschrieben hat
	ZwischenspeicherMaxMB    int      `toml:"zwischenspeicher_max_mb"`   // Obergrenze für Schlüssel und Antworten im Zwischenspeicher, gemessen als JSON (im Arbeitsspeicher 0,7- bis 1,6-mal so viel); darüber fallen die ältesten heraus
	MaxZeitraumTage          int      `toml:"max_zeitraum_tage"`         // längster Zeitraum einer Frage
	MaxZeilen                int      `toml:"max_zeilen"`                // höchstens so viele Zeilen je Antwort
	MaxVorschlaege           int      `toml:"max_vorschlaege"`           // Vorschläge je Suche
	SucheMaxWoerter          int      `toml:"suche_max_woerter"`         // Wörter je Suche (jedes Wort muss passen)
	AehnlichAnzahl           int      `toml:"aehnlich_anzahl"`           // so viele Vorschläge zu einem Ort, den es nicht gibt (/orte/aehnlich)
	AehnlichAbstand          float64  `toml:"aehnlich_abstand"`          // so weit dürfen ähnlich geschriebene Namen abweichen (0 gleich, 1 ganz anders)
	SucheVorrang             string   `toml:"suche_vorrang"`             // regulärer Ausdruck: Suchwort plus dieser Zusatz steht vorn („Köln“ → „Köln Hbf“); leer: aus
	SucheVorrangVorsatz      string   `toml:"suche_vorrang_vorsatz"`     // regulärer Ausdruck: davor erlaubt („S+U Berlin Hauptbahnhof“ für „Berlin“)
	SucheGleich              []string `toml:"suche_gleich"`              // gleichwertige Schreibweisen je Eintrag "a|b", etwa "Hbf|Hauptbahnhof"

	// Muster der Normalansicht (/muster/*)
	Zeitzone             string   `toml:"zeitzone"`              // Ortszeit für Tagesgrenzen der Ursachen
	MusterVerkehrsmittel []string `toml:"muster_verkehrsmittel"` // Verkehrsmittel für Entstehung und Umstiegspuffer
	MusterSchwelle       Dauer    `toml:"muster_schwelle"`       // Zuwachs ab dieser Größe zählt als „entstanden“
	MusterAnzahl         int      `toml:"muster_anzahl"`         // so viele Abschnitte liefert /muster/entstehung
	PufferProzent        int      `toml:"puffer_prozent"`        // Umstiegspuffer, der in so vielen Prozent der Fälle reicht
	Mindestfahrten       int      `toml:"mindestfahrten"`        // Zellen mit weniger Halten gelten als wenig Daten
	ToleranzVorgabe      Dauer    `toml:"toleranz_vorgabe"`      // pünktlich bis zu dieser Verspätung
	Tageszeiten          []string `toml:"tageszeiten"`           // Stufen der Dimension Tageszeit, "Name|von-bis" in Stunden
	// Verkehrsverbünde als Gebiete: "Kürzel|Name|Kreis;Kreis;…" mit den Kreisnamen der Aufzeichnung (Dimension landkreis).
	// Ein Kreis gehört zum ersten Verbund, der ihn nennt; Teilgebiete einzelner Gemeinden fehlen.
	Verbuende          []string `toml:"verbuende"`
	BetreiberNamen     []string `toml:"betreiber_namen"`     // Anzeigenamen für Betreiber, "Name im Fahrplan|Anzeigename", etwa wenn DELFI nur den Kreis nennt
	LinienMax          int      `toml:"linien_max"`          // Listen im Überblick („Alle Linien“, „Alle Verkehrsunternehmen“): höchstens so viele Zeilen (die mit den meisten Halten)
	ListenDimensionen  []string `toml:"listen_dimensionen"`  // nach diesen Dimensionen liefert /erkunden/linien eine Liste
	BetreiberUnbekannt []string `toml:"betreiber_unbekannt"` // Muster für Namen im Fahrplan, die kein Unternehmen nennen (ganzer Name, ohne Groß- und Kleinschreibung)
	// Kürzel und bekannte Namen für die Suche: "Dimension|Kürzel|Wert;Wert", etwa "betreiber|BVG|Berliner Verkehrsbetriebe".
	// Die Werte sind die Namen, wie die Anwendung sie zeigt (nach editor.betreiber_namen).
	SuchKuerzel         []string `toml:"such_kuerzel"`
	MaxDimensionen      int      `toml:"max_dimensionen"`        // so viele Dimensionen lassen sich in einer Frage verbinden
	Verspaetungsklassen []int    `toml:"verspaetungsklassen"`    // Obergrenzen der Verspätungsklassen in Minuten, aufsteigend
	Vorlaufklassen      []int    `toml:"vorlaufklassen"`         // Obergrenzen der Klassen „Meldung vorher“ in Minuten, aufsteigend
	GrenzenURL          string   `toml:"grenzen_url"`            // Landesgrenzen als GeoJSON (WGS84)
	GemeindeNamen       []string `toml:"gemeinde_namen"`         // „Gemeindeschlüssel|Name“: Gemeinden, die anders heißen sollen als in gemeinden_url
	GemeindenURL        string   `toml:"gemeinden_url"`          // Gemeindegrenzen als GeoJSON (WGS84) mit Feldern ags und gen; leer: ohne Kreis und Gemeinde
	KreiseURL           string   `toml:"kreise_url"`             // Kreise als GeoJSON mit Feldern ags, gen und bez (nur die Namen werden gebraucht)
	GrenzenZeitlimit    Dauer    `toml:"grenzen_zeitlimit"`      // Zeitgrenze je Abruf der Grenzen
	GrenzenVersuche     int      `toml:"grenzen_versuche"`       // so oft versuchen, bevor die abgelegten Grenzen gelten
	GrenzenPause        Dauer    `toml:"grenzen_pause"`          // Pause zwischen zwei Versuchen
	FeiertageURL        string   `toml:"feiertage_url"`          // gesetzliche Feiertage (OpenHolidays API), {von} und {bis} als JJJJ-MM-TT; leer: ohne Tagesart
	FerienURL           string   `toml:"ferien_url"`             // Schulferien (OpenHolidays API), {von} und {bis} als JJJJ-MM-TT
	KalenderZeitlimit   Dauer    `toml:"kalender_zeitlimit"`     // Zeitgrenze je Abruf des Kalenders
	KalenderPause       Dauer    `toml:"kalender_pause"`         // nach einem Fehler so lange keinen neuen Abruf
	WetterQuellen       []string `toml:"wetter_quellen"`         // Quellen in dwd_warnung für die Spalte wetter; leer: ohne Wetter
	WetterDringlichkeit []string `toml:"wetter_dringlichkeit"`   // CAP-Dringlichkeiten, die zählen (Vorabinformationen sind Future)
	WetterVorlauf       Dauer    `toml:"wetter_vorlauf"`         // Warnungen, die so lange vor Tagesbeginn gesendet wurden, zählen mit
	SchreibStapel       int      `toml:"schreib_stapel"`         // Zeilen je Einfügen
	VorlaufSchwelle     Dauer    `toml:"vorlauf_schwelle"`       // Abweichung ab dieser Größe zählt für den Vorlauf
	NachholenJeRunde    int      `toml:"nachholen_je_runde"`     // Vortage je Runde nachholen
	NeuSchreibenMaxTage int      `toml:"neu_schreiben_max_tage"` // höchstens so viele Tage je Auftrag „fakten-neu“
	AbTag               string   `toml:"ab_tag"`                 // frühester Betriebstag für ankunft (JJJJ-MM-TT)
	BisTag              string   `toml:"bis_tag"`                // letzter Betriebstag für ankunft (JJJJ-MM-TT); leer: heute
	FaktenSchreiben     bool     `toml:"fakten_schreiben"`       // false: diese Auskunft schreibt keine Fakten (Helfer beim Ausrollen neben der eigentlichen)

	// Seite /erkunden
	ErkundenTage             int      `toml:"erkunden_tage"`             // Vorgabe-Zeitraum in Tagen bis zum letzten Datenstand
	ErkundenDimensionen      []string `toml:"erkunden_dimensionen"`      // Bestenlisten in dieser Reihenfolge (Schlüssel aus dem Verzeichnis)
	ListeAnzahl              int      `toml:"liste_anzahl"`              // Werte je Bestenliste, bis „mehr zeigen“
	ListeMax                 int      `toml:"liste_max"`                 // höchstens so viele Werte je Bestenliste
	VerlaufStundenTage       int      `toml:"verlauf_stunden_tage"`      // Verlauf je Stunde bis zu so vielen Tagen, darüber je Tag
	KarteMaxBahnhoefe        int      `toml:"karte_max_bahnhoefe"`       // Bahnhöfe auf der Karte (die mit den meisten Halten)
	OrteAnzahl               int      `toml:"orte_anzahl"`               // Überblick im Expertenmodus: so viele Gemeinden (die mit den meisten Halten) zeigt die Karte
	LinienverlaufRichtungen  int      `toml:"linienverlauf_richtungen"`  // Verspätung entlang der Linie: so viele Richtungen (die mit den meisten Fahrten)
	ZugTage                  int      `toml:"zug_tage"`                  // GET /zug und /linie ohne Zeitraum: so viele Tage bis gestern
	LinienverlaufMinFahrten  int      `toml:"linienverlauf_min_fahrten"` // eine Richtung braucht so viele Fahrten im Zeitraum
	ZusammenhangMinHalte     int      `toml:"zusammenhang_min_halte"`    // Wetter, Ferien und Pünktlichkeit: eine Gruppe braucht so viele Halte
	WocheMinHalte            int      `toml:"woche_min_halte"`           // Muster über die Woche: eine Stunde eines Wochentags braucht so viele Halte
	ZahlenFruehMin           int      `toml:"zahlen_frueh_min"`          // Abdeckung je Quelle: mehr als so viele Minuten zu früh gilt als Ausreißer der Quelle
	ZahlenTage               int      `toml:"zahlen_tage"`               // Sicht „Zahlen“: Verlauf über so viele Tage bis zum gewählten
	ZahlenKlassenMin         []int    `toml:"zahlen_klassen_min"`        // Stufen der Verspätung in Minuten über der Toleranz, aufsteigend
	ZahlenStreckeStufenKm    []int    `toml:"zahlen_strecke_stufen_km"`  // Grenzen der Länge einer Fahrt in km für die Pünktlichkeit nach Länge, aufsteigend
	ZahlenSpitzeMaxMin       int      `toml:"zahlen_spitze_max_min"`     // größte Verspätung des Tages nur bis hierhin; darüber gelten Werte als Fehler der Quelle
	ZahlenDauerStunden       []int    `toml:"zahlen_dauer_stunden"`      // Stufen der Ausfalldauer von Aufzügen und Rolltreppen in Stunden, aufsteigend
	ZahlenBahnhoefe          int      `toml:"zahlen_bahnhoefe"`          // so viele Bahnhöfe mit den meisten Ausfällen nennt die Sicht
	NetzMaxHalte             int      `toml:"netz_max_halte"`            // Halte der Auswahl auf der Karte (/erkunden/netz), die meistbefahrenen
	NetzMaxKanten            int      `toml:"netz_max_kanten"`           // Strecken zwischen Halten der Auswahl auf der Karte
	NetzMaxPlanzeilen        int      `toml:"netz_max_planzeilen"`       // Zeilen der Laufwege aus dem Fahrplan je Abfrage (Halte je Fahrtmuster)
	NetzMaxVerlaeufe         int      `toml:"netz_max_verlaeufe"`        // so viele Verläufe (shapes) liest eine Abfrage für Wege abseits der Gleise, die meistgefahrenen; 0: keine
	NetzNamenTage            int      `toml:"netz_namen_tage"`           // Namen der Linien laut Fahrplan aus den Ankünften so vieler Tage bis zum gewählten („25“ heißt dort „ICE 25“)
	NetzUmwegProzent         int      `toml:"netz_umweg_prozent"`        // Weg über durchfahrene Bahnhöfe höchstens so viel Prozent der Luftlinie, sonst Verlauf oder gerade
	NetzGleisSucheMax        int      `toml:"netz_gleis_suche_max"`      // so viele Bahnhöfe besucht die Suche nach dem Weg über durchfahrene Bahnhöfe höchstens; 0: aus
	NetzGleisStufe           int      `toml:"netz_gleis_stufe"`          // Stufe der Streckendatei für Wege auf Gleisen (0: am feinsten)
	NetzVerlaufToleranzM     int      `toml:"netz_verlauf_toleranz_m"`   // Meter: Wege werden so weit vereinfacht (kleiner: genauer, mehr Daten)
	NetzFahrplan             string   `toml:"netz_fahrplan"`             // Quelle des Fahrplans für die Laufwege (gtfs_fahrt, gtfs_fahrtinhalt, gtfs_haltestelle)
	NetzLaufwegDimensionen   []string `toml:"netz_laufweg_dimensionen"`  // Auswahl in diesen Dimensionen zeigt den ganzen Laufweg, sonst nur die Halte der Auswahl
	PivotDimensionen         []string `toml:"pivot_dimensionen"`         // im Pivot wählbare Dimensionen
	PivotMaxZeilen           int      `toml:"pivot_max_zeilen"`          // vorsummierte Zeilen je Pivot höchstens
	ParallelJeAnfrage        int      `toml:"parallel_je_anfrage"`       // Teilabfragen einer Anfrage nebeneinander
	Warten                   Dauer    `toml:"warten"`                    // so lange auf einen freien Platz warten, sonst „belegt“
	Verdichten               bool     `toml:"verdichten"`                // verdichtete Tabellen je Tag bauen und für /erkunden nutzen
	VerdichtenZusammenfassen float64  `toml:"verdichten_zusammenfassen"` // offenen Tag einer verdichteten Tabelle zusammenfassen, sobald er so viel mal so viele Zeilen hat wie nach dem letzten Mal
	PerspectiveURL           string   `toml:"perspective_url"`           // Adresse der Perspective-Pakete; {paket} wird client, viewer, viewer-datagrid, viewer-charts

	// Darstellung der Anwendung unter / (die Seite liest sie aus /erkunden/verzeichnis, Feld ansicht)
	AnsichtName                    string   `toml:"ansicht_name"`                       // Name der Anwendung in Seitentitel, Quellenangaben, Feeds und Mails
	SeoAdresse                     string   `toml:"seo_adresse"`                        // Hauptadresse der Anwendung ohne / am Ende: Kanon für Suchmaschinen, Links beim Teilen, Sitemap
	SeoTitel                       string   `toml:"seo_titel"`                          // Titel der Startseite nach dem Namen, für Suchmaschinen und Vorschauen
	SeoBeschreibung                string   `toml:"seo_beschreibung"`                   // Beschreibung der Startseite für Suchmaschinen und Vorschauen
	QuellcodeURL                   string   `toml:"quellcode_url"`                      // Adresse des Quellcodes der laufenden Fassung (Link „Quellcode“ in der Kopfzeile, AGPL-3.0 Abschnitt 13)
	SeoMotto                       string   `toml:"seo_motto"`                          // Leitsatz auf Vorschaubildern und in Beschreibungen beim Teilen
	TeilenTextMax                  int      `toml:"teilen_text_max"`                    // eigener Text beim Teilen: höchstens so viele Zeichen
	TeilenMaxLaenge                int      `toml:"teilen_max_laenge"`                  // Teilen-Link: höchstens so viele Zeichen für Ansicht und Text
	SitemapOrte                    int      `toml:"sitemap_orte"`                       // so viele Gemeinden (die mit den meisten Halten am Vortag) nennt die Sitemap als /ort/<Name>; 0: keine
	TeilenBilder                   int      `toml:"teilen_bilder"`                      // so viele Vorschaubilder bleiben im Speicher
	TeilenOrtDimensionen           []string `toml:"teilen_ort_dimensionen"`             // Filter auf diese Dimensionen nennt das Vorschaubild als Ort; die Punktkarte zeigt die Orte ohne sie
	AnsichtGutAb                   int      `toml:"ansicht_gut_ab"`                     // Pünktlichkeit in Prozent, ab der eine Stunde oder ein Bahnhof als „läuft rund“ gilt
	AnsichtMittelAb                int      `toml:"ansicht_mittel_ab"`                  // darunter „schwierig“, zwischen beiden „etwas zäh“
	AnsichtMinHalteStunde          int      `toml:"ansicht_min_halte_stunde"`           // ohne Filter braucht eine Stunde so viele Halte je Tag für eine Aussage
	AnsichtMinHalteAuswahl         int      `toml:"ansicht_min_halte_auswahl"`          // mit Auswahl (Bahnhof, Linie, Verkehrsmittel …) braucht eine Stunde so viele Halte je Tag
	AnsichtStundenVon              int      `toml:"ansicht_stunden_von"`                // „am ruhigsten“ und „am zähesten“ suchen ab dieser Stunde …
	AnsichtStundenBis              int      `toml:"ansicht_stunden_bis"`                // … bis zu dieser Stunde
	AnsichtUmsteigeMuster          string   `toml:"ansicht_umsteige_muster"`            // regulärer Ausdruck: Bahnhöfe, die als Umsteigeknoten für den Puffer-Vorschlag gelten
	AnsichtHeuteAbStunde           int      `toml:"ansicht_heute_ab_stunde"`            // ab dieser Stunde zeigt die Anwendung den laufenden Tag, vorher den Vortag
	AnsichtZahlenTabellen          int      `toml:"ansicht_zahlen_tabellen"`            // Sicht „Zahlen“: so viele Tabellen der Datenbank (die größten) nennt „Woher die Daten kommen“
	AnsichtLadeProtokollAbMs       int      `toml:"ansicht_lade_protokoll_ab_ms"`       // Überblick: das Ladeprotokoll erscheint, wenn das Laden länger dauert als so viele Millisekunden
	AnsichtLadeProtokollNachlaufMs int      `toml:"ansicht_lade_protokoll_nachlauf_ms"` // … und bleibt nach der letzten Antwort noch so lange stehen
	AnsichtLadeFensterAbMs         int      `toml:"ansicht_lade_fenster_ab_ms"`         // alle Sichten: das Ladefenster erscheint, wenn eine Ladung länger dauert als so viele Millisekunden
	AnsichtLadeFensterNachlaufMs   int      `toml:"ansicht_lade_fenster_nachlauf_ms"`   // … und zeigt nach der letzten Antwort noch so lange „Alles geladen“
	AnsichtLadeFensterOhne         []string `toml:"ansicht_lade_fenster_ohne"`          // Pfade, die das Ladefenster nie auslösen (etwa die Suche beim Tippen)
	AnsichtOrteStufen              []string `toml:"ansicht_orte_stufen"`                // Fähnchen der Orte: "Zoom:Anzahl", ab dieser Zoomstufe so viele der größten Orte (nach Halten)
	AnsichtOrteFaehnchenMax        int      `toml:"ansicht_orte_faehnchen_max"`         // höchstens so viele Fähnchen zugleich auf dem Bildschirm
	AnsichtOrteWelleMs             int      `toml:"ansicht_orte_welle_ms"`              // so lange läuft die Welle, mit der die Orte von Nord nach Süd erscheinen (0: ohne)
	AnsichtOrteNeigung             int      `toml:"ansicht_orte_neigung"`               // 3D: Neigung der Karte in Grad
	AnsichtOrteDrehung             int      `toml:"ansicht_orte_drehung"`               // 3D: Drehung der Karte in Grad (negativ: nach links)
	AnsichtOrteSaeuleM             int      `toml:"ansicht_orte_saeule_m"`              // 3D: halbe Breite einer Säule in Metern beim größten Ort; kleinere werden schmaler
	AnsichtOrteHoeheM              int      `toml:"ansicht_orte_hoehe_m"`               // 3D: so viele Meter Säule je Prozentpunkt unpünktlicher Halte
	// Puls der Bahnhöfe im Überblick des Expertenmodus: die Lage um diese Uhrzeit (/karte/lage), ab einem Zoom
	AnsichtPulsAbZoom            int      `toml:"ansicht_puls_ab_zoom"`            // Puls und Fluss erscheinen ab diesem Zoom
	AnsichtPulsZeitraffer        int      `toml:"ansicht_puls_zeitraffer"`         // so viel schneller als die echten Ankünfte pulsiert ein Bahnhof
	AnsichtPulsAuffrischen       Dauer    `toml:"ansicht_puls_auffrischen"`        // so oft holt die Karte die Lage neu, solange sie live ist
	AnsichtPulsKuerzesterTakt    Dauer    `toml:"ansicht_puls_kuerzester_takt"`    // schneller geht kein Ring auf, auch an großen Bahnhöfen
	AnsichtPulsStufen            []int    `toml:"ansicht_puls_stufen"`             // mittlere Verspätung in Minuten: bis zum ersten Wert gut, bis zum zweiten mittel, darüber zäh
	AnsichtPulsTakt              []int    `toml:"ansicht_puls_takt"`               // Fahrten je Abschnitt im Fenster: Grenzen zwischen langsamem, mittlerem und schnellem Fluss
	AnsichtGelaendeKacheln       string   `toml:"ansicht_gelaende_kacheln"`        // 3D: Höhenkacheln mit {z}/{x}/{y}; leer schaltet das Gelände ab
	AnsichtGelaendeKodierung     string   `toml:"ansicht_gelaende_kodierung"`      // terrarium oder mapbox
	AnsichtGelaendeMaxZoom       int      `toml:"ansicht_gelaende_max_zoom"`       // höchster Zoom der Höhenkacheln
	AnsichtGelaendeUeberhoehung  float64  `toml:"ansicht_gelaende_ueberhoehung"`   // Höhen mal diesen Faktor
	AnsichtGelaendeSchummerung   float64  `toml:"ansicht_gelaende_schummerung"`    // Stärke der Schummerung (Licht und Schatten der Hänge)
	AnsichtGelaendeQuelle        string   `toml:"ansicht_gelaende_quelle"`         // Quellenangabe der Höhenkacheln auf der Karte
	AnsichtOrteHinweis           string   `toml:"ansicht_orte_hinweis"`            // 3D: der Knopf pulsiert bis zum ersten Klick; unter diesem Namen merkt sich der Browser den Klick (leer: nie pulsieren)
	AnsichtSucheDimensionen      []string `toml:"ansicht_suche_dimensionen"`       // Suche „Ort, Linie, Verbund“: "Dimension|Überschrift|Vorwort" in dieser Reihenfolge; das Vorwort steht im Satz vor dem Wert („im“, „bei“)
	AnsichtLinienBei             []string `toml:"ansicht_linien_bei"`              // „Alle Linien“ im Überblick erscheint, wenn eine dieser Dimensionen gewählt ist
	AnsichtLinienSeite           int      `toml:"ansicht_linien_seite"`            // Listen im Überblick zeigen zuerst so viele Zeilen, der Rest auf Knopfdruck
	AnsichtAnlagenSeite          int      `toml:"ansicht_anlagen_seite"`           // Liste „Gerade außer Betrieb“ zeigt zuerst so viele Zeilen, der Rest auf Knopfdruck
	AnsichtZahlenLiveMs          int      `toml:"ansicht_zahlen_live_ms"`          // „Zahlen“ holt die Livezahlen so oft (Millisekunden; 0: aus)
	AnsichtZahlenAuffrischenS    int      `toml:"ansicht_zahlen_auffrischen_s"`    // „Zahlen“ lädt alle Abschnitte so oft neu (Sekunden; 0: aus)
	AnsichtListen                []string `toml:"ansicht_listen"`                  // Listen im Überblick: "Dimension|Mehrzahl|Spaltenkopf|bei;bei" (bei: gewählte Dimension oder deutschland)
	AnsichtTafelAuffrischenS     int      `toml:"ansicht_tafel_auffrischen_s"`     // Bahntafel für „jetzt“: so oft in Sekunden neu laden
	AnsichtWaechterZeilen        int      `toml:"ansicht_waechter_zeilen"`         // Aufzug-Wächter: so viele Wechsel zeigt der Hinweis „Seit deinem letzten Besuch“
	AnsichtStreckenMax           int      `toml:"ansicht_strecken_max"`            // „Meine Strecken“: so viele lassen sich im Browser merken
	AnsichtReiseVersuche         int      `toml:"ansicht_reise_versuche"`          // Sicht „Reise“: so oft fragt die Seite nach einem Netzfehler erneut nach dem Stand der Rechnung
	AnsichtReisePauseMs          int      `toml:"ansicht_reise_pause_ms"`          // … mit dieser Pause in Millisekunden dazwischen
	AnsichtReiseProtokollZeilen  int      `toml:"ansicht_reise_protokoll_zeilen"`  // Sicht „Reise“: so viele Zeilen zeigt das Rechenprotokoll während der Rechnung
	AnsichtZahlenFarben          int      `toml:"ansicht_zahlen_farben"`           // so viele der häufigsten Gattungen bekommen in „Was fuhr“ eine eigene Farbe (--verbindung-1 …), die übrigen grau
	AnsichtZahlenTageBeschriftet int      `toml:"ansicht_zahlen_tage_beschriftet"` // bis zu so vielen Tagen trägt „Tag für Tag“ an jeder Säule Wert und Wochentag
	AnsichtLageStunde            int      `toml:"ansicht_lage_stunde"`             // Uhrzeit der Lage, wenn ein vergangener Tag gewählt ist
	AnsichtToleranzen            []int    `toml:"ansicht_toleranzen"`              // wählbare Werte für „pünktlich bis“ in Minuten
	AnsichtZeitraeume            []int    `toml:"ansicht_zeitraeume"`              // Schnellwahl für Zeiträume in Tagen
	AnsichtWiederholen           int      `toml:"ansicht_wiederholen"`             // so oft fragt die Seite nach einer Zeitüberschreitung (502 bis 504) erneut
	AnsichtWiederholenNach       Dauer    `toml:"ansicht_wiederholen_nach"`        // Pause vor dem nächsten Versuch
	AnsichtSucheTreffer          int      `toml:"ansicht_suche_treffer"`           // Vorschläge je Art (Bahnhof, Ort, Linie) in der Suche
	AnsichtSucheVerzug           Dauer    `toml:"ansicht_suche_verzug"`            // nach dem letzten Tastendruck so lange warten, dann suchen
	AnsichtSucheMinZeichen       int      `toml:"ansicht_suche_min_zeichen"`       // die Suche beginnt ab so vielen Zeichen
	AnsichtUrsachenAnzahl        int      `toml:"ansicht_ursachen_anzahl"`         // so viele Gruppen nennt „Warum es hakt“
	AnsichtStreckenAnzahl        int      `toml:"ansicht_strecken_anzahl"`         // so viele Abschnitte nennt „Wo Verspätung entsteht“
	AnsichtMarkenAnzahl          int      `toml:"ansicht_marken_anzahl"`           // so viele Abschnitte tragen auf der Karte ihre Nummer
	AnsichtOrtBahnhoefe          int      `toml:"ansicht_ort_bahnhoefe"`           // die Karte rückt die meistbefahrenen Bahnhöfe des gewählten Orts ins Bild, höchstens so viele
	AnsichtKarteRand             int      `toml:"ansicht_karte_rand"`              // Rand in Pixeln, wenn die Karte einen Ausschnitt einpasst
	AnsichtKarteMaxZoom          int      `toml:"ansicht_karte_max_zoom"`          // höchstens so nah beim Einpassen eines Orts
	AnsichtAbschnittMaxZoom      int      `toml:"ansicht_abschnitt_max_zoom"`      // höchstens so nah beim Einpassen eines Abschnitts
	AnsichtGleisSelten           int      `toml:"ansicht_gleis_selten"`            // wechselt seltener als jeder so vielte Zug das Gleis, heißt es „fast alle am geplanten Gleis“
	AnsichtLinieTage             int      `toml:"ansicht_linie_tage"`              // Rückblick des Linien-Steckbriefs in Tagen bis zum gewählten Tag
	AnsichtLinieWochentage       int      `toml:"ansicht_linie_wochentage"`        // so viele verschiedene Wochentage braucht der Vergleich der Wochentage
	AnsichtLinieBahnhoefe        int      `toml:"ansicht_linie_bahnhoefe"`         // so viele Bahnhöfe nennt der Steckbrief unter „am häufigsten zu spät“
	AnsichtLinieMinHalte         int      `toml:"ansicht_linie_min_halte"`         // eine Stunde, ein Wochentag oder ein Bahnhof zählt im Steckbrief ab so vielen Halten
	AnsichtVerbindungenAnzahl    int      `toml:"ansicht_verbindungen_anzahl"`     // so viele Linien nennt „Verbindungen“ an einem Bahnhof oder Halt, Fernverkehr zuerst
	AnsichtHalteAnzahl           int      `toml:"ansicht_halte_anzahl"`            // so viele Halte nennt die Liste „Halte“ einer Linie, eines Zugs oder Orts
	AnsichtSucheZugMuster        string   `toml:"ansicht_suche_zug_muster"`        // regulärer Ausdruck: passt der Suchtext, sucht die Seite auch Züge; gezeigt werden Züge, deren Name passt
	AnsichtVergleichVorgabe      int      `toml:"ansicht_vergleich_vorgabe"`       // Vergleich in der Lage: der zweite Tag liegt beim Einschalten so viele Tage vor dem gewählten
	AnsichtVergleichAbstaende    []int    `toml:"ansicht_vergleich_abstaende"`     // Schnellwahl für den zweiten Tag in Tagen vor dem gewählten (1 = Vortag, 7 = Vorwoche)
	AnsichtVergleichSchritt      int      `toml:"ansicht_vergleich_schritt"`       // der Schieber zwischen den Tagen rückt je Pfeiltaste so viele Prozent der Kartenbreite
	AnsichtVergleichArt          string   `toml:"ansicht_vergleich_art"`           // Art des Vergleichs beim Einschalten: senkrecht (links/rechts), waagerecht (oben/unten), nebeneinander oder unterschiede
	// Vergleichsart „Unterschiede“: eine Karte mit den Halten, deren Wert sich zwischen den Tagen um mindestens die Schwelle unterscheidet
	AnsichtUnterschiedKennzahl     string  `toml:"ansicht_unterschied_kennzahl"`      // verspaetung (Mittel in min), ausfaelle oder ankuenfte
	AnsichtUnterschiedMessung      string  `toml:"ansicht_unterschied_messung"`       // absolut (in der Einheit der Kennzahl) oder relativ (in Prozent des zweiten Tags)
	AnsichtUnterschiedAbsolut      float64 `toml:"ansicht_unterschied_absolut"`       // Schwelle für „absolut“
	AnsichtUnterschiedRelativ      float64 `toml:"ansicht_unterschied_relativ"`       // Schwelle für „relativ“ in Prozent
	AnsichtUnterschiedRichtung     string  `toml:"ansicht_unterschied_richtung"`      // mehr, weniger oder beide: Halte über, unter oder jenseits der Schwelle
	AnsichtUnterschiedMinAnkuenfte int     `toml:"ansicht_unterschied_min_ankuenfte"` // ein Halt zählt mit so vielen Ankünften an beiden Tagen
	AnsichtUnterschiedBasisMin     float64 `toml:"ansicht_unterschied_basis_min"`     // „relativ“ braucht am zweiten Tag mindestens diesen Wert, sonst wäre jeder Unterschied unendlich groß
	AnsichtUnterschiedListe        int     `toml:"ansicht_unterschied_liste"`         // so viele Halte nennt die Liste der größten Unterschiede
	AnsichtWarnungenAktuell        Dauer   `toml:"ansicht_warnungen_aktuell"`         // NINA kennt nur den aktuellen Stand: eine Karte zeigt die Warnungen, wenn ihr Zeitpunkt höchstens so weit von jetzt liegt

	// Aufzüge und Rolltreppen (/muster/anlagen)
	AnlagenQuellen        []string `toml:"anlagen_quellen"`   // Quellen in anlage und anlage_status, die zählen
	AnlagenAusfall        []string `toml:"anlagen_ausfall"`   // Status, die „außer Betrieb“ bedeuten
	AnlagenBetrieb        []string `toml:"anlagen_betrieb"`   // Status, die „in Betrieb“ bedeuten; alle übrigen gelten als unbekannt
	AnlagenTypen          []string `toml:"anlagen_typen"`     // "TYP|Name|Mehrzahl" je gezeigtem Typ, etwa "ELEVATOR|Aufzug|Aufzüge"
	AnlagenFeedTage       int      `toml:"anlagen_feed_tage"` // Aufzug-Wächter: Wechsel der letzten so vielen Tage
	AnlagenFeedMax        int      `toml:"anlagen_feed_max"`  // höchstens so viele Meldungen im Feed
	AnlagenUmkreis        int      `toml:"anlagen_umkreis"`   // Anlagen in so vielen Metern um einen Bahnhof gehören zu ihm
	AnlagenGruende        []string `toml:"anlagen_gruende"`
	AnlagenVerlaufSchritt Dauer    `toml:"anlagen_verlauf_schritt"` // Verlauf der Ausfälle: so groß ist ein Schritt
	AnlagenVerlaufPunkte  int      `toml:"anlagen_verlauf_punkte"`  // höchstens so viele Punkte im Verlauf; bei mehr wird der Schritt größer
	AnlagenNeuStunden     int      `toml:"anlagen_neu_stunden"`     // „neu ausgefallen“ und „wieder in Betrieb“ zählen die letzten so vielen Stunden
	AnlagenTop            int      `toml:"anlagen_top"`             // Listen der längsten und häufigsten Ausfälle: so viele Zeilen
	AnlagenListeMax       int      `toml:"anlagen_liste_max"`       // Liste der aktuellen Ausfälle: höchstens so viele Zeilen
	AnlagenNetzTage       int      `toml:"anlagen_netz_tage"`       // Bahnhöfe mit Ankünften in den letzten so vielen Tagen zeigen einen Link zur Auswertung
	AnlagenBahnhofMin     int      `toml:"anlagen_bahnhof_min"`     // in der Rangliste „relativ“ stehen nur Bahnhöfe mit mindestens so vielen Anlagen des Typs

	// Gleiswechsel (/muster/gleiswechsel)
	GleiswechselMinHalte int `toml:"gleiswechsel_min_halte"` // Bahnhöfe mit weniger Halten im Zeitraum stehen nicht in der Liste
	GleiswechselAnzahl   int `toml:"gleiswechsel_anzahl"`    // so viele Bahnhöfe nennt die Liste
	GleiswechselUmkreis  int `toml:"gleiswechsel_umkreis"`   // IRIS-Stationen in so vielen Metern um einen Bahnhof gehören zu ihm

	// Leihräder und Roller (/muster/leihfahrzeuge/*)
	LeihRueckblick  Dauer    `toml:"leih_rueckblick"`    // so weit zurück gilt die jüngste Meldung eines Fahrzeugs noch als Bestand
	LeihUmkreis     int      `toml:"leih_umkreis"`       // Fahrzeuge in so vielen Metern um einen Halt oder Bahnhof zählen
	LeihArten       []string `toml:"leih_arten"`         // "Name|Mehrzahl|muster,muster": Anbieter oder Typ enthält ein Muster, erste passende Art gilt
	LeihSonst       string   `toml:"leih_sonst"`         // "Name|Mehrzahl" für Fahrzeuge ohne passendes Muster
	LeihRaster      int      `toml:"leih_raster"`        // so viele Felder über die Breite des Kartenausschnitts
	LeihMaxBreiteKm int      `toml:"leih_max_breite_km"` // breitere Ausschnitte zeigen keine Leihfahrzeuge
	LeihAbZoom      int      `toml:"leih_ab_zoom"`       // die Karte fragt Leihfahrzeuge ab dieser Zoomstufe ab
	LeihStunden     []int    `toml:"leih_stunden"`       // Stunden des Tagesprofils am Bahnhof

	// Wetter in der Lage (/muster/wetter/lage)
	WetterFenster Dauer    `toml:"wetter_fenster"` // Ankünfte in diesem Fenster um den Zeitpunkt zeigen die Warnungen ihrer Gemeinde
	WetterSchwere []string `toml:"wetter_schwere"` // CAP-Schweren, die die Karte zeigt, von leicht nach ernst; die ernsteste gilt je Gemeinde // "Erläuterung der Quelle|Text" für den Grund eines Ausfalls, etwa "under construction|Bauarbeiten"
}

// ZuordnungEintrag zerlegt "Echtzeitquelle|Halte-Quelle|Fahrt-Quelle|Strom". Halte-Quelle nennt die
// GTFS-Quelle mit den Haltestellen der Echtzeit, Fahrt-Quelle die mit ihren Fahrten (leer: keine);
// Strom ist ein Teil der Abruf-Adresse, falls die Fahrt-Quelle mehrere Fahrpläne enthält (leer: alle).
func ZuordnungEintrag(s string) (echtzeit, halte, fahrten, strom string, err error) {
	t := strings.Split(s, "|")
	for len(t) < 4 {
		t = append(t, "")
	}
	if len(t) != 4 || strings.TrimSpace(t[0]) == "" || strings.TrimSpace(t[1]) == "" {
		return "", "", "", "", fmt.Errorf("Eintrag %q braucht die Form \"Echtzeitquelle|Halte-Quelle|Fahrt-Quelle|Strom\", etwa \"vbb_rt|delfi_original_gtfs|regional_gtfs|vbb.de\".", s)
	}
	return strings.TrimSpace(t[0]), strings.TrimSpace(t[1]), strings.TrimSpace(t[2]), strings.TrimSpace(t[3]), nil
}

// TypJeArtEintrag zerlegt "Gleisart|route_type", etwa "funicular|7".
func TypJeArtEintrag(s string) (art string, typ uint16, err error) {
	a, t, ok := strings.Cut(s, "|")
	n, e := strconv.Atoi(strings.TrimSpace(t))
	if !ok || e != nil || strings.TrimSpace(a) == "" || n < 0 || n > 1799 {
		return "", 0, fmt.Errorf("Eintrag %q braucht die Form \"Gleisart|route_type\", etwa \"funicular|7\".", s)
	}
	return strings.TrimSpace(a), uint16(n), nil
}

// VerbundEintrag zerlegt "Kürzel|Name|Kreis;Kreis;…" aus editor.verbuende.
func VerbundEintrag(s string) (kuerzel, name string, kreise []string, err error) {
	teile := strings.Split(s, "|")
	if len(teile) == 3 {
		for _, k := range strings.Split(teile[2], ";") {
			if k = strings.TrimSpace(k); k != "" {
				kreise = append(kreise, k)
			}
		}
	}
	if len(teile) != 3 || strings.TrimSpace(teile[0]) == "" || strings.TrimSpace(teile[1]) == "" || len(kreise) == 0 || strings.ContainsAny(s, "'\\") {
		return "", "", nil, fmt.Errorf("Eintrag %q braucht die Form \"Kürzel|Name|Kreis;Kreis\" ohne Apostroph, etwa \"VVS|Verkehrs- und Tarifverbund Stuttgart|Stadtkreis Stuttgart;Landkreis Esslingen\".", kurz(s))
	}
	return strings.TrimSpace(teile[0]), strings.TrimSpace(teile[1]), kreise, nil
}

// KuerzelEintrag zerlegt "Dimension|Kürzel|Wert;Wert" aus editor.such_kuerzel.
func KuerzelEintrag(s string) (dimension, kuerzel string, werte []string, err error) {
	teile := strings.Split(s, "|")
	if len(teile) == 3 {
		for _, w := range strings.Split(teile[2], ";") {
			if w = strings.TrimSpace(w); w != "" {
				werte = append(werte, w)
			}
		}
	}
	if len(teile) != 3 || strings.TrimSpace(teile[0]) == "" || strings.TrimSpace(teile[1]) == "" || len(werte) == 0 {
		return "", "", nil, fmt.Errorf("Eintrag %q braucht die Form \"Dimension|Kürzel|Wert;Wert\", etwa \"betreiber|BVG|Berliner Verkehrsbetriebe\".", kurz(s))
	}
	return strings.TrimSpace(teile[0]), strings.TrimSpace(teile[1]), werte, nil
}

// ListeEintrag zerlegt "Dimension|Mehrzahl|Spaltenkopf|bei;bei" aus editor.ansicht_listen.
func ListeEintrag(s string) (dimension, mehrzahl, kopf string, bei []string, err error) {
	teile := strings.Split(s, "|")
	if len(teile) == 4 {
		for _, b := range strings.Split(teile[3], ";") {
			if b = strings.TrimSpace(b); b != "" {
				bei = append(bei, b)
			}
		}
	}
	if len(teile) != 4 || strings.TrimSpace(teile[0]) == "" || strings.TrimSpace(teile[1]) == "" || strings.TrimSpace(teile[2]) == "" || len(bei) == 0 {
		return "", "", "", nil, fmt.Errorf("Eintrag %q braucht die Form \"Dimension|Mehrzahl|Spaltenkopf|bei;bei\", etwa \"betreiber|Verkehrsunternehmen|Unternehmen|deutschland;verbund\".", kurz(s))
	}
	return strings.TrimSpace(teile[0]), strings.TrimSpace(teile[1]), strings.TrimSpace(teile[2]), bei, nil
}

// BetreiberName zerlegt "Name im Fahrplan|Anzeigename" aus editor.betreiber_namen.
func BetreiberName(s string) (fahrplan, anzeige string, err error) {
	f, a, ok := strings.Cut(s, "|")
	if !ok || strings.TrimSpace(f) == "" || strings.TrimSpace(a) == "" || strings.ContainsAny(s, "'\\") {
		return "", "", fmt.Errorf("Eintrag %q braucht die Form \"Name im Fahrplan|Anzeigename\" ohne Apostroph, etwa \"Nordwestmecklenburg|nahbus Nordwestmecklenburg\".", s)
	}
	return strings.TrimSpace(f), strings.TrimSpace(a), nil
}

// GemeindeNamen liest editor.gemeinde_namen („Gemeindeschlüssel|Name“); die Form ist beim Laden der Einstellungen geprüft.
func GemeindeNamen(liste []string) map[string]string {
	aus := map[string]string{}
	for _, x := range liste {
		if s, n, ok := strings.Cut(x, "|"); ok {
			aus[strings.TrimSpace(s)] = strings.TrimSpace(n)
		}
	}
	return aus
}

// BetreiberUnbekanntVorsatz beginnt den Betreiber einer Linie, deren Name im Fahrplan kein Unternehmen nennt
// („unbekannt (Bus8)“).
const BetreiberUnbekanntVorsatz = "unbekannt ("

// BetreiberUnbekannt setzt die Muster aus editor.betreiber_unbekannt zu einem zusammen; nil ohne Muster.
func BetreiberUnbekannt(muster []string) (*regexp.Regexp, error) {
	if len(muster) == 0 {
		return nil, nil
	}
	teile := make([]string, len(muster))
	for i, m := range muster {
		if _, err := regexp.Compile(m); err != nil || strings.TrimSpace(m) == "" {
			return nil, fmt.Errorf("Eintrag %q ist kein regulärer Ausdruck, etwa \"Bus|Omnibus\" oder \".*Linienbündel.*\".", kurz(m))
		}
		teile[i] = "(?:" + m + ")"
	}
	return regexp.Compile("(?i)^(?:" + strings.Join(teile, "|") + ")$")
}

func kurz(s string) string {
	if r := []rune(s); len(r) > 80 {
		return string(r[:80]) + "…"
	}
	return s
}

// TageszeitStufe zerlegt "Name|von-bis" (Stunden 0 bis 24; bis kleiner als von heißt über Mitternacht).
func TageszeitStufe(s string) (name string, von, bis int, err error) {
	n, b, ok := strings.Cut(s, "|")
	v, z, ok2 := strings.Cut(b, "-")
	von, e1 := strconv.Atoi(strings.TrimSpace(v))
	bis, e2 := strconv.Atoi(strings.TrimSpace(z))
	if !ok || !ok2 || e1 != nil || e2 != nil || strings.TrimSpace(n) == "" || von < 0 || von > 24 || bis < 0 || bis > 24 || von == bis {
		return "", 0, 0, fmt.Errorf("Eintrag %q braucht die Form \"Name|von-bis\" mit Stunden 0 bis 24, etwa \"Früh|5-7\".", s)
	}
	return strings.TrimSpace(n), von, bis, nil
}

type Auskunft struct {
	Adresse                  string   `toml:"adresse"`                      // Status und API
	OeffentlichAdresse       string   `toml:"oeffentlich_adresse"`          // öffentliche Seiten (Oberfläche und ihre Schnittstellen) ohne /reise, /health, /metrics; leer: aus
	OeffentlichAb            string   `toml:"oeffentlich_ab"`               // ab wann die öffentliche Adresse Verbindungen annimmt: start, bereit (Fahrplan und Tage für jetzt) oder geladen (auch die vorab geladenen Tage)
	OeffentlichCSP           string   `toml:"oeffentlich_csp"`              // Content-Security-Policy der öffentlichen Seiten; Grundkarten und MapLibre müssen erlaubt sein
	OberflaecheOrdner        string   `toml:"oberflaeche_ordner"`           // Ordner mit der gebauten Oberfläche (Inhalt von dist/ aus github.com/oepnvnet/frontend)
	SperrLaender             []string `toml:"sperr_laender"`                // Ländercodes (cn), aus denen die öffentlichen Seiten nicht erreichbar sind; leer: keine Sperre
	SperrQuelleV4            string   `toml:"sperr_quelle_v4"`              // Adresse der IPv4-Netze eines Landes (ein Netz je Zeile), {land} steht für den Code
	SperrQuelleV6            string   `toml:"sperr_quelle_v6"`              // dasselbe für IPv6
	SperrAuffrischen         Dauer    `toml:"sperr_auffrischen"`            // so alt darf eine Liste werden, bevor sie neu geholt wird
	SperrWiederholen         Dauer    `toml:"sperr_wiederholen"`            // Wartezeit nach einem misslungenen Abruf der Liste
	SperrZeitlimit           Dauer    `toml:"sperr_zeitlimit"`              // Zeitlimit eines Abrufs der Liste
	SperrMaxMB               int      `toml:"sperr_max_mb"`                 // größte erlaubte Liste in MB
	SperrOrdner              string   `toml:"sperr_ordner"`                 // Zwischenspeicher der Listen, damit die Sperre nach einem Neustart sofort gilt; leer: nur Arbeitsspeicher
	SperrAusnahmen           []string `toml:"sperr_ausnahmen"`              // Netze und Adressen, die nie gesperrt werden
	SperrIPKopf              string   `toml:"sperr_ip_kopf"`                // Kopfzeile, in der der Proxy die Adresse des Besuchers setzt; leer: Adresse der Verbindung
	SperrText                string   `toml:"sperr_text"`                   // Antwort an gesperrte Besucher, {land} steht für den Ländercode
	FahrplanQuelle           string   `toml:"fahrplan_quelle"`              // GTFS-Quelle für das Soll
	FahrplanStand            string   `toml:"fahrplan_stand"`               // JJJJ-MM-TT: rechnet mit dem Fahrplan, der an diesem Tag galt (Neuaufbau alter Fakten); leer: mit dem neuesten
	IRISGattungen            []string `toml:"iris_gattungen"`               // IRIS-Gattungen, die Liniennamen aus Ziffern vorangestellt werden (etwa ICE vor „62“)
	IRISGattungenTage        int      `toml:"iris_gattungen_tage"`          // IRIS-Fahrpläne so vieler Tage zurück lesen
	SollzeitenErsatz         []string `toml:"sollzeiten_ersatz"`            // GTFS-Quellen, aus denen fehlende Sollzeiten übernommen werden
	SollzeitenToleranz       Dauer    `toml:"sollzeiten_toleranz"`          // Startzeit der Ersatzfahrt darf so weit abweichen
	DoppelteFahrtenMeter     int      `toml:"doppelte_fahrten_meter"`       // dieselbe Fahrt unter zwei Unternehmen zählt einmal, wenn ihre Halte höchstens so weit auseinander liegen (0: alle zählen)
	BahnhofUmkreis           int      `toml:"bahnhof_umkreis"`              // Halte wie „Köln Dom/Hbf“ gehören zum Bahnhof, wenn sie höchstens so viele Meter entfernt sind (0: eigene Halte)
	SollzeitSpaetesterBeginn Dauer    `toml:"sollzeit_spaetester_beginn"`   // Fahrten, die laut Soll erst so lange nach Beginn ihres Betriebstags abfahren, sind ein Fehler und zählen nicht (0: alle zählen)
	SollzeitenAnteil         int      `toml:"sollzeiten_anteil"`            // Prozent der Halte, die in der Ersatzfahrt gefunden werden müssen
	SollzeitenMindesthalte   int      `toml:"sollzeiten_mindesthalte"`      // Fahrten mit so vielen Halten und überall derselben Soll-Zeit gelten als ohne Sollzeiten (0: aus)
	EchtzeitVorrang          []string `toml:"echtzeit_vorrang"`             // GTFS-RT-Quellen in Rangfolge; je Fahrt gilt die erste Quelle mit Daten, iris_echtzeit ergänzt sie
	IRISEchtzeit             string   `toml:"iris_echtzeit"`                // Quelle in echtzeit_vorrang, die als IRIS gilt (Ist-Zeiten der DB über Zugnummer und Soll-Minute); leer: aus
	IRISEchtzeitKategorien   []string `toml:"iris_echtzeit_kategorien"`     // IRIS-Gattungen, deren Meldungen zählen (leer: alle)
	IRISEchtzeitKlassen      []string `toml:"iris_echtzeit_klassen"`        // Verkehrsklassen der Fahrten, die Ist-Zeiten aus IRIS bekommen können
	EchtzeitZuordnung        []string `toml:"echtzeit_zuordnung"`           // "Echtzeitquelle|Halte-Quelle|Fahrt-Quelle|Strom": fremde Echtzeit über Halte und Zeiten zuordnen
	ZuordnungUmkreis         int      `toml:"zuordnung_umkreis"`            // Meter: fremder Halt und Halt im Fahrplan mit ähnlichem Namen
	ZuordnungUmkreisNamen    int      `toml:"zuordnung_umkreis_ohne_namen"` // Meter: fremder Halt und Halt im Fahrplan ohne Namensähnlichkeit
	ZuordnungNamensanteil    int      `toml:"zuordnung_namensanteil"`       // Prozent der Wörter des kürzeren Namens, die im anderen vorkommen müssen
	ZuordnungToleranz        Dauer    `toml:"zuordnung_toleranz"`           // Soll-Zeiten fremder Fahrten und des Fahrplans dürfen so weit abweichen
	ZuordnungFrueh           Dauer    `toml:"zuordnung_frueh"`              // Prognose ohne Soll: so weit vor dem Soll noch zulässig
	ZuordnungSpaet           Dauer    `toml:"zuordnung_spaet"`              // Prognose ohne Soll: so weit nach dem Soll noch zulässig
	ZuordnungDrift           Dauer    `toml:"zuordnung_drift"`              // Prognose ohne Soll: Verspätung darf sich zwischen zwei Halten so weit ändern
	ZuordnungAbstand         Dauer    `toml:"zuordnung_abstand"`            // Gleichstand mehrerer Fahrten: die kleinste Abweichung gewinnt, wenn die nächste um so viel größer ist
	ZuordnungPruefhalte      int      `toml:"zuordnung_pruefhalte"`         // so viele Halte einer fremden Fahrt prüft die Zuordnung
	ZuordnungMindesthalte    int      `toml:"zuordnung_mindesthalte"`       // so viele geprüfte Halte müssen passen
	ZuordnungStapel          int      `toml:"zuordnung_stapel"`             // Halte oder Fahrten je Abfrage beim Nachladen fremder Fahrpläne
	ZuordnungFassung         Dauer    `toml:"zuordnung_fassung"`            // Fahrplanfassung fremder Quellen: es gilt die neueste, die so lange nach Beginn des Betriebstags vorlag (gtfs.de vergibt IDs mit jeder Fassung neu)
	ZuordnungKerne           int      `toml:"zuordnung_kerne"`              // so viele Kerne ordnen Echtzeit fremder Quellen zu
	SpeicherZurueckgeben     bool     `toml:"speicher_zurueckgeben"`        // nach dem Laden von Fahrplan oder Tag freien Speicher gleich dem System zurückgeben
	ZuordnungMaxOffen        int      `toml:"zuordnung_max_offen"`          // Echtzeitzeilen noch nicht zugeordneter Fahrten, die je Quelle und Tag warten
	Zeitzone                 string   `toml:"zeitzone"`                     // Ortszeit des Fahrplans
	TageImSpeicher           int      `toml:"tage_im_speicher"`             // Betriebstage mit Echtzeit im Speicher
	EchtzeitAbrufRaster      Dauer    `toml:"echtzeit_abruf_raster"`        // Abrufzeit einer Echtzeitangabe im Speicher auf diese Schritte gerundet (8 statt 12 Byte je Angabe); 65535 Schritte müssen bis zum Ende der längsten Fernbusse reichen
	EchtzeitMaxAenderungen   int64    `toml:"echtzeit_max_aenderungen"`     // Änderungen aller Tage im Speicher zusammen; ältere Tage weichen
	TagLadenZeitlimit        Dauer    `toml:"tag_laden_zeitlimit"`          // Laden der Echtzeit eines Tages bricht nach so langer Zeit ab; endet die Anfrage früher, lädt der Tag trotzdem fertig
	Nachladen                Dauer    `toml:"nachladen"`                    // Abstand für neue Echtzeit und neue Fahrplanversionen
	EchtzeitGanzTakt         Dauer    `toml:"echtzeit_ganz_takt"`           // so oft lädt ein offener Tag am Stück neu, damit nichts fehlt, was später mit älterer Zeit kam
	EchtzeitAbschlussFrist   Dauer    `toml:"echtzeit_abschluss_frist"`     // kam bei jedem Laden eines Tages so lange nach seinem Ende noch etwas an oder scheiterte es, schließt er mit dem, was er hat
	EchtzeitVeraltetNach     Dauer    `toml:"echtzeit_veraltet_nach"`       // /health und /bereit nennen einen offenen Tag, dessen Echtzeit so lange nicht nachlädt
	Suchfenster              Dauer    `toml:"suchfenster"`                  // erstes Fenster der Verbindungssuche
	MaxReisedauer            Dauer    `toml:"max_reisedauer"`               // längste betrachtete Reise
	VerspaetungPuffer        Dauer    `toml:"verspaetung_puffer"`           // Fahrten so weit außerhalb des Fensters (Soll) gelten noch als möglich
	UmstiegHalt              Dauer    `toml:"umstieg_halt"`                 // Mindestumstieg am selben Halt
	UmstiegStation           Dauer    `toml:"umstieg_station"`              // Mindestumstieg zwischen Halten einer Station
	FusswegRadius            int      `toml:"fussweg_radius"`               // Meter, Fußwege zwischen Halten
	Umwegfaktor              int      `toml:"umwegfaktor"`                  // Prozent auf die Luftlinie
	Gehgeschwindigkeit       int      `toml:"gehgeschwindigkeit"`           // Meter je Minute
	ReiseZeitenRasterMin     int      `toml:"reise_zeiten_raster_min"`      // „Wann fahre ich am besten los?“: Abstand der Abfahrtszeiten in Minuten
	ReiseZeitenVonStunde     int      `toml:"reise_zeiten_von_stunde"`      // Vorgabe des Zeitfensters: erste Abfahrt ab dieser Stunde …
	ReiseZeitenBisStunde     int      `toml:"reise_zeiten_bis_stunde"`      // … letzte vor dieser Stunde
	ReiseZeitenSpanne        Dauer    `toml:"reise_zeiten_spanne"`          // so lange nach der letzten Abfahrt eines Blocks reichen die Verbindungen; längere Reisen gelten als nicht gefunden
	ReiseZeitenBlock         Dauer    `toml:"reise_zeiten_block"`           // Abfahrtszeiten in diesem Abstand teilen sich die gebauten Verbindungen (größer: schneller, mehr Speicher)
	ReiseZeitenMaxTage       int      `toml:"reise_zeiten_max_tage"`        // höchstens so viele abgeschlossene Tage, die jüngsten
	ReiseZeitenMinTage       int      `toml:"reise_zeiten_min_tage"`        // unter so vielen Tagen weist die Antwort auf die schmale Grundlage hin
	ReiseZeitenGleichzeitig  int      `toml:"reise_zeiten_gleichzeitig"`    // so viele Tage rechnen gleichzeitig, über alle Anfragen
	ReiseGleichzeitig        int      `toml:"reise_einzeln_gleichzeitig"`   // so viele einzelne Reisen (/reise/einzeln) rechnen gleichzeitig; weitere warten
	ReiseZeitenStand         int      `toml:"reise_zeiten_stand"`           // Stand der Rechenweise; erhöhen, wenn sich Suche oder Reisender ändern: gespeicherte Ergebnisse älterer Stände gelten nicht mehr
	ReiseZeitenAufbewahrung  Dauer    `toml:"reise_zeiten_aufbewahrung"`    // gespeicherte Reisezeiten und gefragte Strecken bleiben so lange; nachts ergänzt werden nur Strecken, die in dieser Zeit gefragt wurden
	ReiseZeitenNachtStunde   int      `toml:"reise_zeiten_nacht_stunde"`    // zu dieser Stunde (Ortszeit) ergänzt die Auskunft gefragte Strecken um neue Tage und räumt ab; -1 schaltet das ab
	ReiseZeitenSpeicher      int      `toml:"reise_zeiten_speicher"`        // so viele Ergebnisse (Paar × Tag) hält der Zwischenspeicher
	CacheLaufend             Dauer    `toml:"cache_laufend"`                // Antworten mit Daten von heute: so lange dürfen Browser und Proxy sie wiederverwenden (max-age)
	CacheLaufendVeraltet     Dauer    `toml:"cache_laufend_veraltet"`       // … und danach so lange veraltet ausliefern, während sie neu fragen (stale-while-revalidate)
	CacheAbgeschlossen       Dauer    `toml:"cache_abgeschlossen"`          // Antworten nur über abgeschlossene Tage (max-age)
	CacheAbgeschlossenAlt    Dauer    `toml:"cache_abgeschlossen_veraltet"` // … veraltet ausliefern, während sie neu fragen
	AntwortenGepacktMB       int      `toml:"antworten_gepackt_mb"`         // gepackte Antworten mit festem ETag im Speicher (MB); 0: jedes Mal packen
	ReiseEinzelnSpeicherMB   int      `toml:"reise_einzeln_speicher_mb"`    // Antworten von /reise/einzeln über abgeschlossene Tage, höchstens so viele MB; 0: aus
	ReiseZeitenAuftraege     int      `toml:"reise_zeiten_auftraege"`       // so viele verschiedene Rechnungen laufen höchstens zugleich; gleiche Anfragen teilen sich eine
	ReiseZeitenFrist         Dauer    `toml:"reise_zeiten_frist"`           // eine Rechnung endet spätestens nach dieser Zeit
	ReiseZeitenVerlassen     Dauer    `toml:"reise_zeiten_verlassen"`       // fragt so lange niemand mehr nach einer laufenden Rechnung, endet sie; 0: sie rechnet zu Ende
	ReiseZeitenNachlauf      Dauer    `toml:"reise_zeiten_nachlauf"`        // so lange bleibt eine fertige Rechnung abrufbar, etwa nach einem Abbruch der Verbindung
	ReiseZeitenAbschnitt     Dauer    `toml:"reise_zeiten_abschnitt"`       // so lange dauert eine Antwort mit Fortschritt höchstens; danach fragt die Seite weiter
	PrognoseStufenMin        []int    `toml:"prognose_stufen_min"`          // Güte der Prognosen: so viele Minuten vor der tatsächlichen Ankunft wird die Vorhersage geprüft
	PrognoseStichprobe       int      `toml:"prognose_stichprobe"`          // so viele Fahrten mit Echtzeit je Tag, gleichmäßig verteilt
	PrognoseMinHalte         int      `toml:"prognose_min_halte"`           // eine Quelle oder Verkehrsklasse braucht so viele Halte für die Liste
	AnschlussUmstieg         Dauer    `toml:"anschluss_umstieg"`            // Anschlusssicherheit: so viel Zeit braucht ein Umstieg; geplant und tatsächlich muss mindestens so viel bleiben
	AnschlussFenster         Dauer    `toml:"anschluss_fenster"`            // höchstens so viel geplante Umstiegszeit gilt als Anschluss
	AnschlussVerkehr         []string `toml:"anschluss_verkehr"`            // Verkehrsklassen, die zählen (zug, sbahn, stadtbahn, bus, faehre, sonst)
	AnschlussMindestzahl     int      `toml:"anschluss_mindestzahl"`        // ein Linienpaar braucht so viele Umstiege für die Liste der unsichersten
	AnschlussPaare           int      `toml:"anschluss_paare"`              // so viele Linienpaare je Liste
	AnschlussMaxTage         int      `toml:"anschluss_max_tage"`           // höchstens so viele Tage (die jüngsten des Zeitraums)
	TafelZeilen              int      `toml:"tafel_zeilen"`                 // Bahntafel: so viele Züge je Seite
	TafelRueckschau          Dauer    `toml:"tafel_rueckschau"`             // Züge mit Soll so lange vor dem Zeitpunkt kommen in Frage (verspätete stehen noch auf der Tafel)
	TafelFenster             Dauer    `toml:"tafel_fenster"`                // so weit nach dem Zeitpunkt sucht die Tafel
	TafelNachlauf            Dauer    `toml:"tafel_nachlauf"`               // ein Zug verschwindet so lange nach seiner (Ist-)Zeit; vergangene Zeitpunkte davor zeigen, was geschah
	TafelUeber               int      `toml:"tafel_ueber"`                  // so viele nächste bzw. vorige Halte nennt eine Zeile („über …“)
	KorridorFaktor           float64  `toml:"korridor_faktor"`              // Suche nur über Fahrten mit einem Halt h, für den Weg Start→h→Ziel höchstens Faktor × Luftlinie plus korridor_rand_m ist; 0 schaltet ab
	KorridorRand             int      `toml:"korridor_rand_m"`              // Rand des Korridors in Metern, trägt kurze Reisen und Umwege am Anfang und Ende
	ZugangRadius             int      `toml:"zugang_radius"`                // Meter um Start und Ziel
	ZugangMax                int      `toml:"zugang_max"`                   // höchstens so viele Halte um Start und Ziel
	MaxNeuplanungen          int      `toml:"max_neuplanungen"`             // Neuplanungen des realistischen Reisenden
	PhotonLaender            []string `toml:"photon_laender"`               // Adresssuche ohne Hausnummer oder Komma: nur Treffer in diesen Ländern (Ländercode); leer: überall
	PhotonURL                string   `toml:"photon_url"`                   // Geokodierung
	StoerungsWoerter         []string `toml:"stoerungs_woerter"`            // Meldungen mit diesen Wörtern im Titel gelten als Störung
	PhotonParameter          string   `toml:"photon_parameter"`             // feste Zusätze der Anfrage (Sprache, Suchbereich, Trefferzahl)
	GeoZeitlimit             Dauer    `toml:"geo_zeitlimit"`
	KarteFenster             Dauer    `toml:"karte_fenster"`              // Zeitfenster um den gewählten Zeitpunkt
	KarteAbspielenSchritt    Dauer    `toml:"karte_abspielen_schritt"`    // Abspielen rückt die Zeit je Takt so weit vor
	KarteAbspielenTakt       Dauer    `toml:"karte_abspielen_takt"`       // Abstand zweier Schritte beim Abspielen
	KarteMaxObjekte          int      `toml:"karte_max_objekte"`          // höchstens so viele Bahnhöfe und Abschnitte je Antwort
	KarteZwischenspeicherMB  int      `toml:"karte_zwischenspeicher_mb"`  // berechnete Kartenlagen (Minute, Wissen, Verkehr) höchstens so viele MB im Speicher; 0: aus
	KarteRechenkerne         int      `toml:"karte_rechenkerne"`          // so viele Kerne rechnen eine Kartenlage parallel
	KarteRandProzent         int      `toml:"karte_rand_prozent"`         // die Seite lädt so viel Prozent des Ausschnitts je Seite als Rand mit und fragt beim Verschieben erst danach neu
	VorladenTage             int      `toml:"vorladen_tage"`              // danach so viele jüngste abgeschlossene Tage laden, solange Platz im Speicher ist (Reise, Bahntafel); 0: keine
	TagDateien               string   `toml:"tag_dateien"`                // Verzeichnis für die Echtzeit abgeschlossener Tage; nach einem Neustart liest die Auskunft sie von dort statt aus ClickHouse. Leer: aus
	TagDateienTage           int      `toml:"tag_dateien_tage"`           // Dateien von Tagen, die so viele Tage zurückliegen, werden gelöscht
	TagDateienStand          int      `toml:"tag_dateien_stand"`          // Stand des Inhalts; erhöhen, wenn sich das Laden der Echtzeit ändert: ältere Dateien gelten dann nicht mehr
	TagDateienKompression    string   `toml:"tag_dateien_kompression"`    // zstd-Stufe: aus, schnell, standard, besser
	TagDateienMaxAbweichend  int      `toml:"tag_dateien_max_abweichend"` // so viele Fahrten mit geänderten Sollzeiten verliert ein Tag aus der Datei höchstens ihre Echtzeit; darüber kommt er aus ClickHouse
	Vorladen                 bool     `toml:"vorladen"`                   // Echtzeit des laufenden Tags schon beim Start laden
	StartseiteTakt           Dauer    `toml:"startseite_takt"`            // Zahlen der Startseite höchstens so oft neu berechnen
	LiveTakt                 Dauer    `toml:"live_takt"`                  // Livezahlen („Zahlen“: Datenpunkte je Sekunde) höchstens so oft messen
	LiveFenster              Dauer    `toml:"live_fenster"`               // die Rate je Sekunde gilt für die Messungen dieses Zeitraums
	LiveRuhe                 Dauer    `toml:"live_ruhe"`                  // nach der letzten Anfrage misst der Takt noch so lange; danach nur einmal je live_fenster
	DatenstandTakt           Dauer    `toml:"datenstand_takt"`            // so oft den Datenstand je Quelle aus ClickHouse lesen (Metrik fahrtenschreiber_daten_stand_sekunden); 0: aus
	StartseiteTage           int      `toml:"startseite_tage"`            // so viele Betriebstage zeigt die Startseite
	StartseiteToleranz       Dauer    `toml:"startseite_toleranz"`        // pünktlich bis zu dieser Verspätung (Startseite)
	Gattungen                []string `toml:"gattungen"`                  // "Gattung|Bereich|Verkehrsarten|Muster" für Startseite und Editor; die erste passende Regel gilt
	KarteStile               []string `toml:"karte_stile"`                // Grundkarten zur Auswahl als "Name|Stil-URL", die erste ist die Vorgabe
	KarteStilDunkel          string   `toml:"karte_stil_dunkel"`          // Name der Grundkarte für den Dunkelmodus, leer: wie hell
	KarteSprache             string   `toml:"karte_sprache"`              // Sprache der Ortsnamen auf OpenStreetMap-Grundkarten (Kürzel wie de), leer: Landessprache
	KarteOrtsnamen           []string `toml:"karte_ortsnamen"`            // Quell-Ebenen (source-layer) der Grundkarten mit Ortsnamen: liegen über den Daten und sind kräftiger gesetzt
	KarteBibliothek          string   `toml:"karte_bibliothek"`           // Adresse von MapLibre GL (ohne .js/.css)
	KarteBahnBisZoom         int      `toml:"karte_bahn_bis_zoom"`        // bis zu dieser Zoomstufe zeigt die Karte nur Züge
	KarteStreckeKlassen      []string `toml:"karte_strecke_klassen"`      // Abschnitte dieser Verkehrsklassen folgen den Bahnhöfen auf dem Weg
	KarteStreckeAb           int      `toml:"karte_strecke_ab"`           // Meter: kürzere Abschnitte bleiben gerade
	KarteStreckeUmweg        int      `toml:"karte_strecke_umweg"`        // Prozent der Luftlinie, die der Weg über Bahnhöfe höchstens lang sein darf
	KarteStreckenBisZoom     int      `toml:"karte_strecken_bis_zoom"`    // bis zu dieser Zoomstufe zeigt „automatisch“ Strecken statt einzelner Verbindungen
	KarteHaltMaxFahrten      int      `toml:"karte_halt_max_fahrten"`     // höchstens so viele Fahrten in der Liste eines Bahnhofs
	KarteStreckenDatei       string   `toml:"karte_strecken_datei"`       // Streckendatei des Dienstes gleise (ODbL); leer: Abschnitte folgen den Bahnhöfen
	KarteStrassenDatei       string   `toml:"karte_strassen_datei"`       // Streckendatei des Dienstes strassen (Busse auf Straßen, ODbL); leer: ohne
	KarteGleiseAbZoom        []int    `toml:"karte_gleise_ab_zoom"`       // je Stufe der Streckendatei die kleinste Zoomstufe, fein zuerst; darunter die gröbste
	KarteGleisePruefen       Dauer    `toml:"karte_gleise_pruefen"`       // so oft prüfen, ob die Streckendatei neu ist
	KarteFahrzeugeTakt       Dauer    `toml:"karte_fahrzeuge_takt"`       // Fahrzeugkarte: so oft entsteht ein neuer Stand aller fahrenden Fahrzeuge, an der Uhr ausgerichtet
	KarteFahrzeugeStufen     []string `toml:"karte_fahrzeuge_stufen"`     // Fahrzeugkarte: "ab_zoom|kachel_zoom|klassen" je Stufe, aufsteigend; andere Klassen kommen als Zahl je Zelle
	KarteFahrzeugeRuhe       Dauer    `toml:"karte_fahrzeuge_ruhe"`       // Fahrzeugkarte: so lange nach der letzten Anfrage rechnet die Auskunft Stände im Voraus
	KarteStehtAb             Dauer    `toml:"karte_steht_ab"`             // Fahrzeugkarte: Kommt zwischen zwei Halten mindestens so viel Verspätung dazu, stand der Zug so lange, statt den ganzen Abschnitt langsamer zu fahren; 0: aus
	KarteSucheAnzahl         int      `toml:"karte_suche_anzahl"`         // Suche der Karte: so viele Halte und so viele Linien höchstens
	KarteFahrzeugeMB         int      `toml:"karte_fahrzeuge_mb"`         // Fahrzeugkarte: Stände vergangener Zeitpunkte und fertige Kacheln höchstens so viele MB
	LinienOhneGleis          bool     `toml:"linien_ohne_gleis"`          // Linien aus linien_ohne_gleis der Streckendatei mit neuem Typ führen (etwa Busse statt Straßenbahn)
	KarteLadeLeisteAb        Dauer    `toml:"karte_lade_leiste_ab"`       // Ladeleiste oben erst nach dieser Wartezeit, kurze Anfragen flackern so nicht
	KarteLadeHinweisAb       Dauer    `toml:"karte_lade_hinweis_ab"`      // ab dieser Wartezeit erklärt ein Hinweis über der Karte, was gerade lädt
	NinaURL                  string   `toml:"nina_url"`                   // Warn-App NINA (bund.dev)
	NinaQuellen              []string `toml:"nina_quellen"`               // mowas, dwd, lhp, police
	NinaAbstand              Dauer    `toml:"nina_abstand"`               // Warnungen höchstens so oft neu holen
	NinaMax                  int      `toml:"nina_max"`                   // höchstens so viele Warnflächen
	BaustellenDienste        []string `toml:"baustellen_dienste"`         // Dienste der Autobahn-API für die Ebene Baustellen
	BaustellenLinienAb       int      `toml:"baustellen_linien_ab_zoom"`  // ab dieser Zoomstufe Baustellen als Linie, darunter als Punkt
}

type ClickHouse struct {
	Adresse   string `toml:"adresse"`
	Datenbank string `toml:"datenbank"`
	Benutzer  string `toml:"benutzer"`
	Zeitlimit Dauer  `toml:"zeitlimit"`
}

type Verarbeiter struct {
	Buendelgroesse int    `toml:"buendelgroesse"`
	BuendelAbstand Dauer  `toml:"buendel_abstand"`
	Warten         Dauer  `toml:"warten"`
	Zeitzone       string `toml:"zeitzone"`
	GrossAb        int64  `toml:"gross_ab"` // ab dieser Größe verarbeitet immer nur eine Quelle gleichzeitig
	// Nach einem Neustart merkt sich der Verarbeiter je Strom die letzte übersprungene Antwort, um die
	// Änderungserkennung aufzuwärmen. Erreichen die gemerkten Antworten diese Größe, werden sie sofort
	// eingespielt und freigegeben.
	AufwaermenPuffer int64  `toml:"aufwaermen_puffer"`
	Adresse          string `toml:"adresse"`
	Profil           bool   `toml:"profil"` // /debug/pprof/ auf der Statusadresse, zur Fehlersuche
	// WeitereRohspeicher: weitere Wurzeln eines Rohspeichers, nur lesend. Eine Quelle, deren Ordner unter
	// rohspeicher.pfad fehlt, liest der Verarbeiter aus der ersten Wurzel dieser Liste, die ihn hat (zweiter Stapel:
	// Wiedergabe des laufenden Rohspeichers und eigene Quellen nebeneinander).
	WeitereRohspeicher []string `toml:"weitere_rohspeicher"`
	// GedaechtnisPfad: Ordner, in den der Verarbeiter je Quelle die Änderungserkennung sichert (leer: aus). Nach einem
	// Neustart schreibt er dann nichts, was sich nicht geändert hat; ohne Ordner wärmt er nur mit der letzten Antwort
	// je Strom auf. GedaechtnisAbstand: so oft je Quelle sichern.
	GedaechtnisPfad    string `toml:"gedaechtnis_pfad"`
	GedaechtnisAbstand Dauer  `toml:"gedaechtnis_abstand"`
	// GedaechtnisDaten: höchstens so viel aufgezeichnete Zeit liegt zwischen zwei Sicherungen einer Quelle; so viel spielt
	// ein Neustart höchstens nach. Beim Aufholen verarbeitet der Verarbeiter eine Stunde Aufzeichnung in einer Minute.
	GedaechtnisDaten Dauer `toml:"gedaechtnis_daten"`
	// OhneFortschritt: /health meldet eine Quelle als gestört, wenn sie so lange bei vorhandenem Rückstand nichts gesichert hat.
	OhneFortschritt Dauer `toml:"ohne_fortschritt"`
}

type Rohspeicher struct {
	Pfad             string `toml:"pfad"`
	WoerterbuchPfad  string `toml:"woerterbuch_pfad"`
	VollstandAbstand Dauer  `toml:"vollstand_abstand"`
	ZstdStufe        int    `toml:"zstd_stufe"`

	NachverdichtenStufe   int    `toml:"nachverdichten_stufe"`
	NachverdichtenUhrzeit string `toml:"nachverdichten_uhrzeit"`
	// Nachverdichten nur, wenn eine Probe des Segments mindestens so viel Prozent spart; sonst bleibt es, wie es ist
	NachverdichtenMindestensProzent int   `toml:"nachverdichten_mindestens_prozent"`
	NachverdichtenProbeMiB          int   `toml:"nachverdichten_probe_mib"` // Größe der Probe je Segment
	NachtlaufHoechstens             Dauer `toml:"nachtlauf_hoechstens"`     // der nächtliche Lauf endet spätestens nach dieser Zeit (0: ohne Grenze)
	// Antworten mit gleichem Inhalt wie die zuletzt gespeicherte des Stroms als „unverändert“ ablegen
	GleicheInhalteEinmal bool   `toml:"gleiche_inhalte_einmal"`
	ZustandPfad          string `toml:"zustand_pfad"`
	ZustandSichern       Dauer  `toml:"zustand_sichern"`
	ZustandBehalten      Dauer  `toml:"zustand_behalten"` // Einträge der Zustandsdatei ohne Abruf in dieser Zeit fallen heraus

	// Inhaltsgleiche Ablage von ZIP-Antworten (Quellen mit inhalt_abgleich), nachts zusammen mit dem Nachverdichten
	InhaltNachTagen     int    `toml:"inhalt_nach_tagen"`     // Segmente ab diesem Alter in Tagen umwandeln (mindestens 2: der Folgetag ist dann vollständig)
	InhaltVollstandTage int    `toml:"inhalt_vollstand_tage"` // an jedem n-ten Tag die letzte Fassung je Strom vollständig; begrenzt die Kette beim Lesen
	InhaltFensterMiB    int    `toml:"inhalt_fenster_mib"`    // zstd-Fenster in MiB; jede Stufe der Kette braucht beim Lesen bis zu zwei davon
	InhaltZipStufe      int    `toml:"inhalt_zip_stufe"`      // deflate-Stufe des wiederhergestellten ZIP (0 = ungepackt)
	InhaltMaxKette      int    `toml:"inhalt_max_kette"`      // Schutz: so viele Fassungen hintereinander höchstens auflösen
	InhaltArbeitPfad    string `toml:"inhalt_arbeit_pfad"`    // Zwischendateien beim Umwandeln (nie /tmp: dort liegt der Arbeitsspeicher)

	// Antwort-Abgleich großer Echtzeit-Antworten (Quellen mit antwort_abgleich), nachts vor dem Nachverdichten
	AntwortProgramm   string `toml:"antwort_programm"`    // zstd-Programm, das den Unterschied zur vorigen Antwort packt (--patch-from)
	AntwortStufe      int    `toml:"antwort_stufe"`       // zstd-Stufe des Unterschieds
	AntwortArbeitPfad string `toml:"antwort_arbeit_pfad"` // je Strom die vorige und die aktuelle Antwort als Datei; am besten im Arbeitsspeicher (tmpfs)
	AntwortFensterMiB int    `toml:"antwort_fenster_mib"` // größtes zstd-Fenster beim Lesen; muss die vorige plus die aktuelle Antwort fassen
}

type Abruf struct {
	Zeitlimit         Dauer  `toml:"zeitlimit"`
	MaxAntwortGroesse int64  `toml:"max_antwort_groesse"` // für Quellen ohne eigene Grenze
	Nutzeragent       string `toml:"nutzeragent"`
}

type Status struct {
	Adresse               string `toml:"adresse"`
	GesundNachIntervallen int    `toml:"gesund_nach_intervallen"`
	KopfFrist             Dauer  `toml:"kopf_frist"`
	Abschaltfrist         Dauer  `toml:"abschaltfrist"`
	Profil                bool   `toml:"profil"` // /debug/pprof/ auf der Statusadresse des Sammlers, zur Fehlersuche
}

type Speicher struct {
	Warnschwelle int   `toml:"warnschwelle"`
	Notschwelle  int   `toml:"notschwelle"`
	Pruefabstand Dauer `toml:"pruefabstand"`
}

type Benachrichtigung struct {
	Ziele           []string `toml:"ziele"`
	SMTPServer      string   `toml:"smtp_server"`
	SMTPAbsender    string   `toml:"smtp_absender"`
	Wiederholsperre Dauer    `toml:"wiederholsperre"`
	// Warnung bei Ausfall einer Quelle: die Auskunft meldet, wenn eine dieser Quellen länger als StillstandNach
	// nichts Neues abgelegt hat, und noch einmal, sobald wieder Daten kommen (leer: aus)
	StillstandQuellen []string `toml:"stillstand_quellen"`
	StillstandNach    Dauer    `toml:"stillstand_nach"`
	// StillstandNachJeQuelle: eigene Schwelle für einzelne Quellen aus StillstandQuellen, etwa für Anbieter,
	// die regelmäßig länger pausieren; alle übrigen nutzen StillstandNach
	StillstandNachJeQuelle map[string]Dauer `toml:"stillstand_nach_je_quelle"`
	StillstandPruefabstand Dauer            `toml:"stillstand_pruefabstand"`
	StillstandRueckschau   Dauer            `toml:"stillstand_rueckschau"`
}

type Quelle struct {
	Aktiv bool `toml:"aktiv"`
	// StilleMelden: Bleibt die Quelle länger still als sonst, meldet das der Dienst waechter. false für eine Quelle, die
	// absichtlich endet
	StilleMelden bool     `toml:"stille_melden"`
	Art          string   `toml:"art"`
	URLs         []string `toml:"urls"`
	Zerlegung    string   `toml:"zerlegung"`
	Kompression  string   `toml:"kompression"`
	// InhaltAbgleich: ZIP-Antworten nachts inhaltsgleich mit Zeilenabgleich zur nächsten Fassung ablegen (rohspeicher.inhalt_*)
	InhaltAbgleich bool `toml:"inhalt_abgleich"`
	// AntwortAbgleich: Antworten nachts als Unterschied zur vorigen Antwort des Stroms ablegen (rohspeicher.antwort_*)
	AntwortAbgleich bool `toml:"antwort_abgleich"`
	// Verlaeufe: bei GTFS die Verläufe der Fahrten (shapes.txt) speichern (gtfs_fahrtverlauf, gtfs_verlaufpunkt);
	// die Karte zeichnet Linien damit auf ihrem Weg
	Verlaeufe bool   `toml:"verlaeufe"`
	Format    string `toml:"format"` // Parser im Verarbeiter, siehe Formate; leer: nur Betriebsereignisse
	// Gross: Datensätze dieser Quelle verarbeitet der Verarbeiter immer einzeln nacheinander mit anderen
	// großen Datensätzen. Für Quellen, deren Antworten erst zusammengesetzt groß werden (Teilstücke).
	Gross     bool   `toml:"gross"`
	Zugang    string `toml:"zugang"`
	Intervall Dauer  `toml:"intervall"`
	// MaxAntwortGroesse: größte erlaubte Antwort dieser Quelle in Byte; 0: abruf.max_antwort_groesse. Eine größere ist ein
	// Fehler nur dieser Quelle. Der Sammler hält eine Antwort ganz im Speicher.
	MaxAntwortGroesse   int64 `toml:"max_antwort_groesse"`
	BudgetProTag        int   `toml:"budget_pro_tag"`
	MaxProMinute        int   `toml:"max_pro_minute"`
	Wiederholungen      int   `toml:"wiederholungen"`
	WiederholungsPause  Dauer `toml:"wiederholungs_pause"`
	SchutzschalterNach  int   `toml:"schutzschalter_nach"`
	SchutzschalterPause Dauer `toml:"schutzschalter_pause"`
	// KontingentJeHost: Antwortet ein Host mit einer Abrufgrenze (429), pausieren nur die Abrufe an
	// diesen Host, die übrigen Hosts der Quelle laufen weiter. Die ganze Quelle pausiert (mit Lücke
	// und Meldung) erst, wenn alle ihre Abrufe an pausierte Hosts gehen. false: jede Abrufgrenze
	// pausiert die ganze Quelle.
	KontingentJeHost bool `toml:"kontingent_je_host"`

	// Zeitplan statt Intervall: Takte nur zu diesen Uhrzeiten (UTC, "HH:MM"), auf Wunsch nur an diesen Wochentagen
	// ("mo" … "so") und in diesen Monaten (1 bis 12). Nach einem Neustart wartet die Quelle bis zur nächsten Uhrzeit.
	Uhrzeiten  []string `toml:"uhrzeiten"`
	Wochentage []string `toml:"wochentage"`
	Monate     []int    `toml:"monate"`

	// Herkunft für die Namensnennung (Umweltdaten): Lizenz, Text der Namensnennung und Adresse der Bedingungen.
	// Der Umweltlauf schreibt sie in die Tabelle umwelt_quelle; jede Seite, die Werte zeigt, nennt sie.
	Lizenz        string `toml:"lizenz"`
	Namensnennung string `toml:"namensnennung"`
	Bedingungen   string `toml:"bedingungen"`

	// Nur für Art "zeitreihe": je Zeitpunkt eine Datei. urls enthalten {JJJJ}, {JJ}, {MM}, {TT}, {hh}, {mm} (UTC).
	// Jeder Takt fragt die Zeitpunkte im Abstand schritt der letzten rueckschau, die verzug alt sind und noch nie
	// gelangen; jede Datei kommt so genau einmal.
	Schritt    Dauer `toml:"schritt"`
	Verzug     Dauer `toml:"verzug"`
	Rueckschau Dauer `toml:"rueckschau"`

	// Nur für Art "pegelonline": Zeitreihen je Pegel (Kürzel wie W, Q) aus der Übersicht index_url. Ein Strom, der noch
	// nie gelang, fragt den Zeitraum erstabruf (ISO 8601, die API hält 31 Tage), sonst folgeabruf.
	Zeitreihen []string `toml:"zeitreihen"`
	Erstabruf  string   `toml:"erstabruf"`
	Folgeabruf string   `toml:"folgeabruf"`

	// Nachtrag: Geschichte einmalig nachholen (Befehl nachtrag). Für Art "zeitreihe" dieselben Adressen über den
	// ganzen Zeitraum; sonst nachtrag_urls mit {schluessel} aus nachtrag_index_url (Muster index_muster) oder feste
	// Adressen. nachtrag_kuerzen = "csv" legt von ZIP-Antworten mit Semikolon-CSV nur die Zeilen ab dem ersten Tag ab
	// (Datum JJJJMMTT… in Spalte nachtrag_datumsspalte, gezählt ab 0).
	NachtragIndexURL     string   `toml:"nachtrag_index_url"`
	NachtragURLs         []string `toml:"nachtrag_urls"`
	NachtragKuerzen      string   `toml:"nachtrag_kuerzen"`
	NachtragDatumsspalte int      `toml:"nachtrag_datumsspalte"`
	NachtragDatei        string   `toml:"nachtrag_datei"` // nur Dateien im ZIP, deren Name so beginnt (etwa "produkt")

	// Nur für Art "vorlage": Übersicht abrufen, Schlüssel per Muster herauslesen,
	// je Schlüssel und je Eintrag in urls eine URL bilden ({schluessel}).
	IndexURL     string `toml:"index_url"`
	IndexMuster  string `toml:"index_muster"`
	IndexAbstand Dauer  `toml:"index_abstand"`
	NurNeue      bool   `toml:"nur_neue"`
	// Rotieren: je Takt nur pro_takt URLs, zuerst die mit dem ältesten Versuch (für Kontingente).
	Rotieren bool `toml:"rotieren"`

	// Nur für Art "gbfs": Systeme aus dem GBFS-Katalog (index_url, CSV von MobilityData) für die
	// genannten Länder, ohne Systeme mit Anmeldung. Feeds aus gbfs_haeufig in jedem Takt, alle
	// übrigen (außer gbfs_ausschluss) im Abstand gbfs_selten_abstand.
	GBFSLaender       []string `toml:"gbfs_laender"`
	GBFSHaeufig       []string `toml:"gbfs_haeufig"`
	GBFSAusschluss    []string `toml:"gbfs_ausschluss"`
	GBFSSeltenAbstand Dauer    `toml:"gbfs_selten_abstand"`

	// Nur für Art "iris".
	BasisURL             string   `toml:"basis_url"`
	Bahnhofsliste        []string `toml:"bahnhofsliste"`
	Bahnhofsfilter       string   `toml:"bahnhofsfilter"`
	StadaURL             string   `toml:"stada_url"`
	BahnhofslisteAbstand Dauer    `toml:"bahnhofsliste_abstand"`
	ProTakt              int      `toml:"pro_takt"` // Abrufe je Takt
	PlanVorlaufStunden   int      `toml:"plan_vorlauf_stunden"`
	// Wie oft die Quelle an einem Bahnhof nach Änderungen fragt (quellen.IRIS)
	GrossAb        int   `toml:"gross_ab"`        // Bahnhof mit so vielen Zügen in der nächsten Stunde gilt als groß
	GrossAbstand   Dauer `toml:"gross_abstand"`   // große Bahnhöfe so oft; auch der kleinste Abstand an allen anderen
	VollAbstand    Dauer `toml:"voll_abstand"`    // dazwischen reicht rchg (letzte zwei Minuten), spätestens danach wieder fchg
	VorHalt        Dauer `toml:"vor_halt"`        // so kurz vor jedem Zug noch einmal
	HoechstAbstand Dauer `toml:"hoechst_abstand"` // Bahnhöfe, an denen in der nächsten Stunde ein Zug fährt, spätestens nach
	RuheAbstand    Dauer `toml:"ruhe_abstand"`    // Bahnhöfe, an denen in der nächsten Stunde keiner fährt
}

// Formate nennt die Parser des Verarbeiters. Leer heißt: nur Betriebsereignisse, keine fachlichen Zeilen.
var Formate = []string{"", "gtfs", "gtfs-rt", "iris", "gbfs", "autobahn", "dwd-cap", "siri-fm", "fasta", "netex", "dokument",
	"pegelonline", "dwd-klima", "radolan", "warnwetter", "phaenologie", "openligadb", "rki", "profil", "smard", "pollen", "uvindex", "uba-luft", "bfs-odl"}
