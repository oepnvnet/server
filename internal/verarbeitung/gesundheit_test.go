package verarbeitung

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/rohspeicher"
)

// Beim Aufholen vergeht zwischen zwei Datensätzen kaum Uhrzeit. Die Sicherung folgt trotzdem den Daten: höchstens
// verarbeiter.gedaechtnis_daten liegt zwischen zwei Sicherungen, sonst spielte ein Neustart alles seit der ersten nach.
func TestGedaechtnisFolgtDenDaten(t *testing.T) {
	e := testEinstellungen(t)
	e.Verarbeiter.GedaechtnisPfad = t.TempDir()
	e.Verarbeiter.GedaechtnisAbstand = einstellungen.Dauer(time.Hour)
	e.Verarbeiter.GedaechtnisDaten = einstellungen.Dauer(time.Hour)
	e.Verarbeiter.BuendelAbstand = 0 // nach jedem Datensatz sichern, wie im Betrieb alle 10 s
	s := schreiberFuer(t, e, "vbb_rt", "keiner")
	t0 := time.Date(2026, 12, 18, 5, 0, 0, 0, time.UTC)
	for i := range 5 {
		z := t0.Add(time.Duration(i) * 40 * time.Minute)
		if _, err := s.Schreibe(rohspeicher.Datensatz{Zeit: z, Strom: "https://x/rt", Art: rohspeicher.ArtAntwort, Inhalt: gtfsrtFeed(t, z, map[string]int32{"T1": int32(60 * i)})}); err != nil {
			t.Fatal(err)
		}
	}
	if err := verarbeiter(t, e, datenbank.NeuerSpeicher()).Durchlauf(ctx, "vbb_rt"); err != nil {
		t.Fatal(err)
	}
	k, ok, err := ladeGedaechtnis(e.Verarbeiter.GedaechtnisPfad, "vbb_rt", "gtfs-rt", NeuGTFSRT(), func(gedaechtnisKopf) bool { return true })
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	// gesichert bei 05:00, 06:20 und 07:40 (Datensatz 5); nur nach der Uhr bliebe es bei Datensatz 1
	if k.Nr != 5 {
		t.Fatalf("Sicherung gilt nach Datensatz %d, erwartet 5", k.Nr)
	}
}

// Die Erkennung einer Quelle, von der nichts mehr kommt, belegt nach einem Neustart keinen Speicher.
func TestBeendeteQuelleLaedtKeineErkennung(t *testing.T) {
	e := testEinstellungen(t)
	e.Verarbeiter.GedaechtnisPfad = t.TempDir()
	s := schreiberFuer(t, e, "vbb_rt", "keiner")
	t0 := time.Date(2026, 12, 18, 5, 0, 0, 0, time.UTC)
	if _, err := s.Schreibe(rohspeicher.Datensatz{Zeit: t0, Strom: "https://x/rt", Art: rohspeicher.ArtAntwort, Inhalt: gtfsrtFeed(t, t0, map[string]int32{"T1": 60})}); err != nil {
		t.Fatal(err)
	}
	ziel := datenbank.NeuerSpeicher()
	if err := verarbeiter(t, e, ziel).Durchlauf(ctx, "vbb_rt"); err != nil {
		t.Fatal(err)
	}
	pfade, _ := filepath.Glob(filepath.Join(e.Rohspeicher.Pfad, "vbb_rt", "*", "2026-12-18.seg"))
	if len(pfade) != 1 {
		t.Fatalf("Segmente: %v", pfade)
	}
	for _, f := range []struct {
		alter time.Duration
		laedt bool
	}{{time.Hour, true}, {beendetNach + time.Hour, false}} {
		zeit := time.Now().Add(-f.alter)
		if err := os.Chtimes(pfade[0], zeit, zeit); err != nil {
			t.Fatal(err)
		}
		v := verarbeiter(t, e, ziel)
		z := &zustand{quelle: "vbb_rt", format: "gtfs-rt", parser: v.neuerParser("gtfs-rt")}
		if err := v.ladeStand(ctx, z); err != nil {
			t.Fatal(err)
		}
		if z.exakt != f.laedt {
			t.Errorf("letzte Antwort vor %v: Erkennung geladen %v, erwartet %v", f.alter, z.exakt, f.laedt)
		}
	}
}

