package rekonstruktion

import (
	"context"
	"errors"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/absturz"
	"github.com/oepnvnet/server/internal/einstellungen"
)

func vorgabeRegeln() (Zuordnungsregeln, error) {
	p, err := NeuerEchtzeitplan(einstellungen.Vorgaben().Auskunft)
	return p.Regeln, err
}

func TestEchtzeitplanAusEinstellungen(t *testing.T) {
	e := einstellungen.Vorgaben().Auskunft
	e.FahrplanQuelle = "delfi_gtfs" // anderer Wert als die Vorgabe
	p, err := NeuerEchtzeitplan(e)
	if err != nil {
		t.Fatal(err)
	}
	// Fahrplan delfi_gtfs: gtfs.de passt direkt, DELFI-Original wird zugeordnet
	if !slices.Equal(p.Namen(), e.EchtzeitVorrang) || p.Quellen[0].Direkt || !p.Quellen[3].Direkt || p.Quellen[1].Halte != "delfi_original_gtfs" || p.Quellen[1].Strom != "vbb.de" {
		t.Fatalf("Plan: %+v", p.Quellen)
	}
	if q := p.Quellen[4]; !q.IRIS || q.Direkt || len(q.Kategorien) != 0 || !slices.Equal(q.Klassen, []string{"zug", "sbahn"}) {
		t.Fatalf("IRIS: %+v", q)
	}
	e.FahrplanQuelle = "delfi_original_gtfs"
	if p, _ = NeuerEchtzeitplan(e); !p.Quellen[0].Direkt || p.Quellen[3].Direkt {
		t.Fatalf("Plan auf DELFI-Original: %+v", p.Quellen)
	}
	if p.Regeln.Toleranz != 90 || p.Regeln.Spaet != 3*3600 || p.Regeln.Umkreis != 300 {
		t.Fatalf("Regeln: %+v", p.Regeln)
	}
}

func TestVorrangJeFahrt(t *testing.T) {
	p := testPlan(t)
	z := NeueZeitleiste(testTag)
	z.SetzeVorrang([]string{"hoch", "tief"})
	basis := testTag.Basis(p.Zone)
	t0 := uint32(zeit(p, 7, 50))
	z.Fuege(p, "tief", 0, []uint32{2}, []uint32{t0}, []int64{zeit(p, 8, 20)}, []int64{0}, []uint8{0}, []uint8{0})
	if z.QuelleVon(0) != "tief" {
		t.Fatalf("erste Quelle: %q", z.QuelleVon(0))
	}
	z.Fuege(p, "hoch", 0, []uint32{2}, []uint32{t0 + 60}, []int64{zeit(p, 8, 12)}, []int64{0}, []uint8{0}, []uint8{0})
	z.Fuege(p, "tief", 0, []uint32{2}, []uint32{t0 + 120}, []int64{zeit(p, 8, 30)}, []int64{0}, []uint8{0}, []uint8{0})
	var l Lage
	z.Lage(p, 0, basis, Ist, &l)
	n, _ := z.Umfang()
	if z.QuelleVon(0) != "hoch" || l.An[1] != zeit(p, 8, 12) || n != 1 || z.Verdraengt()["tief"] != 2 {
		t.Fatalf("Quelle %q, An %v, %d Änderungen, gewichen %v", z.QuelleVon(0), l.An, n, z.Verdraengt())
	}
}

func TestBildeHalt(t *testing.T) {
	p := testPlan(t)
	r, _ := vorgabeRegeln()
	menge := p.bildeHalt(FremderHalt{ID: "B1"}, r)
	slices.Sort(menge)
	if !slices.Equal(menge, []int32{1, 2, 5}) {
		t.Fatalf("gleiche ID: Station mit Bahnsteigen erwartet, %v", menge)
	}
	menge = p.bildeHalt(FremderHalt{ID: "x", Name: "Bahnhof", Lat: 52.1003, Lon: 13.0}, r)
	slices.Sort(menge)
	if !slices.Equal(menge, []int32{1, 2, 5}) {
		t.Fatalf("Name und Umkreis: %v (Ecke liegt 205 m entfernt mit anderem Namen)", menge)
	}
	// dieselbe Haltestelle unter zweiter ID ohne Station (DELFI-Original): gleiche ID plus Umkreis
	p.Halte = append(p.Halte, Halt{ID: "B9", Name: "Bahnhof", Lat: 52.1, Lon: 13.0, Station: -1})
	p.hg = nil
	menge = p.bildeHalt(FremderHalt{ID: "B1", Name: "Bahnhof", Lat: 52.1, Lon: 13.0}, r)
	if !slices.Contains(menge, int32(len(p.Halte)-1)) || !slices.Contains(menge, 1) {
		t.Fatalf("gleiche ID und zweite ID am selben Ort erwartet: %v", menge)
	}
	r.Umkreis, r.UmkreisOhneNamen = 20, 0
	if m := p.bildeHalt(FremderHalt{ID: "x", Name: "Bahnhof", Lat: 52.1003, Lon: 13.0}, r); len(m) != 0 {
		t.Fatalf("Umkreis 20 m: %v", m)
	}
	r.Umkreis, r.UmkreisOhneNamen = 300, 250
	if m := p.bildeHalt(FremderHalt{ID: "x", Name: "Irgendwo", Lat: 52.1, Lon: 13.0025}, r); !slices.Contains(m, 6) {
		t.Fatalf("ohne Namen im Umkreis 250 m: %v", m)
	}
}

