package api

import (
	"context"
	"hash/maphash"
	"math"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

// Klassen der Grenze je Besucher.
const (
	klasseAlle  = iota // jede Frage
	klasseTeuer        // Datenbank oder ein Tag, der nicht im Speicher liegt
	klasseReise        // neue Rechnung einer Reise
	klassen
)

// besucher ist das Kurzzeichen eines Besuchers. Es entsteht aus seiner Adresse und einem Zufallswert, der nur im
// Arbeitsspeicher steht und mit dem Neustart wechselt; aus ihm lässt sich die Adresse nicht zurückrechnen.
type besucher uint64

// topf ist ein Eimer mit Marken: Er füllt sich gleichmäßig bis zu seiner Grenze, jede Frage nimmt eine heraus.
type topf struct {
	marken float64
	stand  time.Time
}

type konto struct {
	topf    [klassen]topf
	zuletzt time.Time

	reiseLaeuft bool      // seine Reise rechnet noch; so lange beginnt keine zweite, und das Konto bleibt
	reiseAb     time.Time // davor beginnt keine neue; rechnet noch eine: dann ist sie spätestens fertig
}

// zaehler begrenzt die Fragen je Besucher. Er hält höchstens e.Besucher Konten im Speicher.
type zaehler struct {
	saat   maphash.Seed
	ipKopf string
	voll   [klassen]float64 // so viele Marken fasst der Topf
	jeSek  [klassen]float64 // so viele kommen je Sekunde dazu
	max    int

	mu     sync.Mutex
	konten map[besucher]*konto
}

func neuerZaehler(e einstellungen.API) *zaehler {
	z := &zaehler{saat: maphash.MakeSeed(), ipKopf: e.IPKopf, max: e.Besucher, konten: map[besucher]*konto{}}
	z.voll = [klassen]float64{float64(e.JeMinute), float64(e.TeuerJeMinute), float64(e.ReisenJeStunde)}
	z.jeSek = [klassen]float64{z.voll[0] / 60, z.voll[1] / 60, z.voll[2] / 3600}
	return z
}

// besucher bestimmt das Kurzzeichen zur Anfrage: die erste Adresse der Kopfzeile api.ip_kopf, sonst die der Verbindung.
// Bei IPv6 zählt das Netz /64, denn so viele Adressen hat ein einzelner Anschluss.
func (z *zaehler) besucher(r *http.Request) besucher {
	adresse := ""
	if z.ipKopf != "" {
		adresse, _, _ = strings.Cut(r.Header.Get(z.ipKopf), ",")
		adresse = strings.TrimSpace(adresse)
	}
	if adresse == "" {
		adresse = r.RemoteAddr
		if h, _, err := net.SplitHostPort(adresse); err == nil {
			adresse = h
		}
	}
	if ip, err := netip.ParseAddr(adresse); err == nil {
		if ip = ip.Unmap(); ip.Is6() {
			if netz, err := ip.WithZone("").Prefix(64); err == nil {
				ip = netz.Addr()
			}
		}
		adresse = ip.String()
	}
	return besucher(maphash.String(z.saat, adresse))
}

// konto liefert das Konto eines Besuchers und legt es an, wenn es fehlt. Aufruf mit gehaltenem z.mu.
func (z *zaehler) konto(b besucher, jetzt time.Time) *konto {
	k := z.konten[b]
	if k == nil {
		if len(z.konten) >= z.max {
			z.raeume(jetzt)
		}
		k = &konto{}
		for i := range k.topf {
			k.topf[i] = topf{z.voll[i], jetzt}
		}
		z.konten[b] = k
	}
	return k
}

// Nach einer Reise wartet ein Besucher auf die nächste so lange, wie sie rechnete, mindestens und höchstens aber so lange. Alle
// anderen kommen nach 15 Sekunden wieder (ErrAusgelastet) und sind so vorher dran.
const (
	reisePauseMindestens = 20 * time.Second
	reisePauseHoechstens = 5 * time.Minute
)

// reisePause sagt, wie lange der Besucher noch auf seine nächste Reise wartet, 0: er darf. Rechnet noch eine, ist es geschätzt.
func (z *zaehler) reisePause(b besucher, jetzt time.Time) time.Duration {
	z.mu.Lock()
	defer z.mu.Unlock()
	k := z.konten[b]
	if k == nil {
		return 0
	}
	if k.reiseLaeuft {
		return max(reisePauseMindestens, k.reiseAb.Sub(jetzt))
	}
	return max(0, k.reiseAb.Sub(jetzt))
}

// reiseBeginnt und reiseEndet umschließen jede Rechnung einer Reise; die Pause beginnt mit ihrem Ende.
func (z *zaehler) reiseBeginnt(b besucher, jetzt time.Time, frist time.Duration) {
	z.mu.Lock()
	defer z.mu.Unlock()
	k := z.konto(b, jetzt)
	k.reiseLaeuft, k.reiseAb = true, jetzt.Add(frist)
}

func (z *zaehler) reiseEndet(b besucher, jetzt time.Time, dauer time.Duration) {
	z.mu.Lock()
	defer z.mu.Unlock()
	k := z.konto(b, jetzt)
	k.reiseLaeuft, k.reiseAb = false, jetzt.Add(min(max(dauer, reisePauseMindestens), reisePauseHoechstens))
}

// nimm zieht eine Marke der Klasse. Ist keine da, sagt warte, wann es wieder geht.
func (z *zaehler) nimm(b besucher, klasse int, jetzt time.Time) (warte time.Duration, ok bool) {
	z.mu.Lock()
	defer z.mu.Unlock()
	k := z.konto(b, jetzt)
	k.zuletzt = jetzt
	t := &k.topf[klasse]
	t.marken = min(z.voll[klasse], t.marken+jetzt.Sub(t.stand).Seconds()*z.jeSek[klasse])
	t.stand = jetzt
	if t.marken < 1 {
		return time.Duration(math.Ceil((1-t.marken)/z.jeSek[klasse])) * time.Second, false
	}
	t.marken--
	return 0, true
}

// gibZurueck legt eine Marke zurück, wenn die Frage aus Platzmangel ohne Antwort blieb.
func (z *zaehler) gibZurueck(b besucher, klasse int) {
	z.mu.Lock()
	defer z.mu.Unlock()
	if k := z.konten[b]; k != nil {
		k.topf[klasse].marken = min(z.voll[klasse], k.topf[klasse].marken+1)
	}
}

// raeume schafft Platz: erst Konten, die eine Minute still sind und keine Pause mehr haben, und wenn das nicht reicht, ein
// Zehntel nach Zufall. Wer so herausfällt, beginnt mit vollen Töpfen; dann schützen die Plätze (plaetze), die für alle zusammen
// gelten. Wessen Reise noch rechnet, der bleibt; das sind höchstens api.reisen_gleichzeitig.
func (z *zaehler) raeume(jetzt time.Time) {
	for b, k := range z.konten {
		if jetzt.Sub(k.zuletzt) > time.Minute && !jetzt.Before(k.reiseAb) && !k.reiseLaeuft {
			delete(z.konten, b)
		}
	}
	weg := len(z.konten) - z.max + max(1, z.max/10)
	for b, k := range z.konten {
		if weg <= 0 {
			return
		}
		if !k.reiseLaeuft {
			delete(z.konten, b)
			weg--
		}
	}
}

// plaetze begrenzen, wie viele Fragen die API zugleich beantwortet, über alle Besucher. Wer wartet, kommt der Reihe nach dran.
type plaetze struct {
	frei chan struct{}
	mu   sync.Mutex
	da   map[*platz]struct{} // belegte und ruhende
}

func neuePlaetze(n int) *plaetze {
	return &plaetze{frei: make(chan struct{}, n), da: map[*platz]struct{}{}}
}

// platz ist ein belegter Platz: Erst rechnet er, dann ruht er.
type platz struct {
	p         *plaetze
	seit, bis time.Time // bis: Ende der Ruhe, Nullzeit: er rechnet noch
	einmal    sync.Once
}

// stelleAn wartet höchstens frist, bis in reihe etwas frei ist, und belegt es. Wer nicht mehr fragt, belegt nichts, auch wenn er
// im selben Augenblick dran war.
func stelleAn(ctx context.Context, reihe chan struct{}, frist time.Duration) bool {
	if ctx.Err() != nil {
		return false
	}
	select {
	case reihe <- struct{}{}:
		return true
	default:
	}
	t := time.NewTimer(frist)
	defer t.Stop()
	select {
	case reihe <- struct{}{}:
	case <-t.C:
		return false
	case <-ctx.Done():
		return false
	}
	if ctx.Err() != nil {
		<-reihe
		return false
	}
	return true
}

// belege wartet höchstens frist auf einen Platz.
func (p *plaetze) belege(ctx context.Context, frist time.Duration) (*platz, bool) {
	if !stelleAn(ctx, p.frei, frist) {
		return nil, false
	}
	x := &platz{p: p, seit: time.Now()}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.da[x] = struct{}{}
	return x, true
}

// Ein Platz, der eine Antwort gerechnet hat, ruht ebenso lange: Auch wenn Programme ohne Pause fragen, bleibt der Seite je
// Platz die halbe Zeit. Kurze Antworten zählen nicht. Mehr als ruheHoechstens ruht er nie: Einen alten Tag zu laden dauert
// Minuten, und wer allein nacheinander fragt, soll die Ruhe innerhalb von api.warten (30 s) abwarten können.
const (
	ruheAb         = 20 * time.Millisecond
	ruheHoechstens = 20 * time.Second
)

// gibFrei lässt den Platz ruhen und gibt ihn dann her, danach läuft danach. Wer gefragt hat, wartet darauf nicht.
func (x *platz) gibFrei(danach func()) {
	x.einmal.Do(func() {
		weg := func() {
			x.p.mu.Lock()
			delete(x.p.da, x)
			x.p.mu.Unlock()
			<-x.p.frei
			danach()
		}
		d := time.Since(x.seit)
		if d <= ruheAb {
			weg()
			return
		}
		d = min(d, ruheHoechstens)
		x.p.mu.Lock()
		x.bis = time.Now().Add(d)
		x.p.mu.Unlock()
		time.AfterFunc(d, weg)
	})
}

// rest schätzt, wann der Platz frei ist: am Ende seiner Ruhe. Rechnet er noch, ruht er danach mindestens so lange, wie er schon
// rechnet. Aufruf mit gehaltenem p.mu.
func (x *platz) rest(jetzt time.Time) time.Duration {
	if x.bis.IsZero() {
		return min(jetzt.Sub(x.seit), ruheHoechstens)
	}
	return x.bis.Sub(jetzt)
}

// rest schätzt, wann der nächste Platz frei ist.
func (p *plaetze) rest() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	jetzt, r := time.Now(), ruheHoechstens
	for x := range p.da {
		r = min(r, x.rest(jetzt))
	}
	return r
}

// jeBesucher hat für jeden Besucher einen Platz: Seine teuren Fragen laufen nacheinander.
type jeBesucher struct {
	mu sync.Mutex
	m  map[besucher]*eigener
}

type eigener struct {
	dran chan struct{}
	n    int // Fragen, die an der Reihe sind oder darauf warten
}

// belege wartet höchstens frist, bis die vorige teure Frage des Besuchers fertig ist und ihr Platz geruht hat.
func (x *jeBesucher) belege(ctx context.Context, b besucher, frist time.Duration) (frei func(), ok bool) {
	x.mu.Lock()
	if x.m == nil {
		x.m = map[besucher]*eigener{}
	}
	e := x.m[b]
	if e == nil {
		e = &eigener{dran: make(chan struct{}, 1)}
		x.m[b] = e
	}
	e.n++
	x.mu.Unlock()
	weg := func() {
		x.mu.Lock()
		defer x.mu.Unlock()
		if e.n--; e.n == 0 {
			delete(x.m, b)
		}
	}
	if !stelleAn(ctx, e.dran, frist) {
		weg()
		return nil, false
	}
	return func() { <-e.dran; weg() }, true
}
