// oepnv fragt die öffentliche API von oepnv.net auf der Kommandozeile: Abfahrten, Pünktlichkeit, Fahrten, Reisen, Aufzüge.
// Befehle, Angaben und Hilfe entstehen aus der Beschreibung in internal/api/vertrag; kommt dort eine Frage dazu, kennt
// oepnv sie ohne weiteren Code (nur ihre Tabelle steht in tabellen.go).
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/oepnvnet/server/internal/api/mcp"
	"github.com/oepnvnet/server/internal/api/vertrag"
	"github.com/oepnvnet/server/internal/version"
)

const (
	endeFehler  = 1 // die Frage ließ sich nicht beantworten
	endeEingabe = 2 // Befehl oder Angabe falsch
)

func main() {
	ctx, stopp := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stopp()
	os.Exit(lauf(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv))
}

// frist: Eine Frage wartet bis zu einer halben Minute auf einen Platz, und einen alten Tag zu laden dauert bis zu fünf Minuten.
const frist = 6 * time.Minute

// neuerClient folgt Weiterleitungen, aber nie von https auf http: Dort könnte jeder unterwegs die Antwort ändern.
func neuerClient() *http.Client {
	return &http.Client{Timeout: frist, CheckRedirect: func(r *http.Request, davor []*http.Request) error {
		if len(davor) >= 10 {
			return errors.New("zu viele Weiterleitungen")
		}
		if davor[len(davor)-1].URL.Scheme == "https" && r.URL.Scheme != "https" {
			return errors.New("Weiterleitung auf eine Adresse ohne Verschlüsselung")
		}
		return nil
	}}
}

// lauf führt einen Befehl aus und liefert den Endestatus.
func lauf(ctx context.Context, args []string, ein io.Reader, aus, fehler io.Writer, getenv func(string) string) int {
	d := dienst{adresse: strings.TrimSuffix(getenv("OEPNV_ADRESSE"), "/"), client: neuerClient(), melde: fehler}
	if d.adresse == "" {
		d.adresse = vertrag.Seite
	}
	if len(args) == 0 || slices.Contains([]string{"hilfe", "help", "--help", "-h", "--hilfe"}, args[0]) {
		if len(args) > 1 {
			if e := vertrag.Finde(args[1]); e != nil {
				hilfeZu(aus, e)
				return 0
			}
		}
		hilfe(aus)
		return 0
	}
	switch args[0] {
	case "version", "--version", "-v":
		fmt.Fprintln(aus, "oepnv", version.Version)
		return 0
	case "mcp":
		if len(args) > 1 {
			fmt.Fprint(aus, hilfeMCP)
			return map[bool]int{true: 0, false: endeEingabe}[slices.Contains([]string{"--help", "-h", "--hilfe"}, args[1])]
		}
		if err := d.mcp(ctx, ein, aus); err != nil {
			fmt.Fprintln(fehler, err)
			return endeFehler
		}
		return 0
	}
	e := vertrag.Finde(args[0])
	if e == nil {
		fmt.Fprintf(fehler, "Den Befehl „%s“ gibt es nicht. Alle Befehle zeigt: oepnv hilfe\n", args[0])
		return endeEingabe
	}
	b, err := liesAngaben(e, args[1:])
	if err != nil {
		fmt.Fprintln(fehler, err)
		return endeEingabe
	}
	if b.hilfe {
		hilfeZu(aus, e)
		return 0
	}
	if _, f := e.Lies(b.werte); f != nil { // Tippfehler gleich hier melden, ohne Anfrage
		fmt.Fprintln(fehler, f.Fehler, hilfeAlsBefehl(e, f))
		return endeEingabe
	}
	roh, err := d.frage(ctx, e, b.werte)
	if err != nil {
		fmt.Fprintln(fehler, vertrag.Sauber(err.Error()))
		return endeFehler
	}
	if b.json {
		aus.Write(append(vertrag.SauberJSON(roh), '\n'))
		return 0
	}
	if err := drucke(aus, e, roh); err != nil {
		fmt.Fprintln(fehler, "Die Antwort ist nicht lesbar:", err, "Eine neuere Fassung von oepnv holen oder --json verwenden.")
		return endeFehler
	}
	return 0
}

type befehl struct {
	werte       url.Values
	json, hilfe bool
}

