package rekonstruktion

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cespare/xxhash/v2"
)

// abgeschlossenerTestTag baut einen Tag mit Änderungen aus zwei Quellen, einem Ausfall und Zählern und schließt ihn ab.
func abgeschlossenerTestTag(t *testing.T, p *Fahrplan, raster int) *Zeitleiste {
	t.Helper()
	z := NeueZeitleisteMit(testTag, raster)
	z.SetzeVorrang([]string{"rt", "fremd"})
	basis := testTag.Basis(p.Zone)
	t1, t2 := uint32(zeit(p, 7, 0)), uint32(zeit(p, 7, 40))
	for f := int32(0); f < 3; f++ {
		a, _ := p.Positionen(f)
		soll := basis + int64(p.An[a+1])
		z.FuegePositionen(p, "rt", f, []int32{1, 1}, []uint32{t1, t2}, []int64{soll + 60*int64(f+1), soll + 300}, []int64{0, 0}, []uint8{0, 0}, []uint8{0, 0})
	}
	z.FuegePositionen(p, "fremd", 3, []int32{0}, []uint32{t2}, []int64{0}, []int64{0}, []uint8{0}, []uint8{3})
	z.FuegePositionen(p, "fremd", 0, []int32{-1}, []uint32{t1}, []int64{0}, []int64{0}, []uint8{0}, []uint8{0}) // weicht rt, ohne Halt
	z.irisJe = irisErgebnis{Zugeordnet: 4, Mehrdeutig: 1}
	s := neuerFremdStand()
	s.verworfen = 2
	z.fremd["fremd"] = s
	z.Abschliessen()
	return z
}

func gleicheZeitleisten(t *testing.T, p *Fahrplan, soll, ist *Zeitleiste) {
	t.Helper()
	basis := testTag.Basis(p.Zone)
	for f := int32(0); f < int32(len(p.Fahrten)); f++ {
		for _, bis := range []uint32{Soll, uint32(zeit(p, 7, 10)), uint32(zeit(p, 8, 0)), Ist} {
			var a, b Lage
			soll.Lage(p, f, basis, bis, &a)
			ist.Lage(p, f, basis, bis, &b)
			if !reflect.DeepEqual(a.An, b.An) || !reflect.DeepEqual(a.Ab, b.Ab) || !reflect.DeepEqual(a.Bedient, b.Bedient) || a.Ausgefallen != b.Ausgefallen || a.Echtzeit != b.Echtzeit {
				t.Fatalf("Fahrt %d bis %d: Lage weicht ab\n%+v\n%+v", f, bis, a, b)
			}
		}
		if soll.QuelleVon(f) != ist.QuelleVon(f) {
			t.Fatalf("Fahrt %d: Quelle %q statt %q", f, ist.QuelleVon(f), soll.QuelleVon(f))
		}
	}
	z1, u1 := soll.Umfang()
	z2, u2 := ist.Umfang()
	if z1 != z2 || u1 != u2 || !reflect.DeepEqual(soll.FahrtenJeQuelle(), ist.FahrtenJeQuelle()) || !reflect.DeepEqual(soll.Verdraengt(), ist.Verdraengt()) ||
		!reflect.DeepEqual(soll.OhneHalt(), ist.OhneHalt()) || !reflect.DeepEqual(soll.Zuordnung(), ist.Zuordnung()) || soll.IRISZuordnung() != ist.IRISZuordnung() ||
		soll.Stand("rt") != ist.Stand("rt") || !ist.Abgeschlossen() {
		t.Fatalf("Zähler weichen ab: %d/%d %d/%d %v %v", z1, z2, u1, u2, soll.Zuordnung(), ist.Zuordnung())
	}
}

// Ein abgeschlossener Tag kommt aus der Datei mit derselben Lage zu jedem Zeitpunkt und denselben Zählern zurück,
// mit jeder Kompression und jedem Raster.
func TestTagDateiHinUndZurueck(t *testing.T) {
	p := testPlan(t)
	ab := tagAbdruck{Stand: 1, Fahrplan: "test", PlanAbdruck: 7}
	for _, raster := range []int{3, 7} {
		ab.Raster = uint32(raster)
		z := abgeschlossenerTestTag(t, p, raster)
		for _, k := range []string{"aus", "schnell", "standard", "besser"} {
			var b bytes.Buffer
			if err := z.schreibeTagDatei(&b, p, ab, k); err != nil {
				t.Fatal(err)
			}
			neu, abweichend, err := liesTagDatei(bytes.NewReader(b.Bytes()), testTag, ab, p, tagDateiGrenzen{1000, 0}, []string{"rt", "fremd"})
			if err != nil || abweichend != 0 {
				t.Fatalf("Raster %d, %s: %v, %d abweichend", raster, k, err, abweichend)
			}
			gleicheZeitleisten(t, p, z, neu)
		}
	}
}

