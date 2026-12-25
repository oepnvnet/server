package verarbeitung

import (
	"fmt"
	"io"
	"strings"
	"time"
)

// UmweltKontext gibt den Parsern der Umweltquellen, was sie über den Datensatz hinaus brauchen.
type UmweltKontext struct {
	// Ab: Werte vor diesem Tag verwerfen (umwelt.ab, Beginn der Fakten); Nullzeit: alle
	Ab time.Time
}

// umweltParser nimmt den UmweltKontext entgegen (vom Verarbeiter vor dem ersten Datensatz gesetzt).
type umweltParser interface{ setzeUmwelt(UmweltKontext) }

func (v *Verarbeiter) umweltKontext() UmweltKontext {
	k := UmweltKontext{}
	if t, err := time.Parse(time.DateOnly, v.e.Umwelt.Ab); err == nil {
		k.Ab = t
	}
	return k
}

// umweltBasis hält den UmweltKontext für eingebettete Parser.
type umweltBasis struct{ u UmweltKontext }

func (b *umweltBasis) setzeUmwelt(u UmweltKontext) { b.u = u }

// fenster beginnt den Zeitraum, aus dem ein Parser Werte annimmt: ab umwelt.ab, bis zu so viel nach dem Abruf, wie die Quelle
// vorausblicken kann. Ein Datum wie 9999-12-31 liefe sonst in den Spalten DateTime über und stünde als 2106 da.
func (b *umweltBasis) fenster(abgerufen time.Time, voraus time.Duration) *fenster {
	return &fenster{ab: b.u.Ab, bis: abgerufen.Add(voraus)}
}

type fenster struct {
	ab, bis        time.Time
	drin, zuspaet  int
	erstesZuSpaete time.Time
}

// passt sagt, ob t angenommen wird. Nullzeit in ab: ohne untere Grenze.
func (f *fenster) passt(t time.Time) bool {
	switch {
	case t.After(f.bis):
		if f.zuspaet++; f.zuspaet == 1 {
			f.erstesZuSpaete = t
		}
		return false
	case !f.ab.IsZero() && t.Before(f.ab):
		return false
	}
	f.drin++
	return true
}

// fehler meldet eine Antwort, die nur Zeitpunkte nach dem Fenster hat. Einzelne (eine Messstelle mit falscher Uhr) fallen weg,
// ohne die übrigen mitzunehmen.
func (f *fenster) fehler(was string) error {
	if f.zuspaet == 0 || f.drin > 0 {
		return nil
	}
	return fmt.Errorf("%s: alle %d Zeitpunkte liegen in der Zukunft, der erste ist %s", was, f.zuspaet, f.erstesZuSpaete.Format(time.RFC3339))
}

// begrenzterLeser meldet einen Fehler, sobald mehr als rest Byte kommen. Entpackt wird damit nie unbemerkt nur ein Teil.
type begrenzterLeser struct {
	r    io.Reader
	rest int64
}

func (l *begrenzterLeser) Read(p []byte) (int, error) {
	n, err := l.r.Read(p)
	if l.rest -= int64(n); l.rest < 0 {
		return 0, fmt.Errorf("entpackt größer als erlaubt")
	}
	return n, err
}

// entpackt begrenzt, was ein Archiv oder ein gepackter Strom liefern darf.
func entpackt(r io.Reader, hoechstens int64) io.Reader { return &begrenzterLeser{r, hoechstens} }

// sekunde schneidet einen Abrufzeitpunkt auf die Sekunde (Spalten abgerufen sind DateTime).
func sekunde(t time.Time) time.Time { return t.UTC().Truncate(time.Second) }

// kennzeichen macht aus einer Bezeichnung einen Teil eines Spaltenwerts: klein, ohne Umlaute, _ statt Leerzeichen.
func kennzeichen(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss", "-", "_", " ", "_", "/", "_").Replace(s)
	return s
}
