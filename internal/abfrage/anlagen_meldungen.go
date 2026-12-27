package abfrage

import (
	"context"
	"encoding/xml"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/oepnvnet/server/internal/datenbank"
)

// Aufzug-Wächter (V5): Wechsel der Aufzüge und Rolltreppen eines Bahnhofs zwischen „in Betrieb“ und „außer Betrieb“
// in den letzten editor.anlagen_feed_tage Tagen, die jüngsten zuerst (höchstens editor.anlagen_feed_max), als JSON
// für die Seite und als Atom-Feed für Feedreader und ntfy. Anlagen gehören wie im Überblick über den Umkreis
// editor.anlagen_umkreis zum Bahnhof.

// AnlagenMeldung ist ein Wechsel einer Anlage.
type AnlagenMeldung struct {
	Zeit         time.Time `json:"zeit"`
	AnlageID     string    `json:"anlage_id"`
	Typ          string    `json:"typ"`
	Beschreibung string    `json:"beschreibung"`
	Status       string    `json:"status"`            // aus oder an
	DauerH       *float64  `json:"dauer_h,omitempty"` // bei „an“: so lange war die Anlage außer Betrieb
}

// AnlagenMeldungen ist die Antwort für einen Bahnhof.
type AnlagenMeldungen struct {
	Bahnhof   string           `json:"bahnhof"`
	Seit      time.Time        `json:"seit"`
	Anlagen   int              `json:"anlagen"`
	GeradeAus int              `json:"gerade_aus"`
	Meldungen []AnlagenMeldung `json:"meldungen"`
}

var abfrageAnlagenMeldungenAm = datenbank.Benenne("anlagen_meldungen_am")

// AnlagenMeldungenAm liefert die Wechsel am Bahnhof.
func (d *Dienst) AnlagenMeldungenAm(ctx context.Context, bahnhof string) (*AnlagenMeldungen, error) {
	bahnhof = strings.TrimSpace(bahnhof)
	if bahnhof == "" {
		return nil, eingabe("Bahnhof fehlt. Einen Bahnhof aus der Suche wählen, etwa „Köln Hbf“.")
	}
	jetzt := d.jetzt()
	seit := jetzt.Add(-time.Duration(d.e.AnlagenFeedTage) * 24 * time.Hour)
	schluessel := "anlagenmeldungen|" + bahnhof + "|" + jetzt.Truncate(time.Minute).Format(time.RFC3339)
	if m, ok := d.ausSpeicher(schluessel).(*AnlagenMeldungen); ok {
		return m, nil
	}
	if err := d.belegeWartend(ctx); err != nil {
		return nil, err
	}
	defer d.frei()
	lat, lon, err := d.bahnhofLage(ctx, bahnhof, d.ortsTag(seit), d.ortsTag(jetzt))
	if err != nil {
		return nil, err
	}
	stamm, err := d.anlagenStammdaten(ctx, lat, lon, d.e.AnlagenUmkreis)
	if err != nil {
		return nil, err
	}
	m := &AnlagenMeldungen{Bahnhof: bahnhof, Seit: seit, Anlagen: len(stamm), Meldungen: []AnlagenMeldung{}}
	if len(stamm) == 0 {
		return m, nil
	}
	ids := make([]string, 0, len(stamm))
	for id := range stamm {
		ids = append(ids, id)
	}
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageAnlagenMeldungenAm, `WITH s AS (SELECT anlage_id, abgerufen, toInt8(status IN (@ausfall)) AS aus FROM anlage_status
    WHERE quelle IN (@quellen) AND vorhanden = 1 AND anlage_id IN (@ids)),
  w AS (SELECT anlage_id, abgerufen, aus, lagInFrame(aus, 1, toInt8(-1)) OVER (PARTITION BY anlage_id ORDER BY abgerufen ROWS BETWEEN 1 PRECEDING AND CURRENT ROW) AS vorher FROM s)
SELECT anlage_id, toInt64(toUnixTimestamp(abgerufen)), aus, vorher FROM w WHERE aus != vorher ORDER BY abgerufen`,
		clickhouse.Named("ausfall", d.e.AnlagenAusfall), clickhouse.Named("quellen", d.e.AnlagenQuellen), clickhouse.Named("ids", ids))
	if err != nil {
		return nil, uebersetze(err)
	}
	defer rows.Close()
	ausSeit := map[string]int64{}
	zuletzt := map[string]int8{}
	for rows.Next() {
		var id string
		var t int64
		var aus, vorher int8
		if err := rows.Scan(&id, &t, &aus, &vorher); err != nil {
			return nil, uebersetze(err)
		}
		zuletzt[id] = aus
		if aus == 1 {
			ausSeit[id] = t
		}
		if vorher == -1 || t < seit.Unix() {
			continue // erste Meldung einer Anlage ist kein Wechsel; Älteres nur für die Dauer
		}
		a := stamm[id]
		x := AnlagenMeldung{Zeit: time.Unix(t, 0).UTC(), AnlageID: id, Typ: a.Typ, Beschreibung: a.Beschreibung, Status: "aus"}
		if aus == 0 {
			x.Status = "an"
			if s, ok := ausSeit[id]; ok {
				h := math.Round(float64(t-s)/360) / 10
				x.DauerH = &h
			}
		}
		m.Meldungen = append(m.Meldungen, x)
	}
	if err := rows.Err(); err != nil {
		return nil, uebersetze(err)
	}
	for _, aus := range zuletzt {
		if aus == 1 {
			m.GeradeAus++
		}
	}
	slices.Reverse(m.Meldungen)
	m.Meldungen = m.Meldungen[:min(len(m.Meldungen), d.e.AnlagenFeedMax)]
	d.inSpeicher(schluessel, m, d.ortsTag(jetzt), d.ortsTag(jetzt))
	return m, nil
}

