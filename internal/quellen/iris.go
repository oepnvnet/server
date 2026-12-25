package quellen

import (
	"cmp"
	"context"
	"encoding/xml"
	"fmt"
	"hash/fnv"
	"regexp"
	"slices"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/oepnvnet/server/internal/abruf"
	"github.com/oepnvnet/server/internal/einstellungen"
)

// irisZone ist die Zeitzone, in der die IRIS-API Datum und Stunde des Plans erwartet.
var irisZone = func() *time.Location {
	l, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		panic(err)
	}
	return l
}()

const (
	// irisPlanZurueck: Den Plan einer Stunde liefert IRIS bis zwölf Stunden danach (gemessen am 25.12.2026). So lange hat der Plan
	// einer Station Zeit, an der sonst nichts fährt; zwei Stunden bleiben für Störungen.
	irisPlanZurueck = 10
	// irisSpaetestens: So lange vor ihrer Stunde liegen die Pläne der Stationen mit Verkehr vor.
	irisSpaetestens = time.Hour
	// irisVerkehrTage: So lange nach dem letzten Zug gilt eine Station als eine mit Verkehr. Manche fahren nur werktags.
	irisVerkehrTage = 14
	// irisStillAbstand: So oft fragt eine Station ohne Verkehr nach Änderungen. fchg hält vergangene Züge über zwölf Stunden.
	irisStillAbstand = 6 * time.Hour
	// irisRchgFenster: rchg nennt, was in den letzten zwei Minuten bekannt wurde. Liegt der letzte Abruf nicht länger zurück,
	// fehlt darin nichts, auch wenn dessen Antwort aus dem Zwischenspeicher von IRIS kam (bis 14 Sekunden alt).
	irisRchgFenster = 105 * time.Second
	// irisRechenpause: So lange gilt, dass an einer Station gerade nichts zu holen ist.
	irisRechenpause = 10 * time.Second
	// irisNachlauf: So lange nach seiner Zeit gilt ein Zug noch als offen, wenn seitdem niemand gefragt hat; er kann sich verspäten.
	irisNachlauf = 10 * time.Minute
	// irisLeererPlan: Ein Plan ohne Zug hat 13 Byte, einer mit Zug mindestens 233.
	irisLeererPlan = 100
	// irisBytesJeZug: So groß ist ein Zug im Plan ungefähr. Damit schätzt ein neu gestarteter Sammler den Verkehr aus der Größe
	// der Antworten, die der vorige geholt hat.
	irisBytesJeZug = 290
)

// irisGedaechtnis kennt die Ströme früherer Abrufe, auch vor einem Neustart (*abruf.Client).
type irisGedaechtnis interface {
	Strom(strom string) abruf.StromZustand
	Merke(strom string, erfolg time.Time)
}

// IRIS verteilt die Abrufe eines Takts (pro_takt) auf drei Aufgaben:
//
//   - Pläne der nächsten Stunden für Stationen, an denen in den letzten Tagen ein Zug fuhr.
//   - Änderungen (fchg, dicht hintereinander rchg) dort, wo sie gerade zählen: große Stationen alle gross_abstand, jede kurz bevor ein
//     Zug fährt (vor_halt), sonst spätestens nach hoechst_abstand. Fährt in der nächsten Stunde nichts, genügt ruhe_abstand.
//   - Pläne der übrigen Stationen, sobald Platz ist, spätestens irisPlanZurueck Stunden nach der Stunde. Rund 10.000 der 17.500
//     Stationen in IRIS haben nie einen Zug, bis eines Nachts ein Ersatzbus hält.
//
// Vorher ging sie reihum: 57 Minuten je Runde, nach einem Neustart zwei Stunden, 59 % der Abrufe an Stationen ohne Zug.
type IRIS struct {
	e         einstellungen.Quelle
	h         Holer
	g         irisGedaechtnis // nil: ohne
	geladenAm time.Time
	stationen []*irisStation // nach EVA geordnet
	nachEVA   map[string]*irisStation
	basis     int64 // Unix-Stunde von Bit 0 in irisStation.geplant
	gemerkt   int64 // Unix-Stunde, in der die Stationen mit Verkehr zuletzt ins Gedächtnis kamen

	stillGuthaben, planGuthaben float64 // Bruchteile von Abrufen aus früheren Takten

	mitVerkehr, still []irisPlan // Speicher für offenePlaene, über die Takte wiederverwendet
}

