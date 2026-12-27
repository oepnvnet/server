package rekonstruktion

import (
	"cmp"
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/oepnvnet/server/internal/absturz"
	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/frische"
)

// Livezahlen der Sicht „Zahlen“: Zeilen und Größe der Tabellen und die heutigen Änderungen je Echtzeitquelle, ohne die
// teuren Zählungen der Startzahlen (verschiedene Fahrten, Tageszahlen). Die Abfragen sind klein (system.parts und ein
// Zähler je Quelle); der Dienst rechnet sie höchstens alle auskunft.live_takt und leitet die Raten aus den Messungen der
// letzten auskunft.live_fenster ab. So sehen alle Besucher denselben Stand, gleich wie viele zugleich fragen.

// LiveQuelle liefert die Messung: Tabellengrößen und heutige Änderungen je Echtzeitquelle (ClickHouse oder Test).
type LiveQuelle interface {
	Live(ctx context.Context) ([]TabellenZahl, map[string]uint64, error)
}

var (
	abfrageLiveTabellen = datenbank.Benenne("live_tabellen")
	abfrageLiveEchtzeit = datenbank.Benenne("live_echtzeit")
)

// Live misst die Größe der Tabellen und zählt die heutigen Änderungen je Echtzeitquelle.
func (q CHQuelle) Live(ctx context.Context) ([]TabellenZahl, map[string]uint64, error) {
	rows, err := q.CH.Zeilen(ctx, abfrageLiveTabellen, "SELECT table, sum(rows), sum(bytes_on_disk) FROM system.parts WHERE database = currentDatabase() AND active AND NOT endsWith(table, '_aktuell') GROUP BY table ORDER BY sum(rows) DESC")
	if err != nil {
		return nil, nil, fmt.Errorf("Tabellengrößen: %w", err)
	}
	var tabellen []TabellenZahl
	for rows.Next() {
		var t TabellenZahl
		if err := rows.Scan(&t.Name, &t.Zeilen, &t.Bytes); err != nil {
			rows.Close()
			return nil, nil, err
		}
		tabellen = append(tabellen, t)
	}
	rows.Close()
	rows, err = q.CH.Zeilen(ctx, abfrageLiveEchtzeit, "SELECT quelle, count() FROM echtzeit_aenderung WHERE start_datum = today() GROUP BY quelle")
	if err != nil {
		return nil, nil, fmt.Errorf("Echtzeit je Quelle: %w", err)
	}
	defer rows.Close()
	je := map[string]uint64{}
	for rows.Next() {
		var n string
		var c uint64
		if err := rows.Scan(&n, &c); err != nil {
			return nil, nil, err
		}
		je[n] = c
	}
	return tabellen, je, rows.Err()
}

// LiveZahl ist eine Echtzeitquelle in den Livezahlen.
type LiveZahl struct {
	Quelle      string  `json:"quelle"`
	Aenderungen uint64  `json:"aenderungen"`
	JeSekunde   float64 `json:"je_s"`
}

// Livestand ist die Antwort von /start/live.
type Livestand struct {
	Zeit            time.Time      `json:"zeit"`
	Tabellen        []TabellenZahl `json:"tabellen"`
	ZeilenGesamt    uint64         `json:"zeilen_gesamt"`
	BytesGesamt     uint64         `json:"bytes_gesamt"`
	ZeilenJeSekunde float64        `json:"zeilen_je_s"`
	BytesJeSekunde  float64        `json:"bytes_je_s"`
	Echtzeit        []LiveZahl     `json:"echtzeit"`
	FensterS        float64        `json:"fenster_s"` // so lange zurück reicht die Rate
}

type liveProbe struct {
	zeit          time.Time
	zeilen, bytes uint64
	je            map[string]uint64
}

type liveSpeicher struct {
	mu     sync.Mutex
	proben []liveProbe
	stand  *Livestand
	bis    time.Time
	// gefragt: letzte Anfrage eines Besuchers; danach misst der Takt noch auskunft.live_ruhe lang
	gefragt time.Time
	// der Fehler der laufenden Störung steht schon im Log
	gemeldet bool
}

// Live liefert den Stand für einen Besucher; neu gemessen höchstens alle auskunft.live_takt, gleich wie viele fragen.
// Bei einem Fehler gilt der letzte Stand weiter, bis er eine Stunde alt ist.
func (a *Auskunft) Live(ctx context.Context) (*Livestand, error) { return a.liveStand(ctx, true) }