// Startet der Verarbeiter immer wieder, ohne einen Stand zu sichern, meldet /health das schon im frischen Prozess;
// der erste gesicherte Stand beendet die Meldung.
func TestHealthMeldetStartsOhneFortschritt(t *testing.T) {
	e := testEinstellungen(t)
	e.Verarbeiter.GedaechtnisPfad = t.TempDir()
	ziel := datenbank.NeuerSpeicher()
	var v *Verarbeiter
	for range startsOhneFortschritt {
		v = verarbeiter(t, e, ziel)
	}
	w := httptest.NewRecorder()
	v.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/health", nil))
	if w.Code != 503 || !strings.Contains(w.Body.String(), "Starts seit") {
		t.Fatalf("nach %d Starts ohne Fortschritt: %d %s", startsOhneFortschritt, w.Code, w.Body.String())
	}
	s := schreiberFuer(t, e, "autobahn", "keiner")
	s.Schreibe(betrieb(time.Date(2026, 12, 18, 5, 0, 0, 0, time.UTC), "start"))
	if err := v.Durchlauf(ctx, "autobahn"); err != nil {
		t.Fatal(err)
	}
	if p := v.probleme(time.Now()); len(p) != 0 {
		t.Fatalf("nach gesichertem Stand: %v", p)
	}
	if p := verarbeiter(t, e, ziel).probleme(time.Now()); len(p) != 0 {
		t.Fatalf("nächster Start zählt von vorn: %v", p)
	}
}

// Eine Quelle mit Rückstand, die seit verarbeiter.ohne_fortschritt keinen Stand gesichert hat, gilt als gestört.
func TestHealthMeldetQuelleOhneFortschritt(t *testing.T) {
	e := testEinstellungen(t)
	v := verarbeiter(t, e, datenbank.NeuerSpeicher())
	jetzt := v.start.Add(e.Verarbeiter.OhneFortschritt.D() + time.Minute)
	v.aendere("iris", func(s *QuellenStand) { s.Rueckstand = 0 })
	v.aendere("vbb_rt", func(s *QuellenStand) { s.Rueckstand = 4096 })
	v.aendere("vbn_rt", func(s *QuellenStand) { s.Rueckstand = 4096; s.Fortschritt = jetzt.Add(-time.Minute) })
	p := v.probleme(jetzt)
	if len(p) != 1 || !strings.HasPrefix(p[0], "vbb_rt:") {
		t.Fatalf("Probleme: %v", p)
	}
}

// neuaufbau.sh tauscht nur, wenn jede Quelle mit Rohdaten nachweislich zu Ende gelesen ist: /health nennt sie von Anfang an,
// „geprueft“ gibt es erst nach einem Durchgang ohne Fehler, und ein behobener Lesefehler gilt nicht bis zum nächsten Datensatz weiter.
func TestHealthSagtWannZuEndeGelesen(t *testing.T) {
	e := testEinstellungen(t)
	e.Verarbeiter.Warten = einstellungen.Dauer(10 * time.Millisecond)
	s := schreiberFuer(t, e, "autobahn", "keiner")
	s.Schreibe(betrieb(time.Date(2026, 12, 18, 5, 0, 0, 0, time.UTC), "start"))
	os.MkdirAll(filepath.Join(e.Rohspeicher.Pfad, "nina"), 0o755) // Ordner ohne Segment
	// statt eines Segments ein Ordner: Öffnen gelingt, Lesen nicht
	kaputt := rohspeicher.SegmentPfad(e.Rohspeicher.Pfad, "iris", time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC))
	os.MkdirAll(kaputt, 0o755)

	v := verarbeiter(t, e, datenbank.NeuerSpeicher())
	ctx, stop := context.WithCancel(context.Background())
	fertig := make(chan struct{})
	go func() { v.Lauf(ctx); close(fertig) }()
	defer func() { stop(); <-fertig }()
	type quelle struct {
		Rueckstand int64
		Geprueft   time.Time
	}
	frage := func() (int, map[string]quelle) {
		w := httptest.NewRecorder()
		v.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/health", nil))
		var a struct{ Quellen map[string]quelle }
		if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil {
			t.Fatal(err)
		}
		return w.Code, a.Quellen
	}
	warte := func(wo string, gut func(int, map[string]quelle) bool) {
		t.Helper()
		for ende := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			code, q := frage()
			if gut(code, q) {
				return
			}
			if time.Now().After(ende) {
				t.Fatalf("%s: %d %+v", wo, code, q)
			}
		}
	}
	warte("eine Quelle ist unlesbar", func(code int, q map[string]quelle) bool {
		return code == 503 && len(q) == 3 && q["iris"].Geprueft.IsZero() && q["iris"].Rueckstand != 0 &&
			!q["autobahn"].Geprueft.IsZero() && q["autobahn"].Rueckstand == 0 && !q["nina"].Geprueft.IsZero() && q["nina"].Rueckstand == 0
	})
	if err := os.Remove(kaputt); err != nil {
		t.Fatal(err)
	}
	warte("wieder lesbar, ohne neuen Datensatz", func(code int, q map[string]quelle) bool {
		return code == 200 && !q["iris"].Geprueft.IsZero()
	})
}
