package abfrage

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
)

// Auswertung der Nutzung der öffentlichen Seiten für die Sicht „Zahlen“ (Tabelle nutzung, gefüllt vom Paket nutzung).
// Namen erscheinen erst, wenn mindestens statistik.min_besucher verschiedene Besucher sie nutzten.

// MitStatistik setzt die Einstellungen [statistik] (Zeitraum, Zeilen je Rangliste, Mindestzahl der Besucher).
func (d *Dienst) MitStatistik(s einstellungen.Statistik) { d.statistik = s }

// NutzungZeile ist ein Name einer Rangliste.
type NutzungZeile struct {
	Name     string `json:"name"`
	Anzahl   uint64 `json:"anzahl"`
	Besucher uint64 `json:"besucher"` // Summe der verschiedenen Besucher je Tag
}

// Nutzung ist die Antwort für die Sicht „Zahlen“.
type Nutzung struct {
	Stand    string                    `json:"stand"`
	Von      string                    `json:"von"`
	Bis      string                    `json:"bis"`
	Tage     []string                  `json:"tage"`
	Anzahl   map[string][]uint64       `json:"anzahl"`   // je Art ein Wert je Tag
	Besucher map[string][]uint64       `json:"besucher"` // verschiedene Besucher je Art und Tag
	Listen   map[string][]NutzungZeile `json:"listen"`   // Ranglisten je Art
	Suchen   map[string][]NutzungZeile `json:"suchen"`   // Ranglisten der gewählten Suchtreffer je Dimension
	// Verteilungen: je Art alle Namen mit ihren Zahlen, ohne Grenze und Mindestzahl (statistik.verteilungen), etwa die Stunden des Tages
	Verteilungen map[string][]NutzungZeile `json:"verteilungen"`
	MinBesuch    int                       `json:"min_besucher"`
	Aktiv        bool                      `json:"aktiv"`
}

var (
	abfrageNutzungJeTag     = datenbank.Benenne("nutzung_je_tag")
	abfrageNutzungRangliste = datenbank.Benenne("nutzung_rangliste")
	abfrageNutzungVerteilt  = datenbank.Benenne("nutzung_verteilt")
	abfrageNutzungSuchen    = datenbank.Benenne("nutzung_suchen")
)

