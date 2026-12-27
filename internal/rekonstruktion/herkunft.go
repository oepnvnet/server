package rekonstruktion

import (
	"context"
	"sync"
	"sync/atomic"
)

// Was aus Betriebstagen entsteht, ist vorläufig, solange sich einer davon noch ändern kann. Ob das so ist, entscheidet der Augenblick,
// in dem die Rechnung den Tag zum ersten Mal ansieht, nicht die Frage und nicht die Antwort: Ein alter Tag kann nach dem Laden noch
// offen sein, und ein offener schließt vielleicht, während die Rechnung läuft. Darum gibt es dafür nur einen Weg:
//
//   - tag und ganzerTag schreiben jede Zeitleiste, die sie herausgeben, in den Kontext (mitHerkunft).
//   - Ein Speicher legt die Herkunft neben das Ergebnis (merke). Ein vorläufiges gilt nur, bis sich einer seiner Tage ändert oder schließt.
//   - Fehlt eine Angabe, die nur nebenbei dazukommt (Gleise, Meldungen, Gemeinden), meldet das vermisst. So ein Ergebnis bleibt in
//     keinem Speicher.
//   - Lange Lebensdauer und ein ETag aus dem Stand der Daten kommen nur aus fest (Auskunft.kopf), nie aus dem Datum.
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
}

// fest meldet, dass sich das Ergebnis nicht mehr ändert. Ein Ergebnis ohne Betriebstage ist es nicht: Dafür gibt es andere Regeln.
func (h tagHerkunft) fest() bool { return h.tage > 0 && len(h.offen) == 0 && !h.fehlt }

// sammler schreibt mit, was eine Rechnung liest, auch aus mehreren Goroutinen. ueber: Sie ist ein Teil einer größeren.
type sammler struct {
	mu    sync.Mutex
	h     tagHerkunft
	nrn   map[uint64]bool
	ueber *sammler
}

type sammlerSchluessel struct{}

// mitHerkunft liefert einen Kontext, der ab hier mitschreibt.
func mitHerkunft(ctx context.Context) (context.Context, *sammler) {
	ueber, _ := ctx.Value(sammlerSchluessel{}).(*sammler)
	s := &sammler{nrn: map[uint64]bool{}, ueber: ueber}
	return context.WithValue(ctx, sammlerSchluessel{}, s), s
}

func (s *sammler) herkunft() tagHerkunft {
	s.mu.Lock()
	defer s.mu.Unlock()
	return tagHerkunft{s.h.tage, append([]tagStand(nil), s.h.offen...), s.h.fehlt}
}

func (s *sammler) fest() bool { return s.herkunft().fest() }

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

// uebernimm rechnet die Herkunft eines gemerkten Ergebnisses der laufenden Rechnung zu.
func uebernimm(ctx context.Context, h tagHerkunft) {
	s, _ := ctx.Value(sammlerSchluessel{}).(*sammler)
	for ; s != nil; s = s.ueber {
		s.mu.Lock()
		s.h.tage += h.tage
		s.h.offen = append(s.h.offen, h.offen...)
		s.h.fehlt = s.h.fehlt || h.fehlt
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
	kurz bool
}

// nimm prüft ein gemerktes Ergebnis und rechnet seine Herkunft der laufenden Rechnung zu.
func (x gemerkt[V]) nimm(ctx context.Context, a *Auskunft) bool {
	if !x.kurz && !a.giltNoch(x.aus) {
		return false
	}
	uebernimm(ctx, x.aus)
	return true
}

// rechneGemerkt rechnet mit eigener Herkunft.
func rechneGemerkt[V any](ctx context.Context, kurz bool, rechne func(context.Context) (V, error)) (gemerkt[V], error) {
	ctx, s := mitHerkunft(ctx)
	w, err := rechne(ctx)
	return gemerkt[V]{w, s.herkunft(), kurz}, err
}

// merke liefert ein Ergebnis aus dem Speicher oder rechnet es und legt es für den geltenden Fahrplan ab.
func merke[V any](ctx context.Context, a *Auskunft, p *Fahrplan, kurz bool, hole func() (gemerkt[V], bool), lege func(gemerkt[V]), rechne func(context.Context) (V, error)) (V, error) {
	if x, ok := hole(); ok && x.nimm(ctx, a) {
		return x.wert, nil
	}
	x, err := rechneGemerkt(ctx, kurz, rechne)
	if err == nil && !x.aus.fehlt {
		a.legeFuer(p, func() { lege(x) })
	}
	return x.wert, err
}

// bleibt meldet, ob Ergebnisse aus z für immer gelten, auch mit dem nächsten Fahrplan: z ist endgültig, und p hat an dem Tag Fahrten.
func bleibt(p *Fahrplan, z *Zeitleiste) bool { return z.endgueltig.Load() && p.deckt(z.Datum) == nil }

var zaehlerZeitleisten, zaehlerStaende atomic.Uint64
