package verarbeitung

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// startsOhneFortschritt: ab so vielen Starts ohne gesicherten Stand dazwischen meldet /health eine Schleife.
const startsOhneFortschritt = 3

// neustarts zählt in verarbeiter.gedaechtnis_pfad die Starts seit dem letzten gesicherten Stand. Am 19.12.2026 beendete
// der Kernel den Verarbeiter des zweiten Stapels 857-mal jeweils rund 30 s nach dem Start, und jeder frisch gestartete
// meldete gesund, obwohl 4,5 Stunden lang nichts geschrieben wurde. Ein Prozess allein sieht das nicht; die Datei
// überdauert den Neustart.
type neustarts struct {
	mu    sync.Mutex
	datei string
	n     int       // Starts seit dem letzten Fortschritt, dieser eingeschlossen
	seit  time.Time // der erste dieser Starts
	log   *slog.Logger
}

type neustartDatei struct {
	Starts int       `json:"starts_ohne_fortschritt"`
	Seit   time.Time `json:"seit"`
}

// merkeStart liest die Datei, zählt diesen Start dazu und schreibt sie zurück. Ohne Ordner zählt nichts.
func merkeStart(ordner string, jetzt time.Time, log *slog.Logger) *neustarts {
	n := &neustarts{log: log}
	if ordner == "" {
		return n
	}
	n.datei = filepath.Join(ordner, "neustarts.json")
	var d neustartDatei
	if b, err := os.ReadFile(n.datei); err == nil {
		if json.Unmarshal(b, &d) != nil {
			d = neustartDatei{}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		log.Warn("Zähler der Neustarts nicht lesbar", "datei", n.datei, "fehler", err)
	}
	if d.Starts == 0 {
		d.Seit = jetzt
	}
	d.Starts++
	n.n, n.seit = d.Starts, d.Seit
	n.schreibe(d)
	if n.n >= startsOhneFortschritt {
		log.Error("Verarbeiter startet wiederholt, ohne einen Stand zu sichern", "starts", n.n, "seit", n.seit)
	}
	return n
}

func (n *neustarts) schreibe(d neustartDatei) {
	b, _ := json.Marshal(d)
	tmp := n.datei + ".neu"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		n.log.Warn("Zähler der Neustarts nicht geschrieben", "datei", n.datei, "fehler", err)
		return
	}
	if err := os.Rename(tmp, n.datei); err != nil {
		n.log.Warn("Zähler der Neustarts nicht geschrieben", "datei", n.datei, "fehler", err)
	}
}

// fortschritt setzt den Zähler zurück, sobald eine Quelle einen Stand gesichert hat.
func (n *neustarts) fortschritt(time.Time) {
	if n == nil || n.datei == "" {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.n == 0 {
		return
	}
	n.n = 0
	n.schreibe(neustartDatei{})
}

// problem beschreibt die Schleife aus Starts ohne Fortschritt; leer, wenn es keine gibt.
func (n *neustarts) problem() string {
	if n == nil {
		return ""
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.n < startsOhneFortschritt {
		return ""
	}
	return fmt.Sprintf("verarbeiter: %d Starts seit %s, ohne dass eine Quelle einen Stand gesichert hat (Absturz, Speicher?)",
		n.n, n.seit.UTC().Format(time.RFC3339))
}

// probleme liefert, was /health als gestört meldet: Fehler einer Quelle, eine Quelle, die bei Rückstand seit
// verarbeiter.ohne_fortschritt keinen Stand gesichert hat, und Starts ohne Fortschritt.
func (v *Verarbeiter) probleme(jetzt time.Time) []string {
	st := v.Staende()
	namen := make([]string, 0, len(st))
	for n := range st {
		namen = append(namen, n)
	}
	sort.Strings(namen)
	var p []string
	if s := v.starts.problem(); s != "" {
		p = append(p, s)
	}
	grenze := v.e.Verarbeiter.OhneFortschritt.D()
	for _, n := range namen {
		s := st[n]
		if s.Fehler != "" {
			p = append(p, n+": "+s.Fehler)
		}
		seit := s.Fortschritt
		if seit.Before(v.start) {
			seit = v.start
		}
		if s.Rueckstand > 0 && grenze > 0 && jetzt.Sub(seit) > grenze {
			p = append(p, fmt.Sprintf("%s: seit %s kein Stand gesichert, obwohl Daten warten", n, seit.UTC().Format(time.RFC3339)))
		}
	}
	return p
}
