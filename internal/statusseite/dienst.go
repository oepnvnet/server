package statusseite

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Optionen des Dienstes.
type Optionen struct {
	Prometheus  *Prometheus
	Stapel      string         // Label stack des öffentlichen Stapels (live oder zweit)
	Ort         *time.Location // Tagesgrenzen
	Tage        int            // Tage im Verlauf
	Takt        time.Duration  // so oft den Zustand jetzt lesen
	VerlaufTakt time.Duration  // so oft die jüngsten Proben des Verlaufs lesen
	Grenzen     Grenzen
	Log         *slog.Logger
}

// Dienst fragt Prometheus in festen Abständen und hält die fertige Antwort bereit. Besucher lösen nie eine Abfrage aus.
type Dienst struct {
	o       Optionen
	verlauf *Verlauf

	mu      sync.RWMutex
	grenzen Grenzen
	messung *Messung // jüngste Messung jetzt
	befund  [anzahlTeile]Befund
	gelesen time.Time // wann messung gelesen wurde
	antwort []byte
	etag    string
}

func Neu(o Optionen) *Dienst {
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.Ort == nil {
		o.Ort = time.UTC
	}
	return &Dienst{o: o, verlauf: NeuerVerlauf(), grenzen: o.Grenzen}
}

// Antwort liefert das JSON der Statusseite und sein ETag.
func (d *Dienst) Antwort() ([]byte, string) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.antwort, d.etag
}

// Laufe fragt Prometheus, bis ctx endet: zuerst den Zustand, dann den Verlauf rückwärts in Stücken von zehn Tagen,
// danach im Takt.
func (d *Dienst) Laufe(ctx context.Context) {
	d.leseGrenzen(ctx)
	d.leseJetzt(ctx)
	d.baue()
	bis := time.Now().Truncate(Schritt)
	ende := bis.AddDate(0, 0, -d.o.Tage-1)
	for von := bis.AddDate(0, 0, -10); bis.After(ende) && ctx.Err() == nil; von, bis = von.AddDate(0, 0, -10), von {
		if err := d.leseVerlauf(ctx, von, bis); err != nil {
			d.o.Log.Warn("Verlauf nicht gelesen", "von", von.Format(time.DateOnly), "fehler", err)
		}
		d.baue()
	}
	jetzt := time.NewTicker(d.o.Takt)
	verlauf := time.NewTicker(d.o.VerlaufTakt)
	grenzen := time.NewTicker(time.Hour)
	defer jetzt.Stop()
	defer verlauf.Stop()
	defer grenzen.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-jetzt.C:
			d.leseJetzt(ctx)
		case <-verlauf.C:
			b := time.Now().Truncate(Schritt)
			if err := d.leseVerlauf(ctx, b.Add(-30*time.Minute), b); err != nil {
				d.o.Log.Warn("Verlauf nicht gelesen", "fehler", err)
			}
		case <-grenzen.C:
			d.leseGrenzen(ctx)
		}
		d.baue()
	}
}

// ausdruecke sind die Abfragen je Messung. Alle fassen auf die Quelle oder den Dienst zusammen, damit eine neue
// Fassung eines Dienstes (andere Labels) keine zweite Reihe ergibt.
func ausdruecke(stapel string) map[string]string {
	s := strconv.Quote(stapel)
	return map[string]string{
		"probe":       `max(avg_over_time(probe_success{job="seite"}[5m]))`,
		"oben":        `max by (job) (avg_over_time(up{job=~"sammler|verarbeiter|auskunft",stack=` + s + `}[5m]))`,
		"letzter":     `max by (quelle) ({__name__=~"fahrtenschreiber_letzter_erfolg_sekunden|fahrtenschreiber_verarbeitet_letzte_zeit_sekunden",stack=` + s + `} > 0)`,
		"gesammelt":   `max by (quelle) (fahrtenschreiber_letzter_erfolg_sekunden{stack=` + s + `} > 0)`,
		"verarbeitet": `max by (quelle) (fahrtenschreiber_verarbeitet_letzte_zeit_sekunden{stack=` + s + `} > 0)`,
		"stand":       `max by (quelle) (fahrtenschreiber_daten_stand_sekunden{stack=` + s + `} > 0)`,
		"fehler":      `max by (quelle) (max_over_time(fahrtenschreiber_verarbeitet_fehler{stack=` + s + `}[5m]))`,
		// Starts je Dienst aus cAdvisor; ein neu erstellter Container beginnt eine neue Reihe, Ausrollen zählt deshalb nicht
		"neustarts": `max by (dienst) (label_replace(changes(container_start_time_seconds{container_label_com_docker_compose_project=` +
			strconv.Quote(composeProjekt(stapel)) + `,container_label_com_docker_compose_service=~"sammler|verarbeiter|auskunft"}[30m]), ` +
			`"dienst", "$1", "container_label_com_docker_compose_service", "(.*)"))`,
	}
}

