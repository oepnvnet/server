package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/oepnvnet/server/internal/abfrage"
	"github.com/oepnvnet/server/internal/api/vertrag"
	"github.com/oepnvnet/server/internal/frische"
	"github.com/oepnvnet/server/internal/rekonstruktion"
)

func nichtGefunden(p, text, hilfe string) *vertrag.Fehler {
	return &vertrag.Fehler{Fehler: text, Hilfe: hilfe, Art: "nicht_gefunden", Parameter: p}
}

// blaettere schneidet die gefragte Seite aus liste; fest nennt Angaben, die auf der nächsten Seite gleich bleiben müssen.
func blaettere[T any](liste []T, g vertrag.Angaben, fest ...string) ([]T, *string) {
	ab, n := min(g.Zahl("ab_eintrag"), len(liste)), g.Zahl("anzahl")
	bis := min(ab+n, len(liste))
	if bis == len(liste) {
		return append([]T{}, liste[ab:]...), nil
	}
	weiter := g.Mit(append(fest, "ab_eintrag", fmt.Sprint(bis))...)
	return append([]T{}, liste[ab:bis]...), &weiter
}

// tagText schreibt einen Tag in Sätzen: 18.12.2026.
func tagText(tag string) string {
	if t, err := time.Parse(time.DateOnly, tag); err == nil {
		return t.Format("02.01.2006")
	}
	return tag
}

// ---- Suche ----

// ort ist eine Gemeinde mit ihrem Namen in Wörtern ohne Umlaute, für Vergleich und Suche.
type ort struct {
	abfrage.Gemeinde
	woerter []string
}

var ohneUmlaute = strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss")

