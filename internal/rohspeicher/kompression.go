package rohspeicher

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"github.com/klauspost/compress/dict"
	"github.com/klauspost/compress/zstd"
)

// woerterbuchKennung steht am Anfang jedes zstd-Wörterbuchs (Format der zstd-Spezifikation).
const woerterbuchKennung = 0xEC30A437

// zstdKennung steht am Anfang jedes zstd-Rahmens. Ein kodierter Datensatz beginnt mit der
// Formatversion und nie mit dieser Kennung; so lassen sich unkomprimierte Rahmen erkennen.
const zstdKennung = 0xFD2FB528

// encoderStufe übersetzt eine zstd-Stufe (1 bis 22) in die Stufen der Bibliothek. Deren Ultra-Verfahren gilt wie beim
// Programm zstd erst ab 20: Es packt aufgezeichnete Segmente 13 bis 24 % kleiner als Best, rechnet aber 5 bis 20 Mal
// so lang, der nächtliche Lauf würde damit nicht mehr fertig. EncoderLevelFromZstd nimmt es schon ab 18.
func encoderStufe(stufe int) zstd.EncoderLevel {
	if stufe >= 18 && stufe < 20 {
		return zstd.SpeedBestCompression
	}
	return zstd.EncoderLevelFromZstd(stufe)
}

// Kompressor packt Datensätze als einzelne zstd-Rahmen, optional mit Wörterbuch.
// Stufe 0 legt Datensätze unkomprimiert ab (für bereits komprimierte Formate wie Zip).
type Kompressor struct{ enc *zstd.Encoder }

func NeuerKompressor(stufe int, woerterbuch []byte) (*Kompressor, error) {
	if stufe == 0 {
		return &Kompressor{}, nil
	}
	opts := []zstd.EOption{zstd.WithEncoderLevel(encoderStufe(stufe)), zstd.WithEncoderConcurrency(1)}
	if len(woerterbuch) > 0 {
		opts = append(opts, zstd.WithEncoderDict(woerterbuch))
	}
	enc, err := zstd.NewWriter(nil, opts...)
	if err != nil {
		return nil, fmt.Errorf("zstd-Kompressor lässt sich nicht anlegen: %w. Wörterbuch dieser Quelle neu trainieren oder die Datei <quelle>.dict entfernen.", err)
	}
	return &Kompressor{enc: enc}, nil
}

// Packe komprimiert b zu einem eigenständigen zstd-Rahmen (Stufe 0: b unverändert).
func (k *Kompressor) Packe(b []byte) []byte {
	if k.enc == nil {
		return b
	}
	return k.enc.EncodeAll(b, nil)
}

type ohneSchliessen struct{ io.Writer }

func (ohneSchliessen) Close() error { return nil }

// schreiberFuer liefert einen Writer, der komprimiert nach w schreibt; Close beendet den Rahmen.
// Nicht nebenläufig nutzbar, der Schreiber hält dafür seine Sperre.
func (k *Kompressor) schreiberFuer(w io.Writer) io.WriteCloser {
	if k.enc == nil {
		return ohneSchliessen{w}
	}
	k.enc.Reset(w)
	return k.enc
}

// Dekompressor entpackt Rahmen und kennt alle Wörterbücher, mit denen je geschrieben wurde.
type Dekompressor struct {
	dec            *zstd.Decoder
	opts           []zstd.DOption // für stromLeser
	antwortFenster int            // MiB, Grenze für Antworten im Antwort-Abgleich (0: Grenzen der Bibliothek)
}

// MitAntwortFenster begrenzt das zstd-Fenster beim Lesen von Antworten im Antwort-Abgleich
// (rohspeicher.antwort_fenster_mib).
func (d *Dekompressor) MitAntwortFenster(mib int) *Dekompressor { d.antwortFenster = mib; return d }

func NeuerDekompressor(woerterbuecher [][]byte) (*Dekompressor, error) {
	opts := []zstd.DOption{zstd.WithDecoderDicts(woerterbuecher...), zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(8 << 30)}
	dec, err := zstd.NewReader(nil, opts...)
	if err != nil {
		return nil, fmt.Errorf("zstd-Dekompressor lässt sich nicht anlegen: %w. Wörterbücher in rohspeicher.woerterbuch_pfad prüfen.", err)
	}
	return &Dekompressor{dec: dec, opts: opts}, nil
}

// stromLeser entpackt Rahmen Stück für Stück, ohne einen Datensatz ganz im Speicher zu halten. Nicht nebenläufig
// nutzbar; nach Gebrauch schliesse aufrufen.
type stromLeser struct{ dec *zstd.Decoder }

