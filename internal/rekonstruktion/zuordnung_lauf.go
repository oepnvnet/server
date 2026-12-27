package rekonstruktion

import (
	"context"
	"maps"
	"slices"
	"time"
)

// fremdLader liefert Haltestellen und Sollfahrten fremder Quellen (ClickHouse oder eine Fälschung in Tests).
type fremdLader interface {
	FremdeHalte(ctx context.Context, quelle string, ids []string, stichtag time.Time) ([]FremderHalt, error)
	FremdeFahrten(ctx context.Context, quelle, strom string, tripIDs []string, stichtag time.Time) (map[string]*FremdeFahrt, error)
	FremdeLinien(ctx context.Context, quelle, strom string, routeIDs []string, stichtag time.Time) (map[string]string, error)
}

// ordneZu übernimmt neue Echtzeit einer fremden Quelle: Fahrten mit bekannter Zuordnung gehen gleich in
// die Zeitleiste, die übrigen warten, bis ihre Prüfhalte genau eine Fahrt des Fahrplans finden. neu
// enthält je Trip-ID die neuen Zeilen; bis dahin (hoechste) sind die Zeilen aller Fahrten geladen, neu reicht vielleicht weiter.
func (z *Zeitleiste) ordneZu(ctx context.Context, p *Fahrplan, q Echtzeitquelle, r Zuordnungsregeln, neu map[string][]fremdeZeile, hoechste uint32, l fremdLader) error {
	z.mu.Lock()
	s := z.fremd[q.Name]
	if s == nil {
		s = neuerFremdStand()
		z.fremd[q.Name] = s
	}
	z.mu.Unlock()
	s.mu.Lock()
	defer func() {
		st := s.zaehle()
		s.zuletzt.Store(&st)
		s.mu.Unlock()
	}()
	basis := z.Datum.Basis(p.Zone)
	stichtag := time.Unix(basis, 0).Add(r.Fassung) // Fahrplanfassung der fremden Quelle für diesen Tag
	bisher := s.gelesen                            // Zeilen bis zu dieser Abrufzeit können schon da sein
	gelesen := z.gelesenBis(q.Name)                // so weit las das vorige Laden alle Fahrten: für die Zähler

	// Halte der neuen Zeilen abbilden
	fehlend := map[string]bool{}
	for _, zeilen := range neu {
		for _, x := range zeilen {
			s.gelesen = max(s.gelesen, x.t)
			if _, ok := s.halt[x.stop]; !ok {
				fehlend[x.stop] = true
			}
		}
	}
	if err := s.bildeHalte(ctx, p, q, r, fehlend, l, stichtag); err != nil {
		return err
	}

	// bekannte Fahrten direkt (parallel ausgegeben), die übrigen warten
	type ausgabe struct {
		zu     zugeordnet
		zeilen []fremdeZeile
	}
	var direkt []ausgabe
	var versuchen []string
	for _, trip := range slices.Sorted(maps.Keys(neu)) { // feste Reihenfolge, etwa für zuordnung_max_offen
		zeilen := neu[trip]
		if zu, ok := s.fahrt[trip]; ok {
			direkt = append(direkt, ausgabe{zu, zeilen})
			continue
		}
		if s.endgueltig[trip] {
			s.abgelegt += ungelesen(zeilen, gelesen)
			continue
		}
		if s.zeilen+len(zeilen) > r.MaxOffen {
			s.verworfen += ungelesen(zeilen, gelesen)
			continue
		}
		alt := s.offen[trip]
		if zeilen[0].route != "" {
			s.route[trip] = zeilen[0].route
		}
		vorher := len(alt)
		for _, x := range zeilen {
			if x.t <= bisher && slices.Contains(alt[:vorher], x) { // gleiche Zeile aus überlappendem Nachladen
				continue
			}
			alt = append(alt, x)
			s.zeilen++
		}
		s.offen[trip] = alt
		versuchen = append(versuchen, trip)
	}
	jeKern(len(direkt), r.Kerne, func(i int) { z.gibAus(p, q.Name, gelesen, direkt[i].zu, direkt[i].zeilen, s.halt, basis) })

	// Sollfahrten der Quelle für neue wartende Fahrten
	if q.Fahrten != "" {
		var ohne []string
		for _, trip := range versuchen {
			if _, ok := s.soll[trip]; !ok {
				ohne = append(ohne, trip)
			}
		}
		for teil := range slices.Chunk(ohne, max(r.Stapel, 1)) {
			ff, err := l.FremdeFahrten(ctx, q.Fahrten, q.Strom, teil, stichtag)
			if err != nil {
				return err
			}
			fehlend = map[string]bool{}
			for _, trip := range teil {
				s.soll[trip] = ff[trip] // nil: nicht im Fahrplan der Quelle
				if f := ff[trip]; f != nil {
					for _, h := range f.Halte {
						if _, ok := s.halt[h.StopID]; !ok {
							fehlend[h.StopID] = true
						}
					}
				}
			}
			if err := s.bildeHalte(ctx, p, q, r, fehlend, l, stichtag); err != nil {
				return err
			}
		}
	}

	// Liniennamen wartender Fahrten ohne Sollfahrt, für den Gleichstand
	if q.Fahrten != "" {
		menge := map[string]bool{}
		for _, trip := range versuchen {
			if rt := s.route[trip]; rt != "" && s.soll[trip] == nil {
				if _, ok := s.linie[rt]; !ok {
					menge[rt] = true
				}
			}
		}
		routen := slices.Sorted(maps.Keys(menge))
		for teil := range slices.Chunk(routen, max(r.Stapel, 1)) {
			namen, err := l.FremdeLinien(ctx, q.Fahrten, q.Strom, teil, stichtag)
			if err != nil {
				return err
			}
			for _, rt := range teil {
				s.linie[rt] = namen[rt]
			}
		}
	}

	// zuordnen: Prüfhalte und Suche parallel (nur lesend), Ergebnisse danach der Reihe nach übernehmen
	pk := make([][]punkt, len(versuchen))
	jeKern(len(versuchen), r.Kerne, func(i int) {
		pk[i] = punkte(s.offen[versuchen[i]], s.soll[versuchen[i]], s.halt, basis, r.Pruefhalte)
	})
	gesucht := make([]bool, len(p.Halte))
	for _, x := range pk {
		if len(x) > 0 {
			for _, h := range x[0].halte {
				gesucht[h] = true
			}
		}
	}
	index := baueIndex(p, z.Datum, gesucht, r.Kerne)
	type fund struct {
		zu  zugeordnet
		erg zuordnungErgebnis
	}
	funde := make([]fund, len(versuchen))
	jeKern(len(versuchen), r.Kerne, func(i int) {
		trip := versuchen[i]
		linie := s.linie[s.route[trip]]
		if f := s.soll[trip]; f != nil {
			linie = f.Linie
		}
		funde[i].zu, funde[i].erg = finde(p, pk[i], index, basis, r, linie)
	})
	var gefunden []ausgabe
	for i, trip := range versuchen {
		zu, erg := funde[i].zu, funde[i].erg
		s.ergebnis[trip] = erg
		if erg != ergebnisZugeordnet {
			if s.soll[trip] != nil && erg != ergebnisOhneHalte {
				// mit Sollfahrt ändern neue Zeilen das Ergebnis nicht
				s.endgueltig[trip] = true
				s.abgelegt += len(s.offen[trip])
				s.zeilen -= len(s.offen[trip])
				delete(s.offen, trip)
				delete(s.soll, trip)
				delete(s.route, trip)
			}
			continue
		}
		if f := s.soll[trip]; f != nil && slices.ContainsFunc(s.offen[trip], func(x fremdeZeile) bool { return len(s.halt[x.stop]) == 0 }) {
			zu.seqHalt = map[uint32]string{}
			for _, h := range f.Halte {
				zu.seqHalt[h.Seq] = h.StopID
			}
		}
		s.fahrt[trip] = zu
		gefunden = append(gefunden, ausgabe{zu, s.offen[trip]})
		s.zeilen -= len(s.offen[trip])
		delete(s.offen, trip)
		delete(s.soll, trip)
		delete(s.route, trip)
	}
	jeKern(len(gefunden), r.Kerne, func(i int) { z.gibAus(p, q.Name, 0, gefunden[i].zu, gefunden[i].zeilen, s.halt, basis) })
	z.MerkeStand(q.Name, hoechste)
	z.merkeGelesen(q.Name, hoechste)
	return nil
}

