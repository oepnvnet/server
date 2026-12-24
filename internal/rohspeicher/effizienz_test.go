package rohspeicher

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestOhneKompressionWirdUnveraendertAbgelegt(t *testing.T) {
	dir := t.TempDir()
	k, err := NeuerKompressor(0, nil)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := NeuerSchreiber(SchreiberOptionen{Wurzel: dir, Quelle: "q", Zerlegung: "keiner", VollstandAbstand: time.Hour, Kompressor: k})
	inhalt := zufall(t, 100_000)
	st := schreibe(t, s, Datensatz{Zeit: t0, Strom: "a", Art: ArtAntwort, Inhalt: inhalt})
	s.Schliesse()
	if st.GespeichertBytes < len(inhalt) || st.GespeichertBytes > len(inhalt)+200 {
		t.Fatalf("unkomprimiert erwartet etwa %d Byte, gespeichert %d", len(inhalt), st.GespeichertBytes)
	}
	alle, err := liesAlle(t, SegmentPfad(dir, "q", t0), nil)
	if err != nil || len(alle) != 1 || !bytes.Equal(alle[0].Inhalt, inhalt) {
		t.Fatalf("Lesen unkomprimierter Datensätze fehlgeschlagen: %v", err)
	}
}

func TestOffenerRahmenGiltAlsAbgeschnitten(t *testing.T) {
	dir := t.TempDir()
	pfad := SegmentPfad(dir, "q", t0)
	os.MkdirAll(filepath.Dir(pfad), 0o755)
	var b []byte
	b = append(b, segmentKopf...)
	b = binary.LittleEndian.AppendUint32(b, laengeOffen)
	b = binary.LittleEndian.AppendUint32(b, 0)
	b = append(b, []byte("halb geschrieben")...)
	os.WriteFile(pfad, b, 0o644)

	alle, err := liesAlle(t, pfad, nil)
	if len(alle) != 0 || !errors.Is(err, ErrAbgeschnitten) {
		t.Fatalf("offener Rahmen: %d Datensätze, %v", len(alle), err)
	}
	s := neuerTestSchreiber(t, dir, "keiner", time.Hour)
	schreibe(t, s, Datensatz{Zeit: t0, Strom: "a", Art: ArtAntwort, Inhalt: []byte("neu")})
	s.Schliesse()
	alle, err = liesAlle(t, pfad, nil)
	if err != nil || len(alle) != 1 || string(alle[0].Inhalt) != "neu" {
		t.Fatalf("nach Reparatur: %d Datensätze, %v", len(alle), err)
	}
}

func TestVerdichteBehaeltInhalt(t *testing.T) {
	dir := t.TempDir()
	k1, _ := NeuerKompressor(1, nil)
	s, _ := NeuerSchreiber(SchreiberOptionen{Wurzel: dir, Quelle: "q", Zerlegung: "protobuf", VollstandAbstand: time.Hour, Kompressor: k1})
	teile := make([][]byte, 8)
	for i := range teile {
		teile[i] = bytes.Repeat([]byte{byte('a' + i)}, 3000)
	}
	for i := 0; i < 30; i++ {
		teile[i%8] = append(bytes.Repeat([]byte{byte(i)}, 2000), []byte("Gleis 7 Verspätung")...)
		schreibe(t, s, Datensatz{Zeit: t0.Add(time.Duration(i) * 10 * time.Second), Strom: "a", Art: ArtAntwort, Inhalt: feed(t, teile)})
		if i%5 == 0 {
			schreibe(t, s, Datensatz{Zeit: t0.Add(time.Duration(i)*10*time.Second + time.Second), Strom: "b", Art: ArtUnveraendert, Status: 304})
		}
	}
	s.Schliesse()
	pfad := SegmentPfad(dir, "q", t0)
	vorher, err := liesAlle(t, pfad, nil)
	if err != nil {
		t.Fatal(err)
	}

	k19, _ := NeuerKompressor(19, nil)
	dek, _ := NeuerDekompressor(nil)
	alt, neu, err := Verdichte(context.Background(), pfad, dek, k19)
	if err != nil {
		t.Fatal(err)
	}
	if neu > alt {
		t.Fatalf("nachverdichtet größer: %d > %d", neu, alt)
	}
	nachher, err := liesAlle(t, pfad, nil)
	if err != nil || len(nachher) != len(vorher) {
		t.Fatalf("nach dem Verdichten %d statt %d Datensätze, %v", len(nachher), len(vorher), err)
	}
	for i := range vorher {
		if !bytes.Equal(vorher[i].Inhalt, nachher[i].Inhalt) || vorher[i].Strom != nachher[i].Strom || !vorher[i].Zeit.Equal(nachher[i].Zeit) {
			t.Fatalf("Datensatz %d verändert", i)
		}
	}
	if _, _, err := Verdichte(context.Background(), pfad, dek, k19); !errors.Is(err, ErrSchonVerdichtet) {
		t.Fatalf("zweiter Lauf: erwartet ErrSchonVerdichtet, bekam %v", err)
	}
	if _, err := os.Stat(pfad + ".neu"); !os.IsNotExist(err) {
		t.Fatal("Zwischendatei .neu blieb liegen")
	}
}

