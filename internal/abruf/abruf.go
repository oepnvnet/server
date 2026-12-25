// Package abruf holt Antworten per HTTP und ordnet Fehler verständlich ein.
package abruf

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Anfrage ist ein einzelner Abruf. Strom benennt die Reihe gleichartiger Abrufe (für ETag und Abgleich).
type Anfrage struct {
	Strom  string
	URL    string
	Zugang string // "" oder Name eines Zugangs, etwa "db"
	// Unbedingt fragt ohne If-None-Match und If-Modified-Since, etwa wenn eine Übersicht nach
	// einem Neustart noch nicht im Speicher liegt.
	Unbedingt bool
	// MaxGroesse: größte erlaubte Antwort in Byte (quellen.<name>.max_antwort_groesse); 0: abruf.max_antwort_groesse
	MaxGroesse int64
}

type Ergebnis struct {
	Status       int
	Inhalt       []byte
	Meta         map[string]string
	Unveraendert bool
}

type FehlerArt int

const (
	FehlerNetz FehlerArt = iota + 1
	FehlerServer
	FehlerKontingent
	FehlerAbgelehnt
	FehlerAnfrage
	FehlerZuGross
)

type Fehler struct {
	Art             FehlerArt
	Status          int
	WiederholenNach time.Duration
	Meldung         string
	Inhalt          []byte
}

func (f *Fehler) Error() string { return f.Meldung }

// Wiederholbar meldet Fehler, die ein erneuter Versuch beheben kann.
func (f *Fehler) Wiederholbar() bool { return f.Art == FehlerNetz || f.Art == FehlerServer }

const fehlerInhaltMax = 64 << 10

type Client struct {
	http        *http.Client
	nutzeragent string
	maxGroesse  int64
	zugaenge    map[string]http.Header

	mu      sync.Mutex
	zustand map[string]StromZustand
}

func NeuerClient(zeitlimit time.Duration, maxGroesse int64, nutzeragent string, zugaenge map[string]http.Header) *Client {
	return &Client{
		http:        &http.Client{Timeout: zeitlimit},
		nutzeragent: nutzeragent,
		maxGroesse:  maxGroesse,
		zugaenge:    zugaenge,
		zustand:     map[string]StromZustand{},
	}
}

// ZugaengeAusUmgebung baut die Zugänge aus Umgebungsvariablen. Header-Namen gibt die DB-API vor.
func ZugaengeAusUmgebung(getenv func(string) string) map[string]http.Header {
	db := http.Header{}
	db.Set("DB-Client-Id", getenv("DB_CLIENT_ID"))
	db.Set("DB-Api-Key", getenv("DB_API_KEY"))
	return map[string]http.Header{"db": db}
}

func rechner(u string) string {
	if p, err := url.Parse(u); err == nil && p.Host != "" {
		return p.Host
	}
	return u
}

