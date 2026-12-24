package rekonstruktion

import (
	"context"
	"fmt"
)

// Ereignis ist ein Schritt im Verlauf des realistischen Reisenden.
type Ereignis struct {
	Zeit  int64
	Art   string // geplant, neu_geplant, eingestiegen, ausgestiegen, angekommen, verpasst, ausfall_gemeldet, zug_kam_nicht, halt_ausgelassen, anschluss_unerreichbar, nicht_erreicht
	Halt  int32  // -1: Start- oder Zielort
	Fahrt int32  // -1 ohne Fahrt
	Datum Datum
	Text  string
}

// Verlauf ist die Reise des realistischen Reisenden mit den tatsächlich gefahrenen Abschnitten.
type Verlauf struct {
	Erreicht     bool
	Ankunft      int64
	Abschnitte   []Abschnitt
	Ereignisse   []Ereignis
	Neuplanungen int
	Verpasst     int
	Halt         int32 // letzter Halt, wenn das Ziel nicht erreicht wurde
}

// Reisender simuliert eine Reise: Er entscheidet nach dem Wissensstand zum jeweiligen Zeitpunkt,
// was dann passiert, bestimmen die Ist-Zeiten.
type Reisender struct {
	r    *Router
	tage []Tag
	ziel []Fussweg
	text func(h int32) string
	ctx  context.Context // Anfrage, nil: keine; endet sie, endet die Reise ohne Ergebnis
}

func NeuerReisender(r *Router, tage []Tag, ziel []Fussweg) *Reisender {
	rs := &Reisender{r: r, tage: tage, ziel: ziel}
	rs.text = func(h int32) string {
		if h < 0 {
			return "Ziel"
		}
		return r.p.Halte[h].Name
	}
	return rs
}

func (rs *Reisender) zeitleiste(d Datum) *Zeitleiste {
	for _, t := range rs.tage {
		if t.Datum == d {
			return t.Zeitleiste
		}
	}
	return nil
}

func (rs *Reisender) linie(f int32) string {
	return rs.r.p.Linien[rs.r.p.Fahrten[f].Linie].Name
}

// startAn liefert die Einstiegsmöglichkeiten an einem Halt ab einem Zeitpunkt. kamMitFahrt: am
// selben Halt gilt dann die Umstiegszeit; Fußwege enthalten sie immer.
func (rs *Reisender) startAn(h int32, zeit int64, kamMitFahrt bool) []Startpunkt {
	bereit := zeit
	if kamMitFahrt {
		bereit += int64(rs.r.e.UmstiegHalt.D().Seconds())
	}
	s := []Startpunkt{{Halt: h, Bereit: bereit}}
	for _, u := range rs.r.n.Umstiege(h) {
		s = append(s, Startpunkt{Halt: u.Halt, Bereit: zeit + int64(u.Dauer)})
	}
	return s
}

