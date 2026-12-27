package rekonstruktion

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/oepnvnet/server/internal/frische"
)

var alleKlassen = []string{"zug", "sbahn", "stadtbahn", "bus", "faehre", "sonst"}

func verkehrAus(s string) map[string]bool {
	m := map[string]bool{}
	if s == "" {
		s = strings.Join(alleKlassen, ",")
	}
	for _, k := range strings.Split(s, ",") {
		m[strings.TrimSpace(k)] = true
	}
	return m
}

func rahmenAus(s string) ([4]float64, error) {
	r := [4]float64{5.5, 47.0, 15.5, 55.2} // Deutschland
	if s == "" {
		return r, nil
	}
	t := strings.Split(s, ",")
	if len(t) != 4 {
		return r, EingabeFehler{fmt.Errorf("rahmen braucht vier Zahlen: West,Süd,Ost,Nord, etwa 9.2,51.2,9.7,51.4.")}
	}
	for i := range t {
		v, err := strconv.ParseFloat(strings.TrimSpace(t[i]), 64)
		if err != nil {
			return r, EingabeFehler{fmt.Errorf("rahmen %q enthält keine Zahl an Stelle %d.", s, i+1)}
		}
		r[i] = v
	}
	return r, nil
}

// kartenZeit liest den Zeitpunkt einer Frage; leer: jetzt.
func (a *Auskunft) kartenZeit(s string) (time.Time, error) {
	if s == "" {
		return aufMinute(a.jetzt()), nil
	}
	return a.ParseZeit(s)
}

// fahrzeugZeit ist kartenZeit für die Fahrzeugkarte: Ohne Angabe zählt der Stand von jetzt, nicht der zu Beginn der Minute.
func (a *Auskunft) fahrzeugZeit(s string) (time.Time, error) {
	if s == "" {
		return a.jetzt(), nil
	}
	return a.ParseZeit(s)
}

func (a *Auskunft) kartenFehler(w http.ResponseWriter, err error) {
	var ein EingabeFehler
	switch {
	case errors.Is(err, ErrNichtBereit):
		schreibeJSON(w, http.StatusServiceUnavailable, fehlerAntwort{err.Error(), "nicht_bereit"})
	case errors.As(err, &ein):
		schreibeJSON(w, http.StatusBadRequest, fehlerAntwort{err.Error(), "eingabe"})
	case errors.Is(err, context.Canceled):
		// Browser oder Proxy haben die Anfrage beendet (andere Sicht, Zeitgrenze); geladene Tage bleiben im Speicher
		a.log.Info("Kartenanfrage beendet, bevor die Antwort fertig war", "grund", err)
		schreibeJSON(w, http.StatusServiceUnavailable, fehlerAntwort{"Die Anfrage wurde beendet, bevor die Karte fertig war. Die Seite neu laden; die Echtzeit lädt im Hintergrund weiter.", "beendet"})
	default:
		a.log.Error("Kartenanfrage fehlgeschlagen", "fehler", err)
		schreibeJSON(w, http.StatusInternalServerError, fehlerAntwort{"Die Karte ließ sich nicht berechnen. Versuch es in ein paar Minuten noch einmal.", "intern"})
	}
}

