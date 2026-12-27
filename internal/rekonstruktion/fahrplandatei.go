package rekonstruktion

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"github.com/cespare/xxhash/v2"
	"github.com/klauspost/compress/zstd"
	"github.com/oepnvnet/server/internal/absturz"
)

// Fahrplandatei: Der fertig vorbereitete Fahrplan (Sollzeiten ersetzt, Gattungen aus IRIS, Typen der Linien ohne Gleis)
// liegt neben den Tagesdateien in auskunft.tag_dateien. Nach einem Neustart liest die Auskunft ihn von dort, solange
// ClickHouse dieselbe Version als neueste nennt und die Einstellungen der Vorbereitung gleich sind (17.12.2026: 23 s
// aus ClickHouse, davon eine Abfrage von 13 s über 4,6 GiB). Sonst lädt sie ihn aus ClickHouse und schreibt die Datei
// neu.
//
// Aufbau: Kennung, Länge und Kopf (JSON), danach mit zstd: Halte, Linien, Kalender, Fahrten (Texte mit Länge vorweg),
// dann die Listen Start, Ende, trip_id-Hashes, Fahrten nach Hash geordnet, Halte, stop_sequence, Ankunft und Abfahrt am Stück und der xxhash
// dieser Bytes. Alle Zahlen little-endian; die Listen werden ohne Umweg als Speicher geschrieben und gelesen.

const fahrplanDateiKennung = "FSPLAN1\n"
const fahrplanDateiKennungStamm = "FSPLAN"

// fahrplanDateiStand steigt, wenn sich Aufbau oder Vorbereitung des Fahrplans ändern; ältere Dateien gelten dann
// nicht mehr.
const fahrplanDateiStand = 1

type fahrplanDateiKopf struct {
	Quelle           string    `json:"quelle"`
	Version          string    `json:"version"`
	Stand            int       `json:"stand"`
	Abdruck          uint64    `json:"abdruck"` // Einstellungen der Vorbereitung
	Halte            int       `json:"halte"`
	Linien           int       `json:"linien"`
	Kalender         int       `json:"kalender"`
	Fahrten          int       `json:"fahrten"`
	Positionen       int       `json:"positionen"`
	OhneSollzeiten   int       `json:"ohne_sollzeiten"`
	EigenePositionen int       `json:"eigene_positionen"`
	Kompression      string    `json:"kompression"`
	Geschrieben      time.Time `json:"geschrieben"`
}

// maxFahrplanUmfang schützt vor kaputten Köpfen: kein Fahrplan hat mehr Fahrten oder Positionen.
const maxFahrplanUmfang = 1 << 30

// kleinEndig: Die Listen gehen als Speicher in die Datei; nur auf little-endian-Rechnern (amd64, arm64) stimmt das
// Format. Andere Rechner schreiben und lesen keine Fahrplandatei.
var kleinEndig = func() bool { x := uint16(1); return *(*byte)(unsafe.Pointer(&x)) == 1 }()

func listenBytes[T int32 | uint32 | uint64](s []T) []byte {
	if len(s) == 0 {
		return nil
	}
	return unsafe.Slice((*byte)(unsafe.Pointer(&s[0])), len(s)*int(unsafe.Sizeof(s[0])))
}

