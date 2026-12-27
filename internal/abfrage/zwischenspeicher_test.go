package abfrage

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/frische"
)

// Antworten zu abgeschlossenen Tagen bleiben eine Stunde, gleich wie oft jemand fragt, offene editor.zwischenspeicher lang; ein
// gelöschter Tag verwirft alles; über editor.zwischenspeicher_max_mb fallen die ältesten heraus. Die Stand-Abfrage bekommt Zeitzone und
// editor.zwischenspeicher_nachlauf als Parameter.
func TestZwischenspeicherFestUndGrenze(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.Zwischenspeicher = einstellungen.Dauer(10 * time.Minute)
	e.ZwischenspeicherMaxMB = 1
	e.ZwischenspeicherNachlauf = einstellungen.Dauer(90 * time.Minute)
	d, l := anlagenDienst(t, e, regel{"argMax(abgeschlossen", [][]any{{"2026-10-07", uint8(1), uint8(1)}}})
	jetzt := time.Date(2026, 10, 8, 11, 0, 0, 0, time.UTC)
	d.jetzt = func() time.Time { return jetzt }

	d.inSpeicher("gestern", "fest", "2026-10-07", "2026-10-07")
	d.inSpeicher("heute", "offen", "2026-10-08", "2026-10-08")
	d.inSpeicher("frueher", "ohne Stand", "2026-10-05", "2026-10-05") // vor der Aufzeichnung: nicht fest
	if par := fmt.Sprint(l.par[0]); !strings.Contains(par, "Europe/Berlin") || !strings.Contains(par, "5400") {
		t.Fatalf("Parameter der Stand-Abfrage: %s", par)
	}
	for range 5 {
		jetzt = jetzt.Add(10 * time.Minute)
		if d.ausSpeicher("gestern") != "fest" || d.ausSpeicher("heute") != nil || d.ausSpeicher("frueher") != nil {
			t.Fatalf("um %v: fest %v, offen %v, ohne Stand %v", jetzt, d.ausSpeicher("gestern"), d.ausSpeicher("heute"), d.ausSpeicher("frueher"))
		}
	}
	jetzt = jetzt.Add(10 * time.Minute)
	if d.ausSpeicher("gestern") != nil {
		t.Fatal("nach einer Stunde gilt die Antwort noch")
	}

	// fakten-neu: der Faktenschreiber meldet den gelöschten Tag, alle Antworten fallen sofort heraus; bis der Tag wieder abgeschlossen
	// ist, gelten neue Antworten als offen
	d.inSpeicher("gestern", "fest", "2026-10-07", "2026-10-07")
	l.regeln[0].zeilen = nil
	d.VergissTag("2026-10-07")
	d.inSpeicher("waehrenddessen", "offen", "2026-10-07", "2026-10-07")
	if d.ausSpeicher("gestern") != nil || d.allgemein["waehrenddessen"].reife != offen {
		t.Fatalf("nach gelöschtem Tag: alt %v, neu %v", d.ausSpeicher("gestern"), d.allgemein["waehrenddessen"].reife)
	}
	jetzt = jetzt.Add(11 * time.Minute) // der Stand gilt editor.zwischenspeicher lang
	l.regeln[0].zeilen = [][]any{{"2026-10-07", uint8(1), uint8(1)}}
	if !d.istFest("2026-10-07", "2026-10-07") {
		t.Fatal("neu geschriebener Tag soll wieder fest gelten")
	}

	// Grenze 1 MB: vier Antworten zu je 400 kB, die ältesten fallen heraus
	gross := strings.Repeat("x", 400<<10)
	for i, k := range []string{"g1", "g2", "g3", "g4"} {
		jetzt = jetzt.Add(time.Duration(i+1) * time.Second)
		d.inSpeicher(k, gross, "2026-10-07", "2026-10-07")
	}
	if d.belegt > 1<<20 || d.ausSpeicher("g1") != nil || d.ausSpeicher("g4") == nil {
		t.Fatalf("Grenze: belegt %d Byte, g1 %v, g4 vorhanden %v", d.belegt, d.ausSpeicher("g1") != nil, d.ausSpeicher("g4") != nil)
	}

	// länger als eine Stunde gilt auch mit einer großzügigen Einstellung nichts
	d.e.Zwischenspeicher = einstellungen.Dauer(24 * time.Hour)
	d.inSpeicher("heute", "offen", "2026-10-08", "2026-10-08")
	if jetzt = jetzt.Add(time.Hour); d.ausSpeicher("heute") != nil {
		t.Error("eine offene Antwort gilt nach einer Stunde noch")
	}
}