func retryAfter(v string, jetzt time.Time) time.Duration {
	if s, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && s >= 0 {
		return time.Duration(s) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil && t.After(jetzt) {
		return t.Sub(jetzt)
	}
	return 0
}

func (c *Client) Hole(ctx context.Context, a Anfrage) (Ergebnis, error) {
	r := rechner(a.URL)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.URL, nil)
	if err != nil {
		return Ergebnis{}, &Fehler{Art: FehlerAnfrage, Meldung: fmt.Sprintf("Adresse %q ist ungültig: %v. Adresse in den Einstellungen prüfen.", a.URL, err)}
	}
	req.Header.Set("User-Agent", c.nutzeragent)
	if a.Zugang != "" {
		h, ok := c.zugaenge[a.Zugang]
		if !ok {
			return Ergebnis{}, &Fehler{Art: FehlerAnfrage, Meldung: fmt.Sprintf("Zugang %q ist unbekannt. Erlaubt ist \"db\"; zugang der Quelle prüfen.", a.Zugang)}
		}
		for k, v := range h {
			req.Header[k] = v
		}
	}
	c.mu.Lock()
	vorher := c.zustand[a.Strom]
	c.mu.Unlock()
	if vorher.ETag != "" && !a.Unbedingt {
		req.Header.Set("If-None-Match", vorher.ETag)
	}
	if vorher.LastModified != "" && !a.Unbedingt {
		req.Header.Set("If-Modified-Since", vorher.LastModified)
	}

	defer func() {
		c.mu.Lock()
		z := c.zustand[a.Strom]
		z.LetzterVersuch = time.Now().UTC()
		c.zustand[a.Strom] = z
		c.mu.Unlock()
	}()
	resp, err := c.http.Do(req)
	if err != nil {
		return Ergebnis{}, &Fehler{Art: FehlerNetz, Meldung: fmt.Sprintf("%s ist nicht erreichbar: %v. Netzverbindung und Adresse prüfen; der Abruf wird wiederholt.", r, err)}
	}
	defer resp.Body.Close()

	meta := map[string]string{"url": a.URL}
	for _, h := range []string{"ETag", "Last-Modified", "Content-Type", "Date"} {
		if v := resp.Header.Get(h); v != "" {
			meta[strings.ToLower(h)] = v
		}
	}
	fehlerInhalt := func() []byte { b, _ := io.ReadAll(io.LimitReader(resp.Body, fehlerInhaltMax)); return b }

	switch s := resp.StatusCode; {
	case s == http.StatusNotModified:
		c.mu.Lock()
		z := c.zustand[a.Strom]
		z.LetzterErfolg = time.Now().UTC()
		c.zustand[a.Strom] = z
		c.mu.Unlock()
		return Ergebnis{Status: s, Meta: meta, Unveraendert: true}, nil
	case s == http.StatusTooManyRequests:
		return Ergebnis{}, &Fehler{Art: FehlerKontingent, Status: s, WiederholenNach: retryAfter(resp.Header.Get("Retry-After"), time.Now()), Inhalt: fehlerInhalt(),
			Meldung: fmt.Sprintf("%s: Abrufgrenze erreicht (429). Abrufe pausieren; Kontingent beim Anbieter prüfen oder max_pro_minute bzw. budget_pro_tag der Quelle senken.", r)}
	case s == http.StatusUnauthorized || s == http.StatusForbidden:
		return Ergebnis{}, &Fehler{Art: FehlerAbgelehnt, Status: s, Inhalt: fehlerInhalt(),
			Meldung: fmt.Sprintf("%s: Zugang abgelehnt (%d). DB_CLIENT_ID und DB_API_KEY prüfen und ob die API im DB API Marketplace abonniert ist.", r, s)}
	case s >= 500:
		return Ergebnis{}, &Fehler{Art: FehlerServer, Status: s, Inhalt: fehlerInhalt(),
			Meldung: fmt.Sprintf("%s antwortet mit Serverfehler %d. Der Abruf wird wiederholt.", r, s)}
	case s >= 400:
		return Ergebnis{}, &Fehler{Art: FehlerAnfrage, Status: s, Inhalt: fehlerInhalt(),
			Meldung: fmt.Sprintf("%s lehnt die Anfrage ab (%d). Adresse %s in den Einstellungen prüfen.", r, s, a.URL)}
	}

	grenze := c.maxGroesse
	if a.MaxGroesse > 0 {
		grenze = a.MaxGroesse
	}
	zuGross := func(wie string) error {
		return &Fehler{Art: FehlerZuGross, Status: resp.StatusCode,
			Meldung: fmt.Sprintf("Antwort von %s ist %s (Grenze %d Byte). max_antwort_groesse der Quelle (sonst abruf.max_antwort_groesse) erhöhen, falls die Quelle das braucht.", r, wie, grenze)}
	}
	if resp.ContentLength > grenze {
		return Ergebnis{}, zuGross(fmt.Sprintf("%d Byte groß", resp.ContentLength))
	}
	// Puffer vorab passend anlegen: gemeldete Länge, sonst die Größe des letzten Abrufs plus Reserve.
	// So muss er für große Antworten nicht mehrfach verdoppelt und umkopiert werden. Ab der halben Grenze gleich die ganze:
	// Beim Verdoppeln lägen kurz beide Puffer im Speicher, zusammen fast das Dreifache der Grenze.
	vorbelegt := resp.ContentLength
	if vorbelegt <= 0 {
		if vorbelegt = vorher.Groesse + vorher.Groesse/10; vorbelegt > grenze/2 {
			vorbelegt = grenze + 1
		}
	}
	vorbelegt = min(vorbelegt, grenze+1)
	puffer := bytes.NewBuffer(make([]byte, 0, max(vorbelegt, 0)+bytes.MinRead))
	_, err = puffer.ReadFrom(io.LimitReader(resp.Body, grenze+1))
	inhalt := puffer.Bytes()
	if err != nil {
		return Ergebnis{}, &Fehler{Art: FehlerNetz, Status: resp.StatusCode, Meldung: fmt.Sprintf("Antwort von %s brach beim Lesen ab: %v. Der Abruf wird wiederholt.", r, err)}
	}
	if int64(len(inhalt)) > grenze {
		return Ergebnis{}, zuGross("größer als erlaubt")
	}
	c.mu.Lock()
	c.zustand[a.Strom] = StromZustand{
		ETag:          resp.Header.Get("ETag"),
		LastModified:  resp.Header.Get("Last-Modified"),
		Groesse:       int64(len(inhalt)),
		LetzterErfolg: time.Now().UTC(),
		Inhalt:        vorher.Inhalt, // setzt GleicherInhalt beim Speichern
	}
	c.mu.Unlock()
	return Ergebnis{Status: resp.StatusCode, Inhalt: inhalt, Meta: meta}, nil
}
