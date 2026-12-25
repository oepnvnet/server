package version

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// deploy/zweit/dienste.txt sagt beim Ausrollen, ob Sammler und Verarbeiter weiterlaufen dürfen. Fehlt dort ein Paket, liefe ein
// Dienst nach einer Änderung mit dem alten Code weiter.
func TestDiensteNennenIhrePakete(t *testing.T) {
	const modul = "github.com/oepnvnet/server/"
	inhalt, err := os.ReadFile(filepath.Join(wurzel(t), "deploy/zweit/dienste.txt"))
	if err != nil {
		t.Fatal(err)
	}
	genannt := map[string]bool{}
	for _, z := range strings.Split(string(inhalt), "\n") {
		if z = strings.TrimSpace(z); z != "" && !strings.HasPrefix(z, "#") {
			genannt[z] = true
			if _, pfad, _ := strings.Cut(z, " "); pfad != "" {
				if _, err := os.Stat(filepath.Join(wurzel(t), pfad)); err != nil {
					t.Errorf("%q gibt es nicht", z)
				}
			}
		}
	}
	// die Pakete, die cmd/fahrtenschreiber/main.go für den Dienst startet
	for dienst, pakete := range map[string][]string{
		"sammler":     {"sammler"},
		"waechter":    {"waechter", "status"},
		"verarbeiter": {"verarbeitung", "umwelt", "zusammenhang", "kalender"},
	} {
		args := []string{"list", "-deps"}
		for _, p := range pakete {
			args = append(args, "./internal/"+p)
		}
		cmd := exec.Command("go", args...)
		cmd.Dir = wurzel(t)
		aus, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range strings.Fields(string(aus)) {
			pfad, eigen := strings.CutPrefix(p, modul)
			if eigen && pfad != "internal/einstellungen" && !genannt[dienst+" "+pfad] {
				t.Errorf("deploy/zweit/dienste.txt: Zeile %q fehlt", dienst+" "+pfad)
			}
		}
	}
}
