package abfrage

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/oepnvnet/server/internal/frische"
	"github.com/oepnvnet/server/internal/oberflaeche"
)

// Teilen: Ein Link /teilen/{z} trägt eine Ansicht (Tage, Toleranz, Filter, als base64url-JSON) und einen eigenen Text
// (Feld "n"). Die Seite dahinter nennt Suchmaschinen und Netzwerken Titel, Beschreibung und das Vorschaubild
// /teilen/{z}/vorschau.png und führt Menschen gleich in die passende Seite der Oberfläche (shareTarget).

// teilAnsicht ist die gelesene Ansicht eines Teilen-Links.
type teilAnsicht struct {
	Ziel   string   // Seite der Oberfläche, in die der Link führt
	Von    string   // Zeitraum (JJJJ-MM-TT)
	Bis    string   //
	Filter []Filter //
	Tol    int      // pünktlich bis (Minuten)
	Text   string   // eigener Text, bereinigt und gekürzt
}

// liesTeilen liest z (base64url ohne Auffüllung) und ergänzt fehlende Tage wie die Anwendung: ab
// editor.ansicht_heute_ab_stunde der laufende Tag, sonst der Vortag.
func (d *Dienst) liesTeilen(z string) (teilAnsicht, error) {
	var t teilAnsicht
	if len(z) > d.e.TeilenMaxLaenge {
		return t, eingabe("Der Link ist länger als %d Zeichen. Die Ansicht neu teilen, mit kürzerem Text.", d.e.TeilenMaxLaenge)
	}
	roh, err := base64.RawURLEncoding.DecodeString(z)
	if err != nil {
		return t, eingabe("Der Link ist unvollständig. Die Ansicht in der Anwendung neu teilen.")
	}
	var felder map[string]json.RawMessage
	if err := json.Unmarshal(roh, &felder); err != nil {
		return t, eingabe("Der Link enthält keine lesbare Ansicht. Die Ansicht in der Anwendung neu teilen.")
	}
	var text string
	json.Unmarshal(felder["n"], &text)
	// nur geprüfte Felder gehen weiter in die Abfrage und ins Ziel (share_check.go)
	state := cleanShareState(felder)
	t.Filter, t.Von, t.Bis, t.Tol = state.Filter, state.Von, state.Bis, state.Tol
	t.Ziel = shareTarget(state)
	t.Text = bereinigeText(text, d.e.TeilenTextMax)
	zone := mustZone(d.e.Zeitzone)
	if _, err := time.Parse(time.DateOnly, t.Von); err != nil {
		jetzt := d.jetzt().In(zone)
		tag := jetzt.AddDate(0, 0, -1)
		if jetzt.Hour() >= d.e.AnsichtHeuteAbStunde {
			tag = jetzt
		}
		t.Von, t.Bis = tag.Format(time.DateOnly), tag.Format(time.DateOnly)
	}
	if _, err := time.Parse(time.DateOnly, t.Bis); err != nil {
		t.Bis = t.Von
	}
	if t.Tol <= 0 {
		t.Tol = int(d.e.ToleranzVorgabe.D() / time.Minute)
	}
	return t, nil
}

// bereinigeText entfernt Steuerzeichen, fasst Leerraum zusammen und kürzt auf max Zeichen (mit „…“).
func bereinigeText(s string, max int) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if r := []rune(s); len(r) > max {
		if max <= 1 {
			return ""
		}
		s = strings.TrimSpace(string(r[:max-1])) + "…"
	}
	return s
}

// teilKarte ist der Inhalt des Vorschaubilds und der Beschreibung.
type teilKarte struct {
	Ort, Zeitraum, Satz, Text string
	Anteil                    string   // Zahl am Satzanfang („9 von 10“), farbig im Bild
	Wert                      *float64 // Pünktlichkeit in %
	Halte                     uint64   // Halte mit Echtzeit, auf denen der Wert beruht
	Genauer                   string   // Prozent und Toleranz („85,0 % höchstens fünf Minuten nach Fahrplan“)
	Orte                      []Ort    // Punktkarte
	Markiert                  string   // Gemeinde oder Bahnhof der Ansicht
	Frisch                    bool     // der Zeitraum reicht bis heute
}

