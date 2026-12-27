package mcp

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oepnvnet/server/internal/absturz"
	"github.com/oepnvnet/server/internal/api/vertrag"
)

// Längere Nachrichten schickt kein Programm, das nur Werkzeuge ruft. Über stdio startet der Mensch das Programm selbst, da
// darf es mehr sein, denn eine zu lange Zeile beendet den Server.
const (
	maxNachricht = 32 << 10
	maxOhneMarke = 4 << 10 // so lang darf sie sein, wenn der Besucher keine Frage mehr frei hat
	maxZeile     = 256 << 10
)

// ServeHTTP nimmt eine Nachricht je POST an und antwortet mit JSON (Streamable HTTP). Einen Ereignisstrom braucht der Server
// nicht: Er meldet nichts von sich aus.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	k := w.Header()
	k.Set("Access-Control-Allow-Origin", "*")
	schreibe := func(status int, roh []byte) {
		k.Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		w.Write(roh)
	}
	// Die Frist gilt, bis die Nachricht gelesen ist, und auch für jede Ablehnung davor: Go liest den Rest einer Nachricht nach
	// der Antwort noch weg und wartete sonst auf ihn. Für die Antwort selbst gilt sie nicht mehr.
	steuer := http.NewResponseController(w)
	if s.Lesefrist > 0 && r.Method == http.MethodPost {
		steuer.SetReadDeadline(time.Now().Add(s.Lesefrist))
	}
	ablehnen := func(status int, f *fehler) {
		k.Set("Connection", "close") // der Rest der Nachricht ist keine neue Anfrage
		schreibe(status, antwort(nil, nil, f))
	}
	// Die Prüfung von Origin schützt Server auf dem eigenen Rechner vor fremden Seiten. Dieser ist öffentlich, kennt keine
	// Anmeldung und liest nur: Jede echte Herkunft gilt, nur unlesbare und „null“ nicht.
	if o := r.Header.Get("Origin"); o != "" {
		if u, err := url.Parse(o); err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
			ablehnen(http.StatusForbidden, &fehler{nummer: keineAnfrage, text: "Origin passt nicht."})
			return
		}
	}
	switch r.Method {
	case http.MethodPost:
	case http.MethodOptions:
		k.Set("Access-Control-Allow-Methods", "POST, OPTIONS")
		k.Set("Access-Control-Allow-Headers", "*")
		k.Set("Access-Control-Max-Age", "86400")
		w.WriteHeader(http.StatusNoContent)
		return
	default:
		k.Set("Allow", "POST, OPTIONS")
		schreibe(http.StatusMethodNotAllowed, antwort(nil, nil, &fehler{nummer: keineAnfrage, text: "Dies ist der MCP-Server von oepnv.net. Er nimmt Nachrichten nur mit POST an. So bindest du ihn ein: https://oepnv.net/api"}))
		return
	}
	// Ohne freie Frage liest der Server nur noch kurze Nachrichten und antwortet mit Status 200 (ohneMarke): Ein 429 beendet in
	// verbreiteten Programmen die Sitzung, und niemand liest, woran es liegt.
	var voll *vertrag.Fehler
	hoechstens := int64(maxNachricht)
	if s.Einlass != nil {
		if voll = s.Einlass(); voll != nil {
			hoechstens = maxOhneMarke
		}
	}
	zuViele := func() {
		k.Set("Access-Control-Expose-Headers", "Retry-After")
		k.Set("Retry-After", strconv.Itoa(voll.Warten))
		ablehnen(voll.Status(), &fehler{nummer: abgewiesen, text: voll.Error()})
	}
	if voll != nil && r.ContentLength > hoechstens {
		zuViele()
		return
	}
	roh, err := io.ReadAll(http.MaxBytesReader(w, r.Body, hoechstens))
	if err != nil {
		var zuGross *http.MaxBytesError
		status := http.StatusBadRequest
		if errors.As(err, &zuGross) {
			if voll != nil {
				zuViele()
				return
			}
			status = http.StatusRequestEntityTooLarge
		} else if errors.Is(err, os.ErrDeadlineExceeded) {
			status = http.StatusRequestTimeout
		}
		ablehnen(status, &fehler{nummer: keineAnfrage, text: "Die Nachricht ist zu lang, kam zu langsam oder brach ab."})
		return
	}
	if s.Lesefrist > 0 {
		steuer.SetReadDeadline(time.Time{})
	}
	n, a, f := lies(roh)
	if f == nil {
		f = pruefeKoepfe(r.Header, n, a)
	}
	if f != nil {
		schreibe(f.status, antwort(n.ID, nil, f))
		return
	}
	if len(n.ID) == 0 { // Mitteilung, etwa notifications/initialized
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if voll != nil {
		if s, f = s.ohneMarke(n, voll); f != nil {
			schreibe(f.status, antwort(n.ID, nil, f))
			return
		}
	}
	wert, f := s.bearbeite(r.Context(), n, a)
	status := http.StatusOK
	if f != nil {
		status = f.status
	}
	schreibe(status, antwort(n.ID, wert, f))
}

