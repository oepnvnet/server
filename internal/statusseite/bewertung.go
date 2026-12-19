// Package statusseite liefert die öffentliche Statusseite von oepnv.net (status.oepnv.net): ob die Seite antwortet,
// ob die Quellen aufgezeichnet werden, ob die Verarbeitung nachkommt und ob die Auswertung aktuell ist, dazu 90 Tage
// Verlauf und die Störungen daraus. Alles kommt aus dem Prometheus der Überwachung (deploy/monitoring); der Dienst
// fragt ihn in festen Abständen selbst, nie je Besucher, und gibt nur Zustände und öffentliche Namen der Quellen
// heraus, keine Namen von Diensten, Adressen oder Kennzahlen.
package statusseite

import (
	"sort"
	"time"
)

// Zustand eines Teils zu einem Zeitpunkt.
type Zustand string

const (
	Gut       Zustand = "gut"
	Gestoert  Zustand = "gestoert"  // ein Teil der Quellen ist betroffen
	Ausfall   Zustand = "ausfall"   // der Teil steht
	Unbekannt Zustand = "unbekannt" // keine Messwerte
)

// Teile der Statusseite, in der Reihenfolge der Seite.
const (
	Seite = iota
	Aufzeichnung
	Verarbeitung
	Auswertung
	anzahlTeile
)

var teilSchluessel = [anzahlTeile]string{"seite", "aufzeichnung", "verarbeitung", "auswertung"}
var teilName = [anzahlTeile]string{"Seite", "Aufzeichnung", "Verarbeitung", "Auswertung"}

// Messung ist, was Prometheus zu einem Zeitpunkt über den öffentlichen Stapel weiß. Fehlende Werte fehlen in den
// Karten; Zeiten sind Unix-Sekunden.
type Messung struct {
	Zeit        int64
	Probe       *float64           // Anteil gelungener Abrufe von https://oepnv.net/ in den letzten 5 Minuten
	Oben        map[string]float64 // Dienst (sammler, verarbeiter, auskunft) → Anteil der Zeit erreichbar
	Letzter     map[string]float64 // Quelle → jüngster erfolgreicher Abruf (Sammler oder schon verarbeitet)
	Gesammelt   map[string]float64 // Quelle → jüngster erfolgreicher Abruf laut Sammler
	Verarbeitet map[string]float64 // Quelle → Zeit des zuletzt verarbeiteten Datensatzes
	Stand       map[string]float64 // Quelle → was die Auskunft in ClickHouse als verarbeitet sieht
	Fehler      map[string]float64 // Quelle → 1, wenn die Verarbeitung gestört war
	Neustarts   map[string]float64 // Dienst (sammler, verarbeiter, auskunft) → Starts des Containers in 30 Minuten
}

// Grenzen legt fest, ab wann etwas als gestört gilt.
type Grenzen struct {
	Alter      map[string]time.Duration // Quelle → Höchstalter des letzten Abrufs (aus dem üblichen Abstand)
	MinAlter   time.Duration            // kein Höchstalter darunter
	Rueckstand time.Duration            // Verarbeitung: so weit darf sie hinter dem Abruf liegen
	Auswertung time.Duration            // Auswertung: so weit darf der Stand der Auskunft hinter dem Abruf liegen
	Erreichbar float64                  // Anteil der Zeit, ab dem ein Dienst oder die Seite als erreichbar gilt
	// Neustarts: ab so vielen Starts eines Dienstes in 30 Minuten steht sein Teil als Ausfall da. Ein Dienst, der kurz nach
	// jedem Start abstürzt, ist für Prometheus meist erreichbar und meldet nach jedem Start keinen Fehler (19.12.2026:
	// Verarbeiter des zweiten Stapels 857 Starts in 4,5 Stunden).
	Neustarts float64
}

// StandardGrenzen sind die Vorgaben; begründet in docs/betrieb.md, Abschnitt „Statusseite“.
func StandardGrenzen() Grenzen {
	return Grenzen{MinAlter: 10 * time.Minute, Rueckstand: 15 * time.Minute, Auswertung: 20 * time.Minute, Erreichbar: 0.8, Neustarts: 3}
}

func (g Grenzen) alter(quelle string) time.Duration {
	if a := g.Alter[quelle]; a > g.MinAlter {
		return a
	}
	return g.MinAlter
}

// Befund eines Teils: Zustand, betroffene Quellen (Schlüssel aus der Konfiguration) und die größte Verzögerung.
type Befund struct {
	Zustand   Zustand
	Betroffen []string
	Quellen   int     // Zahl der bewerteten Quellen
	Groesste  float64 // Sekunden: Alter, Rückstand oder Abstand, je nach Teil
}

