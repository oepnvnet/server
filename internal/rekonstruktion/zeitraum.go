package rekonstruktion

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/frische"
)

// Zeitraumquelle kennt den Beginn der Echtzeit-Aufzeichnung (erster Abruf).
type Zeitraumquelle interface {
	Aufzeichnungsbeginn(ctx context.Context, quellen []string) (time.Time, error)
}

var abfrageAufzeichnungsbeginn = datenbank.Benenne("aufzeichnungsbeginn")

// Aufzeichnungsbeginn: erster Abruf. Die Betriebstage davor enthalten nur Fahrten über Mitternacht.
func (q CHQuelle) Aufzeichnungsbeginn(ctx context.Context, quellen []string) (time.Time, error) {
	rows, err := q.CH.Zeilen(ctx, abfrageAufzeichnungsbeginn, `SELECT min(abgerufen) FROM echtzeit_aenderung
WHERE quelle IN ? AND start_datum <= (SELECT min(start_datum) + 1 FROM echtzeit_aenderung WHERE quelle IN ?)`, quellen, quellen)
	if err != nil {
		return time.Time{}, fmt.Errorf("Der Beginn der Echtzeit-Aufzeichnung lässt sich nicht lesen: %w", err)
	}
	defer rows.Close()
	var t time.Time
	if rows.Next() {
		if err := rows.Scan(&t); err != nil {
			return time.Time{}, fmt.Errorf("Der Beginn der Echtzeit-Aufzeichnung ist nicht lesbar: %w", err)
		}
	}
	return t, rows.Err()
}

// zeitraumSpeicher hält den Beginn der Aufzeichnung für auskunft.nachladen.
type zeitraumSpeicher struct {
	mu      sync.Mutex
	erster  time.Time
	geholt  time.Time
	beiwerk uint64 // Zähler, als er gelesen wurde
}

// aufzeichnungsbeginn ist aufzeichnungAb ohne die Auskunft, wie lange der Beginn gilt.
func (a *Auskunft) aufzeichnungsbeginn(ctx context.Context) time.Time {
	t, _ := a.aufzeichnungAb(ctx)
	return t
}

// aufzeichnungAb liefert den ersten Abruf mit Echtzeit in der Zeitzone der Auskunft. Ohne Zeitraumquelle gilt der Beginn von heute minus
// auskunft.tage_im_speicher, ebenso, wenn er sich noch nie lesen ließ. Sonst gilt bei einem Fehler der vorige.
// bis: Danach darf niemand mehr etwas herausgeben, das aus ihm entstand. Nach einem Fehler ist das eine Minute, sonst frische.Hoechstens
// ab dem Lesen; Nullzeit: unbegrenzt.
func (a *Auskunft) aufzeichnungAb(ctx context.Context) (ab, bis time.Time) {
	jetzt := a.jetzt()
	heute := time.Date(jetzt.In(a.zone).Year(), jetzt.In(a.zone).Month(), jetzt.In(a.zone).Day(), 0, 0, 0, 0, a.zone)
	ersatz := heute.AddDate(0, 0, -(a.e.TageImSpeicher - 1))
	zq, ok := a.q.(Zeitraumquelle)
	if !ok {
		return ersatz, time.Time{}
	}
	s := &a.zeitraum
	s.mu.Lock()
	defer s.mu.Unlock() // eine Abfrage zugleich: die anderen bekommen ihr Ergebnis
	// der Beginn ändert sich nur, wenn alte Daten gelöscht oder nachgetragen werden: einmal je Stunde nachsehen reicht (vorher jede
	// Minute, 11.10.2026: 1.336 Abfragen am Tag mit je 257 Mio. gelesenen Zeilen)
	beiwerk := a.beiwerk.Load()
	if gilt := s.geholt.Add(frische.Hoechstens); !s.erster.IsZero() && jetzt.Before(gilt) && s.beiwerk == beiwerk {
		return s.erster, gilt
	}
	t, err := zq.Aufzeichnungsbeginn(ctx, a.e.EchtzeitVorrang)
	if err != nil || t.IsZero() || t.Year() < 2000 {
		if err != nil {
			a.log.Warn("Beginn der Aufzeichnung nicht gelesen; es gilt der vorige, ohne ihn die Tage im Speicher", "fehler", err)
			if !s.erster.IsZero() {
				ersatz = s.erster
			}
		}
		return ersatz, jetzt.Add(time.Minute)
	}
	s.erster, s.geholt, s.beiwerk = t.In(a.zone), jetzt, beiwerk
	return s.erster, jetzt.Add(frische.Hoechstens)
}
