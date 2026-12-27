package rekonstruktion

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/oepnvnet/server/internal/absturz"
	"github.com/oepnvnet/server/internal/datenbank"
	"time"
)

// Dauerhafter Speicher der Reisezeiten: Ergebnisse endgültiger Tage (Zeitleiste.endgueltig, samt der Nachbartage, die eine Reise
// braucht) überstehen Neustarts der Auskunft und wachsen nachts um den Tag, der es neu wurde. Der Schlüssel trägt den Stand der Rechenweise (auskunft.reise_zeiten_stand);
// ein höherer Stand macht ältere Ergebnisse ungültig, der nächtliche Lauf räumt sie und alles über
// auskunft.reise_zeiten_aufbewahrung ab.

// Reiseschluessel bezeichnet die Ergebnisse einer Strecke in einem Raster und Zeitfenster.
type Reiseschluessel struct {
	Stand      int
	Von, Nach  string // aufgelöste Namen von Start und Ziel
	Raster     int
	VonH, BisH int
}

// Reiseanfrage ist eine gefragte Strecke, wie sie eingegeben wurde.
type Reiseanfrage struct {
	Von, Nach  string
	Raster     int
	VonH, BisH int
	Gefragt    time.Time
}

// Reisespeicher hält Reisezeiten und gefragte Strecken dauerhaft (CHQuelle).
type Reisespeicher interface {
	LiesReisezeiten(ctx context.Context, k Reiseschluessel, tage []Datum) (map[Datum][]ReiseFahrt, error)
	SchreibeReisezeiten(ctx context.Context, k Reiseschluessel, tag Datum, f []ReiseFahrt) error
	MerkeReiseanfrage(ctx context.Context, r Reiseanfrage) error
	GefragteReisen(ctx context.Context, seit time.Time) ([]Reiseanfrage, error)
	RaeumeReisenAuf(ctx context.Context, stand int, vor time.Time) error
}

var abfrageLiesReisezeiten = datenbank.Benenne("lies_reisezeiten")

func (q CHQuelle) LiesReisezeiten(ctx context.Context, k Reiseschluessel, tage []Datum) (map[Datum][]ReiseFahrt, error) {
	daten := make([]time.Time, len(tage))
	for i, d := range tage {
		daten[i] = d.Zeit()
	}
	rows, err := q.CH.Zeilen(ctx, abfrageLiesReisezeiten, `SELECT tag, argMax(fahrten, gerechnet) FROM reise_zeiten
WHERE stand = ? AND von = ? AND nach = ? AND raster = ? AND von_h = ? AND bis_h = ? AND tag IN (?) GROUP BY tag`,
		uint32(k.Stand), k.Von, k.Nach, uint16(k.Raster), uint8(k.VonH), uint8(k.BisH), daten)
	if err != nil {
		return nil, fmt.Errorf("Gespeicherte Reisezeiten lassen sich nicht lesen: %w", err)
	}
	defer rows.Close()
	aus := map[Datum][]ReiseFahrt{}
	for rows.Next() {
		var t time.Time
		var s string
		if err := rows.Scan(&t, &s); err != nil {
			return nil, err
		}
		var f []ReiseFahrt
		if err := json.Unmarshal([]byte(s), &f); err != nil {
			continue // unlesbar: der Tag wird neu gerechnet
		}
		aus[DatumAus(t)] = f
	}
	return aus, rows.Err()
}

func (q CHQuelle) SchreibeReisezeiten(ctx context.Context, k Reiseschluessel, tag Datum, f []ReiseFahrt) error {
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	return q.CH.Schreibe(ctx, "reise_zeiten", [][]any{{uint32(k.Stand), k.Von, k.Nach, uint16(k.Raster), uint8(k.VonH), uint8(k.BisH), tag.Zeit(), string(b), time.Now().UTC()}})
}

func (q CHQuelle) MerkeReiseanfrage(ctx context.Context, r Reiseanfrage) error {
	return q.CH.Schreibe(ctx, "reise_anfrage", [][]any{{r.Von, r.Nach, uint16(r.Raster), uint8(r.VonH), uint8(r.BisH), r.Gefragt.UTC()}})
}

var abfrageGefragteReisen = datenbank.Benenne("gefragte_reisen")

