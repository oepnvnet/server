package rohspeicher

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
)

// ErrSchonVerdichtet meldet ein Segment, das bereits nachverdichtet ist.
var ErrSchonVerdichtet = errors.New("Segment ist bereits nachverdichtet")

// Verdichte packt alle Datensätze eines abgeschlossenen Segments mit komp neu. Das Ergebnis
// entsteht in <pfad>.neu, wird Datensatz für Datensatz gegen das Original geprüft und ersetzt
// es erst danach. Bei jedem Fehler und bei Ende von ctx bleibt das Original unverändert. Datensätze laufen Stück für
// Stück durch: Die NeTEx-Datei von OpenStation (rund 300 MB) belegte sonst 1,1 GiB (#28).
func Verdichte(ctx context.Context, pfad string, dek *Dekompressor, komp *Kompressor) (vorher, nachher int64, err error) {
	quelle, err := os.Open(pfad)
	if err != nil {
		return 0, 0, fmt.Errorf("Segment %s lässt sich nicht öffnen: %w", pfad, err)
	}
	defer quelle.Close()
	r := bufio.NewReaderSize(quelle, 1<<20)
	art, err := pruefeKopf(r, pfad)
	if err != nil {
		return 0, 0, err
	}
	if art != kopfLive {
		return 0, 0, ErrSchonVerdichtet
	}
	strom, err := dek.stromLeser()
	if err != nil {
		return 0, 0, err
	}
	defer strom.schliesse()

	neuPfad := pfad + ".neu"
	ziel, err := os.OpenFile(neuPfad, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return 0, 0, fmt.Errorf("Zwischendatei %s lässt sich nicht anlegen: %w. Freien Platz und Rechte prüfen.", neuPfad, err)
	}
	abbruch := func(e error) (int64, int64, error) {
		ziel.Close()
		os.Remove(neuPfad)
		return 0, 0, fmt.Errorf("Nachverdichten von %s abgebrochen, das Segment bleibt unverändert: %w", pfad, e)
	}
	if _, err := ziel.Write(verdichtetKopf); err != nil {
		return abbruch(err)
	}
	for {
		if ctx.Err() != nil {
			return abbruch(ctx.Err())
		}
		rahmen, _, err := leseRahmen(r)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return abbruch(err)
		}
		pos, err := ziel.Seek(0, io.SeekEnd)
		if err != nil {
			return abbruch(err)
		}
		n, err := schreibeRahmenStrom(ziel, komp, func(w io.Writer) error { return strom.nach(w, rahmen) })
		if err != nil {
			return abbruch(err)
		}
		// Je Datensatz bleibt die kleinere Fassung: ist die neue nicht kleiner, kommt der alte Rahmen unverändert.
		if n-8 >= int64(len(rahmen)) {
			if err := ziel.Truncate(pos); err != nil {
				return abbruch(err)
			}
			if _, err := schreibeRahmenStrom(ziel, &Kompressor{}, func(w io.Writer) error { _, e := w.Write(rahmen); return e }); err != nil {
				return abbruch(err)
			}
		}
	}
	if err := ziel.Sync(); err != nil {
		return abbruch(err)
	}
	if err := vergleiche(pfad, neuPfad, strom); err != nil {
		return abbruch(fmt.Errorf("Prüfung fehlgeschlagen: %w", err))
	}
	infoAlt, err := quelle.Stat()
	if err != nil {
		return abbruch(err)
	}
	infoNeu, err := ziel.Stat()
	if err != nil {
		return abbruch(err)
	}
	ziel.Close()
	quelle.Close()
	if err := os.Rename(neuPfad, pfad); err != nil {
		os.Remove(neuPfad)
		return 0, 0, fmt.Errorf("Nachverdichtetes Segment lässt sich nicht an die Stelle von %s setzen: %w. Das Original bleibt unverändert.", pfad, err)
	}
	return infoAlt.Size(), infoNeu.Size(), nil
}

