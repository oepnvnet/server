package rekonstruktion

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

type stillQuelle struct {
	letzte map[string]time.Time
	seit   time.Time
	err    error
}

func (q *stillQuelle) JuengsteAenderungen(_ context.Context, seit time.Time) (map[string]time.Time, error) {
	q.seit = seit
	return q.letzte, q.err
}

type stillMelder struct {
	titel []string
	texte []string
	err   error
}

func (m *stillMelder) Melde(_ context.Context, titel, text string, _ bool) error {
	if m.err != nil {
		return m.err
	}
	m.titel = append(m.titel, titel)
	m.texte = append(m.texte, text)
	return nil
}

func neuerWaechter(nach, rueckschau time.Duration, jetzt *time.Time, q *stillQuelle, m *stillMelder) *Stillstandswaechter {
	zone, _ := time.LoadLocation("Europe/Berlin")
	return &Stillstandswaechter{Quellen: []string{"vbb_rt", "iris"}, Nach: nach, Abstand: time.Minute, Rueckschau: rueckschau, Zone: zone,
		Q: q, Melder: m, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), jetzt: func() time.Time { return *jetzt }}
}

func TestStillstandMeldetEinmalUndEntwarnt(t *testing.T) {
	for _, nach := range []time.Duration{30 * time.Minute, 2 * time.Hour} {
		jetzt := time.Date(2026, 10, 10, 18, 0, 0, 0, time.UTC)
		q := &stillQuelle{letzte: map[string]time.Time{"vbb_rt": jetzt.Add(-time.Minute), "iris": jetzt.Add(-time.Minute)}}
		m := &stillMelder{}
		w := neuerWaechter(nach, 24*time.Hour, &jetzt, q, m)
		w.Pruefe(context.Background())
		if len(m.titel) != 0 {
			t.Fatalf("nach=%v: beide liefern, trotzdem gemeldet: %v", nach, m.titel)
		}
		if !q.seit.Equal(jetzt.Add(-24 * time.Hour)) {
			t.Errorf("Rückschau ab %v", q.seit)
		}
		// vbb_rt bleibt stehen: erst nach Ablauf von nach eine Meldung, danach keine weitere
		stand := jetzt.Add(-time.Minute)
		jetzt = jetzt.Add(nach - 2*time.Minute)
		q.letzte["iris"] = jetzt
		w.Pruefe(context.Background())
		if len(m.titel) != 0 {
			t.Fatalf("nach=%v: zu früh gemeldet: %v", nach, m.titel)
		}
		jetzt = jetzt.Add(5 * time.Minute)
		q.letzte["iris"] = jetzt
		w.Pruefe(context.Background())
		w.Pruefe(context.Background())
		if len(m.titel) != 1 || !strings.Contains(m.titel[0], "vbb_rt liefert keine neuen Daten") || !strings.Contains(m.texte[0], "19:59 Uhr") {
			t.Fatalf("nach=%v: Meldung = %v %v", nach, m.titel, m.texte)
		}
		// Daten kommen wieder: Entwarnung mit Dauer der Pause
		jetzt = jetzt.Add(time.Hour)
		q.letzte["vbb_rt"] = jetzt
		q.letzte["iris"] = jetzt
		w.Pruefe(context.Background())
		if len(m.titel) != 2 || !strings.Contains(m.titel[1], "liefert wieder") || !strings.Contains(m.texte[1], "Pause dauerte etwa "+dauerWort(jetzt.Sub(stand))) {
			t.Fatalf("nach=%v: Entwarnung = %v %v", nach, m.titel, m.texte)
		}
	}
}

