package nutzung

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"
)

type merkSchreiber struct {
	zeilen [][]any
	fehler error
	kaputt bool // stürzt ab
}

func (m *merkSchreiber) Schreibe(_ context.Context, tabelle string, z [][]any) error {
	if tabelle != "nutzung" {
		return errors.New("falsche Tabelle " + tabelle)
	}
	if m.kaputt {
		panic("kaputt")
	}
	if m.fehler != nil {
		return m.fehler
	}
	m.zeilen = append(m.zeilen, z...)
	return nil
}

func bauen(t *testing.T, aendere func(*Optionen)) (*Zaehler, *merkSchreiber, *time.Time) {
	t.Helper()
	jetzt := time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC)
	o := Optionen{Zone: time.UTC, Takt: time.Minute, IPKopf: "X-Real-Ip", Bots: regexp.MustCompile(`(?i)bot|curl`), Mobil: regexp.MustCompile(`(?i)mobi|android`),
		DNT: true, Ereignisse: []string{"sicht", "suche"}, SchluesselMax: 20, JeMinute: 3, SchluesselJeTag: 2, Jetzt: func() time.Time { return jetzt }}
	if aendere != nil {
		aendere(&o)
	}
	s := &merkSchreiber{}
	return Neu(o, s, nil), s, &jetzt
}

func anfrage(ip, ua string, kopf ...string) *http.Request {
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("X-Real-Ip", ip)
	r.Header.Set("User-Agent", ua)
	for i := 0; i+1 < len(kopf); i += 2 {
		r.Header.Set(kopf[i], kopf[i+1])
	}
	return r
}

// summen fasst die geschriebenen Zeilen zu "tag|art|name" → anzahl/besucher zusammen.
func summen(s *merkSchreiber) map[string][2]uint64 {
	m := map[string][2]uint64{}
	for _, z := range s.zeilen {
		k := z[0].(time.Time).Format(time.DateOnly) + "|" + z[1].(string) + "|" + z[2].(string)
		v := m[k]
		v[0] += z[3].(uint64)
		v[1] += z[4].(uint64)
		m[k] = v
	}
	return m
}

// Ein Besucher zählt je Tag einmal, gleich oft er kommt; Roboter und „Do Not Track“ zählen nicht.
func TestBesucherUndAusnahmen(t *testing.T) {
	z, s, _ := bauen(t, nil)
	a, ok := z.Besucher(anfrage("1.2.3.4", "Mozilla Firefox"))
	b, _ := z.Besucher(anfrage("1.2.3.4", "Mozilla Firefox"))
	c, _ := z.Besucher(anfrage("5.6.7.8", "Mozilla Firefox"))
	if !ok || a != b || a == c || len(a) != 24 {
		t.Fatalf("Kurzzeichen: %q %q %q", a, b, c)
	}
	if strings.Contains(a, "1.2.3.4") {
		t.Fatal("die Adresse steht im Kurzzeichen")
	}
	for name, r := range map[string]*http.Request{"Roboter": anfrage("1.2.3.4", "Googlebot/2.1"), "curl": anfrage("1.2.3.4", "curl/8"), "ohne Kennung": anfrage("1.2.3.4", ""),
		"DNT": anfrage("1.2.3.4", "Firefox", "DNT", "1"), "GPC": anfrage("1.2.3.4", "Firefox", "Sec-GPC", "1")} {
		if _, ok := z.Besucher(r); ok {
			t.Errorf("%s zählt als Besucher", name)
		}
	}
	z.Seite(a, anfrage("1.2.3.4", "Android Mobile", "Referer", "https://www.example.org/seite?x=1"), "oepnv.net")
	z.Seite(a, anfrage("1.2.3.4", "Firefox", "Referer", "https://oepnv.net/"), "oepnv.net") // Verweis von sich selbst zählt nicht
	if err := z.Leere(context.Background()); err != nil {
		t.Fatal(err)
	}
	m := summen(s)
	if m["2026-10-13|besucher|"] != [2]uint64{2, 1} || m["2026-10-13|aufruf|"] != [2]uint64{2, 0} || m["2026-10-13|geraet|Mobil"] != [2]uint64{1, 1} ||
		m["2026-10-13|geraet|Computer"] != [2]uint64{1, 1} || m["2026-10-13|herkunft|example.org"] != [2]uint64{1, 1} || m["2026-10-13|herkunft|oepnv.net"][0] != 0 {
		t.Fatalf("Summen: %v", m)
	}
}

