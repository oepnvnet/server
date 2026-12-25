// Package datenbank beschreibt die Tabellen in ClickHouse und schreibt Zeilen dorthin.
package datenbank

import (
	"context"
	_ "embed"
	"strings"
	"time"
)

//go:embed schema.sql
var schemaSQL string

// Anweisungen liefert die Anweisungen des Schemas in Reihenfolge.
func Anweisungen() []string {
	var a []string
	// ohne \r: ein Checkout mit CRLF (core.autocrlf unter Windows) trennte sonst keine Anweisung (#24)
	for _, teil := range strings.Split(strings.ReplaceAll(schemaSQL, "\r", ""), ";\n") {
		var zeilen []string
		for _, z := range strings.Split(teil, "\n") {
			if t := strings.TrimSpace(z); t != "" && !strings.HasPrefix(t, "--") {
				zeilen = append(zeilen, z)
			}
		}
		if s := strings.TrimSpace(strings.Join(zeilen, "\n")); s != "" {
			a = append(a, strings.TrimSuffix(s, ";"))
		}
	}
	return a
}

// Spalten nennt je Tabelle die Spalten in der Reihenfolge, in der Parser ihre Werte liefern.
var Spalten = map[string][]string{
	"verarbeitung_stand":       {"quelle", "tag", "datensatz", "aktualisiert", "letzte_zeit"},
	"quarantaene":              {"quelle", "tag", "datensatz", "strom", "zeit", "fehler", "erfasst"},
	"betriebsereignis":         {"quelle", "zeit", "ereignis", "grund", "meldung"},
	"gtfs_version":             {"quelle", "strom", "version", "abgerufen", "etag", "groesse"},
	"gtfs_betreiber":           {"quelle", "version", "agency_id", "name", "zeitzone", "url"},
	"gtfs_linie":               {"quelle", "version", "route_id", "agency_id", "short_name", "long_name", "route_type"},
	"gtfs_haltestelle":         {"quelle", "version", "stop_id", "name", "lat", "lon", "location_type", "parent_station", "platform_code"},
	"gtfs_fahrt":               {"quelle", "version", "trip_id", "route_id", "service_id", "headsign", "short_name", "direction_id", "inhalt"},
	"gtfs_fahrtinhalt":         {"quelle", "muster", "inhalt", "stop_sequence", "stop_id", "an_sek", "ab_sek"},
	"gtfs_fahrtverlauf":        {"quelle", "version", "trip_id", "shape_id"},
	"gtfs_verlaufpunkt":        {"quelle", "version", "shape_id", "seq", "lat", "lon"},
	"gtfs_kalender":            {"quelle", "version", "service_id", "tage", "von", "bis"},
	"gtfs_kalender_ausnahme":   {"quelle", "version", "service_id", "datum", "art"},
	"echtzeit_aenderung":       {"quelle", "abgerufen", "feed_zeit", "start_datum", "trip_id", "route_id", "stop_sequence", "stop_id", "an_zeit", "an_verspaetung", "ab_zeit", "ab_verspaetung", "halt_status", "fahrt_status"},
	"echtzeit_fahrt":           {"quelle", "abgerufen", "start_datum", "trip_id", "route_id", "fahrt_status", "fahrzeug"},
	"echtzeit_fahrt_aenderung": {"quelle", "abgerufen", "start_datum", "trip_id", "fahrt_status"},
	"meldung":                  {"quelle", "meldung_id", "abgerufen", "beginn", "ende", "ursache", "wirkung", "kopf", "text", "linien", "halte", "fahrten"},
	"iris_plan":                {"betriebstag", "eva", "iris_id", "abgerufen", "kategorie", "zugnummer", "betreiber", "typ", "filter", "linie", "soll_an", "soll_ab", "gleis_an", "gleis_ab", "pfad_an", "pfad_ab"},
	"iris_aenderung":           {"betriebstag", "eva", "iris_id", "abgerufen", "art", "ist_zeit", "ist_gleis", "status", "storno_zeit", "pfad", "linie"},
	"iris_meldung":             {"meldung_id", "eva", "iris_id", "abgerufen", "typ", "code", "kategorie", "prio", "von", "bis", "zeitstempel", "geloescht"},
	"dokument":                 {"quelle", "strom", "abgerufen", "groesse", "inhalt"},
	"gbfs_fahrzeug":            {"quelle", "system", "fahrzeug_id", "abgerufen", "feed_zeit", "vorhanden", "lat", "lon", "reserviert", "defekt", "typ", "reichweite_m", "ladestand", "station_id", "gemeldet"},
	"gbfs_station_status":      {"quelle", "system", "station_id", "abgerufen", "feed_zeit", "vorhanden", "fahrzeuge", "plaetze", "installiert", "ausleihe", "rueckgabe", "je_typ", "gemeldet"},
	"gbfs_station":             {"quelle", "system", "station_id", "abgerufen", "vorhanden", "name", "lat", "lon", "kapazitaet", "daten"},
	"autobahn_ereignis":        {"quelle", "dienst", "autobahn", "kennung", "abgerufen", "vorhanden", "typ", "titel", "untertitel", "beschreibung", "lat", "lon", "gesperrt", "kuenftig", "beginn", "daten"},
	"dwd_warnung":              {"quelle", "kennung", "abgerufen", "gesendet", "status", "art", "bezuege", "ereignis", "ii", "gruppen", "schwere", "dringlichkeit", "sicherheit", "wirksam", "beginn", "ende", "titel", "text", "hinweis", "gebiete", "warnzellen", "parameter"},
	"anlage_status":            {"quelle", "anlage_id", "abgerufen", "vorhanden", "status", "erlaeuterung"},
	"anlage":                   {"quelle", "anlage_id", "abgerufen", "vorhanden", "typ", "beschreibung", "lat", "lon", "bahnhof", "betreiber"},
	"ankunft": {"tag", "fahrt", "pos", "soll_an", "ist_an", "verspaetung_s", "status", "echtzeit", "vorlauf_s", "stunde", "minute", "wochentag",
		"linie", "zugnummer", "richtung", "verkehrsmittel", "route_type", "betreiber", "station", "station_name", "halt", "lat", "lon", "bundesland", "fahrplan", "geschrieben", "quelle", "echtzeit_quelle", "lage", "landkreis", "gemeinde", "ags", "tagesart", "feiertag", "ferien", "wetter", "wetter_ereignis"},
	"ankunft_lauf":  {"tag", "fahrplan", "bis", "abgeschlossen", "zeilen", "geschrieben"},
	"reise_zeiten":  {"stand", "von", "nach", "raster", "von_h", "bis_h", "tag", "fahrten", "gerechnet"},
	"reise_anfrage": {"von", "nach", "raster", "von_h", "bis_h", "gefragt"},
	"nutzung":       {"tag", "art", "schluessel", "anzahl", "besucher"},
	"ankunft_linie": {"tag", "stunde", "wochentag", "linie", "betreiber", "route_type", "verkehrsmittel", "bundesland", "landkreis", "tagesart", "feiertag", "ferien", "wetter", "wetter_ereignis", "echtzeit_quelle", "echtzeit",
		"halte", "mit", "gefahren", "verspaetung_summe", "ausfaelle", "verteilung"},
	"ankunft_bahnhof": {"tag", "wochentag", "station", "station_name", "bundesland", "landkreis", "gemeinde", "tagesart", "feiertag", "ferien", "wetter", "wetter_ereignis", "linie", "betreiber", "route_type", "verkehrsmittel", "echtzeit_quelle", "echtzeit",
		"lat", "lon", "halte", "mit", "gefahren", "verspaetung_summe", "ausfaelle", "verteilung"},
	"umwelt_quelle":        {"quelle", "name", "lizenz", "namensnennung", "bedingungen", "oeffentlich", "geschrieben"},
	"umwelt_ort":           {"quelle", "ort", "name", "lat", "lon", "hoehe_m", "land", "daten", "abgerufen"},
	"umwelt_punkt":         {"quelle", "groesse", "ort", "zeit", "dauer_s", "wert", "abgerufen"},
	"umwelt_gebiet":        {"quelle", "groesse", "ebene", "gebiet", "zeit", "dauer_s", "wert", "abgerufen"},
	"umwelt_kalender":      {"quelle", "tag", "land", "merkmal", "wert", "text", "abgerufen"},
	"umwelt_ereignis":      {"quelle", "art", "kennung", "name", "beginn", "ende", "lat", "lon", "umkreis_m", "gebiet", "wert", "link", "daten", "abgerufen"},
	"umwelt_profil":        {"quelle", "merkmal", "ebene", "gebiet", "wert", "stand", "abgerufen"},
	"umwelt_bezug":         {"quelle", "ags", "ort", "abstand_m", "gebaut"},
	"zusammenhang_tag":     {"frage", "art", "ort", "band", "tagart", "tag", "teil", "alle", "echt", "halte", "spaet", "stationen"},
	"zusammenhang_lauf":    {"frage", "tag", "fassung", "fakten", "gerechnet", "umwelt", "geprueft", "bezug"},
	"zusammenhang_aussage": {"stand", "inhalt", "verworfen"},
	"gleis_tag":            {"tag", "eva", "stunde", "halte", "wechsel", "plan_abdruck", "aenderung_abdruck"},
	"ankunft_drittel":      {"tag", "drittel", "halte", "mit", "gefahren", "verspaetung_summe", "ausfaelle", "verteilung"},
	"ankunft_tag":          {"tag", "fahrten", "fahrten_ausgefallen", "halte", "mit", "gefahren", "verspaetung_summe", "ausfaelle", "verteilung"},
	"netex_bahnhof":        {"quelle", "stopplace_id", "abgerufen", "vorhanden", "name", "eva", "ds100", "stada", "typ", "ort", "plz", "strasse", "lat", "lon", "steige"},
	"netex_steig": {"quelle", "stopplace_id", "steig_id", "abgerufen", "name", "art", "gleise", "abschnitte", "hoehe_cm", "laenge_m", "breite_m",
		"lage", "licht", "stufenfrei", "rollstuhl", "leitsystem", "ansagen", "anzeigen", "ebener_einstieg", "wetterschutz"},
}

// Zeilen sammelt Zeilen je Tabelle.
type Zeilen map[string][][]any

// Fuege hängt eine Zeile an.
func (z Zeilen) Fuege(tabelle string, werte ...any) { z[tabelle] = append(z[tabelle], werte) }

// Ziel nimmt Zeilen und den Verarbeitungsstand auf (ClickHouse oder ein Speicher für Tests).
type Ziel interface {
	Schreibe(ctx context.Context, tabelle string, zeilen [][]any) error
	Stand(ctx context.Context, quelle string) (tag time.Time, datensatz uint64, gefunden bool, err error)
	SetzeStand(ctx context.Context, quelle string, tag time.Time, datensatz uint64, letzte time.Time) error
}
