package verarbeitung

import (
	"strings"
	"testing"
	"time"
)

// umweltZeit ist der Abruf der Umweltdaten in den Prüfungen, nach allen Werten der Testdateien.
var umweltZeit = time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

var umweltAb = UmweltKontext{Ab: time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC)}

// Echte Datei der WarnWetter-App für den 15.12.2026.
func TestWarnWetter(t *testing.T) {
	p := NeuWarnWetter()
	p.setzeUmwelt(umweltAb)
	a := verarbeite(t, p, antwort("dwd_warnwetter", "x/opendata_wettermeldung_20261215.geojson.bz2", umweltZeit, testdatei(t, "warnwetter_20261215.geojson.bz2")))
	e := a.z["umwelt_ereignis"]
	if len(e) < 100 {
		t.Fatalf("%d Meldungen", len(e))
	}
	w := e[0]
	if w[1] != "wind" || w[2] != "8268805" || w[3] != "WIND_STARK" || !w[4].(time.Time).Equal(time.UnixMilli(1797295420869).UTC().Truncate(time.Second)) ||
		*w[6].(*float32) != 49.49 || *w[7].(*float32) != 7.92 || w[12].(map[string]string)["ort"] != "Enkenbach-Alsenborn" {
		t.Fatalf("erste Meldung: %v", w)
	}
	arten := map[any]int{}
	for _, z := range e {
		arten[z[1]]++
		if d := z[4].(time.Time); d.Before(time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)) || d.After(time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)) {
			t.Fatalf("Meldung außerhalb des Tages: %v", z)
		}
	}
	if arten["regen"] == 0 {
		t.Fatalf("Arten: %v", arten)
	}
	// leere Datei des DWD (1.11.2026): keine Meldungen, kein Fehler
	if a = verarbeite(t, p, antwort("dwd_warnwetter", "x", umweltZeit, testdatei(t, "warnwetter_20261101_leer.geojson.bz2"))); len(a.z["umwelt_ereignis"]) != 0 {
		t.Fatal("Meldungen aus leerer Datei")
	}
}

// Echte Sofortmeldungen der Rotbuche 2026 (vier Stationen in Schleswig-Holstein) und ihre Stationen.
func TestPhaenologie(t *testing.T) {
	p := NeuPhaenologie()
	p.setzeUmwelt(umweltAb)
	a := verarbeite(t, p, antwort("dwd_phaenologie", "x/help/PH_Beschreibung_Phaenologie_Stationen_Sofortmelder.txt", umweltZeit, testdatei(t, "phaenologie_stationen.txt")))
	if o := a.z["umwelt_ort"]; len(o) != 4 || o[0][1] != "7592" || o[0][2] != "Büchen" {
		t.Fatalf("Stationen: %v", o)
	}
	a = verarbeite(t, p, antwort("dwd_phaenologie", "x/PH_Sofortmelder_Wildwachsende_Pflanze_Rotbuche_akt.txt", umweltZeit, testdatei(t, "phaenologie_rotbuche.txt")))
	e := a.z["umwelt_ereignis"]
	// je Station Blattverfärbung und Blattfall; der Blattaustrieb im April liegt vor umwelt.ab und ist keine gesuchte Phase
	if len(e) != 8 {
		t.Fatalf("%d Ereignisse, erwartet 8", len(e))
	}
	f := e[1]
	if f[1] != "laubfall" || f[2] != "7592|Rotbuche|2026|32" || f[3] != "Rotbuche" || !f[4].(time.Time).Equal(time.Date(2026, 11, 17, 0, 0, 0, 0, time.UTC)) ||
		!f[5].(time.Time).Equal(time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)) || f[6] == (*float32)(nil) {
		t.Fatalf("Blattfall in Büchen: %v", f)
	}
}

