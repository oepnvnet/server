package einstellungen

import (
	"fmt"
	"maps"
	"net"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/oepnvnet/server/internal/gattung"
)

// PruefFehler sammelt alle Probleme einer Prüfung.
type PruefFehler struct{ Probleme []string }

func (f *PruefFehler) Error() string {
	return "Die Einstellungen enthalten Fehler:\n- " + strings.Join(f.Probleme, "\n- ")
}

type pruefer struct{ probleme []string }

func (p *pruefer) melde(format string, a ...any) {
	p.probleme = append(p.probleme, fmt.Sprintf(format, a...))
}

func (p *pruefer) zahl(name string, wert, min, max int64) {
	if wert < min || wert > max {
		p.melde("%s = %d liegt außerhalb des erlaubten Bereichs %d bis %d.", name, wert, min, max)
	}
}

func (p *pruefer) kommazahl(name string, wert, min, max float64) {
	if wert < min || wert > max {
		p.melde("%s = %g liegt außerhalb des erlaubten Bereichs %g bis %g.", name, wert, min, max)
	}
}

func (p *pruefer) dauer(name string, wert Dauer, min, max time.Duration) {
	if wert.D() < min || wert.D() > max {
		p.melde("%s = %s liegt außerhalb des erlaubten Bereichs %s bis %s.", name, wert.D(), min, max)
	}
}

func (p *pruefer) url(name, wert string) {
	u, err := url.Parse(wert)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		p.melde("%s = %q ist keine gültige http- oder https-Adresse.", name, wert)
	}
}

func (p *pruefer) eins(name, wert string, erlaubt ...string) {
	for _, e := range erlaubt {
		if wert == e {
			return
		}
	}
	p.melde("%s = %q ist unbekannt. Erlaubt: %s.", name, wert, strings.Join(erlaubt, ", "))
}

var uhrzeit = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

var laendercode = regexp.MustCompile(`^[a-z]{2}$`)

var kopfName = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

var steuerzeichen = regexp.MustCompile(`[\x00-\x08\x0b\x0c\x0e-\x1f]`)

// sperreNetz liest ein Netz (10.0.0.0/8) oder eine einzelne Adresse aus auskunft.sperr_ausnahmen.
func sperreNetz(s string) (netip.Prefix, error) {
	s = strings.TrimSpace(s)
	if p, err := netip.ParsePrefix(s); err == nil {
		return p, nil
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, err
	}
	return netip.PrefixFrom(a, a.BitLen()), nil
}

var xmlName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.:-]*$`)

func (p *pruefer) zerlegung(name, wert string) {
	switch wert {
	case "keiner", "protobuf", "iris-xml", "zip":
		return
	}
	if namen, ok := strings.CutPrefix(wert, "json:"); ok {
		gueltig := namen != ""
		for _, n := range strings.Split(namen, ",") {
			gueltig = gueltig && n != "" && !strings.ContainsAny(n, `"\`)
		}
		if gueltig {
			return
		}
	}
	if namen, ok := strings.CutPrefix(wert, "xml:"); ok {
		gueltig := namen != ""
		for _, n := range strings.Split(namen, ",") {
			gueltig = gueltig && xmlName.MatchString(n)
		}
		if gueltig {
			return
		}
	}
	p.melde("%s = %q ist unbekannt. Erlaubt: keiner, protobuf, zip, iris-xml, xml:<Element>[,<Element>…] mit gültigen XML-Elementnamen (etwa xml:StopPlace) oder json:<Liste>[,<Liste>…] (etwa json:vehicles,stations).", name, wert)
}

var bezeichnerMuster = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// klassen prüft Obergrenzen von Klassen in Minuten: 1 bis 20 Einträge, aufsteigend, je 1 bis 1440.
func (p *pruefer) klassen(name string, werte []int) {
	if len(werte) == 0 || len(werte) > 20 {
		p.melde("%s braucht 1 bis 20 Obergrenzen in Minuten, etwa [2, 5, 10, 30]; eingetragen sind %d.", name, len(werte))
		return
	}
	for i, w := range werte {
		if w < 1 || w > 1440 {
			p.melde("%s: %d liegt außerhalb von 1 bis 1440 Minuten.", name, w)
		}
		if i > 0 && w <= werte[i-1] {
			p.melde("%s muss aufsteigen; %d folgt auf %d. Die Werte der Größe nach ordnen.", name, w, werte[i-1])
		}
	}
}

func (p *pruefer) bezeichner(name, wert string) {
	if !bezeichnerMuster.MatchString(wert) {
		p.melde("%s = %q ist kein gültiger Name. Erlaubt sind Buchstaben, Ziffern und Unterstrich, etwa fahrtenschreiber.", name, wert)
	}
}

func (p *pruefer) adresse(name, wert string) {
	if _, port, err := net.SplitHostPort(wert); err != nil || port == "" {
		p.melde("%s = %q braucht die Form host:port, etwa clickhouse:9000.", name, wert)
	}
}

// QuellenNamen liefert die Namen aller Quellen sortiert.
func (e Einstellungen) QuellenNamen() []string {
	n := make([]string, 0, len(e.Quellen))
	for k := range e.Quellen {
		n = append(n, k)
	}
	sort.Strings(n)
	return n
}