// schreibeFahrplanDatei schreibt den Fahrplan p nach w.
func schreibeFahrplanDatei(w io.Writer, p *Fahrplan, abdruck uint64, kompression string) error {
	if !kleinEndig {
		return errors.New("Fahrplandateien gibt es nur auf little-endian-Rechnern (amd64, arm64)")
	}
	if len(p.fahrtHash) != len(p.Fahrten) {
		return fmt.Errorf("Fahrplan ohne trip_id-Hashes (%d von %d)", len(p.fahrtHash), len(p.Fahrten))
	}
	kopf := fahrplanDateiKopf{Quelle: p.Quelle, Version: p.Version, Stand: fahrplanDateiStand, Abdruck: abdruck, Halte: len(p.Halte),
		Linien: len(p.Linien), Kalender: len(p.Kalender), Fahrten: len(p.Fahrten), Positionen: len(p.HaltIdx),
		OhneSollzeiten: p.ohneSollzeiten, EigenePositionen: p.eigenePositionen, Kompression: kompression, Geschrieben: time.Now().UTC()}
	k, err := json.Marshal(kopf)
	if err != nil {
		return err
	}
	bw := bufio.NewWriterSize(w, 1<<20)
	bw.WriteString(fahrplanDateiKennung)
	bw.Write(binary.LittleEndian.AppendUint32(nil, uint32(len(k))))
	bw.Write(k)
	var rumpf io.Writer = bw
	var zw *zstd.Encoder
	if stufe, ok := zstdStufe(kompression); ok {
		if zw, err = zstd.NewWriter(bw, zstd.WithEncoderLevel(stufe)); err != nil {
			return err
		}
		rumpf = zw
	}
	h := xxhash.New()
	s := &stueckSchreiber{w: io.MultiWriter(rumpf, h), puffer: make([]byte, 0, 1<<16)}
	text := func(t string) {
		s.u32(uint32(len(t)))
		s.leere()
		if s.err == nil {
			_, s.err = io.WriteString(s.w, t)
		}
	}
	for _, x := range p.Halte {
		text(x.ID)
		text(x.Name)
		s.u64(math.Float64bits(x.Lat))
		s.u64(math.Float64bits(x.Lon))
		s.u32(uint32(x.Station))
	}
	for _, x := range p.Linien {
		text(x.ID)
		text(x.Name)
		s.u16(x.Typ)
		text(x.agencyName()) // wie im Fahrplan: die Namen der Unternehmen entstehen nach dem Lesen (benenneBetreiber)
	}
	for _, x := range p.Kalender {
		text(x.ID)
		s.u8(x.Tage)
		s.u32(uint32(x.Von))
		s.u32(uint32(x.Bis))
		s.u32(uint32(len(x.Plus)))
		for _, d := range x.Plus {
			s.u32(uint32(d))
		}
		s.u32(uint32(len(x.Minus)))
		for _, d := range x.Minus {
			s.u32(uint32(d))
		}
	}
	for _, x := range p.Fahrten {
		text(x.ID)
		s.u32(uint32(x.Linie))
		text(x.Ziel)
		text(x.Nummer)
		s.u32(uint32(x.Kalender))
		ohne := uint8(0)
		if x.OhneSollzeiten {
			ohne = 1
		}
		s.u8(ohne)
	}
	s.leere()
	for _, b := range [][]byte{listenBytes(p.Start), listenBytes(p.Ende), listenBytes(p.fahrtHash), listenBytes(p.nachHash), listenBytes(p.HaltIdx),
		listenBytes(p.Seq), listenBytes(p.An), listenBytes(p.Ab)} {
		if s.err == nil {
			_, s.err = s.w.Write(b)
		}
	}
	if s.err != nil {
		return s.err
	}
	if _, err := rumpf.Write(binary.LittleEndian.AppendUint64(nil, h.Sum64())); err != nil {
		return err
	}
	if zw != nil {
		if err := zw.Close(); err != nil {
			return err
		}
	}
	return bw.Flush()
}

// errFahrplanDateiPasstNicht: Die Datei gehört zu einer anderen Version, Quelle, Vorbereitung oder einem älteren Stand.
var errFahrplanDateiPasstNicht = errors.New("Fahrplandatei passt nicht")

// textLager legt die Texte des Fahrplans in wenige große Blöcke statt in Millionen einzelne Objekte (weniger
// Arbeit für die Speicherbereinigung) und führt gleiche Texte (Ziele, Namen, Betreiber) zusammen.
type textLager struct {
	block  []byte
	gleich map[string]string
}

func (t *textLager) neu(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	if len(b) > cap(t.block)-len(t.block) {
		t.block = make([]byte, 0, max(1<<20, len(b)))
	}
	n := len(t.block)
	t.block = append(t.block, b...)
	return unsafe.String(&t.block[n], len(b))
}

