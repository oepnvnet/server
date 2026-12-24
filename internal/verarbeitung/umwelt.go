package verarbeitung

import (
	"context"
	"strings"
	"time"
)

// UmweltKontext gibt den Parsern der Umweltquellen, was sie über den Datensatz hinaus brauchen.
type UmweltKontext struct {
	// Ab: Werte vor diesem Tag verwerfen (umwelt.ab, Beginn der Fakten); Nullzeit: alle
	Ab time.Time
	// Zellen liefert die RADOLAN-Zellen mit Haltestelle; nil: alle Zellen über Deutschland. Solange die Menge leer ist,
	// wartet die Quelle (wartender)
	Zellen func(ctx context.Context) (map[int]struct{}, error)
}

// umweltParser nimmt den UmweltKontext entgegen (vom Verarbeiter vor dem ersten Datensatz gesetzt).
type umweltParser interface{ setzeUmwelt(UmweltKontext) }

// wartender ist ein Parser, der etwas aus der Datenbank braucht, bevor er den ersten Datensatz versteht.
type wartender interface{ bereit() bool }

// zellenLeser liefert die RADOLAN-Zellen mit Haltestelle aus der Datenbank (ClickHouse).
type zellenLeser interface {
	RadolanZellen(ctx context.Context, tage int) (map[int]struct{}, error)
}

func (v *Verarbeiter) umweltKontext() UmweltKontext {
	k := UmweltKontext{}
	if t, err := time.Parse(time.DateOnly, v.e.Umwelt.Ab); err == nil {
		k.Ab = t
	}
	if l, ok := v.ziel.(zellenLeser); ok {
		tage := v.e.Umwelt.BezugTage
		k.Zellen = func(ctx context.Context) (map[int]struct{}, error) { return l.RadolanZellen(ctx, tage) }
	}
	return k
}

// umweltBasis hält den UmweltKontext für eingebettete Parser.
type umweltBasis struct{ u UmweltKontext }

func (b *umweltBasis) setzeUmwelt(u UmweltKontext) { b.u = u }

// frueh meldet Zeitpunkte vor umwelt.ab.
func (b *umweltBasis) frueh(t time.Time) bool { return !b.u.Ab.IsZero() && t.Before(b.u.Ab) }

// sekunde schneidet einen Abrufzeitpunkt auf die Sekunde (Spalten abgerufen sind DateTime).
func sekunde(t time.Time) time.Time { return t.UTC().Truncate(time.Second) }

// kennzeichen macht aus einer Bezeichnung einen Teil eines Spaltenwerts: klein, ohne Umlaute, _ statt Leerzeichen.
func kennzeichen(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss", "-", "_", " ", "_", "/", "_").Replace(s)
	return s
}
