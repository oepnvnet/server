package rekonstruktion

import (
	"context"
	"strings"
	"time"
)

// Antwort ist das Ergebnis einer Reiseanfrage.
type Antwort struct {
	Von                 Ort       `json:"von"`
	Nach                Ort       `json:"nach"`
	Abfahrt             time.Time `json:"abfahrt"`
	Betriebstag         string    `json:"betriebstag"`
	Fahrplan            string    `json:"fahrplan"`
	Soll                Fassung   `json:"soll"`
	Realistisch         Fassung   `json:"realistisch"`
	Rueckblickend       Fassung   `json:"rueckblickend"`
	OhneEchtzeitProzent int       `json:"ohne_echtzeit_prozent"`
	Hinweise            []string  `json:"hinweise"`
}

// Fassung ist eine der drei Antworten: Soll, realistisch oder rückblickend bestmöglich.
type Fassung struct {
	Erreicht             bool               `json:"erreicht"`
	Ankunft              *time.Time         `json:"ankunft,omitempty"`
	DauerMin             int                `json:"dauer_min"`
	GegenSollMin         *int               `json:"gegen_soll_min,omitempty"`
	Umstiege             int                `json:"umstiege"`
	Abschnitte           []AbschnittAusgabe `json:"abschnitte"`
	Ereignisse           []EreignisAusgabe  `json:"ereignisse,omitempty"`
	Neuplanungen         int                `json:"neuplanungen,omitempty"`
	VerpassteAnschluesse int                `json:"verpasste_anschluesse,omitempty"`
	LetzterHalt          *HaltAusgabe       `json:"letzter_halt,omitempty"`

	ankunft int64
}

type HaltAusgabe struct {
	ID   string  `json:"id"`
	Name string  `json:"name"`
	Lat  float64 `json:"lat"`
	Lon  float64 `json:"lon"`
}

type AbschnittAusgabe struct {
	Art            string           `json:"art"`            // fahrt oder fussweg
	Von            *HaltAusgabe     `json:"von,omitempty"`  // fehlt: Startort
	Nach           *HaltAusgabe     `json:"nach,omitempty"` // fehlt: Zielort
	Ab             time.Time        `json:"ab"`
	An             time.Time        `json:"an"`
	DauerMin       int              `json:"dauer_min"`
	Linie          string           `json:"linie,omitempty"`
	Verkehrsmittel string           `json:"verkehrsmittel,omitempty"`
	Richtung       string           `json:"richtung,omitempty"`
	Nummer         string           `json:"nummer,omitempty"`
	Zug            string           `json:"zug,omitempty"`       // wie auf der Anzeige: „ICE 556“, im Nahverkehr die Linie
	ZielName       string           `json:"ziel_name,omitempty"` // letzter Halt der Fahrt, ausgeschrieben
	Betreiber      string           `json:"betreiber,omitempty"`
	FahrtID        string           `json:"fahrt_id,omitempty"`
	Betriebstag    string           `json:"betriebstag,omitempty"`
	SollAb         *time.Time       `json:"soll_ab,omitempty"`
	SollAn         *time.Time       `json:"soll_an,omitempty"`
	Echtzeit       bool             `json:"echtzeit"`
	Ausgefallen    bool             `json:"ausgefallen,omitempty"` // die ganze Fahrt fiel aus (Stand: alles je Bekannte)
	Meldungen      []MeldungAusgabe `json:"meldungen,omitempty"`
	Halte          []HaltZeit       `json:"halte,omitempty"` // Einstieg, Zwischenhalte, Ausstieg
}

// HaltZeit ist ein Halt im Abschnitt mit Plan und dem, was am Ende über ihn bekannt war (Ist). Der Einstieg hat nur
// Abfahrten, der Ausstieg nur Ankünfte.
type HaltZeit struct {
	HaltAusgabe
	SollAn         *time.Time `json:"soll_an,omitempty"`
	SollAb         *time.Time `json:"soll_ab,omitempty"`
	IstAn          *time.Time `json:"ist_an,omitempty"`
	IstAb          *time.Time `json:"ist_ab,omitempty"`
	Geschaetzt     bool       `json:"geschaetzt,omitempty"`  // keine eigene Angabe: Verspätung vom vorigen Halt übernommen
	Ausgelassen    bool       `json:"ausgelassen,omitempty"` // der Halt entfiel
	Platform       string     `json:"gleis,omitempty"`       // geplantes Gleis laut IRIS
	PlatformActual string     `json:"gleis_ist,omitempty"`   // abweichendes Gleis laut IRIS
}

type MeldungAusgabe struct {
	Art    string     `json:"art"` // stoerung oder hinweis
	Kopf   string     `json:"kopf"`
	Text   string     `json:"text,omitempty"`
	Beginn *time.Time `json:"beginn,omitempty"`
	Ende   *time.Time `json:"ende,omitempty"`
}

