package datenbank

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestLeserAnweisungen(t *testing.T) {
	a := LeserAnweisungen("fahrtenschreiber", "editor", "ge'heim", 20*time.Second, 1<<30)
	alle := strings.Join(a, "\n")
	for _, teil := range []string{
		"CREATE SETTINGS PROFILE OR REPLACE editor_profil SETTINGS readonly = 2",
		"max_execution_time = 20 MAX 20",
		"max_memory_usage = 1073741824 MAX 1073741824",
		"CREATE USER IF NOT EXISTS editor",
		`ALTER USER editor IDENTIFIED WITH sha256_password BY 'ge\'heim' SETTINGS PROFILE 'editor_profil'`,
		"GRANT SELECT ON fahrtenschreiber.ankunft TO editor",
		"GRANT SELECT ON fahrtenschreiber.ankunft_lauf TO editor",
		"GRANT SELECT ON fahrtenschreiber.ankunft_linie TO editor",
		"GRANT SELECT ON fahrtenschreiber.ankunft_bahnhof TO editor",
		"GRANT SELECT ON fahrtenschreiber.ankunft_tag TO editor",
		"GRANT SELECT ON fahrtenschreiber.ankunft_drittel TO editor",
	} {
		if !strings.Contains(alle, teil) {
			t.Fatalf("fehlt: %s\n%s", teil, alle)
		}
	}
}

func TestSpaltenAnkunft(t *testing.T) {
	if len(Spalten["ankunft"]) != 37 || Spalten["ankunft"][0] != "tag" || len(Spalten["ankunft_lauf"]) != 6 {
		t.Fatalf("Spalten: %v %v", Spalten["ankunft"], Spalten["ankunft_lauf"])
	}
}

// Der Leser darf jede Tabelle lesen, die die Seiten abfragen; fehlt eine, antwortet die Seite mit einem Fehler.
func TestLeserDarfAlleTabellenDerSeiten(t *testing.T) {
	rechte := strings.Join(LeserAnweisungen("d", "editor", "x", time.Second, 1), "\n") + "\n"
	dateien, err := filepath.Glob("../abfrage/*.go")
	if err != nil || len(dateien) == 0 {
		t.Fatalf("keine Dateien: %v", err)
	}
	dateien = append(dateien, "../zusammenhang/lauf.go")
	muster := regexp.MustCompile(`(?:FROM|JOIN) ([a-z_]+)`)
	gefunden := 0
	for _, d := range dateien {
		if strings.HasSuffix(d, "_test.go") {
			continue
		}
		b, err := os.ReadFile(d)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range muster.FindAllStringSubmatch(string(b), -1) {
			basis := strings.TrimSuffix(strings.TrimSuffix(m[1], "_aktuell"), "_offen")
			if _, ok := Spalten[basis]; !ok || strings.HasSuffix(d, "lauf.go") && basis != "zusammenhang_aussage" {
				continue // kein Tabellenname, oder eine Tabelle, die nur der schreibende Lauf liest
			}
			gefunden++
			if !strings.Contains(rechte, "GRANT SELECT ON d."+m[1]+" TO editor\n") {
				t.Errorf("%s liest %s, der Leser darf es nicht", d, m[1])
			}
		}
	}
	if gefunden < 40 {
		t.Fatalf("nur %d Abfragen gefunden", gefunden)
	}
}
