package verarbeitung

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"time"

	"github.com/klauspost/compress/zstd"
)

// Gedächtnis: Die Parser merken sich, was sie schon geschrieben haben (Fingerabdrücke je Halt, Station, Meldung), und
// schreiben nur Änderungen. Nach einem Neustart fehlte dieses Wissen; das Aufwärmen mit der letzten Antwort je Strom
// stellte es nur teilweise her, und unveränderte Werte wurden noch einmal geschrieben (#99). Der Verarbeiter sichert
// deshalb das Wissen jeder Quelle mit der Datensatznummer, bis zu der es gilt, in eine Datei. Beim Start liest er sie
// und spielt die Datensätze von dort bis zum gesicherten Stand ohne Schreiben nach; danach weiß der Parser genau, was
// er ohne Neustart wüsste.

// merkend ist ein Parser, dessen Änderungserkennung der Verarbeiter sichern kann.
type merkend interface {
	// gedaechtnis liefert Zeiger auf die Felder der Erkennung, immer in derselben Reihenfolge.
	gedaechtnis() []any
}

func (p *GTFSRT) gedaechtnis() []any      { return []any{&p.halte, &p.fahrten, &p.meldung} }
func (p *IRIS) gedaechtnis() []any        { return []any{&p.stand, &p.meldung, &p.meldTage, &p.geraeumt} }
func (p *Dokument) gedaechtnis() []any    { return []any{&p.fa} }
func (p *GBFS) gedaechtnis() []any        { return append([]any{&p.b}, p.dok.gedaechtnis()...) }
func (p *Autobahn) gedaechtnis() []any    { return append([]any{&p.b}, p.dok.gedaechtnis()...) }
func (p *DWD) gedaechtnis() []any         { return []any{&p.b} }
func (p *SIRIFM) gedaechtnis() []any      { return []any{&p.b} }
func (p *FaSta) gedaechtnis() []any       { return []any{&p.b} }
func (p *NeTEx) gedaechtnis() []any       { return []any{&p.b} }
func (p *Phaenologie) gedaechtnis() []any { return []any{&p.stationen} } // Lage der Stationen aus der Stationsliste

// gedaechtnisFassung ändert sich, wenn sich die Felder eines Parsers ändern; ältere Dateien gelten dann nicht.
// 2: Schlüssel von GTFS-RT und IRIS als 64-Bit-Hash (19.12.2026)
const gedaechtnisFassung = 2

// gedaechtnisKopf steht am Anfang der Datei: Die Erkennung gilt nach dem Datensatz Nr des Tages Tag.
type gedaechtnisKopf struct {
	Fassung uint64
	Quelle  string
	Format  string
	Tag     time.Time
	Nr      uint64
}

func gedaechtnisDatei(ordner, quelle string) string {
	return filepath.Join(ordner, quelle+".gedaechtnis")
}

// sichereGedaechtnis schreibt die Erkennung des Parsers nach Datensatz nr des Tages tag. Erst eine fertige Datei
// ersetzt die vorige. Die Felder gehen Eintrag für Eintrag in die Datei, ohne Kopie im Speicher.
func sichereGedaechtnis(ordner, quelle, format string, tag time.Time, nr uint64, m merkend) (err error) {
	tmp, err := os.CreateTemp(ordner, quelle+".gedaechtnis-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()
	z, err := zstd.NewWriter(tmp, zstd.WithEncoderLevel(zstd.SpeedFastest), zstd.WithEncoderConcurrency(1))
	if err != nil {
		return err
	}
	s := &schreiber{w: bufio.NewWriterSize(z, 256<<10)}
	s.zahl(gedaechtnisFassung)
	s.text(quelle)
	s.text(format)
	s.zahl(uint64(tag.UTC().Unix()))
	s.zahl(nr)
	for _, f := range m.gedaechtnis() {
		if err := s.feld(f); err != nil {
			return err
		}
	}
	if s.err != nil {
		return s.err
	}
	if err := s.w.Flush(); err != nil {
		return err
	}
	if err := z.Close(); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), gedaechtnisDatei(ordner, quelle))
}

