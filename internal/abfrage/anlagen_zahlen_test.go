package abfrage

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

// Verlauf der Ausfälle: je Typ eine Zahl je Schritt, der letzte Punkt liegt bei jetzt; die Zahl der Punkte hat eine Grenze.
func TestAusfallVerlauf(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.AnlagenVerlaufSchritt, e.AnlagenVerlaufPunkte = einstellungen.Dauer(time.Hour), 400
	d, _ := anlagenDienst(t, e)
	jetzt := d.jetzt().Unix() // 08.10.2026 11:00 UTC
	h := int64(3600)
	alle := []anlagenAusfall{
		{id: "a1", typ: "ELEVATOR", beginn: jetzt - 5*h - 600, beendet: false},             // seit 5 h 10 min
		{id: "a2", typ: "ELEVATOR", beginn: jetzt - 4*h, ende: jetzt - 2*h, beendet: true}, // 2 h
		{id: "r1", typ: "ESCALATOR", beginn: jetzt - 3*h, beendet: false},
		{id: "x1", typ: "FAHRSTUHL", beginn: jetzt - 3*h, beendet: false}, // Typ ohne Eintrag: zählt nicht
	}
	v := d.ausfallVerlauf(alle, []string{"ELEVATOR", "ESCALATOR"}, jetzt)
	if v.SchrittS != 3600 || v.Von != (jetzt-5*h-600)/3600*3600 || len(v.Aus) != 2 {
		t.Fatalf("Kopf: %+v", v)
	}
	if n := len(v.Aus[0]); n != 7 || len(v.Aus[1]) != 7 { // 6 volle Stunden plus der Punkt bei jetzt
		t.Fatalf("Punkte: %d %d", len(v.Aus[0]), len(v.Aus[1]))
	}
	// 05:50 beginnt a1; 07:00 a2; 08:00 r1; a2 endet 09:00
	if fmt.Sprint(v.Aus[0]) != "[0 1 2 2 1 1 1]" && fmt.Sprint(v.Aus[0]) != "[1 1 2 2 1 1 1]" {
		t.Fatalf("Aufzüge: %v", v.Aus[0])
	}
	if last := v.Aus[1][len(v.Aus[1])-1]; last != 1 || v.Aus[0][len(v.Aus[0])-1] != 1 {
		t.Fatalf("Stand jetzt: %v %v", v.Aus[0], v.Aus[1])
	}

	// mehr Punkte als erlaubt: der Schritt wird ein Vielfaches des eingestellten
	e.AnlagenVerlaufPunkte = 3
	d, _ = anlagenDienst(t, e)
	v = d.ausfallVerlauf(alle, []string{"ELEVATOR", "ESCALATOR"}, jetzt)
	if v.SchrittS%3600 != 0 || v.SchrittS <= 3600 || len(v.Aus[0]) > 4 {
		t.Fatalf("Grenze: Schritt %d, %d Punkte", v.SchrittS, len(v.Aus[0]))
	}

	// ohne Ausfälle: leere Reihen, kein Absturz
	v = d.ausfallVerlauf(nil, []string{"ELEVATOR"}, jetzt)
	if len(v.Aus) != 1 || len(v.Aus[0]) != 0 {
		t.Fatalf("leer: %+v", v)
	}
}

