package rekonstruktion

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/frische"
	"github.com/oepnvnet/server/internal/gattung"
)

// TabellenZahl ist der Umfang einer Tabelle in ClickHouse.
type TabellenZahl struct {
	Name   string `json:"name"`
	Zeilen uint64 `json:"zeilen"`
	Bytes  uint64 `json:"bytes"`
}

// Tageszahl fasst die Faktentabelle eines Betriebstags zusammen.
type Tageszahl struct {
	Tag         string  `json:"tag"`
	Halte       uint64  `json:"halte"`
	MitEchtzeit uint64  `json:"mit_echtzeit"`
	Puenktlich  float64 `json:"puenktlich"` // % der Halte mit Echtzeit bis zur Toleranz
	MittelMin   float64 `json:"mittel_min"`
	Ausfaelle   uint64  `json:"ausfaelle"`
}

// Gattungszahl fasst die Faktentabelle eines Betriebstags je Gattung zusammen. Eine Zeile ohne Gattung
// ist die Summe ihres Bereichs.
type Gattungszahl struct {
	Tag         string   `json:"tag"`
	Bereich     string   `json:"bereich"`
	Gattung     string   `json:"gattung,omitempty"`
	Halte       uint64   `json:"halte"`
	MitEchtzeit uint64   `json:"mit_echtzeit"`
	Puenktlich  *float64 `json:"puenktlich"` // leer ohne Halte mit Echtzeit
	MittelMin   *float64 `json:"mittel_min"`
	Ausfaelle   uint64   `json:"ausfaelle"`
}

// QuellenZahl ist der heutige Umfang einer Echtzeitquelle.
type QuellenZahl struct {
	Quelle               string  `json:"quelle"`
	Aenderungen          uint64  `json:"aenderungen"`
	Fahrten              uint64  `json:"fahrten"`
	AenderungenJeSekunde float64 `json:"aenderungen_je_s"`
}

// Startzahlen sind die Kennzahlen der Startseite.
type Startzahlen struct {
	Stand          time.Time      `json:"stand"`
	AufzeichnungAb time.Time      `json:"aufzeichnung_ab"`
	Tabellen       []TabellenZahl `json:"tabellen"`
	ZeilenGesamt   uint64         `json:"zeilen_gesamt"`
	BytesGesamt    uint64         `json:"bytes_gesamt"`
	// Zuwachs je Sekunde aus den letzten beiden Messungen; die Startseite zählt damit live weiter
	ZeilenJeSekunde float64        `json:"zeilen_je_s"`
	BytesJeSekunde  float64        `json:"bytes_je_s"`
	Tage            []Tageszahl    `json:"tage"`
	Gattungen       []Gattungszahl `json:"gattungen"`
	// Reihenfolge der Anzeige aus auskunft.gattungen
	GattungOrdnung []string          `json:"gattung_ordnung"`
	BereichOrdnung []string          `json:"bereich_ordnung"`
	Echtzeit       []QuellenZahl     `json:"echtzeit"`
	Autobahn       map[string]uint64 `json:"autobahn"`
	Warnungen      int               `json:"warnungen"`
	ToleranzMin    int               `json:"toleranz_min"`
	Fahrplan       struct {
		Version        string `json:"version"`
		Fahrten        int    `json:"fahrten"`
		Halte          int    `json:"halte"`
		OhneSollzeiten int    `json:"ohne_sollzeiten"`
	} `json:"fahrplan"`
	Hinweise []string `json:"hinweise,omitempty"`
}

// Statistikquelle liefert die Zahlen aus ClickHouse (oder eine Fälschung in Tests).
type Statistikquelle interface {
	Statistik(ctx context.Context, tage int, toleranz time.Duration, dienste []string, g gattung.Regeln) (*Startzahlen, error)
}

// alteZahlen sind die Zahlen der Tage vor gestern, gezählt am Tag stand. Sie gelten frische.Hoechstens und nur, bis der Faktenschreiber
// einen Tag zurücksetzt (beiwerk).
type alteZahlen struct {
	stand     Datum
	bis       time.Time
	beiwerk   uint64
	tage      []Tageszahl
	gattungen []Gattungszahl
}

