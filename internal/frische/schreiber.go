package frische

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"container/list"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cespare/xxhash/v2"
	"github.com/klauspost/compress/zstd"

	"github.com/oepnvnet/server/internal/zwischenspeicher"
)

// maxPuffer: größere Antworten gehen ohne ETag und ungepackt durch, statt ganz im Speicher zu liegen.
const maxPuffer = 64 << 20

// minPacken: kleinere Antworten bleiben ungepackt (der Kopf von gzip und zstd lohnt sich nicht).
const minPacken = 1 << 10

var speicherGepackt = zwischenspeicher.Neu("gepackt")

// schreiber sammelt die Antwort, bis der Handler fertig ist, und setzt dann Köpfe, ETag, 304 und Packen. Mit einer
// Range-Anfrage, nach Flush oder über maxPuffer reicht er die Antwort ungepackt durch.
type schreiber struct {
	w      http.ResponseWriter
	r      *http.Request
	x      *Mux
	status int
	puffer bytes.Buffer
	durch  bool // Antwort geht durch: Köpfe sind gesendet oder werden beim ersten Schreiben gesendet
	kopf   bool // Köpfe gesendet
	fertig bool // Vorab hat 304 geschrieben

	klasse        Klasse // von Setze; 0: die der Route
	abgeschlossen bool   // von Tag (Klasse NachTag)
	bis           int    // von Bis: so viele Sekunden gilt die Antwort; 0: nach der Klasse
	streng        bool   // von BisStreng: danach darf sie niemand mehr ausliefern
	etag          string // vorab, sobald Fertig die Antwort meldet
	vorab         string // von Vorab
	vorabAb       int64  // Unix-Sekunden: Beginn der Stunde, für die vorab gilt
}

func neuerSchreiber(w http.ResponseWriter, r *http.Request, x *Mux) *schreiber {
	s := &schreiber{w: w, r: r, x: x}
	if r.Header.Get("Range") != "" {
		s.durch = true
	}
	return s
}

func (s *schreiber) Header() http.Header { return s.w.Header() }

func (s *schreiber) Unwrap() http.ResponseWriter { return s.w }

func (s *schreiber) WriteHeader(status int) {
	if s.fertig || s.status != 0 {
		return
	}
	s.status = status
	if status == http.StatusPartialContent || status == http.StatusNotModified || status < 200 {
		s.durch = true
	}
	if s.durch {
		s.sendeKopf()
	}
}

func (s *schreiber) Write(b []byte) (int, error) {
	if s.fertig {
		return len(b), nil
	}
	if s.status == 0 {
		s.WriteHeader(http.StatusOK)
	}
	if s.durch {
		s.sendeKopf()
		return s.w.Write(b)
	}
	if s.puffer.Len()+len(b) > maxPuffer {
		s.gehDurch()
		return s.w.Write(b)
	}
	return s.puffer.Write(b)
}

// Flush sendet, was da ist, und reicht den Rest durch (NDJSON in Abschnitten).
func (s *schreiber) Flush() {
	if s.fertig {
		return
	}
	if s.status == 0 {
		s.WriteHeader(http.StatusOK)
	}
	s.gehDurch()
	if f, ok := s.w.(http.Flusher); ok {
		f.Flush()
	}
}

// gehDurch sendet die Köpfe ohne ETag und den bisherigen Puffer ungepackt; danach geht alles durch.
func (s *schreiber) gehDurch() {
	if s.durch {
		return
	}
	s.durch = true
	s.sendeKopf()
	s.w.Write(s.puffer.Bytes())
	s.puffer = bytes.Buffer{}
}

// klasseJetzt ist die Klasse dieser Antwort: von Setze, sonst die der Route; NachTag wird je nach Tag aufgelöst.
func (s *schreiber) klasseJetzt() Klasse {
	k := s.klasse
	if k == 0 {
		k = cmp.Or(s.x.klassen[s.r.Pattern], Nie)
	}
	if k == NachTag {
		k = Laufend
		if s.abgeschlossen {
			k = Abgeschlossen
		}
	}
	return k
}

