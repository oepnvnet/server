package rekonstruktion

import (
	"cmp"
	"regexp"
	"strings"

	"github.com/oepnvnet/server/internal/einstellungen"
)

// betreiberRegeln machen aus dem agency_name des Fahrplans den Namen des Unternehmens. Der Fahrplan nennt manches
// Unternehmen doppelt („Ostdeutsche Eisenbahn GmbH“ und „ODEG Ostdeutsche Eisenbahn GmbH“), mit angehängter Zählnummer
// („vlexx1“) oder nennt statt eines Unternehmens eine Kennung aus der Planung („Bus8“).
type betreiberRegeln struct {
	namen     map[string]string // editor.betreiber_namen
	unbekannt *regexp.Regexp    // editor.betreiber_unbekannt, nil: keine
}

func neueBetreiberRegeln(e einstellungen.Editor) (*betreiberRegeln, error) {
	r := &betreiberRegeln{namen: map[string]string{}}
	for _, s := range e.BetreiberNamen {
		von, zu, err := einstellungen.BetreiberName(s)
		if err != nil {
			return nil, err
		}
		r.namen[von] = zu
	}
	var err error
	r.unbekannt, err = einstellungen.BetreiberUnbekannt(e.BetreiberUnbekannt)
	return r, err
}

// zaehlnummer: eine Nummer direkt an einem Wort („GmbH1“, „vlexx1“, aber nicht „Linie U35“) oder zwei Ziffern dahinter
// („RVM Kreis Coesfeld 33“).
var zaehlnummer = regexp.MustCompile(`(\p{L}{3})\d{1,2}$|(\S) \d{2}$`)

// name liefert den Namen des Unternehmens. Platzhalter heißen „unbekannt (Bus8)“: So bleiben Linien gleichen Namens aus
// verschiedenen Gegenden getrennt, die Dimension Betreiber fasst sie zu „unbekannt“ zusammen.
func (r *betreiberRegeln) name(agency string) string {
	if n, ok := r.namen[agency]; ok {
		return n
	}
	s := strings.Join(strings.Fields(strings.ReplaceAll(agency, "_", " ")), " ")
	s = zaehlnummer.ReplaceAllString(s, "$1$2")
	if n, ok := r.namen[s]; ok {
		return n
	}
	if s != "" && r.unbekannt != nil && r.unbekannt.MatchString(s) {
		return einstellungen.BetreiberUnbekanntVorsatz + agency + ")"
	}
	return s
}

// agencyName liefert den Namen, wie er im Fahrplan steht.
func (l *Linie) agencyName() string { return cmp.Or(l.agency, l.Betreiber) }

func betreiberUnbekannt(name string) bool {
	return name == "" || strings.HasPrefix(name, einstellungen.BetreiberUnbekanntVorsatz)
}

// betreiberAnzeige ist der Betreiber für Karte und Fahrten: leer, wenn der Fahrplan kein Unternehmen nennt.
func betreiberAnzeige(name string) string {
	if betreiberUnbekannt(name) {
		return ""
	}
	return name
}

// benenneBetreiber setzt an allen Linien den Namen des Unternehmens.
func (p *Fahrplan) benenneBetreiber(r *betreiberRegeln) {
	if r == nil {
		return
	}
	merk := map[string]string{}
	for i := range p.Linien {
		b := p.Linien[i].agencyName()
		n, ok := merk[b]
		if !ok {
			n = r.name(b)
			merk[b] = n
		}
		p.Linien[i].agency, p.Linien[i].Betreiber = b, n
	}
}

// MitBetreibern setzt die Regeln für die Namen der Unternehmen (editor.betreiber_namen, editor.betreiber_unbekannt).
// Aufruf vor Lauf.
func (a *Auskunft) MitBetreibern(e einstellungen.Editor) error {
	r, err := neueBetreiberRegeln(e)
	a.betreiber = r
	return err
}
