package verarbeitung

import (
	"archive/zip"
	"bytes"
	"fmt"
	"maps"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/rohspeicher"
)

// sammler ist eine Ausgabe, die alle Zeilen im Speicher sammelt.
type sammler struct{ z datenbank.Zeilen }

func (s *sammler) Fuege(tabelle string, werte ...any) error {
	if s.z == nil {
		s.z = datenbank.Zeilen{}
	}
	s.z.Fuege(tabelle, werte...)
	return nil
}

func baueGTFS(t *testing.T, dateien map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, inhalt := range dateien {
		f, _ := w.Create(name)
		f.Write([]byte(inhalt))
	}
	w.Close()
	return buf.Bytes()
}

var beispielGTFS = map[string]string{
	"agency.txt":         "\xef\xbb\xbfagency_id,agency_name,agency_url,agency_timezone\nDB,DB Fernverkehr,https://bahn.de,Europe/Berlin\n",
	"routes.txt":         "route_id,agency_id,route_short_name,route_long_name,route_type\nR1,DB,ICE 1,,101\n",
	"stops.txt":          "stop_id,stop_name,stop_lat,stop_lon,location_type,parent_station,platform_code\nS1,Hamburg Hbf,53.55,10.00,0,,7\nS2,Berlin Hbf,52.52,13.36,1,,\n",
	"trips.txt":          "route_id,service_id,trip_id,trip_headsign,trip_short_name,direction_id\nR1,W,T1,Berlin Hbf,1096,0\n",
	"stop_times.txt":     "trip_id,arrival_time,departure_time,stop_id,stop_sequence\nT1,,08:00:00,S1,1\nT1,25:10:30,25:12:00,S2,2\n",
	"calendar.txt":       "service_id,monday,tuesday,wednesday,thursday,friday,saturday,sunday,start_date,end_date\nW,1,1,1,1,1,0,0,20261001,20261231\n",
	"calendar_dates.txt": "service_id,date,exception_type\nW,20261003,2\n",
}

func TestGTFSAlleDateien(t *testing.T) {
	inhalt := baueGTFS(t, beispielGTFS)
	k := Kontext{Quelle: "delfi_gtfs", Datensatz: rohspeicher.Datensatz{Zeit: time.Date(2026, 10, 6, 1, 0, 0, 0, time.UTC), Strom: "https://x/latest.zip", Art: rohspeicher.ArtAntwort, Meta: map[string]string{"etag": `"e1"`}, Inhalt: inhalt}}
	aus := &sammler{}
	if err := (&GTFS{}).Verarbeite(k, aus); err != nil {
		t.Fatal(err)
	}
	erwartet := map[string]int{"gtfs_version": 1, "gtfs_betreiber": 1, "gtfs_linie": 1, "gtfs_haltestelle": 2, "gtfs_fahrt": 1, "gtfs_fahrtinhalt": 2, "gtfs_kalender": 1, "gtfs_kalender_ausnahme": 1}
	for tab, n := range erwartet {
		if len(aus.z[tab]) != n {
			t.Errorf("%s: %d Zeilen, erwartet %d", tab, len(aus.z[tab]), n)
		}
		for _, z := range aus.z[tab] {
			if len(z) != len(datenbank.Spalten[tab]) {
				t.Fatalf("%s: %d Werte, Schema hat %d Spalten", tab, len(z), len(datenbank.Spalten[tab]))
			}
		}
	}
	if aus.z["gtfs_betreiber"][0][2] != "DB" {
		t.Fatalf("BOM im Kopf nicht entfernt: %v", aus.z["gtfs_betreiber"][0])
	}
	halt := aus.z["gtfs_fahrtinhalt"]
	if halt[0][2] != aus.z["gtfs_fahrt"][0][8] || halt[0][2] == uint64(0) {
		t.Fatalf("Fahrt verweist nicht auf ihren Inhalt: %v %v", aus.z["gtfs_fahrt"][0], halt[0])
	}
	if an := halt[0][5].(*int32); an != nil {
		t.Fatalf("leere Ankunft soll NULL sein, ist %d", *an)
	}
	if an := halt[1][5].(*int32); an == nil || *an != 25*3600+10*60+30 {
		t.Fatalf("Ankunft nach Mitternacht falsch: %v", an)
	}
	if aus.z["gtfs_kalender"][0][3] != uint8(0b0011111) {
		t.Fatalf("Wochentage: %v", aus.z["gtfs_kalender"][0][3])
	}
	if aus.z["gtfs_fahrt"][0][6] != "1096" || aus.z["gtfs_linie"][0][6] != uint16(101) {
		t.Fatalf("Fahrt oder Linie falsch: %v %v", aus.z["gtfs_fahrt"][0], aus.z["gtfs_linie"][0])
	}

	// gleiche Version ein zweites Mal: wird übersprungen
	aus2 := &sammler{}
	g := &GTFS{}
	g.Verarbeite(k, &sammler{})
	g.Verarbeite(k, aus2)
	if len(aus2.z) != 0 {
		t.Fatalf("bekannte Version erneut eingelesen: %v", aus2.z)
	}
}

