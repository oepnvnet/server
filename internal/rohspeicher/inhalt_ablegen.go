package rohspeicher

import (
	"archive/zip"
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"time"

	"github.com/klauspost/compress/zstd"
)

// InhaltOptionen beschreibt das Umwandeln eines Segments.
type InhaltOptionen struct {
	Wurzel, Quelle string
	Tag            time.Time
	Stufe          int    // zstd-Stufe für Text und Befehle (rohspeicher.nachverdichten_stufe)
	VollstandTage  int    // rohspeicher.inhalt_vollstand_tage
	Arbeit         string // Verzeichnis für Zwischendateien (rohspeicher.inhalt_arbeit_pfad)
	Lesen          InhaltLesen
	Dek            *Dekompressor
	Log            *slog.Logger
}

// plan sagt je Antwort, wie sie abgelegt wird.
type plan struct {
	ok       bool // gültiges ZIP, wird umgewandelt
	sha      [32]byte
	art      inhaltArt
	bezugTag string
	bezugSHA [32]byte
}

// LegeInhaltAb wandelt die ZIP-Antworten eines abgeschlossenen Segments in die inhaltsgleiche Ablage um.
// Das Ergebnis entsteht in <pfad>.neu, wird Datensatz für Datensatz gegen das Original geprüft (jede Datei
// per SHA-256) und ersetzt es erst danach. Bei jedem Fehler bleibt das Original unverändert.
func LegeInhaltAb(o InhaltOptionen) (vorher, nachher int64, err error) {
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.VollstandTage < 1 {
		return 0, 0, errors.New("rohspeicher.inhalt_vollstand_tage muss mindestens 1 sein")
	}
	pfad := SegmentPfad(o.Wurzel, o.Quelle, o.Tag)
	tag := o.Tag.UTC().Format(time.DateOnly)
	if art, err := kopfArtVon(pfad); err != nil {
		return 0, 0, err
	} else if art == kopfInhalt {
		return 0, 0, ErrSchonAbgelegt
	}
	arbeit := filepath.Join(o.Arbeit, o.Quelle+"-"+tag)
	os.RemoveAll(arbeit) // Reste eines abgebrochenen Laufs (halb geschriebene Zwischendateien)
	if err := os.MkdirAll(arbeit, 0o755); err != nil {
		return 0, 0, fmt.Errorf("Arbeitsverzeichnis %s lässt sich nicht anlegen: %w. rohspeicher.inhalt_arbeit_pfad und freien Platz prüfen.", arbeit, err)
	}
	defer os.RemoveAll(arbeit)
	zipPfad := func(sha [32]byte) string { return filepath.Join(arbeit, hex.EncodeToString(sha[:])+".zip") }

	// 1. Fassungen sammeln: SHA-256 je Antwort, jede Fassung einmal als Zwischendatei
	var plaene []plan
	l, err := OeffneSegment(pfad, o.Dek)
	if err != nil {
		return 0, 0, err
	}
	l.ohneHerstellen = true
	if err := l.NurVerweisZiele(); err != nil {
		l.Schliesse()
		return 0, 0, err
	}
	stroeme := map[int]string{}
	for {
		d, err := l.Naechster()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			l.Schliesse()
			return 0, 0, err
		}
		p := plan{}
		if d.Art == ArtAntwort && d.Meta[inhaltMarke] == "" {
			if zr, e := zip.NewReader(bytes.NewReader(d.Inhalt), int64(len(d.Inhalt))); e == nil {
				if _, e := zipKopf(zr); e == nil {
					p.ok, p.sha = true, sha256.Sum256(d.Inhalt)
					if _, e := os.Stat(zipPfad(p.sha)); e != nil {
						if err := os.WriteFile(zipPfad(p.sha), d.Inhalt, 0o644); err != nil {
							l.Schliesse()
							return 0, 0, fmt.Errorf("Zwischendatei lässt sich nicht schreiben: %w. Freien Platz unter rohspeicher.inhalt_arbeit_pfad prüfen.", err)
						}
					}
				}
			}
		}
		stroeme[len(plaene)] = d.Strom
		plaene = append(plaene, p)
	}
	l.Schliesse()

	// 2. Planen: Wiederholung → gleich (erste Fassung im Segment), sonst Abgleich zur nächsten neuen Fassung
	aufl := neuerAufloeser(pfad, o.Dek, o.Lesen)
	gesehen := map[string]map[[32]byte]bool{}
	for i := range plaene {
		p := &plaene[i]
		if !p.ok {
			continue
		}
		s := stroeme[i]
		if gesehen[s] == nil {
			gesehen[s] = map[[32]byte]bool{}
		}
		if gesehen[s][p.sha] {
			p.art, p.bezugTag, p.bezugSHA = inhaltGleich, tag, p.sha
			continue
		}
		gesehen[s][p.sha] = true
	}
	for i := range plaene {
		p := &plaene[i]
		if !p.ok || p.art == inhaltGleich {
			continue
		}
		s := stroeme[i]
		p.art = inhaltVoll
		// nächste neue Fassung im selben Segment
		neu := map[[32]byte]bool{}
		for j := 0; j < i; j++ {
			if plaene[j].ok && stroeme[j] == s {
				neu[plaene[j].sha] = true
			}
		}
		neu[p.sha] = true
		for j := i + 1; j < len(plaene); j++ {
			q := plaene[j]
			if q.ok && stroeme[j] == s {
				if !neu[q.sha] {
					p.art, p.bezugTag, p.bezugSHA = inhaltDelta, tag, q.sha
					break
				}
			}
		}
		if p.art == inhaltDelta || tagNummer(o.Tag)%int64(o.VollstandTage) == 0 {
			continue
		}
		// letzte Fassung des Tages: erste Antwort in einem der folgenden Tage
		for k := 1; k < o.VollstandTage; k++ {
			t := o.Tag.AddDate(0, 0, k).Format(time.DateOnly)
			x, err := aufl.segment(t)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				o.Log.Warn("Folgetag für den Abgleich nicht lesbar; die Fassung wird vollständig abgelegt", "quelle", o.Quelle, "tag", t, "fehler", err)
				break
			}
			sha, ok := x.erste[s]
			if !ok {
				continue
			}
			if _, e := os.Stat(zipPfad(sha)); e != nil {
				b, err := aufl.zipVon(t, s, sha)
				if err != nil {
					o.Log.Warn("Bezugsfassung nicht lesbar; die Fassung wird vollständig abgelegt", "quelle", o.Quelle, "tag", t, "fehler", err)
					break
				}
				if zr, e := zip.NewReader(bytes.NewReader(b), int64(len(b))); e != nil {
					break
				} else if _, e := zipKopf(zr); e != nil {
					break
				}
				if err := os.WriteFile(zipPfad(sha), b, 0o644); err != nil {
					return 0, 0, fmt.Errorf("Zwischendatei lässt sich nicht schreiben: %w. Freien Platz unter rohspeicher.inhalt_arbeit_pfad prüfen.", err)
				}
			}
			p.art, p.bezugTag, p.bezugSHA = inhaltDelta, t, sha
			break
		}
	}

	// 3. Schreiben
	neuPfad := pfad + ".neu"
	if err := schreibeInhalt(o, pfad, neuPfad, plaene, zipPfad); err != nil {
		os.Remove(neuPfad)
		return 0, 0, fmt.Errorf("Inhaltsgleiche Ablage von %s abgebrochen, das Segment bleibt unverändert: %w", pfad, err)
	}
	// 4. Prüfen: jeder Datensatz wie im Original, umgewandelte ZIPs Datei für Datei
	if err := vergleicheInhalt(pfad, neuPfad, tag, o); err != nil {
		os.Remove(neuPfad)
		return 0, 0, fmt.Errorf("Inhaltsgleiche Ablage von %s abgebrochen, das Segment bleibt unverändert. Prüfung fehlgeschlagen: %w", pfad, err)
	}
	infoAlt, err := os.Stat(pfad)
	if err != nil {
		os.Remove(neuPfad)
		return 0, 0, err
	}
	infoNeu, err := os.Stat(neuPfad)
	if err != nil {
		os.Remove(neuPfad)
		return 0, 0, err
	}
	if err := os.Rename(neuPfad, pfad); err != nil {
		os.Remove(neuPfad)
		return 0, 0, fmt.Errorf("Umgewandeltes Segment lässt sich nicht an die Stelle von %s setzen: %w. Das Original bleibt unverändert.", pfad, err)
	}
	return infoAlt.Size(), infoNeu.Size(), nil
}

