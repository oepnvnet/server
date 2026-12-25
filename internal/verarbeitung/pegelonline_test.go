package verarbeitung

import (
	"testing"
	"time"
)

const pegelAPI = "https://www.pegelonline.wsv.de/webservices/rest-api/v2/"

// Echte Antworten vom 17.12.2026, gekürzt: drei Pegel der Übersicht und die ersten sechs Werte von Celle (W).
func TestPegelonlineOrteUndWerte(t *testing.T) {
	p := NeuPegelonline()
	a := verarbeite(t, p, antwort("pegelonline", pegelAPI+"stations.json?includeTimeseries=true", umweltZeit, testdatei(t, "pegelonline_stationen.json")))
	orte := a.z["umwelt_ort"]
	if len(orte) != 3 {
		t.Fatalf("%d Orte, erwartet 3", len(orte))
	}
	kaub := orte[1]
	if kaub[1] != "1d26e504-7f9e-480a-b52c-5932be6549ab" || kaub[2] != "KAUB" || kaub[3].(float32) < 50.08 || kaub[3].(float32) > 50.09 {
		t.Fatalf("Kaub: %v", kaub[:5])
	}
	if d := kaub[7].(map[string]string); d["gewaesser"] != "RHEIN" || d["zeitreihen"] == "" {
		t.Fatalf("Angaben zu Kaub: %v", d)
	}

	strom := pegelAPI + "stations/b475386c-30cc-453a-b3b7-1d17ace13595/W/measurements.json"
	p.setzeUmwelt(UmweltKontext{Ab: time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC)})
	a = verarbeite(t, p, antwort("pegelonline", strom+"?start=P31D", umweltZeit, testdatei(t, "pegelonline_messwerte.json")))
	w := a.z["umwelt_punkt"]
	if len(w) != 6 {
		t.Fatalf("%d Werte, erwartet 6", len(w))
	}
	if w[0][1] != "wasserstand_cm" || w[0][2] != "b475386c-30cc-453a-b3b7-1d17ace13595" || !w[0][3].(time.Time).Equal(time.Date(2026, 11, 16, 8, 45, 0, 0, time.UTC)) ||
		w[0][4] != uint32(900) || w[0][5] != float32(120) {
		t.Fatalf("erster Wert: %v", w[0])
	}
	// minütliche Werte nur auf dem 15-Minuten-Raster
	minuetlich := `[{"timestamp":"2026-12-16T10:00:00+01:00","value":512.0},{"timestamp":"2026-12-16T10:01:00+01:00","value":513.0},{"timestamp":"2026-12-16T10:15:00+01:00","value":515.0}]`
	if a = verarbeite(t, p, antwort("pegelonline", strom, umweltZeit, []byte(minuetlich))); len(a.z["umwelt_punkt"]) != 2 || a.z["umwelt_punkt"][1][5] != float32(515) {
		t.Fatalf("minütliche Werte: %v", a.z["umwelt_punkt"])
	}
	// Werte vor umwelt.ab fallen weg
	p.setzeUmwelt(UmweltKontext{Ab: time.Date(2026, 11, 17, 0, 0, 0, 0, time.UTC)})
	if a = verarbeite(t, p, antwort("pegelonline", strom, umweltZeit, testdatei(t, "pegelonline_messwerte.json"))); len(a.z["umwelt_punkt"]) != 0 {
		t.Fatalf("%d Werte vor umwelt.ab geschrieben", len(a.z["umwelt_punkt"]))
	}
}