// composeProjekt ist das Compose-Projekt eines Stapels (deploy/compose.yml und deploy/zweit/compose.yml).
func composeProjekt(stapel string) string {
	switch stapel {
	case "live":
		return "deploy"
	case "zweit":
		return "oepnv-zweit"
	}
	return stapel
}

// Median des Alters je Quelle über sieben Tage, daraus das Höchstalter (GrenzeAusMedian)
func grenzAusdruck(stapel string) string {
	return `quantile_over_time(0.5, (time() - max by (quelle) ({__name__=~"fahrtenschreiber_letzter_erfolg_sekunden|fahrtenschreiber_verarbeitet_letzte_zeit_sekunden",stack=` +
		strconv.Quote(stapel) + `} > 0))[7d:5m])`
}

func (d *Dienst) leseGrenzen(ctx context.Context) {
	ctx, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	reihen, err := d.o.Prometheus.Jetzt(ctx, grenzAusdruck(d.o.Stapel), time.Now())
	if err != nil {
		d.o.Log.Warn("Grenzen nicht gelesen", "fehler", err)
		return
	}
	g := d.o.Grenzen
	g.Alter = map[string]time.Duration{}
	for _, r := range reihen {
		for _, w := range r.Werte {
			g.Alter[r.Labels["quelle"]] = GrenzeAusMedian(w)
		}
	}
	d.mu.Lock()
	d.grenzen = g
	d.mu.Unlock()
}

// frage stellt alle Abfragen, als Bereich (schritt > 0) oder für einen Zeitpunkt (bis), und setzt die Messungen je
// Zeitpunkt zusammen.
func (d *Dienst) frage(ctx context.Context, von, bis time.Time, schritt time.Duration) (map[int64]*Messung, error) {
	ms := map[int64]*Messung{}
	hole := func(t int64) *Messung {
		m := ms[t]
		if m == nil {
			m = &Messung{Zeit: t, Oben: map[string]float64{}, Letzter: map[string]float64{}, Gesammelt: map[string]float64{},
				Verarbeitet: map[string]float64{}, Stand: map[string]float64{}, Fehler: map[string]float64{}, Neustarts: map[string]float64{}}
			ms[t] = m
		}
		return m
	}
	if schritt == 0 {
		hole(bis.Unix())
	}
	for name, ausdruck := range ausdruecke(d.o.Stapel) {
		qctx, stop := context.WithTimeout(ctx, 60*time.Second)
		var reihen []Reihe
		var err error
		if schritt > 0 {
			reihen, err = d.o.Prometheus.Bereich(qctx, ausdruck, von, bis, schritt)
		} else {
			reihen, err = d.o.Prometheus.Jetzt(qctx, ausdruck, bis)
		}
		stop()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		for _, r := range reihen {
			for t, w := range r.Werte {
				m := hole(t)
				switch name {
				case "probe":
					v := w
					m.Probe = &v
				case "oben":
					m.Oben[r.Labels["job"]] = w
				case "letzter":
					m.Letzter[r.Labels["quelle"]] = w
				case "gesammelt":
					m.Gesammelt[r.Labels["quelle"]] = w
				case "verarbeitet":
					m.Verarbeitet[r.Labels["quelle"]] = w
				case "stand":
					m.Stand[r.Labels["quelle"]] = w
				case "fehler":
					m.Fehler[r.Labels["quelle"]] = w
				case "neustarts":
					m.Neustarts[r.Labels["dienst"]] = w
				}
			}
		}
	}
	return ms, nil
}

func (d *Dienst) leseJetzt(ctx context.Context) {
	t := time.Now()
	ms, err := d.frage(ctx, t, t, 0)
	if err != nil {
		d.o.Log.Warn("Zustand nicht gelesen", "fehler", err)
		return
	}
	m := ms[t.Unix()]
	d.mu.Lock()
	defer d.mu.Unlock()
	d.messung, d.befund, d.gelesen = m, Bewerte(*m, d.grenzen), t
}