// Fahrten mit gleichen Halten teilen einen Inhalt; schon gespeicherte Inhalte entstehen nicht neu.
func TestGTFSFahrtinhalte(t *testing.T) {
	for _, fall := range []struct {
		name, stopTimes string
	}{
		{"gruppiert", `trip_id,arrival_time,departure_time,stop_id,stop_sequence
T1,08:00:00,08:00:00,S1,1
T1,08:30:00,08:31:00,S2,2
T2,08:00:00,08:00:00,S1,1
T2,08:30:00,08:31:00,S2,2
T3,09:30:00,09:31:00,S2,2
T3,09:00:00,09:00:00,S1,1
`},
		{"durcheinander", `trip_id,arrival_time,departure_time,stop_id,stop_sequence
T1,08:00:00,08:00:00,S1,1
T2,08:00:00,08:00:00,S1,1
T3,09:30:00,09:31:00,S2,2
T1,08:30:00,08:31:00,S2,2
T2,08:30:00,08:31:00,S2,2
T3,09:00:00,09:00:00,S1,1
`},
	} {
		t.Run(fall.name, func(t *testing.T) {
			dateien := map[string]string{}
			for k, v := range beispielGTFS {
				dateien[k] = v
			}
			dateien["trips.txt"] = `route_id,service_id,trip_id
R1,W,T1
R1,W,T2
R1,W,T3
R1,W,T4
`
			dateien["stop_times.txt"] = fall.stopTimes
			k := Kontext{Quelle: "q", Datensatz: rohspeicher.Datensatz{Strom: "s", Art: rohspeicher.ArtAntwort, Inhalt: baueGTFS(t, dateien)}}
			aus := &sammler{}
			if err := (&GTFS{}).Verarbeite(k, aus); err != nil {
				t.Fatal(err)
			}
			inhalt := map[string]uint64{}
			for _, z := range aus.z["gtfs_fahrt"] {
				inhalt[z[2].(string)] = z[8].(uint64)
			}
			if inhalt["T1"] != inhalt["T2"] || inhalt["T1"] == inhalt["T3"] || inhalt["T4"] != 0 {
				t.Fatalf("Inhalte je Fahrt: %v", inhalt)
			}
			zeilen := aus.z["gtfs_fahrtinhalt"]
			if len(zeilen) < 4 {
				t.Fatalf("%d Inhaltszeilen, erwartet mindestens 4 (zwei Inhalte mit je zwei Halten)", len(zeilen))
			}
			if fall.name == "gruppiert" && len(zeilen) != 4 {
				t.Fatalf("%d Inhaltszeilen, erwartet 4: %v", len(zeilen), zeilen)
			}
			for _, z := range zeilen {
				if z[2] == inhalt["T3"] && z[3] == uint32(1) && *z[5].(*int32) != 9*3600 {
					t.Fatalf("T3 nicht nach stop_sequence geordnet: %v", z)
				}
			}

			// neue Versionen mit denselben Fahrten: nur die Verweise kommen neu. Ein ungruppierter Feed
			// hinterlässt beim ersten Mal Bruchstücke; ab der nächsten Version liest der Parser ihn gleich ganz.
			g := &GTFS{Inhalte: func(q string) map[uint64]struct{} {
				return map[uint64]struct{}{inhalt["T1"]: {}, inhalt["T3"]: {}}
			}}
			for i := 1; i <= 2; i++ {
				neu := maps.Clone(dateien)
				neu["feed_info.txt"] = fmt.Sprintf("feed_version\n%d\n", i)
				k.Datensatz.Inhalt = baueGTFS(t, neu)
				aus2 := &sammler{}
				if err := g.Verarbeite(k, aus2); err != nil {
					t.Fatal(err)
				}
				if len(aus2.z["gtfs_fahrt"]) != 4 {
					t.Fatalf("Version %d: %d Fahrten", i, len(aus2.z["gtfs_fahrt"]))
				}
				for _, z := range aus2.z["gtfs_fahrtinhalt"] {
					if z[2] == inhalt["T1"] || z[2] == inhalt["T3"] || fall.name == "gruppiert" || i == 2 {
						t.Fatalf("Version %d: bekannter Inhalt neu geschrieben: %v", i, z)
					}
				}
			}
		})
	}
}

func TestGTFSKaputtesZip(t *testing.T) {
	k := Kontext{Quelle: "q", Datensatz: rohspeicher.Datensatz{Art: rohspeicher.ArtAntwort, Inhalt: []byte("kein zip")}}
	if err := (&GTFS{}).Verarbeite(k, &sammler{}); err == nil {
		t.Fatal("kaputtes Zip soll einen Fehler für die Quarantäne liefern")
	}
}