func TestGueltigesEndeOhneGrossePuffer(t *testing.T) {
	dir := t.TempDir()
	k, _ := NeuerKompressor(0, nil)
	s, _ := NeuerSchreiber(SchreiberOptionen{Wurzel: dir, Quelle: "q", Zerlegung: "keiner", VollstandAbstand: time.Hour, Kompressor: k})
	schreibe(t, s, Datensatz{Zeit: t0, Strom: "a", Art: ArtAntwort, Inhalt: zufall(t, 20<<20)})
	s.Schliesse()
	f, err := os.OpenFile(SegmentPfad(dir, "q", t0), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var vorher, nachher runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&vorher)
	ende, err := gueltigesEnde(f)
	runtime.ReadMemStats(&nachher)
	info, _ := f.Stat()
	if err != nil || ende != info.Size() {
		t.Fatalf("Ende %d, Dateigröße %d, %v", ende, info.Size(), err)
	}
	if neu := nachher.TotalAlloc - vorher.TotalAlloc; neu > 8<<20 {
		t.Fatalf("Prüfung des Segmentendes belegte %d MB, erwartet deutlich unter der Rahmengröße von 20 MB", neu>>20)
	}
}

// Die Probe schätzt die Ersparnis des Nachverdichtens: nah am echten Ergebnis, für ein Segment aus Stufe 1 positiv,
// für eines, das schon mit der Zielstufe aufgezeichnet ist, nahe null. Ein belassenes Segment bleibt Byte für Byte
// lesbar und gilt als erledigt; ein abgebrochenes Nachverdichten lässt das Segment unverändert.
func TestProbeUndBelassen(t *testing.T) {
	baue := func(stufe int) string {
		dir := t.TempDir()
		k, _ := NeuerKompressor(stufe, nil)
		s, _ := NeuerSchreiber(SchreiberOptionen{Wurzel: dir, Quelle: "q", Zerlegung: "keiner", VollstandAbstand: time.Hour, Kompressor: k})
		zufall := rand.New(rand.NewPCG(1, 2)) // jede Stufe dieselben Daten
		woerter := make([]string, 300)
		for i := range woerter {
			woerter[i] = fmt.Sprintf("%x", zufall.Uint64())[:3+zufall.IntN(10)]
		}
		for i := range 400 {
			var b strings.Builder
			for range 2000 {
				fmt.Fprintf(&b, "%s=%d,", woerter[zufall.IntN(len(woerter))], zufall.IntN(100))
			}
			inhalt := []byte(b.String())
			schreibe(t, s, Datensatz{Zeit: t0.Add(time.Duration(i) * time.Second), Strom: fmt.Sprint("s", i%7), Art: ArtAntwort, Inhalt: inhalt})
		}
		s.Schliesse()
		return SegmentPfad(dir, "q", t0)
	}
	dek, _ := NeuerDekompressor(nil)
	k19, _ := NeuerKompressor(19, nil)
	ctx := context.Background()

	pfad := baue(1)
	probe, err := SchaetzeErsparnis(ctx, pfad, dek, k19, 512<<10)
	if err != nil {
		t.Fatal(err)
	}
	vorher, nachher, err := Verdichte(ctx, pfad, dek, k19)
	if err != nil {
		t.Fatal(err)
	}
	echt := float64(vorher-nachher) / float64(vorher)
	if echt < 0.01 || probe-echt > 0.01 || echt-probe > 0.01 {
		t.Fatalf("Probe %.3f, echte Ersparnis %.3f", probe, echt)
	}
	if _, err := SchaetzeErsparnis(ctx, pfad, dek, k19, 64<<10); !errors.Is(err, ErrSchonVerdichtet) {
		t.Fatalf("Probe eines nachverdichteten Segments: %v", err)
	}

	pfad = baue(19)
	if probe, err = SchaetzeErsparnis(ctx, pfad, dek, k19, 64<<10); err != nil || probe > 0.002 {
		t.Fatalf("Probe eines mit Stufe 19 aufgezeichneten Segments: %.3f %v", probe, err)
	}
	alt, _ := liesAlle(t, pfad, nil)
	rohVorher, _ := os.ReadFile(pfad)
	if err := BelasseSegment(pfad); err != nil {
		t.Fatal(err)
	}
	rohNachher, _ := os.ReadFile(pfad)
	if !bytes.Equal(rohVorher[len(segmentKopf):], rohNachher[len(segmentKopf):]) || !bytes.Equal(rohNachher[:len(segmentKopf)], verdichtetKopf) {
		t.Fatal("belassenes Segment: Rahmen verändert oder Kopf nicht gesetzt")
	}
	neu, err := liesAlle(t, pfad, nil)
	if err != nil || len(neu) != len(alt) || !bytes.Equal(neu[399].Inhalt, alt[399].Inhalt) {
		t.Fatalf("belassenes Segment nicht lesbar: %d von %d, %v", len(neu), len(alt), err)
	}
	if _, _, err := Verdichte(ctx, pfad, dek, k19); !errors.Is(err, ErrSchonVerdichtet) {
		t.Fatalf("belassenes Segment gilt nicht als erledigt: %v", err)
	}

	pfad = baue(1)
	rohVorher, _ = os.ReadFile(pfad)
	ende, stop := context.WithCancel(ctx)
	stop()
	if _, _, err := Verdichte(ende, pfad, dek, k19); !errors.Is(err, context.Canceled) {
		t.Fatalf("abgebrochenes Nachverdichten: %v", err)
	}
	if rohNachher, _ = os.ReadFile(pfad); !bytes.Equal(rohVorher, rohNachher) {
		t.Fatal("abgebrochenes Nachverdichten hat das Segment verändert")
	}
}