// Pruefe prüft alle Grenzen und meldet sämtliche Probleme auf einmal.
func (e Einstellungen) Pruefe() error {
	p := &pruefer{}

	pruefeStatistik(p, e.Statistik)
	pruefeAPI(p, e.API)

	if e.Rohspeicher.Pfad == "" {
		p.melde("rohspeicher.pfad ist leer. Verzeichnis für die Rohdaten angeben, etwa /daten/roh.")
	}
	if e.Rohspeicher.WoerterbuchPfad == "" {
		p.melde("rohspeicher.woerterbuch_pfad ist leer. Verzeichnis für die zstd-Wörterbücher angeben, etwa /daten/woerterbuecher.")
	}
	p.dauer("rohspeicher.vollstand_abstand", e.Rohspeicher.VollstandAbstand, time.Minute, 24*time.Hour)
	p.zahl("rohspeicher.zstd_stufe", int64(e.Rohspeicher.ZstdStufe), 1, 22)
	p.zahl("rohspeicher.nachverdichten_stufe", int64(e.Rohspeicher.NachverdichtenStufe), 0, 22)
	p.zahl("rohspeicher.nachverdichten_mindestens_prozent", int64(e.Rohspeicher.NachverdichtenMindestensProzent), 0, 100)
	p.zahl("rohspeicher.nachverdichten_probe_mib", int64(e.Rohspeicher.NachverdichtenProbeMiB), 1, 1024)
	p.dauer("rohspeicher.nachtlauf_hoechstens", e.Rohspeicher.NachtlaufHoechstens, 0, 24*time.Hour)
	if !uhrzeit.MatchString(e.Rohspeicher.NachverdichtenUhrzeit) {
		p.melde("rohspeicher.nachverdichten_uhrzeit = %q ist keine Uhrzeit. Form HH:MM in UTC, etwa \"02:30\".", e.Rohspeicher.NachverdichtenUhrzeit)
	}
	if e.Rohspeicher.ZustandPfad == "" {
		p.melde("rohspeicher.zustand_pfad ist leer. Verzeichnis für ETags und Abrufzeitpunkte angeben, etwa /daten/zustand.")
	}
	p.dauer("rohspeicher.zustand_sichern", e.Rohspeicher.ZustandSichern, 5*time.Second, time.Hour)
	p.dauer("rohspeicher.zustand_behalten", e.Rohspeicher.ZustandBehalten, 6*time.Hour, 3650*24*time.Hour)
	p.zahl("rohspeicher.inhalt_nach_tagen", int64(e.Rohspeicher.InhaltNachTagen), 2, 3650)
	p.zahl("rohspeicher.inhalt_vollstand_tage", int64(e.Rohspeicher.InhaltVollstandTage), 1, 365)
	p.zahl("rohspeicher.inhalt_fenster_mib", int64(e.Rohspeicher.InhaltFensterMiB), 1, 512)
	p.zahl("rohspeicher.inhalt_zip_stufe", int64(e.Rohspeicher.InhaltZipStufe), 0, 9)
	p.zahl("rohspeicher.inhalt_max_kette", int64(e.Rohspeicher.InhaltMaxKette), 10, 100000)
	if e.Rohspeicher.AntwortProgramm == "" {
		p.melde("rohspeicher.antwort_programm ist leer. Pfad des zstd-Programms angeben, im Image /zstd.")
	}
	p.zahl("rohspeicher.antwort_stufe", int64(e.Rohspeicher.AntwortStufe), 1, 22)
	if e.Rohspeicher.AntwortArbeitPfad == "" {
		p.melde("rohspeicher.antwort_arbeit_pfad ist leer. Verzeichnis für Zwischendateien angeben, etwa /arbeit (tmpfs, siehe compose.yml).")
	}
	p.zahl("rohspeicher.antwort_fenster_mib", int64(e.Rohspeicher.AntwortFensterMiB), 16, 4096)
	if e.Rohspeicher.InhaltArbeitPfad == "" || strings.HasPrefix(e.Rohspeicher.InhaltArbeitPfad, "/tmp") {
		p.melde("rohspeicher.inhalt_arbeit_pfad = %q taugt nicht. Ein Verzeichnis auf der Datenplatte angeben, etwa /daten/arbeit (/tmp liegt oft im Arbeitsspeicher).", e.Rohspeicher.InhaltArbeitPfad)
	}

	p.dauer("abruf.zeitlimit", e.Abruf.Zeitlimit, time.Second, 30*time.Minute)
	p.zahl("abruf.max_antwort_groesse", e.Abruf.MaxAntwortGroesse, 1<<10, 3<<30)
	if e.Abruf.Nutzeragent == "" {
		p.melde("abruf.nutzeragent ist leer. Einen Namen mit Kontaktadresse angeben, damit Anbieter den Abruf zuordnen können.")
	}

	if e.Status.Adresse == "" {
		p.melde("status.adresse ist leer. Adresse der Statusseite angeben, etwa 127.0.0.1:8080.")
	}
	p.zahl("status.gesund_nach_intervallen", int64(e.Status.GesundNachIntervallen), 1, 100)
	p.dauer("status.kopf_frist", e.Status.KopfFrist, time.Second, 5*time.Minute)
	p.dauer("status.abschaltfrist", e.Status.Abschaltfrist, time.Second, 5*time.Minute)

	p.zahl("speicher.warnschwelle", int64(e.Speicher.Warnschwelle), 50, 99)
	p.zahl("speicher.notschwelle", int64(e.Speicher.Notschwelle), int64(e.Speicher.Warnschwelle), 99)
	p.dauer("speicher.pruefabstand", e.Speicher.Pruefabstand, 5*time.Second, time.Hour)

	c := e.ClickHouse
	p.adresse("clickhouse.adresse", c.Adresse)
	p.bezeichner("clickhouse.datenbank", c.Datenbank)
	p.bezeichner("clickhouse.benutzer", c.Benutzer)
	p.dauer("clickhouse.zeitlimit", c.Zeitlimit, time.Second, 30*time.Minute)
	v := e.Verarbeiter
	p.zahl("verarbeiter.buendelgroesse", int64(v.Buendelgroesse), 1_000, 10_000_000)
	p.dauer("verarbeiter.buendel_abstand", v.BuendelAbstand, time.Second, 10*time.Minute)
	p.dauer("verarbeiter.warten", v.Warten, time.Second, 5*time.Minute)
	p.zahl("verarbeiter.gross_ab", v.GrossAb, 1<<20, 3<<30)
	p.zahl("verarbeiter.aufwaermen_puffer", v.AufwaermenPuffer, 1<<20, 8<<30)
	if _, err := time.LoadLocation(v.Zeitzone); err != nil || v.Zeitzone == "" {
		p.melde("verarbeiter.zeitzone = %q ist keine bekannte Zeitzone. IANA-Namen verwenden, etwa Europe/Berlin.", v.Zeitzone)
	}
	p.adresse("verarbeiter.adresse", v.Adresse)
	if v.GedaechtnisPfad != "" && !strings.HasPrefix(v.GedaechtnisPfad, "/") {
		p.melde("verarbeiter.gedaechtnis_pfad = %q ist kein absoluter Pfad. Ein beschreibbares Verzeichnis wie \"/gedaechtnis\" eintragen oder leer lassen (aus).", v.GedaechtnisPfad)
	}
	p.dauer("verarbeiter.gedaechtnis_abstand", v.GedaechtnisAbstand, time.Minute, 6*time.Hour)
	p.dauer("verarbeiter.gedaechtnis_daten", v.GedaechtnisDaten, 10*time.Minute, 24*time.Hour)
	p.dauer("verarbeiter.ohne_fortschritt", v.OhneFortschritt, time.Minute, 24*time.Hour)

	ed := e.Editor
	p.dauer("editor.schreibtakt", ed.Schreibtakt, time.Minute, 24*time.Hour)
	p.bezeichner("editor.clickhouse_benutzer", ed.ClickHouseBenutzer)
	p.dauer("editor.max_dauer", ed.MaxDauer, time.Second, 10*time.Minute)
	p.zahl("editor.max_speicher", ed.MaxSpeicher, 64<<20, 64<<30)
	p.zahl("editor.gleichzeitig", int64(ed.Gleichzeitig), 1, 64)
	p.dauer("editor.zwischenspeicher", ed.Zwischenspeicher, 0, 24*time.Hour)
	p.dauer("editor.zwischenspeicher_fest", ed.ZwischenspeicherFest, 0, 7*24*time.Hour)
	p.dauer("editor.zwischenspeicher_nachlauf", ed.ZwischenspeicherNachlauf, 0, 72*time.Hour)
	p.zahl("editor.zwischenspeicher_max_mb", int64(ed.ZwischenspeicherMaxMB), 1, 8192)
	p.zahl("editor.max_zeitraum_tage", int64(ed.MaxZeitraumTage), 1, 3660)
	p.zahl("editor.max_zeilen", int64(ed.MaxZeilen), 10, 1_000_000)
	p.zahl("editor.max_vorschlaege", int64(ed.MaxVorschlaege), 1, 1000)
	p.zahl("editor.suche_max_woerter", int64(ed.SucheMaxWoerter), 1, 20)
	for _, g := range ed.SucheGleich {
		n := 0
		for _, t := range strings.Split(g, "|") {
			if strings.TrimSpace(t) != "" {
				n++
			}
		}
		if n < 2 {
			p.melde("editor.suche_gleich: %q nennt weniger als zwei Schreibweisen. Form wie \"Hbf|Hauptbahnhof\" verwenden.", g)
		}
	}
	if _, err := regexp.Compile(ed.SucheVorrangVorsatz); err != nil {
		p.melde("editor.suche_vorrang_vorsatz = %q ist kein regulärer Ausdruck. Eine Form wie \"S\\\\+U |S |U \" eintragen oder leer lassen.", ed.SucheVorrangVorsatz)
	}
	if _, err := regexp.Compile(ed.SucheVorrang); err != nil {
		p.melde("editor.suche_vorrang = %q ist kein regulärer Ausdruck. Eine Form wie \"Hbf|Hauptbahnhof\" eintragen oder leer lassen.", ed.SucheVorrang)
	}
	if _, err := time.LoadLocation(ed.Zeitzone); err != nil || ed.Zeitzone == "" {
		p.melde("editor.zeitzone = %q ist keine Zeitzone. Einen Namen wie \"Europe/Berlin\" eintragen.", ed.Zeitzone)
	}
	if len(ed.MusterVerkehrsmittel) == 0 {
		p.melde("editor.muster_verkehrsmittel ist leer. Mindestens ein Verkehrsmittel eintragen, etwa [\"zug\", \"sbahn\"].")
	}
	p.dauer("editor.muster_schwelle", ed.MusterSchwelle, 0, 30*time.Minute)
	p.zahl("editor.muster_anzahl", int64(ed.MusterAnzahl), 1, 200)
	p.zahl("editor.puffer_prozent", int64(ed.PufferProzent), 50, 99)
	p.zahl("editor.mindestfahrten", int64(ed.Mindestfahrten), 1, 1_000_000)
	p.dauer("editor.toleranz_vorgabe", ed.ToleranzVorgabe, 0, time.Hour)
	kuerzel := map[string]bool{}
	for _, s := range ed.Verbuende {
		k, name, _, err := VerbundEintrag(s)
		if err != nil {
			p.melde("editor.verbuende: %v", err)
			continue
		}
		// gleiche Kürzel sind erlaubt (AVV in Aachen und Augsburg), solange Kürzel und Name zusammen nur einmal vorkommen
		if schluessel := name + " (" + k + ")"; kuerzel[schluessel] {
			p.melde("editor.verbuende nennt %q zweimal. Jeden Verbund nur einmal eintragen.", schluessel)
		} else {
			kuerzel[schluessel] = true
		}
	}
	for _, s := range ed.BetreiberNamen {
		if _, _, err := BetreiberName(s); err != nil {
			p.melde("editor.betreiber_namen: %v", err)
		}
	}
	if _, err := BetreiberUnbekannt(ed.BetreiberUnbekannt); err != nil {
		p.melde("editor.betreiber_unbekannt: %v", err)
	}
	p.zahl("editor.linien_max", int64(ed.LinienMax), 1, 50_000)
	if len(ed.ListenDimensionen) == 0 {
		p.melde("editor.listen_dimensionen ist leer. Mindestens eine Dimension eintragen, etwa [\"linie\"].")
	}
	for _, s := range ed.SuchKuerzel {
		if _, _, _, err := KuerzelEintrag(s); err != nil {
			p.melde("editor.such_kuerzel: %v", err)
		}
	}
	for _, s := range ed.Tageszeiten {
		if _, _, _, err := TageszeitStufe(s); err != nil {
			p.melde("editor.tageszeiten: %v", err)
		}
	}
	p.zahl("editor.max_dimensionen", int64(ed.MaxDimensionen), 1, 8)
	p.klassen("editor.verspaetungsklassen", ed.Verspaetungsklassen)
	p.klassen("editor.vorlaufklassen", ed.Vorlaufklassen)
	p.url("editor.grenzen_url", ed.GrenzenURL)
	p.zahl("editor.aehnlich_anzahl", int64(ed.AehnlichAnzahl), 1, 50)
	if ed.AehnlichAbstand < 0 || ed.AehnlichAbstand > 1 {
		p.melde("editor.aehnlich_abstand = %v liegt außerhalb von 0 bis 1. Etwa 0.5 eintragen.", ed.AehnlichAbstand)
	}
	for _, x := range ed.GemeindeNamen {
		if s, n, ok := strings.Cut(x, "|"); !ok || len(s) != 8 || strings.Trim(s, "0123456789") != "" || strings.TrimSpace(n) == "" {
			p.melde("editor.gemeinde_namen: %q ist kein Eintrag. Form: achtstelliger Gemeindeschlüssel, senkrechter Strich, Name, etwa \"12053000|Frankfurt (Oder)\".", x)
		}
	}
	if ed.GemeindenURL != "" {
		p.url("editor.gemeinden_url", ed.GemeindenURL)
		p.url("editor.kreise_url", ed.KreiseURL)
	}
	p.dauer("editor.grenzen_zeitlimit", ed.GrenzenZeitlimit, 5*time.Second, 30*time.Minute)
	p.zahl("editor.grenzen_versuche", int64(ed.GrenzenVersuche), 1, 20)
	p.dauer("editor.grenzen_pause", ed.GrenzenPause, 0, time.Hour)
	for name, wert := range map[string]string{"editor.feiertage_url": ed.FeiertageURL, "editor.ferien_url": ed.FerienURL} {
		if wert == "" {
			continue
		}
		if !strings.Contains(wert, "{von}") || !strings.Contains(wert, "{bis}") {
			p.melde("%s = %q braucht die Platzhalter {von} und {bis}, etwa \"…?validFrom={von}&validTo={bis}\".", name, wert)
		}
		p.url(name, strings.NewReplacer("{von}", "2026-01-01", "{bis}", "2026-12-31").Replace(wert))
	}
	p.dauer("editor.kalender_zeitlimit", ed.KalenderZeitlimit, time.Second, 10*time.Minute)
	p.dauer("editor.kalender_pause", ed.KalenderPause, 0, 24*time.Hour)
	if len(ed.WetterQuellen) > 0 && len(ed.WetterDringlichkeit) == 0 {
		p.melde("editor.wetter_dringlichkeit ist leer, damit zählt keine Warnung. Mindestens \"Immediate\" eintragen oder editor.wetter_quellen leeren.")
	}
	p.dauer("editor.wetter_vorlauf", ed.WetterVorlauf, 0, 14*24*time.Hour)
	p.zahl("editor.schreib_stapel", int64(ed.SchreibStapel), 100, 10_000_000)
	p.dauer("editor.vorlauf_schwelle", ed.VorlaufSchwelle, 0, time.Hour)
	p.zahl("editor.nachholen_je_runde", int64(ed.NachholenJeRunde), 0, 31)
	p.kommazahl("editor.verdichten_zusammenfassen", ed.VerdichtenZusammenfassen, 1.1, 100)
	p.zahl("editor.neu_schreiben_max_tage", int64(ed.NeuSchreibenMaxTage), 1, 3660)
	if _, err := time.Parse("2006-01-02", ed.AbTag); err != nil {
		p.melde("editor.ab_tag = %q ist kein Datum. Form JJJJ-MM-TT eintragen, etwa \"2026-10-06\".", ed.AbTag)
	}
	if ed.BisTag != "" {
		if _, err := time.Parse("2006-01-02", ed.BisTag); err != nil || ed.BisTag < ed.AbTag {
			p.melde("editor.bis_tag = %q ist kein Datum ab editor.ab_tag (%s). Form JJJJ-MM-TT eintragen oder leer lassen.", ed.BisTag, ed.AbTag)
		}
	}
	p.zahl("editor.erkunden_tage", int64(ed.ErkundenTage), 1, int64(max(ed.MaxZeitraumTage, 1)))
	if len(ed.ErkundenDimensionen) == 0 {
		p.melde("editor.erkunden_dimensionen ist leer. Mindestens eine Dimension eintragen, etwa \"linie\".")
	}
	p.zahl("editor.liste_anzahl", int64(ed.ListeAnzahl), 1, int64(max(ed.ListeMax, 1)))
	p.zahl("editor.liste_max", int64(ed.ListeMax), 1, 10_000)
	p.zahl("editor.verlauf_stunden_tage", int64(ed.VerlaufStundenTage), 0, 31)
	p.zahl("editor.karte_max_bahnhoefe", int64(ed.KarteMaxBahnhoefe), 10, 100_000)
	p.zahl("editor.orte_anzahl", int64(ed.OrteAnzahl), 1, 20_000)
	p.zahl("editor.linienverlauf_richtungen", int64(ed.LinienverlaufRichtungen), 1, 20)
	p.zahl("editor.zug_tage", int64(ed.ZugTage), 1, int64(max(ed.MaxZeitraumTage, 1)))
	p.zahl("editor.linienverlauf_min_fahrten", int64(ed.LinienverlaufMinFahrten), 1, 100_000)
	p.zahl("editor.zusammenhang_min_halte", int64(ed.ZusammenhangMinHalte), 1, 100_000_000)
	p.zahl("editor.woche_min_halte", int64(ed.WocheMinHalte), 1, 100_000_000)
	p.zahl("editor.zahlen_frueh_min", int64(ed.ZahlenFruehMin), 1, 1440)
	p.zahl("editor.zahlen_tage", int64(ed.ZahlenTage), 1, 3660)
	p.klassen("editor.zahlen_klassen_min", ed.ZahlenKlassenMin)
	if n := len(ed.ZahlenStreckeStufenKm); n == 0 || n > 20 {
		p.melde("editor.zahlen_strecke_stufen_km braucht 1 bis 20 Grenzen in km, etwa [5, 20, 50, 150]; eingetragen sind %d.", n)
	}
	for i, w := range ed.ZahlenStreckeStufenKm {
		if w <= 0 || w > 2000 || (i > 0 && w <= ed.ZahlenStreckeStufenKm[i-1]) {
			p.melde("editor.zahlen_strecke_stufen_km: %d muss über 0 und höchstens 2000 km liegen und über dem Wert davor. Die Grenzen aufsteigend ordnen.", w)
		}
	}
	p.zahl("editor.zahlen_spitze_max_min", int64(ed.ZahlenSpitzeMaxMin), 1, 100_000)
	for i, h := range ed.ZahlenDauerStunden {
		p.zahl("editor.zahlen_dauer_stunden", int64(h), 1, 100_000)
		if i > 0 && h <= ed.ZahlenDauerStunden[i-1] {
			p.melde("editor.zahlen_dauer_stunden muss aufsteigen; %d folgt auf %d. Die Werte der Größe nach ordnen.", h, ed.ZahlenDauerStunden[i-1])
		}
	}
	p.zahl("editor.zahlen_bahnhoefe", int64(ed.ZahlenBahnhoefe), 1, 200)
	p.dauer("editor.anlagen_verlauf_schritt", ed.AnlagenVerlaufSchritt, 5*time.Minute, 24*time.Hour)
	p.zahl("editor.anlagen_verlauf_punkte", int64(ed.AnlagenVerlaufPunkte), 10, 5000)
	p.zahl("editor.anlagen_neu_stunden", int64(ed.AnlagenNeuStunden), 1, 720)
	p.zahl("editor.anlagen_top", int64(ed.AnlagenTop), 1, 100)
	p.zahl("editor.anlagen_liste_max", int64(ed.AnlagenListeMax), 10, 20000)
	p.zahl("editor.anlagen_netz_tage", int64(ed.AnlagenNetzTage), 1, 90)
	p.zahl("editor.anlagen_bahnhof_min", int64(ed.AnlagenBahnhofMin), 1, 100)
	p.zahl("editor.netz_max_halte", int64(ed.NetzMaxHalte), 1, 100_000)
	p.zahl("editor.netz_max_kanten", int64(ed.NetzMaxKanten), 1, 1_000_000)
	p.zahl("editor.netz_max_planzeilen", int64(ed.NetzMaxPlanzeilen), 100, 10_000_000)
	p.zahl("editor.netz_max_verlaeufe", int64(ed.NetzMaxVerlaeufe), 0, 100_000)
	p.zahl("editor.netz_gleis_stufe", int64(ed.NetzGleisStufe), 0, 10)
	p.zahl("editor.netz_umweg_prozent", int64(ed.NetzUmwegProzent), 100, 1000)
	p.zahl("editor.netz_namen_tage", int64(ed.NetzNamenTage), 1, 60)
	p.zahl("editor.netz_gleis_suche_max", int64(ed.NetzGleisSucheMax), 0, 1_000_000)
	p.zahl("editor.netz_verlauf_toleranz_m", int64(ed.NetzVerlaufToleranzM), 0, 10_000)
	if strings.TrimSpace(ed.NetzFahrplan) == "" {
		p.melde("editor.netz_fahrplan ist leer. Die Quelle des Fahrplans eintragen, etwa \"delfi_original_gtfs\" (Spalte quelle in ankunft).")
	}
	if len(ed.PivotDimensionen) == 0 {
		p.melde("editor.pivot_dimensionen ist leer. Mindestens eine Dimension eintragen, etwa \"tag\".")
	}
	p.zahl("editor.pivot_max_zeilen", int64(ed.PivotMaxZeilen), 100, 5_000_000)
	p.zahl("editor.parallel_je_anfrage", int64(ed.ParallelJeAnfrage), 1, 64) // zur Laufzeit höchstens editor.gleichzeitig
	p.dauer("editor.warten", ed.Warten, 0, time.Minute)
	p.url("editor.perspective_url", strings.ReplaceAll(ed.PerspectiveURL, "{paket}", "client"))
	if !strings.Contains(ed.PerspectiveURL, "{paket}") {
		p.melde("editor.perspective_url = %q enthält kein {paket}. Form wie \"https://cdn.jsdelivr.net/npm/@perspective-dev/{paket}@5.5.1\" verwenden.", ed.PerspectiveURL)
	}
	pruefeAnsicht(p, ed)

	pruefeNetzdienst(p, "gleise", e.Gleise)
	pruefeNetzdienst(p, "strassen", e.Strassen)

	a := e.Auskunft
	p.adresse("auskunft.adresse", a.Adresse)
	p.zahl("auskunft.iris_gattungen_tage", int64(a.IRISGattungenTage), 1, 60)
	if a.IRISEchtzeit != "" {
		for _, k := range a.IRISEchtzeitKlassen {
			p.eins("auskunft.iris_echtzeit_klassen", k, "zug", "sbahn", "stadtbahn", "bus", "faehre", "sonst")
		}
	}
	if a.OeffentlichAdresse != "" {
		p.adresse("auskunft.oeffentlich_adresse", a.OeffentlichAdresse)
	}
	if strings.TrimSpace(a.OberflaecheOrdner) == "" {
		p.melde("auskunft.oberflaeche_ordner ist leer. Den Ordner mit der gebauten Oberfläche eintragen, auf dem Server \"/oberflaeche/aktuell\".")
	}
	if strings.TrimSpace(a.OeffentlichCSP) == "" || strings.ContainsAny(a.OeffentlichCSP, "\r\n") {
		p.melde("auskunft.oeffentlich_csp ist leer oder enthält Zeilenumbrüche. Eine Content-Security-Policy in einer Zeile eintragen, die Vorgabe steht in deploy/fahrtenschreiber.beispiel.toml.")
	}
	for _, l := range a.SperrLaender {
		if !laendercode.MatchString(l) {
			p.melde("auskunft.sperr_laender enthält %q. Länder mit zwei Kleinbuchstaben angeben, etwa [\"cn\"].", l)
		}
	}
	for _, q := range []struct{ n, w string }{{"sperr_quelle_v4", a.SperrQuelleV4}, {"sperr_quelle_v6", a.SperrQuelleV6}} {
		p.url("auskunft."+q.n, q.w)
		if !strings.Contains(q.w, "{land}") {
			p.melde("auskunft.%s = %q braucht den Platzhalter {land}, etwa \"https://www.ipdeny.com/ipblocks/data/aggregated/{land}-aggregated.zone\".", q.n, q.w)
		}
	}
	p.dauer("auskunft.sperr_auffrischen", a.SperrAuffrischen, time.Hour, 30*24*time.Hour)
	p.dauer("auskunft.sperr_wiederholen", a.SperrWiederholen, time.Minute, 24*time.Hour)
	p.dauer("auskunft.sperr_zeitlimit", a.SperrZeitlimit, time.Second, 5*time.Minute)
	p.zahl("auskunft.sperr_max_mb", int64(a.SperrMaxMB), 1, 256)
	for _, x := range a.SperrAusnahmen {
		if _, err := sperreNetz(x); err != nil {
			p.melde("auskunft.sperr_ausnahmen enthält %q. Ein Netz wie 10.0.0.0/8 oder eine einzelne Adresse eintragen.", x)
		}
	}
	if a.SperrIPKopf != "" && !kopfName.MatchString(a.SperrIPKopf) {
		p.melde("auskunft.sperr_ip_kopf = %q ist kein Name einer Kopfzeile. Etwa \"X-Real-Ip\" oder leer lassen (Adresse der Verbindung).", a.SperrIPKopf)
	}
	if t := strings.TrimSpace(a.SperrText); t == "" || len(t) > 2000 || steuerzeichen.MatchString(t) {
		p.melde("auskunft.sperr_text ist leer, länger als 2000 Zeichen oder enthält Steuerzeichen. Einen kurzen Text eintragen, der {land} nennen darf.")
	}
	if _, ok := e.Quellen[a.FahrplanQuelle]; !ok || e.Quellen[a.FahrplanQuelle].Format != "gtfs" {
		p.melde("auskunft.fahrplan_quelle = %q ist keine Quelle mit format = \"gtfs\". Namen aus [quellen] verwenden, etwa delfi_gtfs.", a.FahrplanQuelle)
	}
	if !slices.Contains([]string{"start", "bereit", "geladen"}, a.OeffentlichAb) {
		p.melde("auskunft.oeffentlich_ab = %q ist unbekannt. start, bereit oder geladen eintragen.", a.OeffentlichAb)
	}
	if _, err := time.Parse("2006-01-02", a.FahrplanStand); a.FahrplanStand != "" && err != nil {
		p.melde("auskunft.fahrplan_stand = %q ist kein Datum. Form JJJJ-MM-TT eintragen oder leer lassen (neuester Fahrplan).", a.FahrplanStand)
	}
	p.zahl("auskunft.sollzeiten_mindesthalte", int64(a.SollzeitenMindesthalte), 0, 1000)
	for _, q := range a.SollzeitenErsatz {
		if e.Quellen[q].Format != "gtfs" {
			p.melde("auskunft.sollzeiten_ersatz enthält %q, das ist keine Quelle mit format = \"gtfs\".", q)
		}
	}
	p.dauer("auskunft.sollzeiten_toleranz", a.SollzeitenToleranz, 0, time.Hour)
	if a.SollzeitSpaetesterBeginn != 0 {
		p.dauer("auskunft.sollzeit_spaetester_beginn", a.SollzeitSpaetesterBeginn, 24*time.Hour, 168*time.Hour)
	}
	p.zahl("auskunft.bahnhof_umkreis", int64(a.BahnhofUmkreis), 0, 1000)
	p.zahl("auskunft.doppelte_fahrten_meter", int64(a.DoppelteFahrtenMeter), 0, 5000)
	p.zahl("auskunft.sollzeiten_anteil", int64(a.SollzeitenAnteil), 1, 100)
	if len(a.EchtzeitVorrang) == 0 {
		p.melde("auskunft.echtzeit_vorrang ist leer. Mindestens eine Quelle mit format = \"gtfs-rt\" angeben, etwa gtfsde_rt.")
	}
	gesehen := map[string]bool{}
	for _, q := range a.EchtzeitVorrang {
		if q != "" && q == a.IRISEchtzeit {
			if e.Quellen[q].Format != "iris" {
				p.melde("auskunft.iris_echtzeit = %q ist keine Quelle mit format = \"iris\". Die IRIS-Quelle eintragen, etwa \"iris\", oder leer lassen.", q)
			}
		} else if e.Quellen[q].Format != "gtfs-rt" {
			p.melde("auskunft.echtzeit_vorrang enthält %q, das ist keine Quelle mit format = \"gtfs-rt\" und nicht auskunft.iris_echtzeit.", q)
		}
		if gesehen[q] {
			p.melde("auskunft.echtzeit_vorrang nennt %q zweimal. Jede Quelle einmal eintragen.", q)
		}
		gesehen[q] = true
	}
	zugeordnet := map[string]bool{}
	for _, s := range a.EchtzeitZuordnung {
		rt, halte, fahrten, _, err := ZuordnungEintrag(s)
		if err != nil {
			p.melde("auskunft.echtzeit_zuordnung: %v", err)
			continue
		}
		if e.Quellen[rt].Format != "gtfs-rt" {
			p.melde("auskunft.echtzeit_zuordnung: %q ist keine Quelle mit format = \"gtfs-rt\".", rt)
		}
		for _, g := range []string{halte, fahrten} {
			if g != "" && e.Quellen[g].Format != "gtfs" {
				p.melde("auskunft.echtzeit_zuordnung: %q ist keine Quelle mit format = \"gtfs\".", g)
			}
		}
		if zugeordnet[rt] {
			p.melde("auskunft.echtzeit_zuordnung nennt %q zweimal. Je Echtzeitquelle einen Eintrag.", rt)
		}
		zugeordnet[rt] = true
	}
	p.zahl("auskunft.zuordnung_umkreis", int64(a.ZuordnungUmkreis), 10, 5000)
	p.zahl("auskunft.zuordnung_umkreis_ohne_namen", int64(a.ZuordnungUmkreisNamen), 0, int64(max(a.ZuordnungUmkreis, 10)))
	p.zahl("auskunft.zuordnung_namensanteil", int64(a.ZuordnungNamensanteil), 1, 100)
	p.dauer("auskunft.zuordnung_toleranz", a.ZuordnungToleranz, 0, time.Hour)
	p.dauer("auskunft.zuordnung_frueh", a.ZuordnungFrueh, 0, 6*time.Hour)
	p.dauer("auskunft.zuordnung_spaet", a.ZuordnungSpaet, time.Minute, 24*time.Hour)
	p.dauer("auskunft.zuordnung_drift", a.ZuordnungDrift, 0, 6*time.Hour)
	p.dauer("auskunft.zuordnung_abstand", a.ZuordnungAbstand, 0, 6*time.Hour)
	p.zahl("auskunft.zuordnung_pruefhalte", int64(a.ZuordnungPruefhalte), 1, 100)
	p.zahl("auskunft.zuordnung_mindesthalte", int64(a.ZuordnungMindesthalte), 1, int64(max(a.ZuordnungPruefhalte, 1)))
	p.zahl("auskunft.zuordnung_stapel", int64(a.ZuordnungStapel), 10, 20_000)
	p.zahl("auskunft.zuordnung_kerne", int64(a.ZuordnungKerne), 1, 64)
	p.dauer("auskunft.zuordnung_fassung", a.ZuordnungFassung, 0, 48*time.Hour)
	p.zahl("auskunft.zuordnung_max_offen", int64(a.ZuordnungMaxOffen), 0, 100_000_000)
	if _, err := time.LoadLocation(a.Zeitzone); err != nil || a.Zeitzone == "" {
		p.melde("auskunft.zeitzone = %q ist keine bekannte Zeitzone. IANA-Namen verwenden, etwa Europe/Berlin.", a.Zeitzone)
	}
	p.zahl("auskunft.tage_im_speicher", int64(a.TageImSpeicher), 1, 31)
	p.dauer("auskunft.echtzeit_abruf_raster", a.EchtzeitAbrufRaster, 3*time.Second, 10*time.Second)
	p.zahl("auskunft.vorladen_tage", int64(a.VorladenTage), 0, 366)
	if a.TagDateien != "" && !strings.HasPrefix(a.TagDateien, "/") {
		p.melde("auskunft.tag_dateien = %q ist kein absoluter Pfad. Ein Verzeichnis wie \"/tage\" eintragen oder leer lassen (aus).", a.TagDateien)
	}
	p.zahl("auskunft.tag_dateien_tage", int64(a.TagDateienTage), 1, 3650)
	p.zahl("auskunft.tag_dateien_stand", int64(a.TagDateienStand), 1, 1_000_000)
	p.eins("auskunft.tag_dateien_kompression", a.TagDateienKompression, "aus", "schnell", "standard", "besser")
	p.zahl("auskunft.tag_dateien_max_abweichend", int64(a.TagDateienMaxAbweichend), 0, 10_000_000)
	p.zahl("auskunft.echtzeit_max_aenderungen", a.EchtzeitMaxAenderungen, 1_000_000, 2_000_000_000)
	p.dauer("auskunft.tag_laden_zeitlimit", a.TagLadenZeitlimit, 10*time.Second, 2*time.Hour)
	p.dauer("auskunft.nachladen", a.Nachladen, 10*time.Second, 24*time.Hour)
	p.dauer("auskunft.echtzeit_ganz_takt", a.EchtzeitGanzTakt, time.Minute, 24*time.Hour)
	p.dauer("auskunft.echtzeit_abschluss_frist", a.EchtzeitAbschlussFrist, 0, 7*24*time.Hour)
	p.dauer("auskunft.echtzeit_veraltet_nach", a.EchtzeitVeraltetNach, a.Nachladen.D(), 7*24*time.Hour)
	p.dauer("auskunft.suchfenster", a.Suchfenster, 30*time.Minute, 48*time.Hour)
	p.dauer("auskunft.max_reisedauer", a.MaxReisedauer, a.Suchfenster.D(), 72*time.Hour)
	p.dauer("auskunft.verspaetung_puffer", a.VerspaetungPuffer, 0, 24*time.Hour)
	p.dauer("auskunft.umstieg_halt", a.UmstiegHalt, 0, 30*time.Minute)
	p.dauer("auskunft.umstieg_station", a.UmstiegStation, 0, 60*time.Minute)
	p.zahl("auskunft.fussweg_radius", int64(a.FusswegRadius), 0, 5000)
	p.zahl("auskunft.umwegfaktor", int64(a.Umwegfaktor), 100, 400)
	p.zahl("auskunft.gehgeschwindigkeit", int64(a.Gehgeschwindigkeit), 20, 300)
	p.zahl("auskunft.reise_zeiten_raster_min", int64(a.ReiseZeitenRasterMin), 1, 240)
	p.zahl("auskunft.reise_zeiten_von_stunde", int64(a.ReiseZeitenVonStunde), 0, 23)
	p.zahl("auskunft.reise_zeiten_bis_stunde", int64(a.ReiseZeitenBisStunde), int64(a.ReiseZeitenVonStunde)+1, 24)
	p.dauer("auskunft.reise_zeiten_spanne", a.ReiseZeitenSpanne, time.Hour, 72*time.Hour)
	p.dauer("auskunft.reise_zeiten_block", a.ReiseZeitenBlock, time.Minute, 24*time.Hour)
	p.zahl("auskunft.reise_zeiten_max_tage", int64(a.ReiseZeitenMaxTage), 1, 3660)
	p.zahl("auskunft.reise_zeiten_min_tage", int64(a.ReiseZeitenMinTage), 1, 3660)
	p.zahl("auskunft.reise_zeiten_gleichzeitig", int64(a.ReiseZeitenGleichzeitig), 1, 64)
	p.zahl("auskunft.reise_einzeln_gleichzeitig", int64(a.ReiseGleichzeitig), 1, 64)
	p.zahl("auskunft.reise_zeiten_speicher", int64(a.ReiseZeitenSpeicher), 1, 1_000_000)
	p.zahl("auskunft.reise_einzeln_speicher_mb", int64(a.ReiseEinzelnSpeicherMB), 0, 4096)
	p.dauer("auskunft.cache_laufend", a.CacheLaufend, 0, time.Hour)
	p.dauer("auskunft.cache_laufend_veraltet", a.CacheLaufendVeraltet, 0, time.Hour)
	p.dauer("auskunft.cache_abgeschlossen", a.CacheAbgeschlossen, 0, 365*24*time.Hour)
	p.dauer("auskunft.cache_abgeschlossen_veraltet", a.CacheAbgeschlossenAlt, 0, 365*24*time.Hour)
	p.zahl("auskunft.antworten_gepackt_mb", int64(a.AntwortenGepacktMB), 0, 4096)
	p.zahl("auskunft.reise_zeiten_auftraege", int64(a.ReiseZeitenAuftraege), 1, 1000)
	p.dauer("auskunft.reise_zeiten_frist", a.ReiseZeitenFrist, time.Minute, 24*time.Hour)
	p.dauer("auskunft.reise_zeiten_verlassen", a.ReiseZeitenVerlassen, 0, 24*time.Hour)
	p.dauer("auskunft.reise_zeiten_nachlauf", a.ReiseZeitenNachlauf, 0, 24*time.Hour)
	p.dauer("auskunft.reise_zeiten_abschnitt", a.ReiseZeitenAbschnitt, 100*time.Millisecond, 10*time.Minute)
	p.zahl("auskunft.reise_zeiten_stand", int64(a.ReiseZeitenStand), 1, 1_000_000)
	p.dauer("auskunft.reise_zeiten_aufbewahrung", a.ReiseZeitenAufbewahrung, 24*time.Hour, 3660*24*time.Hour)
	p.zahl("auskunft.reise_zeiten_nacht_stunde", int64(a.ReiseZeitenNachtStunde), -1, 23)
	if len(a.PrognoseStufenMin) == 0 {
		p.melde("auskunft.prognose_stufen_min ist leer. Mindestens einen Vorlauf in Minuten eintragen, etwa [15].")
	}
	for _, m := range a.PrognoseStufenMin {
		p.zahl("auskunft.prognose_stufen_min", int64(m), 1, 600)
	}
	p.zahl("auskunft.prognose_stichprobe", int64(a.PrognoseStichprobe), 100, 10_000_000)
	p.zahl("auskunft.prognose_min_halte", int64(a.PrognoseMinHalte), 1, 1_000_000)
	p.dauer("auskunft.anschluss_umstieg", a.AnschlussUmstieg, 0, time.Hour)
	p.dauer("auskunft.anschluss_fenster", a.AnschlussFenster, a.AnschlussUmstieg.D()+time.Minute, 6*time.Hour)
	if len(a.AnschlussVerkehr) == 0 {
		p.melde("auskunft.anschluss_verkehr ist leer. Mindestens eine Verkehrsklasse eintragen, etwa [\"zug\"].")
	}
	for _, v := range a.AnschlussVerkehr {
		p.eins("auskunft.anschluss_verkehr", v, "zug", "sbahn", "stadtbahn", "bus", "faehre", "sonst")
	}
	p.zahl("auskunft.anschluss_mindestzahl", int64(a.AnschlussMindestzahl), 1, 10_000)
	p.zahl("auskunft.anschluss_paare", int64(a.AnschlussPaare), 1, 500)
	p.zahl("auskunft.anschluss_max_tage", int64(a.AnschlussMaxTage), 1, 31)
	p.zahl("auskunft.tafel_zeilen", int64(a.TafelZeilen), 1, 500)
	p.dauer("auskunft.tafel_rueckschau", a.TafelRueckschau, 0, 24*time.Hour)
	p.dauer("auskunft.tafel_fenster", a.TafelFenster, 10*time.Minute, 48*time.Hour)
	p.dauer("auskunft.tafel_nachlauf", a.TafelNachlauf, 0, 6*time.Hour)
	p.zahl("auskunft.tafel_ueber", int64(a.TafelUeber), 0, 20)
	if a.KorridorFaktor != 0 {
		p.kommazahl("auskunft.korridor_faktor", a.KorridorFaktor, 1, 10)
	}
	p.zahl("auskunft.korridor_rand_m", int64(a.KorridorRand), 0, 2_000_000)
	p.zahl("auskunft.zugang_radius", int64(a.ZugangRadius), 50, 20000)
	p.zahl("auskunft.zugang_max", int64(a.ZugangMax), 1, 200)
	p.zahl("auskunft.max_neuplanungen", int64(a.MaxNeuplanungen), 0, 100)
	p.url("auskunft.photon_url", a.PhotonURL)
	for _, w := range a.StoerungsWoerter {
		if strings.TrimSpace(w) == "" {
			p.melde("auskunft.stoerungs_woerter enthält ein leeres Wort. Leere Einträge entfernen.")
		}
	}
	if _, err := url.ParseQuery(a.PhotonParameter); err != nil {
		p.melde("auskunft.photon_parameter = %q ist keine gültige Abfragezeichenkette (a=1&b=2): %v", a.PhotonParameter, err)
	}
	p.dauer("auskunft.geo_zeitlimit", a.GeoZeitlimit, time.Second, 2*time.Minute)
	p.dauer("auskunft.karte_fenster", a.KarteFenster, time.Minute, 6*time.Hour)
	p.dauer("auskunft.karte_abspielen_schritt", a.KarteAbspielenSchritt, time.Minute, 6*time.Hour)
	p.dauer("auskunft.karte_abspielen_takt", a.KarteAbspielenTakt, 500*time.Millisecond, time.Minute)
	p.zahl("auskunft.karte_max_objekte", int64(a.KarteMaxObjekte), 100, 1_000_000)
	p.zahl("auskunft.karte_zwischenspeicher_mb", int64(a.KarteZwischenspeicherMB), 0, 8192)
	p.zahl("auskunft.karte_rechenkerne", int64(a.KarteRechenkerne), 1, 64)
	p.zahl("auskunft.karte_rand_prozent", int64(a.KarteRandProzent), 0, 300)
	p.dauer("auskunft.startseite_takt", a.StartseiteTakt, 10*time.Second, 24*time.Hour)
	p.dauer("auskunft.live_takt", a.LiveTakt, time.Second, time.Minute)
	if a.DatenstandTakt != 0 {
		p.dauer("auskunft.datenstand_takt", a.DatenstandTakt, 10*time.Second, time.Hour)
	}
	p.dauer("auskunft.live_fenster", a.LiveFenster, 5*time.Second, 10*time.Minute)
	p.dauer("auskunft.live_ruhe", a.LiveRuhe, 0, time.Hour)
	if a.LiveFenster.D() < a.LiveTakt.D() {
		p.melde("auskunft.live_fenster = %s ist kürzer als auskunft.live_takt = %s. Das Fenster muss mindestens so lang sein wie der Takt, sonst fehlt der Bezug der Rate.", a.LiveFenster.D(), a.LiveTakt.D())
	}
	p.zahl("auskunft.startseite_tage", int64(a.StartseiteTage), 1, 90)
	p.dauer("auskunft.startseite_toleranz", a.StartseiteToleranz, 0, time.Hour)
	if len(a.Gattungen) > 200 {
		p.melde("auskunft.gattungen hat %d Einträge; höchstens 200 eintragen.", len(a.Gattungen))
	}
	if _, err := gattung.Lies(a.Gattungen); err != nil {
		p.melde("auskunft.gattungen: %v", err)
	}
	if len(a.KarteStile) == 0 {
		p.melde("auskunft.karte_stile ist leer. Mindestens eine Grundkarte eintragen, etwa \"OpenFreeMap hell|https://tiles.openfreemap.org/styles/positron\".")
	}
	stilNamen := map[string]bool{}
	for _, s := range a.KarteStile {
		name, adresse, ok := strings.Cut(s, "|")
		if !ok || strings.TrimSpace(name) == "" {
			p.melde("auskunft.karte_stile: Eintrag %q braucht die Form \"Name|Stil-URL\", etwa \"OpenFreeMap hell|https://tiles.openfreemap.org/styles/positron\".", s)
			continue
		}
		p.url("auskunft.karte_stile ("+strings.TrimSpace(name)+")", strings.TrimSpace(adresse))
		stilNamen[strings.TrimSpace(name)] = true
	}
	if a.KarteSprache != "" && !regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z]{2,4})?$`).MatchString(a.KarteSprache) {
		p.melde("auskunft.karte_sprache = %q ist kein Sprachkürzel. Zwei oder drei Kleinbuchstaben eintragen, etwa \"de\" oder \"en\", oder leer lassen.", a.KarteSprache)
	}
	for _, o := range a.KarteOrtsnamen {
		if strings.TrimSpace(o) == "" {
			p.melde("auskunft.karte_ortsnamen enthält einen leeren Eintrag. Namen der Quell-Ebene eintragen, etwa \"place\".")
		}
	}
	if a.KarteStilDunkel != "" && !stilNamen[a.KarteStilDunkel] {
		p.melde("auskunft.karte_stil_dunkel = %q steht nicht in auskunft.karte_stile. Einen der Namen dort eintragen oder leer lassen.", a.KarteStilDunkel)
	}
	p.url("auskunft.karte_bibliothek", a.KarteBibliothek)
	p.zahl("auskunft.karte_bahn_bis_zoom", int64(a.KarteBahnBisZoom), 0, 22)
	for _, k := range a.KarteStreckeKlassen {
		p.eins("auskunft.karte_strecke_klassen", k, "zug", "sbahn", "stadtbahn", "bus", "faehre", "sonst")
	}
	p.zahl("auskunft.karte_strecke_ab", int64(a.KarteStreckeAb), 100, 1_000_000)
	p.zahl("auskunft.karte_strecke_umweg", int64(a.KarteStreckeUmweg), 100, 300)
	p.zahl("auskunft.karte_strecken_bis_zoom", int64(a.KarteStreckenBisZoom), 0, 22)
	p.zahl("auskunft.karte_halt_max_fahrten", int64(a.KarteHaltMaxFahrten), 10, 10_000)
	for i, z := range a.KarteGleiseAbZoom {
		p.zahl("auskunft.karte_gleise_ab_zoom", int64(z), 0, 22)
		if i > 0 && z >= a.KarteGleiseAbZoom[i-1] {
			p.melde("auskunft.karte_gleise_ab_zoom muss absteigen (feine Stufe bei großer Zoomstufe zuerst), etwa [12, 9]; %d folgt auf %d.", z, a.KarteGleiseAbZoom[i-1])
		}
	}
	p.dauer("auskunft.karte_gleise_pruefen", a.KarteGleisePruefen, time.Second, 24*time.Hour)
	p.dauer("auskunft.karte_fahrzeuge_takt", a.KarteFahrzeugeTakt, 5*time.Second, 5*time.Minute)
	p.dauer("auskunft.karte_fahrzeuge_ruhe", a.KarteFahrzeugeRuhe, 0, time.Hour)
	p.dauer("auskunft.karte_steht_ab", a.KarteStehtAb, 0, 2*time.Hour)
	p.zahl("auskunft.karte_suche_anzahl", int64(a.KarteSucheAnzahl), 1, 50)
	p.zahl("auskunft.karte_fahrzeuge_mb", int64(a.KarteFahrzeugeMB), 0, 4096)
	if _, err := a.FahrzeugStufen(); err != nil {
		p.melde("%s", err.Error())
	}
	p.dauer("auskunft.karte_lade_leiste_ab", a.KarteLadeLeisteAb, 0, 10*time.Second)
	p.dauer("auskunft.karte_lade_hinweis_ab", a.KarteLadeHinweisAb, 0, 5*time.Minute)
	p.url("auskunft.nina_url", a.NinaURL)
	for _, q := range a.NinaQuellen {
		p.eins("auskunft.nina_quellen", q, "mowas", "dwd", "lhp", "police", "katwarn", "biwapp")
	}
	p.dauer("auskunft.nina_abstand", a.NinaAbstand, 30*time.Second, 24*time.Hour)
	p.zahl("auskunft.baustellen_linien_ab_zoom", int64(a.BaustellenLinienAb), 0, 22)
	p.zahl("auskunft.nina_max", int64(a.NinaMax), 1, 5000)
	for _, d := range a.BaustellenDienste {
		p.eins("auskunft.baustellen_dienste", d, "roadworks", "closure", "warning", "electric_charging_station", "parking_lorry", "webcam")
	}

	w := e.Waechter
	p.url("waechter.prometheus", w.Prometheus)
	p.dauer("waechter.takt", w.Takt, time.Second, time.Hour)
	p.dauer("waechter.umbau_hoechstens", w.UmbauHoechstens, time.Minute, 24*time.Hour)
	p.dauer("waechter.nachlauf", w.Nachlauf, 0, 24*time.Hour)
	p.dauer("waechter.entwarnung_nach", w.EntwarnungNach, 0, 24*time.Hour)
	p.dauer("waechter.prometheus_fehlt_nach", w.PrometheusFehltNach, 0, 24*time.Hour)
	if w.Ordner == "" {
		p.melde("waechter.ordner ist leer. Verzeichnis für den Stand der Störungen angeben, etwa /waechter.")
	}

	b := e.Benachrichtigung
	p.dauer("benachrichtigung.wiederholsperre", b.Wiederholsperre, time.Minute, 7*24*time.Hour)
	p.dauer("benachrichtigung.stillstand_nach", b.StillstandNach, time.Minute, 7*24*time.Hour)
	p.dauer("benachrichtigung.stillstand_pruefabstand", b.StillstandPruefabstand, 10*time.Second, 24*time.Hour)
	p.dauer("benachrichtigung.stillstand_rueckschau", b.StillstandRueckschau, b.StillstandNach.D(), 30*24*time.Hour)
	for _, q := range b.StillstandQuellen {
		if _, ok := e.Quellen[q]; !ok {
			p.melde("benachrichtigung.stillstand_quellen: %q ist keine Quelle. Namen aus [quellen.*] eintragen, etwa \"vbb_rt\".", q)
		}
	}
	for _, q := range slices.Sorted(maps.Keys(b.StillstandNachJeQuelle)) {
		name := "benachrichtigung.stillstand_nach_je_quelle." + q
		if !slices.Contains(b.StillstandQuellen, q) {
			p.melde("%s: %q steht nicht in benachrichtigung.stillstand_quellen, die Schwelle bliebe wirkungslos. Die Quelle dort ergänzen oder den Eintrag entfernen.", name, q)
		}
		d := b.StillstandNachJeQuelle[q]
		p.dauer(name, d, time.Minute, 7*24*time.Hour)
		if d.D() > b.StillstandRueckschau.D() {
			p.melde("%s = %s ist länger als benachrichtigung.stillstand_rueckschau = %s. Die Rückschau auf mindestens %s anheben.", name, d.D(), b.StillstandRueckschau.D(), d.D())
		}
	}
	for _, ziel := range b.Ziele {
		art, wert, _ := strings.Cut(ziel, ":")
		switch art {
		case "ntfy":
			p.url("benachrichtigung.ziele "+ziel, wert)
		case "mail":
			if !strings.Contains(wert, "@") {
				p.melde("benachrichtigung.ziele %q enthält keine gültige Mailadresse.", ziel)
			}
			if b.SMTPServer == "" || b.SMTPAbsender == "" {
				p.melde("benachrichtigung.ziele %q braucht benachrichtigung.smtp_server (host:port) und benachrichtigung.smtp_absender.", ziel)
			}
		default:
			p.melde("benachrichtigung.ziele %q ist unbekannt. Erlaubt sind ntfy:<Thema-URL> und mail:<Adresse>.", ziel)
		}
	}

	p.umwelt(e.Umwelt)

	for _, name := range e.QuellenNamen() {
		q := e.Quellen[name]
		pr := "quellen." + name
		p.eins(pr+".art", q.Art, "einfach", "iris", "vorlage", "gbfs", "zeitreihe", "pegelonline", "smard")
		p.zerlegung(pr+".zerlegung", q.Zerlegung)
		p.eins(pr+".kompression", q.Kompression, "zstd", "keine")
		p.eins(pr+".format", q.Format, Formate...)
		p.eins(pr+".zugang", q.Zugang, "", "db")
		p.dauer(pr+".intervall", q.Intervall, time.Second, 24*time.Hour)
		p.zeitplan(pr, q)
		p.eins(pr+".nachtrag_kuerzen", q.NachtragKuerzen, "", "csv")
		if q.NachtragIndexURL != "" {
			p.url(pr+".nachtrag_index_url", q.NachtragIndexURL)
		}
		for _, u := range q.NachtragURLs {
			p.url(pr+".nachtrag_urls", strings.ReplaceAll(u, "{schluessel}", "x"))
		}
		if q.Art == "zeitreihe" {
			p.dauer(pr+".schritt", q.Schritt, time.Minute, 31*24*time.Hour)
			p.dauer(pr+".verzug", q.Verzug, 0, 31*24*time.Hour)
			// ein Strom gelingt frühestens verzug nach seinem Zeitpunkt und fällt rohspeicher.zustand_behalten danach aus
			// dem Gedächtnis; läge er dann noch im Fenster, käme er ein zweites Mal
			p.dauer(pr+".rueckschau", q.Rueckschau, q.Verzug.D()+q.Intervall.D(), max(q.Verzug.D()+e.Rohspeicher.ZustandBehalten.D()-q.Schritt.D(), q.Verzug.D()+q.Intervall.D()))
			if q.Aktiv && len(q.URLs) == 0 {
				p.melde("%s ist aktiv, hat aber keine Adresse. %s.urls mit {JJJJ}, {MM}, {TT}, {hh} eintragen.", pr, pr)
			}
			for _, u := range q.URLs {
				if !strings.Contains(u, "{") {
					p.melde("%s.urls enthält %q ohne Platzhalter für die Zeit. Jede Datei einer Zeitreihe braucht {JJJJ}, {MM}, {TT} oder {hh}.", pr, u)
				}
				p.url(pr+".urls", zeitPlatzhalterLeer.Replace(u))
			}
		}
		if q.Art == "smard" {
			if q.Aktiv {
				p.url(pr+".basis_url", q.BasisURL)
			}
			if len(q.Zeitreihen) == 0 {
				p.melde("%s.zeitreihen ist leer. Filter von SMARD eintragen, etwa [\"410\"] für die Netzlast.", pr)
			}
		}
		if q.Art == "pegelonline" {
			p.dauer(pr+".index_abstand", q.IndexAbstand, time.Minute, 7*24*time.Hour)
			if q.Aktiv {
				p.url(pr+".index_url", q.IndexURL)
				p.url(pr+".basis_url", q.BasisURL)
			}
			if len(q.Zeitreihen) == 0 {
				p.melde("%s.zeitreihen ist leer. Kürzel der Zeitreihen eintragen, etwa [\"W\", \"Q\"].", pr)
			}
			if q.Erstabruf == "" || q.Folgeabruf == "" {
				p.melde("%s.erstabruf und %s.folgeabruf brauchen einen Zeitraum nach ISO 8601, etwa \"P31D\" und \"P2D\".", pr, pr)
			}
		}
		if q.MaxAntwortGroesse != 0 {
			p.zahl(pr+".max_antwort_groesse", q.MaxAntwortGroesse, 1<<10, 3<<30)
		}
		p.zahl(pr+".budget_pro_tag", int64(q.BudgetProTag), 0, 100_000_000)
		p.zahl(pr+".max_pro_minute", int64(q.MaxProMinute), 0, 1_000_000)
		p.zahl(pr+".wiederholungen", int64(q.Wiederholungen), 0, 20)
		p.dauer(pr+".wiederholungs_pause", q.WiederholungsPause, 100*time.Millisecond, 10*time.Minute)
		p.zahl(pr+".schutzschalter_nach", int64(q.SchutzschalterNach), 1, 100)
		p.dauer(pr+".schutzschalter_pause", q.SchutzschalterPause, 10*time.Second, 6*time.Hour)
		for _, u := range q.URLs {
			p.url(pr+".urls", strings.ReplaceAll(u, "{schluessel}", "x"))
		}
		if q.AntwortAbgleich && q.InhaltAbgleich {
			p.melde("%s: antwort_abgleich und inhalt_abgleich schließen sich aus. Für ZIP-Quellen inhalt_abgleich, für Echtzeit antwort_abgleich verwenden.", pr)
		}
		if q.InhaltAbgleich && q.Zerlegung != "zip" {
			p.melde("%s.inhalt_abgleich gilt nur für ZIP-Antworten. %s.zerlegung = \"zip\" setzen oder %s.inhalt_abgleich = false.", pr, pr, pr)
		}
		if q.Art == "einfach" && q.Aktiv && len(q.URLs) == 0 {
			p.melde("%s ist aktiv, hat aber keine Adresse. %s.urls eintragen oder %s.aktiv = false setzen.", pr, pr, pr)
		}
		if q.Art == "vorlage" {
			p.dauer(pr+".index_abstand", q.IndexAbstand, time.Minute, 7*24*time.Hour)
			if q.Rotieren {
				p.zahl(pr+".pro_takt", int64(q.ProTakt), 1, 1000)
			}
			if q.Aktiv {
				p.url(pr+".index_url", q.IndexURL)
				if len(q.URLs) == 0 {
					p.melde("%s ist aktiv, hat aber keine URL-Vorlage. %s.urls mit {schluessel} eintragen.", pr, pr)
				}
			}
			if m, err := regexp.Compile(q.IndexMuster); err != nil || m.NumSubexp() < 1 {
				p.melde("%s.index_muster = %q ist kein gültiger regulärer Ausdruck mit einer Klammergruppe für den Schlüssel, etwa \"(A[0-9]+)\".", pr, q.IndexMuster)
			}
			mitSchluessel := false
			for _, u := range q.URLs {
				mitSchluessel = mitSchluessel || strings.Contains(u, "{schluessel}")
			}
			if len(q.URLs) > 0 && !mitSchluessel {
				p.melde("%s.urls hat keine Vorlage mit {schluessel}. Adressen ohne {schluessel} kommen einmal je Takt dazu; mindestens eine braucht die Stelle für den Schlüssel.", pr)
			}
		}
		if q.Art == "gbfs" {
			p.dauer(pr+".index_abstand", q.IndexAbstand, time.Minute, 7*24*time.Hour)
			p.dauer(pr+".gbfs_selten_abstand", q.GBFSSeltenAbstand, time.Minute, 30*24*time.Hour)
			if q.Aktiv {
				p.url(pr+".index_url", q.IndexURL)
			}
			if len(q.GBFSLaender) == 0 {
				p.melde("%s.gbfs_laender ist leer. Ländercodes aus dem GBFS-Katalog eintragen, etwa [\"DE\"].", pr)
			}
			if len(q.GBFSHaeufig) == 0 {
				p.melde("%s.gbfs_haeufig ist leer. Feeds eintragen, die in jedem Takt abgerufen werden, etwa vehicle_status und station_status.", pr)
			}
		}
		if q.Art == "iris" {
			p.eins(pr+".bahnhofsfilter", q.Bahnhofsfilter, "db", "alle")
			p.zahl(pr+".pro_takt", int64(q.ProTakt), 1, 1000)
			p.zahl(pr+".plan_vorlauf_stunden", int64(q.PlanVorlaufStunden), 0, 16) // IRIS kennt den Plan 18 Stunden im Voraus
			p.zahl(pr+".gross_ab", int64(q.GrossAb), 1, 1000)
			p.dauer(pr+".gross_abstand", q.GrossAbstand, 30*time.Second, time.Hour)
			p.dauer(pr+".voll_abstand", q.VollAbstand, time.Minute, time.Hour)
			p.dauer(pr+".vor_halt", q.VorHalt, 0, time.Hour)
			p.dauer(pr+".hoechst_abstand", q.HoechstAbstand, time.Minute, 6*time.Hour)
			p.dauer(pr+".ruhe_abstand", q.RuheAbstand, time.Minute, 6*time.Hour)
			p.dauer(pr+".bahnhofsliste_abstand", q.BahnhofslisteAbstand, time.Minute, 7*24*time.Hour)
			if q.Aktiv {
				p.url(pr+".basis_url", q.BasisURL)
				if len(q.Bahnhofsliste) == 0 {
					p.melde("%s.bahnhofsliste ist leer. \"stada\" für alle Bahnhöfe oder EVA-Nummern eintragen.", pr)
				}
			}
			for _, x := range q.Bahnhofsliste {
				switch {
				case x == "stada":
					p.url(pr+".stada_url", q.StadaURL)
				case x == "iris":
				case len(x) < 1 || len(x) > 9 || strings.Trim(x, "0123456789") != "":
					p.melde("%s.bahnhofsliste enthält %q. Erlaubt sind \"iris\" (alle Stationen aus IRIS), \"stada\" (Bahnhöfe aus StaDa) und EVA-Nummern.", pr, x)
				}
			}
		}
	}

	if len(p.probleme) > 0 {
		return &PruefFehler{Probleme: p.probleme}
	}
	return nil
}

// PruefeZugaenge stellt sicher, dass aktive Quellen mit Zugang "db" ihre Zugangsdaten finden.
func (e Einstellungen) PruefeZugaenge(getenv func(string) string) error {
	var braucht []string
	for _, name := range e.QuellenNamen() {
		if q := e.Quellen[name]; q.Aktiv && q.Zugang == "db" {
			braucht = append(braucht, name)
		}
	}
	if len(braucht) == 0 {
		return nil
	}
	var fehlt []string
	for _, v := range []string{"DB_CLIENT_ID", "DB_API_KEY"} {
		if getenv(v) == "" {
			fehlt = append(fehlt, v)
		}
	}
	if len(fehlt) == 0 {
		return nil
	}
	return fmt.Errorf("Die Quellen %s brauchen einen Zugang zum DB API Marketplace. Es fehlen die Umgebungsvariablen %s. Werte aus dem DB API Marketplace in deploy/.env eintragen oder die Quellen mit aktiv = false abschalten.",
		strings.Join(braucht, ", "), strings.Join(fehlt, " und "))
}

// pruefeNetzdienst prüft die Einstellungen eines Netzdienstes (gleise, strassen) unter dem Namen n.
func pruefeNetzdienst(p *pruefer, n string, g Gleise) {
	if g.Aktiv {
		if len(g.OSMURLs) == 0 {
			p.melde("%s.osm_urls ist leer. Mindestens den Auszug Deutschland eintragen, etwa \"https://download.geofabrik.de/europe/germany-latest.osm.pbf\".", n)
		}
		namen := map[string]bool{}
		for _, u := range g.OSMURLs {
			p.url(n+".osm_urls", u)
			b := path.Base(u)
			if namen[b] {
				p.melde("%s.osm_urls: zwei Adressen enden auf %q; die Dateien würden sich überschreiben.", n, b)
			}
			namen[b] = true
		}
		if g.Pfad == "" || g.Datei == "" || g.NetzDatei == "" {
			p.melde("%[1]s.pfad, %[1]s.datei und %[1]s.netz_datei dürfen nicht leer sein, etwa \"/daten/gleise\", \"strecken.json.gz\" und \"gleisnetz.gob.zst\".", n)
		}
		p.dauer(n+".osm_alter", g.OSMAlter, time.Hour, 90*24*time.Hour)
		p.dauer(n+".takt", g.Takt, time.Minute, 7*24*time.Hour)
		p.dauer(n+".zeitlimit", g.Zeitlimit, time.Minute, 24*time.Hour)
		if g.Schluessel == "" {
			p.melde("%s.schluessel ist leer. Das OSM-Merkmal der Wege eintragen, etwa \"railway\" oder \"highway\".", n)
		}
		if len(g.Arten) == 0 {
			p.melde("%s.arten ist leer. Mindestens einen Wert des Merkmals schluessel eintragen, etwa \"rail\" bei railway oder \"residential\" bei highway.", n)
		}
		for _, k := range g.Klassen {
			p.eins(n+".klassen", k, "zug", "sbahn", "stadtbahn", "bus", "faehre", "sonst")
		}
		p.zahl(n+".fang", int64(g.Fang), 10, 2000)
		p.zahl(n+".kandidaten", int64(g.Kandidaten), 1, 50)
		p.zahl(n+".umweg", int64(g.Umweg), 100, 400)
		p.zahl(n+".fang_gewicht", int64(g.FangGewicht), 0, 100)
		p.klassen(n+".toleranzen", g.Toleranzen)
		p.zahl(n+".kerne", int64(g.Kerne), 1, 64)
		p.zahl(n+".bericht_suche", int64(g.BerichtSuche), 0, 100_000)
		for _, t := range g.PruefeTypen {
			p.zahl(n+".pruefe_typen", int64(t), 0, 1799)
		}
		if len(g.PruefeTypen) > 0 { // die Prüfung der Linien läuft nur mit Typen
			p.zahl(n+".pruefe_abstand", int64(g.PruefeAbstand), 10, 5000)
			p.zahl(n+".pruefe_anteil", int64(g.PruefeAnteil), 1, 100)
		}
		p.zahl(n+".ersatz_typ", int64(g.ErsatzTyp), 0, 1799)
		for _, x := range g.TypJeArt {
			if _, _, err := TypJeArtEintrag(x); err != nil {
				p.melde("%s.typ_je_art: %v", n, err)
			}
		}
	}
}

// pruefeAPI prüft [api].
func pruefeAPI(p *pruefer, a API) {
	if a.IPKopf != "" && !regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`).MatchString(a.IPKopf) {
		p.melde("api.ip_kopf = %q ist kein Name einer Kopfzeile. Etwa \"X-Forwarded-For\" oder leer lassen (Adresse der Verbindung).", a.IPKopf)
	}
	p.zahl("api.je_minute", int64(a.JeMinute), 1, 100_000)
	p.zahl("api.teuer_je_minute", int64(a.TeuerJeMinute), 1, 100_000)
	p.zahl("api.reisen_je_stunde", int64(a.ReisenJeStunde), 1, 100_000)
	p.zahl("api.gleichzeitig", int64(a.Gleichzeitig), 1, 1000)
	p.zahl("api.teuer_gleichzeitig", int64(a.TeuerGleichzeitig), 1, 1000)
	p.zahl("api.reisen_gleichzeitig", int64(a.ReisenGleichzeitig), 1, 100)
	p.dauer("api.warten", a.Warten, 0, time.Minute)
	p.dauer("api.reise_warten", a.ReiseWarten, time.Second, 5*time.Minute)
	p.dauer("api.reise_frist", a.ReiseFrist, 10*time.Second, time.Hour)
	p.zahl("api.besucher", int64(a.Besucher), 100, 10_000_000)
	p.zahl("api.max_tage", int64(a.MaxTage), 1, 3660)
	p.zahl("api.kerne", int64(a.Kerne), 1, 256)
	p.zahl("api.speicher_mb", int64(a.SpeicherMB), 0, 10_000)
}