// Echte Antwort für die 1. Bundesliga 2026/27, die ersten drei Spiele.
func TestOpenLigaDB(t *testing.T) {
	p := NeuOpenLigaDB()
	p.setzeUmwelt(UmweltKontext{Ab: time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)})
	a := verarbeite(t, p, antwort("openligadb", "https://api.openligadb.de/getmatchdata/bl1/2026", umweltZeit, testdatei(t, "openligadb_bl1.json")))
	e := a.z["umwelt_ereignis"]
	if len(e) != 3 {
		t.Fatalf("%d Spiele", len(e))
	}
	s := e[0]
	if s[1] != "spiel" || s[2] != "83156" || s[3] != "FC Bayern München – VfB Stuttgart" || !s[4].(time.Time).Equal(time.Date(2026, 8, 28, 18, 30, 0, 0, time.UTC)) ||
		!s[5].(time.Time).Equal(time.Date(2026, 8, 28, 20, 30, 0, 0, time.UTC)) {
		t.Fatalf("Spiel: %v", s[:6])
	}
	if s[6] == (*float32)(nil) || *s[6].(*float32) < 48.2 || *s[6].(*float32) > 48.23 || s[11] != "https://www.wikidata.org/wiki/Q127429" || s[12].(map[string]string)["stadion"] != "Allianz-Arena" {
		t.Fatalf("Stadion: %v %v %v", s[6], s[11], s[12])
	}
	// eine Saison ohne Spielplan ist eine leere Liste, kein Fehler
	if a = verarbeite(t, p, antwort("openligadb", "https://api.openligadb.de/getmatchdata/bl1/2027", umweltZeit, []byte("[]"))); len(a.z["umwelt_ereignis"]) != 0 {
		t.Fatalf("Saison ohne Spielplan: %v", a.z)
	}
	// vor umwelt.ab: nichts
	p = NeuOpenLigaDB()
	p.setzeUmwelt(umweltAb)
	if a = verarbeite(t, p, antwort("openligadb", "x", umweltZeit, testdatei(t, "openligadb_bl1.json"))); len(a.z["umwelt_ereignis"]) != 0 {
		t.Fatal("Spiele im August trotz umwelt.ab = 6.10.")
	}
}

// Echte Zeilen der drei RKI-Tabellen (Aachen im Oktober, Wochen 44 und 45 von 2026).
func TestRKI(t *testing.T) {
	p := NeuRKI()
	p.setzeUmwelt(umweltAb)
	a := verarbeite(t, p, antwort("rki", "https://raw.githubusercontent.com/robert-koch-institut/Abwassersurveillance_AMELAG/main/amelag_einzelstandorte.tsv", umweltZeit, testdatei(t, "rki_amelag.tsv")))
	w := a.z["umwelt_punkt"]
	// 12 Tage (1. bis 9.10. und 1. bis 9.11. je Datei), davon vor dem 6.10. fünf weg; jeder Tag hat die Kurve
	kurve, messung := 0, 0
	for _, z := range w {
		if z[2] != "05:Aachen" || z[3].(time.Time).Before(umweltAb.Ab) {
			t.Fatalf("Zeile: %v", z)
		}
		switch z[1] {
		case "abwasser_influenza_a_kurve":
			kurve++
		case "abwasser_influenza_a_messung":
			messung++
		default:
			t.Fatalf("Größe %v", z[1])
		}
	}
	if kurve == 0 || kurve > 12 || messung == 0 || messung >= kurve {
		t.Fatalf("%d Kurvenwerte, %d Messungen", kurve, messung)
	}

	a = verarbeite(t, p, antwort("rki", "x/IfSG_Influenzafaelle.tsv", umweltZeit, testdatei(t, "rki_influenza.tsv")))
	g := a.z["umwelt_gebiet"]
	if len(g) == 0 || g[0][1] != "influenza_faelle" && g[0][1] != "influenza_inzidenz" || g[0][2] != "land" || g[0][3] != "00" ||
		!g[0][4].(time.Time).Equal(time.Date(2026, 10, 26, 0, 0, 0, 0, time.UTC)) || g[0][5] != uint32(604800) {
		t.Fatalf("Influenza: %v", g[:1])
	}
	a = verarbeite(t, p, antwort("rki", "x/ARE-Konsultationsinzidenz.tsv", umweltZeit, testdatei(t, "rki_are.tsv")))
	g = a.z["umwelt_gebiet"]
	if len(g) == 0 || g[0][1] != "are_konsultationen_je_100000" || g[0][3] != "00" || g[0][6] != float32(1337) {
		t.Fatalf("ARE: %v", g[:1])
	}
	for _, z := range g {
		if len(z[3].(string)) != 2 {
			t.Fatalf("Land %q nicht zweistellig", z[3])
		}
	}
}

// Echte Dateien vom 17.12.2026, gekürzt: die ersten 110 Zeilen des Gemeindeverzeichnisses (Stand 30.09.2026) und Zeilen
// des GISD für Flensburg und München.
func TestProfil(t *testing.T) {
	p := NeuProfil()
	a := verarbeite(t, p, antwort("destatis_gemeinden", "x", umweltZeit, testdatei(t, "destatis_gemeinden.xlsx")))
	werte := map[string]float64{}
	for _, z := range a.z["umwelt_profil"] {
		if z[3] == "01051001" {
			werte[z[1].(string)] = z[4].(float64)
			if z[2] != "gemeinde" || !z[5].(time.Time).Equal(time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC)) {
				t.Fatalf("Zeile: %v", z)
			}
		}
	}
	// Albersdorf (Dithmarschen): 17,12 km², 3.715 Einwohner, gering besiedelt, 9,283995 O 54,146557 N
	if werte["flaeche_km2"] != 17.12 || werte["einwohner"] != 3715 || werte["verstaedterung"] != 3 || werte["mitte_lat"] != 54.146557 || werte["mitte_lon"] != 9.283995 {
		t.Fatalf("Albersdorf: %v", werte)
	}
	a = verarbeite(t, p, antwort("rki_gisd", "x/GISD_Bund.tsv", umweltZeit, testdatei(t, "rki_gisd.tsv")))
	g := a.z["umwelt_profil"]
	// je Gebiet nur das neueste Jahr (2023): Flensburg Gemeinde und Kreis, München; Postleitzahlen bleiben weg
	if len(g) != 6 {
		t.Fatalf("%d Zeilen: %v", len(g), g)
	}
	for _, z := range g {
		if z[3] == "09162000" && z[1] == "gisd_quintil" && z[4] != float64(1) || !z[5].(time.Time).Equal(time.Date(2023, 12, 31, 0, 0, 0, 0, time.UTC)) {
			t.Fatalf("Zeile: %v", z)
		}
	}
}

