// Package planer ruft jede Quelle im Takt ab und hält Budgets, Wiederholungen und Schutzschalter ein.
package planer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/url"
	"sync"
	"time"

	"github.com/oepnvnet/server/internal/abruf"
	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/quellen"
	"github.com/oepnvnet/server/internal/rohspeicher"
)

type Holer interface {
	Hole(ctx context.Context, a abruf.Anfrage) (abruf.Ergebnis, error)
}

type Speicher interface {
	Schreibe(d rohspeicher.Datensatz) (rohspeicher.Statistik, error)
}

// Beobachter erfährt jeden Abruf, jede Lücke und das Restbudget (Statusseite, Metriken, Meldungen).
type Beobachter interface {
	Abruf(quelle string, st rohspeicher.Statistik, erfolg bool, fehler string, jetzt time.Time)
	Luecke(quelle string, offen bool, grund string, jetzt time.Time)
	Budget(quelle string, rest int)
}

type Lauf struct {
	Name     string
	Quelle   quellen.Quelle
	E        einstellungen.Quelle
	Speicher Speicher
	// Verzoegerung vor dem ersten Takt, etwa bis zum Ende eines Intervalls, das vor einem
	// Neustart begonnen hat.
	Verzoegerung time.Duration
}

// LaufZustand hält Zähler und Pausen einer Quelle zwischen den Takten.
type LaufZustand struct {
	tag           string
	abrufeHeute   int
	minute        time.Time
	abrufeMinute  int
	fehlerInFolge int
	pauseBis      time.Time
	lueckeOffen   bool
	schalterOffen bool             // Pause durch den Schutzschalter (Metrik)
	m             *quellenMetriken // Reihen der Quelle, beim ersten Takt aufgelöst; nil ohne Metriken
	// hostPause: Hosts, die mit einer Abrufgrenze (429) antworteten, und das Ende ihrer Pause
	// (quellen.<name>.kontingent_je_host)
	hostPause map[string]time.Time
}

func NeuerLaufZustand() *LaufZustand          { return &LaufZustand{} }
func (z *LaufZustand) PausiertBis() time.Time { return z.pauseBis }
func (z *LaufZustand) LueckeOffen() bool      { return z.lueckeOffen }

// HostPausiertBis nennt das Ende der Pause eines Hosts; Nullzeit: nicht pausiert.
func (z *LaufZustand) HostPausiertBis(host string) time.Time { return z.hostPause[host] }

// hostPausiert meldet, ob Abrufe an host noch pausieren, und vergisst abgelaufene Pausen.
func (z *LaufZustand) hostPausiert(host string, jetzt time.Time) bool {
	bis, ok := z.hostPause[host]
	if !ok {
		return false
	}
	if jetzt.Before(bis) {
		return true
	}
	delete(z.hostPause, host)
	return false
}

// hostVon liefert den Host einer Abrufadresse; nicht lesbare Adressen bilden zusammen eine Gruppe.
func hostVon(adresse string) string {
	u, err := url.Parse(adresse)
	if err != nil {
		return ""
	}
	return u.Host
}

type Planer struct {
	holer Holer
	beob  Beobachter
	uhr   Uhr
	log   *slog.Logger
	// gleich meldet Antworten, deren Inhalt der zuletzt gespeicherten des Stroms gleicht (nil: aus)
	gleich func(strom string, inhalt []byte) bool
	m      *Metriken // nil: ohne Metriken
}

// SetzeMetriken zählt Abrufe, Pausen und Takte in m. Vor Starte aufrufen.
func (p *Planer) SetzeMetriken(m *Metriken) { p.m = m }

// SetzeInhaltsvergleich legt Antworten mit unverändertem Inhalt als „unverändert“ ab
// (rohspeicher.gleiche_inhalte_einmal), etwa täglich neu geladene Fahrpläne ohne ETag.
func (p *Planer) SetzeInhaltsvergleich(gleich func(strom string, inhalt []byte) bool) {
	p.gleich = gleich
}

func Neu(h Holer, b Beobachter, u Uhr, log *slog.Logger) *Planer {
	return &Planer{holer: h, beob: b, uhr: u, log: log}
}

// Starte betreibt alle Läufe nebeneinander, bis ctx endet.
func (p *Planer) Starte(ctx context.Context, laeufe []Lauf) {
	var wg sync.WaitGroup
	for _, l := range laeufe {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p.lauf(ctx, l)
		}()
	}
	wg.Wait()
}

