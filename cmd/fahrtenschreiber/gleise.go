package main

import (
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/gleise"
	"github.com/oepnvnet/server/internal/grenzen"
	"github.com/oepnvnet/server/internal/rekonstruktion"
)

// befehlGleise rechnet die Strecken der Karte auf einem Netz von OpenStreetMap, im Takt <netz>.takt (einmal: nur
// eine Runde). netz: gleise (Züge auf Gleisen) oder strassen (Busse auf Straßen).
//
// fahrplanDatei (Schalter -fahrplan): Abschnitte aus dieser Fahrplandatei der Auskunft statt aus ClickHouse; so läuft eine
// Runde auch abseits des Servers. Die Linien ohne Gleis kommen dann aus der bisherigen Streckendatei.
func befehlGleise(e einstellungen.Einstellungen, getenv func(string) string, einmal, erzwingen bool, netz, fahrplanDatei string) error {
	log := dienstLog(netz)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var g einstellungen.Gleise
	switch netz {
	case "gleise":
		g = e.Gleise
	case "strassen":
		g = e.Strassen
	default:
		return fmt.Errorf("-netz %q ist unbekannt. gleise oder strassen angeben.", netz)
	}
	if !g.Aktiv {
		log.Info(netz + ".aktiv = false; der Dienst rechnet keine Strecken")
		<-ctx.Done()
		return nil
	}
	for {
		err := gleiseRunde(ctx, e, g, netz, getenv, log, erzwingen, fahrplanDatei)
		if err != nil {
			if einmal {
				return err
			}
			log.Error("Strecken nicht berechnet; neuer Versuch nach "+netz+".takt", "fehler", err)
		}
		debug.FreeOSMemory() // bis zur nächsten Runde vergehen Stunden; das Straßennetz belegt rund 6 GB
		if einmal {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(g.Takt.D()):
		}
	}
}

