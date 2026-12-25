// Package waechter verschickt Meldungen über Störungen des Stapels (Befehl waechter, Dienst waechter in deploy/zweit).
//
// Was eine Störung ist, entscheidet allein Prometheus (deploy/monitoring/prometheus/regeln.yml): Jede Regel mit dem Label
// mail="ja" trägt Betreff, Beschreibung und Abhilfe. Der Wächter führt Buch: eine Meldung, wenn etwas beginnt, eine, wenn
// es vorbei ist, dazwischen keine. Während eines Ausrollens oder einer angekündigten Wartung meldet er nichts. Selbst prüft
// er nur, ob Prometheus antwortet und seine Regeln auswertet.
package waechter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

// Melder verschickt eine Meldung (status.Melder erfüllt das).
type Melder interface {
	Melde(ctx context.Context, titel, text string, dringend bool) error
}

const (
	standDatei = "stand.json"
	pauseDatei = "pause" // Ende einer angekündigten Wartung, RFC 3339 (deploy/zweit/meldungen.sh pause)
	// längste angekündigte Wartung; ein vergessener Eintrag hält die Meldungen nicht für immer an
	pauseHoechstens = 24 * time.Hour
	mailLabel       = "mail"
	artEreignis     = "ereignis" // Label art: etwas geschah (Neustart), statt anzudauern
	eigenePrefix    = "waechter:"
	// Ein Neustart, der so kurz nach dem Ende einer Pause auffällt, gehört noch zu ihr (Abstände von cAdvisor und Prometheus)
	ereignisVerzug = 2 * time.Minute
	// Ein einzelner Neustart verschwindet nach 15 Minuten aus der Regel. Steht er so lange nach einer Pause noch da, startet
	// der Dienst immer wieder: dann doch melden
	stummHoechstens = 30 * time.Minute
)

// Befund ist eine Störung, wie sie jetzt aussieht.
type Befund struct {
	Betreff  string    `json:"betreff"`
	Was      string    `json:"was"`
	Tun      string    `json:"tun"`
	Seit     time.Time `json:"seit"`
	Dringend bool      `json:"dringend"`
	Ereignis bool      `json:"ereignis"`
}

// Vorfall ist ein Befund von der ersten Feststellung bis zur Entwarnung.
type Vorfall struct {
	Befund
	Gemeldet bool      `json:"gemeldet"`  // die erste Meldung ist verschickt
	Stumm    bool      `json:"stumm"`     // gehört zu einem Ausrollen oder einer Wartung: keine Meldung, keine Entwarnung
	Vorbei   time.Time `json:"vorbei"`    // seit wann der Befund fehlt; Nullzeit: er besteht
	Behoben  bool      `json:"entwarnen"` // lange genug vorbei, die Entwarnung steht aus
}

// Stand überlebt einen Neustart des Wächters (Datei stand.json).
type Stand struct {
	Offen map[string]*Vorfall `json:"offen"`
	// Pause: der Grund, solange nichts gemeldet wird; PauseEnde: wann das zuletzt so war
	Pause     string    `json:"pause"`
	PauseEnde time.Time `json:"pause_ende"`
	// UmbauSeit: seit wann die Sperre eines Ausrollens gehalten wird
	UmbauSeit time.Time `json:"umbau_seit"`
	// BlindSeit: seit wann Prometheus nicht antwortet oder seine Regeln nicht auswertet
	BlindSeit time.Time `json:"blind_seit"`
	Blind     string    `json:"blind"`
	Lauf      time.Time `json:"lauf"`   // letzter Durchgang
	Regeln    int       `json:"regeln"` // Regeln mit mail="ja" beim letzten gelungenen Durchgang
}

// Waechter prüft in festen Abständen und meldet Wechsel.
type Waechter struct {
	E      einstellungen.Waechter
	Zone   *time.Location
	Melder Melder
	HTTP   *http.Client
	Log    *slog.Logger

	jetzt     func() time.Time
	laufzeit  func() (time.Duration, error) // Zeit seit dem Start der VM
	umbau     func() (bool, error)          // läuft gerade ein Ausrollen?
	stand     *Stand
	letztePau string
}

// Neu baut den Wächter und liest den Stand des vorigen Laufs.
func Neu(e einstellungen.Waechter, zone *time.Location, m Melder, log *slog.Logger) *Waechter {
	w := &Waechter{E: e, Zone: zone, Melder: m, HTTP: &http.Client{Timeout: 20 * time.Second}, Log: log, jetzt: time.Now, laufzeit: laufzeitVM}
	w.umbau = func() (bool, error) { return gesperrt(e.UmbauSperre) }
	return w
}

