// osmzaehlung zählt Bahnübergänge und Ampeln je Gemeinde in einem Auszug von OpenStreetMap und schreibt die Tabelle osm
// des Umweltlaufs. Er läuft einmal im Jahr von Hand, nicht auf dem Server (docs/betrieb.md, „Bahnübergänge und Ampeln“):
//
//	go run ./internal/umwelt/osmzaehlung germany-latest.osm.pbf gemeinden.json.gz > internal/umwelt/tabellen/osm.csv
//
// gemeinden.json.gz ist die gepackte Antwort von editor.gemeinden_url (BKG VG250), damit die Schlüssel dieselben sind wie in den Fakten.
package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"runtime"
	"slices"
	"time"

	"github.com/paulmach/osm"
	"github.com/paulmach/osm/osmpbf"

	"github.com/oepnvnet/server/internal/gleise"
	"github.com/oepnvnet/server/internal/grenzen"
)

// OpenStreetMap hat je Gleis einen Punkt für den Übergang und je Zufahrt einen für die Ampel. Punkte, die höchstens so viele
// Meter auseinanderliegen (auch über Zwischenpunkte), zählen als eine Stelle. Mit 40 m kommen für Berlin rund 2.340 und für
// Hamburg rund 1.880 Ampelanlagen heraus; die Städte nannten 2.147 und 1.719 (Bericht des Berliner Senats von 2016).
const (
	abstandUebergang = 30
	abstandAmpel     = 40
)

func main() {
	if len(os.Args) != 3 {
		log.Fatal("Aufruf: osmzaehlung <auszug.osm.pbf> <gemeinden.json.gz>")
	}
	if err := zaehle(os.Args[1], os.Args[2], os.Stdout); err != nil {
		log.Fatal(err)
	}
}

// bahn sagt, ob auf dem Weg Züge im Linienverkehr fahren können: ohne Straßenbahn, Werk-, Museums- und Abstellgleise.
// light_rail sind in OpenStreetMap die S-Bahnen in Berlin und Hamburg mit Stromschiene, aber auch Stadtbahnen, deren
// Kreuzungen mit Straßen (allein in Köln rund 300) keine Bahnübergänge sind wie bei der Eisenbahn.
func bahn(w *osm.Way) bool {
	art := w.Tags.Find("railway")
	return (art == "rail" || art == "narrow_gauge" || art == "light_rail" && w.Tags.Find("electrified") == "rail") &&
		!slices.Contains([]string{"yard", "spur"}, w.Tags.Find("service")) &&
		!slices.Contains([]string{"industrial", "military", "test", "tourism"}, w.Tags.Find("usage"))
}

// ampel gilt für Ampeln an Kreuzungen und an Überwegen.
func ampel(t osm.Tags) bool {
	return t.Find("highway") == "traffic_signals" ||
		t.Find("highway") == "crossing" && (t.Find("crossing") == "traffic_signals" || t.Find("crossing:signals") == "yes")
}