type EreignisAusgabe struct {
	Zeit  time.Time    `json:"zeit"`
	Art   string       `json:"art"`
	Text  string       `json:"text"`
	Halt  *HaltAusgabe `json:"halt,omitempty"`
	Linie string       `json:"linie,omitempty"`
}

// Verkehrsmittel benennt einen GTFS route_type (Grund- und erweiterte Werte).
func Verkehrsmittel(typ uint16) string {
	switch {
	case typ == 0 || (typ >= 900 && typ < 1000):
		return "Straßenbahn"
	case typ == 1 || (typ >= 400 && typ < 500):
		return "U-Bahn"
	case typ == 109:
		return "S-Bahn"
	case typ == 2 || (typ >= 100 && typ < 200):
		return "Zug"
	case typ == 3 || (typ >= 700 && typ < 800) || (typ >= 200 && typ < 300):
		return "Bus"
	case typ == 4 || (typ >= 1000 && typ < 1100) || typ == 1200:
		return "Fähre"
	case typ == 5 || typ == 6 || typ == 7 || (typ >= 1300 && typ < 1500):
		return "Seilbahn"
	case typ == 11 || typ == 800:
		return "O-Bus"
	case typ == 715 || typ == 1500 || typ == 1501:
		return "Rufbus"
	}
	return "Verkehrsmittel"
}

type antwortBauer struct {
	a    *Auskunft
	p    *Fahrplan
	tage []Tag
	ctx  context.Context
}

func (b antwortBauer) zeit(t int64) time.Time { return time.Unix(t, 0).In(b.a.zone) }

func (b antwortBauer) halt(h int32) *HaltAusgabe {
	if h < 0 {
		return nil
	}
	x := b.p.Halte[h]
	return &HaltAusgabe{ID: x.ID, Name: x.Name, Lat: x.Lat, Lon: x.Lon}
}

func (b antwortBauer) zeitleiste(d Datum) *Zeitleiste {
	for _, t := range b.tage {
		if t.Datum == d {
			return t.Zeitleiste
		}
	}
	return nil
}

func (b antwortBauer) abschnitt(a Abschnitt) AbschnittAusgabe {
	x := AbschnittAusgabe{Art: "fussweg", Von: b.halt(a.Von), Nach: b.halt(a.Nach), Ab: b.zeit(a.Ab), An: b.zeit(a.An), DauerMin: int((a.An - a.Ab + 30) / 60)}
	if a.Fuss {
		return x
	}
	f := b.p.Fahrten[a.Fahrt]
	l := b.p.Linien[f.Linie]
	basis := a.Datum.Basis(b.p.Zone)
	s := b.p.Start[a.Fahrt]
	sollAb, sollAn := b.zeit(basis+int64(b.p.Ab[s+int32(a.PosVon)])), b.zeit(basis+int64(b.p.An[s+int32(a.PosNach)]))
	richtung := f.Ziel
	if richtung == "" { // gtfs.de führt kein trip_headsign: letzter Halt der Fahrt
		_, e := b.p.Positionen(a.Fahrt)
		richtung = b.p.Halte[b.p.HaltIdx[e-1]].Name
	}
	x.Art, x.Linie, x.Verkehrsmittel, x.Richtung, x.Nummer, x.FahrtID = "fahrt", l.Name, Verkehrsmittel(l.Typ), richtung, f.Nummer, f.ID
	_, ende := b.p.Positionen(a.Fahrt)
	x.Zug, x.ZielName = b.a.zugname(b.p, a.Fahrt), b.a.zielName(b.p, b.p.HaltIdx[ende-1])
	x.Betriebstag, x.SollAb, x.SollAn, x.Betreiber = a.Datum.String(), &sollAb, &sollAn, betreiberAnzeige(l.Betreiber)
	x.Echtzeit = b.zeitleiste(a.Datum).HatEchtzeit(a.Fahrt)
	x.Halte, x.Ausgefallen = b.halteZeiten(a, basis, s)
	if m, err := b.a.q.Meldungen(b.ctx, b.a.e.EchtzeitVorrang, []string{f.ID}, []string{l.ID}, b.zeit(a.Ab), b.zeit(a.An)); err != nil {
		b.a.log.Warn("Meldungen zu einer Fahrt der Reise nicht gelesen", "fehler", err)
		vermisst(b.ctx)
	} else {
		gesehen := map[string]bool{}
		for _, y := range m {
			kopf := strings.TrimSpace(y.Kopf)
			if kopf == "" || gesehen[kopf] {
				continue
			}
			gesehen[kopf] = true
			x.Meldungen = append(x.Meldungen, MeldungAusgabe{Art: b.art(y), Kopf: kopf, Text: y.Text, Beginn: y.Beginn, Ende: y.Ende})
		}
	}
	return x
}

