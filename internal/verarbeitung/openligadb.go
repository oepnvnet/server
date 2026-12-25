package verarbeitung

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oepnvnet/server/internal/rohspeicher"
	"github.com/oepnvnet/server/internal/umwelt"
)

// OpenLigaDB liest die Spiele einer Liga und Saison: je Spiel ein Ereignis vom Anstoß (UTC) bis zwei Stunden danach
// im Heimstadion des Gastgebers (Tabelle stadien, aus Wikidata). Spiele ohne bekanntes Stadion stehen ohne Ort da.
// wert ist die Zahl der Zuschauer, sobald OpenLigaDB sie nennt (bis 17.12.2026 bei keinem Spiel).
type OpenLigaDB struct {
	umweltBasis
	einmal  sync.Once
	stadien map[string]umwelt.Stadion
	fehler  error
}

func NeuOpenLigaDB() *OpenLigaDB { return &OpenLigaDB{} }

// SpielDauer ist die Zeitspanne eines Spiels ab Anstoß (zwei Halbzeiten, Pause, Nachspielzeit).
const SpielDauer = 2 * time.Hour

func (p *OpenLigaDB) Verarbeite(k Kontext, aus Ausgabe) error {
	d := k.Datensatz
	if d.Art != rohspeicher.ArtAntwort || len(d.Inhalt) == 0 {
		return nil
	}
	p.einmal.Do(func() { p.stadien, p.fehler = umwelt.Stadien() })
	if p.fehler != nil {
		return p.fehler
	}
	type team struct {
		ID       int    `json:"teamId"`
		Name     string `json:"teamName"`
		Wikidata string `json:"wikidataId"`
	}
	var spiele []struct {
		ID         int64  `json:"matchID"`
		AnstossUTC string `json:"matchDateTimeUTC"`
		Liga       string `json:"leagueShortcut"`
		LigaName   string `json:"leagueName"`
		Saison     int    `json:"leagueSeason"`
		Gruppe     struct {
			Name string `json:"groupName"`
		} `json:"group"`
		Heim      team `json:"team1"`
		Gast      team `json:"team2"`
		Zuschauer *int `json:"numberOfViewers"`
		Beendet   bool `json:"matchIsFinished"`
		Ort       *struct {
			Stadt   string `json:"locationCity"`
			Stadion string `json:"locationStadium"`
		} `json:"location"`
	}
	if err := json.Unmarshal(d.Inhalt, &spiele); err != nil {
		return fmt.Errorf("Spiele von OpenLigaDB sind kein JSON wie erwartet: %w", err)
	}
	abgerufen := sekunde(d.Zeit)
	zeiten := p.fenster(abgerufen, 2*365*24*time.Hour) // der Spielplan der nächsten Saison
	for _, s := range spiele {
		anstoss, err := time.Parse(time.RFC3339, s.AnstossUTC)
		if err != nil || s.ID == 0 || !zeiten.passt(anstoss) {
			continue
		}
		daten := map[string]string{"liga": s.Liga, "saison": strconv.Itoa(s.Saison), "spieltag": s.Gruppe.Name,
			"heim": s.Heim.Name, "gast": s.Gast.Name, "heim_wikidata": s.Heim.Wikidata, "beendet": strconv.FormatBool(s.Beendet)}
		var lat, lon *float32
		link := ""
		if st, ok := p.stadien[strings.TrimSpace(s.Heim.Name)]; ok && st.MitOrt {
			lat, lon, link = &st.Lat, &st.Lon, st.Link
			daten["stadion"] = st.Name
		}
		if s.Ort != nil && s.Ort.Stadion != "" {
			daten["ort_openligadb"] = s.Ort.Stadion + ", " + s.Ort.Stadt
		}
		var zuschauer *float32
		if s.Zuschauer != nil && *s.Zuschauer > 0 {
			z := float32(*s.Zuschauer)
			zuschauer = &z
		}
		anstoss = anstoss.UTC()
		if err := aus.Fuege("umwelt_ereignis", k.Quelle, "spiel", strconv.FormatInt(s.ID, 10), s.Heim.Name+" – "+s.Gast.Name, anstoss, anstoss.Add(SpielDauer),
			lat, lon, uint32(0), "", zuschauer, link, daten, abgerufen); err != nil {
			return err
		}
	}
	return nil
}