func TestFindeFahrt(t *testing.T) {
	p := testPlan(t)
	r, _ := vorgabeRegeln()
	basis := testTag.Basis(p.Zone)
	halte := map[string][]int32{"a": {0}, "c": {3}}
	gesucht := make([]bool, len(p.Halte))
	gesucht[0] = true
	index, _ := baueIndex(p, testTag, gesucht, 2)
	soll := &FremdeFahrt{Linie: "RE 5", Halte: []FremdeHaltzeit{{Seq: 1, StopID: "a", An: uhr(8, 0), Ab: uhr(8, 0)}, {Seq: 2, StopID: "c", An: uhr(8, 30), Ab: uhr(8, 30)}}}

	zu, erg := finde(p, punkte(nil, soll, halte, basis, r.Pruefhalte), index, basis, r, "")
	if erg != ergebnisZugeordnet || zu.f != 0 {
		t.Fatalf("Soll 8:00/8:30: F1 erwartet, %v %v", zu, erg)
	}
	r.Toleranz = 600 // F5 (8:05/8:20) passt jetzt auch, liegt aber 5 min weiter weg als F1
	if zu, erg = finde(p, punkte(nil, soll, halte, basis, r.Pruefhalte), index, basis, r, ""); erg != ergebnisZugeordnet || zu.f != 0 {
		t.Fatalf("Toleranz 10 min, Abstand 5 min: F1 erwartet, %v %v", zu, erg)
	}
	r.Abstand = 600
	if _, erg = finde(p, punkte(nil, soll, halte, basis, r.Pruefhalte), index, basis, r, ""); erg != ergebnisMehrdeutig {
		t.Fatalf("Toleranz 10 min: mehrdeutig erwartet, %v", erg)
	}
	if zu, erg = finde(p, punkte(nil, soll, halte, basis, r.Pruefhalte), index, basis, r, "RE 5"); erg != ergebnisZugeordnet || zu.f != 4 {
		t.Fatalf("Linie entscheidet: F5 erwartet, %v %v", zu, erg)
	}

	// flache Sollfahrt (8:00 an A und C): nur die erste Abfahrt zählt
	r, _ = vorgabeRegeln()
	flach := &FremdeFahrt{Linie: "RE 5", Halte: []FremdeHaltzeit{{Seq: 1, StopID: "a", An: uhr(8, 0), Ab: uhr(8, 0)}, {Seq: 2, StopID: "c", An: uhr(8, 0), Ab: uhr(8, 0)}}}
	if pk := punkte(nil, flach, halte, basis, r.Pruefhalte); len(pk) != 1 || pk[0].soll != int64(uhr(8, 0)) {
		t.Fatalf("flache Sollfahrt: ein Prüfhalt erwartet, %+v", pk)
	}
	if zu, erg = finde(p, punkte(nil, flach, halte, basis, r.Pruefhalte), index, basis, r, ""); erg != ergebnisZugeordnet || zu.f != 0 {
		t.Fatalf("flache Sollfahrt 8:00: F1 erwartet, %v %v", zu, erg)
	}

	// nur Prognosen: A 8:03, C 8:33 – F1 mit 3 min, F5 mit −2 und +13 min
	r, _ = vorgabeRegeln()
	zeilen := []fremdeZeile{{stop: "a", t: 1, ab: zeit(p, 8, 3)}, {stop: "c", t: 1, an: zeit(p, 8, 33)}}
	if _, erg = finde(p, punkte(zeilen, nil, halte, basis, r.Pruefhalte), index, basis, r, ""); erg != ergebnisMehrdeutig {
		t.Fatalf("Drift 20 min: mehrdeutig erwartet, %v", erg)
	}
	r.Drift = 300
	if zu, erg = finde(p, punkte(zeilen, nil, halte, basis, r.Pruefhalte), index, basis, r, ""); erg != ergebnisZugeordnet || zu.f != 0 || zu.delta != 180 {
		t.Fatalf("Drift 5 min: F1 mit 3 min erwartet, %v %v", zu, erg)
	}
	r.Mindesthalte = 3
	if _, erg = finde(p, punkte(zeilen, nil, halte, basis, r.Pruefhalte), index, basis, r, ""); erg != ergebnisZugeordnet {
		t.Fatalf("Mindesthalte über Zahl der Punkte: alle Punkte genügen, %v", erg)
	}
	if _, erg = finde(p, punkte(zeilen, nil, map[string][]int32{}, basis, r.Pruefhalte), index, basis, r, ""); erg != ergebnisOhneHalte {
		t.Fatalf("ohne bekannte Halte: %v", erg)
	}
}