// Bewerte bestimmt den Zustand aller Teile aus einer Messung.
func Bewerte(m Messung, g Grenzen) [anzahlTeile]Befund {
	var b [anzahlTeile]Befund
	b[Seite] = seite(m, g)
	b[Aufzeichnung] = aufzeichnung(m, g)
	b[Verarbeitung] = verarbeitung(m, g)
	b[Auswertung] = auswertung(m, g)
	return b
}

func seite(m Messung, g Grenzen) Befund {
	// die Prüfung von außen zählt; ohne sie, ob die Auskunft für Prometheus erreichbar ist
	anteil, ok := 0.0, false
	if m.Probe != nil {
		anteil, ok = *m.Probe, true
	} else if v, da := m.Oben["auskunft"]; da {
		anteil, ok = v, true
	}
	switch {
	case !ok:
		return Befund{Zustand: Unbekannt}
	case anteil < g.Erreichbar:
		return Befund{Zustand: Ausfall}
	}
	return Befund{Zustand: Gut}
}

// startetImmerWieder meldet, ob ein Dienst in 30 Minuten mindestens g.Neustarts-mal gestartet wurde.
func startetImmerWieder(m Messung, g Grenzen, dienst string) bool {
	return g.Neustarts > 0 && m.Neustarts[dienst] >= g.Neustarts
}

func aufzeichnung(m Messung, g Grenzen) Befund {
	if v, da := m.Oben["sammler"]; da && v < g.Erreichbar || startetImmerWieder(m, g, "sammler") {
		return Befund{Zustand: Ausfall, Quellen: len(m.Letzter)}
	}
	return ueber(m.Letzter, func(q string, t float64) (float64, bool) {
		alter := float64(m.Zeit) - t
		return alter, alter > g.alter(q).Seconds()
	})
}

func verarbeitung(m Messung, g Grenzen) Befund {
	if v, da := m.Oben["verarbeiter"]; da && v < g.Erreichbar || startetImmerWieder(m, g, "verarbeiter") {
		return Befund{Zustand: Ausfall, Quellen: len(m.Verarbeitet)}
	}
	return ueber(m.Verarbeitet, func(q string, t float64) (float64, bool) {
		rueckstand := 0.0
		if a, da := m.Gesammelt[q]; da && a > t {
			rueckstand = a - t
		}
		return rueckstand, rueckstand > g.Rueckstand.Seconds() || m.Fehler[q] >= 1
	})
}

func auswertung(m Messung, g Grenzen) Befund {
	if startetImmerWieder(m, g, "auskunft") {
		return Befund{Zustand: Ausfall, Quellen: len(m.Stand)}
	}
	return ueber(m.Stand, func(q string, t float64) (float64, bool) {
		abstand := 0.0
		if a, da := m.Letzter[q]; da && a > t {
			abstand = a - t
		}
		return abstand, abstand > g.Auswertung.Seconds()
	})
}

// ueber bewertet jede Quelle einzeln: keine betroffen ist gut, alle sind ein Ausfall, sonst gestört.
func ueber(werte map[string]float64, pruefe func(quelle string, wert float64) (float64, bool)) Befund {
	if len(werte) == 0 {
		return Befund{Zustand: Unbekannt}
	}
	b := Befund{Zustand: Gut, Quellen: len(werte)}
	for q, w := range werte {
		groesse, schlecht := pruefe(q, w)
		if groesse > b.Groesste {
			b.Groesste = groesse
		}
		if schlecht {
			b.Betroffen = append(b.Betroffen, q)
		}
	}
	sort.Strings(b.Betroffen)
	switch {
	case len(b.Betroffen) == len(werte):
		b.Zustand = Ausfall
	case len(b.Betroffen) > 0:
		b.Zustand = Gestoert
	}
	return b
}

// GrenzeAusMedian leitet das Höchstalter einer Quelle aus dem Median ihres Alters ab: Das Alter wächst zwischen zwei
// Abrufen von 0 bis zum Abstand, der Median ist also etwa der halbe Abstand. Drei ausgefallene Abrufe hintereinander
// (sechsmal der Median) gelten als gestört, wie gesund_nach_intervallen im Sammler. Quellen, die seltener als
// stündlich kommen, gelten frühestens nach 26 Stunden als überfällig: Bei ihnen zählt, ob ein Tag fehlt, und ihr
// Median ist kurz nach dem Start der Überwachung noch ungenau.
func GrenzeAusMedian(median float64) time.Duration {
	g := time.Duration(6 * median * float64(time.Second))
	if median >= 30*60 && g < 26*time.Hour {
		g = 26 * time.Hour
	}
	return g
}