// Nutzung liefert die Zahlen der letzten statistik.tage Tage.
func (d *Dienst) Nutzung(ctx context.Context) (*Nutzung, error) {
	st := d.statistik
	jetzt := d.jetzt()
	heute := d.ortsTag(jetzt)
	schluessel := "nutzung|" + jetzt.Truncate(time.Minute).Format(time.RFC3339)
	if n, ok := d.ausSpeicher(schluessel).(*Nutzung); ok {
		return n, nil
	}
	zone := mustZone(d.e.Zeitzone)
	bis, _ := time.ParseInLocation(time.DateOnly, heute, zone)
	von := bis.AddDate(0, 0, -(st.Tage - 1))
	n := &Nutzung{Stand: jetzt.Format(time.RFC3339), Von: von.Format(time.DateOnly), Bis: heute, Anzahl: map[string][]uint64{}, Besucher: map[string][]uint64{},
		Listen: map[string][]NutzungZeile{}, Suchen: map[string][]NutzungZeile{}, Verteilungen: map[string][]NutzungZeile{}, MinBesuch: st.MinBesucher, Aktiv: st.Aktiv, Tage: []string{}}
	index := map[string]int{}
	for t := von; !t.After(bis); t = t.AddDate(0, 0, 1) {
		index[t.Format(time.DateOnly)] = len(n.Tage)
		n.Tage = append(n.Tage, t.Format(time.DateOnly))
	}
	if err := d.belegeWartend(ctx); err != nil {
		return nil, err
	}
	defer d.frei()
	par := []any{clickhouse.Named("ab", n.Von), clickhouse.Named("min", st.MinBesucher), clickhouse.Named("top", st.Top), clickhouse.Named("verteilt", st.Verteilungen)}
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageNutzungJeTag, "SELECT toString(tag), toString(art), sum(anzahl), sum(besucher) FROM nutzung WHERE tag >= toDate(@ab) GROUP BY tag, art", par...)
	if err != nil {
		return nil, uebersetze(err)
	}
	for rows.Next() {
		var tag, art string
		var a, b uint64
		if err := rows.Scan(&tag, &art, &a, &b); err != nil {
			rows.Close()
			return nil, uebersetze(err)
		}
		i, ok := index[tag]
		if !ok {
			continue
		}
		if n.Anzahl[art] == nil {
			n.Anzahl[art], n.Besucher[art] = make([]uint64, len(n.Tage)), make([]uint64, len(n.Tage))
		}
		n.Anzahl[art][i], n.Besucher[art][i] = a, b
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, uebersetze(err)
	}
	// Ranglisten: je Art die Namen mit den meisten verschiedenen Besuchern; Suchtreffer je Dimension in Go geschnitten
	rows, err = d.l.Zeilen(d.grenzen(ctx), abfrageNutzungRangliste, "SELECT toString(art), schluessel, sum(anzahl) AS a, sum(besucher) AS b FROM nutzung WHERE tag >= toDate(@ab) AND schluessel != '' AND art != 'suche' AND art NOT IN (@verteilt)"+
		" GROUP BY art, schluessel HAVING b >= @min ORDER BY art, b DESC, a DESC, schluessel LIMIT @top BY art", par...)
	if err != nil {
		return nil, uebersetze(err)
	}
	for rows.Next() {
		var art string
		var z NutzungZeile
		if err := rows.Scan(&art, &z.Name, &z.Anzahl, &z.Besucher); err != nil {
			rows.Close()
			return nil, uebersetze(err)
		}
		n.Listen[art] = append(n.Listen[art], z)
	}
	rows.Close()
	rows, err = d.l.Zeilen(d.grenzen(ctx), abfrageNutzungVerteilt, "SELECT toString(art), schluessel, sum(anzahl) AS a, sum(besucher) AS b FROM nutzung WHERE tag >= toDate(@ab) AND art IN (@verteilt) AND schluessel != ''"+
		" GROUP BY art, schluessel ORDER BY art, schluessel", par...)
	if err != nil {
		return nil, uebersetze(err)
	}
	for rows.Next() {
		var art string
		var z NutzungZeile
		if err := rows.Scan(&art, &z.Name, &z.Anzahl, &z.Besucher); err != nil {
			rows.Close()
			return nil, uebersetze(err)
		}
		n.Verteilungen[art] = append(n.Verteilungen[art], z)
	}
	rows.Close()
	rows, err = d.l.Zeilen(d.grenzen(ctx), abfrageNutzungSuchen, "SELECT schluessel, sum(anzahl) AS a, sum(besucher) AS b FROM nutzung WHERE tag >= toDate(@ab) AND art = 'suche' AND schluessel != ''"+
		" GROUP BY schluessel HAVING b >= @min ORDER BY b DESC, a DESC, schluessel LIMIT 5000", par...)
	if err != nil {
		return nil, uebersetze(err)
	}
	for rows.Next() {
		var s string
		var z NutzungZeile
		if err := rows.Scan(&s, &z.Anzahl, &z.Besucher); err != nil {
			rows.Close()
			return nil, uebersetze(err)
		}
		dim, name, ok := strings.Cut(s, "|")
		if !ok || name == "" || len(n.Suchen[dim]) >= st.Top {
			continue
		}
		z.Name = name
		n.Suchen[dim] = append(n.Suchen[dim], z)
	}
	rows.Close()
	for _, l := range n.Suchen {
		sort.SliceStable(l, func(i, j int) bool { return l[i].Besucher > l[j].Besucher })
	}
	d.inSpeicher(schluessel, n, heute, heute)
	return n, nil
}
