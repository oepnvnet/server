package waechter

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

type mails struct {
	titel, texte []string
	err          error
}

func (m *mails) Melde(_ context.Context, titel, text string, _ bool) error {
	if m.err != nil {
		return m.err
	}
	m.titel, m.texte = append(m.titel, titel), append(m.texte, text)
	return nil
}

type stoerung struct {
	regel, quelle, zustand, art string
	seit                        time.Time
}

// probe ist ein Wächter mit gestellter Uhr und einem Prometheus, das meldet, was in ist steht.
type probe struct {
	t        *testing.T
	w        *Waechter
	m        *mails
	jetzt    time.Time
	ist      []stoerung
	umbau    bool
	laufzeit time.Duration
	antwort  string // statt einer richtigen Antwort
	health   string
	reihe    string // health der Hilfsreihe
	srv      *httptest.Server
}

func neueProbe(t *testing.T) *probe {
	p := &probe{t: t, m: &mails{}, jetzt: time.Date(2026, 12, 25, 3, 0, 0, 0, time.UTC), laufzeit: 100 * time.Hour, health: "ok", reihe: "ok"}
	p.srv = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		if p.antwort != "" {
			io.WriteString(rw, p.antwort)
			return
		}
		regeln := map[string]map[string]any{}
		for _, n := range []string{"QuelleStill", "DienstNeu", "OhneMail"} {
			l := map[string]string{"mail": "ja"}
			if n == "OhneMail" {
				l = nil
			}
			regeln[n] = map[string]any{"name": n, "health": p.health, "labels": l, "alerts": []any{}}
		}
		for _, s := range p.ist {
			r := regeln[s.regel]
			r["alerts"] = append(r["alerts"].([]any), map[string]any{"state": s.zustand, "activeAt": s.seit,
				"labels":      map[string]string{"alertname": s.regel, "quelle": s.quelle, "art": s.art},
				"annotations": map[string]string{"betreff": s.regel + " " + s.quelle, "was": "Was " + s.quelle, "tun": "Tun " + s.quelle}})
		}
		json.NewEncoder(rw).Encode(map[string]any{"status": "success", "data": map[string]any{"groups": []any{map[string]any{"rules": []any{map[string]any{"name": "hilfe", "type": "recording", "health": p.reihe}, regeln["QuelleStill"], regeln["DienstNeu"], regeln["OhneMail"]}}}}})
	}))
	t.Cleanup(p.srv.Close)
	e := einstellungen.Vorgaben().Waechter
	e.Prometheus, e.Ordner, e.Name = p.srv.URL, t.TempDir(), "oepnv.net"
	p.starte(e)
	return p
}

// starte beginnt einen neuen Prozess mit demselben Ordner.
func (p *probe) starte(e einstellungen.Waechter) {
	p.w = Neu(e, time.UTC, p.m, slog.New(slog.NewTextHandler(io.Discard, nil)))
	p.w.jetzt = func() time.Time { return p.jetzt }
	p.w.umbau = func() (bool, error) { return p.umbau, nil }
	p.w.laufzeit = func() (time.Duration, error) { return p.laufzeit, nil }
}

func (p *probe) lauf(minuten int) {
	for range minuten {
		p.w.Durchgang(context.Background())
		p.jetzt = p.jetzt.Add(time.Minute)
	}
}

// erwarte prüft die seit dem letzten Aufruf verschickten Mails.
func (p *probe) erwarte(wo string, titel ...string) {
	p.t.Helper()
	if strings.Join(p.m.titel, "|") != strings.Join(titel, "|") {
		p.t.Fatalf("%s: Mails %q, erwartet %q", wo, p.m.titel, titel)
	}
	p.m.titel = nil
}

func (p *probe) still(quellen ...string) {
	p.ist = nil
	for _, q := range quellen {
		p.ist = append(p.ist, stoerung{"QuelleStill", q, "firing", "", p.jetzt.Add(-5 * time.Minute)})
	}
}

