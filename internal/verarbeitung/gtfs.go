package verarbeitung

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oepnvnet/server/internal/rohspeicher"
)

// GTFS liest Fahrplan-Zips (GTFS) in die Tabellen gtfs_*. Die Version ist der Hash des Inhalts;
// eine bekannte Version wird übersprungen. Die Halte der Fahrten stehen inhaltsadressiert in
// gtfs_fahrtinhalt; eine Version verweist je Fahrt nur auf ihren Inhalt (gtfs_fahrt.inhalt).
type GTFS struct {
	mu       sync.Mutex
	bekannte map[string]bool
	// ungruppiert merkt sich Quellen, deren stop_times.txt nicht nach Fahrt gruppiert ist
	ungruppiert map[string]bool
	// Inhalte liefert die Fahrtinhalte, die für eine Quelle schon gespeichert sind (ClickHouse).
	// Ohne Funktion oder ohne Antwort gilt kein Inhalt als bekannt; doppelte Inhalte fasst
	// ClickHouse beim Zusammenführen der Teile zusammen.
	Inhalte func(quelle string) map[uint64]struct{}
}

// Bekannt übernimmt Versionen, die schon in ClickHouse stehen (Schlüssel: quelle|strom|version).
func (g *GTFS) Bekannt(schluessel []string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.bekannte == nil {
		g.bekannte = map[string]bool{}
	}
	for _, s := range schluessel {
		g.bekannte[s] = true
	}
}

func (g *GTFS) Verarbeite(k Kontext, aus Ausgabe) error {
	d := k.Datensatz
	if d.Art != rohspeicher.ArtAntwort || len(d.Inhalt) == 0 {
		return nil
	}
	version, groesse := gtfsFassung(d.Inhalt)
	schluessel := k.Quelle + "|" + d.Strom + "|" + version
	g.mu.Lock()
	if g.bekannte == nil {
		g.bekannte = map[string]bool{}
	}
	if g.bekannte[schluessel] {
		g.mu.Unlock()
		return nil
	}
	g.mu.Unlock()

	r, err := zip.NewReader(bytes.NewReader(d.Inhalt), int64(len(d.Inhalt)))
	if err != nil {
		return fmt.Errorf("GTFS-Datei von %s ist kein lesbares Zip: %w", d.Strom, err)
	}
	q := k.Quelle
	bekannt := map[uint64]struct{}{}
	if g.Inhalte != nil {
		if b := g.Inhalte(q); b != nil {
			bekannt = b
		}
	}
	// zuerst die Halte: gtfs_fahrt braucht den Inhalt je Fahrt
	g.mu.Lock()
	streamen := !g.ungruppiert[q]
	g.mu.Unlock()
	inhalte, gruppiert, err := fahrtinhalte(r, q, bekannt, aus, streamen)
	if err != nil {
		return err
	}
	if !gruppiert {
		g.mu.Lock()
		if g.ungruppiert == nil {
			g.ungruppiert = map[string]bool{}
		}
		g.ungruppiert[q] = true
		g.mu.Unlock()
	}
	lies := func(name string, zeile func(f func(string) string) error) error {
		return leseCSV(r, name, zeile)
	}
	schritte := []struct {
		datei string
		zeile func(f func(string) string) error
	}{
		{"agency.txt", func(f func(string) string) error {
			return aus.Fuege("gtfs_betreiber", q, version, f("agency_id"), f("agency_name"), f("agency_timezone"), f("agency_url"))
		}},
		{"routes.txt", func(f func(string) string) error {
			return aus.Fuege("gtfs_linie", q, version, f("route_id"), f("agency_id"), f("route_short_name"), f("route_long_name"), uint16(zahl(f("route_type"))))
		}},
		{"stops.txt", func(f func(string) string) error {
			return aus.Fuege("gtfs_haltestelle", q, version, f("stop_id"), f("stop_name"), kommazahl(f("stop_lat")), kommazahl(f("stop_lon")), uint8(zahl(f("location_type"))), f("parent_station"), f("platform_code"))
		}},
		{"trips.txt", func(f func(string) string) error {
			return aus.Fuege("gtfs_fahrt", q, version, f("trip_id"), f("route_id"), f("service_id"), f("trip_headsign"), f("trip_short_name"), uint8(zahl(f("direction_id"))), inhalte[f("trip_id")])
		}},
		{"calendar.txt", func(f func(string) string) error {
			var tage uint8
			for i, tag := range []string{"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"} {
				if f(tag) == "1" {
					tage |= 1 << i
				}
			}
			return aus.Fuege("gtfs_kalender", q, version, f("service_id"), tage, datum(f("start_date")), datum(f("end_date")))
		}},
		{"calendar_dates.txt", func(f func(string) string) error {
			return aus.Fuege("gtfs_kalender_ausnahme", q, version, f("service_id"), datum(f("date")), uint8(zahl(f("exception_type"))))
		}},
	}
	for _, s := range schritte {
		if err := lies(s.datei, s.zeile); err != nil {
			return err
		}
	}
	if k.Verlaeufe {
		if err := Verlaeufe(r, q, version, aus); err != nil {
			return err
		}
	}
	if err := aus.Fuege("gtfs_version", q, d.Strom, version, d.Zeit, d.Meta["etag"], groesse); err != nil {
		return err
	}
	g.mu.Lock()
	g.bekannte[schluessel] = true
	g.mu.Unlock()
	return nil
}

