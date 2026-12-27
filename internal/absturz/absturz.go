// Package absturz macht aus einem Absturz in einer Goroutine einen Fehler. Ohne das beendet er den ganzen Dienst: Der Webserver fängt
// nur ab, was in der Goroutine der Anfrage selbst geschieht.
//
// Was hier abstürzt, darf nichts Halbes hinterlassen: Sperren gibt es nur mit defer frei, und in einen Speicher kommt erst das fertige
// Ergebnis. Wo ein halber Stand Schaden anrichtete, etwa beim Laden eines Tages oder beim Schreiben der Fakten, bleibt es mit Absicht beim
// Ende des Prozesses; der Neustart prüft dort alles neu.
package absturz

import (
	"fmt"
	"log/slog"
	"runtime/debug"
)

// Fange macht aus einem Absturz den Fehler err und schreibt den Stapel ins Log. Aufruf nur direkt mit defer.
func Fange(log *slog.Logger, was string, err *error) {
	if r := recover(); r != nil {
		*err = Melde(log, was, r)
	}
}

// Melde ist Fange für alle, die recover selbst aufrufen.
func Melde(log *slog.Logger, was string, r any) error {
	log.Error(was+" abgestürzt", "fehler", r, "stapel", string(debug.Stack()))
	return fmt.Errorf("%s: Absturz: %v", was, r)
}

// Sicher ruft f auf; ein Absturz darin kommt als Fehler zurück.
func Sicher(log *slog.Logger, was string, f func() error) (err error) {
	defer Fange(log, was, &err)
	return f()
}