// zipVon liefert eine Fassung als ZIP (Original oder wiederhergestellt).
func (a *aufloeser) zipVon(tag, strom string, sha [32]byte) ([]byte, error) {
	d, err := a.datensatz(tag, strom, sha)
	if err != nil {
		return nil, err
	}
	if d.Meta[inhaltMarke] == "" {
		return d.Inhalt, nil
	}
	return a.stelleHer(d, map[string]inhaltCache{})
}

func schreibeInhalt(o InhaltOptionen, pfad, neuPfad string, plaene []plan, zipPfad func([32]byte) string) error {
	ziel, err := os.OpenFile(neuPfad, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("Zwischendatei %s lässt sich nicht anlegen: %w. Freien Platz und Rechte prüfen.", neuPfad, err)
	}
	defer ziel.Close()
	if _, err := ziel.Write(inhaltKopfBytes); err != nil {
		return err
	}
	komp, err := NeuerKompressor(o.Stufe, nil)
	if err != nil {
		return err
	}
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(encoderStufe(o.Stufe)), zstd.WithEncoderConcurrency(1),
		zstd.WithWindowSize(o.Lesen.FensterMiB<<20))
	if err != nil {
		return err
	}
	defer enc.Close()
	l, err := OeffneSegment(pfad, o.Dek)
	if err != nil {
		return err
	}
	defer l.Schliesse()
	l.ohneHerstellen = true
	if err := l.NurVerweisZiele(); err != nil {
		return err
	}
	for i := 0; ; i++ {
		d, err := l.Naechster()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if i >= len(plaene) {
			return errors.New("Segment hat sich während der Umwandlung verändert")
		}
		p := plaene[i]
		if !p.ok {
			// unverändert, ohne Verweise auf vorige Datensätze
			if _, err := schreibeRahmenStrom(ziel, komp, func(w io.Writer) error {
				_, _, _, e := kodiereNach(w, d, [][]byte{d.Inhalt}, nil)
				return e
			}); err != nil {
				return err
			}
			continue
		}
		k := &inhaltKopf{Art: p.art, SHA: p.sha, Groesse: uint64(len(d.Inhalt)), BezugTag: p.bezugTag, BezugSHA: p.bezugSHA}
		var b []byte
		if p.art == inhaltGleich {
			b = k.kodiere()
		} else {
			// je Strom ist eine Fassung im Segment nur einmal neu, Wiederholungen sind „gleich“
			if err := kodiereFassung(k, zipPfad(p.sha), zipPfad(p.bezugSHA), enc); err != nil {
				return fmt.Errorf("Fassung von %s um %s: %w", d.Strom, d.Zeit.Format(time.RFC3339), err)
			}
			b = k.kodiere()
		}
		meta := maps.Clone(d.Meta)
		if meta == nil {
			meta = map[string]string{}
		}
		meta[inhaltMarke] = inhaltVersion
		e := Datensatz{Zeit: d.Zeit, Strom: d.Strom, Art: d.Art, Status: d.Status, Meta: meta}
		if _, err := schreibeRahmenStrom(ziel, &Kompressor{}, func(w io.Writer) error {
			_, _, _, e := kodiereNach(w, e, [][]byte{b}, nil)
			return e
		}); err != nil {
			return err
		}
	}
	return ziel.Sync()
}

