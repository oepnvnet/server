package grenzen

import (
	"fmt"
	"strings"
)

// Gebiet nennt Bundesland, Kreis und Gemeinde eines Punkts; AGS ist der achtstellige Gemeindeschlüssel.
type Gebiet struct {
	Land, Kreis, Gemeinde, AGS string
}

// Gebiete ordnet Punkte Bundesland, Kreis und Gemeinde zu. Kreise und Gemeinden heißen eindeutig:
// Kreise als „Bezeichnung Name“ (etwa „Landkreis Kassel“ und „Kreisfreie Stadt Kassel“), Gemeinden mit
// dem Kreis in Klammern, wenn der Name mehrfach vorkommt (etwa „Neustadt (Landkreis Coburg)“).
type Gebiete struct {
	laender, gemeinden *Grenzen
	kreis              map[string]string // fünfstelliger Kreisschlüssel → Name
	gemeinde           map[string]string // Gemeindeschlüssel → eindeutiger Name
	unbekannt          string
}

// NeueGebiete verbindet Landesgrenzen, Gemeinden (Schlüssel AGS, Name) und Kreise (Schlüssel AGS, Name,
// Zusatz Bezeichnung). Fehlt eine Angabe, bleibt das Feld leer bzw. unbekannt.
func NeueGebiete(laender, gemeinden, kreise *Grenzen, unbekannt string) *Gebiete {
	g := &Gebiete{laender: laender, gemeinden: gemeinden, kreis: map[string]string{}, gemeinde: map[string]string{}, unbekannt: unbekannt}
	// Kreise: „Bezeichnung Name“, bei Gleichheit mit Schlüssel
	zahl := map[string]int{}
	roh := map[string]string{}
	kurz := map[string]string{}
	for _, k := range kreise.Alle() {
		if k.Schluessel == "" || roh[k.Schluessel] != "" {
			continue
		}
		name := k.Name
		if len(k.Zusatz) > 0 && k.Zusatz[0] != "" {
			name = k.Zusatz[0] + " " + k.Name
		}
		roh[k.Schluessel], kurz[k.Schluessel] = name, k.Name
		zahl[name]++
	}
	for s, n := range roh {
		if zahl[n] > 1 {
			n = fmt.Sprintf("%s (%s)", n, s)
		}
		g.kreis[s] = n
	}
	// Gemeinden: eine je Schlüssel (Land- und Wasserflächen tragen denselben), Name mit Kreis bei Gleichheit
	namen := map[string]string{}
	zahl = map[string]int{}
	for _, f := range gemeinden.Alle() {
		if f.Schluessel == "" || namen[f.Schluessel] != "" {
			continue
		}
		namen[f.Schluessel] = f.Name
		zahl[f.Name]++
	}
	// Heißt genau eine der Städte wie ihr Kreis und ist selbst einer (kreisfreie Stadt, Stadtkreis), behält sie den Namen:
	// „Essen“ ist die Stadt, „Essen (Landkreis Cloppenburg)“ die Gemeinde
	kreisfrei := map[string]string{}
	for s, n := range namen {
		if len(s) >= 5 && kurz[s[:5]] == n && (strings.HasPrefix(roh[s[:5]], "Kreisfreie Stadt ") || strings.HasPrefix(roh[s[:5]], "Stadtkreis ")) {
			if kreisfrei[n] == "" {
				kreisfrei[n] = s
			} else {
				kreisfrei[n] = "mehrere"
			}
		}
	}
	mitKreis := map[string]int{}
	for s, n := range namen {
		if zahl[n] > 1 && kreisfrei[n] != s {
			n = fmt.Sprintf("%s (%s)", n, g.kreisName(s))
			mitKreis[n]++
		}
		g.gemeinde[s] = n
	}
	for s, n := range g.gemeinde {
		if mitKreis[n] > 1 {
			g.gemeinde[s] = fmt.Sprintf("%s (%s, %s)", namen[s], g.kreisName(s), s)
		}
	}
	return g
}

// NenneUm gibt einzelnen Gemeinden einen anderen Namen (Gemeindeschlüssel → Name). VG250 nennt Frankfurt (Oder) nur
// „Frankfurt“; so heißt für Besucher Frankfurt am Main. Vor der ersten Bestimmung aufrufen.
func (g *Gebiete) NenneUm(namen map[string]string) {
	for s, n := range namen {
		if _, ok := g.gemeinde[s]; ok {
			g.gemeinde[s] = n
		}
	}
}

// MitGemeinden meldet, ob Gemeinden geladen sind (sonst bleibt der Gemeindeschlüssel immer leer).
func (g *Gebiete) MitGemeinden() bool { return g != nil && g.gemeinden != nil }

func (g *Gebiete) kreisName(ags string) string {
	if len(ags) < 5 {
		return g.unbekannt
	}
	if n, ok := g.kreis[ags[:5]]; ok {
		return n
	}
	return "Kreis " + ags[:5]
}

// Bestimme liefert das Gebiet des Punkts; Unbekanntes trägt den Text unbekannt.
func (g *Gebiete) Bestimme(lat, lon float64) Gebiet {
	if g == nil {
		return Gebiet{}
	}
	aus := Gebiet{Land: g.laender.Land(lat, lon), Kreis: g.unbekannt, Gemeinde: g.unbekannt}
	if aus.Land == "" {
		aus.Land = g.unbekannt
	}
	if f := g.gemeinden.Finde(lat, lon); f != nil && f.Schluessel != "" {
		aus.AGS, aus.Kreis, aus.Gemeinde = f.Schluessel, g.kreisName(f.Schluessel), g.gemeinde[f.Schluessel]
	}
	return aus
}