// Ändern sich die Fakten hinter dem Rücken des Dienstes, zeigt jede Adresse nach höchstens einer Stunde die neuen, auch wer alle zehn
// Minuten mit dem ETag der letzten Antwort fragt. Das Vorschaubild darf fünf Minuten länger hängen: Es entsteht aus Antworten im Speicher.
func TestFaktenGeltenHoechstensEineStunde(t *testing.T) {
	for pfad, spanne := range map[string]time.Duration{
		"/zug?name=S19%2032005&von=2026-10-06&bis=2026-10-06":                 time.Hour,
		"/linie?name=RE4%20%C2%B7%20DB%20Regio&von=2026-10-06&bis=2026-10-06": time.Hour,
		"/muster/zusammenhang?tag=2026-10-06":                                 time.Hour,
		"/vorschau.png?tag=2026-10-06":                                        65 * time.Minute,
	} {
		t.Run(pfad, func(t *testing.T) {
			e := einstellungen.Vorgaben().Editor
			e.AbTag, e.SeoAdresse = "2026-10-06", "https://oepnv.test"
			dienst := func(ziel string, wert float64) (*Dienst, *sqlLeser) {
				return anlagenDienst(t, e, regel{"argMax(abgeschlossen", [][]any{{"2026-10-06", uint8(1), uint8(1)}}},
					regel{"GROUP BY ziel ORDER BY n DESC", [][]any{{ziel, uint64(3), "RE4", "DB Regio"}}},
					regel{"wetter_ereignis) = '', 'keine Warnung'", [][]any{{ziel, uint64(1000), &wert, &wert, &wert}}},
					regel{"ankunft_ort", nil},
					regel{"AS wert", [][]any{{&wert, uint64(1000), uint64(1000)}}})
			}
			d, l := dienst("Aachen", 90)
			neu, l2 := dienst("Dortmund", 40)
			jetzt := d.jetzt()
			d.jetzt = func() time.Time { return jetzt }
			frage := func(d *Dienst, etag string) (int, string, string) {
				mux := frische.NeuerMux(frische.Lebensdauern{Abgeschlossen: time.Hour})
				d.Routen(mux)
				r, w := httptest.NewRequest("GET", pfad, nil), httptest.NewRecorder()
				r.Header.Set("If-None-Match", etag)
				if mux.ServeHTTP(w, r); w.Code != 200 && w.Code != 304 {
					t.Fatalf("%d %s", w.Code, w.Body)
				}
				if c := w.Header().Get("Cache-Control"); !strings.Contains(c, "max-age=3600") {
					t.Fatalf("nicht fertig: %s", c)
				}
				return w.Code, w.Header().Get("ETag"), w.Body.String()
			}
			_, etag, habe := frage(d, "")
			erste := habe
			_, _, soll := frage(neu, "")
			if soll == erste {
				t.Fatal("die Änderung ändert die Antwort nicht: Der Test prüft nichts")
			}
			l.regeln = l2.regeln
			for beginn := jetzt; jetzt.Sub(beginn) < spanne; {
				if jetzt = jetzt.Add(5 * time.Minute); jetzt.Sub(beginn) == 50*time.Minute {
					d.teilBilder.leere() // das Bild entsteht erst jetzt, aus Antworten, die schon im Speicher liegen
				}
				if code, x, inhalt := frage(d, etag); code == 200 {
					etag, habe = x, inhalt
				}
			}
			if habe != soll {
				t.Errorf("nach %v noch das Alte", spanne)
			}
		})
	}
}