type fremdTestLader struct {
	halte    []FremderHalt
	fahrten  map[string]*FremdeFahrt
	abrufe   int
	stichtag time.Time
}

func (l *fremdTestLader) FremdeHalte(_ context.Context, _ string, ids []string, stichtag time.Time) ([]FremderHalt, error) {
	l.stichtag = stichtag
	var aus []FremderHalt
	for _, h := range l.halte {
		if slices.Contains(ids, h.ID) {
			aus = append(aus, h)
		}
	}
	return aus, nil
}

func (l *fremdTestLader) FremdeLinien(_ context.Context, _, _ string, routen []string, _ time.Time) (map[string]string, error) {
	return map[string]string{"r1": "RE1"}, nil
}

func (l *fremdTestLader) FremdeFahrten(_ context.Context, _, _ string, trips []string, _ time.Time) (map[string]*FremdeFahrt, error) {
	l.abrufe++
	aus := map[string]*FremdeFahrt{}
	for _, t := range trips {
		if f := l.fahrten[t]; f != nil {
			aus[t] = f
		}
	}
	return aus, nil
}

func TestOrdneZu(t *testing.T) {
	p := testPlan(t)
	r, _ := vorgabeRegeln()
	l := &fremdTestLader{
		halte: []FremderHalt{{ID: "fa", Name: "Anfang", Lat: 52.0002, Lon: 13.0}, {ID: "fb", Name: "Bahnhof", Lat: 52.1, Lon: 13.0}, {ID: "fc", Name: "Christusplatz", Lat: 52.2, Lon: 13.0002}},
		fahrten: map[string]*FremdeFahrt{"X": {Linie: "RE1", Halte: []FremdeHaltzeit{
			{Seq: 5, StopID: "fa", An: uhr(8, 0), Ab: uhr(8, 0)}, {Seq: 6, StopID: "fb", An: uhr(8, 10), Ab: uhr(8, 10)}, {Seq: 7, StopID: "fc", An: uhr(8, 30), Ab: uhr(8, 30)}}}},
	}
	q := Echtzeitquelle{Name: "fremd", Halte: "fremd_gtfs", Fahrten: "fremd_gtfs"}
	z := NeueZeitleiste(testTag)
	t0 := uint32(zeit(p, 7, 55))
	neu := map[string][]fremdeZeile{
		"X": {{stop: "fb", seq: 6, t: t0, an: zeit(p, 8, 14), anV: 240, mitAnV: true}},
		"Y": {{stop: "unbekannt", seq: 1, t: t0}},
	}
	if err := z.ordneZu(context.Background(), p, q, r, neu, t0, l); err != nil {
		t.Fatal(err)
	}
	// Halte und Fahrten kommen aus der Fassung, die zu Beginn des Betriebstags (+ zuordnung_fassung) galt
	if want := time.Unix(testTag.Basis(p.Zone), 0); !l.stichtag.Equal(want) {
		t.Fatalf("Stichtag %v, erwartet %v", l.stichtag, want)
	}
	var lage Lage
	z.Lage(p, 0, testTag.Basis(p.Zone), Ist, &lage)
	st := z.Zuordnung()["fremd"]
	if z.QuelleVon(0) != "fremd" || lage.An[1] != zeit(p, 8, 14) || st.Zugeordnet != 1 || st.OhneHalte != 1 || st.OffeneZeilen != 1 || z.Stand("fremd") != t0 {
		t.Fatalf("Quelle %q, An %v, Stand %+v", z.QuelleVon(0), lage.An, st)
	}
	// neue Zeilen derselben Fahrt gehen ohne erneute Suche hinein; nur Verspätung, ohne Uhrzeit
	abrufe := l.abrufe
	neu = map[string][]fremdeZeile{"X": {{stop: "fc", seq: 7, t: t0 + 60, anV: 300, mitAnV: true}}}
	if err := z.ordneZu(context.Background(), p, q, r, neu, t0+60, l); err != nil {
		t.Fatal(err)
	}
	z.Lage(p, 0, testTag.Basis(p.Zone), Ist, &lage)
	if lage.An[2] != zeit(p, 8, 35) || l.abrufe != abrufe {
		t.Fatalf("zweite Runde: An %v, Abrufe %d → %d", lage.An, abrufe, l.abrufe)
	}
	// Halt-ID außerhalb des Katalogs (VBN): Halt über stop_sequence der Sollfahrt
	l.fahrten["V"] = &FremdeFahrt{Halte: []FremdeHaltzeit{{Seq: 1, StopID: "fa", An: uhr(8, 0), Ab: uhr(8, 0)}, {Seq: 3, StopID: "fc", An: uhr(8, 30), Ab: uhr(8, 30)}}}
	neu = map[string][]fremdeZeile{"V": {{stop: "nirgends", seq: 3, t: t0 + 120, anV: 420, mitAnV: true}}}
	if err := z.ordneZu(context.Background(), p, q, r, neu, t0+120, l); err != nil {
		t.Fatal(err)
	}
	z.Lage(p, 0, testTag.Basis(p.Zone), Ist, &lage)
	if lage.An[2] != zeit(p, 8, 37) {
		t.Fatalf("Halt über stop_sequence: An %v", lage.An)
	}
	// Sollfahrt ohne passende Fahrt (11 Uhr): Ergebnis endgültig, Zeilen werden abgelegt
	l.fahrten["W"] = &FremdeFahrt{Halte: []FremdeHaltzeit{{Seq: 1, StopID: "fa", An: uhr(11, 0), Ab: uhr(11, 0)}, {Seq: 2, StopID: "fc", An: uhr(11, 30), Ab: uhr(11, 30)}}}
	for i := range 2 {
		neu = map[string][]fremdeZeile{"W": {{stop: "fa", seq: 1, t: t0 + 200 + uint32(i), ab: zeit(p, 11, 2)}}}
		if err := z.ordneZu(context.Background(), p, q, r, neu, t0+200, l); err != nil {
			t.Fatal(err)
		}
	}
	if st = z.Zuordnung()["fremd"]; st.Abgelegt != 2 || st.OhneTreffer != 1 || st.OffeneZeilen != 1 {
		t.Fatalf("endgültig ohne Treffer: %+v", st)
	}
	// über zuordnung_max_offen wird verworfen
	r.MaxOffen = 1
	neu = map[string][]fremdeZeile{"Z": {{stop: "unbekannt", t: t0}, {stop: "unbekannt", t: t0 + 1}}}
	if err := z.ordneZu(context.Background(), p, q, r, neu, t0+60, l); err != nil {
		t.Fatal(err)
	}
	if st = z.Zuordnung()["fremd"]; st.Verworfen != 2 {
		t.Fatalf("verworfen: %+v", st)
	}
}

