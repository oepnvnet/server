package verarbeitung

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/oepnvnet/server/internal/rohspeicher"
)

// DWD liest Unwetterwarnungen im CAP-Format: ein Zip mit je einer XML-Datei pro Warnung oder eine
// einzelne XML-Datei. Jede Warnung ist unter ihrer Kennung unveränderlich; Aktualisierungen kommen
// als neue Warnung mit Bezug auf die alte. Geschrieben wird jede Kennung einmal.
type DWD struct {
	mu sync.Mutex
	b  bestand
}

func NeuDWD() *DWD { return &DWD{b: bestand{}} }

type capWert struct {
	Name string `xml:"valueName"`
	Wert string `xml:"value"`
}

type capInfo struct {
	Language    string    `xml:"language"`
	Event       string    `xml:"event"`
	Urgency     string    `xml:"urgency"`
	Severity    string    `xml:"severity"`
	Certainty   string    `xml:"certainty"`
	EventCode   []capWert `xml:"eventCode"`
	Effective   string    `xml:"effective"`
	Onset       string    `xml:"onset"`
	Expires     string    `xml:"expires"`
	Headline    string    `xml:"headline"`
	Description string    `xml:"description"`
	Instruction string    `xml:"instruction"`
	Parameter   []capWert `xml:"parameter"`
	Area        []struct {
		AreaDesc string    `xml:"areaDesc"`
		Geocode  []capWert `xml:"geocode"`
	} `xml:"area"`
}

type capAlert struct {
	Identifier string    `xml:"identifier"`
	Sent       string    `xml:"sent"`
	Status     string    `xml:"status"`
	MsgType    string    `xml:"msgType"`
	References string    `xml:"references"`
	Info       []capInfo `xml:"info"`
}

func (p *DWD) Verarbeite(k Kontext, aus Ausgabe) error {
	d := k.Datensatz
	if d.Art != rohspeicher.ArtAntwort || len(d.Inhalt) == 0 {
		return nil
	}
	var dateien [][]byte
	if bytes.HasPrefix(bytes.TrimSpace(d.Inhalt), []byte("<")) {
		dateien = append(dateien, d.Inhalt)
	} else {
		z, err := zip.NewReader(bytes.NewReader(d.Inhalt), int64(len(d.Inhalt)))
		if err != nil {
			return fmt.Errorf("DWD-Warnungen %s sind weder Zip noch XML: %w", d.Strom, err)
		}
		for _, f := range z.File {
			r, err := f.Open()
			if err != nil {
				return fmt.Errorf("Datei %s im DWD-Zip lässt sich nicht öffnen: %w", f.Name, err)
			}
			b, err := io.ReadAll(entpackt(r, 32<<20))
			r.Close()
			if err != nil {
				return fmt.Errorf("Datei %s im DWD-Zip lässt sich nicht lesen: %w", f.Name, err)
			}
			dateien = append(dateien, b)
		}
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	r := p.b.runde(k.Quelle) // jede Datei ist der volle Stand; gemerkt werden die Kennungen des letzten
	for _, datei := range dateien {
		var a capAlert
		if err := xml.Unmarshal(datei, &a); err != nil {
			return fmt.Errorf("Warnung in %s ist kein lesbares CAP: %w", d.Strom, err)
		}
		if a.Identifier == "" || !r.geaendert(a.Identifier, fingerabdruck(datei)) {
			continue
		}
		if err := p.schreibe(k, aus, a); err != nil {
			return err
		}
	}
	r.ende()
	return nil
}

func (p *DWD) schreibe(k Kontext, aus Ausgabe, a capAlert) error {
	d := k.Datensatz
	gesendet := d.Zeit
	if t := textZeit(a.Sent, k.Zone); t != nil {
		gesendet = *t
	}
	// Bezüge: "absender,kennung,zeit" durch Leerzeichen getrennt
	bezuege := []string{}
	for _, b := range strings.Fields(a.References) {
		if teile := strings.Split(b, ","); len(teile) >= 2 {
			bezuege = append(bezuege, teile[1])
		}
	}
	var info capInfo
	for i, in := range a.Info {
		if i == 0 || strings.HasPrefix(in.Language, "de") {
			info = in
			if strings.HasPrefix(in.Language, "de") {
				break
			}
		}
	}
	var ii *uint16
	gruppen := []string{}
	for _, c := range info.EventCode {
		switch c.Name {
		case "II":
			if n, err := strconv.ParseUint(strings.TrimSpace(c.Wert), 10, 16); err == nil {
				ii = zeiger(uint16(n))
			}
		case "GROUP":
			gruppen = append(gruppen, strings.TrimSpace(c.Wert))
		}
	}
	parameter := map[string]string{}
	for _, w := range info.Parameter {
		parameter[w.Name] = w.Wert
	}
	gebiete, zellen := []string{}, []uint64{}
	for _, ar := range info.Area {
		if ar.AreaDesc != "" && !slices.Contains(gebiete, ar.AreaDesc) {
			gebiete = append(gebiete, ar.AreaDesc)
		}
		for _, g := range ar.Geocode {
			if g.Name == "WARNCELLID" {
				if n, err := strconv.ParseUint(strings.TrimSpace(g.Wert), 10, 64); err == nil {
					zellen = append(zellen, n)
				}
			}
		}
	}
	return aus.Fuege("dwd_warnung", k.Quelle, a.Identifier, d.Zeit, gesendet.UTC(), a.Status, a.MsgType, bezuege, info.Event, ii, gruppen,
		info.Severity, info.Urgency, info.Certainty, textZeit(info.Effective, k.Zone), textZeit(info.Onset, k.Zone),
		textZeit(info.Expires, k.Zone), info.Headline, info.Description, info.Instruction, gebiete, zellen, parameter)
}