func (p *Planer) lauf(ctx context.Context, l Lauf) {
	z := NeuerLaufZustand()
	p.betrieb(l, p.uhr.Jetzt(), "start", "", "")
	defer func() { p.betrieb(l, p.uhr.Jetzt(), "stop", "", "") }()
	if l.Verzoegerung > 0 {
		p.log.Info("Erster Abruf wartet bis zum Ende des laufenden Intervalls", "quelle", l.Name, "wartezeit", l.Verzoegerung.Round(time.Second).String())
		if p.uhr.Schlafe(ctx, l.Verzoegerung) != nil {
			return
		}
	}
	// mit Zeitplan erst zur nächsten Uhrzeit, auch nach einem Neustart
	if t, ok := NaechsterTakt(l.E, p.uhr.Jetzt()); ok {
		p.log.Info("Erster Abruf wartet auf die nächste Uhrzeit im Zeitplan", "quelle", l.Name, "um", t.Format(time.RFC3339))
		if p.uhr.Schlafe(ctx, t.Sub(p.uhr.Jetzt())) != nil {
			return
		}
	}
	for ctx.Err() == nil {
		beginn := p.uhr.Jetzt()
		p.Takt(ctx, l, z)
		jetzt := p.uhr.Jetzt()
		warte := l.E.Intervall.D() - jetzt.Sub(beginn)
		if t, ok := NaechsterTakt(l.E, jetzt); ok {
			warte = t.Sub(jetzt)
		}
		if bis := z.pauseBis.Sub(jetzt); bis > warte {
			warte = bis
		}
		geplant := jetzt.Add(warte) // braucht ein Takt länger als das Intervall, liegt der nächste schon zurück
		if p.uhr.Schlafe(ctx, warte) != nil {
			return
		}
		z.m.takt(p.uhr.Jetzt().Sub(geplant))
	}
}

// Takt führt einen Abrufzyklus einer Quelle aus.
func (p *Planer) Takt(ctx context.Context, l Lauf, z *LaufZustand) {
	if z.m == nil {
		z.m = p.m.fuer(l.Name)
	}
	jetzt := p.uhr.Jetzt()
	if jetzt.Before(z.pauseBis) {
		return
	}
	if z.schalterOffen {
		z.schalterOffen = false
		z.m.setze(schalterG, 0)
	}
	anfragen, err := l.Quelle.Anfragen(ctx, jetzt)
	if err != nil {
		p.log.Warn("Abrufe der Quelle lassen sich nicht bestimmen", "quelle", l.Name, "fehler", err)
		p.beob.Abruf(l.Name, rohspeicher.Statistik{}, false, err.Error(), jetzt)
		p.fehlschlag(l, z, err.Error(), jetzt)
		return
	}
	defer z.m.setze(offenG, 0)
	zurueck, _ := l.Quelle.(quellen.Rueckmeldung)
	for i, a := range anfragen {
		if ctx.Err() != nil {
			return
		}
		z.m.setze(offenG, float64(len(anfragen)-i))
		host := hostVon(a.URL)
		if z.hostPausiert(host, jetzt) {
			continue
		}
		erg, f, frei := p.hole(ctx, l, z, a)
		if !frei {
			return
		}
		jetzt = p.uhr.Jetzt()
		if f != nil {
			if zurueck != nil {
				zurueck.Fehlschlag(a, f, jetzt)
			}
			p.speichere(l, rohspeicher.Datensatz{Zeit: jetzt, Strom: a.Strom, Art: rohspeicher.ArtFehler, Status: f.Status,
				Meta: map[string]string{"url": a.URL, "fehler": f.Meldung}, Inhalt: f.Inhalt}, false, f.Meldung)
			switch f.Art {
			case abruf.FehlerKontingent:
				bis := jetzt.Add(f.WiederholenNach)
				if f.WiederholenNach <= 0 {
					bis = jetzt.Add(l.E.SchutzschalterPause.D())
				}
				if l.E.KontingentJeHost {
					weiter, frueheste := p.pausiereHost(l, z, host, bis, f.Meldung, anfragen, jetzt)
					if weiter {
						continue
					}
					bis = frueheste
				}
				p.pausiere(l, z, bis, "kontingent", f.Meldung, jetzt)
				return
			case abruf.FehlerNetz, abruf.FehlerServer, abruf.FehlerAbgelehnt, abruf.FehlerZuGross:
				if p.fehlschlag(l, z, f.Meldung, jetzt) {
					return
				}
			}
			continue
		}
		if zurueck != nil {
			zurueck.Antwort(a, erg, jetzt)
		}
		art := rohspeicher.ArtAntwort
		if erg.Unveraendert {
			art = rohspeicher.ArtUnveraendert
		}
		p.speichere(l, rohspeicher.Datensatz{Zeit: jetzt, Strom: a.Strom, Art: art, Status: erg.Status, Meta: erg.Meta, Inhalt: erg.Inhalt}, true, "")
		if z.fehlerInFolge != 0 {
			z.fehlerInFolge = 0
			z.m.setze(inFolgeG, 0)
		}
		p.schliesseLuecke(l, z, jetzt)
	}
}

