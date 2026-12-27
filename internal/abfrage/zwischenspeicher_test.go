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
	d, l := anlagenDienst(t, e, regel{"argMax(abgeschlossen", [][]any{{"2026-10-07", time.Date(2026, 10, 8, 9, 0, 0, 0, time.UTC), uint8(1), uint8(1)}}})
	jetzt := time.Date(2026, 10, 8, 11, 0, 0, 0, time.UTC)
	d.jetzt = func() time.Time { return jetzt }

	d.inSpeicher("gestern", "fest", "2026-10-07", "2026-10-07")
	d.inSpeicher("heute", "offen", "2026-10-08", "2026-10-08")
	d.inSpeicher("frueher", "ohne Stand", "2026-10-05", "2026-10-05") // vor der Aufzeichnung: nicht fest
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
	d.inSpeicher("gestern", "fest", "2026-10-07", "2026-10-07")
	l.regeln[0].zeilen = nil // zurückgesetzt: Stand 0
	d.VergissTag("2026-10-07")
	d.inSpeicher("waehrenddessen", "offen", "2026-10-07", "2026-10-07")
	if d.ausSpeicher("gestern") != nil || d.allgemein["waehrenddessen"].reife != offen {
		t.Fatalf("nach gelöschtem Tag: alt %v, neu %v", d.ausSpeicher("gestern"), d.allgemein["waehrenddessen"].reife)
	}
	// neu geschrieben: Schloss der Tag eben erst, rechnete die Antwort vielleicht noch mit dem Stand davor. Danach ist er wieder fest
	jetzt = jetzt.Add(11 * time.Minute) // der Stand gilt editor.zwischenspeicher lang
	l.regeln[0].zeilen = [][]any{{"2026-10-07", jetzt.Add(-time.Minute), uint8(1), uint8(1)}}
	d.inSpeicher("eben", "offen", "2026-10-07", "2026-10-07")
	if d.allgemein["eben"].reife == fest || d.istFest("2026-10-07", "2026-10-07") {
		t.Fatal("eine Minute nach dem Abschluss gilt die Antwort schon als fest")
	}
	jetzt = jetzt.Add(time.Hour) // sie bleibt eine Stunde im Speicher und bekommt bis dahin keine lange Lebensdauer
	if d.istFest("2026-10-07", "2026-10-07") {
		t.Fatal("fest, solange eine Antwort von davor noch im Speicher liegen kann")
	}
	jetzt = jetzt.Add(5 * time.Minute)
	d.inSpeicher("andere", "fest", "2026-10-07", "2026-10-07")
	if d.allgemein["andere"].reife != fest {
		t.Fatal("neu geschriebener Tag soll wieder fest gelten")
	}
	// ohne Meldung, etwa nach einem Neustart: verschwindet ein fester Tag aus dem Stand, fallen die festen Antworten auch
	l.regeln[0].zeilen = nil
	jetzt = jetzt.Add(11 * time.Minute)
	d.inSpeicher("noch", "offen", "2026-10-07", "2026-10-07")
	if d.ausSpeicher("andere") != nil || d.allgemein["noch"].reife != offen {
		t.Fatalf("Tag nicht mehr fest: alt %v, neu %v", d.ausSpeicher("andere"), d.allgemein["noch"].reife)
	}
	l.regeln[0].zeilen = [][]any{{"2026-10-07", jetzt, uint8(1), uint8(1)}}
	jetzt = jetzt.Add(66 * time.Minute)

	// Grenze 1 MB: vier Antworten zu je 400 kB, die ältesten fallen heraus
	gross := strings.Repeat("x", 400<<10)
	for i, k := range []string{"g1", "g2", "g3", "g4"} {
		jetzt = jetzt.Add(time.Duration(i+1) * time.Second)
		d.inSpeicher(k, gross, "2026-10-07", "2026-10-07")
	}
	if d.belegt > 1<<20 || d.ausSpeicher("g1") != nil || d.ausSpeicher("g4") == nil {
		t.Fatalf("Grenze: belegt %d Byte, g1 %v, g4 vorhanden %v", d.belegt, d.ausSpeicher("g1") != nil, d.ausSpeicher("g4") != nil)
	}
}

// Nach einer Runde des Faktenschreibers gilt keine Antwort zu einem offenen Tag weiter, feste bleiben (#41).
func TestZwischenspeicherNeueFakten(t *testing.T) {
	d, _ := anlagenDienst(t, einstellungen.Vorgaben().Editor, regel{"argMax(abgeschlossen", [][]any{{"2026-10-07", time.Date(2026, 10, 8, 9, 0, 0, 0, time.UTC), uint8(1), uint8(1)}}})
	d.jetzt = func() time.Time { return time.Date(2026, 10, 8, 11, 0, 0, 0, time.UTC) }
	d.inSpeicher("gestern", "fest", "2026-10-07", "2026-10-07")
	fest := d.belegt
	d.inSpeicher("heute", "offen", "2026-10-08", "2026-10-08")
	d.NeueFakten()
	if d.ausSpeicher("heute") != nil || d.ausSpeicher("gestern") != "fest" || d.belegt != fest {
		t.Fatalf("heute %v, gestern %v, belegt %d statt %d", d.ausSpeicher("heute"), d.ausSpeicher("gestern"), d.belegt, fest)
	}
}