// Reise simuliert die Reise ab einem Zeitpunkt. start sind die Halte um den Startort mit
// Bereit = ab + Gehzeit, direkt die Gehzeit zum Ziel (-1 ohne).
func (rs *Reisender) Reise(ab int64, start []Startpunkt, direkt int32) Verlauf {
	v := Verlauf{Halt: -1}
	gesperrt := map[FahrtAmTag]bool{}
	jetzt := ab
	art := "geplant"
	for {
		plan := rs.r.Suche(Suche{Ab: jetzt, Start: start, Ziel: rs.ziel, Direkt: direkt, Bis: uint32(jetzt), Tage: rs.tage, Gesperrt: gesperrt, Kontext: rs.ctx})
		if !plan.Gefunden {
			v.Ereignisse = append(v.Ereignisse, Ereignis{Zeit: jetzt, Art: "nicht_erreicht", Halt: v.Halt, Fahrt: -1, Text: "Nach damaligem Wissen gab es keine Verbindung mehr zum Ziel."})
			return v
		}
		v.Ereignisse = append(v.Ereignisse, Ereignis{Zeit: jetzt, Art: art, Halt: v.Halt, Fahrt: -1, Text: fmt.Sprintf("Plan mit dem Wissen von %s: Ankunft %s, %d Umstiege.", uhrzeit(rs.r.p, jetzt), uhrzeit(rs.r.p, plan.Ankunft), plan.Umstiege())})
		fertig, neuerStart, neuJetzt, halt := rs.fahre(&v, plan, jetzt, gesperrt)
		if fertig {
			v.Erreicht = true
			v.Ankunft = neuJetzt
			v.Ereignisse = append(v.Ereignisse, Ereignis{Zeit: neuJetzt, Art: "angekommen", Halt: -1, Fahrt: -1, Text: "Am Ziel angekommen."})
			return v
		}
		v.Halt = halt
		v.Neuplanungen++
		if v.Neuplanungen > rs.r.e.MaxNeuplanungen {
			v.Ereignisse = append(v.Ereignisse, Ereignis{Zeit: neuJetzt, Art: "nicht_erreicht", Halt: halt, Fahrt: -1, Text: fmt.Sprintf("Nach %d neuen Plänen immer noch nicht am Ziel, hier endet die Rechnung.", rs.r.e.MaxNeuplanungen)})
			return v
		}
		if neuJetzt-ab > int64(rs.r.e.MaxReisedauer.D().Seconds()) {
			v.Ereignisse = append(v.Ereignisse, Ereignis{Zeit: neuJetzt, Art: "nicht_erreicht", Halt: halt, Fahrt: -1, Text: "Die Reise dauert zu lange, hier endet die Rechnung."})
			return v
		}
		start, jetzt, direkt, art = neuerStart, neuJetzt, -1, "neu_geplant"
	}
}

