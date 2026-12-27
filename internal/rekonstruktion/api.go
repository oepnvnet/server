package rekonstruktion

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/oepnvnet/server/internal/api/vertrag"
)

// Was die öffentliche API (internal/api) aus Fahrplan und Echtzeit braucht. Alles hier rechnet im Arbeitsspeicher; einen
// Tag, der dort nicht liegt, lädt a.tag nach (TageImSpeicher sagt es vorher).

// Zone ist die Ortszeit des Fahrplans, Jetzt der Zeitpunkt darin.
func (a *Auskunft) Jetzt() time.Time { return a.jetzt().In(a.zone) }

// Datenstand liefert je Quelle die Zeit des jüngsten verarbeiteten Datensatzes; leer, wenn ihn niemand kennt.
func (a *Auskunft) Datenstand(ctx context.Context) (map[string]time.Time, error) {
	if q, ok := a.q.(interface {
		Datenstand(context.Context) (map[string]time.Time, error)
	}); ok {
		return q.Datenstand(ctx)
	}
	return nil, nil
}

func (a *Auskunft) netz() (*Fahrplan, *Netz, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.p == nil {
		return nil, nil, ErrNichtBereit
	}
	return a.p, a.n, nil
}

// TageImSpeicher meldet, ob die Echtzeit aller Betriebstage, die das Fenster berührt, schon im Speicher liegt. Sonst lädt
// die Antwort bis zu drei Tage nach und verdrängt andere: Das kostet Sekunden und zählt in der API als teuer.
func (a *Auskunft) TageImSpeicher(von, bis time.Time) bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.p == nil {
		return true
	}
	for d := DatumAus(von.Add(-a.e.TafelRueckschau.D()).In(a.zone)) - 1; d <= DatumAus(bis.In(a.zone)); d++ {
		if a.tage[d] == nil && a.p.Gueltig(d) == nil {
			return false
		}
	}
	return true
}

func zeiger[T any](v T) *T { return &v }

// SucheHalte findet Halte wie die Suche der Karte, höchstens anzahl.
func (a *Auskunft) SucheHalte(text string, anzahl int) ([]vertrag.Treffer, error) {
	p, n, err := a.netz()
	if err != nil {
		return nil, err
	}
	q := frageWoerter(text)
	if len(q) == 0 {
		return nil, nil
	}
	t := &KartenTreffer{}
	a.sucheKartenHalte(p, n, q, t, anzahl)
	aus := make([]vertrag.Treffer, len(t.Halte))
	for i, h := range t.Halte {
		aus[i] = vertrag.Treffer{Art: "halt", Name: h.Name, Ort: h.Ort, Lat: zeiger(h.Lat), Lon: zeiger(h.Lon)}
	}
	return aus, nil
}

// SucheLinien findet Linien nach Name, Betreiber und Gattung, höchstens anzahl; gleich gute nach der Zahl ihrer Fahrten.
func (a *Auskunft) SucheLinien(text string, anzahl int) ([]vertrag.Treffer, error) {
	p, _, err := a.netz()
	if err != nil {
		return nil, err
	}
	q := frageWoerter(text)
	if len(q) == 0 {
		return nil, nil
	}
	type treffer struct {
		l       Linie
		wert    float64
		fahrten int
	}
	je, nummer := map[string]*treffer{}, make([]*treffer, len(p.Linien))
	for i, l := range p.Linien {
		k := linieSeite(l)
		if je[k] == nil {
			w := a.linienWert(l, q)
			if w == 0 {
				continue
			}
			je[k] = &treffer{l: l, wert: w}
		}
		nummer[i] = je[k]
	}
	if len(je) == 0 {
		return nil, nil
	}
	for i := range p.Fahrten {
		if t := nummer[p.Fahrten[i].Linie]; t != nil {
			t.fahrten++
		}
	}
	liste := make([]*treffer, 0, len(je))
	for _, t := range je {
		if t.fahrten > 0 {
			liste = append(liste, t)
		}
	}
	slices.SortFunc(liste, func(x, y *treffer) int {
		return cmp.Or(cmp.Compare(y.wert, x.wert), cmp.Compare(y.fahrten, x.fahrten), strings.Compare(linieSeite(x.l), linieSeite(y.l)))
	})
	var aus []vertrag.Treffer
	for _, t := range liste[:min(len(liste), anzahl)] {
		aus = append(aus, vertrag.Treffer{Art: "linie", Name: linieSeite(t.l), Betreiber: betreiberAnzeige(t.l.Betreiber), Verkehrsmittel: Verkehrsklasse(t.l.Typ)})
	}
	return aus, nil
}