// Verlaeufe liest die Verläufe der Fahrten eines GTFS-Zips: je Fahrt mit shape_id eine Zeile in gtfs_fahrtverlauf,
// je Punkt aus shapes.txt eine Zeile in gtfs_verlaufpunkt. Ohne shapes.txt passiert nichts.
func Verlaeufe(r *zip.Reader, quelle, version string, aus Ausgabe) error {
	if err := leseCSV(r, "trips.txt", func(f func(string) string) error {
		if s := f("shape_id"); s != "" {
			return aus.Fuege("gtfs_fahrtverlauf", quelle, version, f("trip_id"), s)
		}
		return nil
	}); err != nil {
		return err
	}
	return leseCSV(r, "shapes.txt", func(f func(string) string) error {
		return aus.Fuege("gtfs_verlaufpunkt", quelle, version, f("shape_id"), uint32(zahl(f("shape_pt_sequence"))), float32(kommazahl(f("shape_pt_lat"))), float32(kommazahl(f("shape_pt_lon"))))
	})
}

// GTFSVersion ist die Version eines GTFS-Zips, wie der Verarbeiter sie vergibt.
func GTFSVersion(inhalt []byte) string {
	v, _ := gtfsFassung(inhalt)
	return v
}

// gtfsFassung liefert Version und Größe eines GTFS-Zips aus dem, was darin steht: Name, Prüfsumme und Länge jeder Datei,
// wie das Verzeichnis des Zips sie nennt. Der Rohspeicher gibt ein Zip nach dem Ablegen inhaltsgleich, aber neu gepackt
// zurück; ein Hash der gepackten Bytes vergab beim Neuaufbau darum andere Versionen (#39). Ohne lesbares Verzeichnis gilt
// der Hash der Bytes.
func gtfsFassung(inhalt []byte) (version string, groesse uint64) {
	h := sha256.New()
	r, err := zip.NewReader(bytes.NewReader(inhalt), int64(len(inhalt)))
	if err != nil {
		h.Write(inhalt)
		return hex.EncodeToString(h.Sum(nil)[:8]), uint64(len(inhalt))
	}
	dateien := slices.Clone(r.File)
	slices.SortStableFunc(dateien, func(a, b *zip.File) int { return strings.Compare(a.Name, b.Name) })
	for _, f := range dateien {
		fmt.Fprintf(h, "%q %08x %d\n", f.Name, f.CRC32, f.UncompressedSize64)
		groesse += f.UncompressedSize64
	}
	return hex.EncodeToString(h.Sum(nil)[:8]), groesse
}

// leseCSV ruft zeile für jede Datenzeile der Datei auf. Fehlt die Datei, passiert nichts.
func leseCSV(r *zip.Reader, name string, zeile func(f func(string) string) error) error {
	var datei *zip.File
	for _, f := range r.File {
		if f.Name == name || strings.HasSuffix(f.Name, "/"+name) {
			datei = f
			break
		}
	}
	if datei == nil {
		return nil
	}
	rc, err := datei.Open()
	if err != nil {
		return fmt.Errorf("%s im GTFS-Zip lässt sich nicht öffnen: %w", name, err)
	}
	defer rc.Close()
	c := csv.NewReader(rc)
	c.FieldsPerRecord = -1
	c.LazyQuotes = true
	c.ReuseRecord = true
	kopf, err := c.Read()
	if err != nil {
		return fmt.Errorf("%s im GTFS-Zip hat keinen lesbaren Kopf: %w", name, err)
	}
	spalte := map[string]int{}
	for i, n := range kopf {
		spalte[strings.TrimSpace(strings.TrimPrefix(n, "\xef\xbb\xbf"))] = i
	}
	for nr := 2; ; nr++ {
		rec, err := c.Read()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%s Zeile %d: %w", name, nr, err)
		}
		f := func(n string) string {
			if i, ok := spalte[n]; ok && i < len(rec) {
				return strings.TrimSpace(rec[i])
			}
			return ""
		}
		if err := zeile(f); err != nil {
			return err
		}
	}
}

func zahl(s string) int64 {
	n, _ := strconv.ParseInt(s, 10, 64)
	return n
}

func kommazahl(s string) float64 {
	f, _ := strconv.ParseFloat(s, 64)
	return f
}

// uhrzeit liest HH:MM:SS (auch über 24 Uhr) als Sekunden ab Mitternacht; leer ergibt NULL.
func uhrzeit(s string) *int32 {
	teile := strings.Split(s, ":")
	if len(teile) != 3 {
		return nil
	}
	h, e1 := strconv.Atoi(teile[0])
	m, e2 := strconv.Atoi(teile[1])
	sek, e3 := strconv.Atoi(teile[2])
	if e1 != nil || e2 != nil || e3 != nil {
		return nil
	}
	return zeiger(int32(h*3600 + m*60 + sek))
}

// datum liest JJJJMMTT; ungültig ergibt den 01.01.1970.
func datum(s string) time.Time {
	t, err := time.Parse("20060102", s)
	if err != nil {
		return time.Unix(0, 0).UTC()
	}
	return t
}
