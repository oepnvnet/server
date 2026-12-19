package verarbeitung

import (
	"encoding/xml"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oepnvnet/server/internal/rohspeicher"
)

// IRIS liest Antworten der IRIS-Schnittstelle: plan/<eva>/<JJMMTT>/<HH> und fchg/<eva>.
// Änderungen und Meldungen werden nur geschrieben, wenn sie neu sind.
type IRIS struct {
	mu       sync.Mutex
	stand    map[string]map[uint64]uint64 // je Betriebstag: schluessel(eva, id, art) → Fingerabdruck
	meldung  map[uint64]uint64
	meldTage map[uint64]string // Schlüssel → Abruftag, zum Aufräumen
	geraeumt string            // Grenze der letzten Aufräumrunde; aufgeräumt wird einmal je Tag
}

func NeuIRIS() *IRIS {
	return &IRIS{stand: map[string]map[uint64]uint64{}, meldung: map[uint64]uint64{}, meldTage: map[uint64]string{}}
}

type irisTafel struct {
	EVA   string     `xml:"eva,attr"`
	Halte []irisHalt `xml:"s"`
}

type irisHalt struct {
	ID      string        `xml:"id,attr"`
	EVA     string        `xml:"eva,attr"`
	Zug     *irisZug      `xml:"tl"`
	An      *irisEreignis `xml:"ar"`
	Ab      *irisEreignis `xml:"dp"`
	Meldung []irisMeldung `xml:"m"`
}

type irisZug struct {
	Filter    string `xml:"f,attr"`
	Typ       string `xml:"t,attr"`
	Betreiber string `xml:"o,attr"`
	Kategorie string `xml:"c,attr"`
	Nummer    string `xml:"n,attr"`
}

type irisEreignis struct {
	PT      string        `xml:"pt,attr"`
	PP      string        `xml:"pp,attr"`
	PPTH    string        `xml:"ppth,attr"`
	CT      string        `xml:"ct,attr"`
	CP      string        `xml:"cp,attr"`
	CS      string        `xml:"cs,attr"`
	CLT     string        `xml:"clt,attr"`
	CPTH    string        `xml:"cpth,attr"`
	Linie   string        `xml:"l,attr"`
	Meldung []irisMeldung `xml:"m"`
}

type irisMeldung struct {
	ID        string `xml:"id,attr"`
	Typ       string `xml:"t,attr"`
	Code      string `xml:"c,attr"`
	Kategorie string `xml:"cat,attr"`
	Prio      string `xml:"pr,attr"`
	Von       string `xml:"from,attr"`
	Bis       string `xml:"to,attr"`
	TS        string `xml:"ts,attr"`
	Del       string `xml:"del,attr"`
}

var irisIDMuster = regexp.MustCompile(`^-?[0-9]+-([0-9]{6})[0-9]{4}-[0-9]+$`)

// irisZeit liest JJMMTTHHMM in der Ortszeit zone und liefert UTC; leer oder ungültig ergibt NULL.
func irisZeit(s string, zone *time.Location) *time.Time {
	if len(s) != 10 {
		return nil
	}
	t, err := time.ParseInLocation("0601021504", s, zone)
	if err != nil {
		return nil
	}
	return zeiger(t.UTC())
}

func evaZahl(s string) uint32 {
	n, _ := strconv.ParseUint(s, 10, 32)
	return uint32(n)
}