// zugFrage zerlegt „ICE 618“ in Nummer und den Rest ohne Leerzeichen („ice“); ok false ohne Nummer am Ende.
func zugFrage(text string) (nummer, rest string, ok bool) {
	w := strings.Fields(text)
	if len(w) == 0 {
		return "", "", false
	}
	letztes := w[len(w)-1]
	i := strings.LastIndexFunc(letztes, func(r rune) bool { return r < '0' || r > '9' }) + 1 // „ICE618“
	if i == len(letztes) {
		return "", "", false
	}
	return ZugNummer(letztes[i:]), strings.ToLower(strings.Join(w[:len(w)-1], "") + letztes[:i]), true
}

func ohneLeer(s string) string { return strings.ToLower(strings.ReplaceAll(s, " ", "")) }

// istZug meldet, ob die Fahrt f der gefragte Zug ist: Die Nummer stimmt, und davor steht nichts, die Gattung („ICE 618“)
// oder die Linie („ICE 42 618“, „RE5 28503“).
func (a *Auskunft) istZug(p *Fahrplan, f int32, nummer, rest string) bool {
	x := &p.Fahrten[f]
	if !strings.HasSuffix(x.Nummer, nummer) || ZugNummer(x.Nummer) != nummer {
		return false
	}
	linie := p.Linien[x.Linie].Name
	if rest == "" || ohneLeer(linie) == rest {
		return true
	}
	z := a.zugname(p, f)
	return z != linie && ohneLeer(z) == rest+nummer
}

// Zugname ist ein Zug mit den Namen, unter denen die Auswertung ihn kennt.
type Zugname struct {
	vertrag.Treffer
	Fakten string // Wert der Dimension zugnummer: „ICE 42 618“
}

// SucheZuege findet Züge nach ihrer Nummer, höchstens anzahl, jeden Namen einmal: die mit den meisten Tagen zuerst.
func (a *Auskunft) SucheZuege(text string, anzahl int) ([]Zugname, error) {
	p, _, err := a.netz()
	nummer, rest, ok := zugFrage(text)
	if err != nil || !ok {
		return nil, err
	}
	type treffer struct {
		z Zugname
		n int
	}
	je := map[string]*treffer{}
	for i := range p.Fahrten {
		f := int32(i)
		if !a.istZug(p, f, nummer, rest) {
			continue
		}
		l := p.Linien[p.Fahrten[f].Linie]
		fakten := l.Name + " " + p.Fahrten[f].Nummer
		k := fakten + "|" + l.Betreiber
		if t := je[k]; t != nil {
			t.n++
			continue
		}
		name := a.zugname(p, f)
		if name == l.Name {
			name = fakten
		}
		s, e := p.Positionen(f)
		je[k] = &treffer{n: 1, z: Zugname{Fakten: fakten, Treffer: vertrag.Treffer{Art: "zug", Name: name, Betreiber: betreiberAnzeige(l.Betreiber),
			Verkehrsmittel: Verkehrsklasse(l.Typ), Von: a.zielName(p, p.HaltIdx[s]), Nach: a.zielName(p, p.HaltIdx[e-1])}}}
	}
	liste := make([]*treffer, 0, len(je))
	for _, t := range je {
		liste = append(liste, t)
	}
	bahn := func(t *treffer) int {
		return map[string]int{"zug": 0, "sbahn": 1}[t.z.Verkehrsmittel] + map[bool]int{true: 2}[t.z.Verkehrsmittel != "zug" && t.z.Verkehrsmittel != "sbahn"]
	}
	slices.SortFunc(liste, func(x, y *treffer) int {
		return cmp.Or(cmp.Compare(bahn(x), bahn(y)), cmp.Compare(y.n, x.n), strings.Compare(x.z.Fakten, y.z.Fakten), strings.Compare(x.z.Betreiber, y.z.Betreiber))
	})
	aus := make([]Zugname, 0, min(len(liste), anzahl))
	for _, t := range liste[:min(len(liste), anzahl)] {
		aus = append(aus, t.z)
	}
	return aus, nil
}

