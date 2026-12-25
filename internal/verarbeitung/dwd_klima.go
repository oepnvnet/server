package verarbeitung

import (
	"archive/zip"
	"bufio"
	"bytes"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/oepnvnet/server/internal/rohspeicher"
	"github.com/oepnvnet/server/internal/umwelt"
)

// DWDKlima liest Stationswerte aus dem Climate Data Center des DWD: je Station ein ZIP mit einer Datei produkt_*.txt
// (Semikolon, Kopfzeile STATIONS_ID;MESS_DATUM;…), im Nachtrag schon entpackt und gekürzt, dazu die Liste der
// Stationen (*Beschreibung_Stationen.txt, feste Spalten, Latin-1). Zehnminutenwerte (MESS_DATUM JJJJMMTTHHMM, UTC)
// stehen für die zehn Minuten bis MESS_DATUM, Stundenwerte (JJJJMMTTHH) für die Stunde bis MESS_DATUM, Tageswerte
// (JJJJMMTT) für den Tag nach der Festlegung des DWD.
type DWDKlima struct{ umweltBasis }

func NeuDWDKlima() *DWDKlima { return &DWDKlima{} }

// dwdGroessen benennt die Spalten der Produktdateien in umwelt_punkt; andere Spalten bleiben unberücksichtigt.
var dwdGroessen = map[string]string{
	"TT_10": "temperatur_c", "TM5_10": "temperatur_boden_c", "RF_10": "feuchte_prozent",
	"RWS_10": "niederschlag_mm", "FF_10": "wind_ms", "FX_10": "boe_ms",
	"RS": "niederschlag_mm", "SH_TAG": "schneehoehe_cm", "NSH_TAG": "neuschnee_cm",
	"V_VV": "sichtweite_m",
}

func (p *DWDKlima) Verarbeite(k Kontext, aus Ausgabe) error {
	d := k.Datensatz
	if d.Art != rohspeicher.ArtAntwort || len(d.Inhalt) == 0 {
		return nil
	}
	abgerufen := sekunde(d.Zeit)
	if strings.HasSuffix(d.Strom, "Beschreibung_Stationen.txt") {
		return dwdStationen(k.Quelle, latin1(d.Inhalt), abgerufen, aus)
	}
	if bytes.HasPrefix(d.Inhalt, []byte("PK")) {
		z, err := zip.NewReader(bytes.NewReader(d.Inhalt), int64(len(d.Inhalt)))
		if err != nil {
			return fmt.Errorf("ZIP des DWD lässt sich nicht lesen: %w", err)
		}
		for _, f := range z.File {
			if !strings.HasPrefix(f.Name, "produkt") {
				continue
			}
			r, err := f.Open()
			if err != nil {
				return err
			}
			err = p.produkt(k.Quelle, entpackt(r, 64<<20), abgerufen, aus)
			r.Close()
			if err != nil {
				return fmt.Errorf("%s: %w", f.Name, err)
			}
		}
		return nil
	}
	return p.produkt(k.Quelle, bytes.NewReader(d.Inhalt), abgerufen, aus)
}

func (p *DWDKlima) produkt(quelle string, r io.Reader, abgerufen time.Time, aus Ausgabe) error {
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 64<<10), 1<<20)
	zeiten := p.fenster(abgerufen, time.Hour)
	var spalten []string
	for s.Scan() {
		teile := strings.Split(s.Text(), ";")
		for i := range teile {
			teile[i] = strings.TrimSpace(teile[i])
		}
		if spalten == nil {
			if len(teile) < 3 || teile[0] != "STATIONS_ID" || teile[1] != "MESS_DATUM" {
				return fmt.Errorf("Kopfzeile %q ist nicht STATIONS_ID;MESS_DATUM;…", s.Text())
			}
			spalten = teile
			continue
		}
		if len(teile) < len(spalten)-1 || teile[0] == "" {
			continue
		}
		nr, err := strconv.Atoi(teile[0])
		if err != nil {
			return fmt.Errorf("Station %q ist keine Zahl", teile[0])
		}
		zeit, dauer, err := dwdZeit(teile[1])
		if err != nil {
			return err
		}
		if !zeiten.passt(zeit) {
			continue
		}
		ort := fmt.Sprintf("%05d", nr)
		for i := 2; i < len(spalten) && i < len(teile); i++ {
			g := dwdGroessen[spalten[i]]
			if g == "" {
				continue
			}
			w, err := strconv.ParseFloat(teile[i], 64)
			if err != nil || w == -999 {
				continue
			}
			if err := aus.Fuege("umwelt_punkt", quelle, g, ort, zeit, dauer, float32(w), abgerufen); err != nil {
				return err
			}
		}
	}
	return s.Err()
}

// dwdZeit liest MESS_DATUM: JJJJMMTTHHMM (Ende von zehn Minuten, UTC) oder JJJJMMTT (Tag).
func dwdZeit(s string) (time.Time, uint32, error) {
	switch len(s) {
	case 12:
		t, err := time.Parse("200601021504", s)
		return t.Add(-10 * time.Minute), 600, err
	case 10:
		t, err := time.Parse("2006010215", s)
		return t.Add(-time.Hour), 3600, err
	case 8:
		t, err := time.Parse("20060102", s)
		return t, 86400, err
	}
	return time.Time{}, 0, fmt.Errorf("MESS_DATUM %q hat keine bekannte Länge", s)
}

// dwdStationen liest eine Stationsliste: Kennung, von, bis, Höhe, Breite, Länge, Name (mit Leerzeichen), Land, Abgabe.
func dwdStationen(quelle, text string, abgerufen time.Time, aus Ausgabe) error {
	for _, z := range strings.Split(text, "\n") {
		f := strings.Fields(z)
		if len(f) < 9 {
			continue
		}
		if _, err := strconv.Atoi(f[0]); err != nil {
			continue // Kopf und Trennlinie
		}
		hoehe, e1 := strconv.ParseFloat(f[3], 32)
		lat, e2 := strconv.ParseFloat(f[4], 32)
		lon, e3 := strconv.ParseFloat(f[5], 32)
		if e1 != nil || e2 != nil || e3 != nil {
			continue
		}
		land := umwelt.LandKuerzel[f[len(f)-2]]
		name := strings.Join(f[6:len(f)-2], " ")
		h := float32(hoehe)
		if err := aus.Fuege("umwelt_ort", quelle, f[0], name, float32(lat), float32(lon), &h, land,
			map[string]string{"von": f[1], "bis": f[2]}, abgerufen); err != nil {
			return err
		}
	}
	return nil
}

// latin1 wandelt Text in ISO-8859-1 nach UTF-8; schon gültiges UTF-8 bleibt.
func latin1(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	r := make([]rune, len(b))
	for i, c := range b {
		r[i] = rune(c)
	}
	return string(r)
}