func (a *Auskunft) liveStand(ctx context.Context, besucher bool) (_ *Livestand, err error) {
	defer a.fange("Rechnen der Livezahlen", &err) // auch im Takt, ohne Anfrage
	lq, ok := a.q.(LiveQuelle)
	if !ok {
		return nil, fmt.Errorf("Diese Auskunft hat keinen Zugriff auf die Aufzeichnung; die Livezahlen fehlen.")
	}
	s := &a.live
	s.mu.Lock()
	defer s.mu.Unlock() // eine Messung zugleich: die anderen Anfragen bekommen ihr Ergebnis
	jetzt := a.jetzt()
	if besucher {
		s.gefragt = jetzt
	}
	if s.stand != nil && jetzt.Before(s.bis) {
		return s.stand, nil
	}
	var tabellen []TabellenZahl
	var je map[string]uint64
	if err := absturz.Sicher(a.log, "Messen der Livezahlen", func() (err error) {
		tabellen, je, err = lq.Live(ctx)
		return err
	}); err != nil {
		if s.stand != nil && jetzt.Sub(s.stand.Zeit) < frische.Hoechstens {
			if !s.gemeldet { // einmal je Störung, nicht bei jedem Takt
				a.log.Warn("Livezahlen nicht gemessen; der letzte Stand gilt weiter", "fehler", err)
				s.gemeldet = true
			}
			s.bis = jetzt.Add(a.e.LiveTakt.D())
			return s.stand, nil
		}
		return nil, fmt.Errorf("Die Livezahlen lassen sich gerade nicht messen: %w. Später erneut versuchen.", err)
	}
	s.gemeldet = false
	p := liveProbe{zeit: jetzt, je: je}
	st := &Livestand{Zeit: jetzt.In(a.zone), Tabellen: tabellen}
	for _, t := range tabellen {
		p.zeilen += t.Zeilen
		p.bytes += t.Bytes
	}
	st.ZeilenGesamt, st.BytesGesamt = p.zeilen, p.bytes
	// Messungen im Fenster behalten; die älteste im Fenster ist der Bezug der Rate
	grenze := jetzt.Add(-a.e.LiveFenster.D())
	k := 0
	for k < len(s.proben)-1 && s.proben[k+1].zeit.Before(grenze) {
		k++ // die letzte Messung vor dem Fenster bleibt als Bezug
	}
	s.proben = append(s.proben[k:], p)
	alt := s.proben[0]
	if dt := p.zeit.Sub(alt.zeit).Seconds(); dt > 0 {
		st.FensterS = dt
		rate := func(vorher, nachher uint64) float64 {
			if nachher <= vorher {
				return 0 // ein Bestand schrumpft nach dem Zusammenführen von Teilen oder an einem neuen Tag
			}
			return float64(nachher-vorher) / dt
		}
		st.ZeilenJeSekunde, st.BytesJeSekunde = rate(alt.zeilen, p.zeilen), rate(alt.bytes, p.bytes)
		for q, n := range je {
			st.Echtzeit = append(st.Echtzeit, LiveZahl{Quelle: q, Aenderungen: n, JeSekunde: rate(alt.je[q], n)})
		}
	} else {
		for q, n := range je {
			st.Echtzeit = append(st.Echtzeit, LiveZahl{Quelle: q, Aenderungen: n})
		}
	}
	sortiereLive(st.Echtzeit)
	s.stand, s.bis = st, jetzt.Add(a.e.LiveTakt.D())
	return st, nil
}

// messeLive misst im Takt auskunft.live_takt, solange ein Besucher in den letzten auskunft.live_ruhe gefragt hat: Das
// Fenster der Rate ist dann gefüllt, und jede Anfrage bekommt den Stand dieser Messung. Ohne Besucher misst er nur einmal
// je auskunft.live_fenster, damit die Rate für den nächsten Besucher einen Bezug hat. Bis 17.12.2026 maß er immer im Takt:
// 1.080 Abfragepaare je Stunde rund um die Uhr, 2.057 s ClickHouse in 7 Tagen. Ohne LiveQuelle (Tests) tut er nichts.
func (a *Auskunft) messeLive(ctx context.Context) {
	if _, ok := a.q.(LiveQuelle); !ok || a.e.LiveTakt.D() <= 0 {
		return
	}
	t := time.NewTicker(a.e.LiveTakt.D())
	defer t.Stop()
	for {
		if a.liveFaellig() {
			if _, err := a.liveStand(ctx, false); err != nil && ctx.Err() == nil {
				a.log.Warn("Livezahlen nicht gemessen; neuer Versuch im nächsten Takt", "fehler", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// liveFaellig sagt, ob der Takt jetzt messen soll: solange Besucher fragen, sonst einmal je auskunft.live_fenster.
func (a *Auskunft) liveFaellig() bool {
	s := &a.live
	s.mu.Lock()
	defer s.mu.Unlock()
	jetzt := a.jetzt()
	return s.stand == nil || jetzt.Sub(s.gefragt) <= a.e.LiveRuhe.D() || jetzt.Sub(s.stand.Zeit) >= a.e.LiveFenster.D()
}

// sortiereLive ordnet die Quellen nach Änderungen, bei Gleichstand nach Namen.
func sortiereLive(l []LiveZahl) {
	sort.Slice(l, func(i, j int) bool {
		return cmp.Or(cmp.Compare(l[j].Aenderungen, l[i].Aenderungen), strings.Compare(l[i].Quelle, l[j].Quelle)) < 0
	})
}
