package rekonstruktion

import (
	"regexp"
	"strings"
)

// Namen, wie Fahrgäste sie kennen. linie, nummer und richtung bleiben daneben, wie der Fahrplan sie nennt: Adressen und
// Auswertungen hängen an ihnen.

// zugname nennt die Fahrt f wie auf der Anzeige: „ICE 556“ statt der Linie „ICE 19“, im Nahverkehr die Linie.
func (a *Auskunft) zugname(p *Fahrplan, f int32) string {
	x := p.Fahrten[f]
	l := p.Linien[x.Linie]
	return a.gattungen.Zugname(l.Name, int(l.Typ), ZugNummer(x.Nummer))
}

var (
	zielKlammer = regexp.MustCompile(`\s*\[[^\]]*\]\s*$`)                      // „[Pos 5-6]“
	zielSchnell = regexp.MustCompile(`(\s+(S|U|S\+U|U\+S))+$`)                 // „D-Flughafen Terminal S U“: Zeichen für S- und U-Bahn
	zielStrich  = regexp.MustCompile(`\s*/\s*`)                                // „MG Hbf /Europaplatz“
	zielKurz    = regexp.MustCompile(`^(\p{L}{3,})\.,?\s*`)                    // „Lüd., Bahnhof“
	zielOrt     = regexp.MustCompile(`^(\p{Lu}{1,3})[- ](.+)$`)                // „MG Hbf“, „D-Flughafen“
	kreisZusatz = regexp.MustCompile(`\s*\([^)]*(kreis|Kreis|Stadt )[^)]*\)$`) // „Hagen (Kreisfreie Stadt Hagen)“
)

// ortsKuerzel sind Städte, die der VRR und andere in Haltenamen mit ihrem Kennzeichen abkürzen. Es gilt nur, wenn der Halt
// auch in dieser Gemeinde liegt.
var ortsKuerzel = map[string]string{"D": "Düsseldorf", "MG": "Mönchengladbach", "E": "Essen", "DU": "Duisburg", "BO": "Bochum", "GE": "Gelsenkirchen",
	"KR": "Krefeld", "NE": "Neuss", "SG": "Solingen", "RS": "Remscheid", "W": "Wuppertal", "OB": "Oberhausen", "MH": "Mülheim", "BOT": "Bottrop",
	"DO": "Dortmund", "HER": "Herne", "SZ": "Salzgitter", "K": "Köln", "BN": "Bonn", "HA": "Hagen"}

// nurBahnhofsname: Namen, die ohne die Stadt nichts sagen.
var nurBahnhofsname = map[string]bool{"hauptbahnhof": true, "bahnhof": true, "zob": true, "busbahnhof": true, "rob": true, "omnibusbahnhof": true, "zentrum": true, "rathaus": true, "markt": true, "marktplatz": true, "schule": true}

// lesbaresZiel schreibt den Namen eines Halts als Ziel aus: Stadt vor „Hauptbahnhof“, Abkürzungen der Stadt voll,
// Zeichen und Zusätze für die Technik weg. gemeinde ist die Gemeinde des Halts (leer: unbekannt); sie entscheidet, ob eine
// Abkürzung die Stadt meint.
func lesbaresZiel(name, gemeinde string) string {
	z := zielKlammer.ReplaceAllString(strings.TrimSpace(name), "")
	z = zielStrich.ReplaceAllString(zielSchnell.ReplaceAllString(z, ""), "/")
	if z == "" {
		return name
	}
	stadt := kreisZusatz.ReplaceAllString(gemeinde, "")
	if stadt == "" || strings.Contains(stadt, ".") {
		return z
	}
	klein := ohneUmlaute.Replace(strings.ToLower(stadt))
	if m := zielKurz.FindStringSubmatch(z); m != nil && strings.HasPrefix(klein, ohneUmlaute.Replace(strings.ToLower(m[1]))) && len(stadt) > len(m[1]) {
		return stadt + " " + strings.TrimPrefix(z, m[0])
	}
	if m := zielOrt.FindStringSubmatch(z); m != nil && ortsKuerzel[m[1]] != "" && strings.HasPrefix(stadt, ortsKuerzel[m[1]]) {
		return ortsKuerzel[m[1]] + " " + m[2]
	}
	for _, w := range woerter(z) {
		if !nurBahnhofsname[w] {
			return z
		}
	}
	return stadt + " " + z
}

// zielName ist der letzte Halt h einer Fahrt als lesbares Ziel, je Halt einmal bestimmt, sobald die Gemeinden geladen sind.
func (a *Auskunft) zielName(p *Fahrplan, h int32) string {
	o := ort(p, h)
	if n, ok := p.zielNamen.Load(o); ok {
		return n.(string)
	}
	hh := p.Halte[o]
	g, bereit := a.gemeindeAn(hh.Lat, hh.Lon)
	n := lesbaresZiel(hh.Name, g)
	if bereit {
		p.zielNamen.Store(o, n)
	}
	return n
}
