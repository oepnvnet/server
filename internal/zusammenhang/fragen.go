package zusammenhang

import (
	"strings"
	"time"
)

// Messnetze: So viele Stationen müssen einen Tag gemeldet haben, bevor er zählt (üblich 466, 1.365, 277 und 1.800).
// Solange der Verarbeiter noch nachholt, sind es weniger.
var messnetze = map[string]struct {
	groesse   string
	stationen int
}{
	"dwd_zehn_tu": {"temperatur_c", 300},
	"dwd_zehn_rr": {"niederschlag_mm", 900},
	"dwd_zehn_fx": {"boe_ms", 180},
	"dwd_schnee":  {"schneehoehe_cm", 1200},
}

// Teil zerlegt eine Aussage weiter, etwa nach der Stunde vor und nach dem Anstoß.
type teil struct {
	name string
	wert int
	mit  func(z zeile) bool // welche Halte mit Ereignis dazugehören; die ohne bestimmt ort
	ort  func(ort string) bool
	band func(band uint8) bool
}

// frage ist eine Frage an die Daten: dieselben Orte zur selben Tageszeit an gleichen Tagen, mit und ohne Ereignis.
type frage struct {
	name      string
	fassung   uint32   // bei jeder Änderung an der Abfrage erhöhen, dann rechnen alle Tage neu
	quellen   []string // für die Namensnennung, wie in umwelt_quelle
	vergleich string
	sql       string // ein Tag: ort, art, band, tagart, teil, alle, echt, halte, spaet, stationen
	haupt     teil
	teile     map[string][]teil
	gruppe    func(tag int) int // was beim Ziehen zusammenbleibt
}

// zeile ist eine Zeile aus zusammenhang_tag. Teil 0 sind Halte ohne Ereignis.
type zeile struct {
	ort          string
	band, tagart uint8
	tag          int
	teil         uint8
	z            Zaehler
	stationen    uint16
}

func jederTag(tag int) int { return tag }

// jedeWoche: Ferien dauern Wochen, ihre Tage sind keine einzelnen Beobachtungen. 1970 begann an einem Donnerstag.
func jedeWoche(tag int) int { return (tag + 3) / 7 }

const (
	zaehlwerte = "toUInt32(count()), toUInt32(countIf(echtzeit = 1)), toUInt32(countIf(echtzeit = 1 AND status = 'gefahren')), " +
		"toUInt32(countIf(echtzeit = 1 AND status = 'gefahren' AND verspaetung_s > @tol)), toUInt16(least(uniq(station), 65535))"
	halte = "FROM ankunft WHERE tag = toDate(@tag) AND length(ags) = 8 AND verkehrsmittel IN ('bus', 'stadtbahn', 'sbahn', 'zug') AND tagesart NOT LIKE 'ohne Kalender%'"
	// drei Stunden am Stück; Halte nach Mitternacht gehören zu ihrem Betriebstag
	zeitband = "toUInt8(intDiv(stunde, 3))"
	tagart   = "toUInt8(multiIf(tagesart LIKE 'Samstag%', 3, tagesart LIKE 'Sonntag%' OR tagesart LIKE 'Feiertag%', 4, tagesart LIKE '%Schulferien%', 2, 1))"
	kreis    = "substring(ags, 1, 5)"
)

