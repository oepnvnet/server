// Package nutzung zählt, wie die öffentlichen Seiten genutzt werden: Besucher, Seitenaufrufe, Suchen, gefragte
// Verbindungen, Abfahrtstafeln, geteilte Links. Gezählt wird ohne Cookies und ohne gespeicherte Adressen: Ein Besucher
// ist ein Kurzzeichen aus Adresse und Browserkennung, gemischt mit einem Zufallswert, der nur im Arbeitsspeicher
// steht und mit dem Tag wechselt. Das Kurzzeichen verlässt den Arbeitsspeicher nie; in die Datenbank gehen nur Summen
// je Tag, Art und Schlüssel (Tabelle nutzung).
package nutzung

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/oepnvnet/server/internal/absturz"
)

// Schreiber nimmt die Summen entgegen (datenbank.ClickHouse).
type Schreiber interface {
	Schreibe(ctx context.Context, tabelle string, zeilen [][]any) error
}

// Optionen steuern den Zähler; sie kommen aus den Einstellungen unter [statistik].
type Optionen struct {
	Zone            *time.Location
	Takt            time.Duration
	IPKopf          string
	Bots, Mobil     *regexp.Regexp
	DNT             bool
	Ereignisse      []string
	SchluesselMax   int
	JeMinute        int
	SchluesselJeTag int
	DauerStufen     []time.Duration // Grenzen der Antwortzeiten, aufsteigend
	OhneDauer       []string        // Anfänge von Mustern („GET /assets/“), deren Antwortzeit nicht zählt
	Jetzt           func() time.Time
}

type schluessel struct{ art, name string }

type eintrag struct {
	anzahl, neu uint64              // Zähler seit dem Anfang des Tages und seit dem letzten Schreiben
	neueBes     uint64              // neue verschiedene Besucher seit dem letzten Schreiben
	besucher    map[string]struct{} // verschiedene Besucher des Tages (nur im Arbeitsspeicher)
}

type tagStand struct {
	salz  []byte
	eintr map[schluessel]*eintrag
	jeArt map[string]int
}

// Zaehler sammelt die Zahlen im Arbeitsspeicher und schreibt sie im Takt in die Datenbank.
type Zaehler struct {
	o       Optionen
	s       Schreiber
	log     *slog.Logger
	erlaubt map[string]bool

	mu   sync.Mutex
	tage map[string]*tagStand // Tag (Ortszeit) → Stand
	rate map[string][2]int64  // Besucher → Beginn der Minute (Unix), Meldungen darin
}

// Neu baut den Zähler. Ohne Schreiber (Tests) bleiben die Zahlen im Arbeitsspeicher.
func Neu(o Optionen, s Schreiber, log *slog.Logger) *Zaehler {
	if o.Jetzt == nil {
		o.Jetzt = time.Now
	}
	if o.Zone == nil {
		o.Zone = time.UTC
	}
	z := &Zaehler{o: o, s: s, log: log, erlaubt: map[string]bool{}, tage: map[string]*tagStand{}, rate: map[string][2]int64{}}
	for _, a := range o.Ereignisse {
		z.erlaubt[a] = true
	}
	return z
}

// Erlaubt meldet, ob die Seite Ereignisse dieser Art melden darf (statistik.ereignisse).
func (z *Zaehler) Erlaubt(art string) bool { return z.erlaubt[art] }

func (z *Zaehler) tag() *tagStand {
	t := z.o.Jetzt().In(z.o.Zone).Format(time.DateOnly)
	if s := z.tage[t]; s != nil {
		return s
	}
	salz := make([]byte, 32)
	rand.Read(salz)
	s := &tagStand{salz: salz, eintr: map[schluessel]*eintrag{}, jeArt: map[string]int{}}
	z.tage[t] = s
	return s
}

