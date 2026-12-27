package rekonstruktion

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
)

// DELFI nennt den Ausfall nur für die ganze Fahrt (Prüfung vom 24.12.2026, Befund 9). F1 fährt 8:00, 8:10, 8:30.
func TestFahrtFaelltAus(t *testing.T) {
	const delfi, vbb = "delfi_original_rt", "vbb_rt"
	type wechsel struct {
		h, m   int
		status uint8
	}
	for _, f := range []struct {
		name string
		m    []irisMeldung
		w    []wechsel
		soll string
	}{
		{"ohne eine Angabe zu Halten", nil, []wechsel{{7, 0, 3}}, "- - - ausgefallen=true"},
		{"nach einer Prognose", []irisMeldung{{delfi, 7, 0, 1, 5, false}}, []wechsel{{7, 30, 3}}, "- - - ausgefallen=true"},
		{"hinter einem Halt, an dem der Zug war und den IRIS nicht führt", []irisMeldung{{delfi, 8, 12, 1, 0, false}, {"iris", 8, 15, 2, 0, true}}, []wechsel{{8, 20, 3}}, "+0 +0 - ausgefallen=false"},
		{"zurückgenommen", []irisMeldung{{delfi, 7, 0, 1, 5, false}}, []wechsel{{7, 30, 3}, {7, 40, 0}}, "+0 +5 +5 ausgefallen=false"},
		{"nach der Ankunft aus dem Feed genommen", []irisMeldung{{delfi, 8, 12, 1, 1, false}, {delfi, 8, 25, 2, 1, false}}, []wechsel{{8, 35, 3}}, "+0 +1 +1 ausgefallen=false"},
		{"unterwegs liegen geblieben", []irisMeldung{{delfi, 8, 12, 1, 1, false}}, []wechsel{{8, 20, 3}}, "+0 +1 - ausgefallen=false"},
		{"IRIS nennt danach Zeiten", []irisMeldung{{"iris", 8, 12, 1, 2, false}}, []wechsel{{7, 30, 3}}, "+0 +2 +2 ausgefallen=false"},
		{"IRIS streicht nur einen Teil", []irisMeldung{{"iris", 7, 0, 1, 0, false}, {"iris", 7, 0, 2, 0, true}}, []wechsel{{7, 30, 3}}, "+0 +0 - ausgefallen=false"},
		{"die Zeiten einer Quelle mit niedrigerem Rang bleiben", []irisMeldung{{vbb, 7, 0, 1, 6, false}}, []wechsel{{7, 10, 3}, {7, 20, 0}}, "+0 +6 +6 ausgefallen=false"},
	} {
		for _, zuerst := range []bool{false, true} { // der Status kann vor und nach den Halten laden
			p := testPlan(t)
			z := NeueZeitleiste(testTag)
			z.SetzeVorrang([]string{delfi, vbb, "iris"})
			var ws []statusWechsel
			for _, w := range f.w {
				ws = append(ws, statusWechsel{uint32(zeit(p, w.h, w.m)), w.status})
			}
			if zuerst {
				z.fuegeFahrtStatus(p, delfi, map[int32][]statusWechsel{0: ws}, nil, nil)
			}
			for _, m := range f.m {
				m.in(z, p, 0)
			}
			if !zuerst {
				z.fuegeFahrtStatus(p, delfi, map[int32][]statusWechsel{0: ws}, nil, nil)
			}
			if s := lageText(z, p, 0); s != f.soll {
				t.Errorf("%s (Status zuerst %v): %s, erwartet %s", f.name, zuerst, s, f.soll)
			}
		}
	}
}