func (d *Dienst) leseVerlauf(ctx context.Context, von, bis time.Time) error {
	ms, err := d.frage(ctx, von, bis, Schritt)
	if err != nil {
		return err
	}
	d.mu.RLock()
	g := d.grenzen
	d.mu.RUnlock()
	befunde := make(map[int64][anzahlTeile]Befund, len(ms))
	for t, m := range ms {
		befunde[t] = Bewerte(*m, g)
	}
	d.verlauf.Setze(befunde, time.Now().AddDate(0, 0, -d.o.Tage-1).Unix())
	return nil
}

// Antwort der Schnittstelle /status.json, nur Zustände und öffentliche Namen.
type antwortJSON struct {
	Stand      string        `json:"stand"`                // Zeit der jüngsten Messung (RFC 3339)
	Messbeginn string        `json:"messbeginn,omitempty"` // erster Tag mit Messwerten
	Gesamt     Zustand       `json:"gesamt"`
	Teile      []teilJSON    `json:"teile"`
	Vorfaelle  []vorfallJSON `json:"vorfaelle"`
}

type teilJSON struct {
	Schluessel string       `json:"schluessel"`
	Name       string       `json:"name"`
	Zustand    Zustand      `json:"zustand"`
	Satz       string       `json:"satz"`
	Betroffen  []string     `json:"betroffen,omitempty"`
	Verfuegbar *float64     `json:"verfuegbar,omitempty"` // über alle gemessenen Tage
	Tage       []Tag        `json:"tage"`
	Quellen    []quelleJSON `json:"quellen,omitempty"`
}

type quelleJSON struct {
	Name    string  `json:"name"`
	Zustand Zustand `json:"zustand"`
	Abruf   string  `json:"abruf"`   // letzter erfolgreicher Abruf (RFC 3339)
	Alter   int64   `json:"alter_s"` // Sekunden seit dem Abruf
	Grenze  int64   `json:"grenze_s"`
}

type vorfallJSON struct {
	Teil      string   `json:"teil"`
	Name      string   `json:"name"`
	Beginn    string   `json:"beginn"`
	Ende      string   `json:"ende,omitempty"` // fehlt, solange er andauert
	Dauer     int64    `json:"dauer_min"`
	Ausfall   bool     `json:"ausfall"`
	Betroffen []string `json:"betroffen,omitempty"`
}

// veraltet: so lange gilt die letzte Messung; danach zeigt die Seite „keine aktuellen Messwerte“
const veraltet = 3 * time.Minute

// baue setzt die Antwort aus dem jüngsten Zustand und dem Verlauf zusammen.
func (d *Dienst) baue() {
	jetzt := time.Now()
	d.mu.RLock()
	m, befund, gelesen, g := d.messung, d.befund, d.gelesen, d.grenzen
	d.mu.RUnlock()

	a := antwortJSON{Gesamt: Unbekannt, Vorfaelle: []vorfallJSON{}}
	if !gelesen.IsZero() {
		a.Stand = gelesen.UTC().Format(time.RFC3339)
	}
	if b := d.verlauf.Beginn(); b > 0 {
		a.Messbeginn = time.Unix(b, 0).In(d.o.Ort).Format(time.DateOnly)
	}
	aktuell := m != nil && jetzt.Sub(gelesen) <= veraltet
	tage := d.verlauf.Tage(jetzt, d.o.Ort, d.o.Tage)
	for teil := range anzahlTeile {
		b := Befund{Zustand: Unbekannt}
		if aktuell {
			b = befund[teil]
		}
		t := teilJSON{Schluessel: teilSchluessel[teil], Name: teilName[teil], Zustand: b.Zustand, Satz: satz(teil, b),
			Betroffen: quellNamen(b.Betroffen), Tage: tage[teil], Verfuegbar: verfuegbar(tage[teil])}
		if teil == Aufzeichnung && aktuell {
			t.Quellen = quellen(*m, b, g)
		}
		// Ein Teil, den der Stapel nie gemeldet hat, bleibt weg (den Stand der Auswertung meldet die Auskunft erst ab 0.3.7)
		if b.Zustand == Unbekannt && t.Verfuegbar == nil && aktuell {
			continue
		}
		a.Teile = append(a.Teile, t)
	}
	a.Gesamt = gesamt(a.Teile)
	for _, v := range d.verlauf.Vorfaelle() {
		vj := vorfallJSON{Teil: teilSchluessel[v.Teil], Name: teilName[v.Teil], Beginn: time.Unix(v.Beginn, 0).UTC().Format(time.RFC3339),
			Ausfall: v.Ausfall, Betroffen: quellNamen(v.Betroffen)}
		ende := jetzt.Unix()
		if v.Ende > 0 {
			ende = v.Ende
			vj.Ende = time.Unix(v.Ende, 0).UTC().Format(time.RFC3339)
		}
		vj.Dauer = (ende - v.Beginn) / 60
		a.Vorfaelle = append(a.Vorfaelle, vj)
		if len(a.Vorfaelle) == 100 {
			break
		}
	}
	inhalt, err := json.Marshal(a)
	if err != nil {
		d.o.Log.Error("Antwort nicht gebaut", "fehler", err)
		return
	}
	summe := sha256.Sum256(inhalt)
	d.mu.Lock()
	d.antwort, d.etag = inhalt, `"`+hex.EncodeToString(summe[:8])+`"`
	d.mu.Unlock()
}

