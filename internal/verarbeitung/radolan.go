package verarbeitung

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/oepnvnet/server/internal/rohspeicher"
	"github.com/oepnvnet/server/internal/umwelt"
)

// Radolan liest ein RADOLAN-Komposit des DWD im Binärformat (gzip): ASCII-Kopf bis zum Zeichen 0x03, danach 900 x 900
// Werte zu zwei Byte (Little Endian, Bits 0 bis 11 der Wert, 13 fehlt, 14 negativ, 15 Clutter). Geschrieben wird je
// Rasterzelle mit Haltestelle (UmweltKontext.Zellen) der Niederschlag über 0 mm; dazu je Datei unter ort "gesamt" die
// Zahl der gemessenen Zellen und der Zellen mit Niederschlag, damit eine fehlende Zeile 0 mm heißt und nicht „keine
// Messung“.
type Radolan struct {
	umweltBasis
	mu      sync.Mutex
	zellen  map[int]struct{}
	geladen time.Time
}

func NeuRadolan() *Radolan { return &Radolan{} }

var radolanKopf = regexp.MustCompile(`^([A-Z]{2})(\d{6})(\d{5})(\d{4})`)

// RadolanBild ist ein entpacktes Komposit.
type RadolanBild struct {
	Produkt string
	Ende    time.Time     // Ende des Zeitraums (UTC)
	Dauer   time.Duration // INT
	Faktor  float64       // PR: 0,1 oder 0,01 mm
	Werte   []uint16      // 900 x 900, südlichste Zeile zuerst
}

// LeseRadolan liest ein Komposit (gzip oder entpackt).
func LeseRadolan(roh []byte) (RadolanBild, error) {
	b := RadolanBild{}
	if bytes.HasPrefix(roh, []byte{0x1f, 0x8b}) {
		r, err := gzip.NewReader(bytes.NewReader(roh))
		if err != nil {
			return b, err
		}
		if roh, err = io.ReadAll(io.LimitReader(r, 8<<20)); err != nil {
			return b, fmt.Errorf("RADOLAN-Datei lässt sich nicht entpacken: %w", err)
		}
	}
	ende := bytes.IndexByte(roh, 0x03)
	if ende < 0 || ende > 1024 {
		return b, fmt.Errorf("RADOLAN-Kopf ohne Endzeichen")
	}
	kopf := string(roh[:ende])
	m := radolanKopf.FindStringSubmatch(kopf)
	if m == nil {
		return b, fmt.Errorf("RADOLAN-Kopf %q unbekannt", kopf[:min(len(kopf), 40)])
	}
	t, err := time.Parse("0215040106", m[2]+m[4])
	if err != nil {
		return b, fmt.Errorf("Zeit im RADOLAN-Kopf: %w", err)
	}
	b.Produkt, b.Ende = m[1], t.UTC()
	feld := func(name string) string {
		i := bytes.Index([]byte(kopf), []byte(name))
		if i < 0 {
			return ""
		}
		return kopf[i+len(name):]
	}
	b.Faktor = 0.1
	if pr := feld("PR"); len(pr) >= 5 {
		if e, err := strconv.Atoi(pr[2:5]); err == nil {
			b.Faktor = math.Pow10(e)
		}
	}
	b.Dauer = time.Hour
	if in := feld("INT"); len(in) >= 4 {
		if n, err := strconv.Atoi(stripLeer(in[:4])); err == nil && n > 0 {
			b.Dauer = time.Duration(n) * time.Minute
		}
	}
	if gp := feld("GP"); len(gp) < 9 || stripLeer(gp[:9]) != "900x900" {
		return b, fmt.Errorf("RADOLAN-Raster %q ist nicht 900 x 900", gp[:min(len(gp), 9)])
	}
	daten := roh[ende+1:]
	if len(daten) < umwelt.RadolanBreite*umwelt.RadolanHoehe*2 {
		return b, fmt.Errorf("RADOLAN-Daten zu kurz: %d Byte", len(daten))
	}
	b.Werte = make([]uint16, umwelt.RadolanBreite*umwelt.RadolanHoehe)
	for i := range b.Werte {
		b.Werte[i] = binary.LittleEndian.Uint16(daten[2*i:])
	}
	return b, nil
}

func stripLeer(s string) string {
	return string(bytes.ReplaceAll([]byte(s), []byte(" "), nil))
}

// Wert liefert den Niederschlag einer Zelle in mm; ok=false ohne Messung oder bei Clutter.
func (b RadolanBild) Wert(zelle int) (float64, bool) {
	v := b.Werte[zelle]
	if v&0x2000 != 0 || v&0x8000 != 0 {
		return 0, false
	}
	w := float64(v&0x0fff) * b.Faktor
	if v&0x4000 != 0 {
		w = -w
	}
	return w, true
}

func (p *Radolan) Verarbeite(k Kontext, aus Ausgabe) error {
	d := k.Datensatz
	if d.Art != rohspeicher.ArtAntwort || len(d.Inhalt) == 0 {
		return nil
	}
	b, err := LeseRadolan(d.Inhalt)
	if err != nil {
		return err
	}
	beginn := b.Ende.Add(-b.Dauer)
	if p.frueh(beginn) {
		return nil
	}
	abgerufen := sekunde(d.Zeit)
	dauer := uint32(b.Dauer.Seconds())
	zellen := p.ladeZellen()
	var gemessen, nass int
	schreibe := func(z int) error {
		w, ok := b.Wert(z)
		if !ok {
			return nil
		}
		gemessen++
		if w <= 0 {
			return nil
		}
		nass++
		return aus.Fuege("umwelt_punkt", k.Quelle, "niederschlag_mm", strconv.Itoa(z), beginn, dauer, float32(math.Round(w*100)/100), abgerufen)
	}
	if len(zellen) > 0 {
		for z := range zellen {
			if err := schreibe(z); err != nil {
				return err
			}
		}
	} else {
		for z := range b.Werte {
			if err := schreibe(z); err != nil {
				return err
			}
		}
	}
	for g, n := range map[string]int{"zellen_gemessen": gemessen, "zellen_mit_niederschlag": nass} {
		if err := aus.Fuege("umwelt_punkt", k.Quelle, g, "gesamt", beginn, dauer, float32(n), abgerufen); err != nil {
			return err
		}
	}
	return nil
}

// bereit: erst wenn Haltestellen bekannt sind. Eine leere Datenbank (Neuaufbau) hat noch keinen Fahrplan, und die ganze
// Geschichte stünde sonst für alle Zellen Deutschlands statt für die mit Halt in umwelt_punkt.
func (p *Radolan) bereit() bool { return p.u.Zellen == nil || len(p.ladeZellen()) > 0 }

// ladeZellen holt die Zellen mit Haltestelle höchstens einmal am Tag neu; ein Fehler behält die alten.
func (p *Radolan) ladeZellen() map[int]struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.u.Zellen == nil || (len(p.zellen) > 0 && time.Since(p.geladen) < 24*time.Hour) {
		return p.zellen
	}
	ctx, stop := context.WithTimeout(context.Background(), time.Minute)
	defer stop()
	if z, err := p.u.Zellen(ctx); err == nil {
		p.zellen, p.geladen = z, time.Now()
	}
	return p.zellen
}