// alteTageszahlen liefert die Zahlen der Tage vor gestern (höchstens eine Stunde alt) und wie viele Tage zurück die
// Statistik selbst zählen muss. Ohne Tageszahlquelle oder bei einem Fehler zählt die Statistik alle Tage.
func (a *Auskunft) alteTageszahlen(ctx context.Context, sq Statistikquelle) (alteZahlen, int) {
	tq, ok := sq.(Tageszahlquelle)
	if !ok || a.e.StartseiteTage < 2 {
		return alteZahlen{}, a.e.StartseiteTage
	}
	heute := DatumAus(a.jetzt().In(a.zone))
	s := &a.start
	s.mu.Lock()
	alt := s.alt
	s.mu.Unlock()
	if beiwerk, jetzt := a.beiwerk.Load(), a.jetzt(); alt.stand != heute || !jetzt.Before(alt.bis) || alt.beiwerk != beiwerk {
		t, g, err := tq.Tageszahlen(ctx, a.e.StartseiteTage, 2, a.e.StartseiteToleranz.D(), a.gattungen)
		if err != nil {
			a.log.Warn("Zahlen der älteren Tage nicht gezählt; die Startseite zählt dann alle Tage", "fehler", err)
			return alteZahlen{}, a.e.StartseiteTage
		}
		alt = alteZahlen{stand: heute, bis: jetzt.Add(frische.Hoechstens), beiwerk: beiwerk, tage: t, gattungen: g}
		s.mu.Lock()
		s.alt = alt
		s.mu.Unlock()
	}
	return alt, 1
}

type startSpeicher struct {
	alt    alteZahlen
	mu     sync.Mutex
	z      *Startzahlen
	bis    time.Time
	laeuft bool
	erste  chan struct{} // geschlossen, sobald die erste Rechnung nach dem Start endet; nil: keine läuft
	fehler error         // warum die erste Rechnung keinen Stand ergab
}

// letzte liefert den letzten Stand, wenn er jünger ist als frische.Hoechstens, sonst nil. Aufruf mit gehaltenem s.mu.
func (s *startSpeicher) letzte(jetzt time.Time) *Startzahlen {
	if s.z == nil || jetzt.Sub(s.z.Stand) >= frische.Hoechstens {
		return nil
	}
	return s.z
}