type irisStation struct {
	eva     string
	letzter time.Time // letzter Abruf der Änderungen, fchg oder rchg
	voll    time.Time // letzter fchg
	ruhtBis time.Time // vorher muss wert nicht wieder rechnen
	verkehr time.Time // zuletzt mit Zug gesehen
	geplant uint64    // Bit i: Der Plan der Stunde basis+i ist geholt
	zuege   map[uint64]irisZug
	// Bis der Plan der laufenden Stunde da ist: geschätzte Züge je Stunde
	schaetzung int
	bekannt    bool
}

// irisZug ist ein Zug an einer Station: wann er nach letztem Stand abfährt, am Ziel ankommt.
type irisZug struct {
	zeit    int64 // Unix-Sekunden
	ausfall bool
}

func NeuIRIS(e einstellungen.Quelle, h Holer) *IRIS {
	g, _ := h.(irisGedaechtnis)
	return &IRIS{e: e, h: h, g: g, nachEVA: map[string]*irisStation{}}
}

func irisStunde(t time.Time) int64 { return t.Unix() / 3600 }

func irisPlanStrom(eva string, stunde int64) string {
	return "plan/" + eva + "/" + time.Unix(stunde*3600, 0).In(irisZone).Format("060102/15")
}

func (q *IRIS) Anfragen(ctx context.Context, jetzt time.Time) ([]abruf.Anfrage, error) {
	if err := q.ladeBahnhoefe(ctx, jetzt); err != nil {
		return nil, err
	}
	if len(q.stationen) == 0 {
		return nil, fmt.Errorf("IRIS: Bahnhofsliste ist leer. quellen.iris.bahnhofsliste prüfen oder den StaDa-Abruf (stada_url, Zugang) kontrollieren.")
	}
	q.rueckeVor(jetzt)
	q.merkeVerkehr(jetzt)

	platz := q.e.ProTakt
	a := make([]abruf.Anfrage, 0, platz)
	plaene := func(liste []irisPlan) {
		for _, p := range liste {
			strom := irisPlanStrom(p.s.eva, p.stunde)
			a = append(a, abruf.Anfrage{Strom: strom, URL: q.e.BasisURL + "/" + strom, Zugang: q.e.Zugang, Unbedingt: true})
		}
		platz -= len(liste)
	}
	mitVerkehr, still := q.offenePlaene(jetzt)
	// höchstens der halbe Takt, auch wenn nach einem Neustart viele Pläne fehlen
	plaene(q.anteil(mitVerkehr, &q.planGuthaben, q.planTempo(mitVerkehr, jetzt), (platz+1)/2))
	stillJetzt := q.anteil(still, &q.stillGuthaben, q.stillTempo(still, jetzt), (platz+1)/2)
	plaene(stillJetzt)
	for _, s := range q.dringend(jetzt, platz) {
		art := "fchg/"
		if jetzt.Sub(s.letzter) <= irisRchgFenster && jetzt.Sub(s.voll) < q.e.VollAbstand.D() {
			art = "rchg/"
		}
		a = append(a, abruf.Anfrage{Strom: art + s.eva, URL: q.e.BasisURL + "/" + art + s.eva, Zugang: q.e.Zugang})
		platz--
	}
	if rest := still[len(stillJetzt):]; platz > 0 && len(rest) > 0 {
		plaene(rest[:min(platz, len(rest))])
	}
	return a, nil
}

type irisPlan struct {
	s      *irisStation
	stunde int64
}

// offenePlaene liefert die Pläne, die noch fehlen, die frühesten Stunden zuerst.
func (q *IRIS) offenePlaene(jetzt time.Time) ([]irisPlan, []irisPlan) {
	mitVerkehr, still := q.mitVerkehr[:0], q.still[:0]
	h := irisStunde(jetzt)
	for stunde := h - irisPlanZurueck; stunde <= h+int64(q.e.PlanVorlaufStunden); stunde++ {
		bit := uint64(1) << (stunde - q.basis)
		for _, s := range q.stationen {
			switch {
			case s.geplant&bit != 0:
			case s.faehrt(jetzt):
				mitVerkehr = append(mitVerkehr, irisPlan{s, stunde})
			default:
				still = append(still, irisPlan{s, stunde})
			}
		}
	}
	q.mitVerkehr, q.still = mitVerkehr, still
	return mitVerkehr, still
}