// liesAngaben liest „Köln Hbf --zeit 2026-12-15T08:00 --json“: erst die Angaben ohne Namen in der Reihenfolge von
// Endpunkt.Stelle, Namen mit -- oder -, Werte dahinter oder mit =.
func liesAngaben(e *vertrag.Endpunkt, args []string) (befehl, error) {
	b := befehl{werte: url.Values{}}
	stelle := 0
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" || !strings.HasPrefix(a, "-") || len(a) == 1 {
			if a == "--" {
				continue
			}
			if stelle >= len(e.Stelle) {
				return b, fmt.Errorf("„%s“ ist eine Angabe zu viel. Namen mit Leerzeichen in Anführungszeichen setzen: %s", a, beispiel(e))
			}
			b.werte.Add(e.Stelle[stelle], a)
			stelle++
			continue
		}
		name, wert, mitWert := strings.Cut(strings.TrimLeft(a, "-"), "=")
		name = strings.ReplaceAll(name, "-", "_")
		switch name {
		case "json":
			b.json = true
			continue
		case "help", "h", "hilfe":
			b.hilfe = true
			continue
		}
		if !slices.ContainsFunc(e.Parameter, func(p vertrag.Parameter) bool { return p.Name == name }) {
			return b, fmt.Errorf("Die Angabe %s gibt es bei „%s“ nicht. Alle Angaben zeigt: oepnv %s --help", a, e.Name, e.Name)
		}
		if !mitWert {
			if i++; i >= len(args) {
				return b, fmt.Errorf("Nach %s fehlt der Wert. Beispiel: %s", a, beispiel(e))
			}
			wert = args[i]
		}
		b.werte.Add(name, wert)
	}
	return b, nil
}

// hilfeAlsBefehl übersetzt die Hilfe eines Fehlers aus der Welt der Adressen in die der Befehle.
func hilfeAlsBefehl(e *vertrag.Endpunkt, f *vertrag.Fehler) string {
	if strings.Contains(f.Hilfe, vertrag.Basis) {
		return "Beispiel: " + beispiel(e)
	}
	return f.Hilfe
}

func anfuehren(s string) string {
	if strings.ContainsAny(s, " ()&·'") {
		return `"` + s + `"`
	}
	return s
}

// beispiel ist ein Aufruf, der funktioniert.
func beispiel(e *vertrag.Endpunkt) string {
	werte := map[string]string{}
	for i := 0; i+1 < len(e.Beispiel); i += 2 {
		werte[e.Beispiel[i]] = e.Beispiel[i+1]
	}
	s := "oepnv " + e.Name
	for _, n := range e.Stelle { // so lange die Reihe lückenlos ist, ohne Namen
		w, da := werte[n]
		if !da {
			break
		}
		s += " " + anfuehren(w)
		delete(werte, n)
	}
	for _, p := range e.Parameter {
		if w, da := werte[p.Name]; da {
			s += " --" + strings.ReplaceAll(p.Name, "_", "-") + " " + anfuehren(w)
		}
	}
	return s
}

const hilfeMCP = `oepnv mcp ist ein MCP-Server: Ein KI-Programm startet ihn und stellt darüber dieselben Fragen wie die übrigen Befehle.
Er liest nur und spricht über Ein- und Ausgabe, von Hand gibt es hier nichts einzugeben.

In den Einstellungen des KI-Programms eintragen:
  { "mcpServers": { "oepnv": { "command": "oepnv", "args": ["mcp"] } } }

Ohne Programm geht es auch, mit der Adresse ` + vertrag.Seite + `/mcp
`

func hilfe(w io.Writer) {
	fmt.Fprint(w, "oepnv sagt, was an einem Halt fährt und wie pünktlich Bus und Bahn in Deutschland sind.\nDie Daten kommen von "+vertrag.Seite+", ohne Anmeldung.\n\nBefehle:\n")
	for _, e := range vertrag.Endpunkte {
		fmt.Fprintf(w, "  %-15s %s\n", e.Name, e.Frage)
	}
	fmt.Fprintf(w, "  %-15s %s\n", "mcp", "Dieselben Fragen für KI-Programme (MCP-Server)")
	fmt.Fprintf(w, "  %-15s %s\n", "version", "Fassung dieses Programms")
	fmt.Fprint(w, "\nBeispiele:\n")
	for _, e := range vertrag.Endpunkte {
		fmt.Fprintln(w, "  "+beispiel(e))
	}
	fmt.Fprint(w, "\nJeder Befehl kennt --json (Antwort für Programme) und --help (alle Angaben).\nOEPNV_ADRESSE nennt eine andere Instanz als "+vertrag.Seite+".\n\n"+vertrag.LizenzText("oepnv daten")+"\n")
}

