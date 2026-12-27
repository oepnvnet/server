package rekonstruktion

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unsafe"

	"github.com/cespare/xxhash/v2"
	"github.com/klauspost/compress/zstd"
	"github.com/oepnvnet/server/internal/absturz"
)

// Tagesdateien: Die Echtzeit eines abgeschlossenen Tags (flacherTag) liegt zusätzlich in auskunft.tag_dateien, je
// Tag eine Datei. Nach einem Neustart liest die Auskunft den Tag von dort statt aus ClickHouse (11.10.2026: rund
// 12 s je Tag aus ClickHouse, Reise rechnet über 28 Tage). Eine Datei gilt nur, solange Fahrplanversion,
// Echtzeitplan, Raster der Abrufzeit und auskunft.tag_dateien_stand passen; sonst lädt die Auskunft den Tag aus
// ClickHouse und schreibt die Datei neu.
//
// Aufbau: Kennung, Länge und Kopf (JSON), danach (zstd oder ungepackt) je Fahrt cityHash64 ihrer trip_id und den
// Abdruck ihrer Positionen und Sollzeiten (je uint64), Grenzen (uint32), Quelle je Fahrt (uint8), Änderungen (je
// 8 Byte) und der xxhash dieser Bytes. Alle Zahlen little-endian.
//
// Die Fahrten stehen als Hash, weil ClickHouse den Fahrplan in wechselnder Reihenfolge liefert: Die Nummer einer
// Fahrt gilt nur für eine Ladung. Der Abdruck je Fahrt fängt Fahrten, deren Sollzeiten sich zwischen zwei Ladungen
// derselben Version unterscheiden (11.10.2026: 4 von 2,9 Mio.); ihre Verspätungen gälten gegenüber anderen
// Sollzeiten, sie verlieren deshalb ihre Echtzeit, höchstens auskunft.tag_dateien_max_abweichend je Tag.

const tagDateiKennung = "FSTAG3\n"
const tagDateiKennungStamm = "FSTAG"

// tagAbdruck beschreibt, wozu eine Tagesdatei passen muss.
type tagAbdruck struct {
	Stand       int    `json:"stand"`
	Fahrplan    string `json:"fahrplan"`
	PlanAbdruck uint64 `json:"plan_abdruck"`
	Raster      uint32 `json:"raster"`
}

// abweichung nennt den ersten Unterschied zu soll (leer: passt).
func (a tagAbdruck) abweichung(soll tagAbdruck) string {
	switch {
	case a.Stand != soll.Stand:
		return fmt.Sprintf("Stand %d statt %d (auskunft.tag_dateien_stand)", a.Stand, soll.Stand)
	case a.Fahrplan != soll.Fahrplan:
		return fmt.Sprintf("anderer Fahrplan (%s)", a.Fahrplan)
	case a.PlanAbdruck != soll.PlanAbdruck:
		return "andere Echtzeitquellen oder Zuordnungsregeln"
	case a.Raster != soll.Raster:
		return fmt.Sprintf("Raster %d s statt %d s (auskunft.echtzeit_abruf_raster)", a.Raster, soll.Raster)
	}
	return ""
}

type tagDateiKopf struct {
	Datum         string                     `json:"datum"`
	Abdruck       tagAbdruck                 `json:"abdruck"`
	T0            uint32                     `json:"t0"`
	Unpassend     int                        `json:"unpassend"`
	StandJeQuelle map[string]uint32          `json:"stand_je_quelle"`
	Verdraengt    map[string]int             `json:"verdraengt"`
	OhneHalt      map[string]int             `json:"ohne_halt"`
	Zuordnung     map[string]Zuordnungsstand `json:"zuordnung"`
	IRIS          irisErgebnis               `json:"iris"`
	Quellen       []string                   `json:"quellen"`
	Fahrten       int                        `json:"fahrten"`
	Werte         int                        `json:"werte"`
	Kompression   string                     `json:"kompression"`
}