// ladeGedaechtnis liest den Kopf der Datei einer Quelle und, wenn passt(kopf) zustimmt, die Erkennung in den Parser
// m. ok ist false ohne Datei, bei einer anderen Fassung, Quelle oder einem anderen Format und wenn passt ablehnt; dann
// bleibt m unverändert. Bei einem Fehler im Inhalt ist m teilweise gefüllt und nicht mehr zu gebrauchen.
func ladeGedaechtnis(ordner, quelle, format string, m merkend, passt func(gedaechtnisKopf) bool) (k gedaechtnisKopf, ok bool, err error) {
	f, err := os.Open(gedaechtnisDatei(ordner, quelle))
	if errors.Is(err, fs.ErrNotExist) {
		return k, false, nil
	}
	if err != nil {
		return k, false, err
	}
	defer f.Close()
	z, err := zstd.NewReader(f, zstd.WithDecoderConcurrency(1))
	if err != nil {
		return k, false, err
	}
	defer z.Close()
	l := &leser{r: bufio.NewReaderSize(z, 256<<10)}
	k.Fassung = l.zahl()
	k.Quelle = l.text()
	k.Format = l.text()
	k.Tag = time.Unix(int64(l.zahl()), 0).UTC()
	k.Nr = l.zahl()
	if l.err != nil {
		return k, false, fmt.Errorf("Kopf der Datei ist nicht lesbar: %w", l.err)
	}
	if k.Fassung != gedaechtnisFassung || k.Quelle != quelle || k.Format != format || !passt(k) {
		return k, false, nil
	}
	for _, feld := range m.gedaechtnis() {
		if err := l.feld(feld); err != nil {
			return k, false, err
		}
	}
	if l.err != nil {
		return k, false, fmt.Errorf("Inhalt der Datei ist nicht lesbar: %w", l.err)
	}
	return k, true, nil
}

type schreiber struct {
	w   *bufio.Writer
	b   [binary.MaxVarintLen64]byte
	err error
}

func (s *schreiber) zahl(v uint64) {
	if s.err == nil {
		_, s.err = s.w.Write(s.b[:binary.PutUvarint(s.b[:], v)])
	}
}

func (s *schreiber) fest(v uint64) {
	if s.err == nil {
		binary.LittleEndian.PutUint64(s.b[:8], v)
		_, s.err = s.w.Write(s.b[:8])
	}
}

func (s *schreiber) text(t string) {
	s.zahl(uint64(len(t)))
	if s.err == nil {
		_, s.err = s.w.WriteString(t)
	}
}

func (s *schreiber) hashes(m map[string]uint64) {
	s.zahl(uint64(len(m)))
	for k, v := range m {
		s.text(k)
		s.fest(v)
	}
}

func (s *schreiber) zahlen(m map[uint64]uint64) {
	s.zahl(uint64(len(m)))
	for k, v := range m {
		s.fest(k)
		s.fest(v)
	}
}

func (s *schreiber) feld(f any) error {
	switch v := f.(type) {
	case *map[uint64]uint64:
		s.zahlen(*v)
	case *map[string]map[uint64]uint64:
		s.zahl(uint64(len(*v)))
		for k, m := range *v {
			s.text(k)
			s.zahlen(m)
		}
	case *map[uint64]string:
		s.zahl(uint64(len(*v)))
		for k, t := range *v {
			s.fest(k)
			s.text(t)
		}
	case *map[string]uint64:
		s.hashes(*v)

	case *bestand:
		s.zahl(uint64(len(*v)))
		for k, m := range *v {
			s.text(k)
			s.hashes(m)
		}
	case *map[string]string:
		s.zahl(uint64(len(*v)))
		for k, t := range *v {
			s.text(k)
			s.text(t)
		}
	case *map[string][2]float32:
		s.zahl(uint64(len(*v)))
		for k, p := range *v {
			s.text(k)
			s.fest(uint64(math.Float32bits(p[0]))<<32 | uint64(math.Float32bits(p[1])))
		}
	case *string:
		s.text(*v)
	default:
		return fmt.Errorf("Feld vom Typ %T lässt sich nicht sichern", f)
	}
	return s.err
}

