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

// nimm zieht eine Marke der Klasse. Ist keine da, sagt warte, wann es wieder geht.
func (z *zaehler) nimm(b besucher, klasse int, jetzt time.Time) (warte time.Duration, ok bool) {
	z.mu.Lock()
	defer z.mu.Unlock()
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

// raeume schafft Platz: erst Konten, die eine Minute still sind, und wenn das nicht reicht, ein Zehntel nach Zufall. Wer so
// herausfällt, beginnt mit vollen Töpfen; dann schützen die Plätze (plaetze), die für alle zusammen gelten.
func (z *zaehler) raeume(jetzt time.Time) {
	for b, k := range z.konten {
		if jetzt.Sub(k.zuletzt) > time.Minute {
			delete(z.konten, b)
		}
	}
	weg := len(z.konten) - z.max + max(1, z.max/10)
	for b := range z.konten {
		if weg <= 0 {
			return
		}
		delete(z.konten, b)
		weg--
	}
}

// plaetze begrenzen, wie viele Fragen die API zugleich beantwortet, über alle Besucher.
type plaetze chan struct{}

// belege wartet höchstens frist auf einen Platz.
func (p plaetze) belege(ctx context.Context, frist time.Duration) (frei func(), ok bool) {
	select {
	case p <- struct{}{}:
		return func() { <-p }, true
	default:
	}
	t := time.NewTimer(frist)
	defer t.Stop()
	select {
	case p <- struct{}{}:
		return func() { <-p }, true
	case <-t.C:
	case <-ctx.Done():
	}
	return nil, false
}

// jeBesucher hat für jeden Besucher einen Platz: Seine teuren Fragen laufen nacheinander.
type jeBesucher struct {
	mu sync.Mutex
	m  map[besucher]*eigener
}

type eigener struct {
	platz plaetze
	n     int // Fragen, die ihn halten oder auf ihn warten
}

// belege wartet höchstens frist, bis die vorige teure Frage des Besuchers fertig ist.
func (x *jeBesucher) belege(ctx context.Context, b besucher, frist time.Duration) (frei func(), ok bool) {
	x.mu.Lock()
	if x.m == nil {
		x.m = map[besucher]*eigener{}
	}
	e := x.m[b]
	if e == nil {
		e = &eigener{platz: make(plaetze, 1)}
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
	platzFrei, ok := e.platz.belege(ctx, frist)
	if !ok {
		weg()
		return nil, false
	}
	return func() { platzFrei(); weg() }, true
}