// Eine lange Lebensdauer gibt es nur, wenn jeder Tag des Zeitraums abgeschlossen ist, nicht nur der letzte. Hat der Faktenschreiber
// bloß lange genug über das Ende geschrieben, bleibt die Antwort höchstens eine Stunde im Speicher, dafür über jede Runde.
func TestZwischenspeicherJederTag(t *testing.T) {
	zu := time.Date(2026, 10, 8, 0, 5, 0, 0, time.UTC)
	e := einstellungen.Vorgaben().Editor
	e.AbTag = "2026-10-04"
	d, l := anlagenDienst(t, e, regel{"argMax(abgeschlossen", [][]any{
		{"2026-10-04", zu, uint8(1), uint8(1)}, {"2026-10-05", zu, uint8(0), uint8(0)}, {"2026-10-06", zu, uint8(1), uint8(1)}, {"2026-10-07", zu, uint8(0), uint8(1)}}})
	jetzt := time.Date(2026, 10, 8, 11, 0, 0, 0, time.UTC)
	d.jetzt = func() time.Time { return jetzt }
	for _, x := range []struct {
		von, bis string
		soll     reife
	}{
		{"2026-10-06", "2026-10-06", fest},
		{"2026-10-04", "2026-10-06", offen}, // der 5. ist noch offen
		{"2026-10-01", "2026-10-04", fest},  // vor editor.ab_tag gibt es keine Fakten
		{"2026-10-01", "2026-10-03", offen},
		{"2026-10-07", "2026-10-07", nahe},
		{"2026-10-06", "2026-10-07", nahe},
		{"2026-10-07", "2026-10-06", offen},
	} {
		if r := d.reifeVon(x.von, x.bis); r != x.soll || d.TageFest(x.von, x.bis) != (x.soll == fest) {
			t.Errorf("%s bis %s: %v statt %v", x.von, x.bis, r, x.soll)
		}
	}
	d.e.AbTag = "2026-10-03" // der 3. fehlt noch, etwa beim ersten Füllen
	if d.TageFest("2026-10-01", "2026-10-04") || d.TageFest("2026-10-03", "2026-10-04") || !d.TageFest("2026-10-04", "2026-10-04") {
		t.Error("ein Tag der Aufzeichnung ohne Fakten zählt nicht als offen")
	}
	d.inSpeicher("nahe", "a", "2026-10-06", "2026-10-07")
	d.inSpeicher("offen", "b", "2026-10-04", "2026-10-06")
	d.NeueFakten()
	if d.ausSpeicher("nahe") != "a" || d.ausSpeicher("offen") != nil {
		t.Fatalf("nach einer Runde: nahe %v, offen %v", d.ausSpeicher("nahe"), d.ausSpeicher("offen"))
	}
	jetzt = jetzt.Add(61 * time.Minute)
	if d.ausSpeicher("nahe") != nil {
		t.Fatal("eine Antwort, zu der noch Nachzügler kommen können, gilt länger als eine Stunde")
	}
	// eine andere Auskunft schrieb den abgeschlossenen Tag ganz neu: Was davor entstand, gilt nicht mehr
	d.inSpeicher("fest", "c", "2026-10-06", "2026-10-06")
	l.regeln[0].zeilen[2] = []any{"2026-10-06", jetzt, uint8(1), uint8(1)}
	jetzt = jetzt.Add(11 * time.Minute)
	if d.istFest("2026-10-06", "2026-10-06") || d.ausSpeicher("fest") != nil {
		t.Fatal("neu geschriebener Tag: alte Antwort gilt weiter")
	}
}

// beiwerkTest sind Stationen, deren Beiwerk sich ändert.
type beiwerkTest struct {
	stationenTest
	stand  uint64
	stehen bool
}

func (b *beiwerkTest) Beiwerk() uint64   { return b.stand }
func (b *beiwerkTest) NamenStehen() bool { return b.stehen }

// Neue Namen, Fahrpläne und Längen verwerfen alles im Speicher. Danach gilt fünf Minuten lang nichts als fest, denn so lange kann noch
// eine Rechnung mit dem Stand davor enden, und ohne Namen nie.
func TestZwischenspeicherBeiwerk(t *testing.T) {
	d, _ := anlagenDienst(t, einstellungen.Vorgaben().Editor, regel{"argMax(abgeschlossen", [][]any{{"2026-10-06", time.Date(2026, 10, 8, 0, 5, 0, 0, time.UTC), uint8(1), uint8(1)}}})
	jetzt := time.Date(2026, 10, 8, 11, 0, 0, 0, time.UTC)
	d.jetzt = func() time.Time { return jetzt }
	b := &beiwerkTest{}
	d.MitStationen(b)
	if d.TageFest("2026-10-06", "2026-10-06") {
		t.Error("fest ohne Namen der Stationen")
	}
	b.stehen = true
	d.inSpeicher("a", 1, "2026-10-06", "2026-10-06")
	d.teilBilder.lege("bild", teilBild{bis: jetzt.Add(time.Hour)}, 5)
	if d.ausSpeicher("a") != 1 || d.allgemein["a"].reife != fest {
		t.Fatalf("vorher: %+v", d.allgemein["a"])
	}
	b.stand++
	if d.ausSpeicher("a") != nil || d.belegt != 0 || len(d.teilBilder.bild) > 0 {
		t.Error("das alte Beiwerk gilt weiter")
	}
	if d.inSpeicher("a", 2, "2026-10-06", "2026-10-06"); d.allgemein["a"].reife != offen {
		t.Error("gleich danach schon fest")
	}
	jetzt = jetzt.Add(5 * time.Minute)
	if !d.TageFest("2026-10-06", "2026-10-06") {
		t.Error("nach fünf Minuten nicht fest")
	}
}
