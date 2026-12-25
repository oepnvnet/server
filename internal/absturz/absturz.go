// Package absturz macht aus einem Absturz in einer eigenen Goroutine einen Fehler. Dort greift kein recover des Aufrufers: Ohne
// Fange beendete er den ganzen Dienst.
package absturz

import (
	"errors"
	"fmt"
	"runtime/debug"
)

// Fehler ist ein abgefangener Absturz mit dem Stapel der Stelle, an der er geschah.
type Fehler struct {
	Wert   any
	Stapel string
}

func (f *Fehler) Error() string { return fmt.Sprintf("interner Fehler: %v", f.Wert) }

// Fange setzt err, wenn die Funktion abstürzte. Aufruf nur mit defer.
func Fange(err *error) {
	if r := recover(); r != nil {
		*err = &Fehler{r, string(debug.Stack())}
	}
}

// Aus liefert den Absturz, von dem err kommt; nil, wenn es keiner war.
func Aus(err error) *Fehler {
	var f *Fehler
	if errors.As(err, &f) {
		return f
	}
	return nil
}