// cacheControl setzt Cache-Control nach Status und Klasse: Fehler und Weiterleitungen werden nie gespeichert.
func (s *schreiber) cacheControl(status int) Klasse {
	k := s.klasseJetzt()
	if (status >= 200 && status < 300) || status == http.StatusNotModified {
		cc := s.x.l.cacheControl(k)
		if s.bis > 0 && k != Nie && k != Privat {
			// fester Ablauf (Bis): alle Zwischenspeicher halten die Antwort genau bis zum nächsten Stand
			cc = fmt.Sprintf("public, max-age=%d, stale-while-revalidate=%d", s.bis, min(s.bis, 5))
			if s.streng {
				cc = fmt.Sprintf("public, max-age=%d, must-revalidate", s.bis)
				s.w.Header().Set("X-Accel-Expires", "0")
			}
		}
		s.w.Header().Set("Cache-Control", cc)
	} else {
		s.w.Header().Set("Cache-Control", "no-store")
	}
	return k
}

func (s *schreiber) sendeKopf() {
	if s.kopf {
		return
	}
	s.kopf = true
	status := cmp.Or(s.status, http.StatusOK)
	s.cacheControl(status)
	if s.etag != "" && status == http.StatusOK {
		s.w.Header().Set("ETag", s.etag)
	}
	s.w.WriteHeader(status)
}

