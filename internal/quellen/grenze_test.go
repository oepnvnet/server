package quellen

import (
	"context"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/abruf"
	"github.com/oepnvnet/server/internal/einstellungen"
)

type grenzHoler struct{ grenzen []int64 }

func (h *grenzHoler) Hole(_ context.Context, a abruf.Anfrage) (abruf.Ergebnis, error) {
	h.grenzen = append(h.grenzen, a.MaxGroesse)
	return abruf.Ergebnis{Status: 200, Inhalt: []byte(`<a href="10minutenwerte_TU_00044_now.zip">x</a>`)}, nil
}

func (h *grenzHoler) Erfolgreich(strom string) bool { return true }

// Auch das Verzeichnis, das eine Quelle vor dem Takt liest, hat die Grenze der Quelle. Das Gedächtnis der gelungenen Ströme
// bleibt erreichbar: Eine unveränderliche Datei kommt nicht ein zweites Mal.
func TestVorabrufHatDieGrenzeDerQuelle(t *testing.T) {
	e := einstellungen.Vorgaben().Quellen["dwd_zehn_tu"]
	e.MaxAntwortGroesse, e.NurNeue = 4321, true
	h := &grenzHoler{}
	q, err := Baue("dwd_zehn_tu", e, h)
	if err != nil {
		t.Fatal(err)
	}
	a, err := q.Anfragen(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(h.grenzen) != 1 || h.grenzen[0] != 4321 {
		t.Fatalf("Grenzen der Vorabrufe: %v", h.grenzen)
	}
	if len(a) != 1 { // die Stationsliste kommt jeden Takt
		t.Fatalf("schon gelungene Datei erneut angefragt: %v", a)
	}
}