// halteZeiten liefert die Halte des Abschnitts von Einstieg bis Ausstieg mit Plan und Ist. Ist ist alles, was je über
// die Fahrt bekannt wurde, auch in der Fassung „Plan“: so steht neben dem Plan, wie die Fahrt tatsächlich lief.
func (b antwortBauer) halteZeiten(a Abschnitt, basis int64, s int32) ([]HaltZeit, bool) {
	var l Lage
	b.zeitleiste(a.Datum).Lage(b.p, a.Fahrt, basis, Ist, &l)
	halte := make([]HaltZeit, 0, a.PosNach-a.PosVon+1)
	for k := a.PosVon; k <= a.PosNach; k++ {
		i := s + int32(k)
		h := HaltZeit{HaltAusgabe: *b.halt(b.p.HaltIdx[i])}
		sollAn, sollAb := b.zeit(basis+int64(b.p.An[i])), b.zeit(basis+int64(b.p.Ab[i]))
		if k > a.PosVon {
			h.SollAn = &sollAn
		}
		if k < a.PosNach {
			h.SollAb = &sollAb
		}
		if l.Echtzeit && !l.Ausgefallen {
			istAn, istAb := b.zeit(l.An[k]), b.zeit(l.Ab[k])
			if k > a.PosVon {
				h.IstAn = &istAn
			}
			if k < a.PosNach {
				h.IstAb = &istAb
			}
			h.Geschaetzt = l.an[k] == keinWert && l.ab[k] == keinWert
			h.Ausgelassen = !l.Bedient[k] || k == a.PosVon && l.AbAus[k] || k == a.PosNach && l.AnAus[k]
		}
		halte = append(halte, h)
	}
	return halte, l.Ausgefallen
}

func (b antwortBauer) fassung(w Weg, t0 int64, v *Verlauf) Fassung {
	f := Fassung{Erreicht: w.Gefunden, Abschnitte: []AbschnittAusgabe{}, ankunft: w.Ankunft}
	for _, a := range w.Abschnitte {
		if a.Fuss && a.An-a.Ab < 30 && len(w.Abschnitte) > 1 {
			continue // Fußweg ohne Dauer, etwa vom Bahnhof als Ziel zu seinem Bahnsteig
		}
		f.Abschnitte = append(f.Abschnitte, b.abschnitt(a))
	}
	if w.Gefunden {
		an := b.zeit(w.Ankunft)
		f.Ankunft, f.DauerMin, f.Umstiege = &an, int((w.Ankunft-t0+30)/60), w.Umstiege()
	}
	if v != nil {
		f.Neuplanungen, f.VerpassteAnschluesse = v.Neuplanungen, v.Verpasst
		if !v.Erreicht {
			f.LetzterHalt = b.halt(v.Halt)
		}
		for _, e := range v.Ereignisse {
			x := EreignisAusgabe{Zeit: b.zeit(e.Zeit), Art: e.Art, Text: e.Text, Halt: b.halt(e.Halt)}
			if e.Fahrt >= 0 {
				x.Linie = b.p.Linien[b.p.Fahrten[e.Fahrt].Linie].Name
			}
			f.Ereignisse = append(f.Ereignisse, x)
		}
	}
	return f
}

// art ordnet eine Meldung ein: Störung bei bekannter Ursache oder Wirkung (GTFS-RT: 0/1 und 7/8 sind
// unbekannt oder sonstige) oder bei einem Störungswort im Titel, sonst Hinweis.
func (b antwortBauer) art(m Meldung) string {
	if (m.Ursache != 0 && m.Ursache != 1) || (m.Wirkung != 0 && m.Wirkung != 7 && m.Wirkung != 8) {
		return "stoerung"
	}
	k := strings.ToLower(m.Kopf)
	for _, w := range b.a.e.StoerungsWoerter {
		if strings.Contains(k, strings.ToLower(w)) {
			return "stoerung"
		}
	}
	return "hinweis"
}

// ohneEchtzeit liefert den Anteil der Fahrzeit auf Fahrten ohne Echtzeit in Prozent.
func (b antwortBauer) ohneEchtzeit(abschnitte []Abschnitt) int {
	var gesamt, ohne int64
	for _, a := range abschnitte {
		if a.Fuss {
			continue
		}
		gesamt += a.An - a.Ab
		if !b.zeitleiste(a.Datum).HatEchtzeit(a.Fahrt) {
			ohne += a.An - a.Ab
		}
	}
	if gesamt == 0 {
		return 0
	}
	return int(ohne * 100 / gesamt)
}