var zahlwort = []string{"null", "eine", "zwei", "drei", "vier", "fünf", "sechs", "sieben", "acht", "neun", "zehn", "elf", "zwölf"}

func minutenWort(m int) string {
	if m == 1 {
		return "eine Minute"
	}
	if m < len(zahlwort) {
		return zahlwort[m] + " Minuten"
	}
	return fmt.Sprintf("%d Minuten", m)
}

// zeitraumText: „10.10.2026“, „4.–10.10.2026“, „28.09.–4.10.2026“ oder über ein Jahresende mit beiden Jahren.
func zeitraumText(von, bis string) string {
	a, _ := time.Parse(time.DateOnly, von)
	b, _ := time.Parse(time.DateOnly, bis)
	switch {
	case von == bis:
		return b.Format("2.1.2006")
	case a.Year() != b.Year():
		return a.Format("2.1.2006") + "–" + b.Format("2.1.2006")
	case a.Month() == b.Month():
		return a.Format("2.") + "–" + b.Format("2.1.2006")
	}
	return a.Format("2.1.") + "–" + b.Format("2.1.2006")
}

func (d *Dienst) teilKarte(ctx context.Context, t teilAnsicht) (teilKarte, error) {
	k := teilKarte{Zeitraum: zeitraumText(t.Von, t.Bis), Text: t.Text}
	heute := d.jetzt().In(mustZone(d.e.Zeitzone)).Format(time.DateOnly)
	k.Frisch = t.Bis >= heute
	var orte []string
	var rest []Filter
	for _, f := range t.Filter {
		gebiet := slices.Contains(d.e.AnsichtLinienBei, f.Dimension) && !slices.Contains(d.e.TeilenOrtDimensionen, f.Dimension)
		if gebiet && f.Operator == "ist" && len(f.Werte) > 0 {
			orte = append(orte, f.Werte[0]) // ein Gebiet nennt das Bild, die Punktkarte zeigt seine Orte
		}
		if !slices.Contains(d.e.TeilenOrtDimensionen, f.Dimension) {
			rest = append(rest, f)
			continue
		}
		if f.Operator != "ist" || len(f.Werte) == 0 {
			continue
		}
		name := f.Werte[0]
		if f.Dimension == "linie" {
			name = "Linie " + strings.Split(name, " · ")[0]
		}
		orte = append(orte, name)
		if f.Dimension == "gemeinde" || f.Dimension == "bahnhof" {
			k.Markiert = f.Werte[0]
		}
	}
	k.Ort = strings.Join(orte, " · ")
	if k.Ort == "" {
		k.Ort = "ganz Deutschland"
	}
	// Frage und Orte belegen ihre Plätze (editor.gleichzeitig) selbst. In nebeneinander hielte jede Aufgabe schon
	// einen Platz, und Frage, die nicht auf einen Platz wartet, scheiterte, sobald Orte die übrigen belegte (#45).
	var a *Antwort
	var fehlerFrage, fehlerOrte error
	var wg sync.WaitGroup
	wg.Go(func() {
		fehlerFrage = sicher(func() (err error) {
			a, err = d.Frage(ctx, Frage{Kennzahl: "puenktlichkeit", ToleranzMin: t.Tol, Von: t.Von, Bis: t.Bis, Filter: t.Filter})
			return err
		})
	})
	wg.Go(func() {
		fehlerOrte = sicher(func() (err error) {
			k.Orte, err = d.Orte(ctx, Kartenfrage{Von: t.Von, Bis: t.Bis, ToleranzMin: t.Tol, Filter: rest})
			return err
		})
	})
	wg.Wait()
	if err := cmp.Or(fehlerFrage, fehlerOrte); err != nil {
		return k, err
	}
	if a.Gesamt != nil && a.Gesamt.Wert != nil {
		k.Wert, k.Halte = a.Gesamt.Wert, a.Gesamt.MitEchtzeit
	}
	wer := "Halten"
	if len(t.Filter) == 0 {
		wer = "Bussen und Bahnen"
	}
	if k.Wert == nil {
		k.Satz = "Für diese Auswahl liegen im Zeitraum keine Halte mit Echtzeit vor."
	} else {
		k.Anteil = fmt.Sprintf("%d von 10", int(math.Round(*k.Wert/10)))
		k.Satz = fmt.Sprintf("%s waren pünktlich.", wer)
		k.Genauer = fmt.Sprintf("%s %% höchstens %s nach Fahrplan", deutsch(*k.Wert, 1), minutenWort(t.Tol))
	}
	return k, nil
}

