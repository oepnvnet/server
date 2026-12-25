// Package quellen liefert je Takt die Abrufe einer Quelle.
package quellen

import (
	"context"
	"fmt"
	"time"

	"github.com/oepnvnet/server/internal/abruf"
	"github.com/oepnvnet/server/internal/einstellungen"
)

// Quelle liefert die Abrufe für einen Takt.
type Quelle interface {
	Anfragen(ctx context.Context, jetzt time.Time) ([]abruf.Anfrage, error)
}

// Nachtrag liefert die Abrufe, mit denen der Befehl nachtrag die Geschichte einer Quelle holt (Tage von bis bis,
// beide eingeschlossen). Quellen ohne diese Methode holen dafür dieselben Abrufe wie in einem Takt.
type Nachtrag interface {
	NachtragAnfragen(ctx context.Context, von, bis, jetzt time.Time) ([]abruf.Anfrage, error)
}

// Rueckmeldung bekommt, was aus den Abrufen eines Takts wurde, bevor der nächste beginnt. Eine Quelle, deren nächste Abrufe vom
// Inhalt der letzten abhängen, setzt sie um.
type Rueckmeldung interface {
	Antwort(a abruf.Anfrage, erg abruf.Ergebnis, jetzt time.Time)
	Fehlschlag(a abruf.Anfrage, f *abruf.Fehler, jetzt time.Time)
}

// Holer ruft eine Anfrage ab. *abruf.Client erfüllt die Schnittstelle.
type Holer interface {
	Hole(ctx context.Context, a abruf.Anfrage) (abruf.Ergebnis, error)
}

// begrenzt gibt den Vorabrufen einer Quelle (Übersicht, Verzeichnis) deren Grenze mit. Die Abrufe des Takts begrenzt der Planer.
type begrenzt struct {
	Holer
	max int64
}

func (b begrenzt) Hole(ctx context.Context, a abruf.Anfrage) (abruf.Ergebnis, error) {
	a.MaxGroesse = b.max
	return b.Holer.Hole(ctx, a)
}

// begrenztMitGedaechtnis reicht dazu durch, welche Ströme schon gelangen.
type begrenztMitGedaechtnis struct {
	begrenzt
	erfolgsGedaechtnis
}

func begrenze(h Holer, max int64) Holer {
	b := begrenzt{h, max}
	if g, ok := h.(erfolgsGedaechtnis); ok {
		return begrenztMitGedaechtnis{b, g}
	}
	return b
}

// Baue erzeugt die Quelle passend zu e.Art.
func Baue(name string, e einstellungen.Quelle, h Holer) (Quelle, error) {
	gedaechtnis, _ := h.(irisGedaechtnis)
	if h != nil {
		h = begrenze(h, e.MaxAntwortGroesse)
	}
	switch e.Art {
	case "einfach":
		return NeuEinfach(e), nil
	case "iris":
		q := NeuIRIS(e, h)
		q.g = gedaechtnis
		return q, nil
	case "gbfs":
		q, err := NeuGBFS(e, h)
		if err != nil {
			return nil, fmt.Errorf("quellen.%s: %w", name, err)
		}
		return q, nil
	case "zeitreihe":
		return NeuZeitreihe(e, h), nil
	case "pegelonline":
		return NeuPegelonline(e, h), nil
	case "smard":
		return NeuSMARD(e, h), nil
	case "vorlage":
		q, err := NeuVorlage(e, h)
		if err != nil {
			return nil, fmt.Errorf("quellen.%s: %w", name, err)
		}
		return q, nil
	}
	return nil, fmt.Errorf("quellen.%s.art = %q ist unbekannt. Erlaubt: einfach, iris, vorlage, gbfs, zeitreihe, pegelonline, smard.", name, e.Art)
}
