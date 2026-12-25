package verarbeitung

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/oepnvnet/server/internal/rohspeicher"
)

// Profil liest feste Kennzahlen je Gebiet in umwelt_profil:
//   - Gemeindeverzeichnis des Statistischen Bundesamts (xlsx, Blatt „Onlineprodukt_Gemeinden…“, Satzart 60): je
//     Gemeinde Fläche, Einwohner, Einwohner je km², Grad der Verstädterung (1 dicht, 2 mittel, 3 gering besiedelt) und
//     der geographische Mittelpunkt; Stand ist der Tag der Bevölkerungszahl
//   - German Index of Socioeconomic Deprivation des RKI (GISD_Bund.tsv): je Gemeinde und Kreis der Wert und das Quintil
//     (1 geringe, 5 hohe Deprivation) des neuesten Jahres; Stand 31.12. dieses Jahres
type Profil struct{}

func NeuProfil() *Profil { return &Profil{} }

func (p *Profil) Verarbeite(k Kontext, aus Ausgabe) error {
	d := k.Datensatz
	if d.Art != rohspeicher.ArtAntwort || len(d.Inhalt) == 0 {
		return nil
	}
	abgerufen := sekunde(d.Zeit)
	if bytes.HasPrefix(d.Inhalt, []byte("PK")) {
		return gemeindeverzeichnis(k.Quelle, d.Inhalt, abgerufen, aus)
	}
	return gisd(k.Quelle, d.Inhalt, abgerufen, aus)
}

// xlsxBlatt liefert die Zeilen eines Blatts (Spaltenbuchstabe → Text), das erste, dessen Name mit name beginnt.
func xlsxBlatt(roh []byte, name string) ([]map[string]string, error) {
	z, err := zip.NewReader(bytes.NewReader(roh), int64(len(roh)))
	if err != nil {
		return nil, err
	}
	dateien := map[string]*zip.File{}
	for _, f := range z.File {
		dateien[f.Name] = f
	}
	lies := func(n string, v any) error {
		f := dateien[n]
		if f == nil {
			return fmt.Errorf("xlsx ohne %s", n)
		}
		r, err := f.Open()
		if err != nil {
			return err
		}
		defer r.Close()
		return xml.NewDecoder(entpackt(r, 128<<20)).Decode(v)
	}
	var mappe struct {
		Blaetter []struct {
			Name string `xml:"name,attr"`
			ID   string `xml:"http://schemas.openxmlformats.org/officeDocument/2006/relationships id,attr"`
		} `xml:"sheets>sheet"`
	}
	var bez struct {
		B []struct {
			ID     string `xml:"Id,attr"`
			Target string `xml:"Target,attr"`
		} `xml:"Relationship"`
	}
	if err := lies("xl/workbook.xml", &mappe); err != nil {
		return nil, err
	}
	if err := lies("xl/_rels/workbook.xml.rels", &bez); err != nil {
		return nil, err
	}
	ziel := ""
	for _, b := range mappe.Blaetter {
		if strings.HasPrefix(b.Name, name) {
			for _, r := range bez.B {
				if r.ID == b.ID {
					ziel = path.Join("xl", strings.TrimPrefix(r.Target, "/xl/"))
				}
			}
		}
	}
	if ziel == "" {
		return nil, fmt.Errorf("xlsx ohne Blatt %s…", name)
	}
	var texte struct {
		SI []struct {
			T  string   `xml:"t"`
			RT []string `xml:"r>t"`
		} `xml:"si"`
	}
	if dateien["xl/sharedStrings.xml"] != nil {
		if err := lies("xl/sharedStrings.xml", &texte); err != nil {
			return nil, err
		}
	}
	var blatt struct {
		Zeilen []struct {
			Zellen []struct {
				R string `xml:"r,attr"`
				T string `xml:"t,attr"`
				V string `xml:"v"`
				I string `xml:"is>t"`
			} `xml:"c"`
		} `xml:"sheetData>row"`
	}
	if err := lies(ziel, &blatt); err != nil {
		return nil, err
	}
	var aus []map[string]string
	for _, z := range blatt.Zeilen {
		m := map[string]string{}
		for _, c := range z.Zellen {
			spalte := strings.TrimRight(c.R, "0123456789")
			v := c.V
			switch c.T {
			case "s":
				if i, err := strconv.Atoi(c.V); err == nil && i < len(texte.SI) {
					v = texte.SI[i].T + strings.Join(texte.SI[i].RT, "")
				}
			case "inlineStr":
				v = c.I
			}
			m[spalte] = strings.TrimSpace(v)
		}
		aus = append(aus, m)
	}
	return aus, nil
}

