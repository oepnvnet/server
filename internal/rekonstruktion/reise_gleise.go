package rekonstruktion

import (
	"context"
	"time"
)

// Gleise der Reise: IRIS kennt je Zug und Bahnhof das geplante Gleis und Gleiswechsel. Zugeordnet wird wie bei der
// Bahntafel über Zugnummer und Soll-Minute, an der Abfahrt zuerst, am Ausstieg über die Ankunft. Fahrten ohne
// Zugnummer und Bahnhöfe ohne IRIS bleiben ohne Gleis.

// addTripPlatforms ergänzt die Gleise an allen Halten der drei Fassungen mit einer Abfrage. Ohne Gleisquelle bleibt
// alles leer; bei einem Fehler kommt ein Hinweis dazu, die übrige Antwort bleibt vollständig.
func (a *Auskunft) addTripPlatforms(ctx context.Context, ant *Antwort) {
	source, ok := a.q.(Gleisquelle)
	if !ok {
		return
	}
	versions := []*Fassung{&ant.Soll, &ant.Realistisch, &ant.Rueckblickend}
	var trains []string // roh und bereinigt: IRIS schreibt Nummern ohne führende Nullen
	var first, last Datum
	for _, v := range versions {
		for _, x := range v.Abschnitte {
			if x.Art != "fahrt" || x.Nummer == "" {
				continue
			}
			t, err := time.Parse(time.DateOnly, x.Betriebstag)
			if err != nil {
				continue
			}
			d := DatumAus(t)
			if first == 0 || d < first {
				first = d
			}
			// Fahrten über Mitternacht: IRIS führt sie unter dem Tag des Halts
			if end := DatumAus(x.An.In(a.zone)); end > last {
				last = end
			}
			if d > last {
				last = d
			}
			trains = append(trains, x.Nummer, ZugNummer(x.Nummer))
		}
	}
	if len(trains) == 0 {
		return
	}
	found, err := source.TafelGleise(ctx, first, last, trains)
	if err != nil {
		a.log.Warn("Gleise für die Reise nicht gelesen", "fehler", err)
		vermisst(ctx)
		ant.Hinweise = append(ant.Hinweise, "Die Gleise ließen sich gerade nicht laden; die Reise steht ohne Gleisangaben da.")
		return
	}
	for _, v := range versions {
		for i := range v.Abschnitte {
			x := &v.Abschnitte[i]
			if x.Art != "fahrt" || x.Nummer == "" {
				continue
			}
			train := ZugNummer(x.Nummer)
			for k := range x.Halte {
				setPlatform(&x.Halte[k], train, found)
			}
		}
	}
}

// setPlatform trägt das Gleis eines Halts ein: das der Abfahrt, sonst das der Ankunft.
func setPlatform(h *HaltZeit, train string, found map[irisSchluessel][2]string) {
	var hit [2]string
	ok := false
	if h.SollAb != nil {
		hit, ok = found[irisSchluessel{train, h.SollAb.Unix() / 60}]
	}
	if !ok && h.SollAn != nil {
		hit, ok = found[irisSchluessel{"an:" + train, h.SollAn.Unix() / 60}]
	}
	if !ok {
		return
	}
	h.Platform = hit[0]
	if hit[1] != "" && hit[1] != hit[0] {
		h.PlatformActual = hit[1]
	}
}
