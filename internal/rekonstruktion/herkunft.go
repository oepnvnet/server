package rekonstruktion

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oepnvnet/server/internal/frische"
)

// Was aus Betriebstagen entsteht, ist vorläufig, solange sich einer davon noch ändern kann. Ob das so ist, entscheidet der Augenblick,
// in dem die Rechnung den Tag zum ersten Mal ansieht, nicht die Frage und nicht die Antwort: Ein alter Tag kann nach dem Laden noch
// offen sein, und ein offener schließt vielleicht, während die Rechnung läuft. Darum gibt es dafür nur einen Weg:
//
//   - tag und ganzerTag schreiben jede Zeitleiste, die sie herausgeben, in den Kontext (mitHerkunft).
//   - Ein Speicher legt die Herkunft neben das Ergebnis (merke). Ein vorläufiges gilt nur, bis sich einer seiner Tage ändert oder schließt.
//     Gleiche Fragen zur selben Zeit rechnen dort nur einmal.
//   - Scheitert eine Abfrage nebenbei (Gleise, Meldungen), meldet das vermisst. So ein Ergebnis bleibt in keinem Speicher.
//   - Alles andere, was eine Antwort außer den Tagen formt, ist Beiwerk: Fahrplan, Namen der Stationen und Gemeinden, Wege, Längen der
//     Fahrten, zurückgesetzte Fakten. Wer davon etwas lädt oder ersetzt, ruft danach BeiwerkNeu. Die Zahl steht in jedem ETag aus dem
//     Stand der Daten und neben jedem Ergebnis im Speicher. Keine Rechnung muss wissen, welches Beiwerk sie braucht.
//   - Lange Lebensdauer und ein ETag aus dem Stand der Daten kommen nur aus Auskunft.fest (kopf), nie aus dem Datum.
//
//   - Was hier trotzdem durchrutscht, etwa eine Änderung, die niemand meldet, hält höchstens eine Stunde (frische.Hoechstens): Jedes
//     Ergebnis im Speicher kennt den Beginn seiner ältesten Rechnung, und der ETag wechselt jede Stunde.
//
// Für immer in der Datenbank bleibt nur, was außerdem im Fahrplan steht (bleibt).

// tagStand ist die Fassung eines offenen Tages, die eine Rechnung sah. Kein Zeiger: Er hielte einen ersetzten Tag im Speicher.
type tagStand struct {
	d       Datum
	nr      uint64 // Zeitleiste.nr
	fassung int64  // Zeitleiste.fassung
}

// tagHerkunft sagt, aus welchen Betriebstagen ein Ergebnis entstand.
type tagHerkunft struct {
	tage  int        // so viele
	offen []tagStand // die davon noch nicht endgültig waren
	fehlt bool       // eine Angabe nebenbei war gerade nicht zu haben (vermisst)
	// ohneWege: Eine eingestellte Datei mit Wegen war noch nie lesbar. Anders als mit fehlt bleibt das Ergebnis im Speicher: Kommt die
	// Datei, steigt der Zähler des Beiwerks
	ohneWege bool
	seit     time.Time // Beginn der ältesten Rechnung darin
}

// fest meldet, dass sich das Ergebnis nicht mehr ändert. Ein Ergebnis ohne Betriebstage ist es nicht: Dafür gibt es andere Regeln.
func (h tagHerkunft) fest() bool { return h.tage > 0 && len(h.offen) == 0 && !h.fehlt && !h.ohneWege }

// sammler schreibt mit, was eine Rechnung liest, auch aus mehreren Goroutinen. ueber: Sie ist ein Teil einer größeren.
type sammler struct {
	mu    sync.Mutex
	h     tagHerkunft
	nrn   map[uint64]bool
	ueber *sammler
	// beiwerk ist der Zähler zu Beginn der Rechnung. Ist er am Ende höher, mischt sie vielleicht Altes und Neues.
	beiwerk uint64
}

type sammlerSchluessel struct{}

// mitHerkunft liefert einen Kontext, der ab hier mitschreibt.
func (a *Auskunft) mitHerkunft(ctx context.Context) (context.Context, *sammler) {
	ueber, _ := ctx.Value(sammlerSchluessel{}).(*sammler)
	s := &sammler{h: tagHerkunft{seit: a.jetzt()}, nrn: map[uint64]bool{}, ueber: ueber, beiwerk: a.beiwerk.Load()}
	return context.WithValue(ctx, sammlerSchluessel{}, s), s
}

func (s *sammler) herkunft() tagHerkunft {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.h
	h.offen = append([]tagStand(nil), h.offen...)
	return h
}

// fest meldet, dass sich die Antwort nicht mehr ändert: Alle Tage waren endgültig, das Beiwerk ist vollständig und noch dasselbe wie zu
// Beginn.
func (a *Auskunft) fest(s *sammler) bool {
	return s.herkunft().fest() && s.beiwerk == a.beiwerk.Load() && a.NamenStehen()
}

