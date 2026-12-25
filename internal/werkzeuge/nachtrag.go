package werkzeuge

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/oepnvnet/server/internal/abruf"
	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/quellen"
	"github.com/oepnvnet/server/internal/rohspeicher"
)

// NachtragEndung ist die Endung des Ordners im Rohspeicher, in den ein Nachtrag schreibt (wie im Verarbeiter).
const NachtragEndung = ".nachtrag"

// NachtragOptionen steuert einen Nachtrag.
type NachtragOptionen struct {
	Quelle   string
	Von, Bis time.Time     // Tage, beide eingeschlossen
	Pause    time.Duration // Abstand zwischen zwei Abrufen; 0: aus max_pro_minute der Quelle, mindestens 1 s
	Getenv   func(string) string
	Log      *slog.Logger
	Holer    quellen.Holer // nil: HTTP mit abruf.nutzeragent
	Jetzt    func() time.Time
	Schlafe  func(ctx context.Context, d time.Duration) error
}

// Nachtrag holt die Geschichte einer Quelle einmalig, nacheinander und mit Pause, und legt jede Antwort unter
// <rohspeicher.pfad>/<quelle>.nachtrag ab. Der Sammler schreibt dort nie; der Verarbeiter liest den Ordner wie eine
// eigene Quelle mit dem Parser der Quelle. Ein zweiter Lauf überspringt Ströme, die schon eine Antwort haben, und setzt
// so einen abgebrochenen Lauf fort; Ströme ohne Zeit im Namen (alles außer Art zeitreihe, etwa die DWD-Dateien
// „recent“) holt er wieder, wenn ihre Antwort vor dem Tag nach -bis abgerufen wurde, damit ein späterer Nachtrag die
// Tage bis zum Einschalten nachholt. Antwortet der Anbieter mit 429, wartet der Nachtrag (Retry-After, sonst
// schutzschalter_pause) und versucht denselben Abruf erneut.
func Nachtrag(ctx context.Context, aus io.Writer, e einstellungen.Einstellungen, o NachtragOptionen) error {
	qe, ok := e.Quellen[o.Quelle]
	if !ok {
		return fmt.Errorf("Quelle %q ist unbekannt. Namen aus der Konfiguration verwenden (Befehl einstellungen).", o.Quelle)
	}
	if o.Bis.Before(o.Von) {
		return fmt.Errorf("-bis (%s) liegt vor -von (%s).", o.Bis.Format(time.DateOnly), o.Von.Format(time.DateOnly))
	}
	if o.Jetzt == nil {
		o.Jetzt = func() time.Time { return time.Now().UTC() }
	}
	if o.Schlafe == nil {
		o.Schlafe = schlafe
	}
	if o.Log == nil {
		o.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if o.Pause <= 0 {
		o.Pause = time.Second
		if qe.MaxProMinute > 0 {
			o.Pause = max(time.Minute/time.Duration(qe.MaxProMinute), time.Second)
		}
	}
	h := o.Holer
	if h == nil {
		h = abruf.NeuerClient(e.Abruf.Zeitlimit.D(), e.Abruf.MaxAntwortGroesse, e.Abruf.Nutzeragent, abruf.ZugaengeAusUmgebung(o.Getenv))
	}
	q, err := quellen.Baue(o.Quelle, qe, h)
	if err != nil {
		return err
	}
	var anfragen []abruf.Anfrage
	if n, ok := q.(quellen.Nachtrag); ok {
		anfragen, err = n.NachtragAnfragen(ctx, o.Von, o.Bis, o.Jetzt())
	} else {
		anfragen, err = q.Anfragen(ctx, o.Jetzt())
	}
	if err != nil {
		return err
	}

	ordner := o.Quelle + NachtragEndung
	if err := os.MkdirAll(filepath.Join(e.Rohspeicher.Pfad, ordner), 0o755); err != nil {
		return fmt.Errorf("Ordner für den Nachtrag lässt sich nicht anlegen: %w. Rechte von rohspeicher.pfad prüfen.", err)
	}
	sperre := filepath.Join(e.Rohspeicher.Pfad, ordner, "nachtrag.sperre")
	f, err := os.OpenFile(sperre, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("Ein Nachtrag für %s läuft schon (%s). Ist keiner mehr aktiv, die Datei löschen.", o.Quelle, sperre)
	}
	f.Close()
	defer os.Remove(sperre)

	if len(anfragen) == 0 {
		return fmt.Errorf("%s nennt für %s bis %s nichts zum Abrufen. Zeitraum und Verzeichnis des Anbieters prüfen.", o.Quelle, o.Von.Format(time.DateOnly), o.Bis.Format(time.DateOnly))
	}

	fertig, err := nachtragStroeme(e.Rohspeicher, ordner)
	if err != nil {
		return err
	}
	stufe := e.Rohspeicher.ZstdStufe
	if qe.Kompression == "keine" && qe.NachtragKuerzen == "" {
		stufe = 0
	}
	komp, err := rohspeicher.NeuerKompressor(stufe, nil)
	if err != nil {
		return err
	}
	sch, err := rohspeicher.NeuerSchreiber(rohspeicher.SchreiberOptionen{Wurzel: e.Rohspeicher.Pfad, Quelle: ordner, Zerlegung: qe.Zerlegung,
		VollstandAbstand: e.Rohspeicher.VollstandAbstand.D(), Kompressor: komp, Log: o.Log})
	if err != nil {
		return err
	}
	defer sch.Schliesse()

	grenze := o.Bis.AddDate(0, 0, 1)
	erledigt := func(strom string) bool {
		t, ok := fertig[strom]
		return ok && (qe.Art == "zeitreihe" || !t.Before(grenze))
	}
	offen := 0
	for _, a := range anfragen {
		if !erledigt(a.Strom) {
			offen++
		}
	}
	fmt.Fprintf(aus, "Nachtrag %s: %d Abrufe, %d schon vorhanden, Pause %s, Ziel %s\n", o.Quelle, len(anfragen), len(anfragen)-offen, o.Pause, filepath.Join(e.Rohspeicher.Pfad, ordner))
	var n, fehler int
	var bytesRoh, bytesGespeichert int64
	for _, a := range anfragen {
		if erledigt(a.Strom) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		erg, f := nachtragHole(ctx, h, qe, o, a)
		jetzt := o.Jetzt()
		n++
		if f != nil {
			if f.Art == abruf.FehlerAbgelehnt {
				return fmt.Errorf("Nachtrag %s abgebrochen: %s", o.Quelle, f.Meldung)
			}
			fehler++
			o.Log.Warn("Abruf im Nachtrag fehlgeschlagen", "quelle", o.Quelle, "url", a.URL, "fehler", f.Meldung)
			if _, err := sch.Schreibe(rohspeicher.Datensatz{Zeit: jetzt, Strom: a.Strom, Art: rohspeicher.ArtFehler, Status: f.Status,
				Meta: map[string]string{"url": a.URL, "fehler": f.Meldung, "nachtrag": "1"}, Inhalt: f.Inhalt}); err != nil {
				return err
			}
		} else {
			meta := map[string]string{"nachtrag": "1"}
			for k, v := range erg.Meta {
				meta[k] = v
			}
			inhalt := erg.Inhalt
			if qe.NachtragKuerzen == "csv" && bytes.HasPrefix(inhalt, []byte("PK")) {
				k, err := KuerzeCSV(inhalt, o.Von, qe.NachtragDatumsspalte, qe.NachtragDatei)
				if err != nil {
					return fmt.Errorf("Antwort von %s lässt sich nicht kürzen: %w", a.URL, err)
				}
				inhalt = k
				meta["gekuerzt_ab"] = o.Von.Format(time.DateOnly)
				meta["content-type"] = "text/csv"
			}
			st, err := sch.Schreibe(rohspeicher.Datensatz{Zeit: jetzt, Strom: a.Strom, Art: rohspeicher.ArtAntwort, Status: erg.Status, Meta: meta, Inhalt: inhalt})
			if err != nil {
				return err
			}
			bytesRoh += int64(len(erg.Inhalt))
			bytesGespeichert += int64(st.GespeichertBytes)
		}
		if n%100 == 0 || n == offen {
			fmt.Fprintf(aus, "%d von %d, %d Fehler, %.1f MB geladen, %.1f MB abgelegt\n", n, offen, fehler, float64(bytesRoh)/1e6, float64(bytesGespeichert)/1e6)
		}
		if n < offen {
			if err := o.Schlafe(ctx, o.Pause); err != nil {
				return err
			}
		}
	}
	fmt.Fprintf(aus, "Nachtrag %s fertig: %d Abrufe, %d Fehler, %.1f MB geladen, %.1f MB abgelegt. Der Verarbeiter liest den Ordner %s beim nächsten Durchgang.\n",
		o.Quelle, n, fehler, float64(bytesRoh)/1e6, float64(bytesGespeichert)/1e6, ordner)
	if fehler > 0 {
		return fmt.Errorf("%d von %d Abrufen für %s sind fehlgeschlagen. Erneut aufrufen holt nur diese; bleiben es dieselben, hat der Anbieter sie nicht (Adressen im Protokoll).", fehler, n, o.Quelle)
	}
	return nil
}

// nachtragHole ruft a ab: wiederholbare Fehler bis quellen.<name>.wiederholungen mit wachsender Pause, eine
// Abrufgrenze (429) nach der verlangten Wartezeit beliebig oft.
func nachtragHole(ctx context.Context, h quellen.Holer, qe einstellungen.Quelle, o NachtragOptionen, a abruf.Anfrage) (abruf.Ergebnis, *abruf.Fehler) {
	a.MaxGroesse = qe.MaxAntwortGroesse
	versuch := 0
	for {
		erg, err := h.Hole(ctx, a)
		if err == nil {
			return erg, nil
		}
		var f *abruf.Fehler
		if !errors.As(err, &f) {
			f = &abruf.Fehler{Art: abruf.FehlerNetz, Meldung: err.Error()}
		}
		warte := time.Duration(0)
		switch {
		case f.Art == abruf.FehlerKontingent:
			warte = f.WiederholenNach
			if warte <= 0 {
				warte = qe.SchutzschalterPause.D()
			}
			o.Log.Warn("Abrufgrenze im Nachtrag, Pause", "quelle", o.Quelle, "sekunden", int(warte.Seconds()))
		case f.Wiederholbar() && versuch < qe.Wiederholungen:
			warte = min(qe.WiederholungsPause.D()<<versuch, qe.SchutzschalterPause.D())
			versuch++
		default:
			return abruf.Ergebnis{}, f
		}
		if o.Schlafe(ctx, warte) != nil {
			return abruf.Ergebnis{}, f
		}
	}
}

// nachtragStroeme liefert die Ströme, für die der Ordner schon eine Antwort hat, mit dem Abruf der neuesten.
func nachtragStroeme(e einstellungen.Rohspeicher, ordner string) (map[string]time.Time, error) {
	fertig := map[string]time.Time{}
	pfade, _ := filepath.Glob(filepath.Join(e.Pfad, ordner, "*", "*.seg"))
	sort.Strings(pfade)
	if len(pfade) == 0 {
		return fertig, nil
	}
	dek, err := dekompressor(e)
	if err != nil {
		return nil, err
	}
	for _, p := range pfade {
		l, err := rohspeicher.OeffneSegment(p, dek)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		l.NurKopf()
		for {
			d, err := l.Naechster()
			if err != nil {
				break // Ende oder abgeschnittener letzter Datensatz eines abgebrochenen Laufs
			}
			if d.Art == rohspeicher.ArtAntwort || d.Art == rohspeicher.ArtUnveraendert {
				if d.Zeit.After(fertig[d.Strom]) {
					fertig[d.Strom] = d.Zeit
				}
			}
		}
		l.Schliesse()
	}
	return fertig, nil
}

// KuerzeCSV entpackt aus einem ZIP die Dateien, deren Name mit datei beginnt (leer: alle), und behält von jeder die
// Kopfzeile und die Zeilen, deren Spalte spalte (Semikolon, ab 0) mit einem Datum JJJJMMTT… ab von beginnt.
func KuerzeCSV(inhalt []byte, von time.Time, spalte int, datei string) ([]byte, error) {
	z, err := zip.NewReader(bytes.NewReader(inhalt), int64(len(inhalt)))
	if err != nil {
		return nil, err
	}
	grenze := von.Format("20060102")
	var aus bytes.Buffer
	for _, f := range z.File {
		if !strings.HasPrefix(filepath.Base(f.Name), datei) {
			continue
		}
		r, err := f.Open()
		if err != nil {
			return nil, err
		}
		s := bufio.NewScanner(r)
		s.Buffer(make([]byte, 64<<10), 1<<20)
		erste := true
		for s.Scan() {
			zeile := s.Text()
			if erste {
				aus.WriteString(zeile + "\n")
				erste = false
				continue
			}
			teile := strings.Split(zeile, ";")
			if spalte < len(teile) && strings.TrimSpace(teile[spalte]) >= grenze {
				aus.WriteString(zeile + "\n")
			}
		}
		r.Close()
		if err := s.Err(); err != nil {
			return nil, err
		}
	}
	return aus.Bytes(), nil
}

func schlafe(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
