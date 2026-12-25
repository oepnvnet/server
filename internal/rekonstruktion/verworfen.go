package rekonstruktion

import (
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/oepnvnet/server/internal/absturz"
)

// Stürzt das Laden eines Tages ab, weiß niemand, was ihm fehlt: Ein Nachladen kann Zeilen verlieren, die kein weiteres mehr
// bringt, und wer beim Laden am Stück abstürzt, kennt vielleicht eine Berichtigung nicht. Früher endete dann der Dienst, und nach
// dem Neustart lud der Tag von vorn. Dasselbe gilt jetzt für den Tag allein:
//
//   - Er ist weg (verwirf): Seine Zeitleiste bekommt die Marke, verlässt den Speicher und lädt nicht mehr nach. Wer ihn braucht, lädt
//     ihn von vorn, nach jedem weiteren Absturz mit größerem Abstand. Bis das gelingt, bleiben seine Fakten offen.
//   - Was aus ihm entstand, bleibt nicht. Wer gerade mit ihm rechnet, legt nichts mehr ab (legeAus) und schreibt nichts mehr, und
//     verwirf leert die Speicher.
//
// Für immer (Datenbank, Speicher ohne Ablauf) bleibt ohnehin nur, was aus endgültigen Tagen entstand: Die lädt niemand mehr, also
// ändern sie sich nie und stürzen auch nicht mehr ab.

// endgueltig meldet, ob sich der Tag nie mehr ändert: Er ist abgeschlossen, und ihm fehlt nichts.
func (z *Zeitleiste) endgueltig() bool { return z.Abgeschlossen() && !z.lueckenhaft.Load() }

// marke hängt an einer Zeitleiste und an allem, was aus ihr entstand. Sie ist eigens angelegt, damit ein Kartenstand nicht den
// ganzen Tag im Speicher hält.
type marke struct {
	verworfen atomic.Bool
}

// marken sind die der Tage, aus denen etwas entstand.
type marken []*marke

// gelten meldet, ob keiner der Tage verworfen ist.
func (m marken) gelten() bool {
	return !slices.ContainsFunc(m, func(x *marke) bool { return x.verworfen.Load() })
}

// legeAus ist legeFuer für etwas, das aus Tagen entstand: Es legt nichts ab, wenn einer davon verworfen ist. verwirf setzt die Marke
// unter demselben Schloss und leert danach die Speicher; was eben noch abgelegt wurde, geht dabei mit.
func (a *Auskunft) legeAus(p *Fahrplan, m marken, lege func()) {
	a.legeFuer(p, func() {
		if m.gelten() {
			lege()
		}
	})
}

// verwirf wirft einen Tag weg, dessen Laden abstürzte.
func (a *Auskunft) verwirf(z *Zeitleiste, err error) {
	z.haltAn()
	a.mu.Lock()
	z.marke.verworfen.Store(true)
	war := a.tage[z.Datum] == z
	if war {
		delete(a.tage, z.Datum)
		delete(a.genutzt, z.Datum)
		delete(a.versuche, tagSache{z.Datum, tagNachladen})
		delete(a.versuche, tagSache{z.Datum, tagAmStueck})
	}
	a.mu.Unlock()
	if !war { // schon verworfen oder ersetzt
		return
	}
	a.scheitert(z.Datum, tagAbsturz, err)
	a.log.Error("Tag verworfen, weil sein Laden abstürzte; er lädt von vorn, sobald ihn jemand braucht", "tag", z.Datum.String(), "abstürze", a.stand(z.Datum, tagAbsturz).fehler)
	a.fahrzeugStufen() // legt die Speicher der Fahrzeugkarte an, falls noch niemand nach ihr fragte
	f := &a.fahrzeuge
	f.alt.Leere()
	f.kacheln.Leere()
	f.mu.Lock()
	clear(f.live)
	f.mu.Unlock()
	a.karte.lagen.Leere()
	a.auftraege.vergissFertige()
}

// vergissFertige lässt fertige Reisen neu rechnen; laufende merken es selbst (reisezeitenTag).
func (s *reiseAuftraege) vergissFertige() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, x := range s.m {
		x.mu.Lock()
		fertig := x.fertig
		x.mu.Unlock()
		if fertig {
			delete(s.m, k)
		}
	}
}

// meldeAbsturz schreibt den Stapel ins Log, wenn err von einem Absturz kommt.
func (a *Auskunft) meldeAbsturz(was string, err error, felder ...any) bool {
	x := absturz.Aus(err)
	if x == nil {
		return false
	}
	a.log.Error(was+" abgestürzt", append(felder, "fehler", x.Wert, "stapel", x.Stapel)...)
	return true
}

// ausTagen sagt, aus welchen Tagen etwas entstand.
type ausTagen struct {
	marken marken
	fest   bool   // alle waren schon endgültig, als die Rechnung begann: Das Ergebnis gilt für immer
	stand  string // sonst: die geladenen Fassungen der offenen Tage; lädt einer neu, passt er nicht mehr
}

func ausTagenVon(tage []Tag) ausTagen {
	h := ausTagen{fest: true}
	var stand []string
	for _, t := range tage {
		h.marken = append(h.marken, t.Zeitleiste.marke)
		if !t.Zeitleiste.endgueltig() {
			h.fest = false
			stand = append(stand, t.Datum.String()+"@"+strconv.FormatInt(t.Zeitleiste.geladen.UnixNano(), 36))
		}
	}
	h.stand = strings.Join(stand, ",")
	return h
}

// geladeneTage ist ausTagenVon für die Tage von bis bis, wie sie gerade geladen sind; ok ist falsch, wenn einer fehlt.
func (a *Auskunft) geladeneTage(von, bis Datum) (h ausTagen, ok bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	var tage []Tag
	for d := von; d <= bis; d++ {
		z := a.tage[d]
		if z == nil {
			return h, false
		}
		tage = append(tage, Tag{d, z})
	}
	return ausTagenVon(tage), true
}