// ohneMarke ist der Server für einen Besucher, der keine Frage mehr frei hat. Ein Werkzeug antwortet mit dem Fehler als Ergebnis,
// die Liste der Werkzeuge mit einem Fehler von JSON-RPC. Der Anfang einer Sitzung geht weiter, denn er kostet nichts: Sonst käme
// das Programm nicht so weit, den Grund zu zeigen.
func (s *Server) ohneMarke(n nachricht, voll *vertrag.Fehler) (*Server, *fehler) {
	if n.Methode == "tools/list" {
		return s, &fehler{abgewiesen, voll.Error(), nil, http.StatusOK}
	}
	x := *s
	x.Frage = func(context.Context, *vertrag.Endpunkt, url.Values) Ergebnis {
		return Ergebnis{Status: voll.Status(), Roh: kodiere(voll), Warten: voll.Warten}
	}
	return &x, nil
}

// pruefeKoepfe vergleicht die Kopfzeilen mit der Nachricht, wie es die Spezifikation ab 2026-07-28 verlangt. Ältere Programme
// nennen nur MCP-Protocol-Version oder gar nichts.
func pruefeKoepfe(k http.Header, n nachricht, a angaben) *fehler {
	kopf := k.Get("MCP-Protocol-Version")
	if a.Meta[metaVersion] == nil {
		switch {
		case kopf == jetzige && len(n.ID) > 0:
			return &fehler{falscheAngaben, "In params._meta fehlt " + metaVersion + ".", nil, 400}
		case kopf != "" && kopf != jetzige && !slices.Contains(frueher, kopf):
			return &fehler{fremdeFassung, "Unsupported protocol version", objekt{"supported": unterstuetzt(), "requested": kopf}, 400}
		}
		return nil
	}
	passt := func(name, soll string) *fehler {
		ist := k.Get(name)
		if b, ok := strings.CutPrefix(ist, "=?base64?"); ok && strings.HasSuffix(b, "?=") {
			if roh, err := base64.StdEncoding.DecodeString(strings.TrimSuffix(b, "?=")); err == nil {
				ist = string(roh)
			}
		}
		if ist != soll {
			return &fehler{kopfPasstNicht, "Header mismatch: " + name + " header value '" + ist + "' does not match body value '" + soll + "'", nil, 400}
		}
		return nil
	}
	if f := passt("MCP-Protocol-Version", a.fassung()); f != nil {
		return f
	}
	if f := passt("Mcp-Method", n.Methode); f != nil {
		return f
	}
	if n.Methode == "tools/call" {
		return passt("Mcp-Name", a.Name)
	}
	return nil
}

// Stdio liest Nachrichten Zeile für Zeile aus ein und schreibt Antworten nach aus, mehrere Anfragen nebeneinander, bis ein
// endet. Danach bekommen laufende Anfragen noch auslauf Zeit.
func (s *Server) Stdio(ctx context.Context, ein io.Reader, aus io.Writer, auslauf time.Duration) error {
	ctx, ende := context.WithCancel(ctx)
	defer ende()
	var mu sync.Mutex // schützt aus und laufend
	laufend := map[string]context.CancelFunc{}
	schreibe := func(roh []byte) {
		mu.Lock()
		defer mu.Unlock()
		aus.Write(append(roh, '\n'))
	}
	var wg sync.WaitGroup
	z := bufio.NewScanner(ein)
	z.Buffer(make([]byte, 0, 64<<10), maxZeile)
	for z.Scan() {
		if len(strings.TrimSpace(z.Text())) == 0 {
			continue
		}
		n, a, f := lies([]byte(z.Text()))
		if f != nil {
			schreibe(antwort(n.ID, nil, f))
			continue
		}
		if n.Methode == "notifications/cancelled" {
			var c struct {
				RequestID json.RawMessage `json:"requestId"`
			}
			json.Unmarshal(n.Params, &c)
			mu.Lock()
			if stopp := laufend[string(c.RequestID)]; stopp != nil {
				stopp()
			}
			mu.Unlock()
			continue
		}
		if len(n.ID) == 0 {
			continue
		}
		actx, stopp := context.WithCancel(ctx)
		mu.Lock()
		laufend[string(n.ID)] = stopp
		mu.Unlock()
		wg.Go(func() {
			var wert any
			f := &fehler{internerFehler, "Interner Fehler.", nil, 500}
			absturz.Sicher(slog.Default(), "Anfrage an den MCP-Server", func() error {
				wert, f = s.bearbeite(actx, n, a)
				return nil
			})
			abgebrochen := actx.Err() != nil
			mu.Lock()
			delete(laufend, string(n.ID))
			mu.Unlock()
			stopp()
			if !abgebrochen { // auf eine abgebrochene Anfrage darf keine Antwort kommen
				schreibe(antwort(n.ID, wert, f))
			}
		})
	}
	fertig := make(chan struct{})
	go func() { wg.Wait(); close(fertig) }()
	select {
	case <-fertig:
	case <-time.After(auslauf):
	case <-ctx.Done():
	}
	return z.Err()
}
