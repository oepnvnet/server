package oberflaeche

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Meta sind Titel, Beschreibung, kanonische Adresse und Vorschaubild einer Seite; die Oberfläche rechnet im Browser,
// darum setzt der Server sie beim Ausliefern von index.html in %%TITEL%%, %%BESCHREIBUNG%%, %%KANON%% und %%BILD%%
// (für Suchmaschinen und Link-Vorschauen).
type Meta struct {
	Titel, Beschreibung, Kanon, Bild string
}

// OrtSatz beschreibt einen Ort an einem Tag (leer: der Tag, den die Startseite zeigt), etwa mit dem Satz des
// Teilen-Bilds; leer, wenn es nichts zu sagen gibt.
type OrtSatz func(ctx context.Context, name, tag string) string

// MitKenntnis setzt, welche Dimensionen und Kennzahlen gelten und wie ein Ort beschrieben wird. Vor dem Start aufrufen.
func (o *Oberflaeche) MitKenntnis(k Kenntnis, ort OrtSatz) {
	o.kenntnis, o.ortSatz = k, ort
}

var monate = []string{"Januar", "Februar", "März", "April", "Mai", "Juni", "Juli", "August", "September", "Oktober", "November", "Dezember"}

// langesDatum: „16. Dezember 2026“.
func langesDatum(tag string) string {
	t, err := time.Parse(time.DateOnly, tag)
	if err != nil {
		return tag
	}
	return fmt.Sprintf("%d. %s %d", t.Day(), monate[t.Month()-1], t.Year())
}

// seiteVon liefert Seite und Namen (ort, zug, linie) zum Pfad einer Seite der Oberfläche.
func seiteVon(pfad string) (string, string) {
	if pfad == "/" {
		return "ueberblick", ""
	}
	if slices.Contains(OhneNamen, pfad) {
		return pfad[1:], ""
	}
	for _, seite := range []string{"ort", "zug", "linie"} {
		if name, ok := strings.CutPrefix(pfad, "/"+seite+"/"); ok && name != "" && !strings.Contains(name, "/") {
			return seite, name
		}
	}
	return "", ""
}

