package datenbank

import (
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