// Kennzahlen: neu und behoben nach editor.anlagen_neu_stunden, Gründe auf Deutsch, Stunden in Ortszeit.
func TestAnlagenKennzahlen(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.AnlagenNeuStunden = 6 // anderer Wert als die Vorgabe
	d, _ := anlagenDienst(t, e)
	jetzt := d.jetzt().Unix() // 11:00 UTC = 13:00 Ortszeit
	h := int64(3600)
	alle := []anlagenAusfall{
		{id: "a1", typ: "ELEVATOR", grund: "under construction", beginn: jetzt - 2*h, beendet: false},               // neu, begann 11 Uhr Ortszeit
		{id: "a2", typ: "ELEVATOR", grund: "not available", beginn: jetzt - 30*h, ende: jetzt - 1*h, beendet: true}, // behoben, kein neuer Ausfall
		{id: "r1", typ: "ESCALATOR", grund: "", beginn: jetzt - 50*h, beendet: false, erste: true},                  // vor der Aufzeichnung
	}
	aktuell := map[string]string{"a1": "under maintenance"} // der Grund hat sich geändert: er gilt
	k := d.anlagenKennzahlen(alle, aktuell, []string{"ELEVATOR", "ESCALATOR"})
	if k.NeuStunden != 6 || k.Neu != 1 || k.Behoben != 1 {
		t.Fatalf("neu und behoben: %+v", k)
	}
	if len(k.Gruende) != 3 || k.Gruende[0].Aktuell != 1 {
		t.Fatalf("Gründe: %+v", k.Gruende)
	}
	grund := map[string]AnlagenGrund{}
	for _, g := range k.Gruende {
		grund[g.Grund] = g
	}
	if grund["Wartung"].Aktuell != 1 || grund["Bauarbeiten"].Alle != 0 || grund["nicht verfügbar"].Alle != 1 || grund["ohne Angabe"].Aktuell != 1 {
		t.Fatalf("Gründe nach Text: %+v", grund)
	}
	// a1 begann um 09:00 UTC = 11 Uhr Ortszeit (Sommerzeit), a2 um 05:00 UTC der Vortag = 07 Uhr, die erste zählt nicht
	if k.Beginn[11] != 1 || k.Beginn[7] != 1 || summe(k.Beginn) != 2 || k.Ende[12] != 1 || summe(k.Ende) != 1 {
		t.Fatalf("Stunden: %v / %v", k.Beginn, k.Ende)
	}
}

func summe(w []int) (s int) {
	for _, x := range w {
		s += x
	}
	return
}