// zuordnung_fassung verschiebt den Stichtag der Fahrplanfassung (anderer Wert als die Vorgabe).
func TestOrdneZuFassung(t *testing.T) {
	p := testPlan(t)
	r, _ := vorgabeRegeln()
	r.Fassung = 6 * time.Hour
	l := &fremdTestLader{halte: []FremderHalt{{ID: "fb", Name: "Bahnhof", Lat: 52.1, Lon: 13.0}}}
	z := NeueZeitleiste(testTag)
	t0 := uint32(zeit(p, 7, 55))
	neu := map[string][]fremdeZeile{"Y": {{stop: "fb", seq: 1, t: t0}}}
	if err := z.ordneZu(context.Background(), p, Echtzeitquelle{Name: "fremd", Halte: "fremd_gtfs", Fahrten: "fremd_gtfs"}, r, neu, t0, l); err != nil {
		t.Fatal(err)
	}
	if want := time.Unix(testTag.Basis(p.Zone), 0).Add(6 * time.Hour); !l.stichtag.Equal(want) {
		t.Fatalf("Stichtag %v, erwartet %v", l.stichtag, want)
	}
}

// mische liefert eine Kopie der Zeilen in zufälliger Reihenfolge (ClickHouse liefert ohne ORDER BY je Lauf anders).
func mische(zufall *rand.Rand, zeilen []fremdeZeile) []fremdeZeile {
	m := slices.Clone(zeilen)
	zufall.Shuffle(len(m), func(i, j int) { m[i], m[j] = m[j], m[i] })
	return m
}