// Ohne ip_kopf gilt die Adresse der Verbindung; der Kopf nennt bei mehreren Adressen die erste.
func TestAdresse(t *testing.T) {
	z, _, _ := bauen(t, nil)
	r := anfrage("9.9.9.9, 172.30.0.10", "Firefox")
	if z.Adresse(r) != "9.9.9.9" {
		t.Fatalf("Kopf: %q", z.Adresse(r))
	}
	z, _, _ = bauen(t, func(o *Optionen) { o.IPKopf = "" })
	r.RemoteAddr = "7.7.7.7:5555"
	if z.Adresse(r) != "7.7.7.7" {
		t.Fatalf("Verbindung: %q", z.Adresse(r))
	}
}

// Der Zufallswert wechselt mit dem Tag: dieselbe Person hat am nächsten Tag ein anderes Kurzzeichen.
func TestKurzzeichenWechseltMitDemTag(t *testing.T) {
	z, _, jetzt := bauen(t, nil)
	heute, _ := z.Besucher(anfrage("1.2.3.4", "Firefox"))
	*jetzt = jetzt.Add(24 * time.Hour)
	morgen, _ := z.Besucher(anfrage("1.2.3.4", "Firefox"))
	if heute == morgen {
		t.Fatal("gleiches Kurzzeichen an zwei Tagen")
	}
}