// kodiereFassung füllt k mit den Dateien des ZIP neuPfad, abgeglichen mit bezugPfad (bei Delta).
func kodiereFassung(k *inhaltKopf, neuPfad, bezugPfad string, enc *zstd.Encoder) error {
	nz, err := zip.OpenReader(neuPfad)
	if err != nil {
		return err
	}
	defer nz.Close()
	k.Kommentar = nz.Comment
	if k.Dateien, err = zipKopf(&nz.Reader); err != nil {
		return err
	}
	var bz *zip.ReadCloser
	if k.Art == inhaltDelta {
		if bz, err = zip.OpenReader(bezugPfad); err != nil {
			return err
		}
		defer bz.Close()
	}
	for i, f := range nz.File {
		var index *zeilenIndex
		if bz != nil {
			for _, g := range bz.File {
				if g.Name == f.Name {
					rc, err := g.Open()
					if err != nil {
						return err
					}
					index, err = baueZeilenIndex(neueZeilen(rc))
					rc.Close()
					if err != nil {
						return err
					}
					break
				}
			}
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		d := &k.Dateien[i]
		d.Form, d.Befehle, d.Text, d.SHA, err = kodiereDatei(index, neueZeilen(rc), enc)
		if e := rc.Close(); err == nil && e != nil {
			err = fmt.Errorf("%s ist im Original beschädigt: %w", f.Name, e)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", f.Name, err)
		}
	}
	return nil
}

// vergleicheInhalt prüft das umgewandelte Segment gegen das Original: gleiche Datensätze in gleicher
// Reihenfolge; ein umgewandeltes ZIP muss dieselben Dateien mit gleichem Inhalt und gleichen Angaben tragen.
func vergleicheInhalt(pfad, neuPfad, tag string, o InhaltOptionen) error {
	la, err := OeffneSegment(pfad, o.Dek)
	if err != nil {
		return err
	}
	defer la.Schliesse()
	la.ohneHerstellen = true
	if err := la.NurVerweisZiele(); err != nil {
		return err
	}
	lb, err := OeffneSegment(neuPfad, o.Dek)
	if err != nil {
		return err
	}
	defer lb.Schliesse()
	lb.SetzeInhaltLesen(o.Lesen)
	lb.aufl = neuerAufloeser(pfad, o.Dek, o.Lesen)
	lb.aufl.ersatz[tag] = neuPfad
	for i := 0; ; i++ {
		a, ea := la.Naechster()
		b, eb := lb.Naechster()
		if errors.Is(ea, io.EOF) && errors.Is(eb, io.EOF) {
			return nil
		}
		if ea != nil || eb != nil {
			return fmt.Errorf("Datensatz %d: Original %v, neu %v", i, ea, eb)
		}
		if !a.Zeit.Equal(b.Zeit) || a.Strom != b.Strom || a.Art != b.Art || a.Status != b.Status || !maps.Equal(a.Meta, b.Meta) {
			return fmt.Errorf("Datensatz %d: Kopfdaten weichen ab", i)
		}
		if bytes.Equal(a.Inhalt, b.Inhalt) {
			continue
		}
		if err := gleicheZipInhalte(a.Inhalt, b.Inhalt); err != nil {
			return fmt.Errorf("Datensatz %d (%s): %w", i, a.Strom, err)
		}
	}
}

// gleicheZipInhalte vergleicht zwei ZIPs Datei für Datei: Namen, Reihenfolge, Angaben und Inhalt.
func gleicheZipInhalte(a, b []byte) error {
	za, err := zip.NewReader(bytes.NewReader(a), int64(len(a)))
	if err != nil {
		return err
	}
	zb, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return fmt.Errorf("wiederhergestelltes ZIP nicht lesbar: %w", err)
	}
	if len(za.File) != len(zb.File) || za.Comment != zb.Comment {
		return errors.New("Zahl der Dateien oder Kommentar weicht ab")
	}
	for i, fa := range za.File {
		fb := zb.File[i]
		switch {
		case fa.Name != fb.Name:
			return fmt.Errorf("Datei %d heißt %q statt %q", i, fb.Name, fa.Name)
		case fa.Comment != fb.Comment:
			return fmt.Errorf("Kommentar zu %s weicht ab", fa.Name)
		case !fa.Modified.Equal(fb.Modified):
			return fmt.Errorf("Zeitstempel von %s: %s statt %s", fa.Name, fb.Modified.Format(time.RFC3339Nano), fa.Modified.Format(time.RFC3339Nano))
		case fa.ExternalAttrs != fb.ExternalAttrs:
			return fmt.Errorf("Attribute von %s: %#x statt %#x", fa.Name, fb.ExternalAttrs, fa.ExternalAttrs)
		case fa.CRC32 != fb.CRC32 || fa.UncompressedSize64 != fb.UncompressedSize64:
			return fmt.Errorf("Prüfsumme oder Größe von %s weicht ab (%d statt %d Byte)", fa.Name, fb.UncompressedSize64, fa.UncompressedSize64)
		}
		sa, err := shaDatei(fa)
		if err != nil {
			return err
		}
		sb, err := shaDatei(fb)
		if err != nil {
			return err
		}
		if sa != sb {
			return fmt.Errorf("Inhalt von %s weicht ab", fa.Name)
		}
	}
	return nil
}

func shaDatei(f *zip.File) (s [32]byte, err error) {
	rc, err := f.Open()
	if err != nil {
		return s, err
	}
	defer rc.Close()
	h := sha256.New()
	if _, err := io.Copy(h, bufio.NewReaderSize(rc, 1<<20)); err != nil {
		return s, err
	}
	copy(s[:], h.Sum(nil))
	return s, nil
}
