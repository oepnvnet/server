package datenbank

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"

	"github.com/oepnvnet/server/internal/einstellungen"
)

// leserTabellen darf der Abfrage-Editor lesen; echtzeit_aenderung für die Abdeckung je Quelle (Änderungen je Stunde).
var leserTabellen = []string{"ankunft", "ankunft_lauf", "echtzeit_aenderung", "ankunft_linie", "ankunft_bahnhof", "ankunft_tag", "ankunft_drittel", "iris_meldung",
	"anlage", "anlage_status", "netex_bahnhof", "netex_steig", "iris_plan", "iris_aenderung", "gleis_tag", "gbfs_fahrzeug", "gbfs_station", "gbfs_station_status",
	"gtfs_fahrt", "gtfs_fahrtinhalt", "gtfs_haltestelle", "gtfs_fahrtverlauf", "gtfs_verlaufpunkt", "gtfs_linie", "gtfs_betreiber", "gtfs_version", "nutzung",
	"zusammenhang_aussage"} // Laufwege und Verläufe der Linien auf der Karte (abfrage.planNetz)

var abfrageLeserEinrichten = Benenne("leser_einrichten")

func zitiere(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

// LeserAnweisungen legt Profil und Benutzer für den Abfrage-Editor an: nur lesen (readonly = 2 erlaubt
// das Setzen von Grenzen je Abfrage), Zeit- und Speichergrenze als Höchstwert, nur die Faktentabellen.
func LeserAnweisungen(datenbank, benutzer, passwort string, maxDauer time.Duration, maxSpeicher int64) []string {
	sek := int64(maxDauer.Seconds())
	profil := benutzer + "_profil"
	a := []string{
		fmt.Sprintf("CREATE SETTINGS PROFILE OR REPLACE %s SETTINGS readonly = 2, max_execution_time = %d MAX %d, max_memory_usage = %d MAX %d, max_result_rows = 1000000",
			profil, sek, sek, maxSpeicher, maxSpeicher),
		"CREATE USER IF NOT EXISTS " + benutzer,
		fmt.Sprintf("ALTER USER %s IDENTIFIED WITH sha256_password BY %s SETTINGS PROFILE %s", benutzer, zitiere(passwort), zitiere(profil)),
	}
	tabellen := slices.Clone(leserTabellen)
	for _, t := range faktenTabellen() {
		tabellen = append(tabellen, Offen(t), Aktuell(t)) // solange die zweite eine Sicht ist, liest sie die erste mit den Rechten des Lesers
	}
	for _, t := range tabellen {
		a = append(a, fmt.Sprintf("GRANT SELECT ON %s.%s TO %s", datenbank, t, benutzer))
	}
	return a
}

// RichteLeserEin führt LeserAnweisungen mit dem schreibenden Benutzer aus. Fehlertexte enthalten nie das Kennwort.
func (c *ClickHouse) RichteLeserEin(ctx context.Context, datenbank, benutzer, passwort string, maxDauer time.Duration, maxSpeicher int64) error {
	for i, a := range LeserAnweisungen(datenbank, benutzer, passwort, maxDauer, maxSpeicher) {
		if err := c.conn.Exec(ctx, abfrageLeserEinrichten, a); err != nil {
			text := err.Error()
			if passwort != "" {
				text = strings.ReplaceAll(text, passwort, "***")
			}
			return fmt.Errorf("Der Leser %s für den Abfrage-Editor lässt sich nicht einrichten (Schritt %d): %s. Rechte des ClickHouse-Benutzers prüfen (CLICKHOUSE_DEFAULT_ACCESS_MANAGEMENT).", benutzer, i+1, text)
		}
	}
	return nil
}

// VerbindeLeser öffnet eine Verbindung mit dem nur lesenden Benutzer, ohne Schema anzulegen.
func VerbindeLeser(ctx context.Context, e einstellungen.ClickHouse, benutzer, passwort string) (*ClickHouse, error) {
	o := optionen(e, passwort, e.Datenbank)
	o.Auth.Username = benutzer
	roh, err := clickhouse.Open(o)
	if err == nil {
		err = roh.Ping(ctx)
	}
	if err != nil {
		return nil, fmt.Errorf("Der Leser %s erreicht ClickHouse unter %s nicht: %v. CLICKHOUSE_EDITOR_PASSWORT in .env prüfen.", benutzer, e.Adresse, err)
	}
	return &ClickHouse{conn: verbindung{roh}}, nil
}