type leser struct {
	r   *bufio.Reader
	err error
}

// grenze: kein Text und keine Anzahl darüber, damit eine beschädigte Datei keinen riesigen Speicher anfordert
const grenze = 1 << 30

func (l *leser) zahl() uint64 {
	if l.err != nil {
		return 0
	}
	v, err := binary.ReadUvarint(l.r)
	l.err = err
	return v
}

func (l *leser) anzahl() int {
	n := l.zahl()
	if n > grenze {
		l.err = fmt.Errorf("Anzahl %d ist unplausibel", n)
		return 0
	}
	return int(n)
}

func (l *leser) fest() uint64 {
	var b [8]byte
	if l.err == nil {
		_, l.err = io.ReadFull(l.r, b[:])
	}
	return binary.LittleEndian.Uint64(b[:])
}

func (l *leser) text() string {
	n := l.anzahl()
	if l.err != nil || n == 0 {
		return ""
	}
	if n > 1<<20 {
		l.err = fmt.Errorf("Text mit %d Bytes ist unplausibel", n)
		return ""
	}
	b := make([]byte, n)
	_, l.err = io.ReadFull(l.r, b)
	return string(b)
}

// vorab: so viele Einträge legt das Lesen einer Map gleich an. Ohne Vorgabe wuchs die Map beim Laden mehrfach auf das
// Doppelte, und alte und neue Fassung lagen kurz nebeneinander; bei einer beschädigten Anzahl begrenzt es die Anforderung.
const vorab = 1 << 25

func (l *leser) zahlen() map[uint64]uint64 {
	n := l.anzahl()
	m := make(map[uint64]uint64, min(n, vorab))
	for range n {
		if l.err != nil {
			break
		}
		k := l.fest()
		m[k] = l.fest()
	}
	return m
}

func (l *leser) hashes() map[string]uint64 {
	n := l.anzahl()
	m := make(map[string]uint64, min(n, vorab))
	for range n {
		if l.err != nil {
			break
		}
		k := l.text()
		m[k] = l.fest()
	}
	return m
}

func (l *leser) feld(f any) error {
	switch v := f.(type) {
	case *map[uint64]uint64:
		*v = l.zahlen()
	case *map[string]map[uint64]uint64:
		n := l.anzahl()
		*v = make(map[string]map[uint64]uint64, min(n, 1<<10))
		for range n {
			if l.err != nil {
				break
			}
			k := l.text()
			(*v)[k] = l.zahlen()
		}
	case *map[uint64]string:
		n := l.anzahl()
		*v = make(map[uint64]string, min(n, vorab))
		for range n {
			if l.err != nil {
				break
			}
			k := l.fest()
			(*v)[k] = l.text()
		}
	case *map[string]uint64:
		*v = l.hashes()

	case *bestand:
		n := l.anzahl()
		*v = make(bestand, min(n, vorab))
		for range n {
			if l.err != nil {
				break
			}
			k := l.text()
			(*v)[k] = l.hashes()
		}
	case *map[string]string:
		n := l.anzahl()
		*v = make(map[string]string, min(n, vorab))
		for range n {
			if l.err != nil {
				break
			}
			k := l.text()
			(*v)[k] = l.text()
		}
	case *map[string][2]float32:
		n := l.anzahl()
		*v = make(map[string][2]float32, min(n, vorab))
		for range n {
			if l.err != nil {
				break
			}
			k := l.text()
			b := l.fest()
			(*v)[k] = [2]float32{math.Float32frombits(uint32(b >> 32)), math.Float32frombits(uint32(b))}
		}
	case *string:
		*v = l.text()
	default:
		return fmt.Errorf("Feld vom Typ %T lässt sich nicht lesen", f)
	}
	return l.err
}