// Adresse liefert die Adresse des Besuchers: den Kopf statistik.ip_kopf, den der Proxy setzt (bei mehreren Adressen die
// erste), sonst die Adresse der Verbindung.
func (z *Zaehler) Adresse(r *http.Request) string {
	if k := z.o.IPKopf; k != "" {
		if v := strings.TrimSpace(strings.Split(r.Header.Get(k), ",")[0]); v != "" {
			return v
		}
	}
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

// Roboter meldet, ob die Browserkennung zu einem Roboter oder einer Link-Vorschau passt (statistik.bots).
func (z *Zaehler) Roboter(r *http.Request) bool {
	ua := r.UserAgent()
	return ua == "" || (z.o.Bots != nil && z.o.Bots.MatchString(ua))
}

// Besucher liefert das Kurzzeichen des Besuchers für heute. ok ist falsch bei Robotern und bei Besuchern, die „Do Not
// Track“ oder Global Privacy Control senden (statistik.dnt): Sie zählen nicht.
func (z *Zaehler) Besucher(r *http.Request) (id string, ok bool) {
	if z.Roboter(r) || (z.o.DNT && (r.Header.Get("DNT") == "1" || r.Header.Get("Sec-GPC") == "1")) {
		return "", false
	}
	z.mu.Lock()
	defer z.mu.Unlock()
	m := hmac.New(sha256.New, z.tag().salz)
	m.Write([]byte(z.Adresse(r) + "|" + r.UserAgent()))
	return hex.EncodeToString(m.Sum(nil)[:12]), true
}

// Mobil meldet, ob die Browserkennung zu einem Mobilgerät passt (statistik.mobil).
func (z *Zaehler) Mobil(r *http.Request) bool {
	return z.o.Mobil != nil && z.o.Mobil.MatchString(r.UserAgent())
}

// Gemeldet hält fest, dass der Besucher gerade eine Meldung der Seite sendet; falsch, wenn er mehr als
// statistik.je_minute Meldungen in der Minute schickt.
func (z *Zaehler) Gemeldet(besucher string) bool {
	z.mu.Lock()
	defer z.mu.Unlock()
	jetzt := z.o.Jetzt().Unix()
	r := z.rate[besucher]
	if jetzt-r[0] >= 60 {
		r = [2]int64{jetzt, 0}
	}
	r[1]++
	z.rate[besucher] = r
	return int(r[1]) <= z.o.JeMinute
}

// Schluessel bereinigt einen Schlüssel: Leerraum zusammengefasst, Steuerzeichen entfernt, auf statistik.schluessel_max
// Zeichen gekürzt. Leer: unbrauchbar.
func (z *Zaehler) Schluessel(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > z.o.SchluesselMax {
		s = strings.TrimSpace(string(r[:z.o.SchluesselMax]))
	}
	return s
}

// Zaehle zählt ein Ereignis. Mit besucher (Kurzzeichen aus Besucher) zählt es zugleich als Besuch dieser Art; ohne
// (leer) nur die Anzahl, etwa für Roboter. Neue Schlüssel einer Art über statistik.schluessel_je_tag hinaus zählen
// unter „andere“.
func (z *Zaehler) Zaehle(besucher, art, name string) {
	z.mu.Lock()
	defer z.mu.Unlock()
	t := z.tag()
	k := schluessel{art, name}
	if _, da := t.eintr[k]; !da {
		if t.jeArt[art] >= z.o.SchluesselJeTag {
			k.name = "andere"
		} else {
			t.jeArt[art]++
		}
	}
	e := t.eintr[k]
	if e == nil {
		e = &eintrag{besucher: map[string]struct{}{}}
		t.eintr[k] = e
	}
	e.anzahl++
	e.neu++
	if besucher != "" {
		if _, da := e.besucher[besucher]; !da {
			e.besucher[besucher] = struct{}{}
			e.neueBes++
		}
	}
}

// Seite zählt den Aufruf der Startseite: Besucher des Tages, Aufruf, Gerät und Herkunft der Verweisung. host ist der
// eigene Name der Seite; Verweise von ihm selbst zählen nicht.
func (z *Zaehler) Seite(besucher string, r *http.Request, host string) {
	z.Zaehle(besucher, "besucher", "")
	z.Zaehle("", "aufruf", "")
	t := z.o.Jetzt().In(z.o.Zone)
	z.Zaehle(besucher, "stunde", fmt.Sprintf("%02d", t.Hour()))
	z.Zaehle(besucher, "wochentag", strconv.Itoa((int(t.Weekday())+6)%7+1)) // 1 Montag bis 7 Sonntag
	z.Zaehle(besucher, "sprache", sprache(r.Header.Get("Accept-Language")))
	if z.Mobil(r) {
		z.Zaehle(besucher, "geraet", "Mobil")
	} else {
		z.Zaehle(besucher, "geraet", "Computer")
	}
	if u, err := url.Parse(r.Referer()); err == nil && u.Host != "" && !strings.EqualFold(u.Hostname(), host) {
		z.Zaehle(besucher, "herkunft", z.Schluessel(strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")))
	}
}

// schreibe sendet die Änderungen seit dem letzten Mal. Bei einem Fehler bleiben sie liegen und gehen beim nächsten Mal mit.
func (z *Zaehler) schreibe(ctx context.Context) error {
	z.mu.Lock()
	var zeilen [][]any
	type merk struct {
		e    *eintrag
		a, b uint64
	}
	var gemerkt []merk
	for tag, t := range z.tage {
		d, err := time.Parse(time.DateOnly, tag) // Mitternacht UTC: das Datum bleibt in der Spalte Date erhalten
		if err != nil {
			continue
		}
		for k, e := range t.eintr {
			if e.neu == 0 && e.neueBes == 0 {
				continue
			}
			zeilen = append(zeilen, []any{d, k.art, k.name, e.neu, e.neueBes})
			gemerkt = append(gemerkt, merk{e, e.neu, e.neueBes})
			e.neu, e.neueBes = 0, 0
		}
	}
	z.mu.Unlock()
	if len(zeilen) == 0 || z.s == nil {
		return nil
	}
	if err := absturz.Sicher(cmp.Or(z.log, slog.Default()), "Schreiben der Nutzungszahlen", func() error { return z.s.Schreibe(ctx, "nutzung", zeilen) }); err != nil {
		z.mu.Lock()
		for _, m := range gemerkt {
			m.e.neu += m.a
			m.e.neueBes += m.b
		}
		z.mu.Unlock()
		return err
	}
	return nil
}

// raeumeAuf vergisst die Stände vergangener Tage (nach der Schreibpause des Tageswechsels) und die Zähler der Minute.
func (z *Zaehler) raeumeAuf() {
	z.mu.Lock()
	defer z.mu.Unlock()
	heute := z.o.Jetzt().In(z.o.Zone)
	grenze := heute.Add(-2 * time.Hour).Format(time.DateOnly) // spät eingetroffene Ereignisse des Vortags zählen noch eine Weile
	for tag := range z.tage {
		if tag < grenze {
			delete(z.tage, tag)
		}
	}
	jetzt := z.o.Jetzt().Unix()
	for b, r := range z.rate {
		if jetzt-r[0] >= 120 {
			delete(z.rate, b)
		}
	}
}

// Lauf schreibt im Takt statistik.takt und einmal beim Beenden.
func (z *Zaehler) Lauf(ctx context.Context) {
	t := time.NewTicker(z.o.Takt)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			abschluss, stop := context.WithTimeout(context.Background(), 10*time.Second)
			if err := z.schreibe(abschluss); err != nil && z.log != nil {
				z.log.Warn("Nutzungszahlen beim Beenden nicht geschrieben", "fehler", err)
			}
			stop()
			return
		case <-t.C:
			if err := z.schreibe(ctx); err != nil && z.log != nil {
				z.log.Warn("Nutzungszahlen nicht geschrieben; sie gehen beim nächsten Mal mit", "fehler", err)
			}
			z.raeumeAuf()
		}
	}
}

// Leere schreibt sofort (Tests).
func (z *Zaehler) Leere(ctx context.Context) error { return z.schreibe(ctx) }

type kontextSchluessel struct{}

// MitBesucher legt das Kurzzeichen des Besuchers in den Kontext einer Anfrage.
func MitBesucher(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, kontextSchluessel{}, id)
}

