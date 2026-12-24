package verarbeitung

import (
	"fmt"
	"testing"
	"time"

	"github.com/MobilityData/gtfs-realtime-bindings/golang/gtfs"
	"google.golang.org/protobuf/proto"

	"github.com/oepnvnet/server/internal/rohspeicher"
)

func feedMit(t *testing.T, verspaetung int32, mitMeldung bool) []byte {
	t.Helper()
	ts := uint64(1791256000)
	f := &gtfs.FeedMessage{
		Header: &gtfs.FeedHeader{GtfsRealtimeVersion: proto.String("2.0"), Timestamp: &ts},
		Entity: []*gtfs.FeedEntity{
			{Id: proto.String("e1"), TripUpdate: &gtfs.TripUpdate{
				Trip: &gtfs.TripDescriptor{TripId: proto.String("T1"), StartDate: proto.String("20261006"), RouteId: proto.String("R1")},
				StopTimeUpdate: []*gtfs.TripUpdate_StopTimeUpdate{
					{StopSequence: proto.Uint32(1), StopId: proto.String("S1"), Departure: &gtfs.TripUpdate_StopTimeEvent{Delay: proto.Int32(60)}},
					{StopSequence: proto.Uint32(2), StopId: proto.String("S2"), Arrival: &gtfs.TripUpdate_StopTimeEvent{Delay: proto.Int32(verspaetung), Time: proto.Int64(1791259000)}},
				},
			}},
			{Id: proto.String("e2"), TripUpdate: &gtfs.TripUpdate{
				Trip: &gtfs.TripDescriptor{TripId: proto.String("T2"), RouteId: proto.String("R2"), ScheduleRelationship: gtfs.TripDescriptor_CANCELED.Enum()},
			}},
		},
	}
	if mitMeldung {
		f.Entity = append(f.Entity, &gtfs.FeedEntity{Id: proto.String("a1"), Alert: &gtfs.Alert{
			ActivePeriod:    []*gtfs.TimeRange{{Start: proto.Uint64(1791250000), End: proto.Uint64(1791270000)}},
			InformedEntity:  []*gtfs.EntitySelector{{RouteId: proto.String("R1")}, {StopId: proto.String("S2")}},
			Cause:           gtfs.Alert_CONSTRUCTION.Enum(),
			Effect:          gtfs.Alert_DETOUR.Enum(),
			HeaderText:      &gtfs.TranslatedString{Translation: []*gtfs.TranslatedString_Translation{{Text: proto.String("Umleitung"), Language: proto.String("de")}}},
			DescriptionText: &gtfs.TranslatedString{Translation: []*gtfs.TranslatedString_Translation{{Text: proto.String("Bauarbeiten"), Language: proto.String("de")}}},
		}})
	}
	b, err := proto.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestGTFSRTSchreibtNurAenderungen(t *testing.T) {
	p := NeuGTFSRT()
	zone, _ := time.LoadLocation("Europe/Berlin")
	k := func(inhalt []byte, zeit time.Time) Kontext {
		return Kontext{Quelle: "gtfsde_rt", Zone: zone, Datensatz: rohspeicher.Datensatz{Zeit: zeit, Art: rohspeicher.ArtAntwort, Inhalt: inhalt}}
	}
	t0 := time.Date(2026, 10, 6, 10, 0, 0, 0, time.UTC)
	a1 := &sammler{}
	if err := p.Verarbeite(k(feedMit(t, 120, true), t0), a1); err != nil {
		t.Fatal(err)
	}
	if len(a1.z["echtzeit_aenderung"]) != 2 || len(a1.z["echtzeit_fahrt"]) != 2 || len(a1.z["meldung"]) != 1 {
		t.Fatalf("erster Feed: %d/%d/%d", len(a1.z["echtzeit_aenderung"]), len(a1.z["echtzeit_fahrt"]), len(a1.z["meldung"]))
	}
	z := a1.z["echtzeit_aenderung"][1]
	if z[4] != "T1" || z[6] != uint32(2) || *(z[9].(*int32)) != 120 || z[8].(*time.Time).Unix() != 1791259000 || z[10].(*time.Time) != nil {
		t.Fatalf("Zeile falsch: %v", z)
	}
	ausfall := a1.z["echtzeit_fahrt"][1]
	if ausfall[3] != "T2" || ausfall[5] != uint8(gtfs.TripDescriptor_CANCELED) || !ausfall[2].(time.Time).Equal(time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("Ausfall ohne Startdatum: %v", ausfall)
	}
	m := a1.z["meldung"][0]
	if m[7] != "Umleitung" || m[8] != "Bauarbeiten" || len(m[9].([]string)) != 1 || len(m[10].([]string)) != 1 {
		t.Fatalf("Meldung falsch: %v", m)
	}

	a2 := &sammler{}
	p.Verarbeite(k(feedMit(t, 180, true), t0.Add(10*time.Second)), a2)
	if len(a2.z["echtzeit_aenderung"]) != 1 || len(a2.z["echtzeit_fahrt"]) != 0 || len(a2.z["meldung"]) != 0 {
		t.Fatalf("zweiter Feed: erwartet nur eine Änderung, bekam %d/%d/%d", len(a2.z["echtzeit_aenderung"]), len(a2.z["echtzeit_fahrt"]), len(a2.z["meldung"]))
	}
}

// echtzeit_fahrt_aenderung hält jeden Wechsel einer Fahrt fest, die einmal nicht planmäßig war: Ausfall und Rücknahme, aber
// weder die immer planmäßige Fahrt noch den gleichen Stand noch einmal.
func TestGTFSRTWechselDesFahrtstatus(t *testing.T) {
	p, a := NeuGTFSRT(), &sammler{}
	t0 := time.Date(2026, 10, 6, 10, 0, 0, 0, time.UTC)
	for i, status := range []gtfs.TripDescriptor_ScheduleRelationship{0, 3, 3, 0, 0, 3} {
		f := &gtfs.FeedMessage{Header: &gtfs.FeedHeader{GtfsRealtimeVersion: proto.String("2.0")}}
		for trip, s := range map[string]gtfs.TripDescriptor_ScheduleRelationship{"T1": status, "T2": 0} {
			f.Entity = append(f.Entity, &gtfs.FeedEntity{Id: proto.String(trip), TripUpdate: &gtfs.TripUpdate{
				Trip: &gtfs.TripDescriptor{TripId: proto.String(trip), StartDate: proto.String("20261006"), ScheduleRelationship: s.Enum()}}})
		}
		b, err := proto.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		if err := p.Verarbeite(Kontext{Quelle: "q", Datensatz: rohspeicher.Datensatz{Zeit: t0.Add(time.Duration(i) * time.Minute), Art: rohspeicher.ArtAntwort, Inhalt: b}}, a); err != nil {
			t.Fatal(err)
		}
	}
	s := ""
	for _, z := range a.z["echtzeit_fahrt_aenderung"] {
		s += fmt.Sprint(z[3], " ", z[1].(time.Time).Minute(), " ", z[4], ";")
	}
	if s != "T1 1 3;T1 3 0;T1 5 3;" {
		t.Fatalf("Wechsel: %s", s)
	}
}

func TestGTFSRTKaputterFeed(t *testing.T) {
	k := Kontext{Quelle: "q", Datensatz: rohspeicher.Datensatz{Art: rohspeicher.ArtAntwort, Inhalt: []byte{0xff, 0xff, 0xff}}}
	if err := NeuGTFSRT().Verarbeite(k, &sammler{}); err == nil {
		t.Fatal("kaputter Feed soll in die Quarantäne")
	}
}

func TestFingerabdruckNachWert(t *testing.T) {
	a, b := int32(5), int32(5)
	t1, t2 := time.Unix(100, 0), time.Unix(100, 0)
	if fingerabdruck(&a, &t1, (*int32)(nil)) != fingerabdruck(&b, &t2, (*int32)(nil)) {
		t.Fatal("gleiche Werte hinter verschiedenen Zeigern sollen gleich zählen")
	}
	if fingerabdruck(&a) == fingerabdruck((*int32)(nil)) {
		t.Fatal("Wert und nil sollen sich unterscheiden")
	}
}