// beschreibung: ein Satz für Suchmaschinen und Netzwerke, der eigene Text zuerst, am Ende der Leitsatz
// (editor.seo_motto).
func (k teilKarte) beschreibung(name, motto string) string {
	zahl := k.Satz
	if k.Anteil != "" {
		zahl = fmt.Sprintf("%s %s (%s).", k.Anteil, strings.TrimSuffix(k.Satz, "."), k.Genauer)
	}
	s := fmt.Sprintf("%s, %s: %s %s Jede Fahrt aufgezeichnet von %s.", k.Zeitraum, k.Ort, zahl, motto, name)
	if k.Text != "" {
		s = "„" + k.Text + "“ " + s
	}
	return s
}

// teilSpeicher hält fertige Vorschaubilder (editor.teilen_bilder) bis zu ihrem Ablauf; ist er voll, fallen die
// ältesten zuerst heraus.
type teilSpeicher struct {
	mu    sync.Mutex
	bild  map[string]teilBild
	reihe []string
}

type teilBild struct {
	png  []byte
	fest bool // aus Tagen, die sich nicht mehr ändern
	bis  time.Time
}

func (s *teilSpeicher) hole(z string, jetzt time.Time) (teilBild, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.bild[z]
	return b, ok && jetzt.Before(b.bis)
}

func (s *teilSpeicher) leere() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bild, s.reihe = nil, nil
}

func (s *teilSpeicher) lege(z string, b teilBild, max int) {
	if max <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bild == nil {
		s.bild = map[string]teilBild{}
	}
	if _, da := s.bild[z]; !da {
		s.reihe = append(s.reihe, z)
	}
	s.bild[z] = b
	for len(s.reihe) > max {
		delete(s.bild, s.reihe[0])
		s.reihe = s.reihe[1:]
	}
}

var teilSeite = template.Must(template.New("teilen").Parse(`<!doctype html>
<html lang="de">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Titel}}</title>
<meta name="description" content="{{.Beschreibung}}">
<meta name="robots" content="noindex, follow">
<link rel="canonical" href="{{.Adresse}}">
<meta property="og:type" content="website">
<meta property="og:site_name" content="{{.Name}}">
<meta property="og:locale" content="de_DE">
<meta property="og:title" content="{{.Titel}}">
<meta property="og:description" content="{{.Beschreibung}}">
<meta property="og:url" content="{{.Adresse}}">
<meta property="og:image" content="{{.Bild}}">
<meta property="og:image:type" content="image/png">
<meta property="og:image:width" content="1200">
<meta property="og:image:height" content="630">
<meta property="og:image:alt" content="{{.Beschreibung}}">
<meta name="twitter:card" content="summary_large_image">
<meta name="twitter:title" content="{{.Titel}}">
<meta name="twitter:description" content="{{.Beschreibung}}">
<meta name="twitter:image" content="{{.Bild}}">
<meta http-equiv="refresh" content="0; url={{.Ziel}}">
<script>location.replace({{.Ziel}});</script>
</head>
<body style="font-family: system-ui, sans-serif; margin: 40px">
<h1>{{.Titel}}</h1>
<p>{{.Beschreibung}}</p>
<p><a href="{{.Ziel}}">Weiter zu {{.Name}}</a></p>
</body>
</html>
`))