func gleiseRunde(ctx context.Context, e einstellungen.Einstellungen, g einstellungen.Gleise, name string, getenv func(string) string, log *slog.Logger, erzwingen bool, fahrplanDatei string) error {
	filter := gleise.Filter{Schluessel: g.Schluessel, Arten: g.Arten, OhneService: g.OhneService}
	var ch *datenbank.ClickHouse
	var plan *rekonstruktion.Fahrplan
	quelle := e.Auskunft.FahrplanQuelle
	var version string
	if fahrplanDatei != "" {
		zone, err := time.LoadLocation(e.Verarbeiter.Zeitzone)
		if err != nil {
			return err
		}
		if plan, err = rekonstruktion.LiesFahrplanDateiVon(fahrplanDatei, zone); err != nil {
			return fmt.Errorf("-fahrplan %s: %w", fahrplanDatei, err)
		}
		quelle, version = plan.Quelle, plan.Version
	} else {
		var err error
		if ch, err = datenbank.Verbinde(ctx, e.ClickHouse, getenv("CLICKHOUSE_PASSWORT")); err != nil {
			return err
		}
		defer ch.Schliesse()
		if version, err = (rekonstruktion.CHQuelle{CH: ch}).NeuesteVersion(ctx, quelle); err != nil {
			return err
		}
	}
	fahrplan := quelle + " " + version
	ziel := filepath.Join(g.Pfad, g.Datei)
	toleranzen := make([]float64, len(g.Toleranzen))
	for i, t := range g.Toleranzen {
		toleranzen[i] = float64(t)
	}
	// Gleisnetz aus dem Speicher, solange es zu den Auszügen passt und keiner älter als gleise.osm_alter ist;
	// sonst Auszüge laden, Netz lesen, speichern und (ohne gleise.auszuege_behalten) die Auszüge löschen
	netzPfad := filepath.Join(g.Pfad, g.NetzDatei)
	// Nichts Neues: Das entscheiden die Köpfe beider Dateien, ohne das Netz zu laden.
	if !erzwingen {
		if quellen, err := gleise.LiesNetzQuellen(netzPfad, filter); err == nil && netzAktuell(quellen, g) {
			if kopf, err := gleise.LiesDateiKopf(ziel); err == nil && streckenAktuell(kopf, fahrplan, quellen, toleranzen) {
				log.Info("Strecken aktuell", "fahrplan", fahrplan)
				return nil
			}
		}
	}
	netz, quellen, netzErr := gleise.LiesNetz(netzPfad, filter, float64(g.Fang))
	if netzErr == nil && !netzAktuell(quellen, g) {
		netz, netzErr = nil, fmt.Errorf("Auszüge veraltet oder andere Adressen")
	}
	if netzErr != nil {
		var osmPfade []string
		quellen = nil
		for _, u := range g.OSMURLs {
			pfad := filepath.Join(g.Pfad, path.Base(u))
			if err := ladeOSM(ctx, g, name, u, pfad, e.Abruf.Nutzeragent, log); err != nil {
				return err
			}
			info, err := os.Stat(pfad)
			if err != nil {
				return err
			}
			osmPfade = append(osmPfade, pfad)
			quellen = append(quellen, gleise.NetzQuelle{URL: u, Geladen: info.ModTime()})
		}
		beginn := time.Now()
		var err error
		netz, err = gleise.LiesDateien(ctx, osmPfade, filter, g.Kerne, float64(g.Fang))
		if err != nil {
			return err
		}
		log.Info("Netz gelesen", "merkmal", filter.Schluessel, "knoten", len(netz.Knoten), "kanten", len(netz.Kanten), "osm_stand", netz.Stand, "sekunden", int(time.Since(beginn).Seconds()))
		if err := gleise.SchreibeNetz(netzPfad, netz, filter, quellen); err != nil {
			return err
		}
		if !g.AuszuegeBehalten {
			for _, p := range osmPfade {
				os.Remove(p)
			}
			log.Info("OSM-Auszüge nach dem Lesen gelöscht; das Netz steht in "+netzPfad, "auszuege", len(osmPfade))
		}
	}
	osmDateien := len(quellen)
	alt, _ := gleise.LiesDateiStrecken(ziel)
	if !erzwingen && alt != nil && streckenAktuell(alt, fahrplan, quellen, toleranzen) { // Netz ohne eigenen Kopf (vor @@VERSION@@)
		log.Info("Strecken aktuell", "fahrplan", fahrplan)
		// mit eigenem Kopf speichern: die nächste Runde lädt es dann nicht mehr
		return gleise.SchreibeNetz(netzPfad, netz, filter, quellen)
	}
	var ohneGleis []gleise.LinieOhneGleis
	var ab []gleise.Abschnitt
	if plan != nil {
		// Die Fahrplandatei führt die Linien ohne Gleis schon mit neuem Typ; die Liste bleibt die der bisherigen Datei
		if alt != nil {
			ohneGleis = alt.LinienOhneGleis
		}
		ab = plan.GleisAbschnitte(g.Klassen, jeRichtung(filter))
		log.Info("Abschnitte aus der Fahrplandatei", "datei", fahrplanDatei, "fahrplan", fahrplan, "abschnitte", len(ab), "linien_ohne_gleis", len(ohneGleis))
	} else {
		// Halte außerhalb Deutschlands zählen nicht: der Auszug enthält dort keine Gleise
		laender, err := grenzen.Lade(ctx, e.Editor.GrenzenURL, e.Abruf.Nutzeragent, e.Editor.GrenzenZeitlimit.D())
		if err != nil {
			log.Warn("Landesgrenzen nicht geladen; die Prüfung der Linien zählt alle Halte", "fehler", err)
		}
		ohneGleis, err = linienOhneGleis(ctx, ch, quelle, netz, g, func(p gleise.Punkt) bool { return laender == nil || laender.Land(p[0], p[1]) != "" })
		if err != nil {
			return err
		}
		ohne := []string{""} // leere Liste wäre kein gültiger Parameter
		for _, l := range ohneGleis {
			ohne = append(ohne, l.RouteID)
		}
		if ab, err = abschnitte(ctx, ch, quelle, g.Klassen, ohne, jeRichtung(filter)); err != nil {
			return err
		}
	}
	fertig := map[string]gleise.Strecke{}
	if alt != nil && alt.Fassung == gleise.Fassung && alt.OSMStand.Equal(netz.Stand) && slices.Equal(alt.Toleranzen, toleranzen) {
		for _, s := range alt.Strecken {
			fertig[s.Von+"|"+s.Nach] = s
		}
	}
	beginn := time.Now()
	strecken, b, fehl := netz.Lege(ab, gleise.Regeln{Fang: float64(g.Fang), Kandidaten: g.Kandidaten, Umweg: float64(g.Umweg) / 100,
		FangGewicht: float64(g.FangGewicht), Toleranzen: toleranzen, Kerne: g.Kerne, Suche: float64(g.BerichtSuche), Kurven: kurvenRegel(filter)}, fertig)
	if g.Bericht != "" {
		if err := schreibeBericht(filepath.Join(g.Pfad, g.Bericht), fehl); err != nil {
			log.Warn("Bericht der Abschnitte ohne Strecke nicht geschrieben", "fehler", err)
		}
	}
	d := &gleise.Datei{Fassung: gleise.Fassung, LinienOhneGleis: ohneGleis, OSMDateien: osmDateien, Lizenz: gleise.Lizenz, Quellen: []string{gleise.QuelleOSM, gleise.QuelleDELFI}, OSMStand: netz.Stand, Fahrplan: fahrplan,
		Erstellt: time.Now().UTC(), Toleranzen: toleranzen, Strecken: strecken,
		Hinweis: "Verlauf je Abschnitt zwischen zwei Stationen auf den Gleisen von OpenStreetMap, je Toleranz vereinfacht; stufen im Polyline-Format (Genauigkeit 1e-5 Grad, Breite vor Länge); tempo: Meter und km/h im Wechsel in Richtung von → nach (maxspeed, sonst Vorgabe in Deutschland; Busse höchstens 80, auf der Autobahn 100, Straßenbahngleise höchstens 70). Erzeugt vom Fahrtenschreiber (https://github.com/oepnvnet/server)."}
	if err := gleise.Schreibe(ziel, d); err != nil {
		return err
	}
	log.Info("Strecken geschrieben", "datei", ziel, "linien_ohne_gleis", len(ohneGleis), "abschnitte", b.Abschnitte, "gelegt", b.Gelegt, "ohne_gleis", b.OhneGleis, "ohne_weg", b.OhneWeg,
		"je_richtung", b.Gegenrichtung, "rueckweg_gleich", b.Gleich, "gegen_einbahn", b.OhneRichtung,
		"uebernommen", len(fertig), "sekunden", int(time.Since(beginn).Seconds()))
	return nil
}

