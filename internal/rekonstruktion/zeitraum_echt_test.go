package rekonstruktion

import (
	"context"
	"math/rand/v2"
	"testing"
	"time"
)

// Der Beginn der Aufzeichnung ist der erste Abruf der gefragten Quellen, auch wenn eine andere Tage vor ihnen beginnt. Nur mit
// FS_TEST_CLICKHOUSE.
func TestAufzeichnungsbeginnEcht(t *testing.T) {
	z := neuerZufallstag(t, "fahrtenschreiber_test_zeitraum", 0, rand.New(rand.NewPCG(1, 2)))
	q := CHQuelle{CH: z.ch}
	beginn := func(quellen ...string) time.Time {
		t.Helper()
		ab, err := q.Aufzeichnungsbeginn(context.Background(), quellen)
		if err != nil {
			t.Fatal(err)
		}
		return ab.UTC()
	}
	if ab := beginn("frueh"); ab.Year() >= 2000 {
		t.Errorf("ohne Zeilen: %v", ab)
	}
	schreibe := func(quelle string, tag Datum, um time.Time) {
		var zeit *time.Time
		var v *int32
		z.schreibe("echtzeit_aenderung", quelle, um, um, tag.Zeit(), "T", "r", uint32(1), "H", zeit, v, zeit, v, uint8(0), uint8(0))
	}
	frueh, spaet := testTag.Zeit().Add(5*time.Hour), (testTag + 9).Zeit().Add(7*time.Hour)
	schreibe("frueh", testTag, frueh)
	schreibe("frueh", testTag+9, spaet.Add(-time.Hour))
	schreibe("spaet", testTag+9, spaet)
	schreibe("spaet", testTag+10, spaet.Add(24*time.Hour))
	z.trageEin()
	for quelle, soll := range map[string]time.Time{"frueh": frueh, "spaet": spaet} {
		if ab := beginn(quelle); !ab.Equal(soll) {
			t.Errorf("%s: %v, erwartet %v", quelle, ab, soll)
		}
	}
	if ab := beginn("spaet", "frueh"); !ab.Equal(frueh) {
		t.Errorf("beide: %v, erwartet %v", ab, frueh)
	}
}