// loeseStation findet die Station zu einem Namen: zuerst genau so, wie die Suche ihn nennt (ein Griff in ein Verzeichnis),
// erst dann unter allen Halten. auch sind Stationen anderer Städte, die ebenso gemeint sein können.
func (a *Auskunft) loeseStation(p *Fahrplan, n *Netz, text string) (station int32, name string, auch []string, ok bool) {
	namen := a.stationen.Load()
	if s := a.stationenMitNamen(p, text); len(s) > 0 {
		station = s[0]
		for _, x := range s { // gleicher Name mehrmals: die Station mit den meisten Fahrten
			if n.fahrten[x] > n.fahrten[station] {
				station = x
			}
		}
		return station, text, nil, true
	}
	h, andere, ok := n.sucheHalt(text)
	if !ok {
		return 0, "", nil, false
	}
	for _, x := range andere {
		auch = append(auch, namen.von(p, ort(p, x)))
	}
	station = ort(p, h)
	return station, namen.von(p, station), auch, true
}

// LoeseHalt findet den Halt zu einem Namen. andere nennt Halte anderer Städte, die ebenso gemeint sein können. nil ohne
// Treffer.
func (a *Auskunft) LoeseHalt(text string) (halt *vertrag.Halt, andere []string, err error) {
	p, n, err := a.netz()
	if err != nil {
		return nil, nil, err
	}
	station, name, andere, ok := a.loeseStation(p, n, text)
	if !ok {
		return nil, nil, nil
	}
	h := p.Halte[station]
	g, _ := a.gemeindeAn(h.Lat, h.Lon)
	return &vertrag.Halt{Name: name, Ort: g, Lat: zeiger(rund5(h.Lat)), Lon: zeiger(rund5(h.Lon))}, andere, nil
}

// ErrOhneFahrplan: Für den Tag gibt es keine Daten; der Text nennt den Zeitraum.
type ErrOhneFahrplan struct{ Text string }

func (e ErrOhneFahrplan) Error() string { return e.Text }

// pruefeTag meldet Tage, die vor der Aufzeichnung oder außerhalb des Fahrplans liegen.
func (a *Auskunft) pruefeTag(ctx context.Context, p *Fahrplan, d Datum) error {
	form := func(d Datum) string { return d.Zeit().Format("02.01.2006") }
	erster := DatumAus(a.aufzeichnungsbeginn(ctx).In(a.zone))
	for ; erster < d && p.Gueltig(erster) != nil && erster < DatumAus(a.Jetzt()); erster++ {
	}
	if d < erster || p.Gueltig(d) != nil {
		letzter := DatumAus(a.Jetzt())
		for p.Gueltig(letzter+1) == nil {
			letzter++
		}
		return ErrOhneFahrplan{fmt.Sprintf("Für den %s haben wir keine Zeiten, nur vom %s bis %s.", form(d), form(erster), form(letzter))}
	}
	return nil
}