// BesucherAus liest das Kurzzeichen aus dem Kontext; leer bei Robotern und ohne Zählung.
func BesucherAus(ctx context.Context) string {
	id, _ := ctx.Value(kontextSchluessel{}).(string)
	return id
}

var sprachMuster = regexp.MustCompile(`^[a-z]{2,3}`)

// sprache nennt die bevorzugte Sprache des Browsers als Kürzel („de“); ohne erkennbare Angabe „andere“.
func sprache(kopf string) string {
	k := strings.ToLower(strings.TrimSpace(strings.Split(kopf, ",")[0]))
	if m := sprachMuster.FindString(k); m != "" {
		return m
	}
	return "andere"
}

// Antwort zählt die Antwortzeit einer Anfrage nach Muster („POST /muster/zahlen“ ohne Methode im Namen) in einer Klasse
// (bis Stufe 1, bis Stufe 2 …) oder als „Fehler“ ab Status 500. Anfragen aus statistik.ohne_dauer zählen nicht.
func (z *Zaehler) Antwort(muster string, dauer time.Duration, status int) {
	if muster == "" {
		return
	}
	for _, p := range z.o.OhneDauer {
		if strings.HasPrefix(muster, p) {
			return
		}
	}
	pfad := muster
	if _, rest, ok := strings.Cut(muster, " "); ok {
		pfad = rest
	}
	klasse := "Fehler"
	if status < 500 {
		klasse = z.klasse(dauer)
	}
	z.Zaehle("", "antwort", pfad+"|"+klasse)
}

// klasse nennt die Klasse einer Antwortzeit nach statistik.dauer_stufen: „bis 1 s“, „1 bis 5 s“, „über 20 s“.
func (z *Zaehler) klasse(d time.Duration) string {
	vor := time.Duration(0)
	for _, s := range z.o.DauerStufen {
		if d <= s {
			if vor == 0 {
				return fmt.Sprintf("bis %g s", s.Seconds())
			}
			return fmt.Sprintf("%g bis %g s", vor.Seconds(), s.Seconds())
		}
		vor = s
	}
	return fmt.Sprintf("über %g s", vor.Seconds())
}
