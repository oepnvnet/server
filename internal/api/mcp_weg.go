package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/oepnvnet/server/internal/api/mcp"
	"github.com/oepnvnet/server/internal/api/vertrag"
	"github.com/oepnvnet/server/internal/frische"
)

// mcpGeduld: So lange wartet ein Werkzeug auf eine Reise, die noch rechnet. Danach sagt es, dass ein zweiter Aufruf
// weitermacht; KI-Programme brechen einen Aufruf oft nach einer Minute ab.
const mcpGeduld = 45 * time.Second

// mcpLesefrist: So lange darf ein Programm brauchen, um seine Nachricht zu schicken. Sonst hielte, wer sie nie zu Ende
// schickt, Verbindung und Speicher. Variabel für den Test.
var mcpLesefrist = 10 * time.Second

// mcpRouten hängt den MCP-Server unter /mcp an. Seine Werkzeuge stellen dieselben Fragen wie /api/v1, im Namen desselben
// Besuchers und mit denselben Grenzen. Jede Nachricht zählt als eine Frage, auch die Liste der Werkzeuge.
func (a *API) mcpRouten(mux *frische.Mux) {
	nimm := func(w http.ResponseWriter, r *http.Request) {
		b := a.Besucher(r)
		s := &mcp.Server{Geduld: mcpGeduld, Lesefrist: mcpLesefrist,
			Einlass: func() *vertrag.Fehler {
				var f *vertrag.Fehler
				errors.As(a.zahle(r.Context(), b, klasseAlle), &f)
				return f
			},
			Frage: func(ctx context.Context, e *vertrag.Endpunkt, q url.Values) mcp.Ergebnis {
				x := a.beantworte(ctx, b, e, q, func() {}) // die Marke zahlte der Einlass, sie deckt auch das Lesen
				return mcp.Ergebnis{Status: x.Status, Roh: x.Roh, Warten: x.Warten}
			}}
		s.ServeHTTP(w, r)
	}
	// je Methode einzeln: ein Muster ohne Methode stünde im Streit mit den Dateien der Oberfläche (GET /{datei})
	for _, methode := range []string{"POST", "GET", "DELETE", "OPTIONS"} {
		mux.HandleFunc(methode+" /mcp", frische.Nie, nimm)
	}
	text := a.llms()
	mux.HandleFunc("GET /llms.txt", frische.Stunde, func(w http.ResponseWriter, r *http.Request) {
		offen(w)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprint(w, text)
	})
}

// llms beschreibt die Seite für KI-Programme (llmstxt.org): was es gibt und dass die API der Weg zu den Daten ist.
func (a *API) llms() string {
	var b strings.Builder
	fmt.Fprintf(&b, "# oepnv.net\n\n> Wie pünktlich Bus und Bahn in Deutschland fahren: Abfahrten, Verspätungen, Ausfälle und Aufzüge, aufgezeichnet jeden Tag und frei abrufbar.\n\n"+
		"Die Seiten zeichnen ihre Zahlen erst im Browser. Für Daten bitte die API oder den MCP-Server nehmen, beide ohne Anmeldung. %s\n\n"+
		"%s\n\n## Zugänge\n\n", a.GrenzenText(), vertrag.LizenzText(a.adresse+vertrag.Finde("daten").Pfad()))
	fmt.Fprintf(&b, "- [MCP-Server](%s/mcp): Streamable HTTP, nur lesend, mit denselben Fragen als Werkzeugen\n", a.adresse)
	fmt.Fprintf(&b, "- [OpenAPI](%s%s/openapi.json): vollständige Beschreibung der API mit echten Antworten\n", a.adresse, vertrag.Basis)
	fmt.Fprintf(&b, "- [Erklärung für Menschen](%s/api)\n\n## Fragen an die API\n\n", a.adresse)
	for _, e := range vertrag.Endpunkte {
		fmt.Fprintf(&b, "- [%s](%s%s): %s\n", e.Name, a.adresse, e.BeispielPfad(), e.Text)
	}
	return b.String()
}