func (t *textLager) geteilt(b []byte) string {
	if s, ok := t.gleich[string(b)]; ok {
		return s
	}
	s := t.neu(b)
	t.gleich[s] = s
	return s
}

// packeTexte legt die Texte des Fahrplans in große Blöcke und führt gleiche Ziele, Namen und Betreiber zusammen, wie
// beim Lesen der Fahrplandatei. Aus ClickHouse kommt jeder Text als eigenes Objekt (17.12.2026: 0,24 GB in
// ch-go ColStr.Row); weniger Objekte heißen weniger Arbeit für die Speicherbereinigung.
func (p *Fahrplan) packeTexte() {
	lager := &textLager{gleich: make(map[string]string, 1<<16)}
	for i := range p.Halte {
		x := &p.Halte[i]
		x.ID, x.Name = lager.neu([]byte(x.ID)), lager.geteilt([]byte(x.Name))
	}
	for i := range p.Linien {
		x := &p.Linien[i]
		x.ID, x.Name, x.Betreiber = lager.neu([]byte(x.ID)), lager.geteilt([]byte(x.Name)), lager.geteilt([]byte(x.Betreiber))
	}
	for i := range p.Kalender {
		p.Kalender[i].ID = lager.neu([]byte(p.Kalender[i].ID))
	}
	for i := range p.Fahrten {
		x := &p.Fahrten[i]
		x.ID, x.Ziel, x.Nummer = lager.neu([]byte(x.ID)), lager.geteilt([]byte(x.Ziel)), lager.neu([]byte(x.Nummer))
	}
	p.HaltNach = nil // Schlüssel zeigten auf die alten Texte
	p.indexeOhneSortieren()
}

