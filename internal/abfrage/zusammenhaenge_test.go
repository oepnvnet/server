package abfrage

import (
	"context"
	"errors"
	"testing"

	"github.com/oepnvnet/server/internal/einstellungen"
)

// Ausgeliefert wird der zuletzt gerechnete Stand; solange keiner da ist, sagt die Antwort das, statt leer zu sein.
func TestZusammenhaenge(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	v, _ := LadeVerzeichnis(e, vorgabeGattungen)
	l := &sqlLeser{}
	d := NeuerDienst(v, l, e)
	var fe *Fehler
	if _, err := d.Zusammenhaenge(context.Background()); !errors.As(err, &fe) || fe.Art != "unbekannt" {
		t.Fatalf("ohne Stand: %v", err)
	}
	l.regeln = append(l.regeln, struct {
		teil   string
		zeilen [][]any
	}{"FROM zusammenhang_aussage ORDER BY stand DESC", [][]any{{`{"von":"2026-10-06","aussagen":[{"frage":"regen","art":"bus","mit":10.5,"ohne":8.4}]}`}}})
	a, err := d.Zusammenhaenge(context.Background())
	if err != nil || len(a.Aussagen) != 1 || a.Aussagen[0].Mit != 10.5 {
		t.Fatalf("%+v %v", a, err)
	}
}