// Lauf prüft im Abstand waechter.takt, bis ctx endet.
func (w *Waechter) Lauf(ctx context.Context) {
	w.Log.Info("Wächter läuft", "prometheus", w.E.Prometheus, "takt", w.E.Takt.D().String())
	t := time.NewTicker(w.E.Takt.D())
	defer t.Stop()
	for {
		w.Durchgang(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Durchgang sieht einmal nach und verschickt, was sich geändert hat.
func (w *Waechter) Durchgang(ctx context.Context) {
	if w.stand == nil {
		w.stand = w.lade()
	}
	st, jetzt := w.stand, w.jetzt()
	defer func() { st.Lauf = jetzt; w.sichere() }()

	grund, stumm := w.pause(jetzt)
	if stumm {
		st.PauseEnde = jetzt // Neustarts bis hierher gehören dazu
	}
	if grund == "" && jetzt.Sub(st.PauseEnde) < w.E.Nachlauf.D() {
		grund = "kurz nach einem Ausrollen oder einer Wartung"
	}
	st.Pause = grund
	if grund != w.letztePau {
		w.Log.Info("Meldungen", "pause", grund)
		w.letztePau = grund
	}
	if grund != "" {
		st.BlindSeit, st.Blind = time.Time{}, ""
		return
	}

	befunde, regeln, err := w.frage(ctx)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		if st.BlindSeit.IsZero() {
			st.BlindSeit = jetzt
		}
		st.Blind = err.Error()
		w.Log.Warn("Prometheus gibt keine Auskunft über Störungen", "fehler", err)
	} else {
		st.BlindSeit, st.Blind, st.Regeln = time.Time{}, "", regeln
	}
	eigene := w.eigeneBefunde(jetzt)
	w.gleicheAb(befunde, err == nil, false, jetzt)
	w.gleicheAb(eigene, true, true, jetzt)
	w.verschicke(ctx, jetzt)
}

// pause nennt den Grund, aus dem gerade nichts gemeldet wird, oder "". stumm: Neustarts in dieser Zeit sind gewollt (nicht
// nach einem Neustart der VM: der kann ungewollt sein).
func (w *Waechter) pause(jetzt time.Time) (grund string, stumm bool) {
	if bis, ok := w.wartungBis(); ok && jetzt.Before(bis) {
		return "Wartung bis " + bis.In(w.Zone).Format("02.01. 15:04"), true
	}
	laeuft, err := w.umbau()
	if err != nil {
		w.Log.Warn("Sperre des Ausrollens lässt sich nicht prüfen, es wird gemeldet", "fehler", err)
	}
	if !laeuft {
		w.stand.UmbauSeit = time.Time{}
	} else {
		if w.stand.UmbauSeit.IsZero() {
			w.stand.UmbauSeit = jetzt
		}
		if jetzt.Sub(w.stand.UmbauSeit) < w.E.UmbauHoechstens.D() {
			return "Ausrollen läuft", true
		}
	}
	if seit, err := w.laufzeit(); err == nil && seit < w.E.Nachlauf.D() {
		return "die VM startete gerade", false
	}
	return "", false
}

// wartungBis liest das Ende der angekündigten Wartung. Eine unlesbare Datei gilt zwei Stunden.
func (w *Waechter) wartungBis() (time.Time, bool) {
	pfad := filepath.Join(w.E.Ordner, pauseDatei)
	i, err := os.Stat(pfad)
	if err != nil {
		return time.Time{}, false
	}
	b, err := os.ReadFile(pfad)
	bis, err2 := time.Parse(time.RFC3339, strings.TrimSpace(string(b)))
	if err != nil || err2 != nil {
		return i.ModTime().Add(2 * time.Hour), true
	}
	if spaetestens := i.ModTime().Add(pauseHoechstens); bis.After(spaetestens) {
		return spaetestens, true
	}
	return bis, true
}

func (w *Waechter) eigeneBefunde(jetzt time.Time) map[string]Befund {
	aus := map[string]Befund{}
	st := w.stand
	if !st.BlindSeit.IsZero() && jetzt.Sub(st.BlindSeit) >= w.E.PrometheusFehltNach.D() {
		aus[eigenePrefix+"blind"] = Befund{Betreff: "Überwachung ist blind", Seit: st.BlindSeit, Dringend: true,
			Was: "Prometheus sagt nicht mehr, ob etwas gestört ist. Bis das behoben ist, bleibt jede andere Störung unbemerkt. Grund: " + st.Blind + ".",
			Tun: "Auf dem Server: sudo docker ps -a --filter name=oepnv-monitoring und sudo docker logs --tail 50 oepnv-monitoring-prometheus-1. " +
				"Läuft er nicht: cd /opt/oepnv-monitoring && sudo docker compose up -d. Fehlen Regeln: vom Rechner mit dem Repo bash deploy/monitoring/ausrollen.sh."}
	}
	if !st.UmbauSeit.IsZero() && jetzt.Sub(st.UmbauSeit) >= w.E.UmbauHoechstens.D() {
		aus[eigenePrefix+"umbau"] = Befund{Betreff: "Ein Ausrollen wird nicht fertig", Seit: st.UmbauSeit,
			Was: "Seit " + dauerWort(jetzt.Sub(st.UmbauSeit)) + " hält ein Skript die Sperre des Ausrollens. Meldungen gibt es ab jetzt trotzdem wieder.",
			Tun: "Auf dem Server: pgrep -af 'ausrollen|zurueck|neuaufbau|uebernehmen' zeigt das Skript. Hängt es, beenden und erneut aufrufen; ausrollen.sh setzt dort fort."}
	}
	return aus
}

// gleicheAb trägt die Befunde in den Stand ein. vollstaendig: Ein Vorfall, der in befunde fehlt, ist vorbei; ohne Antwort
// von Prometheus bleibt offen, was offen war. eigene: nur die Vorfälle, die der Wächter selbst feststellt, sonst alle übrigen.
func (w *Waechter) gleicheAb(befunde map[string]Befund, vollstaendig, eigene bool, jetzt time.Time) {
	st := w.stand
	for k, b := range befunde {
		v := st.Offen[k]
		if v == nil {
			st.Offen[k] = &Vorfall{Befund: b, Stumm: b.Ereignis && !b.Seit.After(st.PauseEnde.Add(ereignisVerzug))}
			w.Log.Warn("Störung", "was", b.Betreff, "stumm", st.Offen[k].Stumm)
			continue
		}
		if v.Behoben { // kam wieder, bevor die Entwarnung hinausging
			v.Behoben = false
		}
		if v.Stumm && jetzt.Sub(st.PauseEnde) > w.E.Nachlauf.D()+stummHoechstens {
			v.Stumm = false
		}
		b.Seit = v.Seit
		v.Befund, v.Vorbei = b, time.Time{}
	}
	if !vollstaendig {
		return
	}
	for k, v := range st.Offen {
		if _, ok := befunde[k]; ok || strings.HasPrefix(k, eigenePrefix) != eigene {
			continue
		}
		if v.Vorbei.IsZero() {
			v.Vorbei = jetzt
		}
		if jetzt.Sub(v.Vorbei) < w.E.EntwarnungNach.D() {
			continue
		}
		if v.Stumm {
			delete(st.Offen, k)
			continue
		}
		v.Behoben = true
	}
}

// verschicke schickt höchstens zwei Meldungen: alles Neue in einer, alle Entwarnungen in einer. Misslingt der Versand, kommt
// sie beim nächsten Durchgang wieder an die Reihe; eine Störung, die in der Zwischenzeit endet, steht dann in der Entwarnung.
func (w *Waechter) verschicke(ctx context.Context, jetzt time.Time) {
	st := w.stand
	var neu, vorbei []string
	for k, v := range st.Offen {
		switch {
		case v.Behoben:
			vorbei = append(vorbei, k)
		case !v.Gemeldet && !v.Stumm && v.Vorbei.IsZero():
			neu = append(neu, k)
		}
	}
	ordne := func(l []string) {
		sort.Slice(l, func(i, j int) bool {
			a, b := st.Offen[l[i]], st.Offen[l[j]]
			if a.Dringend != b.Dringend {
				return a.Dringend
			}
			return l[i] < l[j]
		})
	}
	ordne(neu)
	ordne(vorbei)
	if len(neu) > 0 {
		var t strings.Builder
		for i, k := range neu {
			v := st.Offen[k]
			if i > 0 {
				t.WriteString("\n----\n\n")
			}
			wann := "Seit"
			if v.Ereignis {
				wann = "Bemerkt am"
			}
			fmt.Fprintf(&t, "%s\n%s %s Uhr.\n\n%s\n\nWas tun: %s\n", v.Betreff, wann, w.uhr(v.Seit), v.Was, v.Tun)
		}
		t.WriteString("\nSobald es vorbei ist, kommt eine Entwarnung, bis dahin keine weitere Mail dazu.\n")
		if w.melde(ctx, w.titel("", neu), t.String(), st.Offen[neu[0]].Dringend) {
			for _, k := range neu {
				st.Offen[k].Gemeldet = true
			}
			w.sichere() // vor allem anderen: Ein Abbruch danach darf die Meldung nicht wiederholen
		}
	}
	if len(vorbei) > 0 {
		var t strings.Builder
		for _, k := range vorbei {
			v := st.Offen[k]
			fmt.Fprintf(&t, "%s\nVon %s bis %s Uhr (%s).\n", v.Betreff, w.uhr(v.Seit), w.uhr(v.Vorbei), dauerWort(v.Vorbei.Sub(v.Seit)))
			if !v.Gemeldet {
				fmt.Fprintf(&t, "Die Meldung dazu ließ sich vorher nicht verschicken. %s\n", v.Was)
			}
			t.WriteString("\n")
		}
		t.WriteString("Zu tun ist nichts mehr.\n")
		if w.melde(ctx, w.titel("Behoben: ", vorbei), t.String(), false) {
			for _, k := range vorbei {
				delete(st.Offen, k)
			}
			w.sichere()
		}
	}
}

func (w *Waechter) titel(davor string, schluessel []string) string {
	t := w.E.Name + ": " + davor + w.stand.Offen[schluessel[0]].Betreff
	switch n := len(schluessel) - 1; {
	case n == 1:
		t += " und eine weitere Störung"
	case n > 1:
		t += fmt.Sprintf(" und %d weitere Störungen", n)
	}
	return t
}

func (w *Waechter) melde(ctx context.Context, titel, text string, dringend bool) bool {
	if err := w.Melder.Melde(ctx, titel, text, dringend); err != nil {
		w.Log.Error("Meldung nicht verschickt, neuer Versuch nach waechter.takt", "titel", titel, "fehler", err)
		return false
	}
	w.Log.Info("Meldung verschickt", "titel", titel)
	return true
}

func (w *Waechter) uhr(t time.Time) string { return t.In(w.Zone).Format("02.01. 15:04") }

// dauerWort: „4 min“, „3 h 10 min“, ab zwei Tagen „5 Tage“.
func dauerWort(d time.Duration) string {
	m := int(d.Round(time.Minute).Minutes())
	switch {
	case m < 60:
		return strconv.Itoa(max(m, 1)) + " min"
	case m < 48*60:
		return fmt.Sprintf("%d h %d min", m/60, m%60)
	}
	return fmt.Sprintf("%d Tage", m/60/24)
}

type regelAntwort struct {
	Status string `json:"status"`
	Error  string `json:"error"`
	Data   struct {
		Groups []struct {
			Rules []struct {
				Name      string            `json:"name"`
				Type      string            `json:"type"`
				Labels    map[string]string `json:"labels"`
				Health    string            `json:"health"`
				LastError string            `json:"lastError"`
				Alerts    []struct {
					Labels      map[string]string `json:"labels"`
					Annotations map[string]string `json:"annotations"`
					State       string            `json:"state"`
					ActiveAt    time.Time         `json:"activeAt"`
				} `json:"alerts"`
			} `json:"rules"`
		} `json:"groups"`
	} `json:"data"`
}

// frage liest die Regeln mit mail="ja" und ihre Störungen. Ein Fehler heißt: Prometheus weiß es gerade nicht, auch wenn er
// antwortet (keine solche Regel geladen, eine noch nie oder mit Fehler ausgewertet). „Weiß nicht“ gilt nie als „nichts los“.
func (w *Waechter) frage(ctx context.Context) (map[string]Befund, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, w.E.Prometheus+"/api/v1/rules", nil)
	if err != nil {
		return nil, 0, err
	}
	res, err := w.HTTP.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("Prometheus antwortet nicht (%w)", err)
	}
	defer res.Body.Close()
	var a regelAntwort
	if err := json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(&a); err != nil || a.Status != "success" {
		return nil, 0, fmt.Errorf("Prometheus antwortet mit %s %s", res.Status, a.Error)
	}
	aus, regeln := map[string]Befund{}, 0
	var kaputt []string
	for _, g := range a.Data.Groups {
		for _, r := range g.Rules {
			// auch die Hilfsreihen (type recording): Ohne sie bliebe eine Störung aus, statt aufzufallen
			if r.Labels[mailLabel] != "ja" && r.Type != "recording" {
				continue
			}
			if r.Health != "ok" {
				kaputt = append(kaputt, strings.TrimSpace(r.Name+" "+r.LastError))
				continue
			}
			if r.Type == "recording" {
				continue
			}
			regeln++
			for _, x := range r.Alerts {
				k := schluessel(r.Name, x.Labels)
				// „pending“ zählt für einen offenen Vorfall als „besteht noch“, für einen neuen noch nicht
				if x.State != "firing" && w.stand.Offen[k] == nil {
					continue
				}
				b := Befund{Betreff: x.Annotations["betreff"], Was: x.Annotations["was"], Tun: x.Annotations["tun"], Seit: x.ActiveAt,
					Dringend: x.Labels["schwere"] == "kritisch", Ereignis: x.Labels["art"] == artEreignis}
				if b.Betreff == "" {
					b.Betreff = r.Name
				}
				aus[k] = b
			}
		}
	}
	switch {
	case len(kaputt) > 0:
		slices.Sort(kaputt)
		return nil, regeln, fmt.Errorf("Prometheus wertet Regeln nicht aus: %s", strings.Join(kaputt, "; "))
	case regeln == 0:
		return nil, 0, errors.New("Prometheus kennt keine Regel mit mail=\"ja\"")
	}
	return aus, regeln, nil
}