// ladeOSM holt den Auszug, wenn er fehlt oder älter als gleise.osm_alter ist (bedingt mit If-Modified-Since).
func ladeOSM(ctx context.Context, g einstellungen.Gleise, name, url, pfad, nutzeragent string, log *slog.Logger) error {
	info, err := os.Stat(pfad)
	if err == nil && time.Since(info.ModTime()) < g.OSMAlter.D() {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(pfad), 0o755); err != nil {
		return err
	}
	ctx, stop := context.WithTimeout(ctx, g.Zeitlimit.D())
	defer stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("%s.osm_urls: %q ist ungültig: %w", name, url, err)
	}
	req.Header.Set("User-Agent", nutzeragent)
	if info != nil {
		req.Header.Set("If-Modified-Since", info.ModTime().UTC().Format(http.TimeFormat))
	}
	beginn := time.Now()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("Der OSM-Auszug %s ist nicht erreichbar: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		jetzt := time.Now()
		return os.Chtimes(pfad, jetzt, jetzt)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Der OSM-Auszug %s antwortet mit Status %d. Später erneut versuchen oder %s.osm_urls prüfen.", url, resp.StatusCode, name)
	}
	tmp := pfad + ".neu"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, resp.Body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return fmt.Errorf("Der OSM-Auszug brach beim Laden ab (%d Byte): %w", n, err)
	}
	if err := os.Rename(tmp, pfad); err != nil {
		return err
	}
	log.Info("OSM-Auszug geladen", "adresse", url, "byte", n, "sekunden", int(time.Since(beginn).Seconds()))
	return nil
}

var (
	abfrageGleiseHaltestellen = datenbank.Benenne("gleise_haltestellen")
	abfrageGleiseLinien       = datenbank.Benenne("gleise_linien")
)