// Prüfhalte ohne Sollfahrt hängen nur von den Zeilen ab: je Halt die neueste Angabe, Gleichstand der Prognose
// nach Halt geordnet.
func TestPunkteUnabhaengigVonReihenfolge(t *testing.T) {
	p := testPlan(t)
	basis := testTag.Basis(p.Zone)
	halte := map[string][]int32{"a": {0}, "b": {1}, "e": {6}, "c": {3}}
	zeilen := []fremdeZeile{
		{stop: "a", seq: 1, t: 10, ab: zeit(p, 8, 1)}, {stop: "a", seq: 1, t: 20, ab: zeit(p, 8, 6)},
		{stop: "b", seq: 2, t: 10, ab: zeit(p, 8, 16)}, {stop: "e", seq: 3, t: 10, ab: zeit(p, 8, 16)},
		{stop: "c", seq: 4, t: 10, an: zeit(p, 8, 31)},
	}
	zufall := rand.New(rand.NewPCG(1, 2))
	erst := punkte(zeilen, nil, halte, basis, 3)
	if len(erst) != 3 || erst[0].prognose != zeit(p, 8, 6) || erst[2].prognose != zeit(p, 8, 31) {
		t.Fatalf("neueste Angabe je Halt erwartet: %+v", erst)
	}
	for range 200 {
		if pk := punkte(mische(zufall, zeilen), nil, halte, basis, 3); !reflect.DeepEqual(pk, erst) {
			t.Fatalf("andere Reihenfolge der Zeilen, andere Prüfhalte:\n%+v\n%+v", pk, erst)
		}
	}
}

// Gleichstand mehrerer Fahrten bei zuordnung_abstand = 0: immer dieselbe Fahrt.
func TestFindeGleichstandFest(t *testing.T) {
	p := testPlan(t)
	r, _ := vorgabeRegeln()
	r.Toleranz, r.Abstand, r.Mindesthalte = 600, 0, 1
	basis := testTag.Basis(p.Zone)
	gesucht := make([]bool, len(p.Halte))
	gesucht[0] = true
	index, _ := baueIndex(p, testTag, gesucht, 1)
	// Soll 8:02:30 an A: F1 (8:00) und F5 (8:05) liegen gleich weit weg
	pk := []punkt{{halte: []int32{0}, soll: int64(uhr(8, 2) + 30), mitSoll: true}}
	for range 200 {
		if zu, erg := finde(p, pk, index, basis, r, ""); erg != ergebnisZugeordnet || zu.f != 0 {
			t.Fatalf("Gleichstand: F1 (kleinere trip_id) erwartet, %v %v", zu, erg)
		}
	}
	// derselbe Fahrplan anders geladen (Nummern der Fahrten vertauscht): wieder die Fahrt mit trip_id F1
	p.Fahrten[0].ID, p.Fahrten[4].ID = "F5", "F1"
	if zu, erg := finde(p, pk, index, basis, r, ""); erg != ergebnisZugeordnet || zu.f != 4 {
		t.Fatalf("Gleichstand nach trip_id: Nummer 4 erwartet, %v %v", zu, erg)
	}
}