func (a *Auskunft) kartenRouten(mux *frische.Mux) {
	a.fahrzeugRouten(mux)
	a.halteRouten(mux)
	a.linieRouten(mux)
	a.baustellenRouten(mux)
	a.warnungRouten(mux)
	mux.HandleFunc("GET /karte/konfig", frische.Laufend, func(w http.ResponseWriter, r *http.Request) {
		schreibeKompakt(w, r, http.StatusOK, map[string]any{
			"stile": a.kartenStile(), "stil_dunkel": a.e.KarteStilDunkel, "sprache": a.e.KarteSprache, "ortsnamen": a.e.KarteOrtsnamen, "bibliothek": a.e.KarteBibliothek, "bahn_bis_zoom": a.e.KarteBahnBisZoom, "strecken_bis_zoom": a.e.KarteStreckenBisZoom, "gleise_ab_zoom": a.e.KarteGleiseAbZoom, "strecken_odbl": a.e.KarteStreckenDatei != "",
			"fenster_min": int(a.e.KarteFenster.D().Minutes()), "abspielen_schritt_min": a.e.KarteAbspielenSchritt.D().Minutes(),
			"abspielen_takt_ms": a.e.KarteAbspielenTakt.D().Milliseconds(), "jetzt": a.jetzt().In(a.zone).Format(time.RFC3339), "klassen": alleKlassen, "schluessel": kartenSchluesselLegende, "aufzeichnung_ab": a.aufzeichnungsbeginn(r.Context()).Format(time.RFC3339),
			"baustellen_dienste": a.e.BaustellenDienste, "nina_quellen": a.e.NinaQuellen, "nina_abstand_min": int(a.e.NinaAbstand.D().Minutes()), "baustellen_linien_ab_zoom": a.e.BaustellenLinienAb,
			"rand": float64(a.e.KarteRandProzent) / 100, "lade_leiste_ab_ms": a.e.KarteLadeLeisteAb.D().Milliseconds(), "lade_hinweis_ab_ms": a.e.KarteLadeHinweisAb.D().Milliseconds(),
			"zeitzone": a.e.Zeitzone, "anschluss_verkehr": a.e.AnschlussVerkehr, "reise_von_stunde": a.e.ReiseZeitenVonStunde, "reise_bis_stunde": a.e.ReiseZeitenBisStunde,
			"fahrzeuge": a.fahrzeugKonfig(), "ebenen": a.ebenenKonfig(),
		})
	})
	mux.HandleFunc("GET /karte/lage", frische.NachTag, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		t, err := a.kartenZeit(q.Get("zeit"))
		if err != nil {
			a.kartenFehler(w, err)
			return
		}
		rahmen, err := rahmenAus(q.Get("rahmen"))
		if err != nil {
			a.kartenFehler(w, err)
			return
		}
		if a.kenntFertiges(w, r) {
			return
		}
		ctx, s := mitHerkunft(r.Context())
		start := time.Now()
		var nurRahmen *[4]float64
		if q.Get("rahmen") != "" {
			nurRahmen = &rahmen
		}
		k, err := a.KartenlageIm(ctx, t, q.Get("wissen") != "stand", verkehrAus(q.Get("verkehr")), nurRahmen)
		if err != nil {
			a.kartenFehler(w, err)
			return
		}
		// summe gilt für den ganzen Rahmen, auch über die Grenze der Objekte hinaus; Objekte nur mit Rahmen: ganz
		// Deutschland als GeoJSON waren 11,8 MB (17.12.2026), die Seite braucht dort nur die Summe
		summe := k.Summe(rahmen)
		antwort := map[string]any{"zeit": t.In(a.zone).Format(time.RFC3339), "summe": summe, "halte_gesamt": summe.Halte,
			"abschnitte_gesamt": summe.Abschnitte, "grenze": a.e.KarteMaxObjekte}
		// bis: so weit zählt die Lage; zukunft: der Zeitpunkt kommt erst noch, es gibt nichts zu zählen
		bis := t.Add(a.e.KarteFenster.D() / 2)
		if jetzt := aufMinute(a.jetzt()); bis.After(jetzt) {
			bis = jetzt
		}
		antwort["bis"], antwort["zukunft"] = bis.In(a.zone).Format(time.RFC3339), t.After(a.jetzt())
		if q.Get("rahmen") != "" {
			zoom, _ := strconv.ParseFloat(q.Get("zoom"), 64)
			halte, kanten, nh, nk := k.GeoJSON(rahmen, a.e.KarteMaxObjekte, a.gleisStufe(zoom))
			antwort["halte"], antwort["abschnitte"], antwort["halte_gesamt"], antwort["abschnitte_gesamt"] = halte, kanten, nh, nk
		}
		kopf(w, s)
		antwort["millisekunden"] = time.Since(start).Milliseconds()
		schreibeKompakt(w, r, http.StatusOK, antwort)
	})
	mux.HandleFunc("GET /karte/halt", frische.NachTag, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		t, err := a.kartenZeit(q.Get("zeit"))
		if err != nil {
			a.kartenFehler(w, err)
			return
		}
		ctx, s := mitHerkunft(r.Context())
		name, liste, err := a.HaltFahrten(ctx, q.Get("id"), t, q.Get("wissen") != "stand", verkehrAus(q.Get("verkehr")))
		if err != nil {
			a.kartenFehler(w, err)
			return
		}
		kopf(w, s)
		if len(liste) > a.e.KarteHaltMaxFahrten {
			liste = liste[:a.e.KarteHaltMaxFahrten]
		}
		schreibeKompakt(w, r, http.StatusOK, map[string]any{"name": name, "fahrten": liste})
	})
	// Streckendatei unter ODbL: die abgeleitete Datenbank aus OpenStreetMap, wie es die Lizenz verlangt
	mux.HandleFunc("GET /karte/strecken-odbl.json.gz", frische.Stunde, func(w http.ResponseWriter, r *http.Request) {
		if a.e.KarteStreckenDatei == "" {
			schreibeJSON(w, http.StatusNotFound, fehlerAntwort{"Für die Karte gibt es hier keine Strecken.", "nicht_gefunden"})
			return
		}
		f, err := os.Open(a.e.KarteStreckenDatei)
		if err != nil {
			schreibeJSON(w, http.StatusServiceUnavailable, fehlerAntwort{"Die Strecken für die Karte sind noch nicht fertig. Versuch es später noch einmal.", "nicht_bereit"})
			return
		}
		defer f.Close()
		w.Header().Set("Content-Type", "application/gzip")
		w.Header().Set("Content-Disposition", `attachment; filename="fahrtenschreiber-strecken-odbl.json.gz"`)
		w.Header().Set("X-Lizenz", "ODbL 1.0; © OpenStreetMap-Mitwirkende; Haltestellen-Kennungen DELFI e.V. CC BY 4.0")
		io.Copy(w, f)
	})
	mux.HandleFunc("GET /karte/namen", frische.Stunde, func(w http.ResponseWriter, r *http.Request) {
		var ids []string
		for _, id := range strings.Split(r.URL.Query().Get("ids"), ",") {
			if id = strings.TrimSpace(id); id != "" {
				ids = append(ids, id)
			}
		}
		namen, err := a.kartenNamen(ids, a.e.KarteMaxObjekte)
		if err != nil {
			a.kartenFehler(w, err)
			return
		}
		schreibeKompakt(w, r, http.StatusOK, namen)
	})
	mux.HandleFunc("GET /karte/baustellen", frische.NachTag, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		t, err := a.kartenZeit(q.Get("zeit"))
		if err != nil {
			a.kartenFehler(w, err)
			return
		}
		rahmen, err := rahmenAus(q.Get("rahmen"))
		if err != nil {
			a.kartenFehler(w, err)
			return
		}
		frische.Tag(w, a.LageAbgeschlossen(t))
		bq, ok := a.q.(Baustellenquelle)
		if !ok {
			schreibeKompakt(w, r, http.StatusOK, map[string]any{"zeit": t.In(a.zone).Format(time.RFC3339), "baustellen": baustellenGeoJSON(nil, a.zone),
				"anzahl": 0, "gesamt": 0, "hinweis": "Diese Auskunft hat keinen Zugriff auf die Aufzeichnung der Autobahn-API."})
			return
		}
		liste, n, err := bq.Baustellen(r.Context(), Baustellenfilter{Dienste: a.e.BaustellenDienste, T: t, Rahmen: rahmen,
			Grenze: a.e.KarteMaxObjekte, Linien: q.Get("linien") == "1"})
		if err != nil {
			a.kartenFehler(w, err)
			return
		}
		schreibeKompakt(w, r, http.StatusOK, map[string]any{"zeit": t.In(a.zone).Format(time.RFC3339), "baustellen": baustellenGeoJSON(liste, a.zone),
			"anzahl": len(liste), "gesamt": n})
	})
	mux.HandleFunc("GET /karte/baustelle", frische.NachTag, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		t, err := a.kartenZeit(q.Get("zeit"))
		if err != nil {
			a.kartenFehler(w, err)
			return
		}
		frische.Tag(w, a.LageAbgeschlossen(t))
		bq, ok := a.q.(Baustellenquelle)
		if q.Get("id") == "" || !ok {
			a.kartenFehler(w, EingabeFehler{fmt.Errorf("Für die Einzelansicht fehlt die Kennung (id) oder diese Auskunft hat keinen Zugriff auf die Aufzeichnung der Autobahn-API.")})
			return
		}
		rahmen, _ := rahmenAus("")
		liste, _, err := bq.Baustellen(r.Context(), Baustellenfilter{Dienste: a.e.BaustellenDienste, T: t, Rahmen: rahmen, Grenze: 1, Kennung: q.Get("id"), Text: true, Linien: true})
		if err != nil {
			a.kartenFehler(w, err)
			return
		}
		if len(liste) == 0 {
			schreibeJSON(w, http.StatusNotFound, fehlerAntwort{"Zu dieser Kennung gibt es zum gewählten Zeitpunkt kein Autobahn-Ereignis. Zeitpunkt prüfen oder die Karte neu laden.", "nicht_gefunden"})
			return
		}
		schreibeKompakt(w, r, http.StatusOK, baustellenGeoJSON(liste, a.zone))
	})
	mux.HandleFunc("GET /karte/warnungen", frische.Laufend, func(w http.ResponseWriter, r *http.Request) {
		st, err := a.nina.Stand(r.Context(), a.jetzt())
		if err != nil {
			schreibeJSON(w, http.StatusBadGateway, fehlerAntwort{err.Error() + " Die übrigen Ebenen der Karte funktionieren weiter; später erneut versuchen.", "nina"})
			return
		}
		schreibeKompakt(w, r, http.StatusOK, map[string]any{"geholt": st.Geholt.In(a.zone).Format(time.RFC3339), "warnungen": st.Warnungen,
			"anzahl": st.Anzahl, "gesamt": st.Gesamt, "hinweise": st.Hinweise})
	})
}