// pruefeStatistik prüft [statistik].
func pruefeStatistik(p *pruefer, st Statistik) {
	p.dauer("statistik.takt", st.Takt, 5*time.Second, time.Hour)
	for n, muster := range map[string]string{"statistik.bots": st.Bots, "statistik.mobil": st.Mobil} {
		if _, err := regexp.Compile(muster); err != nil {
			p.melde("%s = %q ist kein gültiges Muster (%v). Ein Muster in der Schreibweise von Go (RE2) eintragen, etwa \"(?i)bot|crawl\".", n, muster, err)
		}
	}
	if len(st.Ereignisse) == 0 {
		p.melde("statistik.ereignisse ist leer. Mindestens eine Art eintragen, etwa [\"sicht\", \"suche\"], oder statistik.aktiv = false setzen.")
	}
	for _, a := range st.Ereignisse {
		if !regexp.MustCompile(`^[a-z0-9_]{1,32}$`).MatchString(a) {
			p.melde("statistik.ereignisse enthält %q. Arten bestehen aus Kleinbuchstaben, Ziffern und Unterstrich (1 bis 32 Zeichen).", a)
		}
	}
	p.zahl("statistik.schluessel_max", int64(st.SchluesselMax), 8, 500)
	p.zahl("statistik.je_minute", int64(st.JeMinute), 1, 10000)
	p.zahl("statistik.schluessel_je_tag", int64(st.SchluesselJeTag), 10, 1_000_000)
	p.zahl("statistik.aufbewahrung_tage", int64(st.Aufbewahrung), 1, 3650)
	p.zahl("statistik.tage", int64(st.Tage), 1, int64(st.Aufbewahrung))
	p.zahl("statistik.top", int64(st.Top), 1, 100)
	p.zahl("statistik.min_besucher", int64(st.MinBesucher), 1, 1000)
	if len(st.DauerStufen) == 0 || len(st.DauerStufen) > 8 {
		p.melde("statistik.dauer_stufen braucht 1 bis 8 aufsteigende Sekundenwerte, etwa [1, 5, 20]; eingetragen sind %d.", len(st.DauerStufen))
	}
	for i, s := range st.DauerStufen {
		if s < 1 || s > 3600 || (i > 0 && s <= st.DauerStufen[i-1]) {
			p.melde("statistik.dauer_stufen enthält %d. Die Werte steigen von 1 bis 3600 Sekunden auf, etwa [1, 5, 20].", s)
		}
	}
	for _, a := range st.Verteilungen {
		if !regexp.MustCompile(`^[a-z0-9_]{1,32}$`).MatchString(a) {
			p.melde("statistik.verteilungen enthält %q. Arten bestehen aus Kleinbuchstaben, Ziffern und Unterstrich (1 bis 32 Zeichen).", a)
		}
	}
	if st.IPKopf != "" && !regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`).MatchString(st.IPKopf) {
		p.melde("statistik.ip_kopf = %q ist kein Name einer Kopfzeile. Etwa \"X-Real-Ip\" oder leer lassen (Adresse der Verbindung).", st.IPKopf)
	}
}

// zeitPlatzhalterLeer ersetzt die Platzhalter einer Zeitreihe zum Prüfen der Adresse.
var zeitPlatzhalterLeer = strings.NewReplacer("{JJJJ}", "2026", "{JJ}", "26", "{MM}", "10", "{TT}", "06", "{hh}", "00", "{mm}", "00")

// Wochentage nennt die erlaubten Kürzel für quellen.<name>.wochentage, Montag zuerst.
var Wochentage = []string{"mo", "di", "mi", "do", "fr", "sa", "so"}

// zeitplan prüft uhrzeiten, wochentage und monate einer Quelle.
func (p *pruefer) zeitplan(pr string, q Quelle) {
	for _, u := range q.Uhrzeiten {
		if _, err := time.Parse("15:04", u); err != nil {
			p.melde("%s.uhrzeiten enthält %q. Erlaubt sind Uhrzeiten in UTC als \"HH:MM\", etwa \"01:30\".", pr, u)
		}
	}
	for _, w := range q.Wochentage {
		p.eins(pr+".wochentage", w, Wochentage...)
	}
	for _, m := range q.Monate {
		p.zahl(pr+".monate", int64(m), 1, 12)
	}
	if len(q.Uhrzeiten) == 0 && (len(q.Wochentage) > 0 || len(q.Monate) > 0) {
		p.melde("%s.wochentage und %s.monate gelten nur mit %s.uhrzeiten. Mindestens eine Uhrzeit eintragen.", pr, pr, pr)
	}
}

// umwelt prüft den Abschnitt [umwelt].
func (p *pruefer) umwelt(u Umwelt) {
	if _, err := time.Parse(time.DateOnly, u.Ab); err != nil {
		p.melde("umwelt.ab = %q ist kein Tag in der Form JJJJ-MM-TT, etwa \"2026-10-06\".", u.Ab)
	}
	p.dauer("umwelt.takt", u.Takt, time.Minute, 24*time.Hour)
	p.zahl("umwelt.kalender_vorlauf_tage", int64(u.KalenderVorlaufTage), 0, 3660)
	p.zahl("umwelt.bezug_tage", int64(u.BezugTage), 1, 60)
	for q, m := range u.BezugUmkreis {
		p.zahl("umwelt.bezug_umkreis."+q, int64(m), 100, 200_000)
	}
}