// APIAbfahrten liefert die Abfahrten (oder Ankünfte) des Halts im Fenster ab t, alle ohne Obergrenze. hinweise sagen, wenn
// nichts fährt oder die Gleise fehlen.
func (a *Auskunft) APIAbfahrten(ctx context.Context, halt string, t time.Time, dauer time.Duration, ankunft bool, verkehrsmittel string) (aus []vertrag.Abfahrt, hinweise []string, fest bool, err error) {
	p, _, err := a.netz()
	if err != nil {
		return nil, nil, false, err
	}
	if err := a.pruefeTag(ctx, p, DatumAus(t.In(a.zone))); err != nil {
		return nil, nil, false, err
	}
	var verkehr map[string]bool
	if verkehrsmittel != "" {
		verkehr = map[string]bool{verkehrsmittel: true}
	}
	art := map[bool]string{true: "an", false: "ab"}[ankunft]
	ctx, s := mitHerkunft(mitNachrang(ctx, &nachrang{}))
	// geplant im Fenster, davor die Verspäteten, die erst nach t fuhren oder noch kommen
	vorher, err := a.Bahntafel(ctx, halt, t.Add(-a.e.TafelRueckschau.D()), t, art, "", verkehr)
	if err != nil {
		return nil, nil, false, err
	}
	tafel, err := a.Bahntafel(ctx, halt, t, t.Add(dauer), art, "", verkehr)
	if err != nil {
		return nil, nil, false, err
	}
	zeilen := slices.DeleteFunc(vorher.Zeilen, func(z TafelZeile) bool { return z.Ist == nil || z.Ist.Before(t) })
	zeilen = append(zeilen, tafel.Zeilen...)
	aus = make([]vertrag.Abfahrt, 0, len(zeilen))
	for _, z := range zeilen {
		x := vertrag.Abfahrt{Geplant: z.Soll, Tatsaechlich: z.Ist, Status: map[string]string{"planmäßig": "faehrt", "ausgefallen": "faellt_aus", "halt_entfaellt": "haelt_nicht"}[z.Status],
			Zug: z.Zug, Linie: z.LinieSeite, Verkehrsmittel: z.Verkehr, Ziel: z.ZielName, Ueber: z.Ueber, Fahrt: z.Fahrt}
		if x.Status == "" {
			x.Status = "unbekannt"
		}
		if z.Verspaetung != nil {
			x.VerspaetungMin = zeiger(int(math.Round(*z.Verspaetung)))
		}
		x.Gleis, x.GleisNeu = oderNil(z.Gleis), oderNil(z.GleisIst)
		x.EndetIn, x.BeginntIn = oderNil(z.EndetIn), oderNil(z.BeginntIn)
		aus = append(aus, x)
	}
	return aus, tafel.Hinweise, s.fest(), nil
}