// BeiwerkNeu gehört hinter jede Stelle, die geltendes Beiwerk ablegt oder ersetzt: erst ablegen, dann rufen. Was zu einem Fahrplan
// entsteht, der nicht gilt, zählt nicht. Jedes Mal rechnet danach alles neu. Eine Rechnung, die danach beginnt,
// sieht das Neue; eine von davor bekommt weder den neuen ETag noch einen Platz im Speicher.
func (a *Auskunft) BeiwerkNeu() { a.beiwerk.Add(1) }

// Beiwerk ist der Zähler für Speicher außerhalb (Auswertungen, API).
func (a *Auskunft) Beiwerk() uint64 { return a.beiwerk.Load() }

// notiere hält z fest, wie es jetzt ist. Aufruf, bevor die Rechnung daraus liest.
func notiere(ctx context.Context, z *Zeitleiste) {
	s, _ := ctx.Value(sammlerSchluessel{}).(*sammler)
	if s == nil {
		return
	}
	x, fest := tagStand{z.Datum, z.nr, z.fassung.Load()}, z.endgueltig.Load()
	for ; s != nil; s = s.ueber {
		s.mu.Lock()
		if !s.nrn[z.nr] { // der erste Blick zählt
			s.nrn[z.nr] = true
			s.h.tage++
			if !fest {
				s.h.offen = append(s.h.offen, x)
			}
		}
		s.mu.Unlock()
	}
}

// vermisst hält fest, dass dem Ergebnis gerade eine Angabe fehlt, die später wieder da sein kann.
func vermisst(ctx context.Context) { uebernimm(ctx, tagHerkunft{fehlt: true}) }

// brauchtWege hält fest, dass das Ergebnis Wege zeigen soll, und ob ihre Datei fehlt.
func brauchtWege(ctx context.Context, fehlen bool) {
	if fehlen {
		uebernimm(ctx, tagHerkunft{ohneWege: true})
	}
}

// uebernimm rechnet die Herkunft eines gemerkten Ergebnisses der laufenden Rechnung zu, auch sein Alter: Was aus ihm entsteht, gilt
// nicht länger als es selbst.
func uebernimm(ctx context.Context, h tagHerkunft) {
	s, _ := ctx.Value(sammlerSchluessel{}).(*sammler)
	for ; s != nil; s = s.ueber {
		s.mu.Lock()
		s.h.tage += h.tage
		s.h.offen = append(s.h.offen, h.offen...)
		s.h.fehlt, s.h.ohneWege = s.h.fehlt || h.fehlt, s.h.ohneWege || h.ohneWege
		s.h.seit = frueher(s.h.seit, h.seit)
		s.mu.Unlock()
	}
}

// giltNoch meldet, ob ein Ergebnis noch dem entspricht, was die Auskunft weiß: immer, wenn es fest ist, sonst, solange seine offenen
// Tage im Speicher liegen und seither nichts dazukam.
func (a *Auskunft) giltNoch(h tagHerkunft) bool {
	return !a.einer(h, func(x tagStand, z *Zeitleiste) bool { return z == nil || z.nr != x.nr || z.fassung.Load() != x.fassung })
}

// schlossSeither meldet, ob einer der offenen Tage inzwischen endgültig ist. Liegt er nicht mehr im Speicher, kann das sein: Ein
// geschlossener Tag weicht dort zuerst.
func (a *Auskunft) schlossSeither(h tagHerkunft) bool {
	return a.einer(h, func(_ tagStand, z *Zeitleiste) bool { return z == nil || z.endgueltig.Load() })
}