// liesFahrplanDatei liest einen Fahrplan der Quelle in der Version version. Passt die Datei nicht, liefert sie
// errFahrplanDateiPasstNicht mit dem Grund; ist sie beschädigt, einen anderen Fehler.
func liesFahrplanDatei(r io.Reader, quelle, version string, abdruck uint64, zone *time.Location) (*Fahrplan, error) {
	if !kleinEndig {
		return nil, fmt.Errorf("%w: Rechner ist nicht little-endian", errFahrplanDateiPasstNicht)
	}
	br := bufio.NewReaderSize(r, 1<<20)
	kennung := make([]byte, len(fahrplanDateiKennung)+4)
	if _, err := io.ReadFull(br, kennung); err != nil || string(kennung[:len(fahrplanDateiKennung)]) != fahrplanDateiKennung {
		if err == nil && strings.HasPrefix(string(kennung), fahrplanDateiKennungStamm) {
			return nil, fmt.Errorf("%w: älteres Format %q", errFahrplanDateiPasstNicht, strings.TrimSpace(string(kennung[:len(fahrplanDateiKennung)])))
		}
		return nil, fmt.Errorf("keine Fahrplandatei (Kennung fehlt): %v", err)
	}
	n := binary.LittleEndian.Uint32(kennung[len(fahrplanDateiKennung):])
	if n > 1<<20 {
		return nil, fmt.Errorf("Kopf der Fahrplandatei zu groß (%d Byte)", n)
	}
	k := make([]byte, n)
	if _, err := io.ReadFull(br, k); err != nil {
		return nil, fmt.Errorf("Kopf der Fahrplandatei unvollständig: %w", err)
	}
	var kopf fahrplanDateiKopf
	if err := json.Unmarshal(k, &kopf); err != nil {
		return nil, fmt.Errorf("Kopf der Fahrplandatei nicht lesbar: %w", err)
	}
	switch {
	case kopf.Stand != fahrplanDateiStand:
		return nil, fmt.Errorf("%w: Stand %d statt %d", errFahrplanDateiPasstNicht, kopf.Stand, fahrplanDateiStand)
	case kopf.Quelle != quelle:
		return nil, fmt.Errorf("%w: Quelle %s statt %s", errFahrplanDateiPasstNicht, kopf.Quelle, quelle)
	case kopf.Version != version:
		return nil, fmt.Errorf("%w: Version %s statt %s", errFahrplanDateiPasstNicht, kopf.Version, version)
	case kopf.Abdruck != abdruck:
		return nil, fmt.Errorf("%w: andere Einstellungen für Sollzeiten, Gattungen oder Linien ohne Gleis", errFahrplanDateiPasstNicht)
	}
	for _, x := range []int{kopf.Halte, kopf.Linien, kopf.Kalender, kopf.Fahrten, kopf.Positionen} {
		if x < 0 || x > maxFahrplanUmfang {
			return nil, fmt.Errorf("Umfang der Fahrplandatei unplausibel: %+v", kopf)
		}
	}
	var rumpf io.Reader = br
	if _, ok := zstdStufe(kopf.Kompression); ok {
		zr, err := zstd.NewReader(br, zstd.WithDecoderLowmem(false))
		if err != nil {
			return nil, err
		}
		defer zr.Close()
		rumpf = zr
	}
	l := &stueckLeser{r: rumpf, puffer: make([]byte, 1<<16), h: xxhash.New()}
	lager := &textLager{gleich: make(map[string]string, 1<<16)}
	textBytes := func() []byte {
		m := l.u32()
		if m > 1<<15 { // kein Name und keine Kennung ist so lang; der Puffer fasst 64 KiB
			if l.err == nil {
				l.err = fmt.Errorf("Text von %d Byte", m)
			}
			return nil
		}
		return l.hole(int(m))
	}
	p := &Fahrplan{Quelle: kopf.Quelle, Version: kopf.Version, Zone: zone, ohneSollzeiten: kopf.OhneSollzeiten, eigenePositionen: kopf.EigenePositionen}
	p.Halte = make([]Halt, kopf.Halte)
	for i := range p.Halte {
		x := &p.Halte[i]
		x.ID = lager.neu(textBytes())
		x.Name = lager.neu(textBytes())
		x.Lat, x.Lon = math.Float64frombits(l.u64()), math.Float64frombits(l.u64())
		x.Station = int32(l.u32())
	}
	p.Linien = make([]Linie, kopf.Linien)
	for i := range p.Linien {
		x := &p.Linien[i]
		x.ID = lager.neu(textBytes())
		x.Name = lager.geteilt(textBytes())
		x.Typ = l.u16()
		x.Betreiber = lager.geteilt(textBytes())
	}
	p.Kalender = make([]Kalender, kopf.Kalender)
	tage := func() []Datum {
		m := l.u32()
		if m > 1<<16 {
			if l.err == nil {
				l.err = fmt.Errorf("Kalender mit %d Ausnahmen", m)
			}
			return nil
		}
		if m == 0 {
			return nil
		}
		d := make([]Datum, m)
		for j := range d {
			d[j] = Datum(l.u32())
		}
		return d
	}
	for i := range p.Kalender {
		x := &p.Kalender[i]
		x.ID = lager.neu(textBytes())
		x.Tage = l.u8()
		x.Von, x.Bis = Datum(l.u32()), Datum(l.u32())
		x.Plus = tage()
		x.Minus = tage()
	}
	p.Fahrten = make([]Fahrt, kopf.Fahrten)
	for i := range p.Fahrten {
		x := &p.Fahrten[i]
		x.ID = lager.neu(textBytes())
		x.Linie = int32(l.u32())
		x.Ziel = lager.geteilt(textBytes())
		x.Nummer = lager.neu(textBytes())
		x.Kalender = int32(l.u32())
		x.OhneSollzeiten = l.u8() == 1
	}
	lager.gleich = nil
	if l.err != nil {
		return nil, fmt.Errorf("Fahrplandatei unvollständig: %w", l.err)
	}
	p.Start, p.Ende, p.fahrtHash, p.nachHash = make([]int32, kopf.Fahrten), make([]int32, kopf.Fahrten), make([]uint64, kopf.Fahrten), make([]int32, kopf.Fahrten)
	p.HaltIdx, p.Seq, p.An, p.Ab = make([]int32, kopf.Positionen), make([]uint32, kopf.Positionen), make([]int32, kopf.Positionen), make([]int32, kopf.Positionen)
	for _, b := range [][]byte{listenBytes(p.Start), listenBytes(p.Ende), listenBytes(p.fahrtHash), listenBytes(p.nachHash), listenBytes(p.HaltIdx),
		listenBytes(p.Seq), listenBytes(p.An), listenBytes(p.Ab)} {
		l.lies(b)
	}
	if l.err != nil {
		return nil, fmt.Errorf("Fahrplandatei unvollständig: %w", l.err)
	}
	summe := l.summe()
	if pruef := binary.LittleEndian.Uint64(l.hole(8)); l.err != nil || pruef != summe {
		return nil, fmt.Errorf("Prüfsumme der Fahrplandatei stimmt nicht (Datei beschädigt): %v", l.err)
	}
	if err := p.pruefe(); err != nil {
		return nil, err
	}
	p.indexeOhneSortieren()
	return p, nil
}

