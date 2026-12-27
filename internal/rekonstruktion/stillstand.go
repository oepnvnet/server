package rekonstruktion

import (
	"context"
	"fmt"
	"github.com/oepnvnet/server/internal/absturz"
	"github.com/oepnvnet/server/internal/datenbank"
	"log/slog"
	"math"
	"time"
)

// Warnung bei Ausfall einer Quelle (B2): Der Wächter sieht alle benachrichtigung.stillstand_pruefabstand nach, wann
// jede Quelle aus benachrichtigung.stillstand_quellen zuletzt etwas in der Datenbank abgelegt hat. Liegt das länger
// als benachrichtigung.stillstand_nach zurück, meldet er einmal über die Ziele aus benachrichtigung.ziele und noch
// einmal, sobald wieder Daten kommen. Technische Ausfälle des Abrufs meldet der Sammler selbst (Lücke); der Wächter
// sieht auch Quellen, die antworten, aber nichts Neues mehr liefern.

// Stillstandsquelle liefert je Quelle die jüngste gespeicherte Änderung seit einem Zeitpunkt.
type Stillstandsquelle interface {
	JuengsteAenderungen(ctx context.Context, seit time.Time) (map[string]time.Time, error)
}

// Stillstandsmelder verschickt eine Meldung (status.Melder erfüllt das).
type Stillstandsmelder interface {
	Melde(ctx context.Context, titel, text string, dringend bool) error
}

// Stillstandswaechter beobachtet die Quellen.
type Stillstandswaechter struct {
	Quellen []string
	Nach    time.Duration // ab so langer Stille gilt eine Quelle als still
	// NachJeQuelle: abweichende Schwelle für einzelne Quellen (benachrichtigung.stillstand_nach_je_quelle)
	NachJeQuelle map[string]time.Duration
	Abstand      time.Duration // so oft wird nachgesehen
	Rueckschau   time.Duration // so weit sieht der Wächter zurück; ältere letzte Änderungen heißen „unbekannt“
	Zone         *time.Location
	Q            Stillstandsquelle
	Melder       Stillstandsmelder
	Log          *slog.Logger
	jetzt        func() time.Time
	still        map[string]time.Time // still gemeldete Quellen und ihre letzte Änderung davor (Nullzeit: unbekannt)
}