// sollAbdruck fasst Positionen (stop_sequence) und Sollzeiten einer Fahrt zusammen: Positionen und Verspätungen einer
// Tagesdatei gelten nur zu genau diesem Stand.
func (p *Fahrplan) sollAbdruck(h *xxhash.Digest, f int32) uint64 {
	a, e := p.Start[f], p.Ende[f]
	h.Reset()
	h.Write(alsBytes(p.Seq[a:e]))
	h.Write(alsBytes(p.An[a:e]))
	h.Write(alsBytes(p.Ab[a:e]))
	return h.Sum64()
}

func alsBytes[T int32 | uint32](s []T) []byte {
	if len(s) == 0 {
		return nil
	}
	return unsafe.Slice((*byte)(unsafe.Pointer(&s[0])), len(s)*4)
}

// planAbdruck fasst Quellen und Zuordnungsregeln zusammen; Stapel und Kerne betreffen nur die Geschwindigkeit.
func planAbdruck(plan Echtzeitplan) uint64 {
	plan.Regeln.Stapel, plan.Regeln.Kerne = 0, 0
	b, _ := json.Marshal(plan)
	return xxhash.Sum64(b)
}

// schreibeTagDatei schreibt einen abgeschlossenen Tag nach w; p liefert die trip_id-Hashes der Fahrten.
func (z *Zeitleiste) schreibeTagDatei(w io.Writer, p *Fahrplan, ab tagAbdruck, kompression string) error {
	z.mu.RLock()
	fl := z.flach
	if fl == nil {
		z.mu.RUnlock()
		return fmt.Errorf("Der %s ist nicht abgeschlossen; nur abgeschlossene Tage kommen in eine Tagesdatei.", z.Datum)
	}
	kopf := tagDateiKopf{Datum: z.Datum.String(), Abdruck: ab, T0: z.t0, Unpassend: z.unpassend,
		StandJeQuelle: kopie(z.stand), Verdraengt: kopie(z.verdraengt), OhneHalt: kopie(z.ohneHaltJe), Zuordnung: kopie(z.zuordnungFest),
		IRIS: z.irisJe, Quellen: slices.Clone(fl.quellen), Fahrten: len(fl.fahrten), Werte: len(fl.werte), Kompression: kompression}
	z.mu.RUnlock() // fl ändert sich nicht mehr: oeffne legt neue Listen an
	for _, f := range fl.fahrten {
		if int(f) >= len(p.fahrtHash) {
			return fmt.Errorf("Fahrt %d ohne trip_id-Hash im Fahrplan; der %s kommt nicht in eine Tagesdatei.", f, z.Datum)
		}
	}
	k, err := json.Marshal(kopf)
	if err != nil {
		return err
	}
	bw := bufio.NewWriterSize(w, 1<<20)
	bw.WriteString(tagDateiKennung)
	bw.Write(binary.LittleEndian.AppendUint32(nil, uint32(len(k))))
	bw.Write(k)
	var rumpf io.Writer = bw
	var zw *zstd.Encoder
	if stufe, ok := zstdStufe(kompression); ok {
		if zw, err = zstd.NewWriter(bw, zstd.WithEncoderLevel(stufe), zstd.WithEncoderConcurrency(1)); err != nil {
			return err
		}
		rumpf = zw
	}
	h, hs := xxhash.New(), xxhash.New()
	s := &stueckSchreiber{w: io.MultiWriter(rumpf, h), puffer: make([]byte, 0, 1<<16)}
	for _, f := range fl.fahrten {
		s.u64(p.fahrtHash[f])
		s.u64(p.sollAbdruck(hs, f))
	}
	for _, g := range fl.start {
		s.u32(g)
	}
	for _, q := range fl.quelle {
		s.u8(q)
	}
	for _, x := range fl.werte {
		s.u16(x.t)
		s.u16(x.ps)
		s.u16(uint16(x.an))
		s.u16(uint16(x.ab))
	}
	s.leere()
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

func kopie[K comparable, V any](m map[K]V) map[K]V {
	n := make(map[K]V, len(m))
	for k, v := range m {
		n[k] = v
	}
	return n
}

func zstdStufe(kompression string) (zstd.EncoderLevel, bool) {
	switch kompression {
	case "schnell":
		return zstd.SpeedFastest, true
	case "standard":
		return zstd.SpeedDefault, true
	case "besser":
		return zstd.SpeedBetterCompression, true
	}
	return 0, false
}

// stueckSchreiber sammelt Zahlen in einem Puffer und schreibt ihn in Stücken.
type stueckSchreiber struct {
	w      io.Writer
	puffer []byte
	err    error
}

func (s *stueckSchreiber) voll() {
	if len(s.puffer) >= cap(s.puffer)-8 {
		s.leere()
	}
}
func (s *stueckSchreiber) leere() {
	if s.err == nil && len(s.puffer) > 0 {
		_, s.err = s.w.Write(s.puffer)
	}
	s.puffer = s.puffer[:0]
}
func (s *stueckSchreiber) u8(v uint8) { s.puffer = append(s.puffer, v); s.voll() }
func (s *stueckSchreiber) u16(v uint16) {
	s.puffer = binary.LittleEndian.AppendUint16(s.puffer, v)
	s.voll()
}
func (s *stueckSchreiber) u32(v uint32) {
	s.puffer = binary.LittleEndian.AppendUint32(s.puffer, v)
	s.voll()
}

func (s *stueckSchreiber) u64(v uint64) {
	s.puffer = binary.LittleEndian.AppendUint64(s.puffer, v)
	s.voll()
}

// errTagDateiPasstNicht: Die Datei gehört zu einem anderen Fahrplan, Echtzeitplan, Raster oder Stand.
var errTagDateiPasstNicht = errors.New("Tagesdatei passt nicht")

// tagDateiGrenzen begrenzen, was eine Tagesdatei liefern darf.
type tagDateiGrenzen struct {
	maxWerte      int64 // höchstens so viele Änderungen (Schutz vor kaputten Köpfen)
	maxAbweichend int   // höchstens so viele Fahrten mit geänderten Sollzeiten verlieren ihre Echtzeit
}

// liesTagDatei liest einen abgeschlossenen Tag zum Fahrplan p und nennt die Fahrten, die wegen geänderter Sollzeiten
// ohne Echtzeit bleiben. Passt die Datei nicht zu soll, liefert sie errTagDateiPasstNicht mit dem Grund; ist sie
// beschädigt, einen anderen Fehler.
func liesTagDatei(r io.Reader, d Datum, soll tagAbdruck, p *Fahrplan, g tagDateiGrenzen, vorrang []string) (*Zeitleiste, int, error) {
	fahrten := len(p.Fahrten)
	br := bufio.NewReaderSize(r, 1<<20)
	kennung := make([]byte, len(tagDateiKennung)+4)
	if _, err := io.ReadFull(br, kennung); err != nil || string(kennung[:len(tagDateiKennung)]) != tagDateiKennung {
		if err == nil && strings.HasPrefix(string(kennung), tagDateiKennungStamm) {
			return nil, 0, fmt.Errorf("%w: älteres Format %q", errTagDateiPasstNicht, strings.TrimSpace(string(kennung[:len(tagDateiKennung)])))
		}
		return nil, 0, fmt.Errorf("keine Tagesdatei (Kennung fehlt): %v", err)
	}
	n := binary.LittleEndian.Uint32(kennung[len(tagDateiKennung):])
	if n > 1<<24 {
		return nil, 0, fmt.Errorf("Kopf der Tagesdatei zu groß (%d Byte)", n)
	}
	k := make([]byte, n)
	if _, err := io.ReadFull(br, k); err != nil {
		return nil, 0, fmt.Errorf("Kopf der Tagesdatei unvollständig: %w", err)
	}
	var kopf tagDateiKopf
	if err := json.Unmarshal(k, &kopf); err != nil {
		return nil, 0, fmt.Errorf("Kopf der Tagesdatei nicht lesbar: %w", err)
	}
	if kopf.Datum != d.String() {
		return nil, 0, fmt.Errorf("%w: enthält den %s", errTagDateiPasstNicht, kopf.Datum)
	}
	if grund := kopf.Abdruck.abweichung(soll); grund != "" {
		return nil, 0, fmt.Errorf("%w: %s", errTagDateiPasstNicht, grund)
	}
	if kopf.Fahrten < 0 || kopf.Fahrten > fahrten || kopf.Werte < 0 || int64(kopf.Werte) > g.maxWerte || len(kopf.Quellen) > 256 {
		return nil, 0, fmt.Errorf("Umfang der Tagesdatei unplausibel: %d Fahrten, %d Änderungen", kopf.Fahrten, kopf.Werte)
	}
	var rumpf io.Reader = br
	if _, ok := zstdStufe(kopf.Kompression); ok {
		zr, err := zstd.NewReader(br, zstd.WithDecoderConcurrency(1))
		if err != nil {
			return nil, 0, err
		}
		defer zr.Close()
		rumpf = zr
	}
	l := &stueckLeser{r: rumpf, puffer: make([]byte, 1<<16), h: xxhash.New()}
	hashes, sollAbdruecke := make([]uint64, kopf.Fahrten), make([]uint64, kopf.Fahrten)
	fl := &flacherTag{fahrten: make([]int32, kopf.Fahrten), start: make([]uint32, kopf.Fahrten+1), quelle: make([]uint8, kopf.Fahrten),
		werte: make([]aenderung, kopf.Werte), quellen: kopf.Quellen}
	for i := range hashes {
		hashes[i], sollAbdruecke[i] = l.u64(), l.u64()
	}
	for i := range fl.start {
		fl.start[i] = l.u32()
	}
	for i := range fl.quelle {
		fl.quelle[i] = l.u8()
	}
	for i := range fl.werte {
		b := l.hole(8) // ein Zugriff je Änderung statt vier: es sind bis zu 10 Mio. je Tag
		x := aenderung{t: binary.LittleEndian.Uint16(b), ps: binary.LittleEndian.Uint16(b[2:]),
			an: int16(binary.LittleEndian.Uint16(b[4:])), ab: int16(binary.LittleEndian.Uint16(b[6:]))}
		for _, v := range [...]*int16{&x.an, &x.ab} { // Dateien bis Version 0.14 hielten unmögliche Zeiten gekappt fest (verspaetung)
			if *v == math.MaxInt16 || *v == -math.MaxInt16 {
				*v = keinWert
			}
		}
		fl.werte[i] = x
	}
	if l.err != nil {
		return nil, 0, fmt.Errorf("Tagesdatei unvollständig: %w", l.err)
	}
	summe := l.summe() // die Prüfsumme selbst zählt nicht mit
	if pruef := binary.LittleEndian.Uint64(l.hole(8)); l.err != nil || pruef != summe {
		return nil, 0, fmt.Errorf("Prüfsumme der Tagesdatei stimmt nicht (Datei beschädigt): %v", l.err)
	}
	if err := fl.pruefeGrenzen(); err != nil {
		return nil, 0, err
	}
	abweichend, hs := 0, xxhash.New()
	for i, h := range hashes {
		f, ok := p.FahrtNachHash(h)
		if !ok {
			return nil, 0, fmt.Errorf("%w: Fahrt %x fehlt im Fahrplan", errTagDateiPasstNicht, h)
		}
		if p.sollAbdruck(hs, f) != sollAbdruecke[i] {
			f = -1 // Sollzeiten geändert: ohne Echtzeit
			abweichend++
		}
		fl.fahrten[i] = f
	}
	if abweichend > g.maxAbweichend {
		return nil, 0, fmt.Errorf("%w: %d Fahrten mit geänderten Sollzeiten, erlaubt %d (auskunft.tag_dateien_max_abweichend)", errTagDateiPasstNicht, abweichend, g.maxAbweichend)
	}
	fl = fl.nachFahrt()
	if err := fl.pruefe(fahrten); err != nil {
		return nil, 0, err
	}
	z := NeueZeitleisteMit(d, int(kopf.Abdruck.Raster))
	z.SetzeVorrang(vorrang)
	z.t0, z.unpassend, z.irisJe = kopf.T0, kopf.Unpassend, kopf.IRIS
	z.stand, z.verdraengt, z.ohneHaltJe, z.zuordnungFest = kopie(kopf.StandJeQuelle), kopie(kopf.Verdraengt), kopie(kopf.OhneHalt), kopie(kopf.Zuordnung)
	z.flach, z.jeFahrt, z.quelleVon = fl, nil, nil
	z.zeilen, z.abgeschlossen = len(fl.werte), true
	return z, abweichend, nil
}

// nachFahrt ordnet die Fahrten aufsteigend nach ihrer Nummer im geladenen Fahrplan, mit ihren Änderungen; Fahrten mit
// Nummer -1 entfallen.
func (fl *flacherTag) nachFahrt() *flacherTag {
	reihe := make([]int, 0, len(fl.fahrten))
	for i, f := range fl.fahrten {
		if f >= 0 {
			reihe = append(reihe, i)
		}
	}
	slices.SortFunc(reihe, func(x, y int) int { return int(fl.fahrten[x]) - int(fl.fahrten[y]) })
	neu := &flacherTag{fahrten: make([]int32, 0, len(reihe)), start: make([]uint32, 1, len(reihe)+1), quelle: make([]uint8, 0, len(reihe)),
		werte: make([]aenderung, 0, len(fl.werte)), quellen: fl.quellen}
	for _, i := range reihe {
		neu.fahrten = append(neu.fahrten, fl.fahrten[i])
		neu.quelle = append(neu.quelle, fl.quelle[i])
		neu.werte = append(neu.werte, fl.werte[fl.start[i]:fl.start[i+1]]...)
		neu.start = append(neu.start, uint32(len(neu.werte)))
	}
	return neu
}

// pruefe stellt sicher, dass Fahrten aufsteigen, Grenzen die Änderungen genau abdecken und jede Quelle existiert.
func (fl *flacherTag) pruefe(fahrten int) error {
	for i, f := range fl.fahrten {
		if f < 0 || int(f) >= fahrten || (i > 0 && fl.fahrten[i-1] >= f) || int(fl.quelle[i]) >= max(len(fl.quellen), 1) {
			return fmt.Errorf("Tagesdatei unstimmig: Fahrt %d an Stelle %d", f, i)
		}
	}
	return fl.pruefeGrenzen()
}

// pruefeGrenzen stellt sicher, dass die Grenzen steigen und die Änderungen genau abdecken.
func (fl *flacherTag) pruefeGrenzen() error {
	if fl.start[0] != 0 || int(fl.start[len(fl.start)-1]) != len(fl.werte) {
		return fmt.Errorf("Tagesdatei unstimmig: Grenzen decken die %d Änderungen nicht", len(fl.werte))
	}
	for i := 1; i < len(fl.start); i++ {
		if fl.start[i] < fl.start[i-1] {
			return fmt.Errorf("Tagesdatei unstimmig: Grenze %d fällt", i)
		}
	}
	return nil
}

// stueckLeser liest Zahlen aus einem Puffer, der in Stücken nachgefüllt wird, und führt h über die gelesenen Bytes
// (nil: ohne); der erste Fehler bleibt stehen. Der Hash läuft über ganze Stücke des Puffers, nicht je Zahl.
type stueckLeser struct {
	r          io.Reader
	puffer     []byte
	pos, fuell int
	gehasht    int // bis hier ist der Puffer im Hash
	h          *xxhash.Digest
	err        error
}

// hashBisPos nimmt die gelesenen, noch nicht gehashten Bytes in den Hash.
func (l *stueckLeser) hashBisPos() {
	if l.h != nil && l.pos > l.gehasht {
		l.h.Write(l.puffer[l.gehasht:l.pos])
	}
	l.gehasht = l.pos
}

// summe liefert den Hash über alles bisher Gelesene und hört danach auf zu hashen.
func (l *stueckLeser) summe() uint64 {
	l.hashBisPos()
	s := l.h.Sum64()
	l.h = nil
	return s
}

func (l *stueckLeser) hole(n int) []byte {
	if l.fuell-l.pos < n {
		l.hashBisPos()
		rest := copy(l.puffer, l.puffer[l.pos:l.fuell])
		m, err := io.ReadAtLeast(l.r, l.puffer[rest:], n-rest)
		l.pos, l.fuell, l.gehasht = 0, rest+m, 0
		if err != nil {
			if l.err == nil {
				l.err = err
			}
			clear(l.puffer[:n])
			l.pos, l.fuell, l.gehasht = 0, 0, 0
			return l.puffer[:n]
		}
	}
	b := l.puffer[l.pos : l.pos+n]
	l.pos += n
	return b
}
func (l *stueckLeser) u8() uint8   { return l.hole(1)[0] }
func (l *stueckLeser) u16() uint16 { return binary.LittleEndian.Uint16(l.hole(2)) }
func (l *stueckLeser) u32() uint32 { return binary.LittleEndian.Uint32(l.hole(4)) }
func (l *stueckLeser) u64() uint64 { return binary.LittleEndian.Uint64(l.hole(8)) }

// ---------- Auskunft ----------

const tagDateiEndung = ".fstag"

func (a *Auskunft) tagDateiPfad(d Datum) string {
	return filepath.Join(a.e.TagDateien, "tag-"+d.String()+tagDateiEndung)
}

func (a *Auskunft) tagAbdruck(p *Fahrplan) tagAbdruck {
	return tagAbdruck{Stand: a.e.TagDateienStand, Fahrplan: p.Quelle + " " + p.Version, PlanAbdruck: a.planAbdruck, Raster: uint32(max(int(a.e.EchtzeitAbrufRaster.D().Seconds()), 1))}
}

// ladeTagDatei liest einen abgeschlossenen Tag aus auskunft.tag_dateien (ok false: keine passende Datei).
func (a *Auskunft) ladeTagDatei(p *Fahrplan, d Datum) (*Zeitleiste, bool) {
	if a.e.TagDateien == "" {
		return nil, false
	}
	pfad := a.tagDateiPfad(d)
	f, err := os.Open(pfad)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false
	}
	if err != nil {
		a.log.Warn("Tagesdatei nicht lesbar; der Tag kommt aus ClickHouse. Rechte im Verzeichnis auskunft.tag_dateien prüfen", "datei", pfad, "fehler", err)
		return nil, false
	}
	defer f.Close()
	start := time.Now()
	z, abweichend, err := liesTagDatei(f, d, a.tagAbdruck(p), p, tagDateiGrenzen{a.e.EchtzeitMaxAenderungen, a.e.TagDateienMaxAbweichend}, a.echtzeit.Namen())
	if errors.Is(err, errTagDateiPasstNicht) {
		a.log.Info("Tagesdatei passt nicht mehr; der Tag kommt aus ClickHouse und die Datei wird neu geschrieben", "tag", d.String(), "grund", err)
		return nil, false
	}
	if err != nil {
		a.log.Warn("Tagesdatei beschädigt und gelöscht; der Tag kommt aus ClickHouse und die Datei wird neu geschrieben", "tag", d.String(), "fehler", err)
		os.Remove(pfad)
		return nil, false
	}
	a.log.Info("Echtzeit eines Tages aus der Tagesdatei geladen", "tag", d.String(), "aenderungen", len(z.flach.werte),
		"fahrten_ohne_echtzeit_wegen_geaenderter_sollzeiten", abweichend, "millisekunden", time.Since(start).Milliseconds())
	z.ohneEchtzeit = abweichend
	z.endgueltig.Store(abweichend == 0)
	return z, true
}