// Die Seite: Listen der aktuellen, längsten und häufigsten Ausfälle, Grenzen aus den Einstellungen, Link nur für bekannte Bahnhöfe.
func TestAnlagenUebersicht(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.AnlagenTop, e.AnlagenListeMax, e.AnlagenNetzTage = 1, 2, 3 // andere Werte als die Vorgabe
	jetzt := time.Date(2026, 10, 8, 11, 0, 0, 0, time.UTC).Unix()
	h := int64(3600)
	d, l := anlagenDienst(t, e,
		regel{"count() FROM (SELECT anlage_id", [][]any{{"ELEVATOR", "Köln Hbf", uint64(6)}, {"ELEVATOR", "Bonn Hbf", uint64(4)}, {"ESCALATOR", "Berlin Hbf", uint64(4)}}},
		regel{"leadInFrame", [][]any{
			{"a1", "ELEVATOR", "Köln Hbf", "zu Gleis 1", "under maintenance", jetzt - 2*h, int64(0), uint8(0), false},
			{"a2", "ELEVATOR", "Köln Hbf", "zu Gleis 4/5", "not available", jetzt - 30*h, jetzt - 25*h, uint8(1), false},
			{"a2", "ELEVATOR", "Köln Hbf", "zu Gleis 4/5", "not available", jetzt - 9*h, jetzt - 8*h, uint8(1), false},
			{"a3", "ELEVATOR", "Bonn Hbf", "zu Gleis 2", "under construction", jetzt - 6*h, jetzt - 5*h, uint8(1), false},
			{"r1", "ESCALATOR", "Berlin Hbf", "zu Gleis 2/3", "", jetzt - 50*h, int64(0), uint8(0), true},
			{"r2", "ESCALATOR", "Berlin Hbf", "zu Gleis 5", "not available", jetzt - 10*h, int64(0), uint8(0), false}}},
		regel{"argMax(erlaeuterung, abgerufen) AS erl", [][]any{{"a1", "under maintenance"}, {"r2", "not available"}}},
		regel{"SELECT DISTINCT station_name", [][]any{{"Köln Hbf"}, {"S+U Berlin Hauptbahnhof"}}},
	)
	d.MitStationen(berlinTest{}) // die Fakten nennen Berlin Hbf anders als die Quelle der Aufzüge (#87)
	u, err := d.AnlagenUebersicht(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if u.AusGesamt != 3 || len(u.Aus) != 2 { // Grenze 2 von 3
		t.Fatalf("Aus: %d von %d", len(u.Aus), u.AusGesamt)
	}
	if !u.Aus[0].SeitBeginn || u.Aus[0].ID != "r1" || u.Aus[1].ID != "r2" || u.Aus[1].Grund != "nicht verfügbar" || u.Aus[1].Typ != "Rolltreppe" {
		t.Fatalf("Reihenfolge der aktuellen: %+v", u.Aus)
	}
	if len(u.Laengste) != 1 || u.Laengste[0].ID != "a2" || u.Laengste[0].Stunden != 5 || u.Laengste[0].Grund != "nicht verfügbar" {
		t.Fatalf("längste (Grenze 1): %+v", u.Laengste)
	}
	if len(u.Haeufigste) != 1 || u.Haeufigste[0].ID != "a2" || u.Haeufigste[0].Ausfaelle != 2 || u.Haeufigste[0].Stunden != 6 {
		t.Fatalf("häufigste (Grenze 1): %+v", u.Haeufigste)
	}
	if fmt.Sprint(u.Netz) != "[Berlin Hbf Köln Hbf]" {
		t.Fatalf("Netz: %v", u.Netz)
	}
	if u.Typen[0].Aus != 1 || u.Typen[1].Aus != 2 || u.Ausfaelle != 6 || u.Verlauf.SchrittS != 3600 || u.Stand == "" {
		t.Fatalf("Zahlen der Sicht fehlen: %+v", u.ZahlenAnlagen.Typen)
	}
	if p := fmt.Sprint(l.par[len(l.par)-1]); !strings.Contains(p, "S+U Berlin Hauptbahnhof") {
		t.Fatalf("gefragt sind die Namen in den Fakten: %s", p)
	}
	// der Zeitraum für „im Netz“ folgt editor.anlagen_netz_tage
	if p := fmt.Sprint(l.par[len(l.par)-1]); !strings.Contains(p, "2026-10-05") {
		t.Fatalf("Ankünfte ab: %s", p)
	}
}

// Ranglisten der Bahnhöfe: absolut zählt Ausfälle, relativ bezieht sie auf Anlagen und Zeit; kleine Bahnhöfe fehlen
// relativ (editor.anlagen_bahnhof_min); je Typ gerechnet.
func TestBahnhofListen(t *testing.T) {
	e := einstellungen.Vorgaben().Editor
	e.AnlagenBahnhofMin, e.ZahlenBahnhoefe = 3, 5
	d, _ := anlagenDienst(t, e)
	jetzt := d.jetzt().Unix()
	h := int64(3600)
	b := &anlagenBasis{seit: jetzt - 100*h,
		bestand: map[string]map[string]int{"Köln Hbf": {"ELEVATOR": 6, "ESCALATOR": 2}, "Bonn Hbf": {"ELEVATOR": 4}, "Berlin Hbf": {"ESCALATOR": 3}, "Pforzheim": {"ELEVATOR": 1}},
		alle: []anlagenAusfall{
			{id: "a1", typ: "ELEVATOR", bahnhof: "Köln Hbf", beginn: jetzt - 90*h, ende: jetzt - 80*h, beendet: true},
			{id: "a1", typ: "ELEVATOR", bahnhof: "Köln Hbf", beginn: jetzt - 40*h, ende: jetzt - 30*h, beendet: true},
			{id: "a2", typ: "ELEVATOR", bahnhof: "Köln Hbf", beginn: jetzt - 20*h},
			{id: "r1", typ: "ESCALATOR", bahnhof: "Köln Hbf", beginn: jetzt - 60*h, ende: jetzt - 55*h, beendet: true},
			{id: "b1", typ: "ELEVATOR", bahnhof: "Bonn Hbf", beginn: jetzt - 10*h, ende: jetzt - 9*h, beendet: true},
			{id: "b1", typ: "ELEVATOR", bahnhof: "Bonn Hbf", beginn: jetzt - 8*h, ende: jetzt - 7*h, beendet: true},
			{id: "b1", typ: "ELEVATOR", bahnhof: "Bonn Hbf", beginn: jetzt - 6*h, ende: jetzt - 5*h, beendet: true},
			{id: "r2", typ: "ESCALATOR", bahnhof: "Berlin Hbf", beginn: jetzt - 90*h, ende: jetzt - 60*h, beendet: true},
			{id: "r2", typ: "ESCALATOR", bahnhof: "Berlin Hbf", beginn: jetzt - 50*h, ende: jetzt - 20*h, beendet: true},
			{id: "p1", typ: "ELEVATOR", bahnhof: "Pforzheim", beginn: jetzt - 50*h, ende: jetzt, beendet: true},
		}}
	_, name, _ := d.anlagenTypen()
	listen := d.bahnhofListen(b, []string{"ELEVATOR", "ESCALATOR"}, name)
	if len(listen) != 6 {
		t.Fatalf("%d Listen", len(listen))
	}
	finde := func(art, mass string) BahnhofListe {
		for _, l := range listen {
			if l.Art == art && l.Mass == mass {
				return l
			}
		}
		t.Fatalf("Liste %s/%s fehlt", art, mass)
		return BahnhofListe{}
	}
	namen := func(l BahnhofListe) string {
		var s []string
		for _, z := range l.Zeilen {
			s = append(s, z.Bahnhof)
		}
		return strings.Join(s, ",")
	}
	abs, rel := finde("alle", "absolut"), finde("alle", "relativ")
	if namen(abs) != "Köln Hbf,Bonn Hbf,Berlin Hbf,Pforzheim" { // 4, 3, 2, 1 Ausfälle
		t.Fatalf("absolut: %s", namen(abs))
	}
	if namen(rel) != "Berlin Hbf,Köln Hbf,Bonn Hbf" || rel.Min != 3 { // Pforzheim hat nur eine Anlage
		t.Fatalf("relativ: %s", namen(rel))
	}
	k := abs.Zeilen[0]
	if k.Anlagen != 8 || k.Betroffen != 3 || k.Ausfaelle != 4 || k.Aus != 1 || k.Stunden != 45 || k.JeAnlage != .5 || k.ZeitAus != 5.625 {
		t.Fatalf("Köln alle: %+v", k)
	}
	if r := rel.Zeilen[0]; r.Anlagen != 3 || r.ZeitAus != 20 { // 60 h bei 3 Anlagen in 100 h
		t.Fatalf("Berlin: %+v", r)
	}
	// nur Aufzüge: Berlin hat keine, Köln zählt nur seine sechs
	aufzug := finde("Aufzug", "absolut")
	if namen(aufzug) != "Köln Hbf,Bonn Hbf,Pforzheim" || aufzug.Zeilen[0].Anlagen != 6 || aufzug.Zeilen[0].Ausfaelle != 3 || aufzug.Zeilen[0].Stunden != 40 {
		t.Fatalf("Aufzüge absolut: %s %+v", namen(aufzug), aufzug.Zeilen[0])
	}
	if namen(finde("Rolltreppe", "relativ")) != "Berlin Hbf" { // Köln hat nur zwei Rolltreppen
		t.Fatalf("Rolltreppen relativ: %s", namen(finde("Rolltreppe", "relativ")))
	}
	// die Länge der Listen folgt editor.zahlen_bahnhoefe
	e.ZahlenBahnhoefe = 2
	d, _ = anlagenDienst(t, e)
	if l := finde("alle", "absolut"); len(d.bahnhofListen(b, []string{"ELEVATOR", "ESCALATOR"}, name)[0].Zeilen) != 2 || l.Art != "alle" {
		t.Fatal("Länge der Liste")
	}
}

// berlinTest kennt den Berliner Hauptbahnhof unter dem Namen des Fahrplans.
type berlinTest struct{}

func (berlinTest) NamenZu(n string) []string {
	if n == "Berlin Hbf" {
		return []string{n, "S+U Berlin Hauptbahnhof"}
	}
	return []string{n}
}

func (berlinTest) Beiwerk() uint64                           { return 0 }
func (berlinTest) NamenStehen() bool                         { return true }
func (berlinTest) MitLuecken(string) bool                    { return false }
func (berlinTest) StationenZu(n string) ([]string, []string) { return []string{n}, nil }