// planTempo ist, wie viele Pläne je Takt nötig sind, damit jeder irisSpaetestens vor seiner Stunde da ist. Die einer neuen Stunde
// verteilen sich so über eine ganze.
func (q *IRIS) planTempo(offen []irisPlan, jetzt time.Time) float64 {
	return q.tempo(offen, jetzt, func(stunde int64) int64 { return stunde*3600 - int64(irisSpaetestens.Seconds()) })
}

// stillTempo ist, wie viele Pläne je Takt nötig sind, damit IRIS jeden noch hat.
func (q *IRIS) stillTempo(offen []irisPlan, jetzt time.Time) float64 {
	return q.tempo(offen, jetzt, func(stunde int64) int64 { return (stunde + irisPlanZurueck) * 3600 })
}

func (q *IRIS) tempo(offen []irisPlan, jetzt time.Time, frist func(stunde int64) int64) float64 {
	var t float64
	for i := range offen {
		if i+1 == len(offen) || offen[i+1].stunde != offen[i].stunde {
			rest := max(float64(frist(offen[i].stunde)-jetzt.Unix()), 1)
			t = max(t, float64(i+1)/rest)
		}
	}
	return t * q.e.Intervall.D().Seconds()
}

// anteil nimmt je Takt tempo Pläne vom Anfang der Liste, höchstens max; Bruchteile sammeln sich in guthaben.
func (q *IRIS) anteil(offen []irisPlan, guthaben *float64, tempo float64, hoechstens int) []irisPlan {
	*guthaben = min(*guthaben+tempo, float64(hoechstens))
	n := min(int(*guthaben), hoechstens, len(offen))
	*guthaben -= float64(n)
	return offen[:n]
}

// dringend liefert die Stationen, bei denen eine Nachfrage jetzt am meisten bringt, höchstens n.
func (q *IRIS) dringend(jetzt time.Time, n int) []*irisStation {
	type kandidat struct {
		s    *irisStation
		wert float64
	}
	var k []kandidat
	for _, s := range q.stationen {
		if w := q.wert(s, jetzt); w > 0 {
			k = append(k, kandidat{s, w})
		}
	}
	slices.SortStableFunc(k, func(a, b kandidat) int { return cmp.Compare(b.wert, a.wert) })
	aus := make([]*irisStation, 0, n)
	for _, x := range k[:min(n, len(k))] {
		aus = append(aus, x.s)
	}
	return aus
}

// wert sagt, was ein Abruf der Station jetzt bringt; 0: nichts. Es zählt jeder Zug, der in den nächsten vor_halt fährt und seit
// seinem letzten Stand nicht mehr angesehen wurde, ein Drittel davon ein Zug, dessen Zeit seitdem verstrich, und wie weit der letzte
// Abruf über den Abstand hinaus ist, der für die Station gilt: im Quadrat, damit auch an vollen Tagen keine lange wartet.
func (q *IRIS) wert(s *irisStation, jetzt time.Time) float64 {
	alter, t := jetzt.Sub(s.letzter), jetzt.Unix()
	if alter < q.e.GrossAbstand.D() || jetzt.Before(s.ruhtBis) {
		return 0
	}
	vor := int64(q.e.VorHalt.D().Seconds())
	stunde, offen, verstrichen := 0, 0, 0
	for _, z := range s.zuege {
		if z.ausfall || z.zeit > t+3600 || z.zeit < t-int64(irisNachlauf.Seconds()) {
			continue
		}
		if z.zeit >= t {
			stunde++
			if z.zeit <= t+vor && s.letzter.Unix() < z.zeit-vor {
				offen++
			}
		} else if s.letzter.Unix() < z.zeit {
			verstrichen++
		}
	}
	if !s.bekannt {
		stunde = max(stunde, s.schaetzung)
	}
	abstand := q.e.RuheAbstand.D()
	switch {
	case !s.faehrt(jetzt):
		abstand = irisStillAbstand
	case stunde >= q.e.GrossAb:
		abstand = q.e.GrossAbstand.D()
	case stunde > 0 && !s.bekannt: // ohne Fahrzeiten gleichmäßig, je mehr Züge, desto öfter
		abstand = max(q.e.GrossAbstand.D(), min(q.e.HoechstAbstand.D(), time.Hour/time.Duration(stunde)))
	case stunde > 0 || verstrichen > 0:
		abstand = q.e.HoechstAbstand.D()
	}
	w := float64(offen) + float64(verstrichen)/3
	if alter >= abstand {
		ueber := min(float64(alter)/float64(abstand), 3) // nie gefragt ist nicht unendlich dringend
		w += 2 * ueber * ueber
	}
	if w == 0 {
		s.ruhtBis = jetzt.Add(irisRechenpause)
		return 0
	}
	return w + float64(stunde)/1000 // bei Gleichstand die größere
}