// teilenRouten: Seite und Vorschaubild eines Teilen-Links, Vorschaubild der Startseite, robots.txt und Sitemap.
func (d *Dienst) teilenRouten(mux *frische.Mux) {
	mux.HandleFunc("GET /teilen/{z}", frische.Stunde, func(w http.ResponseWriter, r *http.Request) {
		z := r.PathValue("z")
		t, err := d.liesTeilen(z)
		if err != nil {
			http.Redirect(w, r, "/", http.StatusFound) // ein kaputter Link führt wenigstens in die Anwendung
			return
		}
		k, err := d.teilKarte(r.Context(), t)
		if err != nil {
			k = teilKarte{Zeitraum: zeitraumText(t.Von, t.Bis), Text: t.Text, Satz: "Pünktlichkeit von Bus und Bahn."}
		}
		titel := strings.Join(slices.DeleteFunc([]string{k.Ort, k.Zeitraum, d.e.AnsichtName}, func(s string) bool { return s == "" }), " · ")
		if k.Anteil != "" {
			titel = fmt.Sprintf("%s: %s %% pünktlich · %s · %s", k.Ort, deutsch(*k.Wert, 1), k.Zeitraum, d.e.AnsichtName)
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		teilSeite.Execute(w, map[string]string{
			"Titel": titel, "Beschreibung": k.beschreibung(d.e.AnsichtName, d.e.SeoMotto), "Name": d.e.AnsichtName,
			"Adresse": d.e.SeoAdresse + "/teilen/" + z, "Bild": d.e.SeoAdresse + "/teilen/" + z + "/vorschau.png",
			"Ziel": t.Ziel,
		})
	})
	// Vorschaubild einer Ortsseite der Oberfläche (/ort/<Name>): die Gemeinde, ohne Halte dort der Bahnhof dieses Namens
	mux.HandleFunc("GET /vorschau/ort/{datei}", frische.NachTag, func(w http.ResponseWriter, r *http.Request) {
		name, ok := strings.CutSuffix(r.PathValue("datei"), ".png")
		if !ok || name == "" {
			http.NotFound(w, r)
			return
		}
		z, err := d.ortZustand(r.Context(), name, r.URL.Query().Get("tag"))
		if err != nil {
			bildFehlt(w)
			return
		}
		d.vorschauHTTP(w, r, z)
	})
	mux.HandleFunc("GET /teilen/{z}/vorschau.png", frische.NachTag, func(w http.ResponseWriter, r *http.Request) {
		d.vorschauHTTP(w, r, r.PathValue("z"))
	})
	// Vorschaubild der Startseite: der Tag, den die Anwendung beim Öffnen zeigt, für ganz Deutschland
	mux.HandleFunc("GET /vorschau.png", frische.NachTag, func(w http.ResponseWriter, r *http.Request) {
		zustand := map[string]any{}
		if tag := r.URL.Query().Get("tag"); istTag(tag) {
			zustand["v"], zustand["b"] = tag, tag
		}
		b, _ := json.Marshal(zustand)
		d.vorschauHTTP(w, r, base64.RawURLEncoding.EncodeToString(b))
	})
	mux.HandleFunc("GET /robots.txt", frische.Stunde, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintf(w, "User-agent: *\nAllow: /\n\nSitemap: %s/sitemap.xml\n", d.e.SeoAdresse)
	})
	mux.HandleFunc("GET /sitemap.xml", frische.Stunde, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		heute := d.jetzt().In(mustZone(d.e.Zeitzone)).Format(time.DateOnly)
		var b strings.Builder
		b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">` + "\n")
		url := func(pfad, haeufig string) {
			fmt.Fprintf(&b, "  <url><loc>%s</loc><lastmod>%s</lastmod><changefreq>%s</changefreq></url>\n",
				template.HTMLEscapeString(d.e.SeoAdresse+pfad), heute, haeufig)
		}
		// Ohne eine einzige Aussage sagt die Seite nur, dass die Tage noch nicht reichen: nichts für Suchmaschinen
		z, err := d.Zusammenhaenge(r.Context())
		ohneAussage := err != nil || len(z.Aussagen) == 0
		for _, pfad := range oberflaeche.OhneNamen {
			if pfad == "/zusammenhaenge" && ohneAussage {
				continue
			}
			url(pfad, "daily")
		}
		for _, name := range d.sitemapOrte(r.Context()) {
			url(oberflaeche.Adresse("ort", name, nil), "daily") // wie der Kanon der Seite
		}
		b.WriteString("</urlset>\n")
		w.Write([]byte(b.String()))
	})
}

func istTag(s string) bool {
	_, err := time.Parse(time.DateOnly, s)
	return err == nil
}

