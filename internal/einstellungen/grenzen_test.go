package einstellungen

import "testing"

// Größte Antwort je Quelle in Byte, am 25.12.2026 aus dem Gedächtnis des Sammlers, dem Rohspeicher und den Nachträgen; bei
// gtfsde_rt und delfi_original_rt Messungen vom Oktober 2026, bei vbb_rt und vbn_rt das Mittel vom 24.12. Die Grenze muss
// darüber liegen, und keine darf mehr zulassen, als der Sammler Speicher hat.
var groessteAntwort = map[string]int64{
	"regional_gtfs": 769_467_941, "delfi_original_gtfs": 667_873_716, "delfi_gtfs": 300_536_238, "openstation_netex": 310_930_840,
	"vbn_gtfs": 94_725_188, "nahsh_gtfs": 35_253_996, "gtfsde_rt": 54_000_000, "delfi_original_rt": 50_000_000,
	"vbb_rt": 5_300_000, "rki": 60_000_000, "rki_gisd": 33_000_000, "gbfs_de": 8_855_883, "stada": 8_344_220,
	"ris_stations": 3_393_751, "iris": 3_264_141, "callabike": 2_352_467, "openstation_siri": 1_057_774, "fasta": 1_024_159,
	"autobahn": 270_067, "dwd_warnungen": 425_249, "nina": 12_376, "vbn_rt": 800_000, "destatis_gemeinden": 1_900_000,
	"dwd_phaenologie": 1_900_000, "pegelonline": 1_100_000, "openligadb": 500_000, "bfs_odl": 890_705, "uba_luft": 550_000,
	"dwd_pollen": 15_986, "dwd_uv": 2_955, "smard": 10_000, "dwd_radolan": 50_000, "dwd_warnwetter": 35_000,
}

func TestGrenzenDerQuellen(t *testing.T) {
	const speicher = 1536 << 20 // deploy/zweit/compose.yml, sammler
	e := Vorgaben()
	for name, q := range e.Quellen {
		g := q.MaxAntwortGroesse
		if g == 0 {
			g = e.Abruf.MaxAntwortGroesse
		}
		n := groessteAntwort[name]
		faktor := int64(4)
		if q.Format == "gtfs" || q.Format == "netex" { // hier setzt der Speicher die Grenze
			faktor = 1
		}
		if g < n*faktor || g < n+n/3 {
			t.Errorf("%s: Grenze %d Byte ist zu knapp für die größte Antwort von %d Byte", name, g, n)
		}
		if g > speicher*2/3 {
			t.Errorf("%s: Grenze %d Byte passt nicht in den Speicher des Sammlers", name, g)
		}
	}
	for name := range groessteAntwort {
		if _, ok := e.Quellen[name]; !ok {
			t.Errorf("%s ist keine Quelle", name)
		}
	}
}