type kartenStil struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

func (a *Auskunft) kartenStile() []kartenStil {
	var aus []kartenStil
	for _, s := range a.e.KarteStile {
		if name, adresse, ok := strings.Cut(s, "|"); ok {
			aus = append(aus, kartenStil{strings.TrimSpace(name), strings.TrimSpace(adresse)})
		}
	}
	return aus
}

// kartenSchluesselLegende erklärt die kurzen Schlüssel in /karte/lage. k ist eine Bitmaske über
// "klassen" (Bit 0 = erste Klasse).
var kartenSchluesselLegende = map[string]map[string]string{
	"halte":      {"i": "Kennung (für /karte/halt und /karte/namen)", "n": "Ankünfte", "a": "Ausfälle", "m": "mittlere Verspätung in min", "x": "höchste Verspätung in min", "e": "Anteil mit Echtzeit in %", "k": "Verkehrsklassen als Bitmaske"},
	"abschnitte": {"v": "Kennung des einen Halts", "w": "Kennung des anderen Halts", "n": "Fahrten", "z": "Zuwachs der Verspätung in min", "d": "Verspätung bei Ankunft in min", "k": "Verkehrsklassen als Bitmaske"},
}

// kartenNamen liefert die Namen zu Kennungen von Halten, höchstens grenze Stück.
func (a *Auskunft) kartenNamen(ids []string, grenze int) (map[string]string, error) {
	a.mu.RLock()
	p := a.p
	a.mu.RUnlock()
	if p == nil {
		return nil, ErrNichtBereit
	}
	if len(ids) > grenze {
		return nil, EingabeFehler{fmt.Errorf("Höchstens %d Kennungen je Anfrage, angefragt waren %d.", grenze, len(ids))}
	}
	namen := map[string]string{}
	for _, id := range ids {
		if h, ok := p.HaltNach[id]; ok {
			namen[id] = p.Halte[h].Name
		}
	}
	return namen, nil
}
