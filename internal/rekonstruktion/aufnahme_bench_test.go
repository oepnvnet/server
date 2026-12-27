package rekonstruktion

// Messungen und Vergleiche auf aufgenommenen echten Daten. Sie laufen nur mit FS_AUFNAHME=<Ordner>; der Ordner enthält
// fahrtenschreiber.toml (Konfiguration des Servers), die Fahrplandatei (fahrplan-<quelle>.fsplan) und Tagesdateien
// (tag-JJJJ-MM-TT.fstag), wie die Auskunft sie in auskunft.tag_dateien schreibt. FS_AUFNAHME_JETZT setzt „jetzt“
// (Vorgabe 2026-12-17 12:00); abgeschlossene Tage (vor gestern) kommen aus den Tagesdateien, andere bleiben ohne Echtzeit.
//
//	FS_AUFNAHME=C:/aufnahme go test -run '^$' -bench Aufnahme -benchtime 20x ./internal/rekonstruktion
//	FS_AUFNAHME=C:/aufnahme go test -run TestAufnahme ./internal/rekonstruktion

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

// aufnahmeQuelle liefert nur die Version der Fahrplandatei; Echtzeit kommt allein aus den Tagesdateien.
type aufnahmeQuelle struct{ version string }

func (q aufnahmeQuelle) NeuesteVersion(context.Context, string) (string, error) {
	return q.version, nil
}
func (q aufnahmeQuelle) LadeFahrplan(context.Context, string, string, *time.Location) (*Fahrplan, error) {
	return nil, errors.New("Die Aufnahme enthält keinen passenden Fahrplan (Fahrplandatei fehlt oder passt nicht).")
}
func (q aufnahmeQuelle) LadeEchtzeit(context.Context, *Fahrplan, *Zeitleiste, Echtzeitplan) error {
	return nil
}
func (q aufnahmeQuelle) EchtzeitUmfang(context.Context, *Fahrplan, Datum, Echtzeitplan) (string, error) {
	return "", nil
}
func (q aufnahmeQuelle) Meldungen(context.Context, []string, []string, []string, time.Time, time.Time) ([]Meldung, error) {
	return nil, nil
}

var (
	aufnahmeEinmal sync.Once
	aufnahmeA      *Auskunft
	aufnahmeFehler error
)

func aufnahmeAuskunft(tb testing.TB) *Auskunft {
	tb.Helper()
	ordner := os.Getenv("FS_AUFNAHME")
	if ordner == "" {
		tb.Skip("FS_AUFNAHME fehlt (Ordner mit aufgenommenen Daten)")
	}
	aufnahmeEinmal.Do(func() { aufnahmeA, aufnahmeFehler = ladeAufnahme(ordner) })
	if aufnahmeFehler != nil {
		tb.Fatal(aufnahmeFehler)
	}
	return aufnahmeA
}

func ladeAufnahme(ordner string) (*Auskunft, error) {
	e, err := einstellungen.Lade(filepath.Join(ordner, "fahrtenschreiber.toml"), nil)
	if err != nil {
		return nil, err
	}
	ae := e.Auskunft
	ae.TagDateien = ordner
	treffer, _ := filepath.Glob(filepath.Join(ordner, "fahrplan-"+ae.FahrplanQuelle+fahrplanDateiEndung))
	if len(treffer) == 0 {
		return nil, fmt.Errorf("keine Fahrplandatei für %s in %s", ae.FahrplanQuelle, ordner)
	}
	f, err := os.Open(treffer[0])
	if err != nil {
		return nil, err
	}
	kennung := make([]byte, len(fahrplanDateiKennung)+4)
	io.ReadFull(f, kennung)
	k := make([]byte, int(kennung[len(kennung)-4])|int(kennung[len(kennung)-3])<<8|int(kennung[len(kennung)-2])<<16)
	io.ReadFull(f, k)
	f.Close()
	var kopf fahrplanDateiKopf
	if err := json.Unmarshal(k, &kopf); err != nil {
		return nil, err
	}
	a, err := NeueAuskunft(ae, aufnahmeQuelle{kopf.Version}, NeueGeo("http://127.0.0.1:1", "", "test", time.Second), slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})))
	if err != nil {
		return nil, err
	}
	jetzt := time.Date(2026, 12, 17, 12, 0, 0, 0, a.zone)
	if s := os.Getenv("FS_AUFNAHME_JETZT"); s != "" {
		if jetzt, err = a.ParseZeit(s); err != nil {
			return nil, err
		}
	}
	a.jetzt = func() time.Time { return jetzt }
	if err := a.Aktualisiere(context.Background()); err != nil {
		return nil, err
	}
	a.tagDateienLaufen.Wait()
	return a, nil
}