func (s *irisStation) faehrt(jetzt time.Time) bool {
	return !s.verkehr.IsZero() && jetzt.Sub(s.verkehr) < irisVerkehrTage*24*time.Hour
}

// rueckeVor schiebt das Fenster der Planstunden mit und vergisst vergangene Züge.
func (q *IRIS) rueckeVor(jetzt time.Time) {
	basis := irisStunde(jetzt) - irisPlanZurueck
	if basis <= q.basis {
		return
	}
	weiter := basis - q.basis
	q.basis = basis
	alt := jetzt.Add(-irisNachlauf).Unix()
	for _, s := range q.stationen {
		s.geplant >>= min(weiter, 63)
		if weiter > 63 {
			s.geplant = 0
		}
		for k, z := range s.zuege {
			if z.zeit < alt {
				delete(s.zuege, k)
			}
		}
	}
}

// Antwort liest aus einer Antwort, wann hier Züge fahren.
func (q *IRIS) Antwort(a abruf.Anfrage, erg abruf.Ergebnis, jetzt time.Time) {
	art, rest, _ := strings.Cut(a.Strom, "/")
	eva, stundeText, _ := strings.Cut(rest, "/")
	s := q.nachEVA[eva]
	if s == nil {
		return
	}
	var tafel struct {
		Halte []irisHalt `xml:"s"`
	}
	lesbar := xml.Unmarshal(erg.Inhalt, &tafel) == nil // der Rohspeicher hat die Antwort in jedem Fall
	if lesbar && len(tafel.Halte) > 0 {
		s.verkehr = jetzt
	}
	switch art {
	case "plan":
		t, err := time.ParseInLocation("060102/15", stundeText, irisZone)
		if err != nil {
			return
		}
		stunde := irisStunde(t)
		// Wenn die Sommerzeit endet, heißen zwei Stunden gleich; IRIS hat für beide einen Plan.
		for _, x := range []int64{stunde - 1, stunde, stunde + 1} {
			if i := x - q.basis; i >= 0 && i < 64 && irisPlanStrom(eva, x) == a.Strom {
				s.geplant |= 1 << i
			}
		}
		if stunde == irisStunde(jetzt) {
			s.bekannt = true
		}
		if stunde < irisStunde(jetzt) {
			return
		}
	case "fchg":
		s.letzter, s.voll = jetzt, jetzt
	case "rchg":
		s.letzter = jetzt
	}
	if stunde := irisStunde(jetzt) - q.basis; s.geplant>>stunde&1 == 1 && len(s.zuege) > 0 {
		s.bekannt = true
	}
	for _, h := range tafel.Halte {
		ev := h.Ab
		if ev == nil {
			ev = h.An
		}
		if ev == nil {
			continue
		}
		k := irisHash(h.ID)
		z, da := s.zuege[k]
		zeit, ok := irisMinute(ev.CT)
		if !ok && !(da && art == "plan") { // der Plan ändert keinen Zug, zu dem schon eine Prognose da ist
			zeit, ok = irisMinute(ev.PT)
		}
		if ok {
			z.zeit = zeit
		}
		if ev.CS != "" {
			z.ausfall = ev.CS == "c"
		}
		if !da && !ok || z.zeit < jetzt.Add(-irisNachlauf).Unix() || z.zeit > jetzt.Add(6*time.Hour).Unix() {
			delete(s.zuege, k)
			continue
		}
		if s.zuege == nil {
			s.zuege = map[uint64]irisZug{}
		}
		s.zuege[k] = z
	}
}