// ganzerTag ist tag für alles, was für immer bleibt: Fakten, Reisen und Prognosen. Fehlt einem Tag aus seiner Datei Echtzeit
// (ohneEchtzeit), weicht die Datei: Er lädt aus ClickHouse und schreibt sie neu. Sonst bliebe er für immer vorläufig, und jede Frage
// rechnete ihn neu. Lässt sich die Datei nicht löschen, bleibt es dabei.
func (a *Auskunft) ganzerTag(ctx context.Context, p *Fahrplan, d Datum) (*Zeitleiste, error) {
	z, err := a.holeTag(ctx, p, d)
	if err != nil {
		return nil, err
	}
	if z.ohneEchtzeit == 0 {
		notiere(ctx, z)
		return z, nil
	}
	a.mu.Lock()
	if a.p == p && a.tage[d] == z { // sonst ersetzt ihn gerade schon ein anderer
		if err := os.Remove(a.tagDateiPfad(d)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			a.mu.Unlock()
			a.log.Warn("Der Tagesdatei fehlt Echtzeit, und sie lässt sich nicht löschen. Rechte im Verzeichnis auskunft.tag_dateien prüfen", "tag", d.String(), "fehler", err)
			notiere(ctx, z)
			return z, nil
		}
		delete(a.tage, d)
		delete(a.genutzt, d)
		a.log.Info("Der Tagesdatei fehlt Echtzeit; der Tag lädt aus ClickHouse und schreibt sie neu", "tag", d.String(), "fahrten", z.ohneEchtzeit)
	}
	a.mu.Unlock()
	return a.tag(ctx, p, d)
}