func hilfeZu(w io.Writer, e *vertrag.Endpunkt) {
	fmt.Fprintf(w, "%s\n%s\n\nAufruf: oepnv %s", e.Frage, e.Text, e.Name)
	for _, s := range e.Stelle {
		i := slices.IndexFunc(e.Parameter, func(p vertrag.Parameter) bool { return p.Name == s })
		fmt.Fprintf(w, map[bool]string{true: " <%s>", false: " [<%s>]"}[e.Parameter[i].Pflicht], s)
	}
	fmt.Fprint(w, " [Angaben]\n\nAngaben:\n")
	for _, p := range e.Parameter {
		text := p.Text
		if len(p.Werte) > 0 {
			text += ". Möglich: " + strings.Join(p.Werte, ", ")
		}
		if p.Vorgabe != "" && p.Name != "ab_eintrag" {
			text += " (ohne Angabe " + p.Vorgabe + ")"
		}
		fmt.Fprintf(w, "  --%-20s %s\n", strings.ReplaceAll(p.Name, "_", "-"), text)
	}
	fmt.Fprintf(w, "  --%-20s %s\n\nBeispiel:\n  %s\n", "json", "Antwort als JSON, für Programme", beispiel(e))
}

// dienst fragt eine Instanz von oepnv.net.
type dienst struct {
	adresse string
	client  *http.Client
	melde   io.Writer // Fortschritt einer langen Rechnung
}

// einmal stellt die Frage einmal und liefert Status, Antwort und die Sekunden aus Retry-After.
func (d dienst) einmal(ctx context.Context, e *vertrag.Endpunkt, werte url.Values) (mcp.Ergebnis, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.adresse+e.Pfad()+"?"+strings.ReplaceAll(werte.Encode(), "+", "%20"), nil)
	if err != nil {
		return mcp.Ergebnis{}, fmt.Errorf("Die Adresse %q in OEPNV_ADRESSE passt nicht: %w", d.adresse, err)
	}
	req.Header.Set("User-Agent", "oepnv/"+version.Version)
	a, err := d.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return mcp.Ergebnis{}, errors.New("Abgebrochen.")
		}
		return mcp.Ergebnis{}, fmt.Errorf("%s ist nicht erreichbar (%w). Verbindung prüfen und noch einmal versuchen.", d.adresse, errors.Unwrap(err))
	}
	defer a.Body.Close()
	roh, err := io.ReadAll(io.LimitReader(a.Body, 32<<20))
	if err != nil {
		return mcp.Ergebnis{}, fmt.Errorf("Die Antwort brach ab (%w). Noch einmal versuchen.", err)
	}
	warten, _ := strconv.Atoi(a.Header.Get("Retry-After"))
	return mcp.Ergebnis{Status: a.StatusCode, Roh: bytes.TrimSpace(roh), Warten: warten}, nil
}

// frage stellt die Frage und wartet, wenn die Antwort noch rechnet.
func (d dienst) frage(ctx context.Context, e *vertrag.Endpunkt, werte url.Values) ([]byte, error) {
	gemeldet := false
	for {
		x, err := d.einmal(ctx, e, werte)
		if err != nil {
			return nil, err
		}
		switch {
		case x.Status == http.StatusAccepted:
			var r vertrag.Reise
			json.Unmarshal(x.Roh, &r)
			fmt.Fprintf(d.melde, "\rWir fahren die Reise nach: %3.0f %%", 100*r.Anteil)
			gemeldet = true
			select {
			case <-time.After(time.Duration(min(max(x.Warten, 1), 30)) * time.Second):
			case <-ctx.Done():
				return nil, errors.New("Abgebrochen.")
			}
			continue
		case x.Status == http.StatusOK && json.Valid(x.Roh):
			if gemeldet {
				fmt.Fprint(d.melde, "\r                                      \r")
			}
			return x.Roh, nil
		}
		f := &vertrag.Fehler{}
		if json.Unmarshal(x.Roh, f) != nil || f.Fehler == "" {
			return nil, fmt.Errorf("%s antwortet mit Status %d statt mit Daten. In ein paar Minuten noch einmal versuchen.", d.adresse, x.Status)
		}
		return nil, f
	}
}

// mcp stellt dieselben Fragen als Werkzeuge für ein KI-Programm bereit, das oepnv startet und über Ein- und Ausgabe mit ihm
// spricht.
func (d dienst) mcp(ctx context.Context, ein io.Reader, aus io.Writer) error {
	s := &mcp.Server{Geduld: 45 * time.Second, Frage: func(ctx context.Context, e *vertrag.Endpunkt, q url.Values) mcp.Ergebnis {
		x, err := d.einmal(ctx, e, q)
		if err != nil {
			roh, _ := json.Marshal(vertrag.Fehler{Fehler: err.Error(), Art: "intern"})
			return mcp.Ergebnis{Status: http.StatusBadGateway, Roh: roh}
		}
		return x
	}}
	fertig := make(chan error, 1)
	go func() { fertig <- s.Stdio(ctx, ein, aus, 10*time.Second) }()
	select {
	case err := <-fertig:
		return err
	case <-ctx.Done(): // Lesen von der Eingabe lässt sich nicht unterbrechen
		return nil
	}
}