// Fehlschlag merkt sich Pläne, die IRIS nicht hat; alle übrigen Abrufe wiederholen sich von selbst, weil sie offen bleiben.
func (q *IRIS) Fehlschlag(a abruf.Anfrage, f *abruf.Fehler, jetzt time.Time) {
	art, rest, _ := strings.Cut(a.Strom, "/")
	eva, _, _ := strings.Cut(rest, "/")
	s := q.nachEVA[eva]
	if s == nil {
		return
	}
	if art != "plan" {
		s.letzter = jetzt // die nächste Station ist dran, sonst fragt jeder Takt dieselbe
		return
	}
	if f.Art == abruf.FehlerAnfrage {
		q.Antwort(a, abruf.Ergebnis{}, jetzt)
	}
}

type irisHalt struct {
	ID string        `xml:"id,attr"`
	An *irisEreignis `xml:"ar"`
	Ab *irisEreignis `xml:"dp"`
}

type irisEreignis struct {
	PT string `xml:"pt,attr"`
	CT string `xml:"ct,attr"`
	CS string `xml:"cs,attr"`
}

func irisHash(s string) uint64 {
	h := fnv.New64a()
	h.Write([]byte(s))
	return h.Sum64()
}

// irisMinute liest JJMMTTHHMM in Ortszeit.
func irisMinute(s string) (int64, bool) {
	if len(s) != 10 {
		return 0, false
	}
	t, err := time.ParseInLocation("0601021504", s, irisZone)
	return t.Unix(), err == nil
}

// uebernimm liest aus dem Gedächtnis, was ein früherer Sammler an der Station geholt hat: Wer hier fuhr, welche Pläne schon da
// sind und wann die letzte Nachfrage war. Pläne der laufenden und nächsten Stunden mit Zügen holt er noch einmal, ihr Inhalt steht
// nicht im Gedächtnis; der Rohspeicher legt sie als unverändert ab.
//
// Eine Station, die er noch nicht kennt, beginnt mit der laufenden Stunde: Eine neue Installation holt nichts nach.
func (q *IRIS) uebernimm(s *irisStation, jetzt time.Time) {
	h, neu := irisStunde(jetzt), true
	defer func() {
		if neu {
			s.geplant |= 1<<(h-q.basis) - 1
		}
	}()
	if q.g == nil {
		return
	}
	s.voll = q.g.Strom("fchg/" + s.eva).LetzterErfolg
	s.letzter = s.voll
	if r := q.g.Strom("rchg/" + s.eva).LetzterErfolg; r.After(s.letzter) {
		s.letzter = r
	}
	s.verkehr = q.g.Strom(irisVerkehrStrom + s.eva).LetzterErfolg
	ab := h - 48 // so lange behält die Zustandsdatei Pläne (rohspeicher.zustand_behalten)
	if !s.verkehr.IsZero() {
		ab = h - irisPlanZurueck
	}
	for stunde := ab; stunde <= h+int64(q.e.PlanVorlaufStunden); stunde++ {
		z := q.g.Strom(irisPlanStrom(s.eva, stunde))
		if z.LetzterErfolg.IsZero() {
			continue
		}
		neu = false
		if mitZug := z.Groesse > irisLeererPlan; mitZug {
			if t := time.Unix(min(stunde, h)*3600, 0); t.After(s.verkehr) {
				s.verkehr = t
			}
			if stunde >= h {
				if stunde == h {
					s.schaetzung = max(1, int(z.Groesse/irisBytesJeZug))
				}
				continue
			}
		}
		if i := stunde - q.basis; i >= 0 && i < 64 {
			s.geplant |= 1 << i
		}
	}
}

// irisVerkehrStrom: Unter diesem Namen steht im Gedächtnis, wann an einer Station zuletzt ein Zug fuhr.
const irisVerkehrStrom = "iris-verkehr/"