func (q CHQuelle) GefragteReisen(ctx context.Context, seit time.Time) ([]Reiseanfrage, error) {
	rows, err := q.CH.Zeilen(ctx, abfrageGefragteReisen, `SELECT von, nach, raster, von_h, bis_h, max(gefragt) AS g FROM reise_anfrage
GROUP BY von, nach, raster, von_h, bis_h HAVING g >= ? ORDER BY g DESC`, seit.UTC())
	if err != nil {
		return nil, fmt.Errorf("Gefragte Strecken lassen sich nicht lesen: %w", err)
	}
	defer rows.Close()
	var aus []Reiseanfrage
	for rows.Next() {
		var r Reiseanfrage
		var raster uint16
		var vonH, bisH uint8
		if err := rows.Scan(&r.Von, &r.Nach, &raster, &vonH, &bisH, &r.Gefragt); err != nil {
			return nil, err
		}
		r.Raster, r.VonH, r.BisH = int(raster), int(vonH), int(bisH)
		aus = append(aus, r)
	}
	return aus, rows.Err()
}

func (q CHQuelle) RaeumeReisenAuf(ctx context.Context, stand int, vor time.Time) error {
	if err := q.CH.Loesche(ctx, "reise_zeiten", "stand != ? OR gerechnet < ?", uint32(stand), vor.UTC()); err != nil {
		return err
	}
	return q.CH.Loesche(ctx, "reise_anfrage", "gefragt < ?", vor.UTC())
}

// reiseNachts ergänzt einmal am Tag zur Stunde auskunft.reise_zeiten_nacht_stunde (Ortszeit; -1: aus) jede
// Strecke, die in der Aufbewahrungszeit gefragt wurde, um die Tage, die seither endgültig sind, und räumt ab.
func (a *Auskunft) reiseNachts(ctx context.Context) {
	if a.e.ReiseZeitenNachtStunde < 0 {
		return
	}
	for {
		jetzt := a.jetzt().In(a.zone)
		naechste := time.Date(jetzt.Year(), jetzt.Month(), jetzt.Day(), a.e.ReiseZeitenNachtStunde, 0, 0, 0, a.zone)
		if !naechste.After(jetzt) {
			naechste = naechste.AddDate(0, 0, 1)
		}
		t := time.NewTimer(naechste.Sub(jetzt))
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		absturz.Sicher(a.log, "Nächtliches Rechnen der Reisen", func() error { a.reiseNachrechnen(ctx); return nil })
	}
}

// reiseNachrechnen ist ein nächtlicher Lauf: abräumen, dann die gefragten Strecken ergänzen.
func (a *Auskunft) reiseNachrechnen(ctx context.Context) {
	rs, ok := a.q.(Reisespeicher)
	if !ok {
		return
	}
	metrikReiseNachtBeginn.Set(float64(time.Now().Unix()))
	grenze := a.jetzt().Add(-a.e.ReiseZeitenAufbewahrung.D())
	if err := rs.RaeumeReisenAuf(ctx, a.e.ReiseZeitenStand, grenze); err != nil {
		a.log.Warn("Alte Reisezeiten nicht abgeräumt; nächster Versuch in der nächsten Nacht", "fehler", err)
	}
	liste, err := rs.GefragteReisen(ctx, grenze)
	if err != nil {
		a.log.Warn("Gefragte Strecken nicht gelesen; die Reisezeiten werden in dieser Nacht nicht ergänzt", "fehler", err)
		return
	}
	start, gerechnet := time.Now(), 0
	for _, r := range liste {
		if ctx.Err() != nil {
			return
		}
		if r.Raster != a.e.ReiseZeitenRasterMin {
			continue // anderes Raster als heute eingestellt: wird bei der nächsten Anfrage neu gerechnet
		}
		if err := absturz.Sicher(a.log, "Reisezeiten", func() error {
			_, err := a.reisezeiten(ctx, r.Von, r.Nach, r.VonH, r.BisH, "alle", nil, false, true)
			return err
		}); err != nil {
			a.log.Warn("Reisezeiten einer gefragten Strecke nicht ergänzt", "von", r.Von, "nach", r.Nach, "fehler", err)
			continue
		}
		gerechnet++
	}
	metrikReiseNachtEnde.Set(float64(time.Now().Unix()))
	a.log.Info("Reisezeiten nachts ergänzt", "strecken", gerechnet, "gefragt", len(liste), "sekunden", int(time.Since(start).Seconds()))
}