func TestEineMailZuBeginnUndEineAmEnde(t *testing.T) {
	p := neueProbe(t)
	p.lauf(5)
	p.erwarte("nichts gestört")

	p.still("iris", "vbb_rt")
	p.lauf(1)
	p.erwarte("Beginn", "oepnv.net: QuelleStill iris und eine weitere Störung")
	if x := p.m.texte[0]; !strings.Contains(x, "Seit 25.12. 03:00 Uhr") || !strings.Contains(x, "Was vbb_rt") || !strings.Contains(x, "Was tun: Tun iris") {
		t.Fatalf("Text der Mail:\n%s", x)
	}
	p.lauf(300)
	p.starte(p.w.E) // ein Neustart des Wächters wiederholt nichts
	p.lauf(300)
	p.erwarte("dauert an")

	p.still("iris")
	p.lauf(10)
	p.still("iris", "vbb_rt") // nur kurz weg
	p.lauf(10)
	p.erwarte("Flattern")
	p.still("iris")
	p.lauf(16)
	p.erwarte("eine ist vorbei", "oepnv.net: Behoben: QuelleStill vbb_rt")
	p.ist = nil
	p.lauf(100)
	p.erwarte("alle vorbei", "oepnv.net: Behoben: QuelleStill iris")
	if len(p.w.stand.Offen) != 0 {
		t.Fatalf("noch offen: %v", p.w.stand.Offen)
	}
}

func TestPendingIstNochKeineStoerungAberAuchKeinEnde(t *testing.T) {
	p := neueProbe(t)
	p.ist = []stoerung{{"QuelleStill", "iris", "pending", "", p.jetzt}}
	p.lauf(30)
	p.erwarte("noch nicht so weit")
	p.ist[0].zustand = "firing"
	p.lauf(1)
	p.ist[0].zustand = "pending" // Prometheus startete neu und zählt von vorn
	p.lauf(60)
	p.erwarte("nur der Beginn", "oepnv.net: QuelleStill iris")
}

func TestKeineMailBeimAusrollen(t *testing.T) {
	p := neueProbe(t)
	p.umbau = true
	p.lauf(20)
	p.still("iris") // bleibt danach gestört
	p.ist = append(p.ist, stoerung{"DienstNeu", "sammler", "firing", "ereignis", p.jetzt})
	p.lauf(20)
	p.umbau = false
	p.lauf(9)
	p.erwarte("Ausrollen und Nachlauf")
	p.lauf(2)
	p.erwarte("Störung nach dem Ausrollen, der Neustart gehörte dazu", "oepnv.net: QuelleStill iris")
	p.ist = p.ist[:1]
	p.lauf(30)
	p.erwarte("keine Entwarnung für den Neustart")
	p.ist = append(p.ist, stoerung{"DienstNeu", "auskunft", "firing", "ereignis", p.jetzt})
	p.lauf(1)
	p.erwarte("ein Neustart außerhalb", "oepnv.net: DienstNeu auskunft")
}

// Ein Dienst, der seit dem Ausrollen immer wieder abstürzt, darf nicht für immer als „gehört dazu“ gelten.
func TestNeustartschleifeNachDemAusrollen(t *testing.T) {
	p := neueProbe(t)
	p.umbau = true
	p.ist = []stoerung{{"DienstNeu", "sammler", "firing", "ereignis", p.jetzt}}
	p.lauf(5)
	p.umbau = false
	p.lauf(35)
	p.erwarte("noch still")
	p.lauf(10)
	p.erwarte("Schleife", "oepnv.net: DienstNeu sammler")
}

