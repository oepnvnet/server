package oberflaeche

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Der Kartengrund der Seite /karte (deploy/karte) liegt als PMTiles-Datei auf der VM; der Eingang liefert ihn aus dem
// eingebundenen Ordner, mit Range-Anfragen und ohne encode (komprimierte Antworten auf Range-Anfragen zerlegen die
// Datei falsch). Passen Einbindung und Wurzel nicht zusammen, geht die Anfrage an die Auskunft und MapLibre bekommt 404.
func TestEingangLiefertDenKartengrund(t *testing.T) {
	lies := func(name string) string {
		b, err := os.ReadFile(filepath.Join("..", "..", "deploy", "proxy", name))
		if err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(string(b), "\r\n", "\n")
	}
	caddy := lies("Caddyfile")
	block := regexp.MustCompile(`(?s)\n\(kartengrund\) \{\n(.*?)\n\}\n`).FindStringSubmatch(caddy)
	if block == nil {
		t.Fatal("deploy/proxy/Caddyfile hat keinen Block (kartengrund) { … }.")
	}
	if !strings.Contains(block[1], "file_server") || strings.Contains(block[1], "encode") {
		t.Errorf("(kartengrund) soll Dateien ohne encode ausliefern:\n%s", block[1])
	}
	wurzel := regexp.MustCompile(`root \* (\S+)`).FindStringSubmatch(block[1])
	if wurzel == nil {
		t.Fatal("(kartengrund) nennt kein root.")
	}
	if e := "/daten/oepnv/karte/kartengrund:" + wurzel[1] + "/kartengrund:ro"; !strings.Contains(lies("compose.yml"), e) {
		t.Errorf("deploy/proxy/compose.yml bindet den Kartengrund nicht als %s ein.", e)
	}
	if !strings.Contains(caddy, "import kartengrund\n\t\treverse_proxy oepnv-zweit-auskunft-1:8083") {
		t.Error("Der allgemeine Weg soll den Kartengrund vor der Auskunft ausliefern.")
	}
}
