package verarbeitung

import (
	"bytes"
	"io"
	"strings"
	"testing"
	"time"
)

// DateTime reicht bis 2106 und läuft dahinter über: Der 31.12.9999 stand als 28.01.2106 in der Tabelle. Eine Antwort mit so einem
// Datum gehört in die Quarantäne.
func TestDatumWeitInDerZukunft(t *testing.T) {
	uv, pollen := string(testdatei(t, "dwd_uvi.json")), string(testdatei(t, "dwd_pollen.json"))
	uba, bfs := string(testdatei(t, "uba_o3_zeitumstellung.json")), string(testdatei(t, "bfs_odl.json"))
	for _, f := range []struct {
		name   string
		p      Parser
		strom  string
		inhalt string
	}{
		{"UV-Index 9999", NeuUVIndex(), "x", strings.Replace(uv, `"forecast_day":"2026-12-24"`, `"forecast_day":"9999-12-31"`, 1)},
		{"UV-Index in zwei Wochen", NeuUVIndex(), "x", strings.Replace(uv, `"forecast_day":"2026-12-24"`, `"forecast_day":"2027-01-08"`, 1)},
		{"UV-Index aus dem Sommer", NeuUVIndex(), "x", strings.Replace(uv, `"forecast_day":"2026-12-24"`, `"forecast_day":"2026-07-24"`, 1)},
		{"Pollen 9999", NeuPollen(), "x", strings.Replace(pollen, `"last_update":"2026-12-24`, `"last_update":"9999-12-31`, 1)},
		{"Luftdaten 9999", NeuUBALuft(), "x/measures/json", strings.ReplaceAll(uba, `"2026-10-2`, `"9999-10-2`)},
		{"Gammadosis 9999", NeuBfSODL(), "x", strings.ReplaceAll(bfs, `"2026-12-24T`, `"9999-12-24T`)},
	} {
		if f.inhalt == uv || f.inhalt == pollen || f.inhalt == uba || f.inhalt == bfs {
			t.Fatalf("%s: Testdatei unverändert", f.name)
		}
		f.p.(umweltParser).setzeUmwelt(umweltAb)
		a := &sammler{}
		if err := f.p.Verarbeite(antwort("x", f.strom, umweltZeit, []byte(f.inhalt)), a); err == nil {
			t.Errorf("%s ohne Fehler angenommen", f.name)
		}
		if n := len(a.z["umwelt_punkt"]); n != 0 {
			t.Errorf("%s: %d Werte geschrieben", f.name, n)
		}
	}
}

// Eine einzelne Messstelle mit falscher Uhr fällt weg, die übrigen bleiben.
func TestEineMessstelleMitFalscherUhr(t *testing.T) {
	p := NeuBfSODL()
	p.setzeUmwelt(umweltAb)
	roh := string(testdatei(t, "bfs_odl.json"))
	falsch := strings.NewReplacer(`"start_measure":"2026-12-24T21`, `"start_measure":"9999-12-24T21`, `"end_measure":"2026-12-24T22`, `"end_measure":"9999-12-24T22`).Replace(roh)
	if falsch == roh {
		t.Fatal("Testdatei hat sich geändert")
	}
	w := verarbeite(t, p, antwort("bfs_odl", "x", umweltZeit, []byte(falsch))).z["umwelt_punkt"]
	if len(w) != 2 {
		t.Fatalf("%d Werte, erwartet die zwei der übrigen Messstellen", len(w))
	}
	for _, z := range w {
		if z[3].(time.Time).After(umweltZeit) {
			t.Fatalf("Wert aus der Zukunft: %v", z)
		}
	}
}

// Beim Entpacken gilt die Grenze genau, und darüber gibt es einen Fehler statt eines abgeschnittenen Inhalts.
func TestEntpacktMitGrenze(t *testing.T) {
	inhalt := bytes.Repeat([]byte("x"), 1000)
	if b, err := io.ReadAll(entpackt(bytes.NewReader(inhalt), 1000)); err != nil || len(b) != 1000 {
		t.Fatalf("genau an der Grenze: %d Byte, %v", len(b), err)
	}
	if _, err := io.ReadAll(entpackt(bytes.NewReader(inhalt), 999)); err == nil {
		t.Fatal("ein Byte zu viel ohne Fehler")
	}
}