// wetterJeStunde liefert je Gemeinde und Stunde Temperatur (Mittel), Niederschlag (Summe) und stärkste Böe der nächsten
// Stationen. Doppelte Werte aus Nachtrag und laufendem Abruf zählen einmal.
const wetterJeStunde = `(SELECT ags, stunde_utc, anyIf(w, quelle = 'dwd_zehn_tu') AS grad, anyIf(w, quelle = 'dwd_zehn_rr') AS regen, anyIf(w, quelle = 'dwd_zehn_fx') AS boe
  FROM (SELECT b.ags AS ags, p.quelle AS quelle, p.stunde_utc AS stunde_utc, p.w AS w
    FROM (SELECT quelle, ort, toStartOfHour(zeit) AS stunde_utc, multiIf(quelle = 'dwd_zehn_tu', avg(v), quelle = 'dwd_zehn_rr', sum(v), max(v)) AS w
      FROM (SELECT quelle, ort, zeit, any(wert) AS v FROM umwelt_punkt
        WHERE (quelle, groesse) IN (('dwd_zehn_tu', 'temperatur_c'), ('dwd_zehn_rr', 'niederschlag_mm'), ('dwd_zehn_fx', 'boe_ms'))
          AND zeit >= toDateTime(toDate(@tag), 'UTC') - INTERVAL 3 HOUR AND zeit < toDateTime(toDate(@tag), 'UTC') + INTERVAL 32 HOUR
        GROUP BY quelle, ort, zeit)
      GROUP BY quelle, ort, stunde_utc HAVING count() >= 5) AS p
    INNER JOIN (SELECT quelle, ags, ort FROM umwelt_bezug FINAL) AS b ON b.quelle = p.quelle AND b.ort = p.ort)
  GROUP BY ags, stunde_utc HAVING uniqExact(quelle) = 3)`

// wetterSQL: teil sagt aus grad, regen und boe, ob das Ereignis da war (0 nein, ab 1 ja, 255 zählt nicht), neben trennt
// Schichten nach anderem Wetter.
func wetterSQL(teil, neben string) string {
	return "SELECT ort, art, band, tagart, teil, " + zaehlwerte + " FROM (SELECT " + kreis + " AS ort, toString(verkehrsmittel) AS art, toUInt8(" + zeitband + " + " + neben +
		") AS band, " + tagart + " AS tagart, toUInt8(" + teil + ") AS teil, echtzeit, status, verspaetung_s, station FROM (SELECT * " + halte + ") AS a INNER JOIN " + wetterJeStunde +
		" AS w ON w.ags = a.ags AND w.stunde_utc = toStartOfHour(a.soll_an) WHERE teil != 255) GROUP BY ort, art, band, tagart, teil"
}

const nebenRegen = "10 * multiIf(regen = 0, 0, regen < 1, 1, 2)"

// Tage um Weihnachten sind weder normale Schultage noch normale Ferientage.
const ohneWeihnachten = " AND (toMonth(tag), toDayOfMonth(tag)) NOT IN ((12, 24), (12, 25), (12, 26), (12, 27), (12, 28), (12, 29), (12, 30), (12, 31), (1, 1))"

func abTeil(n uint8) func(zeile) bool { return func(z zeile) bool { return z.teil >= n } }

func genauTeil(n uint8) func(zeile) bool { return func(z zeile) bool { return z.teil == n } }

// spielOrt: Ort ist „Stadion/Entfernung in vollen Kilometern“.
func spielOrt(von, bis int) func(string) bool {
	return func(ort string) bool {
		i := strings.LastIndexByte(ort, '/')
		if i < 0 || i+2 != len(ort) {
			return false
		}
		km := int(ort[i+1] - '0')
		return km >= von && km < bis
	}
}

// Stunden vor und nach dem Anstoß; gespeichert als Stunde + stundeNull.
const (
	ersteStunde, letzteStunde = -4, 5
	stundeNull                = 10
	spielVon, spielBis        = -2, 4 // zählt als „rund ums Spiel“
	spielUmkreis              = 3     // km
)

func rundUmsSpiel(z zeile) bool {
	h := int(z.teil) - stundeNull
	return h >= spielVon && h <= spielBis
}

