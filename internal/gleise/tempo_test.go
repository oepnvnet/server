package gleise

import (
	"encoding/gob"
	"errors"
	"github.com/paulmach/osm"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

func TestLiesTempo(t *testing.T) {
	for _, f := range []struct {
		wert string
		kmh  float64
		ok   bool
	}{
		{"50", 50, true},
		{" 30 ", 30, true},
		{"70 km/h", 70, true},
		{"30 mph", 48.28, true},
		{"20mph", 32.19, true},
		{"walk", 7, true},
		{"none", 130, true},
		{"DE:urban", 50, true},
		{"DE:rural", 100, true},
		{"de:motorway", 130, true},
		{"DE:zone30", 30, true},
		{"DE:zone:20", 20, true},
		{"DE:30", 30, true},
		{"DE:living_street", 10, true},
		{"DE:bicycle_road", 30, true},
		{"CH:rural", 80, true},
		{"30;50", 30, true},
		{"signals", 0, false},
		{"variable", 0, false},
		{"", 0, false},
		{"DE:sign", 0, false},
		{"-5", 0, false},
	} {
		v, ok := LiesTempo(f.wert)
		if ok != f.ok || math.Abs(v-f.kmh) > 0.01 {
			t.Errorf("%q: %.2f %v, erwartet %.2f %v", f.wert, v, ok, f.kmh, f.ok)
		}
	}
}

func merkmale(s string) osm.Tags {
	var t osm.Tags
	for _, kv := range strings.Fields(s) {
		k, v, _ := strings.Cut(kv, "=")
		t = append(t, osm.Tag{Key: k, Value: v})
	}
	return t
}

func TestTempoVon(t *testing.T) {
	for _, f := range []struct {
		schluessel, merkmale string
		kmh                  uint8
	}{
		// Straßen: maxspeed, sonst Richtung, Zonen, Art; Busse höchstens 80, auf der Autobahn 100
		{"highway", "highway=residential maxspeed=30", 30},
		{"highway", "highway=residential", 50},
		{"highway", "highway=living_street", 10},
		{"highway", "highway=service", 20},
		{"highway", "highway=primary maxspeed=100", 80},
		{"highway", "highway=secondary", 80},
		{"highway", "highway=secondary sidewalk=both", 50},
		{"highway", "highway=tertiary lit=yes", 50},
		{"highway", "highway=tertiary maxspeed:type=DE:urban", 50},
		{"highway", "highway=tertiary zone:maxspeed=DE:30", 30},
		{"highway", "highway=unclassified source:maxspeed=DE:zone30", 30},
		{"highway", "highway=primary maxspeed=signals zone:traffic=DE:urban", 50},
		{"highway", "highway=primary maxspeed:forward=70 maxspeed:backward=50", 50},
		{"highway", "highway=residential maxspeed=walk", 7},
		{"highway", "highway=motorway", 100},
		{"highway", "highway=motorway maxspeed=none", 100},
		{"highway", "highway=motorway maxspeed=80", 80},
		{"highway", "highway=trunk", 80},
		// Gleise
		{"railway", "railway=rail", 100},
		{"railway", "railway=rail maxspeed=160", 160},
		{"railway", "railway=rail maxspeed=300", 255},
		{"railway", "railway=rail service=crossover", 40},
		{"railway", "railway=subway", 70},
		{"railway", "railway=tram", 50},
		{"railway", "railway=tram maxspeed=80", 70},
		{"railway", "railway=light_rail maxspeed=80", 80},
		{"railway", "railway=narrow_gauge", 50},
	} {
		if v := TempoVon(f.schluessel, merkmale(f.merkmale)); v != f.kmh {
			t.Errorf("%s: %d km/h, erwartet %d", f.merkmale, v, f.kmh)
		}
	}
}

func TestFasseLaeufe(t *testing.T) {
	for _, f := range []struct {
		name     string
		ein, aus []Lauf
	}{
		{"gleiche zusammen", []Lauf{{100, 50}, {200, 50}, {300, 30}}, []Lauf{{300, 50}, {300, 30}}},
		{"kurzes Stück geht im längeren Nachbarn auf", []Lauf{{400, 50}, {20, 30}, {100, 70}}, []Lauf{{420, 50}, {100, 70}}},
		{"kurzes zwischen gleichen verbindet sie", []Lauf{{400, 50}, {30, 30}, {500, 50}}, []Lauf{{930, 50}}},
		{"kurzes am Anfang", []Lauf{{10, 30}, {300, 50}}, []Lauf{{310, 50}}},
		{"nur kurze bleiben ein Lauf", []Lauf{{10, 30}, {20, 50}}, []Lauf{{30, 50}}},
		{"leere fallen weg", []Lauf{{0, 30}, {300, 50}, {0, 70}}, []Lauf{{300, 50}}},
		{"nichts", nil, []Lauf{}},
	} {
		if got := FasseLaeufe(f.ein, mindestLauf); !slices.Equal(got, f.aus) {
			t.Errorf("%s: %v, erwartet %v", f.name, got, f.aus)
		}
	}
	if got := TempoListe([]Lauf{{299.6, 30}, {1000.2, 100}}); !slices.Equal(got, []int{300, 30, 1000, 100}) {
		t.Fatalf("Liste %v", got)
	}
}

// tempoNetz: Hauptstrecke West–Ost 0–1–2 mit 30 km/h bis Länge 13,05, danach 100 km/h.
func tempoNetz() *Netz {
	n := &Netz{Knoten: []Punkt{{52, 13}, {52, 13.05}, {52, 13.1}}, Arten: []string{"rail"}}
	n.nach = make([][]int32, len(n.Knoten))
	n.fuegeKante(0, 1, []Punkt{{52, 13}, {52, 13.025}, {52, 13.05}}, 0, 30)
	n.fuegeKante(1, 2, []Punkt{{52, 13.05}, {52, 13.1}}, 0, 100)
	n.baueRaster(250)
	return n
}

// Der Weg nennt das Tempo je Kante in Fahrtrichtung, mit den Teilen der ersten und letzten Kante.
func TestWegTempo(t *testing.T) {
	n := tempoNetz()
	a, b := Punkt{52, 13.01}, Punkt{52, 13.09}
	_, laenge, l, ok := n.Weg(n.Fange(a, 100, 4), n.Fange(b, 100, 4), 20000, 2)
	if !ok || len(l) != 2 || l[0].Kmh != 30 || l[1].Kmh != 100 {
		t.Fatalf("West → Ost: 30, dann 100 erwartet: %v", l)
	}
	if math.Abs(l[0].Meter-Meter(a, Punkt{52, 13.05})) > 5 || math.Abs(l[0].Meter+l[1].Meter-laenge) > 0.01 {
		t.Fatalf("Längen %v, gesamt %.0f", l, laenge)
	}
	_, _, r, _ := n.Weg(n.Fange(b, 100, 4), n.Fange(a, 100, 4), 20000, 2)
	if len(r) != 2 || r[0].Kmh != 100 || r[1].Kmh != 30 {
		t.Fatalf("Ost → West: 100, dann 30 erwartet: %v", r)
	}
	_, _, e, _ := n.Weg(n.Fange(a, 100, 4), n.Fange(Punkt{52, 13.03}, 100, 4), 20000, 2)
	if len(e) != 1 || e[0].Kmh != 30 {
		t.Fatalf("auf einer Kante: %v", e)
	}
	// Lege schreibt das Tempo zusammengefasst in die Strecke
	s, _, _ := n.Lege([]Abschnitt{{Von: "a", Nach: "b", VonP: a, NachP: b}}, Regeln{Fang: 100, Kandidaten: 4, Umweg: 1.5, FangGewicht: 2, Toleranzen: []float64{10}, Kerne: 1, Suche: 500}, nil)
	if len(s) != 1 || len(s[0].Tempo) != 4 || s[0].Tempo[1] != 30 || s[0].Tempo[3] != 100 || s[0].Tempo[0]+s[0].Tempo[2] < s[0].Meter-1 {
		t.Fatalf("Strecke %+v", s)
	}
}

// Das gespeicherte Netz behält das Tempo; ein Netz ohne Fassung (vor dem Tempo) gilt nicht.
func TestNetzDateiTempo(t *testing.T) {
	pfad := filepath.Join(t.TempDir(), "netz.gob.zst")
	f := Filter{Arten: []string{"rail"}}
	if err := SchreibeNetz(pfad, tempoNetz(), f, nil); err != nil {
		t.Fatal(err)
	}
	n, _, err := LiesNetz(pfad, f, 250)
	if err != nil || n.Kanten[0].Tempo != 30 || n.Kanten[1].Tempo != 100 {
		t.Fatalf("gelesen: %v", err)
	}
	alt := filepath.Join(t.TempDir(), "alt.gob.zst")
	if err := schreibeNetz(alt, tempoNetz(), f, nil, 0); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LiesNetz(alt, f, 250); err == nil || !strings.Contains(err.Error(), "Fassung") {
		t.Fatalf("Netz ohne Tempo muss neu gelesen werden: %v", err)
	}
}

// Der Dienst strassen fragt alle sechs Stunden, ob es etwas zu tun gibt. Dafür darf er weder das Netz (rund 6 GB) noch
// die Strecken laden: Bis zum 24.12.2026 ging der VM dabei der Speicher aus. Beide Köpfe müssen sich auch dann lesen
// lassen, wenn der Rest der Datei fehlt.
func TestKoepfeOhneInhalt(t *testing.T) {
	ordner := t.TempDir()
	pfad := filepath.Join(ordner, "netz.gob.zst")
	f := Filter{Schluessel: "highway", Arten: []string{"primary"}}
	n := tempoNetz()
	n.Arten = f.Arten
	zufall := rand.New(rand.NewPCG(1, 2))
	for range 200_000 { // unpackbare Punkte: der Inhalt füllt viele zstd-Blöcke
		n.Knoten = append(n.Knoten, Punkt{zufall.Float64() * 90, zufall.Float64() * 90})
	}
	geladen := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	if err := SchreibeNetz(pfad, n, f, []NetzQuelle{{URL: "https://example.org/a.osm.pbf", Geladen: geladen}}); err != nil {
		t.Fatal(err)
	}
	strecken := filepath.Join(ordner, "strassen.json.gz")
	d := &Datei{Fassung: Fassung, Fahrplan: "delfi abc", OSMDateien: 1, Erstellt: geladen.Add(time.Hour), Toleranzen: []float64{1, 30}}
	for i := range 20_000 {
		d.Strecken = append(d.Strecken, Strecke{Von: strconv.Itoa(i), Nach: strconv.FormatUint(zufall.Uint64(), 36)})
	}
	if err := Schreibe(strecken, d); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{pfad, strecken} { // hintere Hälfte abschneiden
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(p, info.Size()/2); err != nil {
			t.Fatal(err)
		}
	}
	q, err := LiesNetzQuellen(pfad, f)
	if err != nil || len(q) != 1 || !q[0].Geladen.Equal(geladen) {
		t.Fatalf("Quellen aus dem Kopf: %v, %v", q, err)
	}
	if _, err := LiesNetzQuellen(pfad, Filter{Schluessel: "highway", Arten: []string{"tertiary"}}); err == nil {
		t.Error("ein Netz für andere Arten darf nicht passen")
	}
	k, err := LiesDateiKopf(strecken)
	if err != nil || k.Fahrplan != d.Fahrplan || k.Fassung != Fassung || !k.Erstellt.Equal(d.Erstellt) || len(k.Toleranzen) != 2 {
		t.Fatalf("Kopf der Streckendatei: %+v, %v", k, err)
	}
}

// Netze von vor der Trennung haben Kopf und Inhalt in einer Nachricht und müssen lesbar bleiben.
func TestNetzDateiInEinemStueck(t *testing.T) {
	pfad := filepath.Join(t.TempDir(), "alt.gob.zst")
	datei, err := os.Create(pfad)
	if err != nil {
		t.Fatal(err)
	}
	z, err := zstd.NewWriter(datei)
	if err != nil {
		t.Fatal(err)
	}
	alt := struct {
		Fassung int
		Arten   []string
		Quellen []NetzQuelle
		Knoten  [][2]float32
		Kanten  []netzKante
	}{2, []string{"rail"}, []NetzQuelle{{URL: "https://example.org/a.osm.pbf"}}, [][2]float32{{50, 7}, {50.01, 7}},
		[]netzKante{{A: 0, B: 1, Tempo: 80, Punkte: [][2]float32{{50, 7}, {50.01, 7}}}}}
	if err := errors.Join(gob.NewEncoder(z).Encode(alt), z.Close(), datei.Close()); err != nil {
		t.Fatal(err)
	}
	n, q, err := LiesNetz(pfad, Filter{Arten: []string{"rail"}}, 250)
	if err != nil || len(q) != 1 || len(n.Kanten) != 1 || n.Kanten[0].Tempo != 80 {
		t.Fatalf("älteres Netz: %v, %v", q, err)
	}
}
