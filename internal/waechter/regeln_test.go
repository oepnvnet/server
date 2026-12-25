package waechter

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const regeln = "../../deploy/monitoring/prometheus/regeln.yml"

// Die Mail besteht nur aus diesen Texten.
func TestJedeRegelSagtWasZuTunIst(t *testing.T) {
	b, err := os.ReadFile(regeln)
	if err != nil {
		t.Fatal(err)
	}
	stuecke := strings.Split(string(b), "- alert: ")[1:]
	if len(stuecke) < 10 {
		t.Fatalf("nur %d Regeln", len(stuecke))
	}
	for _, s := range stuecke {
		name, _, _ := strings.Cut(s, "\n")
		for _, feld := range []string{`mail: "ja"`, "schwere: ", "betreff: ", "was: ", "tun: "} {
			if !strings.Contains(s, feld) {
				t.Errorf("%s: %s fehlt", name, feld)
			}
		}
	}
}

// TestRegeln wertet die Regeln mit gestellten Messwerten aus, in demselben Prometheus wie im Betrieb (promtool).
func TestRegeln(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("docker fehlt, die Regeln blieben ungeprüft")
		}
		t.Skip("braucht docker")
	}
	compose, err := os.ReadFile("../../deploy/monitoring/compose.yml")
	if err != nil {
		t.Fatal(err)
	}
	bild := regexp.MustCompile(`prom/prometheus:\S+`).FindString(string(compose))
	ordner := t.TempDir()
	os.Chmod(ordner, 0o755)
	for _, q := range []string{regeln, "testdata/regeln_test.yml"} {
		b, err := os.ReadFile(q)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(ordner, filepath.Base(q)), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"check", "rules", "regeln.yml"}, {"test", "rules", "regeln_test.yml"}} {
		aus, err := exec.Command("docker", append([]string{"run", "--rm", "--network", "none", "-v", ordner + ":/r:ro", "-w", "/r", "--entrypoint", "promtool", bild}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("promtool %s:\n%s", strings.Join(args, " "), aus)
		}
	}
}