// merkeVerkehr schreibt einmal je Stunde ins Gedächtnis, wo Züge fahren. Einträge, die niemand erneuert, fallen dort nach zwei
// Tagen heraus.
func (q *IRIS) merkeVerkehr(jetzt time.Time) {
	if h := irisStunde(jetzt); q.g != nil && h != q.gemerkt {
		q.gemerkt = h
		for _, s := range q.stationen {
			if s.faehrt(jetzt) {
				q.g.Merke(irisVerkehrStrom+s.eva, s.verkehr)
			}
		}
	}
}

// setzeStationen übernimmt eine neue Liste; bekannte Stationen behalten ihren Stand.
func (q *IRIS) setzeStationen(liste []string, jetzt time.Time) {
	slices.Sort(liste)
	liste = slices.Compact(liste)
	if q.basis == 0 {
		q.basis = irisStunde(jetzt) - irisPlanZurueck
	}
	alt := q.nachEVA
	q.stationen, q.nachEVA = make([]*irisStation, 0, len(liste)), make(map[string]*irisStation, len(liste))
	for _, eva := range liste {
		s := alt[eva]
		if s == nil {
			s = &irisStation{eva: eva}
			q.uebernimm(s, jetzt)
		}
		q.stationen, q.nachEVA[eva] = append(q.stationen, s), s
	}
	q.geladenAm = jetzt
}

func (q *IRIS) ladeBahnhoefe(ctx context.Context, jetzt time.Time) error {
	geladen := len(q.stationen) > 0
	if geladen && jetzt.Sub(q.geladenAm) < q.e.BahnhofslisteAbstand.D() {
		return nil
	}
	var liste []string
	mitStada, mitIRIS := false, false
	for _, x := range q.e.Bahnhofsliste {
		switch x {
		case "stada":
			mitStada = true
		case "iris":
			mitIRIS = true
		default:
			liste = append(liste, x)
		}
	}
	if mitIRIS {
		erg, err := q.h.Hole(ctx, abruf.Anfrage{Strom: "iris-stationen", URL: q.e.BasisURL + "/station/*", Zugang: q.e.Zugang, Unbedingt: !geladen})
		if err == nil && erg.Unveraendert && geladen {
			q.geladenAm = jetzt
			return nil
		}
		if err != nil {
			if geladen {
				q.geladenAm = jetzt
				return nil
			}
			return fmt.Errorf("IRIS: Stationsliste lässt sich nicht laden: %w", err)
		}
		liste = append(liste, LeseIRISStationen(erg.Inhalt, q.e.Bahnhofsfilter == "db")...)
	}
	if mitStada {
		erg, err := q.h.Hole(ctx, abruf.Anfrage{Strom: "iris-bahnhofsliste", URL: q.e.StadaURL, Zugang: q.e.Zugang, Unbedingt: !geladen})
		if err == nil && erg.Unveraendert && geladen {
			q.geladenAm = jetzt
			return nil
		}
		var eva []string
		if err == nil {
			eva, err = LeseStada(erg.Inhalt)
		}
		if err != nil {
			if geladen {
				q.geladenAm = jetzt // bisherige Liste weiter nutzen, nächster Versuch nach dem Abstand
				return nil
			}
			return fmt.Errorf("IRIS: Bahnhofsliste aus StaDa lässt sich nicht laden: %w", err)
		}
		liste = append(liste, eva...)
	}
	q.setzeStationen(liste, jetzt)
	return nil
}

var (
	irisStationMuster = regexp.MustCompile(`<station\b[^>]*>`)
	irisEVA           = regexp.MustCompile(`\beva="([0-9]+)"`)
	irisDB            = regexp.MustCompile(`\bdb="true"`)
)

// LeseIRISStationen liefert die EVA-Nummern der IRIS-Stationsliste (station/*), auf Wunsch nur
// Stationen mit db="true".
func LeseIRISStationen(b []byte, nurDB bool) []string {
	var eva []string
	for _, st := range irisStationMuster.FindAll(b, -1) {
		if nurDB && !irisDB.Match(st) {
			continue
		}
		if m := irisEVA.FindSubmatch(st); m != nil {
			eva = append(eva, string(m[1]))
		}
	}
	return eva
}
