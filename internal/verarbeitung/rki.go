package verarbeitung

import (
	"bufio"
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/oepnvnet/server/internal/rohspeicher"
	"github.com/oepnvnet/server/internal/umwelt"
)

// RKI liest drei Tabellen des Robert Koch-Instituts (TSV von GitHub), erkannt am Strom:
//   - amelag_einzelstandorte.tsv: Viruslast im Abwasser je Kläranlage und Tag als Punktreihe, ort = "<Land>:<Standort>"
//     (Länderschlüssel des AGS und Name des Standorts, meist die Stadt); je Erreger die gemessene Last (…_messung,
//     etwa zweimal die Woche) und die geglättete Kurve des RKI (…_kurve, jeden Tag)
//   - IfSG_Influenzafaelle.tsv: gemeldete Influenzafälle und Inzidenz je Land und Meldewoche (alle Altersgruppen)
//   - ARE-Konsultationsinzidenz.tsv: Arztbesuche wegen akuter Atemwegserkrankungen je 100.000 und Woche, je Land
//
// Wochen beginnen am Montag (ISO 8601) und stehen als Flächenreihe mit dauer_s = 604800 da, Land '00' ist Deutschland.
type RKI struct{ umweltBasis }

func NeuRKI() *RKI { return &RKI{} }

func (p *RKI) Verarbeite(k Kontext, aus Ausgabe) error {
	d := k.Datensatz
	if d.Art != rohspeicher.ArtAntwort || len(d.Inhalt) == 0 {
		return nil
	}
	abgerufen := sekunde(d.Zeit)
	switch {
	case strings.Contains(d.Strom, "amelag_einzelstandorte"):
		return p.amelag(k.Quelle, d.Inhalt, abgerufen, aus)
	case strings.Contains(d.Strom, "IfSG_Influenzafaelle"):
		return p.woche(k.Quelle, d.Inhalt, abgerufen, aus, "Meldewoche", "Region_Id", "Altersgruppe", map[string]string{"Fallzahl": "influenza_faelle", "Inzidenz": "influenza_inzidenz"})
	case strings.Contains(d.Strom, "ARE-Konsultationsinzidenz"):
		return p.woche(k.Quelle, d.Inhalt, abgerufen, aus, "Kalenderwoche", "Bundesland_ID", "Altersgruppe", map[string]string{"ARE_Konsultationsinzidenz": "are_konsultationen_je_100000"})
	}
	return fmt.Errorf("Strom %s ist keine bekannte Tabelle des RKI", d.Strom)
}

// tsv ruft f für jede Datenzeile mit den Spalten nach Namen auf.
func tsv(inhalt []byte, f func(z map[string]string) error) error {
	s := bufio.NewScanner(bytes.NewReader(bytes.TrimPrefix(inhalt, []byte("\xef\xbb\xbf"))))
	s.Buffer(make([]byte, 64<<10), 1<<20)
	var kopf []string
	z := map[string]string{}
	for s.Scan() {
		teile := strings.Split(strings.TrimRight(s.Text(), "\r"), "\t")
		if kopf == nil {
			kopf = teile
			continue
		}
		if len(teile) != len(kopf) {
			continue
		}
		for i, k := range kopf {
			z[k] = teile[i]
		}
		if err := f(z); err != nil {
			return err
		}
	}
	return s.Err()
}

func (p *RKI) amelag(quelle string, inhalt []byte, abgerufen time.Time, aus Ausgabe) error {
	zeiten := p.fenster(abgerufen, 24*time.Hour)
	return tsv(inhalt, func(z map[string]string) error {
		tag, err := time.Parse(time.DateOnly, z["datum"])
		if err != nil || !zeiten.passt(tag) {
			return nil
		}
		land := umwelt.LandKuerzel[z["bundesland"]]
		ort := land + ":" + z["standort"]
		erreger := kennzeichen(strings.NewReplacer("+", " und ", "/", " oder ").Replace(z["typ"]))
		for spalte, endung := range map[string]string{"viruslast": "_messung", "vorhersage": "_kurve"} {
			w, err := strconv.ParseFloat(z[spalte], 64)
			if err != nil {
				continue // NA
			}
			if err := aus.Fuege("umwelt_punkt", quelle, "abwasser_"+erreger+endung, ort, tag, uint32(86400), float32(w), abgerufen); err != nil {
				return err
			}
		}
		return nil
	})
}

func (p *RKI) woche(quelle string, inhalt []byte, abgerufen time.Time, aus Ausgabe, wocheSp, landSp, alterSp string, groessen map[string]string) error {
	zeiten := p.fenster(abgerufen, 7*24*time.Hour)
	return tsv(inhalt, func(z map[string]string) error {
		if z[alterSp] != "00+" {
			return nil
		}
		montag, err := isoMontag(z[wocheSp])
		if err != nil {
			return err
		}
		if !zeiten.passt(montag.AddDate(0, 0, 7)) {
			return nil
		}
		n, err := strconv.Atoi(z[landSp])
		if err != nil || n < 0 || n > 16 {
			return fmt.Errorf("Land %q ist kein Länderschlüssel", z[landSp])
		}
		for spalte, g := range groessen {
			w, err := strconv.ParseFloat(z[spalte], 64)
			if err != nil {
				continue
			}
			if err := aus.Fuege("umwelt_gebiet", quelle, g, "land", fmt.Sprintf("%02d", n), montag, uint32(7*86400), float32(w), abgerufen); err != nil {
				return err
			}
		}
		return nil
	})
}

// isoMontag liefert den Montag einer Woche „JJJJ-Www“ nach ISO 8601.
func isoMontag(s string) (time.Time, error) {
	var j, w int
	if _, err := fmt.Sscanf(s, "%d-W%d", &j, &w); err != nil || w < 1 || w > 53 {
		return time.Time{}, fmt.Errorf("Woche %q hat nicht die Form JJJJ-Www", s)
	}
	vierter := time.Date(j, 1, 4, 0, 0, 0, 0, time.UTC)
	montag1 := vierter.AddDate(0, 0, -((int(vierter.Weekday()) + 6) % 7))
	return montag1.AddDate(0, 0, 7*(w-1)), nil
}