// Eine Datei zu anderem Fahrplan, Stand, Raster, Echtzeitplan oder Tag passt nicht; eine beschädigte fällt auf.
func TestTagDateiPasstNichtOderKaputt(t *testing.T) {
	p := testPlan(t)
	ab := tagAbdruck{Stand: 2, Fahrplan: "test", PlanAbdruck: 7, Raster: 3}
	z := abgeschlossenerTestTag(t, p, 3)
	var b bytes.Buffer
	if err := z.schreibeTagDatei(&b, p, ab, "schnell"); err != nil {
		t.Fatal(err)
	}
	lies := func(daten []byte, d Datum, soll tagAbdruck) error {
		_, _, err := liesTagDatei(bytes.NewReader(daten), d, soll, p, tagDateiGrenzen{1000, 0}, nil)
		return err
	}
	for name, soll := range map[string]tagAbdruck{
		"Stand":    {Stand: 3, Fahrplan: ab.Fahrplan, PlanAbdruck: 7, Raster: 3},
		"Fahrplan": {Stand: 2, Fahrplan: "test2", PlanAbdruck: 7, Raster: 3},
		"Plan":     {Stand: 2, Fahrplan: ab.Fahrplan, PlanAbdruck: 8, Raster: 3},
		"Raster":   {Stand: 2, Fahrplan: ab.Fahrplan, PlanAbdruck: 7, Raster: 5},
	} {
		if err := lies(b.Bytes(), testTag, soll); !errors.Is(err, errTagDateiPasstNicht) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if err := lies(b.Bytes(), testTag+1, ab); !errors.Is(err, errTagDateiPasstNicht) {
		t.Fatalf("anderer Tag: %v", err)
	}
	if _, _, err := liesTagDatei(bytes.NewReader(b.Bytes()), testTag, ab, p, tagDateiGrenzen{2, 0}, nil); err == nil || !strings.Contains(err.Error(), "unplausibel") {
		t.Fatalf("mehr Änderungen als erlaubt: %v", err)
	}
	for name, daten := range map[string][]byte{
		"gekürzt":   b.Bytes()[:b.Len()-5],
		"gekippt":   append(append([]byte{}, b.Bytes()[:b.Len()-12]...), append([]byte{b.Bytes()[b.Len()-12] ^ 0xff}, b.Bytes()[b.Len()-11:]...)...),
		"fremd":     []byte("kein Format"),
		"leer":      nil,
		"ungepackt": nil,
	} {
		if name == "ungepackt" { // ungepackt fällt eine gekippte Änderung über die Prüfsumme auf
			var u bytes.Buffer
			z.schreibeTagDatei(&u, p, ab, "aus")
			daten = u.Bytes()
			daten[len(daten)-9] ^= 0x01
		}
		if err := lies(daten, testTag, ab); err == nil || errors.Is(err, errTagDateiPasstNicht) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

// umgestellterPlan liefert denselben Fahrplan mit vertauschten Fahrten 0 und 3, wie ClickHouse ihn bei einer anderen
// Ladung liefern kann.
func umgestellterPlan(t *testing.T) *Fahrplan {
	q := testPlan(t)
	hashes := slices.Clone(q.fahrtHash)
	for _, s := range [][]int32{q.Start, q.Ende} {
		s[0], s[3] = s[3], s[0]
	}
	q.Fahrten[0], q.Fahrten[3] = q.Fahrten[3], q.Fahrten[0]
	hashes[0], hashes[3] = hashes[3], hashes[0]
	q.Indexe(hashes)
	return q
}

// Ein Tag aus einer Datei passt auch zu einer Ladung desselben Fahrplans mit anderer Reihenfolge der Fahrten.
func TestTagDateiAndereReihenfolge(t *testing.T) {
	p, q := testPlan(t), umgestellterPlan(t)
	ab := tagAbdruck{Stand: 1, Fahrplan: "test", Raster: 3}
	z := abgeschlossenerTestTag(t, p, 3)
	var b bytes.Buffer
	if err := z.schreibeTagDatei(&b, p, ab, "standard"); err != nil {
		t.Fatal(err)
	}
	neu, abweichend, err := liesTagDatei(bytes.NewReader(b.Bytes()), testTag, ab, q, tagDateiGrenzen{1000, 0}, []string{"rt", "fremd"})
	if err != nil || abweichend != 0 {
		t.Fatal(err, abweichend)
	}
	basis := testTag.Basis(p.Zone)
	for f := int32(0); f < int32(len(p.Fahrten)); f++ {
		g, _ := q.FahrtNachHash(p.fahrtHash[f])
		var x, y Lage
		z.Lage(p, f, basis, Ist, &x)
		neu.Lage(q, g, basis, Ist, &y)
		if !reflect.DeepEqual(x.An, y.An) || x.Ausgefallen != y.Ausgefallen || z.QuelleVon(f) != neu.QuelleVon(g) {
			t.Fatalf("Fahrt %s: %+v statt %+v", p.Fahrten[f].ID, y, x)
		}
	}
}

// Ändern sich die Sollzeiten einer Fahrt zwischen zwei Ladungen, verliert sie ihre Echtzeit aus der Datei, die übrigen
// behalten sie; über auskunft.tag_dateien_max_abweichend passt die Datei nicht mehr.
func TestTagDateiGeaenderteSollzeiten(t *testing.T) {
	p, q := testPlan(t), testPlan(t)
	a, e := q.Positionen(1)
	q.An[e-1] += 60 // Fahrt 1: Ankunft am letzten Halt eine Minute später
	if p.sollAbdruck(xxhash.New(), 1) == q.sollAbdruck(xxhash.New(), 1) || p.sollAbdruck(xxhash.New(), 0) != q.sollAbdruck(xxhash.New(), 0) {
		t.Fatalf("Abdruck je Fahrt falsch (Positionen %d–%d)", a, e)
	}
	ab := tagAbdruck{Stand: 1, Fahrplan: "test", Raster: 3}
	z := abgeschlossenerTestTag(t, p, 3)
	var b bytes.Buffer
	if err := z.schreibeTagDatei(&b, p, ab, "schnell"); err != nil {
		t.Fatal(err)
	}
	for _, grenze := range []int{1, 5} {
		neu, abweichend, err := liesTagDatei(bytes.NewReader(b.Bytes()), testTag, ab, q, tagDateiGrenzen{1000, grenze}, nil)
		if err != nil || abweichend != 1 || neu.HatEchtzeit(1) || !neu.HatEchtzeit(0) || !neu.HatEchtzeit(2) || !neu.HatEchtzeit(3) {
			t.Fatalf("Grenze %d: %v, %d abweichend", grenze, err, abweichend)
		}
	}
	if _, _, err := liesTagDatei(bytes.NewReader(b.Bytes()), testTag, ab, q, tagDateiGrenzen{1000, 0}, nil); !errors.Is(err, errTagDateiPasstNicht) {
		t.Fatalf("Grenze 0: %v", err)
	}
}

// Die Auskunft schreibt einen abgeschlossenen Tag in auskunft.tag_dateien; eine neue Auskunft liest ihn von dort statt
// aus der Quelle. Dateien, die auskunft.tag_dateien_tage zurückliegen, und Zwischendateien verschwinden.
func TestAuskunftTagDateien(t *testing.T) {
	for _, tage := range []int{35, 4} {
		p := testPlan(t)
		dir := t.TempDir()
		e := testEinstellungen()
		e.TagDateien, e.TagDateienTage, e.TagDateienKompression = dir, tage, "schnell"
		neueAuskunft := func(q *testQuelle) *Auskunft {
			a, err := NeueAuskunft(e, q, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
			if err != nil {
				t.Fatal(err)
			}
			a.jetzt = func() time.Time { return time.Unix(zeit(p, 12, 0), 0).Add(72 * time.Hour) } // testTag ist abgeschlossen
			if err := a.Aktualisiere(context.Background()); err != nil {
				t.Fatal(err)
			}
			return a
		}
		q1 := &testQuelle{p: p}
		a1 := neueAuskunft(q1)
		z1, err := a1.tag(context.Background(), p, testTag)
		if err != nil {
			t.Fatal(err)
		}
		a1.tagDateienLaufen.Wait()
		pfad := filepath.Join(dir, "tag-"+testTag.String()+tagDateiEndung)
		if _, err := os.Stat(pfad); err != nil || q1.ladung.Load() != 3 { // am Stück, dann zweimal, was dabei kam (holeRest)
			t.Fatalf("Datei nicht geschrieben: %v, %d Ladungen", err, q1.ladung.Load())
		}
		q2 := &testQuelle{p: p}
		a2 := neueAuskunft(q2)
		z2, err := a2.tag(context.Background(), p, testTag)
		if err != nil || q2.ladung.Load() != 0 {
			t.Fatalf("aus der Datei: %v, %d Ladungen aus der Quelle", err, q2.ladung.Load())
		}
		gleicheZeitleisten(t, p, z1, z2)
		// Aufräumen: eine Zwischendatei und ein Tag, der tage zurückliegt
		alt := filepath.Join(dir, "tag-"+(DatumAus(a2.jetzt().In(a2.zone))-Datum(tage)).String()+tagDateiEndung)
		os.WriteFile(alt, []byte("x"), 0o644)
		os.WriteFile(pfad+".neu", []byte("x"), 0o644)
		os.WriteFile(filepath.Join(dir, "notiz.txt"), []byte("x"), 0o644)
		a2.raeumeTagDateien(true)
		_, errAlt := os.Stat(alt)
		_, errNeu := os.Stat(pfad + ".neu")
		_, errTag := os.Stat(pfad)
		_, errNotiz := os.Stat(filepath.Join(dir, "notiz.txt"))
		halten := testTag > DatumAus(a2.jetzt().In(a2.zone))-Datum(tage)
		if !os.IsNotExist(errAlt) || !os.IsNotExist(errNeu) || (errTag == nil) != halten || errNotiz != nil {
			t.Fatalf("tage %d: alt %v, neu %v, Tag %v (behalten %v), Notiz %v", tage, errAlt, errNeu, errTag, halten, errNotiz)
		}
	}
}

// Endgültig ist ein Tag aus seiner Datei nur, wenn keine Fahrt wegen geänderter Sollzeiten ihre Echtzeit verlor, und nie ein Tag, zu
// dem der Fahrplan nichts kennt.
func TestEndgueltig(t *testing.T) {
	e := testEinstellungen()
	e.TagDateien, e.TagDateienKompression = t.TempDir(), "schnell"
	tag := func(p *Fahrplan, d Datum) *Zeitleiste {
		a, err := NeueAuskunft(e, &testQuelle{p: p}, nil, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		a.jetzt = func() time.Time { return time.Unix(zeit(p, 12, 0), 0).Add(72 * time.Hour) }
		if err := a.Aktualisiere(context.Background()); err != nil {
			t.Fatal(err)
		}
		z, err := a.tag(context.Background(), p, d)
		if err != nil {
			t.Fatal(err)
		}
		a.tagDateienLaufen.Wait()
		return z
	}
	p, anders := testPlan(t), testPlan(t)
	_, ende := anders.Positionen(3)
	anders.An[ende-1] += 60
	if !tag(p, testTag).endgueltig.Load() || !tag(p, testTag).endgueltig.Load() {
		t.Error("vollständig geladen und wieder aus der Datei: soll endgültig sein")
	}
	if z := tag(anders, testTag); z.endgueltig.Load() || !z.Abgeschlossen() || z.HatEchtzeit(3) {
		t.Error("aus der Datei ohne die Echtzeit von F4: nicht endgültig")
	}
	if z := tag(p, testTag+2); z.endgueltig.Load() {
		t.Error("gestern ist offen")
	}
	luecke := testPlan(t)
	luecke.Kalender[0].Minus = []Datum{testTag - 5}
	for _, ausDatei := range []bool{false, true} {
		if _, err := os.Stat(filepath.Join(e.TagDateien, "tag-"+(testTag-5).String()+tagDateiEndung)); (err == nil) != ausDatei {
			t.Fatalf("Datei: %v", err)
		}
		if z := tag(luecke, testTag-5); z.endgueltig.Load() || !z.Abgeschlossen() {
			t.Errorf("ein Tag ohne Fahrt im Fahrplan ist nicht endgültig (aus der Datei: %v)", ausDatei)
		}
	}
	p.Kalender[0].Von = testTag
	if z := tag(p, testTag-1); z.endgueltig.Load() || !z.Abgeschlossen() {
		t.Error("ein Tag vor dem Fahrplan ist nicht endgültig: Ein anderer Fahrplan kennt ihn vielleicht")
	}
}

// Stürzt das Schreiben ab, bleibt keine halbe Datei liegen.
func TestSchreibeDateiSicherAbsturz(t *testing.T) {
	dir := t.TempDir()
	func() {
		defer func() { recover() }()
		schreibeDateiSicher(filepath.Join(dir, "x"), func(w io.Writer) error { w.Write([]byte("halb")); panic("kaputt") })
	}()
	if l, _ := os.ReadDir(dir); len(l) != 0 {
		t.Errorf("liegt noch da: %v", l)
	}
}

// Ohne auskunft.tag_dateien schreibt und liest die Auskunft keine Dateien.
func TestAuskunftOhneTagDateien(t *testing.T) {
	p := testPlan(t)
	e := testEinstellungen()
	a, err := NeueAuskunft(e, &testQuelle{p: p}, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	a.jetzt = func() time.Time { return time.Unix(zeit(p, 12, 0), 0).Add(72 * time.Hour) }
	if err := a.Aktualisiere(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := a.tag(context.Background(), p, testTag); err != nil {
		t.Fatal(err)
	}
	a.tagDateienLaufen.Wait()
	if _, ok := a.ladeTagDatei(p, testTag); ok {
		t.Fatal("ohne Verzeichnis eine Datei gelesen")
	}
}