// lies füllt b ganz aus dem Puffer und dem Leser (große Listen ohne Umweg über den Puffer).
func (l *stueckLeser) lies(b []byte) {
	l.hashBisPos()
	n := copy(b, l.puffer[l.pos:l.fuell])
	l.pos += n
	l.gehasht = l.pos
	if n < len(b) && l.err == nil {
		_, l.err = io.ReadFull(l.r, b[n:])
	}
	if l.h != nil {
		l.h.Write(b)
	}
}

// pruefe stellt sicher, dass alle Verweise im Fahrplan auf vorhandene Einträge zeigen.
func (p *Fahrplan) pruefe() error {
	for i, x := range p.Halte {
		if x.Station < -1 || int(x.Station) >= len(p.Halte) {
			return fmt.Errorf("Fahrplandatei unstimmig: Halt %d verweist auf Station %d", i, x.Station)
		}
	}
	for f, x := range p.Fahrten {
		a, e := p.Start[f], p.Ende[f]
		if x.Linie < 0 || int(x.Linie) >= len(p.Linien) || x.Kalender < -1 || int(x.Kalender) >= len(p.Kalender) || a < 0 || e <= a || int(e) > len(p.HaltIdx) {
			return fmt.Errorf("Fahrplandatei unstimmig: Fahrt %d", f)
		}
	}
	gesehen := make([]bool, len(p.Fahrten))
	for i, f := range p.nachHash {
		if f < 0 || int(f) >= len(p.Fahrten) || gesehen[f] || (i > 0 && p.fahrtHash[p.nachHash[i-1]] > p.fahrtHash[f]) {
			return fmt.Errorf("Fahrplandatei unstimmig: Ordnung der Hashes an Stelle %d", i)
		}
		gesehen[f] = true
	}
	for k, h := range p.HaltIdx {
		if h < 0 || int(h) >= len(p.Halte) {
			return fmt.Errorf("Fahrplandatei unstimmig: Position %d verweist auf Halt %d", k, h)
		}
	}
	return nil
}

// ---------- Auskunft ----------

const fahrplanDateiEndung = ".fsplan"

func (a *Auskunft) fahrplanDateiPfad() string {
	return filepath.Join(a.e.TagDateien, "fahrplan-"+a.e.FahrplanQuelle+fahrplanDateiEndung)
}

// fahrplanAbdruck fasst die Einstellungen zusammen, die den vorbereiteten Fahrplan verändern.
func (a *Auskunft) fahrplanAbdruck() uint64 {
	b, _ := json.Marshal(map[string]any{
		"sollzeiten_mindesthalte": a.e.SollzeitenMindesthalte, "sollzeiten_ersatz": a.e.SollzeitenErsatz,
		"sollzeiten_toleranz": a.e.SollzeitenToleranz, "sollzeiten_anteil": a.e.SollzeitenAnteil, "regeln": a.echtzeit.Regeln,
		"linien_ohne_gleis": a.e.LinienOhneGleis,
		"iris_gattungen":    a.e.IRISGattungen, "iris_gattungen_aus": "der ganzen Aufzeichnung",
	})
	return xxhash.Sum64(b)
}

