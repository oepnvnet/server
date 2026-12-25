package quellen

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/abruf"
	"github.com/oepnvnet/server/internal/einstellungen"
)

func vorlageEinst() einstellungen.Quelle {
	q := einstellungen.NeueQuelleVorlage()
	q.Art = "vorlage"
	q.IndexURL = "https://autobahn.test/o/autobahn/"
	q.IndexMuster = `"(A[0-9][^"]*)"`
	q.URLs = []string{"https://autobahn.test/o/autobahn/{schluessel}/services/roadworks", "https://autobahn.test/o/autobahn/{schluessel}/services/closure"}
	return q
}

func TestVorlageBildetURLsAusDerUebersicht(t *testing.T) {
	h := &testHoler{antworten: map[string]abruf.Ergebnis{"https://autobahn.test/o/autobahn/": {Status: 200, Inhalt: []byte(`{"roads":["A1","A60 ","A1"]}`)}}}
	q, err := NeuVorlage(vorlageEinst(), h)
	if err != nil {
		t.Fatal(err)
	}
	a, err := q.Anfragen(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var urls []string
	for _, x := range a {
		urls = append(urls, x.URL)
		if x.Strom != x.URL {
			t.Fatalf("Strom soll die URL sein: %+v", x)
		}
	}
	want := "https://autobahn.test/o/autobahn/A1/services/roadworks,https://autobahn.test/o/autobahn/A1/services/closure,https://autobahn.test/o/autobahn/A60%20/services/roadworks,https://autobahn.test/o/autobahn/A60%20/services/closure"
	if strings.Join(urls, ",") != want {
		t.Fatalf("URLs:\n%s\nerwartet:\n%s", strings.Join(urls, ","), want)
	}
}

func TestVorlageLaedtUebersichtNachAbstand(t *testing.T) {
	h := &testHoler{antworten: map[string]abruf.Ergebnis{"https://autobahn.test/o/autobahn/": {Status: 200, Inhalt: []byte(`{"roads":["A1"]}`)}}}
	e := vorlageEinst()
	e.IndexAbstand = einstellungen.Dauer(30 * time.Minute)
	q, _ := NeuVorlage(e, h)
	jetzt := time.Date(2026, 10, 6, 10, 0, 0, 0, time.UTC)
	q.Anfragen(ctx, jetzt)
	q.Anfragen(ctx, jetzt.Add(20*time.Minute))
	q.Anfragen(ctx, jetzt.Add(31*time.Minute))
	if len(h.aufrufe) != 2 {
		t.Fatalf("erwartet 2 Abrufe der Übersicht, bekam %d", len(h.aufrufe))
	}
}

type erfolgsHoler struct {
	testHoler
	erfolgreich map[string]bool
}

func (h *erfolgsHoler) Erfolgreich(strom string) bool { return h.erfolgreich[strom] }

func TestVorlageNurNeue(t *testing.T) {
	h := &erfolgsHoler{
		testHoler:   testHoler{antworten: map[string]abruf.Ergebnis{"https://dwd.test/cap/": {Status: 200, Inhalt: []byte(`<a href="Z_CAP_1_DE.zip">x</a> <a href="Z_CAP_2_DE.zip">y</a> <a href="Z_CAP_LATEST_DE.zip">z</a>`)}}},
		erfolgreich: map[string]bool{"https://dwd.test/cap/Z_CAP_1_DE.zip": true},
	}
	e := einstellungen.NeueQuelleVorlage()
	e.Art = "vorlage"
	e.IndexURL = "https://dwd.test/cap/"
	e.IndexMuster = `href="(Z_CAP_[0-9]+_DE\.zip)"`
	e.URLs = []string{"https://dwd.test/cap/{schluessel}"}
	e.NurNeue = true
	q, _ := NeuVorlage(e, h)
	a, err := q.Anfragen(ctx, time.Now())
	if err != nil || len(a) != 1 || a[0].URL != "https://dwd.test/cap/Z_CAP_2_DE.zip" {
		t.Fatalf("nur die neue Datei erwartet, bekam %+v, %v", a, err)
	}
}

func TestVorlageOhneTrefferMeldetFehler(t *testing.T) {
	h := &testHoler{antworten: map[string]abruf.Ergebnis{"https://autobahn.test/o/autobahn/": {Status: 200, Inhalt: []byte(`{"roads":[]}`)}}}
	q, _ := NeuVorlage(vorlageEinst(), h)
	if _, err := q.Anfragen(ctx, time.Now()); err == nil || !strings.Contains(err.Error(), "index_muster") {
		t.Fatalf("erwartet Hinweis auf index_muster, bekam %v", err)
	}
}

const irisStationen = `<stations>
<station p="1|2" meta="8011160" name="Berlin Hbf" eva="8098160" ds100="BL" db="true" creationts="x"/>
<station name="A Haslohfurth, Norderstedt" eva="388002" ds100="D388002" db="false" creationts="x"/>
<station name="Frankfurt(Main)Hbf" eva="8000105" ds100="FF" db="true" creationts="x"/>
</stations>`

func TestIRISBahnhofslisteAusIRIS(t *testing.T) {
	h := &testHoler{antworten: map[string]abruf.Ergebnis{"https://iris.test/v1/station/*": {Status: 200, Inhalt: []byte(irisStationen)}}}
	e := irisEinst()
	e.Bahnhofsliste = []string{"iris"}
	e.ProTakt = 10
	e.PlanVorlaufStunden = 0
	a, err := NeuIRIS(e, h).Anfragen(ctx, time.Date(2026, 10, 6, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(nurFchg(a), ","); got != "fchg/8000105,fchg/8098160" {
		t.Fatalf("Filter db: %s", got)
	}
	e.Bahnhofsfilter = "alle"
	a, _ = NeuIRIS(e, h).Anfragen(ctx, time.Date(2026, 10, 6, 10, 0, 0, 0, time.UTC))
	if got := strings.Join(nurFchg(a), ","); got != "fchg/388002,fchg/8000105,fchg/8098160" {
		t.Fatalf("Filter alle: %s", got)
	}
}

func nurFchg(a []abruf.Anfrage) []string {
	var s []string
	for _, x := range a {
		if strings.HasPrefix(x.Strom, "fchg/") {
			s = append(s, x.Strom)
		}
	}
	return s
}

// etagHoler antwortet 304, sobald eine Anfrage bedingt sein darf, wie ein Server mit bekanntem ETag.
type etagHoler struct {
	inhalt   []byte
	anfragen []abruf.Anfrage
}

func (h *etagHoler) Hole(_ context.Context, a abruf.Anfrage) (abruf.Ergebnis, error) {
	h.anfragen = append(h.anfragen, a)
	if !a.Unbedingt {
		return abruf.Ergebnis{Status: 304, Unveraendert: true}, nil
	}
	return abruf.Ergebnis{Status: 200, Inhalt: h.inhalt}, nil
}

func TestVorlageNachNeustartOhneETag(t *testing.T) {
	h := &etagHoler{inhalt: []byte(`{"roads":["A1"]}`)}
	q, _ := NeuVorlage(vorlageEinst(), h)
	a, err := q.Anfragen(ctx, time.Now())
	if err != nil || len(a) != 2 {
		t.Fatalf("erster Abruf nach Neustart muss die Übersicht vollständig laden: %+v, %v", a, err)
	}
	if !h.anfragen[0].Unbedingt {
		t.Fatal("erste Übersicht muss ohne ETag angefragt werden")
	}
}

func TestIRISStationslisteNachNeustartOhneETag(t *testing.T) {
	h := &etagHoler{inhalt: []byte(irisStationen)}
	e := irisEinst()
	e.Bahnhofsliste = []string{"iris"}
	e.PlanVorlaufStunden = 0
	if _, err := NeuIRIS(e, h).Anfragen(ctx, time.Now()); err != nil {
		t.Fatalf("Stationsliste nach Neustart: %v", err)
	}
}

type versuchsHoler struct {
	testHoler
	versuch map[string]time.Time
}

func (h *versuchsHoler) LetzterVersuch(strom string) time.Time { return h.versuch[strom] }

func TestVorlageRotiertNachLetztemVersuch(t *testing.T) {
	jetzt := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)
	h := &versuchsHoler{
		testHoler: testHoler{antworten: map[string]abruf.Ergebnis{"https://ris.test/stada": {Status: 200, Inhalt: []byte(`"number":8000001,"geographicCoordinates" "number":8000002,"geographicCoordinates" "number":8000003,"geographicCoordinates"`)}}},
		versuch: map[string]time.Time{
			"https://ris.test/platforms/8000001": jetzt.Add(-time.Hour),
			"https://ris.test/platforms/8000003": jetzt.Add(-48 * time.Hour),
		},
	}
	e := einstellungen.NeueQuelleVorlage()
	e.Art = "vorlage"
	e.IndexURL = "https://ris.test/stada"
	e.IndexMuster = `"number":([0-9]{7}),"geographicCoordinates"`
	e.URLs = []string{"https://ris.test/platforms/{schluessel}"}
	e.Rotieren = true
	e.ProTakt = 2
	q, _ := NeuVorlage(e, h)
	a, err := q.Anfragen(ctx, jetzt)
	if err != nil {
		t.Fatal(err)
	}
	var urls []string
	for _, x := range a {
		urls = append(urls, x.URL)
	}
	// nie versucht zuerst, dann der älteste Versuch
	if strings.Join(urls, ",") != "https://ris.test/platforms/8000002,https://ris.test/platforms/8000003" {
		t.Fatalf("Rotation: %v", urls)
	}
}

func TestVorlageRotiertOhneGedaechtnisReihum(t *testing.T) {
	h := &testHoler{antworten: map[string]abruf.Ergebnis{"https://ris.test/stada": {Status: 200, Inhalt: []byte(`"number":8000001,"geographicCoordinates" "number":8000002,"geographicCoordinates" "number":8000003,"geographicCoordinates"`)}}}
	e := einstellungen.NeueQuelleVorlage()
	e.Art = "vorlage"
	e.IndexURL = "https://ris.test/stada"
	e.IndexMuster = `"number":([0-9]{7}),"geographicCoordinates"`
	e.URLs = []string{"https://ris.test/p/{schluessel}"}
	e.Rotieren = true
	e.ProTakt = 2
	q, _ := NeuVorlage(e, h)
	a1, _ := q.Anfragen(ctx, time.Now())
	a2, _ := q.Anfragen(ctx, time.Now())
	if len(a1) != 2 || len(a2) != 2 || a1[0].URL != "https://ris.test/p/8000001" || a2[0].URL != "https://ris.test/p/8000003" || a2[1].URL != "https://ris.test/p/8000001" {
		t.Fatalf("reihum: %+v / %+v", a1, a2)
	}
}