// Lauf prüft bis ctx endet.
func (w *Stillstandswaechter) Lauf(ctx context.Context) {
	if len(w.Quellen) == 0 {
		return
	}
	w.Log.Info("Wächter für stille Quellen läuft", "quellen", w.Quellen, "still_nach", w.Nach.String())
	t := time.NewTicker(w.Abstand)
	defer t.Stop()
	for {
		absturz.Sicher(w.Log, "Wächter für stille Quellen", func() error { w.Pruefe(ctx); return nil })
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Pruefe sieht einmal nach und meldet Wechsel zwischen „liefert“ und „still“.
func (w *Stillstandswaechter) Pruefe(ctx context.Context) {
	if w.jetzt == nil {
		w.jetzt = time.Now
	}
	if w.still == nil {
		w.still = map[string]time.Time{}
	}
	jetzt := w.jetzt()
	fenster := w.Rueckschau
	letzte, err := w.Q.JuengsteAenderungen(ctx, jetzt.Add(-fenster))
	if err != nil {
		w.Log.Warn("Wächter für stille Quellen konnte die Datenbank nicht lesen; nächster Versuch nach benachrichtigung.stillstand_pruefabstand", "fehler", err)
		return
	}
	for _, q := range w.Quellen {
		t, ok := letzte[q]
		neues := t
		if !ok {
			neues = jetzt.Add(-fenster) // älter als die Rückschau
		}
		metrikQuelleNeues.WithLabelValues(q).Set(float64(neues.Unix()))
		metrikQuelleStillNach.WithLabelValues(q).Set(w.nach(q).Seconds())
		vorher, warStill := w.still[q]
		nach := w.nach(q)
		switch {
		case (!ok || jetzt.Sub(t) > nach) && !warStill:
			text := fmt.Sprintf("Die Quelle %s hat seit mehr als %s keine neuen Daten abgelegt.", q, dauerWort(fenster))
			if ok {
				text = fmt.Sprintf("Die jüngste Änderung der Quelle %s stammt von %s Uhr, das ist %s her. Erwartet wird spätestens alle %s eine.", q, t.In(w.Zone).Format("02.01. 15:04"), dauerWort(jetzt.Sub(t)), dauerWort(nach))
			}
			text += " Im Log des Sammlers nach der Quelle suchen (Abruf, Statuscode, Lücke) und prüfen, ob der Anbieter selbst noch liefert. Sobald wieder Daten kommen, folgt eine Entwarnung."
			if w.melde(ctx, "fahrtenschreiber: "+q+" liefert keine neuen Daten", text, true) {
				w.still[q] = t
			}
		case ok && jetzt.Sub(t) <= nach && warStill:
			text := fmt.Sprintf("Die Quelle %s liefert wieder, jüngste Änderung %s Uhr.", q, t.In(w.Zone).Format("02.01. 15:04"))
			if !vorher.IsZero() {
				text += fmt.Sprintf(" Die Pause dauerte etwa %s.", dauerWort(t.Sub(vorher)))
			}
			if w.melde(ctx, "fahrtenschreiber: "+q+" liefert wieder Daten", text, false) {
				delete(w.still, q)
			}
		}
	}
}

// nach liefert die Schwelle einer Quelle: die eigene aus NachJeQuelle, sonst Nach.
func (w *Stillstandswaechter) nach(q string) time.Duration {
	if d, ok := w.NachJeQuelle[q]; ok {
		return d
	}
	return w.Nach
}

// melde schreibt ins Log und verschickt; false, wenn das Verschicken scheiterte (nächster Versuch beim nächsten Prüfen).
func (w *Stillstandswaechter) melde(ctx context.Context, titel, text string, dringend bool) bool {
	w.Log.Warn(titel, "text", text)
	if w.Melder == nil {
		return true
	}
	if err := w.Melder.Melde(ctx, titel, text, dringend); err != nil {
		w.Log.Warn("Meldung des Wächters für stille Quellen nicht verschickt; nächster Versuch nach benachrichtigung.stillstand_pruefabstand", "fehler", err)
		return false
	}
	return true
}

// dauerWort: „40 min“, „3 h 10 min“, ab zwei Tagen „2,5 Tage“.
func dauerWort(d time.Duration) string {
	m := int(math.Round(d.Minutes()))
	switch {
	case m < 60:
		return fmt.Sprintf("%d min", m)
	case m < 48*60:
		if m%60 == 0 {
			return fmt.Sprintf("%d h", m/60)
		}
		return fmt.Sprintf("%d h %d min", m/60, m%60)
	}
	return fmt.Sprintf("%s Tage", formatKomma(d.Hours()/24))
}

func formatKomma(x float64) string {
	s := fmt.Sprintf("%.1f", x)
	for i := range s {
		if s[i] == '.' {
			return s[:i] + "," + s[i+1:]
		}
	}
	return s
}

var abfrageJuengsteAenderungen = datenbank.Benenne("juengste_aenderungen")

// JuengsteAenderungen liest die jüngste Ablage je Quelle aus Echtzeit, Aufzügen und IRIS (dort heißt die Quelle iris).
func (q CHQuelle) JuengsteAenderungen(ctx context.Context, seit time.Time) (map[string]time.Time, error) {
	s := seit.UTC()
	// start_datum grenzt die Tabelle (sortiert nach Quelle und Betriebstag) auf die letzten Tage ein; eine Fahrt läuft
	// höchstens einen Tag vor oder nach ihrem Betriebstag (ohne die Grenze las die Abfrage alle Tage: 191 Mio. Zeilen)
	rows, err := q.CH.Zeilen(ctx, abfrageJuengsteAenderungen, `SELECT toString(quelle) AS q, toInt64(toUnixTimestamp64Milli(max(abgerufen))) FROM echtzeit_aenderung WHERE start_datum >= toDate(?) - 2 AND abgerufen >= ? GROUP BY q
UNION ALL SELECT toString(quelle) AS q, toInt64(toUnixTimestamp64Milli(max(abgerufen))) FROM anlage_status WHERE abgerufen >= ? GROUP BY q
UNION ALL SELECT 'iris' AS q, toInt64(toUnixTimestamp64Milli(max(abgerufen))) FROM iris_aenderung WHERE betriebstag >= toDate(?) - 1 AND abgerufen >= ? GROUP BY q`, s, s, s, s, s)
	if err != nil {
		return nil, fmt.Errorf("Jüngste Änderungen der Quellen lassen sich nicht lesen: %w", err)
	}
	defer rows.Close()
	aus := map[string]time.Time{}
	for rows.Next() {
		var name string
		var ms int64
		if err := rows.Scan(&name, &ms); err != nil {
			return nil, err
		}
		if t := time.UnixMilli(ms).UTC(); t.After(aus[name]) {
			aus[name] = t
		}
	}
	return aus, rows.Err()
}