// aufnahmeZeit liest eine Ortszeit der Aufnahme.
func aufnahmeZeit(tb testing.TB, a *Auskunft, s string) time.Time {
	t, err := a.ParseZeit(s)
	if err != nil {
		tb.Fatal(err)
	}
	return t
}

func BenchmarkAufnahmeBahntafel(b *testing.B) {
	a := aufnahmeAuskunft(b)
	t := aufnahmeZeit(b, a, "2026-12-15 17:00")
	for _, name := range []string{"Hamburg Hbf", "Köln Hbf", "Göttingen"} {
		if _, err := a.Bahntafel(context.Background(), name, t, time.Time{}, "ab", "", nil); err != nil { // lädt die Tage
			b.Fatal(err)
		}
		for _, aus := range []bool{true, false} {
			b.Run(fmt.Sprintf("%s/ohne_index=%v", name, aus), func(b *testing.B) {
				musterIndexAus = aus
				defer func() { musterIndexAus = false }()
				for b.Loop() {
					if _, err := a.Bahntafel(context.Background(), name, t, time.Time{}, "ab", "", nil); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

func BenchmarkAufnahmeKartenlage(b *testing.B) {
	a := aufnahmeAuskunft(b)
	t := aufnahmeZeit(b, a, "2026-12-15 13:37")
	for _, aus := range []bool{true, false} {
		b.Run(fmt.Sprintf("ganz Deutschland, ohne Zwischenspeicher/ohne_index=%v", aus), func(b *testing.B) {
			musterIndexAus = aus
			defer func() { musterIndexAus = false }()
			for b.Loop() {
				a.karte.lagen.Leere()
				if _, err := a.Kartenlage(context.Background(), t, true, verkehrAus("")); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkAufnahmeReiseEinzeln(b *testing.B) {
	a := aufnahmeAuskunft(b)
	ab := aufnahmeZeit(b, a, "2026-12-15 08:00")
	if _, err := a.Reise(context.Background(), "Kassel Hbf", "Göttingen", ab); err != nil {
		b.Fatal(err)
	}
	for _, aus := range []bool{true, false} {
		b.Run(fmt.Sprintf("ohne_index=%v", aus), func(b *testing.B) {
			musterIndexAus = aus
			defer func() { musterIndexAus = false }()
			for b.Loop() {
				if _, err := a.Reise(context.Background(), "Kassel Hbf", "Göttingen", ab); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// aufnahmeAntworten berechnet Tafeln, Fahrten an Halten und Kartenlagen für eine feste Auswahl von Bahnhöfen und
// Zeiten und schreibt sie zeilenweise als JSON nach w.
func aufnahmeAntworten(tb testing.TB, a *Auskunft, w io.Writer) {
	p := a.p
	namen := map[string]bool{}
	for h := range p.Halte {
		namen[p.Halte[ort(p, int32(h))].Name] = true
	}
	alle := make([]string, 0, len(namen))
	for n := range namen {
		alle = append(alle, n)
	}
	slices.Sort(alle)
	var auswahl []string
	for i := 0; i < len(alle); i += max(1, len(alle)/80) {
		auswahl = append(auswahl, alle[i])
	}
	auswahl = append(auswahl, "Hamburg Hbf", "Köln Hbf", "Berlin Hbf", "München Hbf", "Göttingen", "Kassel Hbf", "Frankfurt (Main) Hbf")
	zeiten := []string{"2026-12-14 00:10", "2026-12-14 06:30", "2026-12-15 08:00", "2026-12-15 17:45", "2026-12-15 23:50"}
	enc := json.NewEncoder(w)
	ctx := context.Background()
	for _, z := range zeiten {
		t := aufnahmeZeit(tb, a, z)
		for _, name := range auswahl {
			for _, art := range []string{"ab", "an"} {
				for _, wissen := range []string{"", "stand"} {
					for _, verkehr := range []map[string]bool{nil, verkehrAus("zug,sbahn")} {
						tafel, err := a.Bahntafel(ctx, name, t, time.Time{}, art, wissen, verkehr)
						if err != nil {
							enc.Encode(map[string]any{"tafel": name, "zeit": z, "fehler": err.Error()})
							continue
						}
						enc.Encode(map[string]any{"tafel": name, "zeit": z, "art": art, "wissen": wissen, "verkehr": verkehr != nil, "antwort": tafel})
					}
				}
			}
		}
		for _, ist := range []bool{true, false} {
			k, err := a.Kartenlage(ctx, t, ist, verkehrAus(""))
			if err != nil {
				tb.Fatal(err)
			}
			halte, kanten, nh, nk := k.GeoJSON([4]float64{-180, -90, 180, 90}, 1<<30, 0)
			enc.Encode(map[string]any{"karte": z, "ist": ist, "halte": geordnet(halte["features"]), "kanten": geordnet(kanten["features"]), "nh": nh, "nk": nk})
			halte, kanten, nh, nk = k.GeoJSON([4]float64{9.8, 53.45, 10.15, 53.65}, 1<<30, 11)
			enc.Encode(map[string]any{"karte_hamburg": z, "ist": ist, "halte": geordnet(halte["features"]), "kanten": geordnet(kanten["features"]), "nh": nh, "nk": nk})
		}
		for _, paar := range [][2]string{{"Kassel Hbf", "Göttingen"}, {"Hamburg Hbf", "Berlin Hbf"}, {"Köln Hbf", "Frankfurt (Main) Hbf"}, {"München Hbf", "Augsburg Hbf"}} {
			ant, err := a.Reise(ctx, paar[0], paar[1], t)
			if err != nil {
				enc.Encode(map[string]any{"reise": paar, "zeit": z, "fehler": err.Error()})
				continue
			}
			enc.Encode(map[string]any{"reise": paar, "zeit": z, "antwort": ant})
		}
		for i, name := range auswahl {
			if i%10 != 0 {
				continue
			}
			for h := range p.Halte {
				if p.Halte[h].Name == name && p.Halte[h].Station < 0 {
					n, liste, err := a.HaltFahrten(ctx, p.Halte[h].ID, t, true, verkehrAus(""))
					if err != nil {
						tb.Fatal(err)
					}
					enc.Encode(map[string]any{"halt": p.Halte[h].ID, "zeit": z, "name": n, "fahrten": geordnet(liste)})
					break
				}
			}
		}
	}
}

// geordnet gibt die Elemente einer Liste als JSON in fester Reihenfolge: Gleichstände in Sortierungen und Maps
// ordnen sonst bei jedem Lauf anders.
func geordnet[T any](liste T) []string {
	b, _ := json.Marshal(liste)
	var roh []json.RawMessage
	json.Unmarshal(b, &roh)
	aus := make([]string, len(roh))
	for i, x := range roh {
		aus[i] = string(x)
	}
	slices.Sort(aus)
	return aus
}

// TestAufnahmeMusterIndexGleich vergleicht Tafeln, Fahrten an Halten und Kartenlagen mit und ohne Musterindex.
func TestAufnahmeMusterIndexGleich(t *testing.T) {
	a := aufnahmeAuskunft(t)
	antworten := func(aus bool) []string {
		musterIndexAus = aus
		defer func() { musterIndexAus = false }()
		a.karte.lagen.Leere()
		var b strings.Builder
		aufnahmeAntworten(t, a, &b)
		return strings.Split(b.String(), "\n")
	}
	alt, neu := antworten(true), antworten(false)
	if len(alt) != len(neu) {
		t.Fatalf("%d Antworten statt %d", len(neu), len(alt))
	}
	falsch := 0
	for i := range alt {
		if alt[i] != neu[i] {
			if falsch++; falsch <= 3 {
				t.Errorf("Antwort %d weicht ab:\nohne Index %.600s\nmit Index  %.600s", i, alt[i], neu[i])
			}
		}
	}
	if falsch > 0 {
		t.Fatalf("%d von %d Antworten weichen ab", falsch, len(alt))
	}
	t.Logf("%d Antworten gleich", len(alt))
}

func BenchmarkAufnahmeFahrplanDatei(b *testing.B) {
	a := aufnahmeAuskunft(b)
	for b.Loop() {
		start := time.Now()
		p, ok := a.ladeFahrplanDatei(a.p.Version)
		if !ok {
			b.Fatal("Fahrplandatei nicht gelesen")
		}
		lesen := time.Since(start)
		NeuesNetz(p, a.e)
		netz := time.Since(start) - lesen
		baueMusterIndex(p)
		b.ReportMetric(lesen.Seconds(), "s_lesen")
		b.ReportMetric(netz.Seconds(), "s_netz")
		b.ReportMetric((time.Since(start) - lesen - netz).Seconds(), "s_index")
	}
}

// TestAufnahmeReisenGleich vergleicht Reisen (Soll, realistisch, rückblickend) mit und ohne Musterindex.
func TestAufnahmeReisenGleich(t *testing.T) {
	a := aufnahmeAuskunft(t)
	paare := [][2]string{{"Kassel Hbf", "Göttingen"}, {"Hamburg Hbf", "Berlin Hbf"}, {"Köln Hbf", "Frankfurt (Main) Hbf"},
		{"München Hbf", "Augsburg Hbf"}, {"Leipzig Hbf", "Dresden Hbf"}, {"Hannover Hbf", "Bremen Hbf"}, {"Stuttgart Hbf", "Ulm Hbf"},
		{"Kiel Hbf", "Lübeck Hbf"}, {"Göttingen", "Kassel-Wilhelmshöhe"}, {"Berlin Hbf", "Potsdam Hbf"}}
	zeiten := []string{"2026-12-14 06:30", "2026-12-15 08:00", "2026-12-15 17:45", "2026-12-15 23:30"}
	reise := func(aus bool, von, nach string, ab time.Time) string {
		musterIndexAus = aus
		defer func() { musterIndexAus = false }()
		ant, err := a.Reise(context.Background(), von, nach, ab)
		if err != nil {
			return err.Error()
		}
		b, _ := json.Marshal(ant)
		return string(b)
	}
	n := 0
	for _, z := range zeiten {
		ab := aufnahmeZeit(t, a, z)
		for _, p := range paare {
			alt, neu := reise(true, p[0], p[1], ab), reise(false, p[0], p[1], ab)
			if alt != neu {
				t.Fatalf("%s → %s um %s:\nohne Index %.800s\nmit Index  %.800s", p[0], p[1], z, alt, neu)
			}
			n++
		}
	}
	t.Logf("%d Reisen gleich", n)
}

// TestAufnahmeRahmenGleich vergleicht Lagen im Rahmen mit dem Ausschnitt der Lage für ganz Deutschland.
func TestAufnahmeRahmenGleich(t *testing.T) {
	a := aufnahmeAuskunft(t)
	ctx := context.Background()
	n := 0
	for _, z := range []string{"2026-12-14 07:30", "2026-12-15 13:37", "2026-12-14 23:50"} {
		t0 := aufnahmeZeit(t, a, z)
		for _, verkehr := range []string{"", "zug,sbahn"} {
			ganz, err := a.Kartenlage(ctx, t0, true, verkehrAus(verkehr))
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range [][4]float64{{9.8, 53.45, 10.15, 53.65}, {13.2, 52.4, 13.6, 52.6}, {6.8, 50.85, 7.1, 51.05}, {5.5, 47.0, 15.5, 55.2}} {
				teil, err := a.KartenlageIm(ctx, t0, true, verkehrAus(verkehr), &r)
				if err != nil {
					t.Fatal(err)
				}
				h1, k1, n1, m1 := ganz.GeoJSON(r, 1<<30, 11) // ohne Grenze: Gleichstände an der Grenze ordnet die Map zufällig
				h2, k2, n2, m2 := teil.GeoJSON(r, 1<<30, 11)
				a1, _ := json.Marshal([]any{geordnet(h1["features"]), geordnet(k1["features"]), n1, m1, ganz.Summe(r)})
				a2, _ := json.Marshal([]any{geordnet(h2["features"]), geordnet(k2["features"]), n2, m2, teil.Summe(r)})
				if string(a1) != string(a2) {
					t.Fatalf("%s %q Rahmen %v weicht ab", z, verkehr, r)
				}
				n++
			}
		}
	}
	t.Logf("%d Lagen im Rahmen gleich", n)
}

func BenchmarkAufnahmeKartenlageRahmen(b *testing.B) {
	a := aufnahmeAuskunft(b)
	t := aufnahmeZeit(b, a, "2026-12-15 13:37")
	hamburg := [4]float64{9.8, 53.45, 10.15, 53.65}
	for _, x := range []struct {
		name   string
		rahmen *[4]float64
	}{{"ganz Deutschland", nil}, {"Hamburg", &hamburg}} {
		b.Run(x.name, func(b *testing.B) {
			for b.Loop() {
				a.karte.lagen.Leere()
				if _, err := a.KartenlageIm(context.Background(), t, true, verkehrAus(""), x.rahmen); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// TestAufnahmeReisezeiten rechnet die Sicht „Reise“ für einige Paare (7 bis 9 Uhr, alle Tage der Aufnahme) und
// zählt Fahrten mit Plan, pünktliche (höchstens 5 Minuten später), nicht angekommene und solche ohne Echtzeit.
//
//	FS_AUFNAHME=C:/aufnahme FS_AUFNAHME_JETZT="2026-12-16 12:00" go test -run TestAufnahmeReisezeiten -v ./internal/rekonstruktion
func TestAufnahmeReisezeiten(t *testing.T) {
	a := aufnahmeAuskunft(t)
	paare := [][2]string{{"Kassel Hbf", "Göttingen"}, {"Stuttgart Hbf", "Ulm Hbf"}, {"Berlin Hbf", "Potsdam Hbf"},
		{"Köln Hbf", "Frankfurt (Main) Hbf"}, {"Hannover Hbf", "Bremen Hbf"}, {"Leipzig Hbf", "Dresden Hbf"}}
	for _, p := range paare {
		start := time.Now()
		z, err := a.reisezeiten(context.Background(), p[0], p[1], 7, 9, "alle", nil, false, false)
		if err != nil {
			t.Fatalf("%s → %s: %v", p[0], p[1], err)
		}
		dauer := time.Since(start)
		var plan, puenktlich, nie, ohne int
		for _, ab := range z.Abfahrten {
			for _, f := range ab.Fahrten {
				if f.SollMin == nil {
					continue
				}
				plan++
				b, _ := json.Marshal(f)
				switch {
				case strings.Contains(string(b), `"ohne_echtzeit":true`):
					ohne++
				case f.IstMin == nil:
					nie++
				case *f.IstMin-*f.SollMin <= 5:
					puenktlich++
				}
			}
		}
		t.Logf("%s → %s: %d Tage, %d Fahrten mit Plan, %d pünktlich, %d nicht angekommen, %d ohne Echtzeit, %v",
			p[0], p[1], len(z.Tage), plan, puenktlich, nie, ohne, dauer.Round(time.Millisecond))
	}
}