// ortZustand ist der Zustand eines Teilen-Links für einen Ort an einem Tag (leer: der Tag, den die Startseite zeigt):
// die Gemeinde mit diesem Namen, ohne Halte dort der Bahnhof. Ließ sich nicht feststellen, ob es dort Halte gibt, kommt ein Fehler, sonst
// zeigte das Bild den falschen Ort.
func (d *Dienst) ortZustand(ctx context.Context, name, tag string) (string, error) {
	zustand := func(dim string) string {
		z := map[string]any{"f": []Filter{{Dimension: dim, Operator: "ist", Werte: []string{name}}}}
		if istTag(tag) {
			z["v"], z["b"] = tag, tag
		}
		b, _ := json.Marshal(z)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	if t, err := d.liesTeilen(zustand("gemeinde")); err == nil {
		k, err := d.teilKarte(ctx, t)
		if err != nil {
			return "", err
		}
		if k.Anteil != "" {
			return zustand("gemeinde"), nil
		}
	}
	return zustand("bahnhof"), nil
}

// OrtSatz beschreibt einen Ort an einem Tag wie das Teilen-Bild („…, Köln: 93,4 % pünktlich …“); leer ohne Zahlen.
func (d *Dienst) OrtSatz(ctx context.Context, name, tag string) string {
	z, err := d.ortZustand(ctx, name, tag)
	if err != nil {
		return ""
	}
	t, err := d.liesTeilen(z)
	if err != nil {
		return ""
	}
	k, err := d.teilKarte(ctx, t)
	if err != nil || k.Anteil == "" {
		return ""
	}
	return k.beschreibung(d.e.AnsichtName, d.e.SeoMotto)
}

// Kenntnis sagt der Oberfläche, welche Dimensionen und Kennzahlen es gibt (für kanonische Adressen).
func (d *Dienst) Kenntnis() oberflaeche.Kenntnis {
	return oberflaeche.Kenntnis{
		Dimension: func(s string) bool { _, ok := d.v.Dimension(s); return ok },
		Kennzahl:  func(s string) bool { _, ok := d.v.Kennzahl(s); return ok },
	}
}

// sitemapOrte nennt die Gemeinden mit den meisten Halten am Vortag, höchstens editor.sitemap_orte; ohne Daten keine.
func (d *Dienst) sitemapOrte(ctx context.Context) []string {
	if d.e.SitemapOrte <= 0 {
		return nil
	}
	gestern := d.jetzt().In(mustZone(d.e.Zeitzone)).AddDate(0, 0, -1).Format(time.DateOnly)
	orte, err := d.Orte(ctx, Kartenfrage{Von: gestern, Bis: gestern})
	if err != nil {
		return nil
	}
	var namen []string
	for _, o := range orte {
		if o.Name != "" && len(namen) < d.e.SitemapOrte {
			namen = append(namen, o.Name)
		}
	}
	return namen
}

func bildFehlt(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "60")
	http.Error(w, "Die Zahlen für das Vorschaubild ließen sich gerade nicht laden. In einer Minute erneut versuchen.", http.StatusServiceUnavailable)
}

func (d *Dienst) vorschauHTTP(w http.ResponseWriter, r *http.Request, z string) {
	t, err := d.liesTeilen(z)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// ohne eigenen Zeitraum im Link hängt das Bild am Tag, den die Anwendung gerade zeigt
	schluessel := z + "|" + t.Von + "|" + t.Bis
	d.pruefeBeiwerk()
	b, ok := d.teilBilder.hole(schluessel, d.jetzt())
	if !ok {
		k, err := d.teilKarte(r.Context(), t)
		if err != nil {
			bildFehlt(w)
			return
		}
		b.png, err = zeichneTeilbild(k, d.e.AnsichtName, strings.TrimPrefix(strings.TrimPrefix(d.e.SeoAdresse, "https://"), "http://"), d.e.SeoMotto, d.e.AnsichtGutAb, d.e.AnsichtMittelAb)
		if err != nil {
			http.Error(w, "Das Vorschaubild ließ sich nicht zeichnen. Später erneut versuchen.", http.StatusInternalServerError)
			return
		}
		// Bilder abgeschlossener Zeiträume ändern sich nicht mehr; die übrigen gelten bis zum nächsten Bild
		alter := 5 * time.Minute
		if b.fest = d.istFest(t.Von, t.Bis); b.fest {
			alter = time.Hour
		}
		b.bis = d.jetzt().Add(alter)
		d.teilBilder.lege(schluessel, b, d.e.TeilenBilder)
	}
	frische.Tag(w, b.fest)
	w.Header().Set("Content-Type", "image/png")
	w.Write(b.png)
}