// gesamt ist der schlechteste Zustand eines Teils; ohne Messwerte unbekannt.
func gesamt(teile []teilJSON) Zustand {
	rang := map[Zustand]int{Gut: 1, Gestoert: 2, Ausfall: 3}
	z, alleUnbekannt := Gut, true
	for _, t := range teile {
		if t.Zustand != Unbekannt {
			alleUnbekannt = false
		}
		if rang[t.Zustand] > rang[z] {
			z = t.Zustand
		}
	}
	if alleUnbekannt {
		return Unbekannt
	}
	return z
}

func verfuegbar(tage []Tag) *float64 {
	gemessen, schlecht := 0, 0
	for _, t := range tage {
		gemessen += t.Gemessen
		schlecht += t.Gestoert + t.Ausfall
	}
	if gemessen == 0 {
		return nil
	}
	v := 1 - float64(schlecht)/float64(gemessen)
	return &v
}

func quellen(m Messung, b Befund, g Grenzen) []quelleJSON {
	betroffen := map[string]bool{}
	for _, q := range b.Betroffen {
		betroffen[q] = true
	}
	var qs []quelleJSON
	for q, t := range m.Letzter {
		z := Gut
		if betroffen[q] || b.Zustand == Ausfall {
			z = Gestoert
		}
		qs = append(qs, quelleJSON{Name: QuellName(q), Zustand: z, Abruf: time.Unix(int64(t), 0).UTC().Format(time.RFC3339),
			Alter: m.Zeit - int64(t), Grenze: int64(g.alter(q).Seconds())})
	}
	sort.Slice(qs, func(i, j int) bool { return strings.ToLower(qs[i].Name) < strings.ToLower(qs[j].Name) })
	return qs
}

// satz beschreibt den Zustand eines Teils in einem Satz.
func satz(teil int, b Befund) string {
	k, n := len(b.Betroffen), b.Quellen
	switch b.Zustand {
	case Unbekannt:
		return "Gerade keine Messwerte."
	case Gut:
		switch teil {
		case Seite:
			return "oepnv.net antwortet."
		case Aufzeichnung:
			return fmt.Sprintf("Alle %d Quellen kommen an.", n)
		case Verarbeitung:
			return "Rückstand " + dauer(b.Groesste) + "."
		default:
			return "Die Zahlen auf oepnv.net sind aktuell."
		}
	case Gestoert:
		switch teil {
		case Aufzeichnung:
			return fmt.Sprintf("%d von %d Quellen kommen gerade nicht an.", k, n)
		case Verarbeitung:
			return fmt.Sprintf("Bei %d von %d Quellen hängt die Verarbeitung hinterher.", k, n)
		default:
			return fmt.Sprintf("Für %d von %d Quellen zeigt oepnv.net ältere Zahlen.", k, n)
		}
	}
	switch teil {
	case Seite:
		return "oepnv.net antwortet nicht."
	case Aufzeichnung:
		return "Es kommen keine Daten an."
	case Verarbeitung:
		return "Die Verarbeitung steht."
	}
	return "oepnv.net zeigt keine neuen Zahlen."
}

// dauer in Worten, für den Rückstand
func dauer(sekunden float64) string {
	switch m := int(sekunden / 60); {
	case m < 1:
		return "unter einer Minute"
	case m == 1:
		return "eine Minute"
	case m < 120:
		return fmt.Sprintf("%d Minuten", m)
	default:
		return fmt.Sprintf("%d Stunden", m/60)
	}
}