func zaehle(auszug, gemeinden string, aus io.Writer) error {
	g, err := grenzen.LiesDatei(gemeinden, grenzen.Felder{Name: []string{"gen", "GEN"}, Schluessel: []string{"ags", "AGS"}})
	if err != nil {
		return err
	}
	amGleis := map[osm.NodeID]bool{}
	stand, err := durchlaufe(auszug, func(s *osmpbf.Scanner) {
		s.SkipNodes, s.SkipRelations, s.FilterWay = true, true, bahn
	}, func(o osm.Object) {
		for _, n := range o.(*osm.Way).Nodes {
			amGleis[n.ID] = true
		}
	})
	if err != nil {
		return err
	}
	var uebergaenge, ampeln []gleise.Punkt
	if _, err = durchlaufe(auszug, func(s *osmpbf.Scanner) {
		s.SkipWays, s.SkipRelations = true, true
		s.FilterNode = func(n *osm.Node) bool { return n.Tags.Find("railway") == "level_crossing" || ampel(n.Tags) }
	}, func(o osm.Object) {
		n := o.(*osm.Node)
		p := gleise.Punkt{n.Lat, n.Lon}
		if n.Tags.Find("railway") == "level_crossing" && amGleis[n.ID] {
			uebergaenge = append(uebergaenge, p)
		}
		if ampel(n.Tags) {
			ampeln = append(ampeln, p)
		}
	}); err != nil {
		return err
	}
	je := map[string]*[2]int{}
	for _, x := range g.Alle() {
		if len(x.Schluessel) == 8 {
			je[x.Schluessel] = &[2]int{}
		}
	}
	for i, art := range []struct {
		name    string
		punkte  []gleise.Punkt
		abstand float64
	}{{"Bahnübergänge", uebergaenge, abstandUebergang}, {"Ampeln", ampeln, abstandAmpel}} {
		drin := 0
		for _, p := range stellen(art.punkte, art.abstand) {
			if x := g.Finde(p[0], p[1]); x != nil && je[x.Schluessel] != nil {
				je[x.Schluessel][i]++
				drin++
			}
		}
		log.Printf("%s: %d Punkte, %d Stellen in Deutschland (bei halbem Abstand %d, bei doppeltem %d, mit Ausland)", art.name, len(art.punkte), drin,
			len(stellen(art.punkte, art.abstand/2)), len(stellen(art.punkte, art.abstand*2)))
	}
	schluessel := make([]string, 0, len(je))
	for ags := range je {
		schluessel = append(schluessel, ags)
	}
	slices.Sort(schluessel)
	w := bufio.NewWriter(aus)
	fmt.Fprintf(w, "# Bahnübergänge und Ampeln je Gemeinde, gezählt in OpenStreetMap (Auszug der Geofabrik für Deutschland).\n"+
		"# © OpenStreetMap-Mitwirkende, https://www.openstreetmap.org/copyright. Diese Tabelle steht unter der Open Database License (ODbL) 1.0,\n"+
		"# https://opendatacommons.org/licenses/odbl/1-0/, nicht unter der Lizenz des Programms. Gemeinden: © GeoBasis-DE / BKG, VG250, dl-de/by-2-0.\n"+
		"# Erzeugt von internal/umwelt/osmzaehlung, nicht von Hand ändern (docs/betrieb.md, „Bahnübergänge und Ampeln“).\n"+
		"stand,gemeinde,bahnuebergaenge,ampeln\n")
	for _, ags := range schluessel {
		fmt.Fprintf(w, "%s,%s,%d,%d\n", stand.Format(time.DateOnly), ags, je[ags][0], je[ags][1])
	}
	return w.Flush()
}

// stellen fasst Punkte zusammen, die höchstens abstand Meter auseinanderliegen, und liefert je Stelle die Mitte.
func stellen(punkte []gleise.Punkt, abstand float64) []gleise.Punkt {
	eltern := make([]int, len(punkte))
	for i := range eltern {
		eltern[i] = i
	}
	wurzel := func(i int) int {
		for eltern[i] != i {
			eltern[i] = eltern[eltern[i]]
			i = eltern[i]
		}
		return i
	}
	// Zellen, in denen der Abstand überall in Deutschland in die Nachbarzelle passt (ein Grad Länge hat dort mindestens 63 km)
	hoehe, breite := abstand/111_000, abstand/63_000
	zellen := map[[2]int][]int{}
	for i, p := range punkte {
		z := [2]int{int(p[0] / hoehe), int(p[1] / breite)}
		for dy := -1; dy <= 1; dy++ {
			for dx := -1; dx <= 1; dx++ {
				for _, j := range zellen[[2]int{z[0] + dy, z[1] + dx}] {
					if gleise.Meter(p, punkte[j]) <= abstand {
						eltern[wurzel(i)] = wurzel(j)
					}
				}
			}
		}
		zellen[z] = append(zellen[z], i)
	}
	summe := map[int][3]float64{}
	for i, p := range punkte {
		s := summe[wurzel(i)]
		summe[wurzel(i)] = [3]float64{s[0] + p[0], s[1] + p[1], s[2] + 1}
	}
	aus := make([]gleise.Punkt, 0, len(summe))
	for _, s := range summe {
		aus = append(aus, gleise.Punkt{s[0] / s[2], s[1] / s[2]})
	}
	return aus
}

func durchlaufe(pfad string, setze func(*osmpbf.Scanner), je func(osm.Object)) (time.Time, error) {
	d, err := os.Open(pfad)
	if err != nil {
		return time.Time{}, err
	}
	defer d.Close()
	s := osmpbf.New(context.Background(), d, runtime.NumCPU())
	defer s.Close()
	setze(s)
	h, err := s.Header()
	if err != nil {
		return time.Time{}, fmt.Errorf("Der Auszug %s ist nicht lesbar: %w", pfad, err)
	}
	for s.Scan() {
		je(s.Object())
	}
	return h.ReplicationTimestamp, s.Err()
}