// oderNil macht aus dem leeren Text null.
func oderNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// APIFahrt liefert die Fahrt mit der Kennung oder, ohne sie, die des Zugs am Tag (JJJJ-MM-TT); nil ohne Treffer. Fährt der
// Zug an dem Tag mehrmals, ist es die erste, und Weitere nennt die übrigen.
func (a *Auskunft) APIFahrt(ctx context.Context, kennung, zug, tag string) (_ *vertrag.Fahrt, fest bool, _ error) {
	p, _, err := a.netz()
	if err != nil {
		return nil, false, err
	}
	var d Datum
	var f int32
	weitere := []string{}
	if kennung != "" {
		var ok bool
		if d, f, ok = p.fahrtAusID(kennung); !ok {
			return nil, false, nil
		}
	} else {
		t, err := time.Parse(time.DateOnly, tag)
		if err != nil {
			return nil, false, EingabeFehler{fmt.Errorf("%q ist kein Tag.", tag)}
		}
		d = DatumAus(t)
		if err := a.pruefeTag(ctx, p, d); err != nil {
			return nil, false, err
		}
		nummer, rest, ok := zugFrage(zug)
		if !ok {
			return nil, false, nil
		}
		var alle []int32
		for _, x := range p.Aktiv(d) {
			if a.istZug(p, x, nummer, rest) && !p.Fahrten[x].OhneSollzeiten {
				alle = append(alle, x)
			}
		}
		if len(alle) == 0 {
			return nil, false, nil
		}
		// Züge vor Bussen gleicher Nummer, dann nach der Abfahrt
		slices.SortStableFunc(alle, func(x, y int32) int {
			bahn := func(f int32) int {
				return map[bool]int{true: 0, false: 1}[Verkehrsklasse(p.Linien[p.Fahrten[f].Linie].Typ) == "zug"]
			}
			sx, _ := p.Spanne(x)
			sy, _ := p.Spanne(y)
			return cmp.Or(cmp.Compare(bahn(x), bahn(y)), cmp.Compare(sx, sy))
		})
		f = alle[0]
		for _, x := range alle[1:min(len(alle), 10)] {
			weitere = append(weitere, p.fahrzeugID(d, x))
		}
	}
	if err := a.pruefeTag(ctx, p, d); err != nil {
		return nil, false, err
	}
	ctx, mit := mitHerkunft(ctx)
	a.vermisstNamen(ctx)
	z, err := a.tag(mitNachrang(ctx, &nachrang{}), p, d)
	if err != nil {
		return nil, false, err
	}
	basis := d.Basis(p.Zone)
	var l Lage
	z.Lage(p, f, basis, Ist, &l)
	li := p.Linien[p.Fahrten[f].Linie]
	s, e := p.Positionen(f)
	aus := &vertrag.Fahrt{Fahrt: p.fahrzeugID(d, f), Tag: d.Zeit().Format(time.DateOnly), Zug: a.zugname(p, f), Linie: linieSeite(li), Verkehrsmittel: Verkehrsklasse(li.Typ),
		Von: a.zielName(p, p.HaltIdx[s]), Nach: a.zielName(p, p.HaltIdx[e-1]), FaelltAus: l.Ausgefallen, Echtzeit: l.Echtzeit, Weitere: weitere, Halte: []vertrag.Fahrhalt{}}
	zeiten := func(soll, ist int64, entfaellt bool) *vertrag.Zeiten {
		x := &vertrag.Zeiten{Geplant: unixZeit(soll).In(a.zone), Entfaellt: entfaellt}
		if l.Echtzeit && !entfaellt {
			x.Tatsaechlich, x.VerspaetungMin = zeiger(unixZeit(ist).In(a.zone)), zeiger(int(math.Round(float64(ist-soll)/60)))
		}
		return x
	}
	gleise := a.fahrtGleise(ctx, d, p.Fahrten[f].Nummer, aus.Verkehrsmittel)
	nummer := ZugNummer(p.Fahrten[f].Nummer)
	for i := range e - s {
		station := ort(p, p.HaltIdx[s+i])
		h := p.Halte[station]
		an, ab := basis+int64(p.An[s+i]), basis+int64(p.Ab[s+i])
		x := vertrag.Fahrhalt{Name: a.stationen.Load().von(p, station), Lat: rund5(h.Lat), Lon: rund5(h.Lon), HaeltNicht: !l.Bedient[i]}
		var g [2]string
		if i > 0 {
			x.Ankunft = zeiten(an, l.An[i], l.AnAus[i])
			g = gleise[irisSchluessel{"an:" + nummer, an / 60}]
		}
		if i < e-s-1 {
			x.Abfahrt = zeiten(ab, l.Ab[i], l.AbAus[i])
			if y, ok := gleise[irisSchluessel{nummer, ab / 60}]; ok {
				g = y
			}
		}
		if g[1] == g[0] {
			g[1] = ""
		}
		x.Gleis, x.GleisNeu = oderNil(g[0]), oderNil(g[1])
		aus.Halte = append(aus.Halte, x)
	}
	return aus, mit.fest(), nil
}

// fahrtGleise liest die Gleise eines Zugs; ohne Gleisquelle oder bei einem Fehler keine.
func (a *Auskunft) fahrtGleise(ctx context.Context, d Datum, nummer, klasse string) map[irisSchluessel][2]string {
	gq, ok := a.q.(Gleisquelle)
	if !ok || nummer == "" || klasse != "zug" && klasse != "sbahn" {
		return nil
	}
	g, err := gq.TafelGleise(ctx, d, d+1, []string{nummer, ZugNummer(nummer)})
	if err != nil {
		a.log.Warn("Gleise für die API nicht gelesen", "fehler", err)
		vermisst(ctx)
	}
	return g
}

// APIReisegrenzen sind die Grenzen für Reisen über die API.
type APIReisegrenzen struct {
	Hoechstens int                       // so viele Reisen der API rechnen zugleich
	Warten     time.Duration             // so lange wartet eine Anfrage auf das Ergebnis
	Darf       func() error              // fragt vor einer neuen Rechnung, ob der Besucher noch eine darf
	Frist      time.Duration             // länger rechnet sie nicht am Stück, dann kommt ErrReiseFrist
	Fertig     func(dauer time.Duration) // läuft, wenn eine Rechnung endet, die Darf erlaubte
	Wartet     func()                    // ab hier wartet die Anfrage nur noch und braucht keinen Platz mehr
}