// Echte Wochendatei der Netzlast ab Montag, 14.12.2026 (Ortszeit), abgerufen am 17.12.2026: die Stunden danach sind null.
func TestSMARD(t *testing.T) {
	p := NeuSMARD()
	p.setzeUmwelt(umweltAb)
	a := verarbeite(t, p, antwort("smard", "https://www.smard.de/app/chart_data/410/DE/410_DE_hour_1797202800000.json", umweltZeit, testdatei(t, "smard_410_1797202800000.json")))
	g := a.z["umwelt_gebiet"]
	if len(g) < 60 || len(g) >= 168 {
		t.Fatalf("%d Stunden, erwartet die bis zum Abruf", len(g))
	}
	if g[0][1] != "netzlast_mwh" || g[0][3] != "00" || !g[0][4].(time.Time).Equal(time.Date(2026, 12, 13, 23, 0, 0, 0, time.UTC)) || g[0][6] != float32(47539.93) {
		t.Fatalf("erste Stunde: %v", g[0])
	}
}

// Echte Vorhersage vom 24.12.2026; die Stufen im Winter sind alle 0, deshalb ein Wert und eine Lücke von Hand.
func TestPollen(t *testing.T) {
	p := NeuPollen()
	p.setzeUmwelt(umweltAb)
	roh := string(testdatei(t, "dwd_pollen.json"))
	stelle := `"partregion_id":11,"Pollen":{"Ambrosia":{"tomorrow":"0","today":"0","dayafter_to":"0"}`
	if !strings.Contains(roh, stelle) {
		t.Fatal("Testdatei hat sich geändert")
	}
	roh = strings.Replace(roh, stelle, `"partregion_id":11,"Pollen":{"Ambrosia":{"tomorrow":"3","today":"1-2","dayafter_to":"-1"}`, 1)
	a := verarbeite(t, p, antwort("dwd_pollen", "x/s31fg.json", umweltZeit, []byte(roh)))
	werte := map[string]float32{}
	for _, z := range a.z["umwelt_punkt"] {
		werte[z[1].(string)+"|"+z[2].(string)+"|"+z[3].(time.Time).Format(time.DateOnly)] = z[5].(float32)
	}
	// 27 Gebiete, 8 Arten, 3 Tage, ohne die Lücke
	if len(werte) != 27*8*3-1 {
		t.Fatalf("%d Werte", len(werte))
	}
	for s, w := range map[string]float32{"pollen_ambrosia|11|2026-12-24": 1.5, "pollen_ambrosia|11|2026-12-25": 3, "pollen_hasel|20|2026-12-26": 0} {
		if x, ok := werte[s]; !ok || x != w {
			t.Errorf("%s: %v (%v), erwartet %v", s, x, ok, w)
		}
	}
	if _, ok := werte["pollen_ambrosia|11|2026-12-26"]; ok {
		t.Error("fehlende Angabe (-1) steht als Wert da")
	}
	// jeder Wert gehört zu einem Gebiet mit Ort
	orte := map[any]bool{}
	for _, z := range a.z["umwelt_ort"] {
		orte[z[1]] = true
	}
	for _, z := range a.z["umwelt_punkt"] {
		if !orte[z[2]] {
			t.Fatalf("Gebiet %v hat keinen Ort", z[2])
		}
	}
	if err := p.Verarbeite(antwort("dwd_pollen", "x", umweltZeit, []byte(strings.Replace(roh, `"1-2","dayafter_to":"-1"`, `"9","dayafter_to":"-1"`, 1))), &sammler{}); err == nil {
		t.Error("unbekannte Stufe 9 ohne Fehler")
	}
}