func (a *Auskunft) einer(h tagHerkunft, trifft func(tagStand, *Zeitleiste) bool) bool {
	if len(h.offen) == 0 {
		return false
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	for _, x := range h.offen {
		if trifft(x, a.tage[x.d]) {
			return true
		}
	}
	return false
}

// gemerkt ist ein Ergebnis im Speicher.
type gemerkt[V any] struct {
	wert V
	aus  tagHerkunft
	// kurz: Der Schlüssel nennt die laufende Minute oder den laufenden Takt. Danach fragt niemand mehr nach dem Ergebnis, und bis dahin
	// gilt es für alle.
	kurz    bool
	beiwerk uint64 // Zähler zu Beginn der Rechnung
}

// nimm prüft ein gemerktes Ergebnis und rechnet seine Herkunft der laufenden Rechnung zu. Älter als frische.Hoechstens gilt keines.
func (x gemerkt[V]) nimm(ctx context.Context, a *Auskunft) bool {
	if a.jetzt().Sub(x.aus.seit) >= frische.Hoechstens || x.beiwerk != a.beiwerk.Load() || !x.kurz && !a.giltNoch(x.aus) {
		return false
	}
	uebernimm(ctx, x.aus)
	return true
}

// rechneGemerkt rechnet mit eigener Herkunft.
func rechneGemerkt[V any](ctx context.Context, a *Auskunft, kurz bool, rechne func(context.Context) (V, error)) (gemerkt[V], error) {
	ctx, s := a.mitHerkunft(ctx)
	w, err := rechne(ctx)
	return gemerkt[V]{w, s.herkunft(), kurz, s.beiwerk}, err
}

// rechnungen hält die Rechnungen, die gerade laufen: Gleiche Fragen zur selben Zeit teilen sich eine (merke).
type rechnungen[K comparable, V any] struct {
	mu sync.Mutex
	m  map[K]*rechnung[V]
}

// rechnung läuft, bis fertig geschlossen ist; dann stehen x und err fest.
type rechnung[V any] struct {
	fertig chan struct{}
	x      gemerkt[V]
	err    error
}

var errRechnungAbgestuerzt = errors.New("Die Rechnung ist abgestürzt.")

// beginne liefert die laufende Rechnung zu k, oder eine neue, die der Aufrufer jetzt mit fuehre macht (meine).
func (g *rechnungen[K, V]) beginne(k K) (r *rechnung[V], meine bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if r = g.m[k]; r != nil {
		return r, false
	}
	if g.m == nil {
		g.m = map[K]*rechnung[V]{}
	}
	r = &rechnung[V]{fertig: make(chan struct{}), err: errRechnungAbgestuerzt}
	g.m[k] = r
	return r, true
}

// fuehre rechnet r; auch nach einem Absturz wartet danach niemand mehr darauf.
func (g *rechnungen[K, V]) fuehre(k K, r *rechnung[V], rechne func() (gemerkt[V], error)) (V, error) {
	defer func() {
		g.mu.Lock()
		delete(g.m, k)
		g.mu.Unlock()
		close(r.fertig)
	}()
	r.x, r.err = rechne()
	return r.x.wert, r.err
}

// merke liefert ein Ergebnis aus dem Speicher oder rechnet es und legt es für den geltenden Fahrplan ab. Läuft zu k schon eine Rechnung,
// wartet es auf sie. Ihr Ergebnis gilt wie eines aus dem Speicher: Änderte sich seit ihrem Beginn ein Tag oder das Beiwerk, zählt erst die
// nächste, denn die begann nach dieser Frage. Ein Fehler gilt für alle, die warten. Endet aber die Anfrage, die rechnet, gilt für sie nichts
// davon, und eine andere rechnet neu.
func merke[K comparable, V any](ctx context.Context, a *Auskunft, p *Fahrplan, gleiche *rechnungen[K, V], k K, kurz bool, hole func() (gemerkt[V], bool), lege func(gemerkt[V]), rechne func(context.Context) (V, error)) (V, error) {
	var leer V
	for erste := true; ; erste = false {
		if x, ok := hole(); ok && x.nimm(ctx, a) {
			return x.wert, nil
		}
		r, meine := gleiche.beginne(k)
		if meine {
			return gleiche.fuehre(k, r, func() (gemerkt[V], error) {
				x, err := rechneGemerkt(ctx, a, kurz, rechne)
				if weg := ctx.Err(); weg != nil { // auch ohne Fehler oder mit einem anderen: Eine Suche unterwegs brach vielleicht ab
					return x, weg
				}
				if err == nil && !x.aus.fehlt {
					a.legeFuer(p, func() { lege(x) })
				}
				return x, err
			})
		}
		select {
		case <-r.fertig:
		case <-ctx.Done():
			return leer, ctx.Err()
		}
		switch {
		case errors.Is(r.err, context.Canceled), errors.Is(r.err, context.DeadlineExceeded):
		case r.err != nil:
			return leer, r.err
		case !erste:
			uebernimm(ctx, r.x.aus)
			return r.x.wert, nil
		// Für die laufende Minute (kurz) prüft nimm die Tage nicht: Kam während der Rechnung etwas an, fehlt es auch dem, der hier
		// wartete. Das ist so gewollt. Aus dem Speicher bekäme einen Augenblick später jeder dasselbe, bis die Minute um ist.
		case r.x.nimm(ctx, a):
			return r.x.wert, nil
		}
	}
}

// bleibt meldet, ob Ergebnisse aus z für immer gelten, auch mit dem nächsten Fahrplan: z ist endgültig, und p hat an dem Tag Fahrten.
func bleibt(p *Fahrplan, z *Zeitleiste) bool { return z.endgueltig.Load() && p.deckt(z.Datum) == nil }

var zaehlerZeitleisten, zaehlerStaende atomic.Uint64