// hole ruft a ab und wiederholt wiederholbare Fehler. frei=false: Budget erschöpft oder ctx beendet.
func (p *Planer) hole(ctx context.Context, l Lauf, z *LaufZustand, a abruf.Anfrage) (abruf.Ergebnis, *abruf.Fehler, bool) {
	a.MaxGroesse = l.E.MaxAntwortGroesse
	for versuch := 0; ; versuch++ {
		if !p.freigabe(ctx, l, z) {
			return abruf.Ergebnis{}, nil, false
		}
		beginn := p.uhr.Jetzt()
		erg, err := p.holer.Hole(ctx, a)
		dauer := p.uhr.Jetzt().Sub(beginn)
		if err == nil {
			z.m.abruf(dauer, ergebnisVon(erg, nil))
			return erg, nil, true
		}
		var f *abruf.Fehler
		if !errors.As(err, &f) {
			f = &abruf.Fehler{Art: abruf.FehlerNetz, Meldung: err.Error()}
		}
		z.m.abruf(dauer, ergebnisVon(erg, f))
		if !f.Wiederholbar() || versuch >= l.E.Wiederholungen || ctx.Err() != nil {
			return abruf.Ergebnis{}, f, true
		}
		pause := min(l.E.WiederholungsPause.D()<<versuch, l.E.SchutzschalterPause.D())
		if p.uhr.Schlafe(ctx, pause) != nil {
			return abruf.Ergebnis{}, f, true
		}
	}
}

// freigabe prüft Tagesbudget und Minutengrenze und zählt den Versuch.
func (p *Planer) freigabe(ctx context.Context, l Lauf, z *LaufZustand) bool {
	jetzt := p.uhr.Jetzt()
	if tag := jetzt.UTC().Format(time.DateOnly); tag != z.tag {
		z.tag, z.abrufeHeute = tag, 0
	}
	if l.E.BudgetProTag > 0 && z.abrufeHeute >= l.E.BudgetProTag {
		mitternacht := jetzt.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
		p.pausiere(l, z, mitternacht, "budget", fmt.Sprintf("%s: Tagesbudget von %d Abrufen verbraucht. Abrufe pausieren bis 00:00 UTC. quellen.%s.budget_pro_tag erhöhen, falls der Tarif mehr erlaubt.", l.Name, l.E.BudgetProTag, l.Name), jetzt)
		return false
	}
	if l.E.MaxProMinute > 0 {
		minute := jetzt.Truncate(time.Minute)
		if !minute.Equal(z.minute) {
			z.minute, z.abrufeMinute = minute, 0
		}
		if z.abrufeMinute >= l.E.MaxProMinute {
			if p.uhr.Schlafe(ctx, minute.Add(time.Minute).Sub(jetzt)) != nil {
				return false
			}
			z.minute, z.abrufeMinute = minute.Add(time.Minute), 0
		}
		z.abrufeMinute++
	}
	z.abrufeHeute++
	if l.E.BudgetProTag > 0 {
		p.beob.Budget(l.Name, l.E.BudgetProTag-z.abrufeHeute)
	}
	return true
}