// Echte Vorhersage vom 24.12.2026 für 38 Stationen.
func TestUVIndex(t *testing.T) {
	p := NeuUVIndex()
	p.setzeUmwelt(umweltAb)
	a := verarbeite(t, p, antwort("dwd_uv", "x/uvi.json", umweltZeit, testdatei(t, "dwd_uvi.json")))
	if n, o := len(a.z["umwelt_punkt"]), len(a.z["umwelt_ort"]); n != 38*3 || o != 38 {
		t.Fatalf("%d Werte und %d Orte, erwartet 114 und 38", n, o)
	}
	werte := map[string]float32{}
	for _, z := range a.z["umwelt_punkt"] {
		werte[z[2].(string)+"|"+z[3].(time.Time).Format(time.DateOnly)] = z[5].(float32)
	}
	// Freiburg: heute 1, morgen 0, übermorgen 1
	if werte["1443|2026-12-24"] != 1 || werte["1443|2026-12-25"] != 0 || werte["1443|2026-12-26"] != 1 {
		t.Fatalf("Freiburg: %v", werte)
	}
}

// Echte Ozonwerte von Neuruppin und Berlin-Wedding über das Ende der Sommerzeit am 25.10.2026: Das UBA rechnet durchgehend in
// MEZ. Die Erwartung stammt vom Berliner Messnetz: Es stempelt das Ende der Stunde mit Abstand zu UTC,
// 69 µg/m³ um 14:00 UTC gehören also zur Stunde ab 13:00 UTC, beim UBA „14:00“.
func TestUBALuftZeitIstMEZ(t *testing.T) {
	p := NeuUBALuft()
	p.setzeUmwelt(umweltAb)
	a := verarbeite(t, p, antwort("uba_luft", "x/measures/json?component=3&scope=2", umweltZeit, testdatei(t, "uba_o3_zeitumstellung.json")))
	werte := map[time.Time]float32{}
	for _, z := range a.z["umwelt_punkt"] {
		if z[1] != "o3_ug_m3" || z[4] != uint32(3600) {
			t.Fatalf("Zeile: %v", z)
		}
		if z[2] == "121" {
			werte[z[3].(time.Time)] = z[5].(float32)
		}
	}
	// 33 Stunden ohne Lücke; fehlende Werte (null) bei Neuruppin bleiben weg
	if len(werte) != 33 || len(a.z["umwelt_punkt"]) != 33+32 {
		t.Fatalf("%d Werte in Wedding, %d zusammen", len(werte), len(a.z["umwelt_punkt"]))
	}
	for s, w := range map[string]float32{"2026-10-24 18:00": 39, "2026-10-24 19:00": 46, "2026-10-25 13:00": 69, "2026-10-26 02:00": 57} {
		zeit, _ := time.Parse("2006-01-02 15:04", s)
		if x, ok := werte[zeit]; !ok || x != w {
			t.Errorf("%s UTC: %v (%v), erwartet %v", s, x, ok, w)
		}
	}
	a = verarbeite(t, p, antwort("uba_luft", "x/meta/json?use=measure", umweltZeit, testdatei(t, "uba_stationen.json")))
	o := a.z["umwelt_ort"]
	if len(o) != 3 || o[0][1] != "121" || o[0][3] != float32(52.543) || o[0][4] != float32(13.3493) || o[0][7].(map[string]string)["art"] != "Hintergrund" ||
		o[1][7].(map[string]string)["art"] != "Verkehr" {
		t.Fatalf("Stationen: %v", o)
	}
}

// Echte Datei vom 25.12.2026, vier Messstellen, eine davon ohne Wert.
func TestBfSODL(t *testing.T) {
	p := NeuBfSODL()
	p.setzeUmwelt(umweltAb)
	roh := testdatei(t, "bfs_odl.json")
	a := verarbeite(t, p, antwort("bfs_odl", "x", umweltZeit, roh))
	w, o := a.z["umwelt_punkt"], a.z["umwelt_ort"]
	if len(w) != 3 || len(o) != 4 {
		t.Fatalf("%d Werte und %d Messstellen, erwartet 3 und 4", len(w), len(o))
	}
	// Weilburg, Stunde von 22 bis 23 Uhr UTC
	if w[0][2] != "065330171" || !w[0][3].(time.Time).Equal(time.Date(2026, 12, 24, 22, 0, 0, 0, time.UTC)) || w[0][5] != float32(0.118) ||
		o[0][2] != "Weilburg" || o[0][3] != float32(50.48) || o[0][4] != float32(8.24) || *o[0][5].(*float32) != 189 {
		t.Fatalf("Weilburg: %v %v", w[0], o[0])
	}
	// eine andere Einheit darf nicht als µSv/h in die Tabelle
	if err := p.Verarbeite(antwort("bfs_odl", "x", umweltZeit, []byte(strings.Replace(string(roh), "µSv/h", "nSv/h", 1))), &sammler{}); err == nil {
		t.Error("andere Einheit ohne Fehler")
	}
}
