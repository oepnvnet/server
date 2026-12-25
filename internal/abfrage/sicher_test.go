package abfrage

import (
	"testing"

	"github.com/oepnvnet/server/internal/absturz"
)

// Stürzt eine Abfrage in ihrer eigenen Goroutine ab, bekommt die Anfrage einen Fehler, und der Dienst läuft weiter.
func TestSicher(t *testing.T) {
	fehler := make(chan error)
	go func() { fehler <- sicher(func() error { panic("kaputt") }) }()
	if err := <-fehler; absturz.Aus(err) == nil {
		t.Errorf("%v", err)
	}
}