// abschnitte liest die Paare aufeinanderfolgender Halte der Fahrten in den Verkehrsklassen aus der neuesten
// Version des Fahrplans, je Paar von Stationen das Paar von Bahnsteigen mit den meisten Fahrten.
func abschnitte(ctx context.Context, ch *datenbank.ClickHouse, quelle string, klassen, ohneRouten []string, jeRichtung bool) ([]gleise.Abschnitt, error) {
	var typen []uint16
	for t := range uint16(1800) {
		if slices.Contains(klassen, rekonstruktion.Verkehrsklasse(t)) {
			typen = append(typen, t)
		}
	}
	versionen := `SELECT argMax(version, abgerufen) FROM gtfs_version WHERE quelle = @quelle GROUP BY strom`
	type halt struct {
		station, name string
		p             gleise.Punkt
	}
	halte := map[string]halt{}
	eltern := map[string]string{}
	rows, err := ch.Zeilen(ctx, abfrageGleiseHaltestellen, `SELECT stop_id, argMax(parent_station, version), argMax(lat, version), argMax(lon, version), argMax(name, version)
		FROM gtfs_haltestelle WHERE quelle = @quelle AND version IN (`+versionen+`) GROUP BY stop_id`, clickhouse.Named("quelle", quelle))
	if err != nil {
		return nil, fmt.Errorf("Haltestellen von %s lassen sich nicht lesen: %w", quelle, err)
	}
	for rows.Next() {
		var id, parent, name string
		var lat, lon float64
		if err := rows.Scan(&id, &parent, &lat, &lon, &name); err != nil {
			rows.Close()
			return nil, err
		}
		halte[id] = halt{id, name, gleise.Punkt{lat, lon}}
		eltern[id] = parent
	}
	rows.Close()
	station := func(id string) string {
		if p := eltern[id]; p != "" {
			if _, ok := halte[p]; ok {
				return p
			}
		}
		return id
	}
	rows, err = ch.Zeilen(ctx, abfrageGleiseLinien, `WITH r AS (SELECT version AS r_version, route_id AS r_route, route_type AS r_typ FROM gtfs_linie
			WHERE quelle = @quelle AND version IN (`+versionen+`) AND route_type IN (@typen) AND route_id NOT IN (@ohne)),
		i AS (SELECT f.inhalt AS i_inhalt, any(r.r_typ) AS i_typ FROM gtfs_fahrt AS f INNER JOIN r ON r.r_version = f.version AND r.r_route = f.route_id
			WHERE f.quelle = @quelle AND f.version IN (`+versionen+`) AND f.inhalt != 0 GROUP BY f.inhalt),
		h AS (SELECT inhalt AS h_inhalt, arraySort(x -> x.1, groupArray((stop_sequence, stop_id))) AS folge FROM gtfs_fahrtinhalt
			WHERE quelle = @quelle AND inhalt IN (SELECT i_inhalt FROM i) GROUP BY inhalt),
		hi AS (SELECT h.folge AS folge, i.i_typ AS typ FROM h INNER JOIN i ON i.i_inhalt = h.h_inhalt)
		SELECT paar.1, paar.2, count(), groupUniqArray(typ) FROM hi ARRAY JOIN arrayZip(arrayPopBack(folge.2), arrayPopFront(folge.2)) AS paar
		WHERE paar.1 != paar.2 GROUP BY paar.1, paar.2`, clickhouse.Named("quelle", quelle), clickhouse.Named("typen", typen), clickhouse.Named("ohne", ohneRouten))
	if err != nil {
		return nil, fmt.Errorf("Abschnitte von %s lassen sich nicht lesen: %w", quelle, err)
	}
	defer rows.Close()
	type bester struct {
		a    gleise.Abschnitt
		zahl uint64
	}
	je := map[[2]string]*bester{}
	for rows.Next() {
		var a, b string
		var n uint64
		var routeTypen []uint16
		if err := rows.Scan(&a, &b, &n, &routeTypen); err != nil {
			return nil, err
		}
		ha, okA := halte[a]
		hb, okB := halte[b]
		sa, sb := station(a), station(b)
		if !okA || !okB || sa == sb {
			continue
		}
		k := [2]string{min(sa, sb), max(sa, sb)}
		if jeRichtung {
			k = [2]string{sa, sb}
		}
		x := je[k]
		if x == nil || n > x.zahl {
			alt := x
			x = &bester{gleise.Abschnitt{Von: sa, Nach: sb, VonP: ha.p, NachP: hb.p, VonName: halte[sa].name, NachName: halte[sb].name}, n}
			if alt != nil {
				x.a.Typen = alt.a.Typen
			}
			je[k] = x
		}
		for _, t := range routeTypen {
			if !slices.Contains(x.a.Typen, t) {
				x.a.Typen = append(x.a.Typen, t)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	aus := make([]gleise.Abschnitt, 0, len(je))
	for _, x := range je {
		aus = append(aus, x.a)
	}
	slices.SortFunc(aus, func(x, y gleise.Abschnitt) int {
		if x.Von != y.Von {
			return strings.Compare(x.Von, y.Von)
		}
		return strings.Compare(x.Nach, y.Nach)
	})
	return aus, nil
}

// schreibeBericht legt die Abschnitte ohne Strecke als CSV ab (nur auf dem Server, für die Fehlersuche).
func schreibeBericht(pfad string, fehl []gleise.Fehlschlag) error {
	f, err := os.Create(pfad)
	if err != nil {
		return err
	}
	w := csv.NewWriter(f)
	w.Comma = ';'
	w.Write([]string{"grund", "von", "von_name", "nach", "nach_name", "route_types", "gleis_von_m", "gleis_nach_m", "luftlinie_m", "von_lat", "von_lon", "nach_lat", "nach_lon"})
	for _, x := range fehl {
		var typen []string
		for _, t := range x.Typen {
			typen = append(typen, strconv.Itoa(int(t)))
		}
		w.Write([]string{x.Grund, x.Von, x.VonName, x.Nach, x.NachName, strings.Join(typen, ","), strconv.Itoa(int(x.GleisVon)), strconv.Itoa(int(x.GleisNach)),
			strconv.Itoa(int(x.Luftlinie)), strconv.FormatFloat(x.VonP[0], 'f', 6, 64), strconv.FormatFloat(x.VonP[1], 'f', 6, 64),
			strconv.FormatFloat(x.NachP[0], 'f', 6, 64), strconv.FormatFloat(x.NachP[1], 'f', 6, 64)})
	}
	w.Flush()
	if err := w.Error(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

var abfrageLinienOhneGleis = datenbank.Benenne("linien_ohne_gleis")

// linienOhneGleis prüft die Linien mit route_type aus gleise.pruefe_typen: Liegen weniger als
// gleise.pruefe_anteil Prozent ihrer Halte im Umkreis gleise.pruefe_abstand an einem Gleis, fährt die Linie
// nicht auf Schienen (Fehler im Fahrplan) und bekommt gleise.ersatz_typ. Es zählen nur Halte, für die
// imAuszug gilt (in Deutschland, wo der OSM-Auszug Gleise hat).
func linienOhneGleis(ctx context.Context, ch *datenbank.ClickHouse, quelle string, netz *gleise.Netz, g einstellungen.Gleise, imAuszug func(gleise.Punkt) bool) ([]gleise.LinieOhneGleis, error) {
	if len(g.PruefeTypen) == 0 {
		return nil, nil
	}
	typen := make([]uint16, len(g.PruefeTypen))
	for i, t := range g.PruefeTypen {
		typen[i] = uint16(t)
	}
	versionen := `SELECT argMax(version, abgerufen) FROM gtfs_version WHERE quelle = @quelle GROUP BY strom`
	rows, err := ch.Zeilen(ctx, abfrageLinienOhneGleis, `WITH r AS (SELECT version AS r_version, route_id AS r_route, any(short_name) AS r_name, any(agency_id) AS r_agency, any(route_type) AS r_typ
			FROM gtfs_linie WHERE quelle = @quelle AND version IN (`+versionen+`) AND route_type IN (@typen) GROUP BY version, route_id),
		i AS (SELECT DISTINCT f.route_id AS i_route, f.inhalt AS i_inhalt FROM gtfs_fahrt AS f INNER JOIN r ON r.r_version = f.version AND r.r_route = f.route_id
			WHERE f.quelle = @quelle AND f.version IN (`+versionen+`) AND f.inhalt != 0),
		s AS (SELECT DISTINCT i.i_route AS s_route, h.stop_id AS s_stop FROM gtfs_fahrtinhalt AS h INNER JOIN i ON i.i_inhalt = h.inhalt
			WHERE h.quelle = @quelle AND h.inhalt IN (SELECT i_inhalt FROM i)),
		k AS (SELECT stop_id AS k_stop, argMax(lat, version) AS k_lat, argMax(lon, version) AS k_lon FROM gtfs_haltestelle
			WHERE quelle = @quelle AND version IN (`+versionen+`) AND stop_id IN (SELECT s_stop FROM s) GROUP BY stop_id),
		b AS (SELECT agency_id AS b_agency, any(name) AS b_name FROM gtfs_betreiber WHERE quelle = @quelle GROUP BY agency_id)
		SELECT s.s_route, any(r.r_name), any(b.b_name), any(r.r_typ), groupArray(k.k_lat), groupArray(k.k_lon)
		FROM s INNER JOIN k ON k.k_stop = s.s_stop INNER JOIN r ON r.r_route = s.s_route LEFT JOIN b ON b.b_agency = r.r_agency
		GROUP BY s.s_route`, clickhouse.Named("quelle", quelle), clickhouse.Named("typen", typen))
	if err != nil {
		return nil, fmt.Errorf("Linien zur Prüfung auf Gleise lassen sich nicht lesen: %w", err)
	}
	defer rows.Close()
	var aus []gleise.LinieOhneGleis
	for rows.Next() {
		var l gleise.LinieOhneGleis
		var lat, lon []float64
		if err := rows.Scan(&l.RouteID, &l.Name, &l.Betreiber, &l.Typ, &lat, &lon); err != nil {
			return nil, err
		}
		halte := make([]gleise.Punkt, 0, len(lat))
		for i := range lat {
			if p := (gleise.Punkt{lat[i], lon[i]}); imAuszug(p) {
				halte = append(halte, p)
			}
		}
		l.Halte = len(halte)
		if l.Halte == 0 {
			continue
		}
		l.MitGleis = netz.PruefeLinie(halte, float64(g.PruefeAbstand), g.PruefeArten)
		if l.MitGleis*100 < g.PruefeAnteil*l.Halte {
			l.NeuerTyp = uint16(g.ErsatzTyp)
			aus = append(aus, l)
			continue
		}
		// Gleisart mit eigenem Typ (Standseilbahn)
		for _, x := range g.TypJeArt {
			art, typ, _ := einstellungen.TypJeArtEintrag(x)
			if typ != l.Typ && netz.HalteAnArt(halte, float64(g.PruefeAbstand), art)*100 >= g.PruefeAnteil*l.Halte {
				l.NeuerTyp = typ
				aus = append(aus, l)
				break
			}
		}
	}
	return aus, rows.Err()
}

// netzAktuell prüft, ob das gespeicherte Netz aus genau den Auszügen gleise.osm_urls stammt und keiner älter
// als gleise.osm_alter ist.
func netzAktuell(quellen []gleise.NetzQuelle, g einstellungen.Gleise) bool {
	if len(quellen) != len(g.OSMURLs) {
		return false
	}
	for i, q := range quellen {
		if q.URL != g.OSMURLs[i] || time.Since(q.Geladen) >= g.OSMAlter.D() {
			return false
		}
	}
	return true
}

// streckenAktuell sagt, ob die Streckendatei zum Fahrplan, zu den Auszügen des Netzes und zu den Toleranzen passt.
func streckenAktuell(d *gleise.Datei, fahrplan string, quellen []gleise.NetzQuelle, toleranzen []float64) bool {
	for _, q := range quellen {
		if !d.Erstellt.After(q.Geladen) {
			return false
		}
	}
	return d.Fassung == gleise.Fassung && d.Fahrplan == fahrplan && d.OSMDateien == len(quellen) && slices.Equal(d.Toleranzen, toleranzen)
}

// jeRichtung: Straßen legen jede Richtung eines Paars für sich (Einbahnstraßen, getrennte Fahrbahnen); Gleise eine.
func jeRichtung(f gleise.Filter) bool { return f.Schluessel == "highway" }

// kurvenRegel wählt, wie das Netz Kurven liest: Straßen für Busse, sonst Gleise.
func kurvenRegel(f gleise.Filter) gleise.KurvenRegel {
	if f.Schluessel == "highway" {
		return gleise.KurvenStrasse
	}
	return gleise.KurvenGleis
}
