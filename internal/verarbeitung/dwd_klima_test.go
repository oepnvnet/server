package verarbeitung

import (
	"testing"
	"time"
)

// Echte Antworten vom 17.12.2026: Großenkneten (Temperatur, zehn Minuten), Station 11 (Wind), Großenkneten (Tageswerte
// mit Schneehöhe seit 14.06.2025) und der Anfang der Stationsliste.
func TestDWDKlima(t *testing.T) {
	p := NeuDWDKlima()
	p.setzeUmwelt(UmweltKontext{Ab: time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC)})
	a := verarbeite(t, p, antwort("dwd_zehn_tu", "https://x/10minutenwerte_TU_00044_now.zip", umweltZeit, testdatei(t, "dwd_zehn_tu_now.zip")))
	w := a.z["umwelt_punkt"]
	// drei Größen je zehn Minuten (TT_10, TM5_10, RF_10), PP_10 und TD_10 bleiben weg
	if len(w) == 0 || len(w)%3 != 0 {
		t.Fatalf("%d Werte", len(w))
	}
	if w[0][1] != "temperatur_c" || w[0][2] != "00044" || !w[0][3].(time.Time).Equal(time.Date(2026, 12, 16, 23, 50, 0, 0, time.UTC)) || w[0][4] != uint32(600) || w[0][5] != float32(7.9) {
		t.Fatalf("erster Wert: %v", w[0])
	}
	if w[1][1] != "temperatur_boden_c" || w[2][1] != "feuchte_prozent" {
		t.Fatalf("Größen: %v %v", w[1][1], w[2][1])
	}
	if a = verarbeite(t, p, antwort("dwd_zehn_ff", "https://x/10minutenwerte_wind_00011_now.zip", umweltZeit, testdatei(t, "dwd_zehn_ff_now.zip"))); a.z["umwelt_punkt"][0][1] != "wind_ms" || a.z["umwelt_punkt"][0][5] != float32(1.7) {
		t.Fatalf("Wind: %v", a.z["umwelt_punkt"][0])
	}

	a = verarbeite(t, p, antwort("dwd_schnee", "https://x/tageswerte_RR_00044_akt.zip", umweltZeit, testdatei(t, "dwd_tag_rr_akt.zip")))
	tage := map[string]int{}
	var letzte []any
	for _, z := range a.z["umwelt_punkt"] {
		if z[3].(time.Time).Before(time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC)) {
			t.Fatalf("Wert vor umwelt.ab: %v", z)
		}
		tage[z[1].(string)]++
		letzte = z
	}
	// 6.10. bis 15.12.2026 sind 71 Tage; an drei fehlt der Niederschlag (-999)
	if tage["niederschlag_mm"] != 68 || tage["schneehoehe_cm"] != 71 || letzte[4] != uint32(86400) || !letzte[3].(time.Time).Equal(time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("Tageswerte %v, letzter %v", tage, letzte)
	}

	// Stundenwerte der Sichtweite, wie der Nachtrag sie gekürzt ablegt (Text statt ZIP)
	a = verarbeite(t, p, antwort("dwd_sicht", "https://x/stundenwerte_VV_00096_akt.zip", umweltZeit, testdatei(t, "dwd_sicht_gekuerzt.txt")))
	if s := a.z["umwelt_punkt"]; len(s) != 3 || s[0][1] != "sichtweite_m" || s[0][2] != "00096" || s[0][4] != uint32(3600) ||
		!s[0][3].(time.Time).Equal(time.Date(2026, 12, 15, 23, 0, 0, 0, time.UTC)) {
		t.Fatalf("Sichtweite: %v", s)
	}

	a = verarbeite(t, p, antwort("dwd_zehn_tu", "https://x/now/zehn_now_tu_Beschreibung_Stationen.txt", umweltZeit, testdatei(t, "dwd_zehn_tu_stationen.txt")))
	o := a.z["umwelt_ort"]
	if len(o) != 4 || o[0][1] != "00044" || o[0][2] != "Großenkneten" || o[0][6] != "03" || o[3][2] != "Alsfeld-Eifa" || o[3][6] != "06" || *o[1][5].(*float32) != 374 {
		t.Fatalf("Stationen: %v", o)
	}
}