// vergleiche prüft, ob zwei Segmente dieselben Datensätze in derselben Reihenfolge enthalten (Länge und SHA-256 je
// Datensatz).
func vergleiche(a, b string, strom *stromLeser) error {
	oeffne := func(pfad string) (*os.File, *bufio.Reader, error) {
		f, err := os.Open(pfad)
		if err != nil {
			return nil, nil, fmt.Errorf("Segment %s lässt sich nicht öffnen: %w", pfad, err)
		}
		r := bufio.NewReaderSize(f, 1<<20)
		if _, err := pruefeKopf(r, pfad); err != nil {
			f.Close()
			return nil, nil, err
		}
		return f, r, nil
	}
	fa, la, err := oeffne(a)
	if err != nil {
		return err
	}
	defer fa.Close()
	fb, lb, err := oeffne(b)
	if err != nil {
		return err
	}
	defer fb.Close()
	summe := sha256.New()
	naechster := func(r *bufio.Reader) (string, error) {
		rahmen, _, err := leseRahmen(r)
		if err != nil {
			return "", err
		}
		summe.Reset()
		z := &zaehler{w: summe, crc: crc32.New(castagnoli)}
		if err := strom.nach(z, rahmen); err != nil {
			return "", err
		}
		return fmt.Sprintf("%d %x", z.n, summe.Sum(nil)), nil
	}
	for i := 0; ; i++ {
		ra, ea := naechster(la)
		rb, eb := naechster(lb)
		if errors.Is(ea, io.EOF) && errors.Is(eb, io.EOF) {
			return nil
		}
		if ea != nil || eb != nil {
			return fmt.Errorf("Datensatz %d: Original %v, neu %v", i, ea, eb)
		}
		if ra != rb {
			return fmt.Errorf("Datensatz %d weicht ab", i)
		}
	}
}

// SchaetzeErsparnis packt eine Probe aus etwa probe Byte des Segments mit komp neu und liefert den Anteil, den
// Verdichte damit spart (0 bis 1, je Datensatz die kleinere Fassung wie dort). Die Probe besteht aus Datensätzen
// an bis zu probenStellen gleich verteilten Stellen der Datei, so zählen Tag und Nacht gleichermaßen. Ein schon
// nachverdichtetes Segment liefert ErrSchonVerdichtet.
func SchaetzeErsparnis(ctx context.Context, pfad string, dek *Dekompressor, komp *Kompressor, probe int64) (float64, error) {
	f, err := os.Open(pfad)
	if err != nil {
		return 0, fmt.Errorf("Segment %s lässt sich nicht öffnen: %w", pfad, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	r := bufio.NewReaderSize(f, 1<<20)
	art, err := pruefeKopf(r, pfad)
	if err != nil {
		return 0, err
	}
	if art != kopfLive {
		return 0, ErrSchonVerdichtet
	}
	strom, err := dek.stromLeser()
	if err != nil {
		return 0, err
	}
	defer strom.schliesse()
	// Stellen: höchstens probenStellen, bei großen Datensätzen so viele, wie die Probe fasst (nach dem ersten)
	var abstand, jeStelle int64
	pos := int64(len(segmentKopf))
	var stelle, ausStelle, genommen, alt, neu int64
	for genommen < probe {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		rahmen, n, err := leseRahmen(r)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, fmt.Errorf("Probe aus %s: %w", pfad, err)
		}
		beginn := pos
		pos += n
		if beginn < stelle*abstand {
			continue // vor der nächsten Stelle
		}
		if abstand == 0 {
			stellen := min(probenStellen, max(probe/n, 1))
			abstand, jeStelle = max(info.Size()/stellen, 1), max(probe/stellen, 1)
		}
		gepackt := &zaehler{w: io.Discard, crc: crc32.New(castagnoli)}
		w := komp.schreiberFuer(gepackt)
		if err := errors.Join(strom.nach(w, rahmen), w.Close()); err != nil {
			return 0, fmt.Errorf("Probe aus %s: %w", pfad, err)
		}
		alt += int64(len(rahmen))
		neu += min(gepackt.n, int64(len(rahmen)))
		genommen += int64(len(rahmen))
		if ausStelle += int64(len(rahmen)); ausStelle >= jeStelle {
			stelle, ausStelle = beginn/abstand+1, 0
		}
	}
	if alt == 0 {
		return 0, nil
	}
	return float64(alt-neu) / float64(alt), nil
}

// probenStellen: an so vielen gleich verteilten Stellen eines Segments nimmt SchaetzeErsparnis Datensätze.
const probenStellen = 64

// BelasseSegment schließt ein Segment ohne Nachverdichten ab: es bekommt den Kopf eines nachverdichteten Segments
// (gleiches Rahmenformat), die Rahmen bleiben, wie sie beim Aufzeichnen entstanden. Spätere Läufe prüfen es nicht
// noch einmal.
func BelasseSegment(pfad string) error {
	f, err := os.OpenFile(pfad, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("Segment %s lässt sich nicht öffnen: %w", pfad, err)
	}
	defer f.Close()
	art, err := pruefeKopf(f, pfad)
	if err != nil {
		return err
	}
	if art != kopfLive {
		return ErrSchonVerdichtet
	}
	if _, err := f.WriteAt(verdichtetKopf, 0); err != nil {
		return fmt.Errorf("Kopf von %s lässt sich nicht schreiben: %w", pfad, err)
	}
	return f.Sync()
}