// Geschrieben wird nur, was seit dem letzten Mal dazukam; ein Fehler lässt nichts verloren gehen.
func TestSchreibenMitDelta(t *testing.T) {
	z, s, _ := bauen(t, nil)
	z.Zaehle("a", "suche", "Köln Hbf")
	z.Zaehle("a", "suche", "Köln Hbf") // derselbe Besucher: zwei Suchen, ein Besucher
	z.Zaehle("b", "suche", "Köln Hbf")
	if err := z.Leere(context.Background()); err != nil {
		t.Fatal(err)
	}
	z.Zaehle("a", "suche", "Köln Hbf")
	z.Zaehle("c", "suche", "Köln Hbf")
	s.fehler = errors.New("Datenbank weg")
	if err := z.Leere(context.Background()); err == nil {
		t.Fatal("Fehler erwartet")
	}
	s.fehler, s.kaputt = nil, true
	if err := z.Leere(context.Background()); err == nil {
		t.Fatal("Fehler nach dem Absturz erwartet")
	}
	s.kaputt = false
	if err := z.Leere(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := z.Leere(context.Background()); err != nil { // nichts Neues: nichts schreiben
		t.Fatal(err)
	}
	if m := summen(s); m["2026-10-13|suche|Köln Hbf"] != [2]uint64{5, 3} || len(s.zeilen) != 2 {
		t.Fatalf("Summen: %v bei %d Zeilen", m, len(s.zeilen))
	}
}

// Grenzen: je Art nur statistik.schluessel_je_tag Namen, weitere zählen unter „andere“; Namen werden bereinigt und gekürzt.
func TestGrenzen(t *testing.T) {
	z, s, _ := bauen(t, nil)
	for _, n := range []string{"eins", "zwei", "drei", "vier"} {
		z.Zaehle("a", "suche", n)
	}
	z.Zaehle("a", "suche", "eins") // bekannter Name zählt weiter
	z.Leere(context.Background())
	m := summen(s)
	if m["2026-10-13|suche|eins"][0] != 2 || m["2026-10-13|suche|zwei"][0] != 1 || m["2026-10-13|suche|andere"][0] != 2 || len(m) != 3 {
		t.Fatalf("Namen: %v", m)
	}
	if n := z.Schluessel("  Köln \t\n Hbf\x00 "); n != "Köln Hbf" {
		t.Fatalf("bereinigt: %q", n)
	}
	if n := z.Schluessel("Ein sehr langer Name, der weit über die Grenze reicht"); len([]rune(n)) > 20 || n == "" {
		t.Fatalf("gekürzt: %q", n)
	}
	if z.Schluessel(" \n ") != "" {
		t.Fatal("leer bleibt leer")
	}
	if !z.Erlaubt("sicht") || z.Erlaubt("passwort") {
		t.Fatal("erlaubte Arten")
	}
}

// Mehr als statistik.je_minute Meldungen in der Minute werden abgewiesen, in der nächsten Minute geht es weiter.
func TestMeldeGrenze(t *testing.T) {
	z, _, jetzt := bauen(t, nil)
	var erg []bool
	for i := 0; i < 5; i++ {
		erg = append(erg, z.Gemeldet("a"))
	}
	*jetzt = jetzt.Add(61 * time.Second)
	erg = append(erg, z.Gemeldet("a"))
	if got := []bool{true, true, true, false, false, true}; len(erg) != 6 || !equal(erg, got) {
		t.Fatalf("Grenze: %v", erg)
	}
}

func equal(a, b []bool) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Roboter zählen nur als Anzahl, nie als Besucher; die Kennzeichnung im Kontext trägt das Kurzzeichen weiter.
func TestOhneBesucherUndKontext(t *testing.T) {
	z, s, _ := bauen(t, nil)
	z.Zaehle("", "teilen_vorschau", "")
	z.Zaehle("", "teilen_vorschau", "")
	z.Leere(context.Background())
	if m := summen(s); m["2026-10-13|teilen_vorschau|"] != [2]uint64{2, 0} {
		t.Fatalf("Summen: %v", m)
	}
	if BesucherAus(MitBesucher(context.Background(), "abc")) != "abc" || BesucherAus(context.Background()) != "" {
		t.Fatal("Kontext")
	}
	if !z.Roboter(anfrage("1.1.1.1", "Googlebot")) || z.Roboter(anfrage("1.1.1.1", "Firefox")) {
		t.Fatal("Roboter")
	}
}

// Die Zeilen tragen das Datum des Tages in Ortszeit als Mitternacht UTC.
func TestDatumInOrtszeit(t *testing.T) {
	berlin, _ := time.LoadLocation("Europe/Berlin")
	z, s, jetzt := bauen(t, func(o *Optionen) { o.Zone = berlin })
	*jetzt = time.Date(2026, 10, 13, 22, 30, 0, 0, time.UTC) // 00:30 am 14.10. in Berlin
	z.Zaehle("a", "sicht", "ueberblick")
	z.Leere(context.Background())
	var tage []string
	for _, r := range s.zeilen {
		tage = append(tage, r[0].(time.Time).Format(time.RFC3339))
	}
	sort.Strings(tage)
	if len(tage) != 1 || tage[0] != "2026-10-14T00:00:00Z" {
		t.Fatalf("Tag: %v", tage)
	}
}

// Stunde, Wochentag und Sprache kommen mit dem Aufruf der Startseite; die Stunde in Ortszeit.
func TestStundeWochentagSprache(t *testing.T) {
	berlin, _ := time.LoadLocation("Europe/Berlin")
	z, s, jetzt := bauen(t, func(o *Optionen) { o.Zone = berlin; o.SchluesselJeTag = 100 })
	*jetzt = time.Date(2026, 10, 13, 12, 30, 0, 0, time.UTC) // Dienstag, 14:30 in Berlin
	r := anfrage("1.2.3.4", "Firefox", "Accept-Language", "de-DE,de;q=0.9,en;q=0.8")
	id, _ := z.Besucher(r)
	z.Seite(id, r, "oepnv.net")
	r2 := anfrage("5.6.7.8", "Firefox", "Accept-Language", "*")
	id2, _ := z.Besucher(r2)
	z.Seite(id2, r2, "oepnv.net")
	z.Leere(context.Background())
	m := summen(s)
	if m["2026-10-13|stunde|14"][1] != 2 || m["2026-10-13|wochentag|2"][1] != 2 || m["2026-10-13|sprache|de"][1] != 1 || m["2026-10-13|sprache|andere"][1] != 1 {
		t.Fatalf("Summen: %v", m)
	}
}

// Antwortzeiten: Klassen nach statistik.dauer_stufen, Fehler ab Status 500, ausgenommene Muster zählen nicht.
func TestAntwortzeit(t *testing.T) {
	z, s, _ := bauen(t, func(o *Optionen) {
		o.SchluesselJeTag = 100
		o.DauerStufen = []time.Duration{time.Second, 5 * time.Second}
		o.OhneDauer = []string{"/", "GET /assets/"}
	})
	z.Antwort("GET /muster/zahlen", 300*time.Millisecond, 200)
	z.Antwort("GET /muster/zahlen", time.Second, 200) // genau an der Grenze: noch in der ersten Klasse
	z.Antwort("GET /muster/zahlen", 3*time.Second, 200)
	z.Antwort("GET /muster/zahlen", 9*time.Second, 200)
	z.Antwort("GET /muster/zahlen", time.Second, 503)
	z.Antwort("GET /muster/zahlen", time.Second, 404) // Eingabefehler der Besucher: keine Störung, zählt nach der Zeit
	z.Antwort("GET /assets/", time.Second, 200)       // ausgenommen
	z.Antwort("", time.Second, 200)                   // kein Muster (nicht gefunden)
	z.Antwort("/", time.Second, 404)                  // Muster ohne Methode: unbekannte Adressen
	z.Leere(context.Background())
	m := summen(s)
	for k, soll := range map[string]uint64{"bis 1 s": 3, "1 bis 5 s": 1, "über 5 s": 1, "Fehler": 1} {
		if m["2026-10-13|antwort|/muster/zahlen|"+k][0] != soll {
			t.Errorf("%s: %v", k, m)
		}
	}
	if len(m) != 4 {
		t.Errorf("zu viele Schlüssel: %v", m)
	}
}