// Der nächtliche Lauf darf einen großen Datensatz nicht im Ganzen entpacken: Die NeTEx-Datei von OpenStation (300 MB)
// belegte dabei jede Nacht 1,1 GiB (#28).
func TestVerdichteOhneGanzenDatensatz(t *testing.T) {
	const groesse = 128 << 20
	dir := t.TempDir()
	k1, _ := NeuerKompressor(1, nil)
	s, _ := NeuerSchreiber(SchreiberOptionen{Wurzel: dir, Quelle: "q", Zerlegung: "keiner", VollstandAbstand: time.Hour, Kompressor: k1})
	schreibe(t, s, Datensatz{Zeit: t0, Strom: "a", Art: ArtAntwort, Inhalt: bytes.Repeat([]byte("<StopPlace id=\"Gleis 7\"/>\n"), groesse/26)})
	s.Schliesse()
	pfad := SegmentPfad(dir, "q", t0)
	dek, _ := NeuerDekompressor(nil)
	k2, _ := NeuerKompressor(2, nil)

	var vorher, nachher runtime.MemStats
	runtime.ReadMemStats(&vorher)
	if _, err := SchaetzeErsparnis(context.Background(), pfad, dek, k2, 1<<20); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Verdichte(context.Background(), pfad, dek, k2); err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&nachher)
	if belegt := nachher.TotalAlloc - vorher.TotalAlloc; belegt > groesse/2 {
		t.Fatalf("Probe, Packen und Prüfen legten %d MiB an, der Datensatz hat %d MiB", belegt>>20, groesse>>20)
	}
}