// bildeHalte lädt fehlende fremde Halte und bildet sie auf Halte des Fahrplans ab.
func (s *fremdStand) bildeHalte(ctx context.Context, p *Fahrplan, q Echtzeitquelle, r Zuordnungsregeln, menge map[string]bool, l fremdLader, stichtag time.Time) error {
	ids := slices.Sorted(maps.Keys(menge))
	for teil := range slices.Chunk(ids, max(r.Stapel, 1)) {
		halte, err := l.FremdeHalte(ctx, q.Halte, teil, stichtag)
		if err != nil {
			return err
		}
		for _, id := range teil {
			s.halt[id] = nil
		}
		for _, h := range halte {
			s.halt[h.ID] = p.bildeHalt(h, r)
		}
	}
	return nil
}

// ungelesen zählt die Zeilen, die nach gelesen abgerufen sind.
func ungelesen(zeilen []fremdeZeile, gelesen uint32) (n int) {
	for _, x := range zeilen {
		if x.t > gelesen {
			n++
		}
	}
	return n
}

// gibAus übergibt die Zeilen einer zugeordneten fremden Fahrt der Zeitleiste; die Zähler übergehen Zeilen bis gelesen.
func (z *Zeitleiste) gibAus(p *Fahrplan, quelle string, gelesen uint32, zu zugeordnet, zeilen []fremdeZeile, halt map[string][]int32, basis int64) {
	if len(zeilen) == 0 {
		return
	}
	pos, an, ab := positionen(p, zu, zeilen, halt, basis)
	t, hst, fst := make([]uint32, len(zeilen)), make([]uint8, len(zeilen)), make([]uint8, len(zeilen))
	for i, x := range zeilen {
		t[i], hst[i], fst[i] = x.t, x.hst, x.fst
	}
	z.fuegeGezaehlt(p, quelle, gelesen, zu.f, pos, t, an, ab, hst, fst, false) // den Stand setzt ordneZu
}
