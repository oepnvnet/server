package rekonstruktion

// Ein Fahrplan belegt mit seinem Index gut 1 GB. Nach einem Wechsel muss der alte frei werden, sonst reicht der Speicher der
// Auskunft nur für wenige Fahrpläne. Zwei Regeln gelten für alles, was über eine Anfrage hinaus im Speicher bleibt und einen
// Fahrplan nennt, auch über seine Werte (Stände, Kartenlagen, Wege, Halte):
//
//   - Schlüssel nennen den Fahrplan mit seiner Version (kennung), nie mit einem Zeiger.
//   - Abgelegt wird nur für den geltenden Fahrplan (legeFuer, istGeltend unter dem Schloss des Speichers), und vergissFahrplan leert
//     alles nach dem Tausch. Eine Anfrage, die noch mit dem alten Fahrplan rechnet, bekommt ihre Antwort, füllt aber nichts mehr.
//
// TestAlterFahrplanWirdFrei prüft das für jeden dieser Speicher; ein neuer gehört in vergissFahrplan und in den Test.

// kennung bezeichnet den Fahrplan in den Schlüsseln der Zwischenspeicher.
func (p *Fahrplan) kennung() string { return p.Quelle + " " + p.Version }

// istGeltend meldet, ob p noch der Fahrplan der Auskunft ist. Nicht mit gehaltenem a.mu aufrufen.
func (a *Auskunft) istGeltend(p *Fahrplan) bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.p == p
}

// legeFuer ruft lege auf, solange p gilt. Der Tausch wartet so lange: Was vorher abgelegt ist, räumt vergissFahrplan weg.
func (a *Auskunft) legeFuer(p *Fahrplan, lege func()) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.p == p {
		lege()
	}
}

// vergissFahrplan entfernt nach dem Tausch gegen neu alles, was einen anderen Fahrplan nennt. Ohne gehaltenes a.mu aufrufen.
func (a *Auskunft) vergissFahrplan(neu *Fahrplan) {
	a.reisen.Leere()
	a.linienSpeicher().Leere()
	a.fahrzeugStufen() // legt die Speicher der Fahrzeugkarte an, falls noch niemand nach ihr fragte
	f := &a.fahrzeuge
	f.alt.Leere()
	f.kacheln.Leere()
	f.mu.Lock()
	for k, x := range f.live {
		if x.p != neu {
			delete(f.live, k)
		}
	}
	f.mu.Unlock()
	f.wege.mu.Lock()
	if f.wege.p != neu {
		f.wege.p, f.wege.w = nil, nil
	}
	f.wege.mu.Unlock()
	a.halte.mu.Lock()
	if a.halte.h != nil && a.halte.h.p != neu {
		a.halte.h = nil
	}
	a.halte.mu.Unlock()
	a.karte.mu.Lock()
	if a.karte.p != neu {
		a.karte.p, a.karte.netz = nil, nil
	}
	if a.karte.gleis != nil && a.karte.gleis.p != neu {
		a.karte.gleis = nil
	}
	a.karte.mu.Unlock()
	a.karte.lagen.Leere()
	a.prognose.mu.Lock()
	a.prognose.m = nil
	a.prognose.mu.Unlock()
	if fs := a.strecken.Load(); fs != nil && fs.p != neu {
		a.strecken.CompareAndSwap(fs, nil)
	}
	if p := a.streckenFuer.Load(); p != nil && p != neu {
		a.streckenFuer.CompareAndSwap(p, nil)
	}
	if x := a.stationen.Load(); x != nil && x.p != neu {
		a.stationen.CompareAndSwap(x, nil)
	}
}