func (p *IRIS) Verarbeite(k Kontext, aus Ausgabe) error {
	d := k.Datensatz
	if d.Art != rohspeicher.ArtAntwort || len(d.Inhalt) == 0 {
		return nil
	}
	art, rest, _ := strings.Cut(d.Strom, "/")
	evaStrom, _, _ := strings.Cut(rest, "/")
	var tafel irisTafel
	if err := xml.Unmarshal(d.Inhalt, &tafel); err != nil {
		return fmt.Errorf("IRIS-Antwort %s ist kein lesbares XML: %w", d.Strom, err)
	}
	zone := k.Zone
	if zone == nil {
		zone = time.UTC
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	raeume(p.stand, d.Zeit)
	p.raeumeMeldungen(d.Zeit)

	for _, h := range tafel.Halte {
		eva := h.EVA
		if eva == "" {
			eva = tafel.EVA
		}
		if eva == "" {
			eva = evaStrom
		}
		evaNr := evaZahl(eva)
		betriebstag := time.Unix(0, 0).UTC()
		tagText := ""
		if m := irisIDMuster.FindStringSubmatch(h.ID); m != nil {
			betriebstag = datum("20" + m[1])
			tagText = "20" + m[1]
		}

		if art == "plan" {
			zug := h.Zug
			if zug == nil {
				zug = &irisZug{}
			}
			an, ab := h.An, h.Ab
			if an == nil {
				an = &irisEreignis{}
			}
			if ab == nil {
				ab = &irisEreignis{}
			}
			linie := an.Linie
			if linie == "" {
				linie = ab.Linie
			}
			if err := aus.Fuege("iris_plan", betriebstag, evaNr, h.ID, d.Zeit, zug.Kategorie, zug.Nummer, zug.Betreiber, zug.Typ, zug.Filter, linie,
				irisZeit(an.PT, zone), irisZeit(ab.PT, zone), an.PP, ab.PP, an.PPTH, ab.PPTH); err != nil {
				return err
			}
		} else {
			for _, e := range []struct {
				art string
				ev  *irisEreignis
			}{{"ar", h.An}, {"dp", h.Ab}} {
				if e.ev == nil {
					continue
				}
				ev := e.ev
				ist, storno := irisZeit(ev.CT, zone), irisZeit(ev.CLT, zone)
				fa := fingerabdruck(ist, ev.CP, ev.CS, storno, ev.CPTH, ev.Linie)
				if !neu(p.stand, tagText, schluessel(eva, h.ID, e.art), fa) {
					continue
				}
				if err := aus.Fuege("iris_aenderung", betriebstag, evaNr, h.ID, d.Zeit, e.art, ist, ev.CP, ev.CS, storno, ev.CPTH, ev.Linie); err != nil {
					return err
				}
			}
		}

		meldungen := append([]irisMeldung{}, h.Meldung...)
		for _, ev := range []*irisEreignis{h.An, h.Ab} {
			if ev != nil {
				meldungen = append(meldungen, ev.Meldung...)
			}
		}
		for _, m := range meldungen {
			if err := p.meldungSchreiben(m, evaNr, h.ID, d, zone, aus); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *IRIS) meldungSchreiben(m irisMeldung, eva uint32, id string, d rohspeicher.Datensatz, zone *time.Location, aus Ausgabe) error {
	s := schluessel(m.ID, strconv.FormatUint(uint64(eva), 10), id)
	fa := fingerabdruck(m.Typ, m.Code, m.Kategorie, m.Prio, m.Von, m.Bis, m.TS, m.Del)
	if alt, ok := p.meldung[s]; ok && alt == fa {
		return nil
	}
	p.meldung[s] = fa
	p.meldTage[s] = d.Zeit.Format("20060102")
	var code *uint16
	if c, err := strconv.ParseUint(m.Code, 10, 16); err == nil {
		code = zeiger(uint16(c))
	}
	geloescht := uint8(0)
	if m.Del == "1" {
		geloescht = 1
	}
	return aus.Fuege("iris_meldung", m.ID, eva, id, d.Zeit, m.Typ, code, m.Kategorie, m.Prio, irisZeit(m.Von, zone), irisZeit(m.Bis, zone), irisZeit(m.TS, zone), geloescht)
}

// raeumeMeldungen vergisst Meldungen, die seit mehr als zwei Tagen nicht mehr gesehen wurden.
func (p *IRIS) raeumeMeldungen(abgerufen time.Time) {
	grenze := abgerufen.AddDate(0, 0, -2).Format("20060102")
	if grenze == p.geraeumt {
		return // lief bei jedem Datensatz über alle Meldungen: 47 % der CPU (Profil 06.10.2026)
	}
	p.geraeumt = grenze
	for s, tag := range p.meldTage {
		if tag < grenze {
			delete(p.meldTage, s)
			delete(p.meldung, s)
		}
	}
}