var datumImText = regexp.MustCompile(`(\d{2})\.(\d{2})\.(\d{4})`)

func gemeindeverzeichnis(quelle string, roh []byte, abgerufen time.Time, aus Ausgabe) error {
	zeilen, err := xlsxBlatt(roh, "Onlineprodukt_Gemeinden")
	if err != nil {
		return fmt.Errorf("Gemeindeverzeichnis: %w", err)
	}
	var stand time.Time
	for _, z := range zeilen[:min(len(zeilen), 12)] {
		if m := datumImText.FindStringSubmatch(z["J"]); m != nil {
			stand, _ = time.Parse("02.01.2006", m[1]+"."+m[2]+"."+m[3])
			break
		}
	}
	if stand.IsZero() {
		return fmt.Errorf("Gemeindeverzeichnis: Stichtag der Bevölkerung im Kopf von Spalte J fehlt")
	}
	zahl := func(s string) (float64, bool) {
		v, err := strconv.ParseFloat(strings.ReplaceAll(s, ",", "."), 64)
		return v, err == nil
	}
	n := 0
	for _, z := range zeilen {
		if z["A"] != "60" {
			continue
		}
		ags := z["C"] + z["D"] + z["E"] + z["G"]
		if len(ags) != 8 {
			continue
		}
		for spalte, merkmal := range map[string]string{"I": "flaeche_km2", "J": "einwohner", "M": "einwohner_je_km2", "S": "verstaedterung", "O": "mitte_lon", "P": "mitte_lat"} {
			if w, ok := zahl(z[spalte]); ok {
				if err := aus.Fuege("umwelt_profil", quelle, merkmal, "gemeinde", ags, w, stand, abgerufen); err != nil {
					return err
				}
			}
		}
		n++
	}
	if n == 0 {
		return fmt.Errorf("Gemeindeverzeichnis ohne Gemeinden (Satzart 60)")
	}
	return nil
}

func gisd(quelle string, roh []byte, abgerufen time.Time, aus Ausgabe) error {
	type wert struct {
		ebene, gebiet string
		score, quint  float64
	}
	neuestes := 0
	var werte []wert
	err := tsv(roh, func(z map[string]string) error {
		ebene := map[string]string{"Gemeinde": "gemeinde", "Kreis": "kreis"}[z["region_type"]]
		if ebene == "" {
			return nil
		}
		j, err := strconv.Atoi(z["year"])
		if err != nil {
			return nil
		}
		if j > neuestes {
			neuestes, werte = j, werte[:0]
		}
		if j < neuestes {
			return nil
		}
		s, e1 := strconv.ParseFloat(z["gisd_score"], 64)
		q, e2 := strconv.ParseFloat(z["gisd_5"], 64)
		if e1 == nil && e2 == nil {
			werte = append(werte, wert{ebene, z["region_id"], s, q})
		}
		return nil
	})
	if err != nil {
		return err
	}
	if neuestes == 0 {
		return fmt.Errorf("GISD ohne Gemeinden oder Kreise (Spalten region_type, region_id, year, gisd_score, gisd_5)")
	}
	stand := time.Date(neuestes, 12, 31, 0, 0, 0, 0, time.UTC)
	for _, w := range werte {
		for m, v := range map[string]float64{"gisd_wert": w.score, "gisd_quintil": w.quint} {
			if err := aus.Fuege("umwelt_profil", quelle, m, w.ebene, w.gebiet, v, stand, abgerufen); err != nil {
				return err
			}
		}
	}
	return nil
}