// Läuft nur mit einem echten Server (FS_TEST_CLICKHOUSE): DELFI nimmt F1 heraus und stellt sie unter neuer Kennung wieder ein,
// F2 fällt aus. Ein Tag, der in Schritten lädt, sagt dasselbe wie einer, der am Stück lädt.
func TestLadeFahrtStatusEcht(t *testing.T) {
	adresse := os.Getenv("FS_TEST_CLICKHOUSE")
	if adresse == "" {
		t.Skip("FS_TEST_CLICKHOUSE nicht gesetzt")
	}
	ctx := context.Background()
	es := einstellungen.Vorgaben().ClickHouse
	es.Adresse, es.Datenbank = adresse, "fahrtenschreiber_test_fahrtstatus" // eigene Datenbank
	ch, err := datenbank.Verbinde(ctx, es, os.Getenv("FS_TEST_CLICKHOUSE_PASSWORT"))
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Schliesse()
	const q = "delfi_original_rt"
	p := testPlan(t)
	tag := testTag.Zeit()
	for _, tab := range []string{"echtzeit_aenderung", "echtzeit_fahrt_aenderung"} {
		if err := ch.Loesche(ctx, tab, "start_datum = ?", tag); err != nil {
			t.Fatal(err)
		}
	}
	um := func(h, m int) time.Time { return time.Unix(zeit(p, h, m), 0).UTC() }
	schreibe := func(tab string, z ...[]any) {
		if err := ch.Schreibe(ctx, tab, z); err != nil {
			t.Fatal(err)
		}
	}
	status := func(h, m int, trip string, s uint8) []any { return []any{q, um(h, m), tag, trip, s} }
	plan := Echtzeitplan{Quellen: []Echtzeitquelle{{Name: q, Direkt: true}}}
	quelle := CHQuelle{CH: ch}
	lade := func(z *Zeitleiste) {
		if err := quelle.LadeEchtzeit(ctx, p, z, plan); err != nil {
			t.Fatal(err)
		}
	}
	hashes := slices.Clone(p.fahrtHash)
	for f, trip := range []string{"F1", "F2"} {
		rows, err := ch.Zeilen(ctx, abfrageFahrtStatus, "SELECT cityHash64(?)", trip)
		if err != nil || !rows.Next() || rows.Scan(&hashes[f]) != nil {
			t.Fatal("Hash", err)
		}
		rows.Close()
	}
	p.Indexe(hashes)
	stufe := NeueZeitleiste(testTag)
	schreibe("echtzeit_fahrt_aenderung", status(7, 0, "F1", 3), status(7, 0, "F2", 3))
	exec := func(sql string) {
		if rows, err := ch.Zeilen(ctx, abfrageFahrtStatus, sql); err == nil {
			rows.Close()
		} else if !errors.Is(err, io.EOF) { // so endet eine Anweisung ohne Ergebnis
			t.Fatal(err)
		}
	}
	// Scheitert das Laden zwischen dem Ausfall von F1 und den Halten der Fahrt, die an ihrer Stelle fährt, zählt der Ausfall nicht
	halb := NeueZeitleiste(testTag)
	exec("DROP TABLE IF EXISTS echtzeit_aenderung_weg SYNC")          // von einem abgebrochenen Test
	exec("RENAME TABLE echtzeit_aenderung TO echtzeit_aenderung_weg") // ohne sie scheitert die zweite Abfrage des Status, die erste nicht
	err = quelle.ladeFahrtStatus(ctx, p, halb, q)
	exec("RENAME TABLE echtzeit_aenderung_weg TO echtzeit_aenderung")
	if s := lageText(halb, p, 0); err == nil || !strings.HasSuffix(s, "ausgefallen=false") {
		t.Fatalf("zweite Abfrage gescheitert (%v): %s", err, s)
	}
	lade(stufe)
	if a, b := lageText(stufe, p, 0), lageText(stufe, p, 1); a != "- - - ausgefallen=true" || b != "- - ausgefallen=true" {
		t.Fatalf("ausgefallen: %s, %s", a, b)
	}
	a, e := p.Positionen(0)
	var halte [][]any
	for i := a; i < e; i++ {
		soll := time.Unix(testTag.Basis(p.Zone)+int64(p.Ab[i])+120, 0).UTC() // zwei Minuten zu spät gemeldet
		v := int32(120)
		halte = append(halte, []any{q, um(7, 5), um(7, 5), tag, "neu", "", uint32(i - a), p.Halte[p.HaltIdx[i]].ID, (*time.Time)(nil), (*int32)(nil), &soll, &v, uint8(0), uint8(1)})
	}
	schreibe("echtzeit_aenderung", halte[0])
	schreibe("echtzeit_fahrt_aenderung", status(7, 5, "neu", 1))
	lade(stufe) // die zusätzliche Fahrt nennt erst einen Halt, die übrigen kommen ohne neuen Status (Befund 19)
	if s := lageText(stufe, p, 0); s != "- - - ausgefallen=true" {
		t.Fatalf("mit einem Halt des Ersatzes: %s", s)
	}
	for _, h := range halte[1:] {
		h[1], h[2] = um(7, 10), um(7, 10)
	}
	schreibe("echtzeit_aenderung", halte[1:]...)
	var viele [][]any // so viele zusätzliche Fahrten mit so langen Kennungen nennt DELFI am Tag
	for i := range 3000 {
		viele = append(viele, status(7, 5, fmt.Sprintf("##VDV##COMPOSED;JI~DOO;%05d-01010-2#VGF#!ADD!#RMV#!ADD!#rcsued-server#~15.12.2026 00:00:00", i), 1))
	}
	schreibe("echtzeit_fahrt_aenderung", viele...)
	lade(stufe)
	ganz := NeueZeitleiste(testTag)
	lade(ganz)
	for name, z := range map[string]*Zeitleiste{"in Schritten": stufe, "am Stück": ganz} {
		if a, b := lageText(z, p, 0), lageText(z, p, 1); a != "+0 +0 +0 ausgefallen=false" || b != "- - ausgefallen=true" {
			t.Errorf("%s: %s, %s", name, a, b)
		}
	}
	if x, y := stufe.jeFahrt, ganz.jeFahrt; !maps.EqualFunc(x, y, slices.Equal[[]aenderung]) {
		t.Errorf("Zeitleisten weichen ab: %v, %v", x, y)
	}
}
