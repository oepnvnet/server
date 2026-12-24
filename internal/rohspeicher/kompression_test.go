package rohspeicher

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func beispielProben(n int) [][]byte {
	p := make([][]byte, n)
	for i := range p {
		p[i] = []byte(fmt.Sprintf(`{"eva":%d,"zug":"ICE %d","verspaetung":%d,"gleis":"%d","meldung":"Bauarbeiten zwischen Hamburg Hbf und Hannover Hbf","status":"%s"}`,
			8000000+i, 500+i%300, i%37, 1+i%14, []string{"ACTIVE", "INACTIVE", "UNKNOWN"}[i%3]))
	}
	return p
}

func TestRundreiseOhneWoerterbuch(t *testing.T) {
	k, err := NeuerKompressor(19, nil)
	if err != nil {
		t.Fatal(err)
	}
	d, err := NeuerDekompressor(nil)
	if err != nil {
		t.Fatal(err)
	}
	ein := bytes.Repeat([]byte("fahrtenschreiber "), 500)
	aus, err := d.Entpacke(k.Packe(ein))
	if err != nil || !bytes.Equal(aus, ein) {
		t.Fatalf("Rundreise fehlgeschlagen: %v", err)
	}
}

func TestWoerterbuchVerkleinertKleineDatensaetze(t *testing.T) {
	proben := beispielProben(2000)
	w, err := TrainiereWoerterbuch(proben[:1500], 8192, 3)
	if err != nil {
		t.Fatal(err)
	}
	id, err := WoerterbuchID(w)
	if err != nil || id == 0 {
		t.Fatalf("Wörterbuch-ID ungültig: %d, %v", id, err)
	}
	ohne, _ := NeuerKompressor(19, nil)
	mit, err := NeuerKompressor(19, w)
	if err != nil {
		t.Fatal(err)
	}
	probe := proben[1800]
	if len(mit.Packe(probe)) >= len(ohne.Packe(probe)) {
		t.Fatalf("mit Wörterbuch %d Byte, ohne %d Byte", len(mit.Packe(probe)), len(ohne.Packe(probe)))
	}
	d, _ := NeuerDekompressor([][]byte{w})
	aus, err := d.Entpacke(mit.Packe(probe))
	if err != nil || !bytes.Equal(aus, probe) {
		t.Fatalf("Rundreise mit Wörterbuch fehlgeschlagen: %v", err)
	}
	d0, _ := NeuerDekompressor(nil)
	if _, err := d0.Entpacke(mit.Packe(probe)); err == nil {
		t.Fatal("ohne Wörterbuch soll das Entpacken scheitern")
	}
}

func TestWoerterbuecherLaden(t *testing.T) {
	dir := t.TempDir()
	w, err := TrainiereWoerterbuch(beispielProben(1500), 8192, 3)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := WoerterbuchID(w)
	for _, name := range []string{"iris.dict", fmt.Sprintf("iris-%d.dict", id), "notiz.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), w, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	alle, err := LadeWoerterbuecher(dir)
	if err != nil || len(alle) != 1 {
		t.Fatalf("%d Wörterbücher geladen (doppelte ID soll einmal zählen), Fehler %v", len(alle), err)
	}
	aktiv, err := LadeAktivesWoerterbuch(dir, "iris")
	if err != nil || !bytes.Equal(aktiv, w) {
		t.Fatalf("aktives Wörterbuch falsch: %v", err)
	}
	keins, err := LadeAktivesWoerterbuch(dir, "fasta")
	if err != nil || keins != nil {
		t.Fatalf("fehlendes Wörterbuch soll nil, nil liefern: %v", err)
	}
	if leer, err := LadeWoerterbuecher(filepath.Join(dir, "fehlt")); err != nil || len(leer) != 0 {
		t.Fatalf("fehlendes Verzeichnis soll leer und ohne Fehler sein: %v", err)
	}
}

// Proben über der größten zstd-Blockgröße (128 KiB) ließen den Wörterbuch-Bauer von klauspost/compress abstürzen
// (Panik in addBlock, gesehen mit IRIS-, GBFS-, Autobahn- und VBB-Proben am 09.10.2026).
func TestWoerterbuchMitGrossenProben(t *testing.T) {
	klein := beispielProben(30000)
	var proben [][]byte
	for i := 0; i < len(klein); i += 1500 { // je 1.500 kleine Antworten hintereinander: rund 200 kB
		proben = append(proben, bytes.Join(klein[i:i+1500], nil))
	}
	proben = append(proben, klein...)
	// schwer packbare Proben: das Wörterbuch wird kürzer als sein Fenster, so wie mit echten Antworten
	zufall := rand.New(rand.NewPCG(1, 2))
	for range 40 {
		p := make([]byte, 200<<10)
		for i := range p {
			p[i] = byte(zufall.IntN(256))
		}
		proben = append(proben, p)
	}
	w, err := TrainiereWoerterbuch(proben, 112640, 3) // Größe wie die Vorgabe des Werkzeugs woerterbuch
	if err != nil {
		t.Fatal(err)
	}
	if id, err := WoerterbuchID(w); err != nil || id == 0 {
		t.Fatalf("Wörterbuch-ID ungültig: %d, %v", id, err)
	}
}

// Die Vorgabe 19 für das Nachverdichten bleibt beim Verfahren Best, Ultra gibt es erst ab 20.
func TestEncoderStufe(t *testing.T) {
	for stufe, soll := range map[int]zstd.EncoderLevel{1: zstd.SpeedFastest, 3: zstd.SpeedDefault, 17: zstd.SpeedBestCompression, 18: zstd.SpeedBestCompression, 19: zstd.SpeedBestCompression, 20: zstd.SpeedUltraCompression, 22: zstd.SpeedUltraCompression} {
		if ist := encoderStufe(stufe); ist != soll {
			t.Errorf("Stufe %d: %v, erwartet %v", stufe, ist, soll)
		}
	}
}
