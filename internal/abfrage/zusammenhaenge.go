package abfrage

import (
	"context"

	"github.com/oepnvnet/server/internal/zusammenhang"
)

// Zusammenhaenge liefert, was Regen, Spiele und Ferien mit der Pünktlichkeit machen. Der Verarbeiter rechnet einmal am Tag;
// hier wird nur gelesen. Ohne Umweltdaten gibt es keine Antwort.
func (d *Dienst) Zusammenhaenge(ctx context.Context) (*zusammenhang.Antwort, error) {
	a, err := zusammenhang.Neueste(d.grenzen(ctx), d.l)
	if err != nil {
		return nil, uebersetze(err)
	}
	if a == nil {
		return nil, &Fehler{Text: "Noch nichts ausgewertet. Morgen noch einmal nachsehen.", Art: "unbekannt"}
	}
	return a, nil
}