// Startzahlen liefert die Kennzahlen; neu berechnet höchstens alle auskunft.startseite_takt. Ein veralteter
// Stand wird sofort geliefert und im Hintergrund erneuert, damit Besucher nicht auf die Datenbank warten. Ist er älter als eine Stunde,
// warten sie wie nach dem Start.
func (a *Auskunft) Startzahlen(ctx context.Context) (*Startzahlen, error) {
	s := &a.start
	s.mu.Lock()
	if z := s.letzte(a.jetzt()); z != nil {
		if a.jetzt().After(s.bis) && !s.laeuft {
			s.laeuft = true
			go a.berechneStart(context.WithoutCancel(ctx))
		}
		s.mu.Unlock()
		return z, nil
	}
	// kein Stand: alle Anfragen warten auf dieselbe Rechnung, statt jede selbst zu zählen
	warte := s.erste
	if warte == nil {
		warte = make(chan struct{})
		s.erste = warte
		go func() {
			_, err := a.berechneStart(context.WithoutCancel(ctx))
			s.mu.Lock()
			s.erste, s.fehler = nil, err
			s.mu.Unlock()
			close(warte)
		}()
	}
	s.mu.Unlock()
	select {
	case <-warte:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fehler != nil {
		return nil, s.fehler
	}
	return s.z, nil
}

func (a *Auskunft) berechneStart(ctx context.Context) (z *Startzahlen, err error) {
	s := &a.start
	defer func() { s.mu.Lock(); s.laeuft = false; s.mu.Unlock() }()
	defer a.fange("Rechnen der Startseite", &err) // läuft ohne Anfrage
	z = &Startzahlen{Autobahn: map[string]uint64{}}
	if sq, ok := a.q.(Statistikquelle); ok {
		// Tage vor gestern ändern sich kaum noch: einmal je Stunde zählen, bei jedem Auffrischen nur heute und gestern
		// (vorher alle auskunft.startseite_tage Tage je Minute: 79 Mio. gelesene Zeilen)
		alt, frisch := a.alteTageszahlen(ctx, sq)
		z, err = sq.Statistik(ctx, frisch, a.e.StartseiteToleranz.D(), a.e.BaustellenDienste, a.gattungen)
		if err == nil {
			z.Tage, z.Gattungen = append(z.Tage, alt.tage...), append(z.Gattungen, alt.gattungen...)
		}
		if err != nil {
			a.log.Warn("Zahlen der Startseite nicht berechnet; neuer Versuch beim nächsten Aufruf", "fehler", err)
			s.mu.Lock()
			alt := s.letzte(a.jetzt())
			s.mu.Unlock()
			if alt != nil {
				return alt, nil
			}
			return nil, fmt.Errorf("Die Zahlen der Startseite lassen sich gerade nicht berechnen: %w. Später erneut versuchen.", err)
		}
	} else {
		z.Hinweise = append(z.Hinweise, "Diese Auskunft hat keinen Zugriff auf die Aufzeichnung; es fehlen Tabellen- und Tageszahlen.")
	}
	for _, t := range z.Tabellen {
		z.ZeilenGesamt += t.Zeilen
		z.BytesGesamt += t.Bytes
	}
	z.Stand = a.jetzt().In(a.zone)
	z.AufzeichnungAb = a.aufzeichnungsbeginn(ctx)
	z.ToleranzMin = int(a.e.StartseiteToleranz.D().Minutes())
	z.GattungOrdnung, z.BereichOrdnung = a.gattungen.Gattungen(), a.gattungen.Bereiche()
	a.mu.RLock()
	if p := a.p; p != nil {
		z.Fahrplan.Version, z.Fahrplan.Fahrten, z.Fahrplan.Halte = p.Quelle+" "+p.Version, len(p.Fahrten), len(p.Halte)
		z.Fahrplan.OhneSollzeiten = p.OhneSollzeiten()
	}
	a.mu.RUnlock()
	if a.nina != nil {
		if st, err := a.nina.Stand(ctx, a.jetzt()); err == nil {
			z.Warnungen = st.Anzahl
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if alt := s.z; alt != nil {
		zuwachsRaten(alt, z)
	}
	s.z, s.bis = z, a.jetzt().Add(a.e.StartseiteTakt.D())
	return z, nil
}

// zuwachsRaten berechnet den Zuwachs je Sekunde zwischen zwei Messungen. Schrumpft ein Bestand (etwa nach
// dem Zusammenführen von Teilen in ClickHouse oder an einem neuen Tag), bleibt die Rate 0.
func zuwachsRaten(alt, neu *Startzahlen) {
	dt := neu.Stand.Sub(alt.Stand).Seconds()
	if dt <= 0 {
		return
	}
	rate := func(a, b uint64) float64 {
		if b <= a {
			return 0
		}
		return float64(b-a) / dt
	}
	neu.ZeilenJeSekunde, neu.BytesJeSekunde = rate(alt.ZeilenGesamt, neu.ZeilenGesamt), rate(alt.BytesGesamt, neu.BytesGesamt)
	vorher := map[string]uint64{}
	for _, q := range alt.Echtzeit {
		vorher[q.Quelle] = q.Aenderungen
	}
	for i := range neu.Echtzeit {
		if a, ok := vorher[neu.Echtzeit[i].Quelle]; ok {
			neu.Echtzeit[i].AenderungenJeSekunde = rate(a, neu.Echtzeit[i].Aenderungen)
		}
	}
}

var (
	abfrageStatistikTabellen = datenbank.Benenne("statistik_tabellen")
	abfrageStatistikEchtzeit = datenbank.Benenne("statistik_echtzeit")
	abfrageStatistikAutobahn = datenbank.Benenne("statistik_autobahn")
)

// Statistik zählt Tabellen, Tage der Faktentabelle, heutige Echtzeit je Quelle und aktive Autobahn-Ereignisse.
func (q CHQuelle) Statistik(ctx context.Context, tage int, toleranz time.Duration, dienste []string, g gattung.Regeln) (*Startzahlen, error) {
	z := &Startzahlen{Autobahn: map[string]uint64{}}
	rows, err := q.CH.Zeilen(ctx, abfrageStatistikTabellen, "SELECT table, sum(rows), sum(bytes_on_disk) FROM system.parts WHERE database = currentDatabase() AND active AND NOT endsWith(table, '_aktuell') GROUP BY table ORDER BY sum(rows) DESC")
	if err != nil {
		return nil, fmt.Errorf("Tabellengrößen: %w", err)
	}
	for rows.Next() {
		var t TabellenZahl
		if err := rows.Scan(&t.Name, &t.Zeilen, &t.Bytes); err != nil {
			rows.Close()
			return nil, err
		}
		z.Tabellen = append(z.Tabellen, t)
	}
	rows.Close()

	tz, gattungen, err := q.Tageszahlen(ctx, tage, 0, toleranz, g)
	if err != nil {
		return nil, err
	}
	z.Tage, z.Gattungen = tz, gattungen

	rows, err = q.CH.Zeilen(ctx, abfrageStatistikEchtzeit, "SELECT quelle, count(), uniqExact(trip_id) FROM echtzeit_aenderung WHERE start_datum = today() GROUP BY quelle ORDER BY count() DESC")
	if err != nil {
		return nil, fmt.Errorf("Echtzeit je Quelle: %w", err)
	}
	for rows.Next() {
		var e QuellenZahl
		if err := rows.Scan(&e.Quelle, &e.Aenderungen, &e.Fahrten); err != nil {
			rows.Close()
			return nil, err
		}
		z.Echtzeit = append(z.Echtzeit, e)
	}
	rows.Close()

	rows, err = q.CH.Zeilen(ctx, abfrageStatistikAutobahn, `SELECT dienst, count() FROM (
  SELECT dienst, kennung, argMax(vorhanden, abgerufen) AS v FROM autobahn_ereignis WHERE dienst IN ? GROUP BY dienst, kennung)
WHERE v = 1 GROUP BY dienst`, dienste)
	if err != nil {
		return nil, fmt.Errorf("Autobahn-Ereignisse: %w", err)
	}
	for rows.Next() {
		var d string
		var n uint64
		if err := rows.Scan(&d, &n); err != nil {
			rows.Close()
			return nil, err
		}
		z.Autobahn[d] = n
	}
	rows.Close()
	return z, nil
}

// Tageszahlquelle liefert die Zahlen je Tag und Gattung für die Tage von heute−von bis heute−bis (ClickHouse oder Test).
type Tageszahlquelle interface {
	Tageszahlen(ctx context.Context, von, bis int, toleranz time.Duration, g gattung.Regeln) ([]Tageszahl, []Gattungszahl, error)
}

var (
	abfrageTageszahlen          = datenbank.Benenne("tageszahlen")
	abfrageTageszahlenGattungen = datenbank.Benenne("tageszahlen_gattungen")
)

// Tageszahlen zählt die Faktentabelle je Tag und je Gattung, neueste Tage zuerst.
func (q CHQuelle) Tageszahlen(ctx context.Context, von, bis int, toleranz time.Duration, g gattung.Regeln) (tageszahlen []Tageszahl, gattungen []Gattungszahl, err error) {
	rows, err := q.CH.Zeilen(ctx, abfrageTageszahlen, `SELECT toString(tag), count(), countIf(echtzeit = 1),
  round(100 * countIf(echtzeit = 1 AND status = 'gefahren' AND verspaetung_s <= ?) / greatest(countIf(echtzeit = 1), 1), 1),
  ifNotFinite(round(avgIf(verspaetung_s, echtzeit = 1 AND status = 'gefahren') / 60, 2), 0),
  countIf(status = 'ausgefallen')
FROM ankunft WHERE tag BETWEEN today() - ? AND today() - ? GROUP BY tag ORDER BY tag DESC`, int64(toleranz.Seconds()), von, bis)
	if err != nil {
		return nil, nil, fmt.Errorf("Tageszahlen: %w", err)
	}
	for rows.Next() {
		var t Tageszahl
		if err := rows.Scan(&t.Tag, &t.Halte, &t.MitEchtzeit, &t.Puenktlich, &t.MittelMin, &t.Ausfaelle); err != nil {
			rows.Close()
			return nil, nil, err
		}
		tageszahlen = append(tageszahlen, t)
	}
	rows.Close()

	// Gattungen: erst je Linie zählen, dann die Regeln auf die wenigen Linien anwenden
	rows, err = q.CH.Zeilen(ctx, abfrageTageszahlenGattungen, `SELECT toString(tag), `+g.SQLBereich("linie", "route_type")+` AS bereich, `+g.SQLGattung("linie", "route_type")+` AS gattung,
  sum(h), sum(e), if(sum(e) = 0, NULL, round(100 * sum(p) / sum(e), 1)), if(sum(vn) = 0, NULL, round(sum(vs) / sum(vn) / 60, 2)), sum(a)
FROM (SELECT tag, linie, route_type, count() AS h, countIf(echtzeit = 1) AS e,
    countIf(echtzeit = 1 AND status = 'gefahren' AND verspaetung_s <= ?) AS p,
    sumIf(verspaetung_s, echtzeit = 1 AND status = 'gefahren') AS vs, countIf(echtzeit = 1 AND status = 'gefahren') AS vn,
    countIf(status = 'ausgefallen') AS a
  FROM ankunft WHERE tag BETWEEN today() - ? AND today() - ? GROUP BY tag, linie, route_type)
GROUP BY GROUPING SETS ((tag, bereich, gattung), (tag, bereich)) ORDER BY tag DESC`, int64(toleranz.Seconds()), von, bis)
	if err != nil {
		return nil, nil, fmt.Errorf("Pünktlichkeit je Gattung: %w", err)
	}
	for rows.Next() {
		var t Gattungszahl
		if err := rows.Scan(&t.Tag, &t.Bereich, &t.Gattung, &t.Halte, &t.MitEchtzeit, &t.Puenktlich, &t.MittelMin, &t.Ausfaelle); err != nil {
			rows.Close()
			return nil, nil, err
		}
		gattungen = append(gattungen, t)
	}
	rows.Close()
	return tageszahlen, gattungen, nil
}