// ladeFahrplanDatei liest den Fahrplan in der Version version aus auskunft.tag_dateien (ok false: keine passende Datei).
func (a *Auskunft) ladeFahrplanDatei(version string) (*Fahrplan, bool) {
	if a.e.TagDateien == "" {
		return nil, false
	}
	pfad := a.fahrplanDateiPfad()
	f, err := os.Open(pfad)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false
	}
	if err != nil {
		a.log.Warn("Fahrplandatei nicht lesbar; der Fahrplan kommt aus ClickHouse. Rechte im Verzeichnis auskunft.tag_dateien prüfen", "datei", pfad, "fehler", err)
		return nil, false
	}
	defer f.Close()
	start := time.Now()
	p, err := liesFahrplanDatei(f, a.e.FahrplanQuelle, version, a.fahrplanAbdruck(), a.zone)
	if errors.Is(err, errFahrplanDateiPasstNicht) {
		a.log.Info("Fahrplandatei passt nicht; der Fahrplan kommt aus ClickHouse und die Datei wird neu geschrieben", "grund", err)
		return nil, false
	}
	if err != nil {
		a.log.Warn("Fahrplandatei beschädigt und gelöscht; der Fahrplan kommt aus ClickHouse und die Datei wird neu geschrieben", "fehler", err)
		os.Remove(pfad)
		return nil, false
	}
	a.log.Info("Fahrplan aus der Fahrplandatei gelesen", "version", version, "fahrten", len(p.Fahrten), "millisekunden", time.Since(start).Milliseconds())
	return p, true
}

// speichereFahrplan schreibt den vorbereiteten Fahrplan im Hintergrund nach auskunft.tag_dateien (zuerst in eine
// Zwischendatei, die erst fertig den Namen bekommt).
func (a *Auskunft) speichereFahrplan(p *Fahrplan) {
	if a.e.TagDateien == "" || !kleinEndig {
		return
	}
	abdruck := a.fahrplanAbdruck()
	a.tagDateienLaufen.Add(1)
	go func() {
		defer a.tagDateienLaufen.Done()
		start := time.Now()
		pfad := a.fahrplanDateiPfad()
		var groesse int64
		err := absturz.Sicher(a.log, "Schreiben der Fahrplandatei", func() (err error) {
			groesse, err = schreibeDateiSicher(pfad, func(w io.Writer) error {
				return schreibeFahrplanDatei(w, p, abdruck, a.e.TagDateienKompression)
			})
			return err
		})
		if err != nil {
			a.log.Warn("Fahrplandatei nicht geschrieben; nach einem Neustart kommt der Fahrplan aus ClickHouse. Platz und Rechte im Verzeichnis auskunft.tag_dateien prüfen",
				"fehler", err)
			return
		}
		a.log.Info("Fahrplandatei geschrieben", "version", p.Version, "megabyte", groesse>>20, "millisekunden", time.Since(start).Milliseconds())
	}()
}

// schreibeDateiSicher schreibt über schreibe zuerst in eine Zwischendatei und gibt ihr erst fertig den Namen pfad. Sonst löscht es
// sie, auch nach einem Absturz.
func schreibeDateiSicher(pfad string, schreibe func(io.Writer) error) (groesse int64, err error) {
	if err := os.MkdirAll(filepath.Dir(pfad), 0o755); err != nil {
		return 0, err
	}
	neu := pfad + ".neu"
	f, err := os.Create(neu)
	if err != nil {
		return 0, err
	}
	fertig := false
	defer func() {
		if !fertig {
			f.Close()
			os.Remove(neu)
		}
	}()
	if err := schreibe(f); err != nil {
		return 0, err
	}
	if err := f.Sync(); err != nil {
		return 0, err
	}
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if err := f.Close(); err != nil {
		return 0, err
	}
	if err := os.Rename(neu, pfad); err != nil {
		return 0, err
	}
	fertig = true
	return info.Size(), nil
}