// Verläufe nur mit verlaeufe = true der Quelle: je Fahrt mit shape_id eine Zeile, je Punkt eine Zeile, gleiche Version.
func TestGTFSVerlaeufe(t *testing.T) {
	dateien := map[string]string{}
	for n, i := range beispielGTFS {
		dateien[n] = i
	}
	dateien["trips.txt"] = "route_id,service_id,trip_id,trip_headsign,trip_short_name,direction_id,shape_id\nR1,W,T1,Berlin Hbf,1096,0,SH1\nR1,W,T2,Berlin Hbf,1098,0,\n"
	dateien["shapes.txt"] = "shape_id,shape_pt_lat,shape_pt_lon,shape_pt_sequence\nSH1,53.55,10.00,0\nSH1,53.10,11.50,1\nSH1,52.52,13.36,2\n"
	inhalt := baueGTFS(t, dateien)
	k := Kontext{Quelle: "delfi_original_gtfs", Datensatz: rohspeicher.Datensatz{Zeit: time.Date(2026, 10, 9, 1, 0, 0, 0, time.UTC), Strom: "s", Art: rohspeicher.ArtAntwort, Inhalt: inhalt}}
	aus := &sammler{}
	if err := (&GTFS{}).Verarbeite(k, aus); err != nil {
		t.Fatal(err)
	}
	if len(aus.z["gtfs_fahrtverlauf"])+len(aus.z["gtfs_verlaufpunkt"]) != 0 {
		t.Fatalf("Verläufe ohne Einstellung: %v", aus.z)
	}
	k.Verlaeufe = true
	aus = &sammler{}
	if err := (&GTFS{}).Verarbeite(k, aus); err != nil {
		t.Fatal(err)
	}
	f, p := aus.z["gtfs_fahrtverlauf"], aus.z["gtfs_verlaufpunkt"]
	if len(f) != 1 || f[0][2] != "T1" || f[0][3] != "SH1" || f[0][1] != GTFSVersion(inhalt) || len(p) != 3 || p[1][3] != uint32(1) || p[2][4] != float32(52.52) {
		t.Fatalf("Verläufe: %v %v", f, p)
	}
	for _, tab := range []string{"gtfs_fahrtverlauf", "gtfs_verlaufpunkt"} {
		if len(aus.z[tab][0]) != len(datenbank.Spalten[tab]) {
			t.Fatalf("%s: Werte passen nicht zum Schema", tab)
		}
	}
}

// Die Version hängt am Inhalt, nicht daran, wie das Zip gepackt ist (#39): anders gepackt und in anderer Reihenfolge
// dieselbe, bei einem geänderten Byte oder Dateinamen eine andere.
func TestGTFSVersionAusInhalt(t *testing.T) {
	packe := func(methode uint16, namen []string, dateien map[string]string) []byte {
		var b bytes.Buffer
		w := zip.NewWriter(&b)
		for _, n := range namen {
			f, err := w.CreateHeader(&zip.FileHeader{Name: n, Method: methode, Modified: time.Unix(int64(methode)*1e8, 0)})
			if err != nil {
				t.Fatal(err)
			}
			f.Write([]byte(dateien[n]))
		}
		w.Close()
		return b.Bytes()
	}
	inhalt := map[string]string{"stops.txt": "stop_id\nA\n", "trips.txt": "trip_id\nT1\n", "fahrten.txt": "trip_id\nT1\n"}
	a, b := packe(zip.Deflate, []string{"stops.txt", "trips.txt"}, inhalt), packe(zip.Store, []string{"trips.txt", "stops.txt"}, inhalt)
	va, ga := gtfsFassung(a)
	vb, gb := gtfsFassung(b)
	if bytes.Equal(a, b) || va != vb || ga != gb || ga != uint64(len(inhalt["stops.txt"])+len(inhalt["trips.txt"])) || GTFSVersion(a) != va || len(va) != 16 {
		t.Fatalf("gleicher Inhalt: %s (%d) und %s (%d)", va, ga, vb, gb)
	}
	if v := GTFSVersion(packe(zip.Deflate, []string{"stops.txt", "fahrten.txt"}, inhalt)); v == va {
		t.Fatal("anderer Dateiname, gleiche Version")
	}
	inhalt["trips.txt"] = "trip_id\nT2\n"
	if v := GTFSVersion(packe(zip.Deflate, []string{"stops.txt", "trips.txt"}, inhalt)); v == va {
		t.Fatal("anderer Inhalt, gleiche Version")
	}
	if v, g := gtfsFassung([]byte("kein Zip")); len(v) != 16 || g != 8 {
		t.Fatalf("kein Zip: %s %d", v, g)
	}
}
