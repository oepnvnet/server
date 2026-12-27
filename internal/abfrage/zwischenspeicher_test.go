package abfrage

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

// Antworten zu festen Tagen bleiben editor.zwischenspeicher_fest lang, offene editor.zwischenspeicher lang; ein
// gelöschter oder zurückgesetzter Tag verwirft die festen; über editor.zwischenspeicher_max_mb fallen die ältesten
// heraus. Die Stand-Abfrage bekommt Zeitzone und editor.zwischenspeicher_nachlauf als Parameter.
func TestZwischenspeicherFestUndGrenze(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.Zwischenspeicher = einstellungen.Dauer(10 * time.Minute)
	e.ZwischenspeicherFest = einstellungen.Dauer(6 * time.Hour) // andere Werte als die Vorgabe
	e.ZwischenspeicherMaxMB = 1
	e.ZwischenspeicherNachlauf = einstellungen.Dauer(90 * time.Minute)
	d, l := anlagenDienst(t, e, regel{"HAVING argMax(abgeschlossen", [][]any{{"2026-10-07", time.Date(2026, 10, 8, 9, 0, 0, 0, time.UTC)}}})
	jetzt := time.Date(2026, 10, 8, 11, 0, 0, 0, time.UTC)
	d.jetzt = func() time.Time { return jetzt }

	d.inSpeicher("gestern", "fest", "2026-10-07")
	d.inSpeicher("heute", "offen", "2026-10-08")
	d.inSpeicher("frueher", "ohne Stand", "2026-10-05") // vor der Aufzeichnung: nicht fest
	if par := fmt.Sprint(l.par[0]); !strings.Contains(par, "Europe/Berlin") || !strings.Contains(par, "5400") {
		t.Fatalf("Parameter der Stand-Abfrage: %s", par)
	}
	jetzt = jetzt.Add(time.Hour)
	if d.ausSpeicher("gestern") != "fest" || d.ausSpeicher("heute") != nil || d.ausSpeicher("frueher") != nil {
		t.Fatalf("nach einer Stunde: fest %v, offen %v, ohne Stand %v", d.ausSpeicher("gestern"), d.ausSpeicher("heute"), d.ausSpeicher("frueher"))
	}
	jetzt = jetzt.Add(6 * time.Hour)
	if d.ausSpeicher("gestern") != nil {
		t.Fatal("nach editor.zwischenspeicher_fest muss auch die feste Antwort neu gerechnet werden")
	}

	// fakten-neu: der Faktenschreiber meldet den gelöschten Tag, feste Antworten fallen sofort heraus;
	// bis der Tag wieder fest ist, gelten neue Antworten als offen
	d.inSpeicher("gestern", "fest", "2026-10-07")
	l.regeln[0].zeilen = nil // zurückgesetzt: Stand 0
	d.VergissTag("2026-10-07")
	d.inSpeicher("waehrenddessen", "offen", "2026-10-07")
	if d.ausSpeicher("gestern") != nil || d.allgemein["waehrenddessen"].fest {
		t.Fatalf("nach gelöschtem Tag: alt %v, neu fest %v", d.ausSpeicher("gestern"), d.allgemein["waehrenddessen"].fest)
	}
	// neu geschrieben: Schloss der Tag eben erst, rechnete die Antwort vielleicht noch mit dem Stand davor. Danach ist er wieder fest
	jetzt = jetzt.Add(11 * time.Minute) // der Stand gilt editor.zwischenspeicher lang
	l.regeln[0].zeilen = [][]any{{"2026-10-07", jetzt.Add(-time.Minute)}}
	d.inSpeicher("eben", "offen", "2026-10-07")
	if d.allgemein["eben"].fest || d.istFest("2026-10-07") {
		t.Fatal("eine Minute nach dem Abschluss gilt die Antwort schon als fest")
	}
	jetzt = jetzt.Add(11 * time.Minute) // sie bleibt 10 Minuten im Speicher und bekommt bis dahin keine lange Lebensdauer
	if d.istFest("2026-10-07") {
		t.Fatal("fest, solange eine Antwort von davor noch im Speicher liegen kann")
	}
	jetzt = jetzt.Add(5 * time.Minute)
	d.inSpeicher("andere", "fest", "2026-10-07")
	if !d.allgemein["andere"].fest {
		t.Fatal("neu geschriebener Tag soll wieder fest gelten")
	}
	// ohne Meldung, etwa nach einem Neustart: verschwindet ein fester Tag aus dem Stand, fallen die festen Antworten auch
	l.regeln[0].zeilen = nil
	jetzt = jetzt.Add(11 * time.Minute)
	d.inSpeicher("noch", "offen", "2026-10-07")
	if d.ausSpeicher("andere") != nil || d.allgemein["noch"].fest {
		t.Fatalf("Tag nicht mehr fest: alt %v, neu fest %v", d.ausSpeicher("andere"), d.allgemein["noch"].fest)
	}
	l.regeln[0].zeilen = [][]any{{"2026-10-07", jetzt}}
	jetzt = jetzt.Add(11 * time.Minute)

	// Grenze 1 MB: vier Antworten zu je 400 kB, die ältesten fallen heraus
	gross := strings.Repeat("x", 400<<10)
	for i, k := range []string{"g1", "g2", "g3", "g4"} {
		jetzt = jetzt.Add(time.Duration(i+1) * time.Second)
		d.inSpeicher(k, gross, "2026-10-07")
	}
	if d.belegt > 1<<20 || d.ausSpeicher("g1") != nil || d.ausSpeicher("g4") == nil {
		t.Fatalf("Grenze: belegt %d Byte, g1 %v, g4 vorhanden %v", d.belegt, d.ausSpeicher("g1") != nil, d.ausSpeicher("g4") != nil)
	}
}

// Nach einer Runde des Faktenschreibers gilt keine Antwort zu einem offenen Tag weiter, feste bleiben (#41).
func TestZwischenspeicherNeueFakten(t *testing.T) {
	d, _ := anlagenDienst(t, einstellungen.Vorgaben().Editor, regel{"HAVING argMax(abgeschlossen", [][]any{{"2026-10-07", time.Date(2026, 10, 8, 9, 0, 0, 0, time.UTC)}}})
	d.jetzt = func() time.Time { return time.Date(2026, 10, 8, 11, 0, 0, 0, time.UTC) }
	d.inSpeicher("gestern", "fest", "2026-10-07")
	fest := d.belegt
	d.inSpeicher("heute", "offen", "2026-10-08")
	d.NeueFakten()
	if d.ausSpeicher("heute") != nil || d.ausSpeicher("gestern") != "fest" || d.belegt != fest {
		t.Fatalf("heute %v, gestern %v, belegt %d statt %d", d.ausSpeicher("heute"), d.ausSpeicher("gestern"), d.belegt, fest)
	}
}
