package verarbeitung

import (
	"context"
	"fmt"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
)

// Loescher entfernt Zeilen (ClickHouse).
type Loescher interface {
	Loesche(ctx context.Context, tabelle, bedingung string, werte ...any) error
	SetzeStand(ctx context.Context, quelle string, tag time.Time, datensatz uint64, letzte time.Time) error
}

// kontextTabellen nennt je Format der Kontextquellen die Tabellen, alle mit quelle und abgerufen.
var kontextTabellen = map[string][]string{
	"gbfs":     {"gbfs_fahrzeug", "gbfs_station_status", "gbfs_station", "dokument"},
	"autobahn": {"autobahn_ereignis", "dokument"},
	"dwd-cap":  {"dwd_warnung"},
	"siri-fm":  {"anlage_status"},
	"fasta":    {"anlage_status", "anlage"},
	"netex":    {"netex_bahnhof", "netex_steig"},
	"dokument": {"dokument"},
}

// umweltTabellen nennt je Format der Umweltquellen die Tabellen. Gelöscht wird nach dem Abrufzeitpunkt, wie bei den
// Kontextquellen: der Neuaufbau schreibt die Zeilen aus den Rohdaten dieser Tage neu.
var umweltTabellen = map[string][]string{
	"pegelonline": {"umwelt_ort", "umwelt_punkt"},
	"dwd-klima":   {"umwelt_ort", "umwelt_punkt"},
	"radolan":     {"umwelt_punkt"},
	"warnwetter":  {"umwelt_ereignis"},
	"phaenologie": {"umwelt_ort", "umwelt_ereignis"},
	"openligadb":  {"umwelt_ereignis"},
	"rki":         {"umwelt_ort", "umwelt_punkt", "umwelt_gebiet"},
	"profil":      {"umwelt_profil"},
	"smard":       {"umwelt_gebiet"},
	"pollen":      {"umwelt_ort", "umwelt_punkt"},
	"uvindex":     {"umwelt_ort", "umwelt_punkt"},
	"uba-luft":    {"umwelt_ort", "umwelt_punkt"},
	"bfs-odl":     {"umwelt_ort", "umwelt_punkt"},
}

// Neuaufbau löscht die Zeilen einer Quelle im Zeitraum von bis bis (Tage, einschließlich) und
// setzt ihren Stand auf den Beginn von von. Der Verarbeiter muss dabei gestoppt sein; nach dem
// Start baut er die Zeilen aus den Rohdaten neu auf.
func Neuaufbau(ctx context.Context, e einstellungen.Einstellungen, l Loescher, quelle string, von, bis time.Time) error {
	q, ok := e.Quellen[basis(quelle)]
	if !ok {
		return fmt.Errorf("Quelle %q ist unbekannt. Namen aus der Konfiguration verwenden.", quelle)
	}
	if bis.Before(von) {
		return fmt.Errorf("-bis (%s) liegt vor -von (%s).", bis.Format(time.DateOnly), von.Format(time.DateOnly))
	}
	type schritt struct {
		tabelle, bedingung string
		werte              []any
	}
	zeitraum := []any{von, bis}
	mitQuelle := func(tabelle, spalte string) schritt {
		return schritt{tabelle, "quelle = ? AND toDate(" + spalte + ") BETWEEN ? AND ?", append([]any{quelle}, zeitraum...)}
	}
	schritte := []schritt{mitQuelle("betriebsereignis", "zeit"), mitQuelle("quarantaene", "tag")}
	switch q.Format {
	case "gtfs":
		versionen := "quelle = ? AND version IN (SELECT version FROM gtfs_version WHERE quelle = ? AND toDate(abgerufen) BETWEEN ? AND ?)"
		for _, t := range []string{"gtfs_betreiber", "gtfs_linie", "gtfs_haltestelle", "gtfs_fahrt", "gtfs_kalender", "gtfs_kalender_ausnahme"} {
			schritte = append(schritte, schritt{t, versionen, append([]any{quelle, quelle}, zeitraum...)})
		}
		schritte = append(schritte, mitQuelle("gtfs_version", "abgerufen"),
			// Inhalte, auf die keine Version mehr verweist; der Neuaufbau schreibt fehlende wieder
			schritt{"gtfs_fahrtinhalt", "quelle = ? AND inhalt NOT IN (SELECT inhalt FROM gtfs_fahrt WHERE quelle = ?)", []any{quelle, quelle}})
	case "gtfs-rt":
		for _, t := range []string{"echtzeit_aenderung", "echtzeit_fahrt", "echtzeit_fahrt_aenderung"} {
			schritte = append(schritte, mitQuelle(t, "start_datum"))
		}
		schritte = append(schritte, mitQuelle("meldung", "abgerufen"))
	case "iris":
		for _, t := range []string{"iris_plan", "iris_aenderung"} {
			schritte = append(schritte, schritt{t, "betriebstag BETWEEN ? AND ?", zeitraum})
		}
		schritte = append(schritte, schritt{"iris_meldung", "toDate(abgerufen) BETWEEN ? AND ?", zeitraum})
	default:
		for _, t := range umweltTabellen[q.Format] {
			// Zeilen tragen den Namen der Quelle, auch aus ihrem Nachtrag
			schritte = append(schritte, schritt{t, "quelle = ? AND toDate(abgerufen) BETWEEN ? AND ?", append([]any{basis(quelle)}, zeitraum...)})
		}
		for _, t := range kontextTabellen[q.Format] {
			schritte = append(schritte, mitQuelle(t, "abgerufen"))
		}
	}
	for _, s := range schritte {
		if err := l.Loesche(ctx, s.tabelle, s.bedingung, s.werte...); err != nil {
			return err
		}
	}
	return l.SetzeStand(ctx, quelle, von, 0, time.Time{})
}