// speichereTag schreibt einen abgeschlossenen Tag im Hintergrund nach auskunft.tag_dateien (je ein Schreiben
// zugleich, zuerst in eine Zwischendatei, die erst fertig den Namen bekommt) und räumt danach alte Dateien.
func (a *Auskunft) speichereTag(p *Fahrplan, z *Zeitleiste) {
	if a.e.TagDateien == "" {
		return
	}
	ab := a.tagAbdruck(p)
	a.tagDateienLaufen.Add(1)
	go func() {
		defer a.tagDateienLaufen.Done()
		a.tagDateienMu.Lock()
		defer a.tagDateienMu.Unlock()
		start := time.Now()
		pfad := a.tagDateiPfad(z.Datum)
		var groesse int64
		err := absturz.Sicher(a.log, "Schreiben einer Tagesdatei", func() (err error) {
			groesse, err = a.schreibeTagDateiNach(pfad, p, z, ab)
			return err
		})
		if err != nil {
			a.log.Warn("Tagesdatei nicht geschrieben; nach einem Neustart kommt der Tag aus ClickHouse. Platz und Rechte im Verzeichnis auskunft.tag_dateien prüfen",
				"tag", z.Datum.String(), "fehler", err)
			return
		}
		a.log.Info("Tagesdatei geschrieben", "tag", z.Datum.String(), "megabyte", groesse>>20, "millisekunden", time.Since(start).Milliseconds())
		a.raeumeTagDateien(false)
	}()
}