// Beginnt die Aufzeichnung mitten im gefragten Zeitraum, nennt die Antwort den ersten Tag mit Echtzeit. Ob sie fest ist, entscheiden
// trotzdem alle gefragten Tage: Füllt sich ein früherer noch, beginnt sie später anders.
func TestGefragterZeitraumEntscheidet(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.AbTag, e.Verdichten = "2026-10-04", true
	d, l := anlagenDienst(t, e, regel{"argMax(abgeschlossen", [][]any{{"2026-10-04", uint8(1), uint8(1)}, {"2026-10-05", uint8(0), uint8(0)}, {"2026-10-06", uint8(1), uint8(1)}}},
		regel{"HAVING sum(mit) * 100", [][]any{{"2026-10-06"}}},
		regel{"GROUP BY ziel ORDER BY n DESC", [][]any{{"Aachen", uint64(3), "RE4", "DB Regio"}}})
	mux := frische.NeuerMux(frische.Lebensdauern{Abgeschlossen: time.Hour})
	d.Routen(mux)
	for _, x := range []struct{ pfad, schluessel string }{
		{"/zug?name=S19%2032005&von=2026-10-04&bis=2026-10-06", "zug|"},
		{"/linie?name=RE4%20%C2%B7%20DB%20Regio&von=2026-10-04&bis=2026-10-06", "linie|"},
		{"/muster/zusammenhang?tag=2026-10-06", "zusammenhang|"},
	} {
		for _, zu := range []uint8{0, 1} {
			l.regeln[0].zeilen[1] = []any{"2026-10-05", zu, zu}
			d.VergissTag("2026-10-05")
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest("GET", x.pfad, nil))
			if !strings.Contains(w.Body.String(), `"von":"2026-10-06"`) {
				t.Fatalf("%s: %s", x.pfad, w.Body)
			}
			lange := strings.Contains(w.Header().Get("Cache-Control"), "max-age=3600")
			for k, s := range d.allgemein {
				if strings.HasPrefix(k, x.schluessel) && (s.reife == fest) != (zu == 1) {
					t.Errorf("%s, 5.10. zu %d: Reife %v im Speicher", x.pfad, zu, s.reife)
				}
			}
			if lange != (zu == 1) {
				t.Errorf("%s, 5.10. zu %d: %s", x.pfad, zu, w.Header().Get("Cache-Control"))
			}
		}
	}
}

// Nach einer Runde des Faktenschreibers gilt keine Antwort zu einem offenen Tag weiter, feste bleiben (#41).
func TestZwischenspeicherNeueFakten(t *testing.T) {
	d, _ := anlagenDienst(t, einstellungen.Vorgaben().Editor, regel{"argMax(abgeschlossen", [][]any{{"2026-10-07", uint8(1), uint8(1)}}})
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
	e := einstellungen.Vorgaben().Editor
	e.AbTag = "2026-10-04"
	d, _ := anlagenDienst(t, e, regel{"argMax(abgeschlossen", [][]any{
		{"2026-10-04", uint8(1), uint8(1)}, {"2026-10-05", uint8(0), uint8(0)}, {"2026-10-06", uint8(1), uint8(1)}, {"2026-10-07", uint8(0), uint8(1)}}})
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
	// hat ein Tag Lücken, kommen nicht nur Nachzügler
	d.MitStationen(&beiwerkTest{stehen: true, luecken: "2026-10-07"})
	if d.reifeVon("2026-10-07", "2026-10-07") != offen || d.reifeVon("2026-10-06", "2026-10-07") != offen || d.reifeVon("2026-10-06", "2026-10-06") != fest {
		t.Error("ein Tag mit Lücken zählt wie jeder andere von gestern")
	}
	d.MitStationen(nil)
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
}

// beiwerkTest sind Stationen, deren Beiwerk sich ändert.
type beiwerkTest struct {
	stationenTest
	stand   uint64
	stehen  bool
	luecken string
}

func (b *beiwerkTest) Beiwerk() uint64            { return b.stand }
func (b *beiwerkTest) NamenStehen() bool          { return b.stehen }
func (b *beiwerkTest) MitLuecken(tag string) bool { return tag == b.luecken }

// Neue Namen, Fahrpläne und Längen verwerfen alles im Speicher. Danach gilt fünf Minuten lang nichts als fest, denn so lange kann noch
// eine Rechnung mit dem Stand davor enden, und ohne Namen nie.
func TestZwischenspeicherBeiwerk(t *testing.T) {
	d, _ := anlagenDienst(t, einstellungen.Vorgaben().Editor, regel{"argMax(abgeschlossen", [][]any{{"2026-10-06", uint8(1), uint8(1)}}})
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
	// ändert es sich, während die Antwort in den Speicher kommt, zählt das auch
	d.inSpeicher("a", beimAblegen(func() { b.stand++; d.ausSpeicher("b") }), "2026-10-06", "2026-10-06")
	if d.allgemein["a"].reife != offen {
		t.Error("eine Antwort von davor gilt als fest")
	}
}

// beimAblegen ist eine Antwort, die etwas tut, während inSpeicher ihre Größe misst.
type beimAblegen func()

func (f beimAblegen) MarshalJSON() ([]byte, error) { f(); return []byte("1"), nil }