// fehlschlag zählt einen Fehlschlag. Rückgabe true: Schutzschalter offen, Takt abbrechen.
func (p *Planer) fehlschlag(l Lauf, z *LaufZustand, meldung string, jetzt time.Time) bool {
	z.fehlerInFolge++
	z.m.setze(inFolgeG, float64(z.fehlerInFolge))
	if z.fehlerInFolge < l.E.SchutzschalterNach {
		return false
	}
	z.fehlerInFolge = 0
	z.schalterOffen = true
	z.m.setze(inFolgeG, 0)
	z.m.setze(schalterG, 1)
	p.pausiere(l, z, jetzt.Add(l.E.SchutzschalterPause.D()), "schutzschalter",
		fmt.Sprintf("%s: %d Fehlschläge in Folge, Abrufe pausieren für %s. Letzter Fehler: %s", l.Name, l.E.SchutzschalterNach, l.E.SchutzschalterPause.D(), meldung), jetzt)
	return true
}

// pausiereHost pausiert nach einer Abrufgrenze nur die Abrufe an host bis bis. Die übrigen Hosts der
// Quelle laufen weiter, eine Lücke entsteht nicht; Fehler-Datensatz und Log halten die Pause fest.
// Gehen alle Abrufe des Takts an pausierte Hosts, liefert es weiter=false und das Ende der frühesten
// Hostpause: Dann pausiert die ganze Quelle bis dahin (bei einem einzigen Host wie bisher).
func (p *Planer) pausiereHost(l Lauf, z *LaufZustand, host string, bis time.Time, meldung string, anfragen []abruf.Anfrage, jetzt time.Time) (weiter bool, frueheste time.Time) {
	if z.hostPause == nil {
		z.hostPause = map[string]time.Time{}
	}
	z.hostPause[host] = bis
	frueheste = bis
	for _, a := range anfragen {
		ende, ok := z.hostPause[hostVon(a.URL)]
		if !ok || !jetzt.Before(ende) {
			p.log.Warn(meldung, "quelle", l.Name, "host", host, "pause_bis", bis, "nur_host", true)
			return true, time.Time{}
		}
		if ende.Before(frueheste) {
			frueheste = ende
		}
	}
	return false, frueheste
}

func (p *Planer) pausiere(l Lauf, z *LaufZustand, bis time.Time, grund, meldung string, jetzt time.Time) {
	z.pauseBis = bis
	z.m.setze(pauseBisG, float64(bis.Unix()))
	p.log.Warn(meldung, "quelle", l.Name, "pause_bis", bis)
	if z.lueckeOffen {
		return
	}
	z.lueckeOffen = true
	p.betrieb(l, jetzt, "luecke_beginn", grund, meldung)
	p.beob.Luecke(l.Name, true, grund, jetzt)
}

func (p *Planer) schliesseLuecke(l Lauf, z *LaufZustand, jetzt time.Time) {
	if !z.lueckeOffen {
		return
	}
	z.lueckeOffen = false
	p.betrieb(l, jetzt, "luecke_ende", "", "")
	p.beob.Luecke(l.Name, false, "", jetzt)
	p.log.Info("Quelle läuft wieder", "quelle", l.Name)
}

func (p *Planer) speichere(l Lauf, d rohspeicher.Datensatz, erfolg bool, fehler string) {
	if p.gleich != nil && d.Art == rohspeicher.ArtAntwort && len(d.Inhalt) > 0 && p.gleich(d.Strom, d.Inhalt) {
		meta := maps.Clone(d.Meta)
		if meta == nil {
			meta = map[string]string{}
		}
		meta["gleich"] = "inhalt" // Inhalt wie die zuletzt gespeicherte Antwort des Stroms
		d.Art, d.Meta, d.Inhalt = rohspeicher.ArtUnveraendert, meta, nil
	}
	st, err := l.Speicher.Schreibe(d)
	if err != nil {
		p.log.Error("Datensatz ließ sich nicht speichern", "quelle", l.Name, "fehler", err)
		p.beob.Abruf(l.Name, st, false, "Rohspeicher: "+err.Error(), d.Zeit)
		return
	}
	p.beob.Abruf(l.Name, st, erfolg, fehler, d.Zeit)
}

func (p *Planer) betrieb(l Lauf, jetzt time.Time, ereignis, grund, meldung string) {
	meta := map[string]string{"ereignis": ereignis}
	if grund != "" {
		meta["grund"] = grund
	}
	if meldung != "" {
		meta["meldung"] = meldung
	}
	if _, err := l.Speicher.Schreibe(rohspeicher.Datensatz{Zeit: jetzt, Strom: "_betrieb", Art: rohspeicher.ArtBetrieb, Meta: meta}); err != nil {
		p.log.Error("Betriebsereignis ließ sich nicht speichern", "quelle", l.Name, "ereignis", ereignis, "fehler", err)
	}
}
