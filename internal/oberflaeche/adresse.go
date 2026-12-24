package oberflaeche

import (
	"cmp"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Adressen der Oberfläche, gleich gebaut wie `pfad` in src/lib/weg.svelte.ts von oepnvnet/frontend: die Seite als Pfad,
// was gewählt ist als lesbare Parameter in fester Reihenfolge, Vorgaben fallen heraus. Dieselbe Ansicht hat so auf dem
// Server und im Browser dieselbe Adresse (Kanon für Suchmaschinen, Ziel von Teilen-Links).

// Vorgaben der Seiten; sie stehen nie in einer Adresse.
var vorgaben = map[string]map[string]string{
	"verbindung": {"tage": "werktag", "ab": "6", "bis": "9"},
	"lage":       {"verkehr": "zug,sbahn,stadtbahn,bus", "wissen": "ist"},
	"erkunden":   {"kennzahl": "puenktlichkeit", "toleranz": "5"},
	"abfrage":    {"kennzahl": "puenktlichkeit", "toleranz": "5"},
}

// ordnung der festen Parameter; Bedingungen (Dimensionen) folgen nach dem Alphabet, ihre Ausschlüsse (nicht_) zuletzt.
var ordnung = []string{"von", "nach", "tag", "bis", "ab", "zeit", "tage", "stunde", "halt", "kennzahl", "toleranz", "je", "verkehr", "wissen"}

func rang(k string) (int, int) {
	if i := slices.Index(ordnung, k); i >= 0 {
		return 0, i
	}
	if strings.HasPrefix(k, "nicht_") {
		return 2, 0
	}
	return 1, 0
}

// pfade der Seiten
var seitenPfad = map[string]string{"ueberblick": "/", "ort": "/ort/", "zug": "/zug/", "linie": "/linie/", "verbindung": "/verbindung",
	"zahlen": "/zahlen", "zusammenhaenge": "/zusammenhaenge", "karte": "/karte", "lage": "/lage", "aufzuege": "/aufzuege", "erkunden": "/erkunden", "abfrage": "/abfrage", "api": "/api"}

// mitNamen: Seiten, deren Pfad einen Namen trägt
var mitNamen = map[string]bool{"ort": true, "zug": true, "linie": true}

// Adresse baut die Adresse der Seite (ueberblick, ort, zug, linie, verbindung, zahlen, zusammenhaenge, karte, lage, aufzuege, erkunden, abfrage)
// mit dem Namen (ort, zug, linie) und den Parametern. Leere Werte und Vorgaben fallen heraus, mehrere Werte stehen als
// wiederholter Parameter.
func Adresse(seite, name string, frage url.Values) string {
	weg := seitenPfad[seite]
	if mitNamen[seite] {
		weg += komponente(name)
	}
	namen := make([]string, 0, len(frage))
	for k := range frage {
		namen = append(namen, k)
	}
	slices.SortFunc(namen, func(a, b string) int {
		ra, ia := rang(a)
		rb, ib := rang(b)
		return cmp.Or(cmp.Compare(ra, rb), cmp.Compare(ia, ib), strings.Compare(a, b))
	})
	var teile []string
	for _, k := range namen {
		werte := frage[k]
		if len(werte) == 1 && werte[0] == vorgaben[seite][k] {
			continue
		}
		for _, w := range werte {
			if w != "" {
				teile = append(teile, formular(k)+"="+formular(w))
			}
		}
	}
	if len(teile) == 0 {
		return weg
	}
	return weg + "?" + strings.Join(teile, "&")
}

// komponente kodiert wie encodeURIComponent.
func komponente(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.IndexByte("-_.!~*'()", c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// formular kodiert wie URLSearchParams (application/x-www-form-urlencoded).
func formular(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		switch {
		case c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.IndexByte("*-._", c) >= 0:
			b.WriteByte(c)
		case c == ' ':
			b.WriteByte('+')
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// Kenntnis sagt der Oberfläche, welche Werte gelten; ohne sie gelten Dimensionen und Kennzahlen nicht.
type Kenntnis struct {
	Dimension func(string) bool // Schlüssel einer Dimension aus /erkunden/verzeichnis
	Kennzahl  func(string) bool
}

var (
	tagForm    = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	zeitForm   = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)
	schluessel = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	klassen    = []string{"zug", "sbahn", "stadtbahn", "bus", "faehre", "sonst"}
)

func istTag(s string) bool {
	_, err := time.Parse(time.DateOnly, s)
	return tagForm.MatchString(s) && err == nil
}

func ganz(s string, von, bis int) bool {
	n, err := strconv.Atoi(s)
	return err == nil && n >= von && n <= bis && strconv.Itoa(n) == s
}

// sauber behält nur die Parameter, die die Seite kennt, mit gültigen Werten (Kanon: was sonst in der Adresse steht,
// fällt heraus).
func (k Kenntnis) sauber(seite string, q url.Values) url.Values {
	aus := url.Values{}
	eins := func(name string, gilt func(string) bool) {
		if w := q.Get(name); w != "" && gilt(w) {
			aus.Set(name, w)
		}
	}
	text := func(s string) bool { return strings.TrimSpace(s) != "" && len(s) <= 200 }
	switch seite {
	case "ueberblick", "zahlen":
		eins("tag", istTag)
	case "ort":
		eins("tag", istTag)
		eins("stunde", func(s string) bool { return ganz(s, 0, 23) })
		eins("halt", text)
	case "verbindung":
		eins("von", text)
		eins("nach", text)
		eins("tage", func(s string) bool { return slices.Contains([]string{"werktag", "samstag", "sonntag", "alle"}, s) })
		eins("ab", func(s string) bool { return ganz(s, 0, 24) })
		eins("bis", func(s string) bool { return ganz(s, 0, 24) })
	case "lage":
		eins("tag", istTag)
		eins("zeit", zeitForm.MatchString)
		eins("verkehr", func(s string) bool {
			for _, x := range strings.Split(s, ",") {
				if !slices.Contains(klassen, x) {
					return false
				}
			}
			return true
		})
		eins("wissen", func(s string) bool { return s == "ist" || s == "stand" })
	case "erkunden", "abfrage":
		eins("von", istTag)
		eins("bis", istTag)
		eins("kennzahl", func(s string) bool { return k.Kennzahl != nil && k.Kennzahl(s) })
		eins("toleranz", func(s string) bool { return ganz(s, 0, 60) })
		if seite == "abfrage" {
			eins("je", func(s string) bool {
				for _, x := range strings.Split(s, ",") {
					if k.Dimension == nil || !k.Dimension(x) {
						return false
					}
				}
				return true
			})
		}
		for name, werte := range q {
			dim := strings.TrimPrefix(name, "nicht_")
			if slices.Contains([]string{"von", "bis", "kennzahl", "toleranz", "je"}, name) || !schluessel.MatchString(dim) || k.Dimension == nil || !k.Dimension(dim) {
				continue
			}
			for _, w := range werte {
				if text(w) {
					aus.Add(name, w)
				}
			}
		}
	}
	return aus
}