// Dieselben Zeilen ergeben dieselbe Zuordnung und dieselbe Zeitleiste, gleich in welcher Reihenfolge sie kommen
// und auf wie vielen Kernen zugeordnet wird.
func TestOrdneZuUnabhaengigVonReihenfolge(t *testing.T) {
	p := testPlan(t)
	t0 := uint32(zeit(p, 7, 55))
	l := &fremdTestLader{
		halte: []FremderHalt{{ID: "fa", Name: "Anfang", Lat: 52.0002, Lon: 13.0}, {ID: "fb", Name: "Bahnhof", Lat: 52.1, Lon: 13.0}, {ID: "fc", Name: "Christusplatz", Lat: 52.2, Lon: 13.0002}},
		fahrten: map[string]*FremdeFahrt{"X": {Linie: "RE1", Halte: []FremdeHaltzeit{
			{Seq: 5, StopID: "fa", An: uhr(8, 0), Ab: uhr(8, 0)}, {Seq: 6, StopID: "fb", An: uhr(8, 10), Ab: uhr(8, 10)}, {Seq: 7, StopID: "fc", An: uhr(8, 30), Ab: uhr(8, 30)}}}},
	}
	q := Echtzeitquelle{Name: "fremd", Halte: "fremd_gtfs", Fahrten: "fremd_gtfs"}
	neu := map[string][]fremdeZeile{
		// zwei Abrufe im selben Schritt der Zeitleiste
		"X": {{stop: "fb", seq: 6, t: t0, an: zeit(p, 8, 14)}, {stop: "fb", seq: 6, t: t0 + 1, an: zeit(p, 8, 15)}},
		// ohne Sollfahrt: mit der neuesten Prognose an A (8:06) passt F5 (+1 min) deutlich besser als F1 (+6 min),
		// mit der älteren (8:01) wäre es mehrdeutig
		"P": {{stop: "fa", seq: 1, t: t0, ab: zeit(p, 8, 1)}, {stop: "fa", seq: 1, t: t0 + 300, ab: zeit(p, 8, 6)}, {stop: "fc", seq: 2, t: t0, an: zeit(p, 8, 31)}},
		"Y": {{stop: "unbekannt", seq: 1, t: t0}},
	}
	lauf := func(zufall *rand.Rand, kerne int) (Zuordnungsstand, map[int32][]aenderung) {
		r, _ := vorgabeRegeln()
		r.Kerne = kerne
		gemischt := map[string][]fremdeZeile{}
		for trip, zeilen := range neu {
			gemischt[trip] = mische(zufall, zeilen)
		}
		z := NeueZeitleisteMit(testTag, 60)
		if err := z.ordneZu(context.Background(), p, q, r, gemischt, t0+300, l); err != nil {
			t.Fatal(err)
		}
		return z.Zuordnung()["fremd"], z.jeFahrt
	}
	zufall := rand.New(rand.NewPCG(3, 4))
	st, jeFahrt := lauf(zufall, 1)
	if st.Zugeordnet != 2 || st.OhneHalte != 1 || len(jeFahrt[0]) != 2 || len(jeFahrt[4]) != 3 {
		t.Fatalf("X und P zugeordnet erwartet: %+v, %v", st, jeFahrt)
	}
	for i := range 100 {
		st2, jeFahrt2 := lauf(zufall, 1+i%4)
		if st2 != st || !reflect.DeepEqual(jeFahrt2, jeFahrt) {
			t.Fatalf("Lauf %d: anderes Ergebnis\n%+v %v\n%+v %v", i, st2, jeFahrt2, st, jeFahrt)
		}
	}
}

// Ein Absturz in einer der Goroutinen beendet nicht den Dienst, sondern kommt als Fehler zurück, und der Tag bleibt lesbar.
func TestZuordnungAbsturz(t *testing.T) {
	var x *absturz.Fehler
	if err := jeKern(50, 4, func(i int) {
		if i == 7 {
			panic("kaputt")
		}
	}); !errors.As(err, &x) || !strings.Contains(x.Stapel, "zuordnung_test.go") {
		t.Errorf("jeKern: %v", err)
	}
	p := testPlan(t)
	r, _ := vorgabeRegeln()
	r.Kerne = 2
	l := &fremdTestLader{halte: []FremderHalt{{ID: "fa", Name: "Anfang", Lat: 52.0002, Lon: 13.0}, {ID: "fb", Name: "Bahnhof", Lat: 52.1, Lon: 13.0}}, fahrten: map[string]*FremdeFahrt{}}
	z, t0 := NeueZeitleiste(testTag), uint32(zeit(p, 7, 55))
	zeilen := []fremdeZeile{{stop: "fa", seq: 1, t: t0, ab: zeit(p, 8, 1)}, {stop: "fb", seq: 2, t: t0, an: zeit(p, 8, 14)}}
	p.An, p.Ab = nil, nil // ein Fahrplan, den es so nicht geben darf
	err := z.ordneZu(context.Background(), p, Echtzeitquelle{Name: "fremd", Halte: "g", Fahrten: "g"}, r, map[string][]fremdeZeile{"X": zeilen, "Y": zeilen}, t0, l)
	if !errors.As(err, &x) {
		t.Errorf("ordneZu: %v", err)
	}
	z.Umfang()
}
