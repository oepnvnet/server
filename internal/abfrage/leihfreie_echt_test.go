package abfrage

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
)

var abfrageTestLeihen = datenbank.Benenne("test_leihen_entfernen")

// Ein Rad, das fünf Tage unbewegt steht, zählt; wer verschwand, reserviert ist oder dessen Feed seit über einem Tag
// schweigt, nicht. Danach liest die Karte nur neue Zeilen, auch die einer Quelle, die hinterherläuft. Läuft nur mit
// FS_TEST_CLICKHOUSE und FS_TEST_CLICKHOUSE_PASSWORT.
func TestLeihBestandLangeStehendEcht(t *testing.T) {
	adresse := os.Getenv("FS_TEST_CLICKHOUSE")
	if adresse == "" {
		t.Skip("FS_TEST_CLICKHOUSE nicht gesetzt")
	}
	ctx := context.Background()
	ce := einstellungen.Vorgaben().ClickHouse
	ce.Adresse, ce.Datenbank = adresse, fmt.Sprintf("fahrtenschreiber_test_leihen_%d", time.Now().UnixNano())
	ch, err := datenbank.Verbinde(ctx, ce, os.Getenv("FS_TEST_CLICKHOUSE_PASSWORT"))
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Schliesse()
	defer ch.Zeilen(ctx, abfrageTestLeihen, "DROP DATABASE "+ce.Datenbank+" SYNC") // liefert keine Zeilen, der Fehler EOF zählt nicht
	jetzt := time.Date(2031, 4, 20, 12, 0, 0, 0, time.UTC)
	zeile := func(quelle, system, id string, vor time.Duration, vorhanden, reserviert uint8) []any {
		lat, lon := 50.936, 6.948
		return []any{quelle, system, id, jetzt.Add(-vor), (*time.Time)(nil), vorhanden, &lat, &lon, reserviert, uint8(0), "bike", (*float32)(nil), (*float32)(nil), "", (*time.Time)(nil)}
	}
	schreibe := func(z ...[]any) {
		if err := ch.Schreibe(ctx, "gbfs_fahrzeug", z); err != nil {
			t.Fatal(err)
		}
	}
	const tag = 24 * time.Hour
	schreibe(zeile("gbfs_de", "nextbike", "steht", 5*tag, 1, 0),
		zeile("gbfs_de", "nextbike", "weg", 5*tag, 1, 0), zeile("gbfs_de", "nextbike", "weg", 4*tag, 0, 0),
		zeile("gbfs_de", "nextbike", "reserviert", 5*tag, 1, 0), zeile("gbfs_de", "nextbike", "reserviert", time.Hour, 1, 1),
		zeile("gbfs_de", "nextbike", "zu alt", 20*tag, 1, 0),
		zeile("gbfs_de", "stumm", "a", 2*tag, 1, 0),
		zeile("callabike", "callabike", "c", 10*time.Hour, 1, 0))
	v, _ := LadeVerzeichnis(einstellungen.Vorgaben().Editor, vorgabeGattungen)
	d := NeuerDienst(v, ch, einstellungen.Vorgaben().Editor)
	d.jetzt = func() time.Time { return jetzt }
	karte := func() string {
		t.Helper()
		if _, err := d.leihKacheln(ctx); err != nil {
			t.Fatal(err)
		}
		var ist []string
		for _, x := range d.leih.freie {
			if d.leih.stumm(x.system, jetzt) {
				continue
			}
			ist = append(ist, fmt.Sprintf("%s %s", x.system, jetzt.Sub(x.zeit)))
		}
		slices.Sort(ist)
		return strings.Join(ist, ", ")
	}
	if s := karte(); s != "callabike 10h0m0s, nextbike 120h0m0s" {
		t.Fatalf("Karte: %s", s)
	}
	b, err := d.LeihPunkt(ctx, Leihfrage{Zeit: jetzt.Format(time.RFC3339), Lat: 50.936, Lon: 6.948})
	if err != nil || b.Gesamt != 2 {
		t.Fatalf("Umkreis: %+v %v", b, err)
	}
	if b, err = d.LeihPunkt(ctx, Leihfrage{Zeit: jetzt.Add(-3 * time.Hour).Format(time.RFC3339), Lat: 50.936, Lon: 6.948}); err != nil || b.Gesamt != 1 {
		t.Fatalf("drei Stunden früher schwieg nextbike seit vier Tagen, es bleibt callabike: %+v %v", b, err)
	}
	// Nachlesen: das stehende Rad fährt los, ein neues kommt, die zweite Quelle holt Zeilen nach, die älter sind als der Stand der ersten
	schreibe(zeile("gbfs_de", "nextbike", "steht", 0, 0, 0), zeile("gbfs_de", "nextbike", "neu", 0, 1, 0), zeile("callabike", "callabike", "d", 9*time.Hour, 1, 0))
	jetzt = jetzt.Add(leihAlter)
	if s := karte(); s != "callabike 10h5m0s, callabike 9h5m0s, nextbike 5m0s" {
		t.Fatalf("Karte nach dem Nachlesen: %s", s)
	}
	// Dass „c“ schon vor neuneinhalb Stunden verschwand, kommt erst jetzt an; das jüngere „d“ ist längst gelesen
	schreibe(zeile("callabike", "callabike", "c", 9*time.Hour+30*time.Minute, 0, 0))
	if s := karte(); s != "callabike 10h5m0s, callabike 9h5m0s, nextbike 5m0s" {
		t.Fatalf("vor der nächsten Auffrischung: %s", s)
	}
	jetzt = jetzt.Add(leihAlter)
	if s := karte(); s != "callabike 9h10m0s, nextbike 10m0s" {
		t.Fatalf("Karte nach einer verspäteten Zeile: %s", s)
	}
	// ein Feed, der wieder spricht, bringt auch die Räder zurück, die sich nicht bewegt haben
	schreibe(zeile("gbfs_de", "stumm", "b", 0, 1, 0))
	jetzt = jetzt.Add(leihAlter)
	if s := karte(); s != "callabike 9h15m0s, nextbike 15m0s, stumm 48h15m0s, stumm 5m0s" {
		t.Fatalf("Karte nach dem Schweigen eines Feeds: %s", s)
	}
}