func (d *Dekompressor) stromLeser() (*stromLeser, error) {
	dec, err := zstd.NewReader(nil, d.opts...)
	if err != nil {
		return nil, err
	}
	return &stromLeser{dec}, nil
}

func (s *stromLeser) schliesse() { s.dec.Close() }

// nach schreibt den entpackten Datensatz eines Rahmens nach w; unkomprimierte Rahmen gehen unverändert hinaus.
func (s *stromLeser) nach(w io.Writer, rahmen []byte) error {
	if len(rahmen) < 4 || binary.LittleEndian.Uint32(rahmen) != zstdKennung {
		_, err := w.Write(rahmen)
		return err
	}
	if err := s.dec.Reset(bytes.NewReader(rahmen)); err != nil {
		return err
	}
	_, err := s.dec.WriteTo(w)
	return err
}

// Entpacke liefert den Datensatz eines Rahmens; unkomprimierte Rahmen kommen unverändert zurück.
func (d *Dekompressor) Entpacke(b []byte) ([]byte, error) {
	if len(b) < 4 || binary.LittleEndian.Uint32(b) != zstdKennung {
		return b, nil
	}
	return d.dec.DecodeAll(b, nil)
}

// WoerterbuchID liest die ID eines zstd-Wörterbuchs.
func WoerterbuchID(w []byte) (uint32, error) {
	if len(w) < 8 || binary.LittleEndian.Uint32(w[:4]) != woerterbuchKennung {
		return 0, errors.New("Datei ist kein zstd-Wörterbuch. Mit „fahrtenschreiber woerterbuch“ neu trainieren.")
	}
	return binary.LittleEndian.Uint32(w[4:8]), nil
}

// LadeWoerterbuecher liest alle *.dict eines Verzeichnisses. Ein fehlendes Verzeichnis ergibt eine leere Liste.
func LadeWoerterbuecher(verzeichnis string) ([][]byte, error) {
	namen, err := filepath.Glob(filepath.Join(verzeichnis, "*.dict"))
	if err != nil {
		return nil, err
	}
	sort.Strings(namen)
	gesehen := map[uint32]bool{}
	var alle [][]byte
	for _, n := range namen {
		w, err := os.ReadFile(n)
		if err != nil {
			return nil, fmt.Errorf("Wörterbuch %s lässt sich nicht lesen: %w", n, err)
		}
		id, err := WoerterbuchID(w)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", n, err)
		}
		if !gesehen[id] {
			gesehen[id] = true
			alle = append(alle, w)
		}
	}
	return alle, nil
}

// LadeAktivesWoerterbuch liest <verzeichnis>/<quelle>.dict. Fehlt die Datei, ist das Ergebnis nil.
func LadeAktivesWoerterbuch(verzeichnis, quelle string) ([]byte, error) {
	w, err := os.ReadFile(filepath.Join(verzeichnis, quelle+".dict"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("Wörterbuch für %s lässt sich nicht lesen: %w", quelle, err)
	}
	if _, err := WoerterbuchID(w); err != nil {
		return nil, fmt.Errorf("%s.dict: %w", quelle, err)
	}
	return w, nil
}

// zstdBlockGrenze ist die größte Blockgröße im zstd-Format (128 KiB).
const zstdBlockGrenze = 128 << 10

// TrainiereWoerterbuch baut aus Proben ein zstd-Wörterbuch. Proben über zstdBlockGrenze werden vorher geteilt: der
// Bauer von klauspost/compress packt jede Probe als einen Block und stürzt bei größeren ab, sobald der Inhalt des
// Wörterbuchs kürzer als sein Fenster ist (Panik in addBlock).
func TrainiereWoerterbuch(proben [][]byte, maxGroesse, stufe int) ([]byte, error) {
	var stuecke [][]byte
	for _, p := range proben {
		for len(p) > zstdBlockGrenze {
			stuecke = append(stuecke, p[:zstdBlockGrenze])
			p = p[zstdBlockGrenze:]
		}
		stuecke = append(stuecke, p)
	}
	w, err := dict.BuildZstdDict(stuecke, dict.Options{
		MaxDictSize: maxGroesse,
		HashBytes:   6,
		ZstdLevel:   encoderStufe(stufe),
	})
	if err != nil {
		return nil, fmt.Errorf("Wörterbuch lässt sich nicht trainieren: %w. Mehr Proben verwenden (einen Tag mit vielen Datensätzen wählen).", err)
	}
	return w, nil
}