// ende schreibt die gesammelte Antwort: ETag, 304 bei passendem If-None-Match, gepackt nach Accept-Encoding.
func (s *schreiber) ende() {
	if s.fertig {
		return
	}
	if s.status == 0 {
		s.status = http.StatusOK
	}
	if s.durch {
		s.sendeKopf()
		return
	}
	s.kopf = true
	h := s.w.Header()
	k := s.cacheControl(s.status)
	body := s.puffer.Bytes()
	if h.Get("Content-Type") == "" && len(body) > 0 {
		h.Set("Content-Type", http.DetectContentType(body))
	}
	ok := s.status == http.StatusOK
	lesend := s.r.Method == http.MethodGet || s.r.Method == http.MethodHead
	etag := s.etag
	if etag == "" && ok && lesend && k != Nie && k != Privat {
		etag = `"` + strconv.FormatUint(xxhash.Sum64(body), 36) + `"`
	}
	packbar := ok && len(body) >= minPacken && h.Get("Content-Encoding") == "" && istText(h.Get("Content-Type"))
	verfahren := ""
	if packbar {
		h.Add("Vary", "Accept-Encoding")
		verfahren = waehleVerfahren(s.r.Header.Get("Accept-Encoding"))
	}
	if etag != "" && ok {
		etag = mitVerfahren(etag, verfahren)
		h.Set("ETag", etag)
		if lesend && passt(s.r.Header.Get("If-None-Match"), etag) {
			h.Del("Content-Type")
			h.Del("Content-Length")
			s.w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	if verfahren != "" {
		body = s.x.gepackt.hole(etag, verfahren, body)
		h.Set("Content-Encoding", verfahren)
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	s.w.WriteHeader(s.status)
	s.w.Write(body)
}

func istText(typ string) bool {
	typ, _, _ = strings.Cut(typ, ";")
	typ = strings.TrimSpace(strings.ToLower(typ))
	if strings.HasPrefix(typ, "text/") {
		return true
	}
	switch typ {
	case "application/json", "application/geo+json", "application/x-ndjson", "application/javascript", "application/xml",
		"application/atom+xml", "application/rss+xml", "application/manifest+json", "image/svg+xml",
		// kein Text, aber die Glyphen der Karte (Abstandsfelder) packen sich auf ein Drittel
		"application/x-protobuf":
		return true
	}
	return false
}

// waehleVerfahren nimmt zstd, wenn der Browser es annimmt, sonst gzip, sonst keines.
func waehleVerfahren(annahme string) string {
	gz, zs := false, false
	for _, teil := range strings.Split(annahme, ",") {
		name, param, _ := strings.Cut(strings.TrimSpace(teil), ";")
		if q, ok := strings.CutPrefix(strings.TrimSpace(param), "q="); ok {
			if v, err := strconv.ParseFloat(q, 64); err == nil && v <= 0 {
				continue
			}
		}
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "zstd":
			zs = true
		case "gzip":
			gz = true
		}
	}
	switch {
	case zs:
		return "zstd"
	case gz:
		return "gzip"
	}
	return ""
}

// mitVerfahren hängt das Verfahren an den ETag: verschiedene Bytes brauchen verschiedene starke ETags.
func mitVerfahren(etag, verfahren string) string {
	switch verfahren {
	case "gzip":
		return strings.TrimSuffix(etag, `"`) + `-gz"`
	case "zstd":
		return strings.TrimSuffix(etag, `"`) + `-zs"`
	}
	return etag
}

// grundform entfernt W/, Anführungszeichen und das Verfahren.
func grundform(etag string) string {
	etag = strings.Trim(strings.TrimPrefix(strings.TrimSpace(etag), "W/"), `"`)
	for _, v := range []string{"-gz", "-zs"} {
		etag = strings.TrimSuffix(etag, v)
	}
	return etag
}

// passt meldet, ob If-None-Match den ETag nennt, gleich in welcher gepackten Form.
func passt(ifNoneMatch, etag string) bool { return passend(ifNoneMatch, etag) != "" }

// passend liefert den Eintrag aus If-None-Match, der etag nennt („*“ nennt jeden); leer: keiner.
func passend(ifNoneMatch, etag string) string {
	if s := strings.TrimSpace(ifNoneMatch); s == "" || s == "*" {
		return s
	}
	g := grundform(etag)
	for _, t := range strings.Split(ifNoneMatch, ",") {
		if grundform(t) == g {
			return strings.TrimSpace(t)
		}
	}
	return ""
}

func finde(w http.ResponseWriter) *schreiber {
	for {
		switch x := w.(type) {
		case *schreiber:
			return x
		case interface{ Unwrap() http.ResponseWriter }:
			w = x.Unwrap()
		default:
			return nil
		}
	}
}

// Tag meldet, ob die Antwort nur abgeschlossene Tage betrifft (Klasse NachTag). Aufruf nach der Rechnung und vor dem ersten Schreiben.
func Tag(w http.ResponseWriter, abgeschlossen bool) {
	if s := finde(w); s != nil {
		s.abgeschlossen, s.etag = abgeschlossen, ""
	}
}

// Fertig ist Tag für eine abgeschlossene Antwort nach Vorab; seit ist der Beginn ihrer ältesten Rechnung. Stammt etwas aus der Stunde
// davor, bekommt sie den ETag aus ihrem Inhalt: Der von Vorab bestätigte sie sonst länger als Hoechstens.
func Fertig(w http.ResponseWriter, seit time.Time) {
	Tag(w, true)
	if s := finde(w); s != nil && seit.Unix() >= s.vorabAb {
		s.etag = s.vorab
	}
}

// Bis lässt die Antwort bis zum Zeitpunkt ende gelten (max-age bis dahin, mindestens 1 s), statt so lange, wie ihre
// Klasse sagt. Für Antworten, die zu festen Zeiten neu entstehen (Stände der Fahrzeugkarte): Browser und Proxy fragen
// dann genau zum nächsten Stand wieder, und alle Besucher teilen die Antwort bis dahin. Vor dem ersten Schreiben aufrufen.
func Bis(w http.ResponseWriter, ende, jetzt time.Time) {
	if s := finde(w); s != nil {
		s.bis = max(1, int(ende.Sub(jetzt).Seconds()))
	}
}

// BisStreng ist Bis für eine Antwort, die nach ende falsch ist: Kein Zwischenspeicher darf sie danach noch ausliefern, auch nicht,
// während er eine neue holt. Bleibt keine ganze Sekunde, speichert sie niemand. Der Eingang (deploy/proxy/cache) speichert sie nie:
// Er liefert abgelaufene Antworten beim Erneuern und bei Fehlern weiter aus, gleich was Cache-Control sagt.
func BisStreng(w http.ResponseWriter, ende, jetzt time.Time) {
	if s := finde(w); s != nil {
		if s.bis, s.streng = int(ende.Sub(jetzt)/time.Second), true; s.bis < 1 {
			s.klasse = Nie
		}
	}
}

// Setze ersetzt die Klasse der Route für diese Antwort, etwa Nie für eine Antwort in Abschnitten.
func Setze(w http.ResponseWriter, k Klasse) {
	if s := finde(w); s != nil {
		s.klasse = k
	}
}

// Vorab nennt den ETag einer Antwort, die sich nicht mehr ändert, aus dem Stand der Daten (version) und der Anfrage, ohne sie zu
// bauen. Kennt der Browser oder der Proxy ihn schon (If-None-Match), schreibt Vorab 304 und liefert true; der Handler endet dann. „*“
// zählt nicht: Ob die Antwort endgültig ist, weiß erst die Rechnung.
// Sonst trägt ihn die Antwort nur, wenn Fertig sie danach meldet: Wer ihn hat, hat also etwas Endgültiges. version muss alles nennen,
// wovon die Antwort außer der Adresse abhängt (Programm, Fahrplan, Regeln). Der ETag wechselt außerdem jede Stunde (Hoechstens), je Frage
// zu einer anderen Zeit, damit nicht alles zugleich neu rechnet.
func Vorab(w http.ResponseWriter, r *http.Request, version string, jetzt time.Time) bool {
	s := finde(w)
	if s == nil {
		return false
	}
	h := xxhash.New()
	h.WriteString(version)
	h.WriteString("\x00" + r.Method + " " + r.URL.Path + "?" + geordneteAbfrage(r.URL.Query()))
	const stunde = int64(Hoechstens / time.Second)
	versatz := int64(h.Sum64() % uint64(stunde))
	s.vorabAb = (jetzt.Unix()+versatz)/stunde*stunde - versatz
	h.WriteString("\x00" + strconv.FormatInt(s.vorabAb, 10))
	s.vorab = `"v` + strconv.FormatUint(h.Sum64(), 36) + `"`
	bekannt := passend(r.Header.Get("If-None-Match"), s.vorab)
	if bekannt == "" || bekannt == "*" || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		return false
	}
	s.abgeschlossen = true
	s.cacheControl(http.StatusNotModified)
	s.w.Header().Set("ETag", bekannt)
	s.w.WriteHeader(http.StatusNotModified)
	s.fertig, s.kopf = true, true
	return true
}

// geordneteAbfrage schreibt die Parameter in fester Reihenfolge.
func geordneteAbfrage(q url.Values) string {
	namen := make([]string, 0, len(q))
	for n := range q {
		namen = append(namen, n)
	}
	slices.Sort(namen)
	var b strings.Builder
	for _, n := range namen {
		for _, v := range q[n] {
			b.WriteString(url.QueryEscape(n) + "=" + url.QueryEscape(v) + "&")
		}
	}
	return b.String()
}

// gepacktSpeicher hält gepackte Antworten mit starkem ETag, begrenzt nach Bytes (die zuletzt genutzten bleiben).
type gepacktSpeicher struct {
	mu     sync.Mutex
	grenze int64
	bytes  int64
	liste  *list.List // vorn die zuletzt genutzten
	nach   map[string]*list.Element
}

type gepacktEintrag struct {
	schluessel string
	daten      []byte
}

func neuerGepacktSpeicher(grenze int64) *gepacktSpeicher {
	return &gepacktSpeicher{grenze: grenze, liste: list.New(), nach: map[string]*list.Element{}}
}

// hole liefert body gepackt mit verfahren, aus dem Speicher, wenn etag schon einmal gepackt wurde.
func (g *gepacktSpeicher) hole(etag, verfahren string, body []byte) []byte {
	if etag == "" || g.grenze <= 0 {
		return packe(verfahren, body)
	}
	g.mu.Lock()
	if e, ok := g.nach[etag]; ok {
		g.liste.MoveToFront(e)
		d := e.Value.(*gepacktEintrag).daten
		g.mu.Unlock()
		speicherGepackt.Zugriff(true)
		return d
	}
	g.mu.Unlock()
	speicherGepackt.Zugriff(false)
	d := packe(verfahren, body)
	if int64(len(d)) > g.grenze/8 { // einzelne große Antworten verdrängen sonst alles
		return d
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := g.nach[etag]; !ok {
		g.nach[etag] = g.liste.PushFront(&gepacktEintrag{etag, d})
		g.bytes += int64(len(d))
	}
	for g.bytes > g.grenze {
		e := g.liste.Back()
		x := e.Value.(*gepacktEintrag)
		g.liste.Remove(e)
		delete(g.nach, x.schluessel)
		g.bytes -= int64(len(x.daten))
	}
	speicherGepackt.Groesse(g.bytes)
	return d
}

var (
	gzipPool = sync.Pool{New: func() any { w, _ := gzip.NewWriterLevel(nil, gzip.DefaultCompression); return w }}
	zstdPool = sync.Pool{New: func() any {
		w, _ := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedDefault), zstd.WithEncoderConcurrency(1), zstd.WithWindowSize(1<<22))
		return w
	}}
)

func packe(verfahren string, body []byte) []byte {
	var b bytes.Buffer
	b.Grow(len(body)/4 + 64)
	switch verfahren {
	case "gzip":
		w := gzipPool.Get().(*gzip.Writer)
		w.Reset(&b)
		w.Write(body)
		w.Close()
		gzipPool.Put(w)
	case "zstd":
		w := zstdPool.Get().(*zstd.Encoder)
		w.Reset(&b)
		w.Write(body)
		w.Close()
		zstdPool.Put(w)
	default:
		return body
	}
	return b.Bytes()
}