// APIReise rechnet die Reise wie die Seite „Verbindung“ und fasst sie je Verbindung zusammen. Dauert die Rechnung länger als
// g.Warten, kommt der Stand mit Fertig false; dieselbe Frage holt später das Ergebnis. Adressen löst sie nicht auf: Die
// Adresssuche gehört einem Dritten, und der soll keine Last von Programmen bekommen.
func (a *Auskunft) APIReise(ctx context.Context, von, nach string, abStunde, bisStunde int, tage string, g APIReisegrenzen) (_ *vertrag.Reise, bis time.Time, _ error) {
	p, n, err := a.netz()
	if err != nil {
		return nil, bis, err
	}
	aus := &vertrag.Reise{Tage: []string{}, Verbindungen: []vertrag.Verbindung{}, Hinweise: []string{}}
	loese := func(rolle, text string, name *string) (string, error) {
		if koordinate.MatchString(text) {
			*name = text
			return text, nil
		}
		h, gefunden, auch, ok := a.loeseStation(p, n, text)
		if !ok {
			return "", UnbekannterHalt{Rolle: rolle, Name: text}
		}
		*name = gefunden
		if len(auch) > 0 {
			aus.Hinweise = append(aus.Hinweise, fmt.Sprintf("Als %s gilt %s. Auch möglich: %s.", rolle, *name, strings.Join(auch, ", ")))
		}
		return "halt:" + p.Halte[h].ID, nil
	}
	start, err := loese("Start", von, &aus.Von)
	if err != nil {
		return nil, bis, err
	}
	ziel, err := loese("Ziel", nach, &aus.Nach)
	if err != nil {
		return nil, bis, err
	}
	x, geh, err := a.reiseAuftragMit(start, ziel, abStunde, bisStunde, tage, "", "", &apiReise{g.Hoechstens, g.Darf, g.Frist, g.Fertig})
	if err != nil {
		return nil, bis, err
	}
	defer geh()
	g.Wartet()
	wctx, stopp := context.WithTimeout(ctx, g.Warten)
	defer stopp()
	r, err := x.warte(wctx)
	if err != nil {
		if ctx.Err() == nil && wctx.Err() != nil && errors.Is(err, context.DeadlineExceeded) && !x.istFertig() {
			x.mu.Lock()
			aus.Anteil = math.Round(x.anteil*100) / 100
			x.mu.Unlock()
			return aus, bis, nil
		}
		return nil, bis, err
	}
	aus.Fertig, aus.Anteil, aus.Tage = true, 1, r.Tage
	aus.Hinweise = append(aus.Hinweise, r.Hinweise...)
	aus.Verbindungen = fasseZusammen(r.Abfahrten)
	if len(aus.Verbindungen) == 0 {
		imPlan := slices.ContainsFunc(r.Abfahrten, func(x ReiseAbfahrt) bool {
			return slices.ContainsFunc(x.Fahrten, func(f ReiseFahrt) bool { return f.SollMin != nil })
		})
		aus.Hinweise = append(aus.Hinweise, map[bool]string{true: "Laut Fahrplan gibt es Verbindungen, aber zu keiner haben wir Echtzeit.",
			false: fmt.Sprintf("Zwischen %d und %d Uhr gibt es laut Fahrplan keine Verbindung.", abStunde, bisStunde)}[imPlan])
	} else if r.Stichprobe {
		aus.Hinweise = append(aus.Hinweise, "Zwischen diesen Abfahrten fahren weitere; wir rechnen eine je Viertelstunde.")
	}
	return aus, r.bis, nil
}

// UnbekannterHalt: Start oder Ziel einer Reise ist kein Halt, den es gibt.
type UnbekannterHalt struct{ Rolle, Name string }

func (u UnbekannterHalt) Error() string {
	return fmt.Sprintf("%s: Einen Halt „%s“ kennen wir nicht.", u.Rolle, u.Name)
}

func (x *reiseAuftrag) istFertig() bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.fertig
}