func woerter(s string) []string {
	return strings.FieldsFunc(ohneUmlaute.Replace(strings.ToLower(s)), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

func gleich(a, b string) bool { return slices.Equal(woerter(a), woerter(b)) }

// alleOrte liefert die Gemeinden, höchstens eine Stunde alt und nur, bis der Zähler des Beiwerks steigt. Eine Abfrage zugleich: Die
// anderen Fragen bekommen ihr Ergebnis.
func (a *API) alleOrte(ctx context.Context) ([]ort, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	jetzt, beiwerk := a.f.Jetzt(), a.f.Beiwerk()
	if jetzt.Before(a.orteBis) && beiwerk == a.orteZu {
		return a.orte, nil
	}
	g, err := a.z.Gemeinden(ctx)
	if err != nil {
		grenze := a.orteSeit.Add(frische.Hoechstens)
		if a.orte == nil || !jetzt.Before(grenze) {
			return nil, err
		}
		a.orteZu, a.orteBis = beiwerk, jetzt.Add(5*time.Minute) // der letzte Stand ist besser als keiner
		if grenze.Before(a.orteBis) {
			a.orteBis = grenze
		}
		return a.orte, nil
	}
	a.orte = make([]ort, len(g))
	for i, x := range g {
		a.orte[i] = ort{x, woerter(x.Name)}
	}
	a.orteSeit, a.orteZu = jetzt, beiwerk
	a.orteBis = jetzt.Add(map[bool]time.Duration{true: frische.Hoechstens, false: 5 * time.Minute}[len(g) > 0])
	return a.orte, nil
}

// sucheOrte findet Gemeinden, in deren Namen jedes Wort vorn an einem Wort steht: ganze Namen zuerst, dann große vor kleinen.
func (a *API) sucheOrte(ctx context.Context, text string) ([]ort, error) {
	alle, err := a.alleOrte(ctx)
	if err != nil {
		return nil, err
	}
	q := woerter(text)
	if len(q) == 0 {
		return nil, nil
	}
	var ganz, erst, rest []ort
	for _, o := range alle { // schon nach der Zahl der Halte sortiert
		if slices.ContainsFunc(q, func(w string) bool {
			return !slices.ContainsFunc(o.woerter, func(n string) bool { return strings.HasPrefix(n, w) })
		}) {
			continue
		}
		switch {
		case slices.Equal(o.woerter, q):
			ganz = append(ganz, o)
		case strings.HasPrefix(o.woerter[0], q[0]):
			erst = append(erst, o)
		default:
			rest = append(rest, o)
		}
	}
	return slices.Concat(ganz, erst, rest), nil
}

// hoechstensGemischt: so viele Orte, Linien und Züge nennt eine Suche ohne art, damit Halte nicht untergehen.
const hoechstensGemischt = 5

func (a *API) suche(ctx context.Context, _ besucher, g vertrag.Angaben) (any, gilt, error) {
	text, art := g.Text("text"), g.Text("art")
	genug := g.Zahl("ab_eintrag") + g.Zahl("anzahl") + 1
	je := func(n string) int {
		if art == n || n == "halt" {
			return genug
		}
		return hoechstensGemischt
	}
	var orte, halte, linien, zuege []vertrag.Treffer
	var err error
	if art == "" || art == "ort" {
		o, err := a.sucheOrte(ctx, text)
		if err != nil {
			return nil, gilt{}, err
		}
		for _, x := range o[:min(len(o), je("ort"))] {
			orte = append(orte, vertrag.Treffer{Art: "ort", Name: x.Name, Kreis: x.Kreis, Land: x.Land})
		}
	}
	if art == "" || art == "halt" {
		if halte, err = a.f.SucheHalte(text, je("halt")); err != nil {
			return nil, gilt{}, err
		}
	}
	if art == "" || art == "linie" {
		if linien, err = a.f.SucheLinien(text, je("linie")); err != nil {
			return nil, gilt{}, err
		}
	}
	if art == "" || art == "zug" {
		z, err := a.f.SucheZuege(text, 10*je("zug"))
		if err != nil {
			return nil, gilt{}, err
		}
		for _, x := range z {
			if len(zuege) < je("zug") && !slices.ContainsFunc(zuege, func(t vertrag.Treffer) bool { return t.Name == x.Name && t.Betreiber == x.Betreiber }) {
				zuege = append(zuege, x.Treffer)
			}
		}
	}
	alle := slices.Concat(orte, halte, linien, zuege)
	if strings.ContainsFunc(text, unicode.IsDigit) { // „RE5“, „ICE 618“: Linien und Züge heißen so, Orte kaum
		alle = slices.Concat(linien, zuege, halte, orte)
	}
	aus := &vertrag.Suche{}
	aus.Treffer, aus.Weiter = blaettere(alle, g)
	return aus, gilt{dauer: 10 * time.Minute}, nil
}

// aehnliche nennt Halte, deren Name dem gefragten nahekommt: Sie tragen wenigstens sein erstes Wort.
func (a *API) aehnliche(name string) []string {
	var aus []string
	for _, versuch := range []string{name, strings.Join(strings.Fields(name)[:max(1, len(strings.Fields(name))-1)], " ")} {
		t, _ := a.f.SucheHalte(versuch, 3)
		for _, x := range t {
			if !slices.Contains(aus, x.Name) {
				aus = append(aus, x.Name)
			}
		}
		if len(aus) > 0 {
			break
		}
	}
	return aus
}

func anfuehren(namen []string) string {
	s := make([]string, len(namen))
	for i, n := range namen {
		s[i] = "„" + n + "“"
	}
	return strings.Join(s, ", ")
}

func (a *API) hilfeSuche(vorschlaege []string, text, art string) string {
	hilfe := "Namen findest du mit " + a.adresse + vertrag.Basis + "/suche" + vertrag.Abfrage("text", text, "art", art) + "."
	if len(vorschlaege) > 0 {
		return "Meintest du " + anfuehren(vorschlaege) + "? " + hilfe
	}
	return hilfe
}

func (a *API) unbekannterHalt(p, name string) *vertrag.Fehler {
	return nichtGefunden(p, fmt.Sprintf("Den Halt „%s“ kennen wir nicht.", name), a.hilfeSuche(a.aehnliche(name), name, "halt"))
}

func (a *API) loeseHalt(p, name string) (*vertrag.Halt, []string, error) {
	h, andere, err := a.f.LoeseHalt(name)
	if err != nil {
		return nil, nil, err
	}
	if h == nil {
		return nil, nil, a.unbekannterHalt(p, name)
	}
	hinweise := []string{}
	if len(andere) > 0 {
		hinweise = append(hinweise, fmt.Sprintf("Die Antwort gilt für %s. Auch möglich: %s.", h.Name, strings.Join(andere, ", ")))
	}
	return h, hinweise, nil
}

// ---- Abfahrten und Fahrt ----

func (a *API) abfahrten(ctx context.Context, b besucher, g vertrag.Angaben) (any, gilt, error) {
	h, hinweise, err := a.loeseHalt("halt", g.Text("halt"))
	if err != nil {
		return nil, gilt{}, err
	}
	jetzt := a.f.Jetzt()
	ab := g.Zeit("zeit", jetzt).Truncate(time.Second)
	dauer := time.Duration(g.Zahl("stunden")) * time.Hour
	if !a.f.TageImSpeicher(ab, ab.Add(dauer)) {
		frei, err := a.teuer(ctx, b)
		if err != nil {
			return nil, gilt{}, err
		}
		defer frei()
	}
	alle, mehr, fest, err := a.f.APIAbfahrten(ctx, h.Name, ab, dauer, g.Text("richtung") == "ankunft", g.Text("verkehrsmittel"))
	if err != nil {
		return nil, gilt{}, err
	}
	aus := &vertrag.Abfahrten{Halt: *h, Richtung: g.Text("richtung"), Ab: ab, Bis: ab.Add(dauer), Hinweise: append(hinweise, mehr...)}
	aus.Abfahrten, aus.Weiter = blaettere(alle, g, "zeit", ab.Format(time.RFC3339))
	if fest {
		return aus, gilt{dauer: time.Hour, fest: true}, nil
	}
	return aus, gilt{dauer: 15 * time.Second}, nil
}

func (a *API) fahrt(ctx context.Context, b besucher, g vertrag.Angaben) (any, gilt, error) {
	jetzt := a.f.Jetzt()
	zug, kennung, tag := g.Text("zug"), g.Text("fahrt"), g.Tag("tag", jetzt)
	if (zug == "") == (kennung == "") {
		return nil, gilt{}, &vertrag.Fehler{Fehler: "Es braucht entweder zug und tag oder fahrt.", Hilfe: "Beispiel: " + a.adresse + vertrag.Finde("fahrt").BeispielPfad(), Art: "eingabe"}
	}
	if kennung != "" && len(kennung) > 8 {
		if t, err := time.Parse("20060102", kennung[:8]); err == nil {
			tag = t.Format(time.DateOnly)
		}
	}
	t, _ := time.ParseInLocation(time.DateOnly, tag, jetzt.Location())
	if mittag := t.Add(12 * time.Hour); !a.f.TageImSpeicher(mittag, mittag) {
		frei, err := a.teuer(ctx, b)
		if err != nil {
			return nil, gilt{}, err
		}
		defer frei()
	}
	f, fest, err := a.f.APIFahrt(ctx, kennung, zug, tag)
	if err != nil {
		return nil, gilt{}, err
	}
	if f == nil && kennung != "" {
		return nil, gilt{}, nichtGefunden("fahrt", fmt.Sprintf("Die Fahrt „%s“ gibt es nicht.", kennung), "Kennungen gelten nur bis zum nächsten Fahrplan. Hol dir eine neue mit /api/v1/abfahrten oder gib zug und tag an.")
	}
	if f == nil {
		return nil, gilt{}, nichtGefunden("zug", fmt.Sprintf("Einen Zug „%s“ gibt es am %s nicht.", zug, t.Format("02.01.2006")), "Schreib ihn wie auf der Anzeige, mit Nummer: ICE 618. "+a.hilfeSuche(nil, zug, "zug"))
	}
	if fest {
		return f, gilt{dauer: time.Hour, fest: true}, nil
	}
	return f, gilt{dauer: 15 * time.Second}, nil
}

// ---- Pünktlichkeit ----

// verkehrsmittelName übersetzt den Parameter verkehrsmittel in die Stufe der Dimension (abfrage/verzeichnis.toml).
var verkehrsmittelName = map[string]string{"zug": "Zug", "sbahn": "S-Bahn", "stadtbahn": "U-Bahn, Tram", "bus": "Bus", "faehre": "Fähre", "sonst": "Sonstiges"}

var wochentage = []string{"Montag", "Dienstag", "Mittwoch", "Donnerstag", "Freitag", "Samstag", "Sonntag"}

// datenVon und datenBis sind der erste und letzte Tag mit Zahlen, höchstens zehn Minuten alt.
func (a *API) datenZeitraum(ctx context.Context) (von, bis string, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if time.Now().Before(a.zeitBis) {
		return a.zeitraum[0], a.zeitraum[1], nil
	}
	if von, bis, err = a.z.Datenstand(ctx); err != nil {
		return "", "", err
	}
	a.zeitraum, a.zeitBis = [2]string{von, bis}, time.Now().Add(10*time.Minute)
	return von, bis, nil
}

func (a *API) puenktlichkeit(ctx context.Context, b besucher, g vertrag.Angaben) (any, gilt, error) {
	frage, auswahl, err := a.liesAuswahl(ctx, g)
	if err != nil {
		return nil, gilt{}, err
	}
	aus := &vertrag.Puenktlichkeit{Gefragt: auswahl, Je: g.Text("je"), PuenktlichBisMin: g.Zahl("puenktlich_bis_min"), Werte: []vertrag.Teil{}, Hinweise: []string{}}
	jetzt := a.f.Jetzt()
	aus.Von, aus.Bis = g.Tag("von", jetzt), g.Tag("bis", jetzt)
	bis, _ := time.Parse(time.DateOnly, aus.Bis)
	ohneVon := aus.Von == ""
	if ohneVon {
		aus.Von = bis.AddDate(0, 0, -6).Format(time.DateOnly)
	}
	von, _ := time.Parse(time.DateOnly, aus.Von)
	if tage := int(bis.Sub(von).Hours()/24) + 1; tage < 1 {
		return nil, gilt{}, &vertrag.Fehler{Fehler: fmt.Sprintf("von (%s) liegt nach bis (%s).", aus.Von, aus.Bis), Hilfe: "Tausch die beiden Tage.", Art: "eingabe", Parameter: "von"}
	} else if tage > a.e.MaxTage {
		return nil, gilt{}, &vertrag.Fehler{Fehler: fmt.Sprintf("Das sind %d Tage, möglich sind %d auf einmal.", tage, a.e.MaxTage), Hilfe: "Teil den Zeitraum auf mehrere Fragen auf.", Art: "eingabe", Parameter: "von"}
	}
	frei, err := a.teuer(ctx, b)
	if err != nil {
		return nil, gilt{}, err
	}
	defer frei()
	erster, letzter, err := a.datenZeitraum(ctx)
	if err != nil {
		return nil, gilt{}, err
	}
	if erster == "" || aus.Bis < erster || aus.Von > letzter {
		return nil, gilt{}, nichtGefunden("von", fmt.Sprintf("Vom %s bis %s gibt es keine Zahlen.", tagText(aus.Von), tagText(aus.Bis)), fmt.Sprintf("Es gibt sie vom %s bis %s.", tagText(erster), tagText(letzter)))
	}
	if aus.Von < erster {
		aus.Von = erster
		if !ohneVon {
			aus.Hinweise = append(aus.Hinweise, "Zahlen gibt es erst ab dem "+tagText(erster)+".")
		}
	}
	frage.Von, frage.Bis, frage.BisMin = aus.Von, aus.Bis, aus.PuenktlichBisMin
	frage.Aufteilung = aus.Je
	gesamt, teile, err := a.z.Puenktlichkeit(ctx, frage)
	if err != nil {
		return nil, gilt{}, err
	}
	if gesamt.Halte == 0 {
		return nil, gilt{}, nichtGefunden("", fmt.Sprintf("Dafür gibt es vom %s bis %s keine Fahrten.", tagText(aus.Von), tagText(aus.Bis)), "Prüf die Namen mit "+a.adresse+vertrag.Basis+"/suche oder nimm einen anderen Zeitraum.")
	}
	aus.Gesamt = kennzahlen(gesamt)
	for _, t := range teile {
		wert := t.Wert
		if aus.Je == "stunde" {
			wert = strings.TrimSuffix(wert, " Uhr") + ":00"
		}
		aus.Werte = append(aus.Werte, vertrag.Teil{Wert: wert, Kennzahlen: kennzahlen(t)})
	}
	if aus.Je == "wochentag" {
		slices.SortFunc(aus.Werte, func(x, y vertrag.Teil) int {
			return cmp.Compare(slices.Index(wochentage, x.Wert), slices.Index(wochentage, y.Wert))
		})
	}
	if p := gesamt.MitEchtzeit * 100 / gesamt.Halte; p < 80 {
		aus.Hinweise = append(aus.Hinweise, fmt.Sprintf("Nur für %d %% der Halte gab es Echtzeit. Die Anteile gelten für diesen Teil.", p))
	}
	if a.z.TageFest(aus.Von, aus.Bis) {
		return aus, gilt{dauer: time.Hour, fest: true}, nil
	}
	return aus, gilt{dauer: 2 * time.Minute}, nil
}

func kennzahlen(k abfrage.Pkennzahlen) vertrag.Kennzahlen {
	return vertrag.Kennzahlen{PuenktlichProzent: k.Puenktlich, VerspaetungMittelMin: k.Mittel, AusgefallenProzent: k.Ausgefallen, Halte: k.Halte, HalteMitEchtzeit: k.MitEchtzeit}
}

// liesAuswahl übersetzt ort, halt, linie, zug und verkehrsmittel in Bedingungen. Namen prüft der Fahrplan im Speicher, damit
// ein Tippfehler einen Vorschlag bekommt statt einer leeren Antwort.
func (a *API) liesAuswahl(ctx context.Context, g vertrag.Angaben) (f abfrage.Pfrage, aus vertrag.Auswahl, err error) {
	bedingung := func(dimension string, werte ...string) {
		f.Filter = append(f.Filter, abfrage.Filter{Dimension: dimension, Operator: "ist", Werte: werte})
	}
	if name := g.Text("ort"); name != "" {
		o, err := a.sucheOrte(ctx, name)
		if err != nil {
			return f, aus, err
		}
		if len(o) == 0 || !gleich(o[0].Name, name) {
			var namen []string
			for _, x := range o[:min(3, len(o))] {
				namen = append(namen, x.Name)
			}
			return f, aus, nichtGefunden("ort", fmt.Sprintf("Einen Ort „%s“ kennen wir nicht.", name), a.hilfeSuche(namen, name, "ort"))
		}
		aus.Ort = o[0].Name
		bedingung("gemeinde", aus.Ort)
	}
	if name := g.Text("halt"); name != "" {
		h, _, err := a.loeseHalt("halt", name)
		if err != nil {
			return f, aus, err
		}
		aus.Halt = h.Name
		bedingung("bahnhof", h.Name)
	}
	if name := g.Text("linie"); name != "" {
		namen, err := a.loeseLinie(name, aus.Ort != "" || aus.Halt != "")
		if err != nil {
			return f, aus, err
		}
		if aus.Linie = name; len(namen) == 1 {
			aus.Linie = namen[0]
		}
		bedingung("linie", namen...)
	}
	if name := g.Text("zug"); name != "" {
		z, err := a.f.SucheZuege(name, 50)
		if err != nil {
			return f, aus, err
		}
		if len(z) == 0 {
			return f, aus, nichtGefunden("zug", fmt.Sprintf("Einen Zug „%s“ kennen wir nicht.", name), "Schreib ihn wie auf der Anzeige, mit Nummer: ICE 618. "+a.hilfeSuche(nil, name, "zug"))
		}
		var namen []string
		for _, x := range z {
			if x.Name == z[0].Name && !slices.Contains(namen, x.Fakten) {
				namen = append(namen, x.Fakten)
			}
		}
		aus.Zug = z[0].Name
		bedingung("zugnummer", namen...)
	}
	if v := g.Text("verkehrsmittel"); v != "" {
		aus.Verkehrsmittel = v
		bedingung("verkehrsmittel", verkehrsmittelName[v])
	}
	return f, aus, nil
}

// loeseLinie liefert die Namen einer Linie mit Betreiber. Gleiche Liniennamen gibt es in vielen Gegenden: Ohne Betreiber
// nennt der Fehler die Möglichkeiten, außer die Frage grenzt sie mit ort oder halt schon ein (eingegrenzt).
func (a *API) loeseLinie(name string, eingegrenzt bool) ([]string, error) {
	treffer, err := a.f.SucheLinien(name, 500)
	if err != nil {
		return nil, err
	}
	kurz := func(s string) string {
		l, _, _ := strings.Cut(s, " · ")
		return strings.Join(woerter(l), "")
	}
	var genau, namen []string
	for _, t := range treffer {
		if gleich(t.Name, name) {
			genau = append(genau, t.Name)
		}
		if kurz(t.Name) == strings.Join(woerter(name), "") {
			namen = append(namen, t.Name)
		}
	}
	if len(genau) > 0 {
		return genau, nil
	}
	if len(namen) == 1 || len(namen) > 0 && eingegrenzt {
		return namen, nil
	}
	if len(namen) > 1 {
		return nil, &vertrag.Fehler{Fehler: fmt.Sprintf("Die Linie „%s“ gibt es %d-mal.", name, len(namen)), Art: "eingabe", Parameter: "linie",
			Hilfe: "Gib den Betreiber mit an: " + anfuehren(namen[:min(8, len(namen))]) + ". Oder nenn dazu ort oder halt."}
	}
	var vorschlag []string
	for _, t := range treffer[:min(3, len(treffer))] {
		vorschlag = append(vorschlag, t.Name)
	}
	return nil, nichtGefunden("linie", fmt.Sprintf("Eine Linie „%s“ kennen wir nicht.", name), a.hilfeSuche(vorschlag, name, "linie"))
}

// ---- Reise ----

func (a *API) reise(ctx context.Context, b besucher, g vertrag.Angaben) (any, gilt, error) {
	abH, bisH := g.Zahl("ab_stunde"), g.Zahl("bis_stunde")
	if abH >= bisH {
		return nil, gilt{}, &vertrag.Fehler{Fehler: fmt.Sprintf("ab_stunde (%d) muss vor bis_stunde (%d) liegen.", abH, bisH), Hilfe: "Für Abfahrten zwischen 7 und 9 Uhr: ab_stunde=7&bis_stunde=9.", Art: "eingabe", Parameter: "ab_stunde"}
	}
	r, bis, err := a.f.APIReise(ctx, g.Text("von"), g.Text("nach"), abH, bisH, g.Text("tage"), rekonstruktion.APIReisegrenzen{
		Hoechstens: a.e.ReisenGleichzeitig, Warten: a.e.ReiseWarten.D(), Frist: a.e.ReiseFrist.D(), Wartet: func() { gibPlatzFrei(ctx) },
		Darf: func() error {
			jetzt := time.Now()
			if pause := a.zaehler.reisePause(b, jetzt); pause > 0 {
				return a.zuViele("besucher", pause, "Nach einer Reise macht die API eine Pause, so lange wie die Rechnung, damit auch andere drankommen. Fertige Tage bleiben gespeichert.", hilfeWarten)
			}
			if err := a.zahle(ctx, b, klasseReise); err != nil {
				return err
			}
			a.zaehler.reiseBeginnt(b, jetzt, a.e.ReiseFrist.D())
			return nil
		},
		Fertig: func(dauer time.Duration) { a.zaehler.reiseEndet(b, time.Now(), dauer) }})
	if errors.Is(err, rekonstruktion.ErrReiseFrist) {
		s := max(1, int(math.Ceil(a.zaehler.reisePause(b, time.Now()).Seconds())))
		return nil, gilt{}, &vertrag.Fehler{Fehler: fmt.Sprintf("Diese Reise zu rechnen dauert länger als %.0f Minuten.", a.e.ReiseFrist.D().Minutes()),
			Hilfe: fmt.Sprintf("Die fertigen Tage bleiben gespeichert. Frag in %d Sekunden noch einmal, dann geht es dort weiter.", s), Art: "nicht_bereit", Warten: s}
	}
	if err != nil {
		return nil, gilt{}, err
	}
	return r, gilt{dauer: 30 * time.Minute, ende: bis}, nil
}

// ---- Aufzüge ----

func (a *API) aufzuege(ctx context.Context, b besucher, g vertrag.Angaben) (any, gilt, error) {
	aus := &vertrag.Aufzuege{Stand: a.f.Jetzt().Truncate(time.Second)}
	if name := g.Text("halt"); name != "" {
		h, _, err := a.loeseHalt("halt", name)
		if err != nil {
			return nil, gilt{}, err
		}
		aus.Halt = h
	}
	frei, err := a.teuer(ctx, b)
	if err != nil {
		return nil, gilt{}, err
	}
	defer frei()
	art := func(typ string) string {
		return map[string]string{"Aufzug": "aufzug", "Rolltreppe": "rolltreppe"}[typ]
	}
	passt := func(typ string) bool { return art(typ) != "" && (g.Text("art") == "" || g.Text("art") == art(typ)) }
	var liste []abfrage.Aufzug
	if aus.Halt != nil {
		liste, err = a.z.AufzuegeAm(ctx, aus.Halt.Name)
		var fe *abfrage.Fehler
		if errors.As(err, &fe) && fe.Art == "eingabe" { // heute hält hier nichts: dann gibt es auch keine Anlagen zu nennen
			liste, err = nil, nil
		}
		for _, x := range liste {
			if passt(x.Typ) {
				aus.Gesamt++
			}
		}
	} else {
		var gesamt map[string]int
		liste, gesamt, err = a.z.AufzuegeStill(ctx)
		for typ, n := range gesamt {
			if passt(typ) {
				aus.Gesamt += n
			}
		}
	}
	if err != nil {
		return nil, gilt{}, err
	}
	anlagen := []vertrag.Anlage{}
	for _, x := range liste {
		if !passt(x.Typ) {
			continue
		}
		y := vertrag.Anlage{Kennung: x.ID, Art: art(x.Typ), Halt: x.Bahnhof, Beschreibung: x.Beschreibung, InBetrieb: x.Laeuft}
		if x.AusSeit != nil {
			t := x.AusSeit.In(aus.Stand.Location()).Truncate(time.Second)
			y.AusSeit = &t
		}
		if x.Laeuft != nil && !*x.Laeuft {
			aus.AusserBetrieb++
		}
		anlagen = append(anlagen, y)
	}
	aus.Anlagen, aus.Weiter = blaettere(anlagen, g)
	return aus, gilt{dauer: time.Minute}, nil
}

// ---- Daten ----

func (a *API) daten(ctx context.Context, b besucher, _ vertrag.Angaben) (any, gilt, error) {
	frei, err := a.teuer(ctx, b)
	if err != nil {
		return nil, gilt{}, err
	}
	defer frei()
	aus := &vertrag.Daten{Nennung: a.nennung()}
	if aus.Von, aus.Bis, err = a.datenZeitraum(ctx); err != nil {
		return nil, gilt{}, err
	}
	stand, err := a.f.Datenstand(ctx)
	if err != nil {
		return nil, gilt{}, err
	}
	aus.Quellen = quellenMitStand(stand, a.f.Jetzt().Location())
	gestern := a.f.Jetzt().AddDate(0, 0, -1)
	frage := abfrage.Pfrage{Von: max(aus.Von, gestern.AddDate(0, 0, -6).Format(time.DateOnly)), Bis: gestern.Format(time.DateOnly), BisMin: 5}
	for _, x := range []struct {
		dimension string
		ziel      *[]vertrag.Abdeckung
	}{{"verkehrsmittel", &aus.Verkehrsmittel}, {"bundesland", &aus.Laender}} {
		*x.ziel = []vertrag.Abdeckung{}
		if frage.Von == "" || frage.Von > frage.Bis {
			continue
		}
		frage.Aufteilung = x.dimension
		_, teile, err := a.z.Puenktlichkeit(ctx, frage)
		if err != nil {
			return nil, gilt{}, err
		}
		for _, t := range teile {
			if t.Halte == 0 || t.Wert == "" || t.Wert == "unbekannt" || t.Wert == "Sonstiges" {
				continue
			}
			p := math.Round(1000*float64(t.MitEchtzeit)/float64(t.Halte)) / 10
			*x.ziel = append(*x.ziel, vertrag.Abdeckung{Name: t.Wert, Halte: t.Halte, EchtzeitProzent: &p})
		}
		slices.SortStableFunc(*x.ziel, func(p, q vertrag.Abdeckung) int { return cmp.Compare(q.Halte, p.Halte) })
	}
	return aus, gilt{dauer: 10 * time.Minute}, nil
}