// atom ist die Form des Feeds (RFC 4287).
type atomFeed struct {
	XMLName xml.Name    `xml:"http://www.w3.org/2005/Atom feed"`
	Titel   string      `xml:"title"`
	ID      string      `xml:"id"`
	Stand   string      `xml:"updated"`
	Autor   string      `xml:"author>name"`
	Link    []atomLink  `xml:"link"`
	Eintrag []atomEntry `xml:"entry"`
}

type atomLink struct {
	Rel  string `xml:"rel,attr,omitempty"`
	Href string `xml:"href,attr"`
}

type atomEntry struct {
	Titel string   `xml:"title"`
	ID    string   `xml:"id"`
	Stand string   `xml:"updated"`
	Text  string   `xml:"summary"`
	Link  atomLink `xml:"link"`
}

// AnlagenAtom schreibt die Meldungen als Atom-Feed; basis ist die Adresse der Anwendung (https://host), autor ihr Name
// (editor.ansicht_name).
func AnlagenAtom(m *AnlagenMeldungen, basis, autor string, zone *time.Location) ([]byte, error) {
	seite := basis + "/ort/" + url.PathEscape(m.Bahnhof)
	f := atomFeed{Titel: "Aufzüge und Rolltreppen: " + m.Bahnhof, ID: "tag:fahrtenschreiber,2026:anlagen:" + url.PathEscape(m.Bahnhof),
		Stand: time.Now().UTC().Format(time.RFC3339), Autor: autor, Link: []atomLink{{Href: seite}}}
	if len(m.Meldungen) > 0 {
		f.Stand = m.Meldungen[0].Zeit.Format(time.RFC3339)
	}
	for _, x := range m.Meldungen {
		was := "außer Betrieb"
		text := fmt.Sprintf("%s %s ist seit %s Uhr außer Betrieb.", x.Typ, x.Beschreibung, x.Zeit.In(zone).Format("02.01. 15:04"))
		if x.Status == "an" {
			was = "wieder in Betrieb"
			text = fmt.Sprintf("%s %s läuft seit %s Uhr wieder", x.Typ, x.Beschreibung, x.Zeit.In(zone).Format("02.01. 15:04"))
			if x.DauerH != nil {
				text += fmt.Sprintf(", nach %s außer Betrieb", dauerText(*x.DauerH))
			}
			text += "."
		}
		f.Eintrag = append(f.Eintrag, atomEntry{Titel: fmt.Sprintf("%s %s: %s", x.Typ, x.Beschreibung, was),
			ID: fmt.Sprintf("tag:fahrtenschreiber,2026:anlage:%s:%d", url.PathEscape(x.AnlageID), x.Zeit.Unix()), Stand: x.Zeit.Format(time.RFC3339), Text: text, Link: atomLink{Href: seite}})
	}
	b, err := xml.MarshalIndent(f, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), b...), nil
}

// dauerText: „3 h 12 min“, ab zwei Tagen „2,5 Tage“.
func dauerText(h float64) string {
	if h >= 48 {
		return strings.Replace(fmt.Sprintf("%.1f Tagen", h/24), ".", ",", 1)
	}
	m := int(h*60 + 0.5)
	if m < 60 {
		return fmt.Sprintf("%d min", m)
	}
	return fmt.Sprintf("%d h %d min", m/60, m%60)
}