func TestStillstandSchwelleJeQuelle(t *testing.T) {
	jetzt := time.Date(2026, 11, 11, 20, 0, 0, 0, time.UTC)
	stand := jetzt
	q := &stillQuelle{letzte: map[string]time.Time{"vbb_rt": stand, "iris": stand}}
	m := &stillMelder{}
	w := neuerWaechter(30*time.Minute, 24*time.Hour, &jetzt, q, m)
	w.NachJeQuelle = map[string]time.Duration{"vbb_rt": 90 * time.Minute}
	// nach 40 min meldet nur iris (allgemeine Schwelle 30 min), vbb_rt hat 90 min
	jetzt = stand.Add(40 * time.Minute)
	w.Pruefe(context.Background())
	if len(m.titel) != 1 || !strings.Contains(m.titel[0], "iris liefert keine neuen Daten") {
		t.Fatalf("nach 40 min: %v", m.titel)
	}
	// vbb_rt liefert nach 65 min wieder (wie am 10.11.2026): keine Meldung für vbb_rt
	jetzt = stand.Add(65 * time.Minute)
	q.letzte["vbb_rt"] = jetzt
	w.Pruefe(context.Background())
	if len(m.titel) != 1 {
		t.Fatalf("Pause von 65 min bei Schwelle 90 min gemeldet: %v", m.titel)
	}
	// nach mehr als 90 min Stille meldet vbb_rt mit seiner Schwelle im Text
	still := jetzt
	jetzt = still.Add(91 * time.Minute)
	w.Pruefe(context.Background())
	if len(m.titel) != 2 || !strings.Contains(m.titel[1], "vbb_rt liefert keine neuen Daten") || !strings.Contains(m.texte[1], "spätestens alle 1 h 30 min") {
		t.Fatalf("nach 91 min: %v %v", m.titel, m.texte)
	}
}

func TestStillstandUnbekannteQuelleUndFehler(t *testing.T) {
	jetzt := time.Date(2026, 10, 10, 18, 0, 0, 0, time.UTC)
	q := &stillQuelle{letzte: map[string]time.Time{"vbb_rt": jetzt}}
	m := &stillMelder{err: errors.New("SMTP weg")}
	w := neuerWaechter(30*time.Minute, 6*time.Hour, &jetzt, q, m)
	w.Pruefe(context.Background())
	if len(w.still) != 0 {
		t.Fatalf("Verschicken scheiterte, trotzdem als gemeldet vermerkt: %v", w.still)
	}
	m.err = nil
	w.Pruefe(context.Background())
	if len(m.titel) != 1 || !strings.Contains(m.titel[0], "iris") || !strings.Contains(m.texte[0], "seit mehr als 6 h") {
		t.Fatalf("Meldung = %v %v", m.titel, m.texte)
	}
	// Datenbank nicht lesbar: keine Meldung, Zustand bleibt
	q.err = errors.New("weg")
	w.Pruefe(context.Background())
	if len(m.titel) != 1 || len(w.still) != 1 {
		t.Fatalf("bei Lesefehler: %v %v", m.titel, w.still)
	}
}

func TestDauerWort(t *testing.T) {
	for d, w := range map[time.Duration]string{40 * time.Minute: "40 min", 3*time.Hour + 10*time.Minute: "3 h 10 min", 2 * time.Hour: "2 h", 60 * time.Hour: "2,5 Tage"} {
		if g := dauerWort(d); g != w {
			t.Errorf("dauerWort(%v) = %q, erwartet %q", d, g, w)
		}
	}
}

// Nach diesen Kennzahlen meldet der Dienst waechter Quellen, die antworten, aber nichts Neues bringen. Kam länger als die
// Rückschau nichts, gilt deren Beginn: Ohne Wert endete die Störung scheinbar.
func TestStillstandKennzahlen(t *testing.T) {
	jetzt := time.Date(2026, 12, 25, 3, 0, 0, 0, time.UTC)
	q := &stillQuelle{letzte: map[string]time.Time{"vbb_rt": jetzt.Add(-40 * time.Minute)}}
	w := neuerWaechter(30*time.Minute, 24*time.Hour, &jetzt, q, &stillMelder{})
	w.NachJeQuelle = map[string]time.Duration{"vbb_rt": 90 * time.Minute}
	w.Pruefe(context.Background())
	reg := prometheus.NewRegistry()
	reg.MustRegister(metrikQuelleNeues, metrikQuelleStillNach)
	reihen, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	ist := map[string]float64{}
	for _, r := range reihen {
		for _, m := range r.GetMetric() {
			ist[r.GetName()+" "+m.GetLabel()[0].GetValue()] = m.GetGauge().GetValue()
		}
	}
	for quelle, soll := range map[string][2]float64{"vbb_rt": {2400, 5400}, "iris": {86400, 1800}} {
		alter, nach := float64(jetzt.Unix())-ist["fahrtenschreiber_quelle_neues_sekunden "+quelle], ist["fahrtenschreiber_quelle_still_nach_sekunden "+quelle]
		if alter != soll[0] || nach != soll[1] {
			t.Errorf("%s: %v s alt, still nach %v s, erwartet %v", quelle, alter, nach, soll)
		}
	}
}
