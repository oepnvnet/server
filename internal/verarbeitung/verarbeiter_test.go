package verarbeitung

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MobilityData/gtfs-realtime-bindings/golang/gtfs"
	"google.golang.org/protobuf/proto"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/rohspeicher"
)

var ctx = context.Background()

func testEinstellungen(t *testing.T) einstellungen.Einstellungen {
	t.Helper()
	dir := t.TempDir()
	e := einstellungen.Vorgaben()
	e.Rohspeicher.Pfad = filepath.Join(dir, "roh")
	e.Rohspeicher.WoerterbuchPfad = filepath.Join(dir, "wb")
	e.Verarbeiter.Buendelgroesse = 1000
	return e
}

func schreiberFuer(t *testing.T, e einstellungen.Einstellungen, quelle, zerlegung string) *rohspeicher.Schreiber {
	t.Helper()
	k, _ := rohspeicher.NeuerKompressor(3, nil)
	s, err := rohspeicher.NeuerSchreiber(rohspeicher.SchreiberOptionen{Wurzel: e.Rohspeicher.Pfad, Quelle: quelle, Zerlegung: zerlegung, VollstandAbstand: time.Hour, Kompressor: k})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Schliesse() })
	return s
}

func lese(t *testing.T, datei string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + datei)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func verarbeiter(t *testing.T, e einstellungen.Einstellungen, ziel datenbank.Ziel) *Verarbeiter {
	t.Helper()
	v, err := Neu(e, ziel, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func betrieb(zeit time.Time, ereignis string) rohspeicher.Datensatz {
	return rohspeicher.Datensatz{Zeit: zeit, Strom: "_betrieb", Art: rohspeicher.ArtBetrieb, Meta: map[string]string{"ereignis": ereignis}}
}

func TestVerarbeiterIRIS(t *testing.T) {
	for _, puffer := range []int64{einstellungen.Vorgaben().Verarbeiter.AufwaermenPuffer, 1} {
		t.Run(fmt.Sprint("Aufwärmpuffer ", puffer), func(t *testing.T) { pruefeIRIS(t, puffer) })
	}
}

func pruefeIRIS(t *testing.T, puffer int64) {
	e := testEinstellungen(t)
	e.Verarbeiter.AufwaermenPuffer = puffer
	s := schreiberFuer(t, e, "iris", "iris-xml")
	t0 := time.Date(2026, 10, 6, 5, 0, 0, 0, time.UTC)
	for _, d := range []rohspeicher.Datensatz{
		betrieb(t0, "start"),
		{Zeit: t0.Add(time.Second), Strom: "fchg/8000128", Art: rohspeicher.ArtAntwort, Inhalt: lese(t, "iris_fchg.xml")},
		{Zeit: t0.Add(2 * time.Second), Strom: "fchg/1", Art: rohspeicher.ArtAntwort, Inhalt: []byte("<timetable><s id=")},
		betrieb(t0.Add(3*time.Second), "start"),
		{Zeit: t0.Add(4 * time.Second), Strom: "plan/8000128/261006/05", Art: rohspeicher.ArtAntwort, Inhalt: lese(t, "iris_plan.xml")},
	} {
		if _, err := s.Schreibe(d); err != nil {
			t.Fatal(err)
		}
	}
	ziel := datenbank.NeuerSpeicher()
	if err := verarbeiter(t, e, ziel).Durchlauf(ctx, "iris"); err != nil {
		t.Fatal(err)
	}
	aenderungen := ziel.Anzahl("iris_aenderung")
	if aenderungen == 0 || ziel.Anzahl("iris_plan") == 0 || ziel.Anzahl("iris_meldung") == 0 {
		t.Fatalf("IRIS-Zeilen fehlen: %d Änderungen, %d Plan, %d Meldungen", aenderungen, ziel.Anzahl("iris_plan"), ziel.Anzahl("iris_meldung"))
	}
	if ziel.Anzahl("quarantaene") != 1 {
		t.Fatalf("%d Quarantäne-Zeilen, erwartet 1", ziel.Anzahl("quarantaene"))
	}
	var ereignisse []string
	for _, z := range ziel.Zeilen["betriebsereignis"] {
		ereignisse = append(ereignisse, z[2].(string))
	}
	if len(ereignisse) != 3 || ereignisse[0] != "start" || ereignisse[1] != "ausfall" || ereignisse[2] != "start" {
		t.Fatalf("Betriebsereignisse: %v", ereignisse)
	}
	tag, nr, ok, _ := ziel.Stand(ctx, "iris")
	if !ok || nr != 5 || !tag.Equal(time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("Stand: %s %d %v", tag, nr, ok)
	}

	// Neustart: derselbe Änderungsstand erneut darf keine Änderungen erzeugen
	if _, err := s.Schreibe(rohspeicher.Datensatz{Zeit: t0.Add(5 * time.Second), Strom: "fchg/8000128", Art: rohspeicher.ArtAntwort, Inhalt: lese(t, "iris_fchg.xml")}); err != nil {
		t.Fatal(err)
	}
	if err := verarbeiter(t, e, ziel).Durchlauf(ctx, "iris"); err != nil {
		t.Fatal(err)
	}
	if ziel.Anzahl("iris_aenderung") != aenderungen {
		t.Fatalf("nach Neustart %d statt %d Änderungen: Aufwärmen fehlt", ziel.Anzahl("iris_aenderung"), aenderungen)
	}
	if _, nr, _, _ := ziel.Stand(ctx, "iris"); nr != 6 {
		t.Fatalf("Stand nach Neustart: %d", nr)
	}
}

func TestVerarbeiterTageswechselUndQuelleOhneFormat(t *testing.T) {
	e := testEinstellungen(t)
	s := schreiberFuer(t, e, "autobahn", "keiner")
	tag1 := time.Date(2026, 10, 6, 23, 59, 0, 0, time.UTC)
	tag2 := time.Date(2026, 10, 7, 0, 1, 0, 0, time.UTC)
	s.Schreibe(betrieb(tag1, "start"))
	s.Schreibe(rohspeicher.Datensatz{Zeit: tag1.Add(time.Second), Strom: "x", Art: rohspeicher.ArtAntwort, Inhalt: []byte("{}")})
	s.Schreibe(betrieb(tag2, "stop"))
	ziel := datenbank.NeuerSpeicher()
	v := verarbeiter(t, e, ziel)
	if err := v.Durchlauf(ctx, "autobahn"); err != nil {
		t.Fatal(err)
	}
	if ziel.Anzahl("betriebsereignis") != 2 {
		t.Fatalf("%d Betriebsereignisse über zwei Tage, erwartet 2", ziel.Anzahl("betriebsereignis"))
	}
	tag, nr, _, _ := ziel.Stand(ctx, "autobahn")
	if !tag.Equal(time.Date(2026, 10, 7, 0, 0, 0, 0, time.UTC)) || nr != 1 {
		t.Fatalf("Stand nach Tageswechsel: %s %d", tag, nr)
	}
	if st := v.Staende()["autobahn"]; st.Datensaetze != 3 {
		t.Fatalf("Zähler: %+v", st)
	}
}

func TestVerarbeiterGTFSUeberspringtBekannteVersion(t *testing.T) {
	e := testEinstellungen(t)
	s := schreiberFuer(t, e, "delfi_gtfs", "zip")
	inhalt := baueGTFS(t, beispielGTFS)
	t0 := time.Date(2026, 10, 6, 6, 0, 0, 0, time.UTC)
	s.Schreibe(rohspeicher.Datensatz{Zeit: t0, Strom: "https://x/latest.zip", Art: rohspeicher.ArtAntwort, Inhalt: inhalt})
	ziel := datenbank.NeuerSpeicher()
	verarbeiter(t, e, ziel).Durchlauf(ctx, "delfi_gtfs")
	if ziel.Anzahl("gtfs_fahrtinhalt") != 2 {
		t.Fatalf("%d gtfs_fahrtinhalt", ziel.Anzahl("gtfs_fahrtinhalt"))
	}
	// gleiche Version ohne ETag erneut geliefert, neuer Verarbeiter: Versionen kommen aus dem Ziel
	s.Schreibe(rohspeicher.Datensatz{Zeit: t0.Add(6 * time.Hour), Strom: "https://x/latest.zip", Art: rohspeicher.ArtAntwort, Inhalt: inhalt})
	verarbeiter(t, e, ziel).Durchlauf(ctx, "delfi_gtfs")
	if ziel.Anzahl("gtfs_fahrtinhalt") != 2 || ziel.Anzahl("gtfs_version") != 1 {
		t.Fatalf("bekannte Version erneut eingelesen: %d gtfs_fahrtinhalt, %d Versionen", ziel.Anzahl("gtfs_fahrtinhalt"), ziel.Anzahl("gtfs_version"))
	}
	// neue Version mit denselben Fahrten, neuer Verarbeiter: Inhalte kommen aus dem Ziel und entstehen nicht neu
	neu := maps.Clone(beispielGTFS)
	neu["stops.txt"] = strings.Replace(neu["stops.txt"], "Hamburg Hbf", "Hamburg Hauptbahnhof", 1)
	s.Schreibe(rohspeicher.Datensatz{Zeit: t0.Add(7 * time.Hour), Strom: "https://x/latest.zip", Art: rohspeicher.ArtAntwort, Inhalt: baueGTFS(t, neu)})
	verarbeiter(t, e, ziel).Durchlauf(ctx, "delfi_gtfs")
	if ziel.Anzahl("gtfs_fahrtinhalt") != 2 || ziel.Anzahl("gtfs_version") != 2 || ziel.Anzahl("gtfs_fahrt") != 2 {
		t.Fatalf("neue Version: %d gtfs_fahrtinhalt, %d Versionen, %d Fahrten", ziel.Anzahl("gtfs_fahrtinhalt"), ziel.Anzahl("gtfs_version"), ziel.Anzahl("gtfs_fahrt"))
	}
}

// fehlerZiel scheitert beim ersten Schreiben in die Tabelle scheitert (auch verarbeitung_stand), danach klappt es.
type fehlerZiel struct {
	*datenbank.Speicher
	scheitert string
	versuche  int
}

func (f *fehlerZiel) Schreibe(c context.Context, tabelle string, zeilen [][]any) error {
	if tabelle == f.scheitert {
		if f.versuche++; f.versuche == 1 {
			return io.ErrUnexpectedEOF
		}
	}
	return f.Speicher.Schreibe(c, tabelle, zeilen)
}

func (f *fehlerZiel) SetzeStand(c context.Context, quelle string, tag time.Time, nr uint64, letzte time.Time) error {
	if f.scheitert == "verarbeitung_stand" {
		if f.versuche++; f.versuche == 1 {
			return io.ErrUnexpectedEOF
		}
	}
	return f.Speicher.SetzeStand(c, quelle, tag, nr, letzte)
}

// Ein Schreibfehler, nachdem andere Tabellen des Bündels schon geschrieben sind, verliert nichts und schreibt nichts
// doppelt: Der Verarbeiter läuft weiter, wie er es im Betrieb nach einem Fehler tut, bis ein Durchlauf gelingt (#98).
func TestVerarbeiterSchreibfehlerSchreibtNichtsDoppelt(t *testing.T) {
	e := testEinstellungen(t)
	e.Verarbeiter.Warten = einstellungen.Dauer(time.Millisecond)
	s := schreiberFuer(t, e, "iris", "iris-xml")
	t0 := time.Date(2026, 10, 6, 5, 0, 0, 0, time.UTC)
	s.Schreibe(betrieb(t0, "start"))
	s.Schreibe(rohspeicher.Datensatz{Zeit: t0.Add(time.Second), Strom: "fchg/8000128", Art: rohspeicher.ArtAntwort, Inhalt: lese(t, "iris_fchg.xml")})
	s.Schreibe(rohspeicher.Datensatz{Zeit: t0.Add(2 * time.Second), Strom: "plan/8000128/261006/05", Art: rohspeicher.ArtAntwort, Inhalt: lese(t, "iris_plan.xml")})
	sauber := datenbank.NeuerSpeicher()
	if err := verarbeiter(t, e, sauber).Durchlauf(ctx, "iris"); err != nil {
		t.Fatal(err)
	}
	// iris_aenderung steht nach iris_plan im Bündel, verarbeitung_stand ganz am Ende
	for _, tabelle := range []string{"iris_aenderung", "verarbeitung_stand"} {
		t.Run(tabelle, func(t *testing.T) {
			ziel := &fehlerZiel{Speicher: datenbank.NeuerSpeicher(), scheitert: tabelle}
			for i := 0; ; i++ {
				if i == 3 {
					t.Fatal("kein Durchlauf gelingt")
				}
				if verarbeiter(t, e, ziel).Durchlauf(ctx, "iris") == nil {
					break
				}
			}
			if ziel.versuche < 2 {
				t.Fatalf("%s wurde %d-mal geschrieben; der Test braucht einen Fehler", tabelle, ziel.versuche)
			}
			for tab, zeilen := range sauber.Zeilen {
				if len(ziel.Zeilen[tab]) != len(zeilen) {
					t.Errorf("%s: %d Zeilen, ohne Fehler %d", tab, len(ziel.Zeilen[tab]), len(zeilen))
				}
			}
		})
	}
}

// folgeZiel merkt sich, in welcher Folge die Tabellen geschrieben werden.
type folgeZiel struct {
	*datenbank.Speicher
	folge []string
}

func (f *folgeZiel) Schreibe(_ context.Context, tabelle string, _ [][]any) error {
	f.folge = append(f.folge, tabelle)
	return nil
}

// Wer eine Meldung aus IRIS sieht, findet auch ihren Plan: Er steht im Bündel davor.
func TestBuendelSchreibtDenPlanZuerst(t *testing.T) {
	ziel := &folgeZiel{Speicher: datenbank.NeuerSpeicher()}
	b := verarbeiter(t, testEinstellungen(t), ziel).neuerZustand("iris").buendel
	b.max = 100
	for _, tabelle := range []string{"iris_meldung", "iris_aenderung", "iris_plan", "betriebsereignis"} {
		if err := b.Fuege(tabelle, "x"); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.leere(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ziel.folge, []string{"iris_plan", "betriebsereignis", "iris_aenderung", "iris_meldung"}) {
		t.Errorf("Folge %v", ziel.folge)
	}
}

// gtfsrtFeed baut einen Feed mit den Fahrten; je Fahrt ein Halt mit der Verspätung.
func gtfsrtFeed(t *testing.T, zeit time.Time, fahrten map[string]int32) []byte {
	t.Helper()
	ts := uint64(zeit.Unix())
	f := &gtfs.FeedMessage{Header: &gtfs.FeedHeader{GtfsRealtimeVersion: proto.String("2.0"), Timestamp: &ts}}
	for _, id := range slices.Sorted(maps.Keys(fahrten)) {
		f.Entity = append(f.Entity, &gtfs.FeedEntity{Id: proto.String(id), TripUpdate: &gtfs.TripUpdate{
			Trip: &gtfs.TripDescriptor{TripId: proto.String(id), StartDate: proto.String(zeit.Format("20060102")), RouteId: proto.String("R")},
			StopTimeUpdate: []*gtfs.TripUpdate_StopTimeUpdate{
				{StopSequence: proto.Uint32(1), StopId: proto.String("S1"), Departure: &gtfs.TripUpdate_StopTimeEvent{Delay: proto.Int32(fahrten[id])}},
			},
		}})
	}
	b, err := proto.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Neustarts mitten in einer Aufnahme schreiben dieselben Zeilen wie ein Lauf ohne Neustart (#99). Die Fahrt T1 fehlt
// in der letzten Antwort vor dem Neustart und kommt danach unverändert wieder; nur das gesicherte Gedächtnis weiß,
// dass sie schon geschrieben ist. Der zweite Neustart beginnt bei einer älteren Sicherung (Stand weiter als sie) und
// über einen Tageswechsel.
func TestVerarbeiterNeustartSchreibtNurAenderungen(t *testing.T) {
	e := testEinstellungen(t)
	e.Verarbeiter.GedaechtnisPfad = t.TempDir()
	e.Verarbeiter.GedaechtnisAbstand = einstellungen.Dauer(time.Hour) // nur die erste Sicherung je Verarbeiter
	s := schreiberFuer(t, e, "vbb_rt", "keiner")
	t0 := time.Date(2026, 10, 6, 23, 50, 0, 0, time.UTC)
	antwort := func(i int, fahrten map[string]int32) rohspeicher.Datensatz {
		z := t0.Add(time.Duration(i) * 5 * time.Minute)
		return rohspeicher.Datensatz{Zeit: z, Strom: "https://x/rt", Art: rohspeicher.ArtAntwort, Inhalt: gtfsrtFeed(t, t0, fahrten)}
	}
	teile := [][]rohspeicher.Datensatz{
		{antwort(0, map[string]int32{"T1": 60, "T2": 0})},
		{antwort(1, map[string]int32{"T2": 0})},                                                             // T1 fehlt
		{antwort(2, map[string]int32{"T1": 60, "T2": 0}), antwort(3, map[string]int32{"T1": 120, "T2": 0})}, // ab 00:00 am 07.10.
	}
	ziel := datenbank.NeuerSpeicher()
	for _, teil := range teile {
		for _, d := range teil {
			if _, err := s.Schreibe(d); err != nil {
				t.Fatal(err)
			}
		}
		if err := verarbeiter(t, e, ziel).Durchlauf(ctx, "vbb_rt"); err != nil {
			t.Fatal(err)
		}
	}
	ohne := testEinstellungen(t)
	ohne.Rohspeicher = e.Rohspeicher
	durchgehend := datenbank.NeuerSpeicher()
	if err := verarbeiter(t, ohne, durchgehend).Durchlauf(ctx, "vbb_rt"); err != nil {
		t.Fatal(err)
	}
	for _, tab := range []string{"echtzeit_aenderung", "echtzeit_fahrt"} {
		if len(durchgehend.Zeilen[tab]) == 0 || !reflect.DeepEqual(ziel.Zeilen[tab], durchgehend.Zeilen[tab]) {
			t.Errorf("%s mit Neustarts:\n%v\nohne Neustart:\n%v", tab, ziel.Zeilen[tab], durchgehend.Zeilen[tab])
		}
	}
}

// Jeder Parser mit Gedächtnis kommt aus der Sicherung so zurück, wie er war.
func TestGedaechtnisJedesFormat(t *testing.T) {
	ordner := t.TempDir()
	for _, format := range einstellungen.Formate {
		p, ok := parserFuer(format).(merkend)
		if !ok {
			continue
		}
		for i, f := range p.gedaechtnis() {
			k := fmt.Sprint(format, i)
			switch v := f.(type) {
			case *map[string]uint64:
				*v = map[string]uint64{k: 1 << 63, "": 7}
			case *map[string]map[uint64]uint64:
				*v = map[string]map[uint64]uint64{"20261006": {schluessel(k): 3}, "20261007": {}}
			case *map[uint64]uint64:
				*v = map[uint64]uint64{schluessel(k): 1 << 63, 0: 7}
			case *map[uint64]string:
				*v = map[uint64]string{schluessel(k): "20261006"}
			case *bestand:
				*v = bestand{k: {"a": 9}}
			case *map[string]string:
				*v = map[string]string{k: "20261006"}
			case *map[string][2]float32:
				*v = map[string][2]float32{k: {48.4, -9.9}}
			case *string:
				*v = k
			default:
				t.Fatalf("%s: Feld %T", format, f)
			}
		}
		tag := time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC)
		if err := sichereGedaechtnis(ordner, "q", format, tag, 42, p); err != nil {
			t.Fatal(err)
		}
		neu := parserFuer(format).(merkend)
		k, ok, err := ladeGedaechtnis(ordner, "q", format, neu, func(gedaechtnisKopf) bool { return true })
		if err != nil || !ok || k.Nr != 42 || !k.Tag.Equal(tag) {
			t.Fatalf("%s: %+v %v %v", format, k, ok, err)
		}
		if !reflect.DeepEqual(p.gedaechtnis(), neu.gedaechtnis()) {
			t.Errorf("%s: %v statt %v", format, neu.gedaechtnis(), p.gedaechtnis())
		}
		if _, ok, _ := ladeGedaechtnis(ordner, "q", format+"x", parserFuer(format).(merkend), func(gedaechtnisKopf) bool { return true }); ok {
			t.Errorf("%s: Sicherung eines anderen Formats gilt", format)
		}
	}
}

func TestJedesFormatHatParserUndTabellen(t *testing.T) {
	for _, f := range einstellungen.Formate {
		if p := parserFuer(f); (p == nil) != (f == "") {
			t.Errorf("Format %q: Parser %T", f, p)
		}
	}
	for f, tabellen := range kontextTabellen {
		if parserFuer(f) == nil {
			t.Errorf("Neuaufbau kennt Format %q, der Verarbeiter nicht", f)
		}
		for _, tab := range tabellen {
			if !slices.Contains(datenbank.Spalten[tab], "quelle") || !slices.Contains(datenbank.Spalten[tab], "abgerufen") {
				t.Errorf("Tabelle %s braucht quelle und abgerufen für den Neuaufbau", tab)
			}
		}
	}
}

func TestProfilNurWennEingeschaltet(t *testing.T) {
	for _, profil := range []bool{false, true} {
		e := testEinstellungen(t)
		e.Verarbeiter.Profil = profil
		h := verarbeiter(t, e, datenbank.NeuerSpeicher()).Handler()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/debug/pprof/heap", nil))
		if (w.Code == 200) != profil {
			t.Errorf("profil=%v: Status %d", profil, w.Code)
		}
		w = httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/metrics", nil))
		if !strings.Contains(w.Body.String(), "go_memstats_heap_inuse_bytes") {
			t.Error("Go-Laufzeitmetriken fehlen")
		}
	}
}

func TestGrosseQuelleWirdErkannt(t *testing.T) {
	e := testEinstellungen(t)
	e.Verarbeiter.GrossAb = 1000
	t0 := time.Date(2026, 10, 6, 5, 0, 0, 0, time.UTC)
	for quelle, groesse := range map[string]int{"stada": 2000, "ris_stations": 10} {
		s := schreiberFuer(t, e, quelle, "keiner")
		s.Schreibe(rohspeicher.Datensatz{Zeit: t0, Strom: "u", Art: rohspeicher.ArtAntwort, Inhalt: []byte(strings.Repeat("x", groesse))})
	}
	v := verarbeiter(t, e, datenbank.NeuerSpeicher())
	for quelle, gross := range map[string]bool{"stada": true, "ris_stations": false, "openstation_netex": true} {
		z := v.neuerZustand(quelle)
		if err := v.durchlauf(ctx, z); err != nil {
			t.Fatal(err)
		}
		z.schliesse()
		if z.gross != gross {
			t.Errorf("%s: gross = %v, erwartet %v", quelle, z.gross, gross)
		}
	}
}

type zaehlParser struct{ n map[string]int }

func (p *zaehlParser) Verarbeite(k Kontext, _ Ausgabe) error {
	p.n[k.Datensatz.Strom]++
	return nil
}

func TestAufwaermenNurLetzterGrosserJeStrom(t *testing.T) {
	e := testEinstellungen(t)
	e.Verarbeiter.AufwaermenPuffer = 50
	s := schreiberFuer(t, e, "stada", "keiner")
	t0 := time.Date(2026, 10, 6, 5, 0, 0, 0, time.UTC)
	for i, strom := range []string{"gross", "gross", "gross", "a", "b", "c"} {
		groesse := 30
		if strom == "gross" {
			groesse = 100
		}
		s.Schreibe(rohspeicher.Datensatz{Zeit: t0.Add(time.Duration(i) * time.Second), Strom: strom, Art: rohspeicher.ArtAntwort, Inhalt: []byte(strings.Repeat(strom[:1], groesse+i))})
	}
	ziel := datenbank.NeuerSpeicher()
	ziel.SetzeStand(ctx, "stada", t0.Truncate(24*time.Hour), 6, time.Time{}) // alles schon verarbeitet: nur überspringen
	v := verarbeiter(t, e, ziel)
	z := v.neuerZustand("stada")
	p := &zaehlParser{n: map[string]int{}}
	z.parser = p
	if err := v.durchlauf(ctx, z); err != nil {
		t.Fatal(err)
	}
	z.schliesse()
	if p.n["gross"] != 1 || p.n["a"] != 1 || p.n["b"] != 1 || p.n["c"] != 1 {
		t.Fatalf("aufgewärmt: %v; erwartet je Strom einmal", p.n)
	}
}