func (a *Auskunft) schreibeTagDateiNach(pfad string, p *Fahrplan, z *Zeitleiste, ab tagAbdruck) (int64, error) {
	return schreibeDateiSicher(pfad, func(w io.Writer) error { return z.schreibeTagDatei(w, p, ab, a.e.TagDateienKompression) })
}

// raeumeTagDateien löscht Dateien von Tagen, die auskunft.tag_dateien_tage oder länger zurückliegen, mit mitZwischen
// auch liegen gebliebene Zwischendateien (nur beim Start, solange nichts schreibt).
func (a *Auskunft) raeumeTagDateien(mitZwischen bool) {
	if a.e.TagDateien == "" {
		return
	}
	eintraege, err := os.ReadDir(a.e.TagDateien)
	if err != nil {
		return
	}
	grenze := DatumAus(a.jetzt().In(a.zone)) - Datum(a.e.TagDateienTage)
	for _, e := range eintraege {
		name := e.Name()
		zwischen := strings.HasSuffix(name, tagDateiEndung+".neu")
		if zwischen && !mitZwischen {
			continue
		}
		if mitZwischen && strings.HasSuffix(name, fahrplanDateiEndung+".neu") {
			os.Remove(filepath.Join(a.e.TagDateien, name))
			continue
		}
		tag, ok := strings.CutPrefix(strings.TrimSuffix(strings.TrimSuffix(name, ".neu"), tagDateiEndung), "tag-")
		t, err := time.Parse(time.DateOnly, tag)
		if !ok || err != nil {
			continue
		}
		if DatumAus(t) <= grenze || zwischen {
			if err := os.Remove(filepath.Join(a.e.TagDateien, name)); err == nil {
				a.log.Info("Tagesdatei gelöscht", "datei", name)
			}
		}
	}
}