// meta beschreibt die angefragte Seite. Beschreibung eines Orts höchstens ortFrist lang aus ortSatz, sonst allgemein.
func (o *Oberflaeche) meta(r *http.Request) Meta {
	adresse := strings.TrimSuffix(o.e.SeoAdresse, "/")
	m := Meta{Titel: o.e.AnsichtName + ": " + o.e.SeoTitel, Beschreibung: o.e.SeoBeschreibung, Kanon: adresse + "/", Bild: adresse + "/vorschau.png"}
	seite, name := seiteVon(r.URL.Path)
	if seite == "" {
		return m
	}
	q := o.kenntnis.sauber(seite, r.URL.Query())
	m.Kanon = adresse + Adresse(seite, name, q)
	tag := q.Get("tag")
	switch seite {
	case "ueberblick":
		if tag != "" {
			m.Titel = "Pünktlichkeit am " + langesDatum(tag)
			m.Beschreibung = "Wie pünktlich Bus und Bahn in Deutschland am " + langesDatum(tag) + " fuhren, aus der Aufzeichnung jeder Fahrt."
			m.Bild = adresse + "/vorschau.png?" + url.Values{"tag": {tag}}.Encode()
		}
	case "ort":
		m.Titel = name + ": wie pünktlich Bus und Bahn fahren"
		m.Beschreibung = "Pünktlichkeit, Verspätungen und Ausfälle von Bus und Bahn in " + name + ", aus der Aufzeichnung jeder Fahrt."
		bild := url.Values{}
		if tag != "" {
			m.Titel = name + ": wie pünktlich Bus und Bahn am " + langesDatum(tag) + " fuhren"
			bild.Set("tag", tag)
		}
		if o.ortSatz != nil {
			ctx, stop := context.WithTimeout(r.Context(), ortFrist)
			if s := o.ortSatz(ctx, name, tag); s != "" {
				m.Beschreibung = s
			}
			stop()
		}
		m.Bild = adresse + "/vorschau/ort/" + komponente(name) + ".png"
		if len(bild) > 0 {
			m.Bild += "?" + bild.Encode()
		}
	case "verbindung":
		von, nach := q.Get("von"), q.Get("nach")
		m.Titel = "Verbindung: wann am besten losfahren"
		m.Beschreibung = "Wann man am besten losfährt, nach den aufgezeichneten Fahrten der letzten Wochen."
		if von != "" && nach != "" {
			m.Titel = "Von " + von + " nach " + nach + ": wann am besten losfahren"
			m.Beschreibung = "Wann man von " + von + " nach " + nach + " am besten losfährt, nach den aufgezeichneten Fahrten der letzten Wochen."
		}
	case "zug":
		m.Titel = name + ": Pünktlichkeit an jedem Halt"
		m.Beschreibung = "Wie pünktlich " + name + " in den letzten vier Wochen an jedem Halt war, wo er Verspätung aufbaut und wie oft er ausfiel."
	case "linie":
		linie, betreiber, _ := strings.Cut(name, " · ")
		m.Titel = "Linie " + linie + ": Pünktlichkeit an jedem Halt"
		m.Beschreibung = "Wie pünktlich die Linie " + linie + " in den letzten vier Wochen an jedem Halt war und wo sie Verspätung aufbaut."
		if betreiber != "" {
			m.Titel = "Linie " + linie + " (" + betreiber + "): Pünktlichkeit an jedem Halt"
		}
	case "karte":
		m.Titel = "Karte von Bus und Bahn"
		m.Beschreibung = "Wo Busse und Bahnen fahren und wie verspätet, auf einer Karte von ganz Deutschland."
	case "zahlen":
		m.Titel = "Zahlen zur Pünktlichkeit von Bus und Bahn"
		m.Beschreibung = "Wie pünktlich Bus und Bahn in Deutschland fahren, Tag für Tag und nach Verkehrsmittel, dazu Wetter, Wochentage und die Güte der Prognosen."
	case "zusammenhaenge":
		m.Titel = "Zusammenhänge: Regen, Heimspiele, Ferien und Pünktlichkeit"
		m.Beschreibung = "Wie viele von 100 Bussen und Bahnen bei Regen, rund um Heimspiele und in den Ferien zu spät sind und wie viele sonst."
	case "lage":
		m.Titel = "Lage im Netz zu jeder Uhrzeit"
		m.Beschreibung = "Wie viele Züge und S-Bahnen zu einer Uhrzeit ankamen, wie verspätet, und warum es an dem Tag hakte."
	case "aufzuege":
		m.Titel = "Aufzüge und Rolltreppen: welche gerade stillstehen"
		m.Beschreibung = "Welche Aufzüge und Rolltreppen an Bahnhöfen in Deutschland gerade außer Betrieb sind und wie lange schon."
	case "erkunden":
		m.Titel = "Erkunden: Pünktlichkeit nach Ort, Linie und Zeit"
		m.Beschreibung = "Pünktlichkeit von Bus und Bahn nach Bahnhof, Linie, Gattung und Stunde, aus der Aufzeichnung jeder Fahrt."
	case "api":
		m.Titel = "API: Daten zu Bus und Bahn für eigene Programme"
		m.Beschreibung = "Abfahrten, Pünktlichkeit, Fahrten, Reisen und Aufzüge in Deutschland als JSON, mit einem Programm für die Kommandozeile und einem MCP-Server. Ohne Anmeldung."
	case "abfrage":
		m.Titel = "Abfrage: eigene Auswertungen der Pünktlichkeit"
		m.Beschreibung = "Eigene Auswertungen der Pünktlichkeit von Bus und Bahn, aufgeteilt nach den gewählten Merkmalen."
	}
	return m
}

// ortFrist: so lange darf die Beschreibung eines Orts die Seite aufhalten; danach gilt die allgemeine.
const ortFrist = 300 * time.Millisecond

// mitMeta setzt die Platzhalter der Seite (HTML-maskiert).
func mitMeta(seite []byte, m Meta) []byte {
	return []byte(strings.NewReplacer(
		"%%TITEL%%", html.EscapeString(m.Titel),
		"%%BESCHREIBUNG%%", html.EscapeString(m.Beschreibung),
		"%%KANON%%", html.EscapeString(m.Kanon),
		"%%BILD%%", html.EscapeString(m.Bild),
	).Replace(string(seite)))
}