func fragen() []frage {
	regen := frage{name: "regen", fassung: 1, quellen: []string{"dwd_zehn_rr", "dwd_zehn_fx", "dwd_zehn_tu"}, gruppe: jederTag,
		vergleich: "derselbe Kreis, dieselbe Tageszeit und dieselbe Art von Tag ohne Regen",
		// Stufen in mm je Stunde; Sturm und Frost bleiben weg, damit nicht sie den Unterschied machen
		sql:   wetterSQL("multiIf(boe >= 17.2 OR grad < 0, 255, regen = 0, 0, regen < 0.5, 1, regen < 1, 2, regen < 2, 3, regen < 4, 4, 5)", "0"),
		haupt: teil{mit: abTeil(3)}}
	regen.teile = map[string][]teil{"staerke": nil}
	for i, n := range []string{"bis 0,5 mm", "0,5 bis 1 mm", "1 bis 2 mm", "2 bis 4 mm", "ab 4 mm"} {
		regen.teile["staerke"] = append(regen.teile["staerke"], teil{name: n, wert: i + 1, mit: genauTeil(uint8(i + 1))})
	}

	spiel := frage{name: "spiel", fassung: 1, quellen: []string{"openligadb"}, gruppe: jederTag,
		vergleich: "dieselben Haltestellen zur selben Stunde an gleichen Wochentagen ohne Heimspiel",
		sql: `WITH stadien AS (SELECT daten['stadion'] AS stadion, any(toFloat64(lat)) AS slat, any(toFloat64(lon)) AS slon FROM umwelt_ereignis FINAL
    WHERE quelle = 'openligadb' AND art = 'spiel' AND lat IS NOT NULL AND daten['stadion'] != '' AND abs(dateDiff('day', beginn, toDateTime(toDate(@tag), 'UTC'))) < 200 GROUP BY stadion),
  heute AS (SELECT daten['stadion'] AS stadion, min(toStartOfHour(beginn)) AS anstoss FROM umwelt_ereignis FINAL
    WHERE quelle = 'openligadb' AND art = 'spiel' AND toDate(beginn, 'Europe/Berlin') = toDate(@tag) GROUP BY stadion),
  orte AS (SELECT DISTINCT lat, lon ` + halte + `),
  nah AS (SELECT o.lat AS lat, o.lon AS lon, s.stadion AS stadion, geoDistance(o.lon, o.lat, s.slon, s.slat) AS meter FROM orte AS o CROSS JOIN stadien AS s
    WHERE abs(o.lat - s.slat) < 0.08 AND abs(o.lon - s.slon) < 0.13 AND meter < 8000)
SELECT ort, art, band, tagart, teil, ` + zaehlwerte + ` FROM (
  SELECT concat(n.stadion, '/', toString(intDiv(toUInt32(n.meter), 1000))) AS ort, toString(a.verkehrsmittel) AS art, a.stunde AS band, ` + tagart + ` AS tagart,
    dateDiff('hour', h.anstoss, toStartOfHour(a.soll_an)) AS rel,
    toUInt8(multiIf(h.stadion = '', 0, rel BETWEEN -4 AND 5, rel + 10, 255)) AS teil, a.echtzeit AS echtzeit, a.status AS status, a.verspaetung_s AS verspaetung_s, a.station AS station
  FROM (SELECT * ` + halte + `) AS a INNER JOIN nah AS n ON n.lat = a.lat AND n.lon = a.lon LEFT JOIN heute AS h ON h.stadion = n.stadion
  WHERE teil != 255) GROUP BY ort, art, band, tagart, teil`,
		haupt: teil{mit: rundUmsSpiel, ort: spielOrt(0, spielUmkreis)}, teile: map[string][]teil{}}
	for h := ersteStunde; h <= letzteStunde; h++ {
		spiel.teile["stunde"] = append(spiel.teile["stunde"], teil{wert: h, mit: genauTeil(uint8(h + stundeNull)), ort: spielOrt(0, spielUmkreis)})
	}
	for km := range 8 {
		spiel.teile["entfernung"] = append(spiel.teile["entfernung"], teil{wert: km, mit: rundUmsSpiel, ort: spielOrt(km, km+1)})
	}

	kalender := func(name, ereignis, vergleich string) frage {
		f := frage{name: name, fassung: 1, quellen: []string{"kalender"}, gruppe: jedeWoche, vergleich: vergleich, teile: map[string][]teil{},
			sql: "SELECT " + kreis + " AS ort, toString(verkehrsmittel) AS art, " + zeitband + " AS band, toUInt8(1) AS tagart, toUInt8(" + ereignis + ") AS teil, " + zaehlwerte + " " +
				halte + " AND toDayOfWeek(tag) <= 5 AND (" + ereignis + " OR tagesart = 'Werktag, Schulzeit')" + ohneWeihnachten + " GROUP BY ort, art, band, tagart, teil",
			haupt: teil{mit: abTeil(1)}}
		for b := uint8(1); b < 8; b++ { // ab 3 Uhr
			f.teile["tageszeit"] = append(f.teile["tageszeit"], teil{wert: int(b) * 3, mit: abTeil(1), band: func(x uint8) bool { return x == b }})
		}
		return f
	}
	return []frage{
		regen,
		{name: "sturm", fassung: 1, quellen: regen.quellen, gruppe: jederTag, vergleich: "derselbe Kreis, dieselbe Tageszeit und dieselbe Art von Tag bei gleichem Regen und wenig Wind",
			sql: wetterSQL("multiIf(boe >= 17.2, 1, boe < 10.8, 0, 255)", nebenRegen), haupt: teil{mit: abTeil(1)}},
		{name: "frost", fassung: 1, quellen: regen.quellen, gruppe: jederTag, vergleich: "derselbe Kreis, dieselbe Tageszeit und dieselbe Art von Tag bei 3 bis 12 Grad und gleichem Regen",
			sql: wetterSQL("multiIf(grad < 0, 1, grad >= 3 AND grad < 12, 0, 255)", nebenRegen), haupt: teil{mit: abTeil(1)}},
		{name: "schnee", fassung: 1, quellen: []string{"dwd_schnee"}, gruppe: jederTag, vergleich: "derselbe Kreis, dieselbe Tageszeit und dieselbe Art von Tag ohne Schnee",
			sql: "SELECT ort, art, band, tagart, teil, " + zaehlwerte + " FROM (SELECT " + kreis + " AS ort, toString(verkehrsmittel) AS art, " + zeitband + " AS band, " + tagart +
				" AS tagart, toUInt8(multiIf(cm >= 1, 1, cm = 0, 0, 255)) AS teil, echtzeit, status, verspaetung_s, station FROM (SELECT * " + halte + ") AS a INNER JOIN (SELECT b.ags AS ags, max(p.wert) AS cm" +
				" FROM umwelt_punkt AS p INNER JOIN (SELECT ags, ort FROM umwelt_bezug FINAL WHERE quelle = 'dwd_schnee') AS b ON b.ort = p.ort" +
				" WHERE p.quelle = 'dwd_schnee' AND p.groesse = 'schneehoehe_cm' AND toDate(p.zeit) = toDate(@tag) GROUP BY ags) AS w ON w.ags = a.ags WHERE teil != 255) GROUP BY ort, art, band, tagart, teil",
			haupt: teil{mit: abTeil(1)}},
		spiel,
		kalender("ferien", "tagesart = 'Werktag, Schulferien'", "derselbe Kreis und dieselbe Tageszeit an Werktagen mit Schule"),
		kalender("feiertag", "tagesart LIKE 'Feiertag%'", "derselbe Kreis und dieselbe Tageszeit an Werktagen mit Schule"),
	}
}

// abschnitt teilt die Zeit in Stücke von vier Wochen, neu ab jedem Fahrplanwechsel (zweiter Sonntag im Dezember): Verglichen
// wird nur innerhalb eines Stücks, sonst machte die Jahreszeit oder der neue Fahrplan den Unterschied.
func abschnitt(tag int) int {
	t := time.Unix(int64(tag)*86400, 0).UTC()
	wechsel := func(jahr int) time.Time {
		d := time.Date(jahr, 12, 1, 0, 0, 0, 0, time.UTC)
		return d.AddDate(0, 0, (7-int(d.Weekday()))%7+7)
	}
	w := wechsel(t.Year())
	if t.Before(w) {
		w = wechsel(t.Year() - 1)
	}
	return w.Year()*100 + int(t.Sub(w).Hours()/24)/28
}
