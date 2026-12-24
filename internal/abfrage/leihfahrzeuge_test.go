package abfrage

import (
	"context"
	"strings"
	"testing"

	"github.com/oepnvnet/server/internal/einstellungen"
)

// Rad oder Roller nach den Mustern aus editor.leih_arten; die erste passende Art gilt.
func TestLeihArt(t *testing.T) {
	d, _ := anlagenDienst(t, einstellungen.Vorgaben().Editor)
	for _, f := range []struct{ system, typ, art string }{
		{"https://gbfs.api.ridedott.com/public/v2/munich", "dott_bicycle", "Rad"},
		{"https://gbfs.api.ridedott.com/public/v2/munich", "dott_scooter", "Roller"},
		{"https://gbfs.nextbike.net/maps/gbfs/v2/nextbike_kg/de", "196", "Rad"},
		{"https://gbfs.api.ridedott.com/public/v2/munich", "", "Roller"},
		{"https://api.mobidata-bw.de/sharing/gbfs/v3/stadtmobil_karlsruhe", "SMK:VehicleType:seatibiza", "Auto"},
		{"https://example.org/gbfs", "42", "Leihfahrzeug"},
	} {
		if a, _ := d.leihArt(f.system, f.typ); a != f.art {
			t.Errorf("%s %s: %s, erwartet %s", f.system, f.typ, a, f.art)
		}
	}
	e := einstellungen.Vorgaben().Editor
	e.LeihArten, e.LeihSonst = []string{"Moped|Mopeds|emmy"}, "Sonstiges|Sonstige" // andere Werte als die Vorgabe
	d, _ = anlagenDienst(t, e)
	if a, m := d.leihArt("https://emmy.de/gbfs", "x"); a != "Moped" || m != "Mopeds" {
		t.Fatalf("eigene Arten: %s %s", a, m)
	}
	if a, _ := d.leihArt("https://gbfs.api.ridedott.com", "dott_scooter"); a != "Sonstiges" {
		t.Fatalf("ohne Muster: %s", a)
	}
}

func TestLeihPunkt(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.LeihUmkreis = 150
	d, l := anlagenDienst(t, e, regel{"FROM gbfs_fahrzeug", [][]any{
		{0.0, 0.0, "https://gbfs.api.ridedott.com/public/v2/cologne", "dott_scooter", uint64(26)},
		{0.0, 0.0, "https://gbfs.nextbike.net/maps/gbfs/v2/nextbike_kg/de", "196", uint64(8)},
		{0.0, 0.0, "https://api.mobidata-bw.de/sharing/gbfs/v3/callabike", "CAB:VehicleType:1", uint64(24)}}})
	b, err := d.LeihPunkt(context.Background(), Leihfrage{Zeit: "2026-10-08T06:00:00Z", Lat: 50.943, Lon: 6.958})
	if err != nil {
		t.Fatal(err)
	}
	if b.UmkreisM != 150 || b.Gesamt != 58 || len(b.Arten) != 2 || b.Arten[0].Art != "Rad" || b.Arten[0].Anzahl != 32 || b.Arten[1].Anzahl != 26 {
		t.Fatalf("Bestand: %+v", b)
	}
	if strings.Join(b.Anbieter, ",") != "mobidata-bw,nextbike,ridedott" {
		t.Fatalf("Anbieter: %v", b.Anbieter)
	}
	if !strings.Contains(l.sqls[0], "geoDistance") || !strings.Contains(l.sqls[0], "LIMIT 1 BY quelle, system, fahrzeug_id") {
		t.Fatalf("SQL: %s", l.sqls[0])
	}
	if _, err := d.LeihPunkt(context.Background(), Leihfrage{Zeit: "2026-10-08T06:00:00Z"}); err == nil || !strings.Contains(err.Error(), "Punkt") {
		t.Fatalf("ohne Punkt: %v", err)
	}
}

func TestLeihKarte(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.LeihMaxBreiteKm = 20
	d, _ := anlagenDienst(t, e, regel{"FROM gbfs_fahrzeug", [][]any{
		{50.95, 6.92, "https://gbfs.api.ridedott.com/public/v2/cologne", "dott_scooter", uint64(38)},
		{50.95, 6.92, "https://gbfs.nextbike.net/x/de", "196", uint64(2)},
		{50.965, 6.95, "https://gbfs.api.ridedott.com/public/v2/cologne", "dott_scooter", uint64(28)}}})
	b, err := d.LeihKarte(context.Background(), Leihfrage{Zeit: "2026-10-08T06:00:00Z", Rahmen: []float64{6.90, 50.92, 7.00, 50.98}})
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Zellen) != 2 || b.Zellen[0].Gesamt != 40 || b.Gesamt != 68 {
		t.Fatalf("Raster: %+v", b)
	}
	// Ausschnitt breiter als editor.leih_max_breite_km: verständlicher Hinweis
	if _, err := d.LeihKarte(context.Background(), Leihfrage{Zeit: "2026-10-08T06:00:00Z", Rahmen: []float64{6, 50, 8, 51}}); err == nil || !strings.Contains(err.Error(), "Hineinzoomen") {
		t.Fatalf("zu breit: %v", err)
	}
}

// Tagesprofil: nur Stunden aus editor.leih_stunden, die schon vorbei sind.
func TestLeihAmBahnhof(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.LeihStunden = []int{7, 12, 18} // jetzt ist 08.10. 11:00 UTC, also 13:00 in Berlin
	d, l := anlagenDienst(t, e,
		regel{"FROM ankunft_bahnhof_aktuell", [][]any{{50.943, 6.958, uint64(145)}}},
		regel{"FROM gbfs_fahrzeug", [][]any{{0.0, 0.0, "https://gbfs.api.ridedott.com/public/v2/cologne", "dott_scooter", uint64(5)}}})
	b, err := d.LeihAmBahnhof(context.Background(), Leihfrage{Von: "2026-10-08", Bis: "2026-10-08", Bahnhof: "Köln Hbf"})
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Stunden) != 2 || b.Stunden[0].Stunde != 7 || b.Stunden[1].Gesamt != 5 || b.UmkreisM != e.LeihUmkreis {
		t.Fatalf("Profil: %+v", b)
	}
	n := 0
	for _, s := range l.sqls {
		if strings.Contains(s, "FROM gbfs_fahrzeug") {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("je vergangener Stunde eine Abfrage erwartet, %d", n)
	}
}

func TestAnbieterName(t *testing.T) {
	for in, soll := range map[string]string{
		"https://gbfs.api.ridedott.com/public/v2/cologne":       "ridedott",
		"https://data.lime.bike/api/partners/v2/gbfs/frankfurt": "lime",
		"https://gbfs.nextbike.net/maps/gbfs/v2/nextbike_kg/de": "nextbike",
	} {
		if n := anbieterName(in); n != soll {
			t.Errorf("%s: %s, erwartet %s", in, n, soll)
		}
	}
}