func TestWartung(t *testing.T) {
	p := neueProbe(t)
	datei := filepath.Join(p.w.E.Ordner, "pause")
	schreibe := func(inhalt string) {
		os.WriteFile(datei, []byte(inhalt), 0o644)
		os.Chtimes(datei, p.jetzt, p.jetzt)
	}
	p.still("iris")
	schreibe(p.jetzt.Add(time.Hour).Format(time.RFC3339) + "\n")
	p.lauf(69)
	p.erwarte("angekündigt")
	p.lauf(3)
	p.erwarte("läuft von selbst ab", "oepnv.net: QuelleStill iris")

	p.ist = nil
	schreibe("kaputt")
	p.lauf(125)
	p.erwarte("unlesbar: zwei Stunden")
	p.lauf(30)
	p.erwarte("danach", "oepnv.net: Behoben: QuelleStill iris")
	schreibe(p.jetzt.AddDate(1, 0, 0).Format(time.RFC3339))
	p.lauf(23 * 60)
	p.still("iris")
	p.lauf(80)
	p.erwarte("höchstens ein Tag", "oepnv.net: QuelleStill iris")
}

// Ein ungewollter Neustart der VM wird gemeldet, nur nicht in den ersten Minuten.
func TestStartDerVM(t *testing.T) {
	p := neueProbe(t)
	p.lauf(1)
	p.laufzeit = time.Minute
	p.ist = []stoerung{{"DienstNeu", "vm", "firing", "ereignis", p.jetzt}}
	p.lauf(5)
	p.erwarte("startet gerade")
	p.laufzeit = 20 * time.Minute
	p.lauf(1)
	p.erwarte("danach", "oepnv.net: DienstNeu vm")
}

// Schweigt Prometheus oder wertet es seine Regeln nicht aus, ist das eine Störung und nie „alles in Ordnung“.
func TestBlindIstNichtGesund(t *testing.T) {
	for name, stoere := range map[string]func(*probe){
		"antwortet nicht":    func(p *probe) { p.srv.Close() },
		"kein JSON":          func(p *probe) { p.antwort = "<html>" },
		"keine Regeln":       func(p *probe) { p.antwort = `{"status":"success","data":{"groups":[]}}` },
		"Regel kaputt":       func(p *probe) { p.health = "err" },
		"Hilfsreihe kaputt":  func(p *probe) { p.reihe = "err" },
		"noch nie gerechnet": func(p *probe) { p.health = "unknown" },
	} {
		p := neueProbe(t)
		p.still("iris")
		p.lauf(1)
		p.erwarte(name, "oepnv.net: QuelleStill iris")
		stoere(p)
		p.lauf(9)
		p.erwarte(name + ", kurz")
		p.lauf(60)
		p.erwarte(name+", lange: keine Entwarnung für iris", "oepnv.net: Überwachung ist blind")
		p.umbau = true
		p.lauf(1)
		if x := p.w.stand.Beschreibe(p.jetzt, time.UTC); strings.Contains(x, "blind:") || !strings.Contains(x, "Ausrollen läuft") {
			t.Fatalf("%s, Stand in einer Pause:\n%s", name, x)
		}
	}
}

func TestVersandScheitert(t *testing.T) {
	p := neueProbe(t)
	p.still("iris")
	p.m.err = errors.New("kein Netz")
	p.lauf(20)
	p.ist = nil
	p.lauf(20)
	p.m.err = nil
	p.lauf(20)
	p.erwarte("nachgeholt, in einer Mail", "oepnv.net: Behoben: QuelleStill iris")
	if x := p.m.texte[0]; !strings.Contains(x, "ließ sich vorher nicht verschicken") || !strings.Contains(x, "Was iris") {
		t.Fatalf("Text:\n%s", x)
	}
}

func TestAusrollenHaengt(t *testing.T) {
	p := neueProbe(t)
	p.umbau = true
	p.still("iris")
	p.lauf(119)
	p.erwarte("zwei Stunden still")
	p.lauf(13)
	p.erwarte("dann doch", "oepnv.net: QuelleStill iris und eine weitere Störung")
}