// fahre führt einen Plan aus. Ergebnis: angekommen, sonst neue Einstiegsmöglichkeiten, Zeitpunkt
// und Halt der Neuplanung.
func (rs *Reisender) fahre(v *Verlauf, plan Weg, jetzt int64, gesperrt map[FahrtAmTag]bool) (bool, []Startpunkt, int64, int32) {
	p := rs.r.p
	zeit := jetzt
	ort := int32(-1)
	kamMitFahrt := false
	var stand, ist Lage
	for _, a := range plan.Abschnitte {
		if a.Fuss {
			dauer := a.An - a.Ab
			v.Abschnitte = append(v.Abschnitte, Abschnitt{Fuss: true, Von: a.Von, Nach: a.Nach, Ab: zeit, An: zeit + dauer})
			zeit += dauer
			ort, kamMitFahrt = a.Nach, false
			if a.Nach < 0 {
				return true, nil, zeit, -1
			}
			continue
		}
		h := a.Von
		bereit := zeit
		if kamMitFahrt {
			bereit += int64(rs.r.e.UmstiegHalt.D().Seconds())
		}
		z := rs.zeitleiste(a.Datum)
		basis := a.Datum.Basis(p.Zone)
		fa := FahrtAmTag{a.Datum, a.Fahrt}
		name := rs.linie(a.Fahrt)
		ereignis := func(t int64, art, text string) {
			v.Ereignisse = append(v.Ereignisse, Ereignis{Zeit: t, Art: art, Halt: h, Fahrt: a.Fahrt, Datum: a.Datum, Text: text})
		}
		// Entscheidung bei Ankunft am Halt: Was ist jetzt bekannt?
		z.Lage(p, a.Fahrt, basis, uint32(zeit), &stand)
		i := a.PosVon
		if stand.Ausgefallen || stand.AbAus[i] {
			ereignis(zeit, "anschluss_unerreichbar", fmt.Sprintf("%s fällt nach damaligem Wissen in %s aus.", name, rs.text(h)))
			return false, rs.startAn(h, zeit, kamMitFahrt), zeit, h
		}
		if stand.Ab[i] < bereit {
			ereignis(zeit, "anschluss_unerreichbar", fmt.Sprintf("%s fährt nach damaligem Wissen um %s, zu früh für den Umstieg.", name, uhrzeit(p, stand.Ab[i])))
			return false, rs.startAn(h, zeit, kamMitFahrt), zeit, h
		}
		// Was passiert: Ist-Zeiten
		z.Lage(p, a.Fahrt, basis, Ist, &ist)
		if k, ok := z.BekanntAb(a.Fahrt, i, uint32(zeit), uint32(max(ist.Ab[i], stand.Ab[i]))); ok {
			ereignis(int64(k), "ausfall_gemeldet", fmt.Sprintf("Während des Wartens gemeldet: %s fällt in %s aus.", name, rs.text(h)))
			gesperrt[fa] = true
			return false, rs.startAn(h, max(int64(k), bereit), false), max(int64(k), bereit), h
		}
		if ist.Ausgefallen || ist.AbAus[i] {
			t := max(bereit, stand.Ab[i])
			ereignis(t, "zug_kam_nicht", fmt.Sprintf("%s kam in %s nicht.", name, rs.text(h)))
			gesperrt[fa] = true
			return false, rs.startAn(h, t, false), t, h
		}
		if ist.Ab[i] < bereit {
			ereignis(bereit, "verpasst", fmt.Sprintf("%s ist um %s abgefahren, vor der eigenen Bereitschaft um %s.", name, uhrzeit(p, ist.Ab[i]), uhrzeit(p, bereit)))
			v.Verpasst++
			gesperrt[fa] = true
			return false, rs.startAn(h, bereit, false), bereit, h
		}
		ereignis(ist.Ab[i], "eingestiegen", fmt.Sprintf("In %s eingestiegen (Soll %s).", name, uhrzeit(p, basis+int64(p.Ab[p.Start[a.Fahrt]+int32(i)]))))
		// Ausstieg: geplanter Halt, sonst der letzte bediente davor, sonst der nächste danach
		j := a.PosNach
		raus := -1
		endet := ist.EndetNach(i)
		if j <= endet && !ist.AnAus[j] {
			raus = j
		} else {
			for k := min(j-1, endet); k > i; k-- {
				if !ist.AnAus[k] {
					raus = k
					break
				}
			}
			if raus < 0 {
				for k := j + 1; k <= endet; k++ {
					if !ist.AnAus[k] {
						raus = k
						break
					}
				}
			}
		}
		if raus < 0 { // nach dem Einstieg hält die Fahrt nirgends mehr: zurück zum Einstiegshalt
			ereignis(ist.Ab[i], "halt_ausgelassen", fmt.Sprintf("%s hält nach %s nicht mehr.", name, rs.text(h)))
			gesperrt[fa] = true
			return false, rs.startAn(h, ist.Ab[i], false), ist.Ab[i], h
		}
		ziel := p.HaltIdx[p.Start[a.Fahrt]+int32(raus)]
		v.Abschnitte = append(v.Abschnitte, Abschnitt{Von: h, Nach: ziel, Ab: ist.Ab[i], An: ist.An[raus], Datum: a.Datum, Fahrt: a.Fahrt, PosVon: i, PosNach: raus})
		zeit, ort, kamMitFahrt = ist.An[raus], ziel, true
		if raus != j {
			v.Ereignisse = append(v.Ereignisse, Ereignis{Zeit: zeit, Art: "halt_ausgelassen", Halt: ziel, Fahrt: a.Fahrt, Datum: a.Datum, Text: fmt.Sprintf("%s hält nicht in %s, Ausstieg in %s.", name, rs.text(a.Nach), rs.text(ziel))})
			gesperrt[fa] = true
			return false, rs.startAn(ziel, zeit, true), zeit, ziel
		}
		v.Ereignisse = append(v.Ereignisse, Ereignis{Zeit: zeit, Art: "ausgestiegen", Halt: ziel, Fahrt: a.Fahrt, Datum: a.Datum, Text: fmt.Sprintf("In %s ausgestiegen (Soll %s).", rs.text(ziel), uhrzeit(p, basis+int64(p.An[p.Start[a.Fahrt]+int32(j)])))})
	}
	return ort < 0, nil, zeit, ort
}

func uhrzeit(p *Fahrplan, t int64) string {
	return unixZeit(t).In(p.Zone).Format("15:04:05")
}