// schluessel unterscheidet Störungen nach Regel und Labels (etwa der Quelle).
func schluessel(regel string, labels map[string]string) string {
	teile := make([]string, 0, len(labels))
	for k, v := range labels {
		if k != "alertname" {
			teile = append(teile, k+"="+v)
		}
	}
	slices.Sort(teile)
	return regel + "{" + strings.Join(teile, ",") + "}"
}

func (w *Waechter) lade() *Stand {
	st, err := LiesStand(w.E.Ordner)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		w.Log.Error("Stand des Wächters ist unlesbar, er beginnt neu; eine offene Störung meldet er noch einmal", "fehler", err)
	}
	if st == nil {
		st = &Stand{}
	}
	if st.Offen == nil {
		st.Offen = map[string]*Vorfall{}
	}
	return st
}

// LiesStand liest den gesicherten Stand aus ordner.
func LiesStand(ordner string) (*Stand, error) {
	b, err := os.ReadFile(filepath.Join(ordner, standDatei))
	if err != nil {
		return nil, err
	}
	var st Stand
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

func (w *Waechter) sichere() {
	b, err := json.MarshalIndent(w.stand, "", " ")
	if err == nil {
		ziel := filepath.Join(w.E.Ordner, standDatei)
		if err = os.WriteFile(ziel+".neu", b, 0o644); err == nil {
			err = os.Rename(ziel+".neu", ziel)
		}
	}
	if err != nil {
		w.Log.Error("Stand des Wächters ließ sich nicht sichern; nach einem Neustart meldet er offene Störungen noch einmal", "fehler", err)
	}
}

// Beschreibe fasst den Stand für Menschen zusammen (Befehl waechter -stand).
func (s *Stand) Beschreibe(jetzt time.Time, zone *time.Location) string {
	var t strings.Builder
	uhr := func(z time.Time) string { return z.In(zone).Format("02.01. 15:04:05") }
	fmt.Fprintf(&t, "Letzter Durchgang: %s (vor %d s), %d Regeln\n", uhr(s.Lauf), int(jetzt.Sub(s.Lauf).Seconds()), s.Regeln)
	if s.Pause != "" {
		fmt.Fprintf(&t, "Keine Meldungen: %s\n", s.Pause)
	}
	if s.Blind != "" {
		fmt.Fprintf(&t, "Seit %s blind: %s\n", uhr(s.BlindSeit), s.Blind)
	}
	if len(s.Offen) == 0 {
		t.WriteString("Nichts gestört.\n")
	}
	k := make([]string, 0, len(s.Offen))
	for x := range s.Offen {
		k = append(k, x)
	}
	slices.Sort(k)
	for _, x := range k {
		v := s.Offen[x]
		zusatz := "gemeldet"
		switch {
		case v.Stumm:
			zusatz = "nicht gemeldet, gehört zu Ausrollen oder Wartung"
		case !v.Gemeldet:
			zusatz = "Meldung steht aus"
		}
		if !v.Vorbei.IsZero() {
			zusatz += ", vorbei seit " + uhr(v.Vorbei)
		}
		fmt.Fprintf(&t, "Gestört seit %s: %s (%s)\n", uhr(v.Seit), v.Betreff, zusatz)
	}
	return t.String()
}

// laufzeitVM liest, wie lange der Rechner läuft; im Container ist das die Zeit des Hosts.
func laufzeitVM() (time.Duration, error) {
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0, err
	}
	s, _, _ := strings.Cut(string(b), " ")
	sek, err := strconv.ParseFloat(s, 64)
	return time.Duration(sek * float64(time.Second)), err
}
