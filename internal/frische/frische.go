// Package frische setzt für jede Antwort der Auskunft Cache-Control, einen starken ETag, beantwortet If-None-Match mit
// 304 und packt Text mit zstd oder gzip. Jede Route nennt bei der Anmeldung ihre Klasse (Mux.Handle); eine Route ohne
// Klasse lässt sich nicht anmelden. So bekommt jede Antwort genaue Köpfe für Browser und den Zwischenspeicher im
// Eingangsproxy, und neue Routen können ohne sie nicht ausgeliefert werden.
package frische

import (
	"fmt"
	"net/http"
	"time"
)

// Hoechstens ist die harte Grenze für alles, was aus Tagen oder Fakten gerechnet ist: Älter gibt es kein Speicher im Dienst heraus, und
// kein ETag aus dem Stand der Daten (Vorab) bestätigt es. Es zählt die Zeit der Rechnung, nicht die der letzten Anfrage. Ändert sich etwas
// und niemand meldet es, ist es nach dieser Zeit trotzdem weg.
const Hoechstens = time.Hour

// Klasse sagt, wie lange eine Antwort gilt.
type Klasse uint8

const (
	// Nie: nicht speichern (Zustand, Schreiben, Fortschritt in Abschnitten).
	Nie Klasse = iota + 1
	// Privat: hängt vom Besucher ab, nur für ihn und nicht speichern.
	Privat
	// Laufend: Daten von heute, wenige Sekunden (Lebensdauern.Laufend).
	Laufend
	// Minute: eine Minute, etwa „Heute“ als die letzten 24 Stunden oder die Einstellungen der Karte.
	Minute
	// Stunde: eine Stunde, etwa robots.txt, Sitemap, Ergebnisse über alle Tage bis gestern.
	Stunde
	// Abgeschlossen: Daten abgeschlossener Tage, die sich nicht mehr ändern (Lebensdauern.Abgeschlossen).
	Abgeschlossen
	// NachTag: Laufend oder Abgeschlossen, je nachdem, was der Handler mit Tag meldet; ohne Meldung Laufend.
	NachTag
	// Datei: Dateien mit einem Hash im Namen, die sich nie ändern.
	Datei
	// Seite: Seiten und Dateien ohne Hash im Namen; jedes Mal nachfragen, unverändert kommt 304.
	Seite
)

var klassenNamen = map[Klasse]string{Nie: "nie", Privat: "privat", Laufend: "laufend", Minute: "minute", Stunde: "stunde",
	Abgeschlossen: "abgeschlossen", NachTag: "nach_tag", Datei: "datei", Seite: "seite"}

func (k Klasse) String() string {
	if n, ok := klassenNamen[k]; ok {
		return n
	}
	return fmt.Sprintf("Klasse(%d)", k)
}

// Lebensdauern sind die Zeiten der Klassen, die sich einstellen lassen.
type Lebensdauern struct {
	Laufend           time.Duration // max-age für Daten von heute
	LaufendVeraltet   time.Duration // stale-while-revalidate dazu
	Abgeschlossen     time.Duration // max-age für abgeschlossene Tage
	AbgeschlossenAlt  time.Duration // stale-while-revalidate dazu
	GepacktSpeicherMB int           // Zwischenspeicher gepackter Antworten mit starkem ETag; 0: aus
}

// cacheControl liefert den Kopf für eine erfolgreiche Antwort der Klasse k.
func (l Lebensdauern) cacheControl(k Klasse) string {
	sek := func(d time.Duration) int { return int(d.Seconds()) }
	switch k {
	case Privat:
		return "private, no-store"
	case Laufend, NachTag:
		return fmt.Sprintf("public, max-age=%d, stale-while-revalidate=%d", sek(l.Laufend), sek(l.LaufendVeraltet))
	case Minute:
		return "public, max-age=60, stale-while-revalidate=60"
	case Stunde:
		return "public, max-age=3600, stale-while-revalidate=3600"
	case Abgeschlossen:
		return fmt.Sprintf("public, max-age=%d, stale-while-revalidate=%d", sek(l.Abgeschlossen), sek(l.AbgeschlossenAlt))
	case Datei:
		return "public, max-age=31536000, immutable"
	case Seite:
		return "no-cache"
	}
	return "no-store"
}

// Mux ist ein http.ServeMux, an dem jede Route ihre Klasse nennt. ServeHTTP setzt die Köpfe, ETags und das Packen.
type Mux struct {
	m       *http.ServeMux
	klassen map[string]Klasse
	l       Lebensdauern
	gepackt *gepacktSpeicher
}

// NeuerMux legt einen Mux mit den Lebensdauern l an.
func NeuerMux(l Lebensdauern) *Mux {
	return &Mux{m: http.NewServeMux(), klassen: map[string]Klasse{}, l: l, gepackt: neuerGepacktSpeicher(int64(l.GepacktSpeicherMB) << 20)}
}

// Handle meldet die Route muster mit der Klasse k an. Ohne gültige Klasse bricht die Anmeldung ab (panic), so wie
// http.ServeMux bei einem doppelten Muster.
func (x *Mux) Handle(muster string, k Klasse, h http.Handler) {
	if _, ok := klassenNamen[k]; !ok {
		panic(fmt.Sprintf("frische: Route %q ohne gültige Klasse (%v); eine Klasse aus dem Paket frische angeben", muster, k))
	}
	x.klassen[muster] = k
	x.m.Handle(muster, h)
}

// HandleFunc meldet die Route muster mit der Klasse k an.
func (x *Mux) HandleFunc(muster string, k Klasse, f func(http.ResponseWriter, *http.Request)) {
	x.Handle(muster, k, http.HandlerFunc(f))
}

// Klassen liefert die angemeldeten Routen mit ihrer Klasse (für Tests und die Dokumentation).
func (x *Mux) Klassen() map[string]Klasse {
	k := make(map[string]Klasse, len(x.klassen))
	for m, c := range x.klassen {
		k[m] = c
	}
	return k
}

func (x *Mux) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s := neuerSchreiber(w, r, x)
	defer s.ende()
	x.m.ServeHTTP(s, r)
}
