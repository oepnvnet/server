package verarbeitung

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oepnvnet/server/internal/rohspeicher"
)

// Phaenologie liest die Sofortmelder des DWD: die Liste der Meldestationen (Orte, Semikolon, Latin-1) und je Pflanze
// die Eintrittsdaten der Phasen. Geschrieben werden herbstliche Blattverfärbung (Phase 31) und Blattfall (32) als
// Ereignis über den Tag an der Station; den Ort nimmt der Parser aus der zuletzt gelesenen Stationsliste.
type Phaenologie struct {
	umweltBasis
	mu        sync.Mutex
	stationen map[string][2]float32
}

func NeuPhaenologie() *Phaenologie { return &Phaenologie{stationen: map[string][2]float32{}} }

var phaenoPhasen = map[string]string{"31": "laubfaerbung", "32": "laubfall"}

func (p *Phaenologie) Verarbeite(k Kontext, aus Ausgabe) error {
	d := k.Datensatz
	if d.Art != rohspeicher.ArtAntwort || len(d.Inhalt) == 0 {
		return nil
	}
	abgerufen := sekunde(d.Zeit)
	zeilen := strings.Split(latin1(d.Inhalt), "\n")
	if len(zeilen) == 0 {
		return nil
	}
	kopf := strings.Split(zeilen[0], ";")
	for i := range kopf {
		kopf[i] = strings.TrimSpace(kopf[i])
	}
	if len(kopf) > 3 && kopf[0] == "Stations_id" && strings.HasPrefix(kopf[2], "geograph.Breite") {
		return p.stationsliste(k.Quelle, zeilen[1:], abgerufen, aus)
	}
	if len(kopf) < 6 || kopf[0] != "Stations_id" || kopf[4] != "Phase_id" || kopf[5] != "Eintrittsdatum" {
		return fmt.Errorf("Kopfzeile %q ist weder Stationsliste noch Sofortmelder", zeilen[0])
	}
	pflanze := strings.TrimSuffix(strings.TrimPrefix(d.Strom[strings.LastIndex(d.Strom, "/")+1:], "PH_Sofortmelder_Wildwachsende_Pflanze_"), "_akt.txt")
	p.mu.Lock()
	defer p.mu.Unlock()
	zeiten := p.fenster(abgerufen, 24*time.Hour)
	for _, z := range zeilen[1:] {
		f := strings.Split(z, ";")
		if len(f) < 6 {
			continue
		}
		for i := range f {
			f[i] = strings.TrimSpace(f[i])
		}
		art := phaenoPhasen[f[4]]
		if art == "" {
			continue
		}
		tag, err := time.Parse("20060102", f[5])
		if err != nil || !zeiten.passt(tag) {
			continue
		}
		station := strings.TrimLeft(f[0], "0")
		var lat, lon *float32
		if s, ok := p.stationen[station]; ok {
			lat, lon = &s[0], &s[1]
		}
		if err := aus.Fuege("umwelt_ereignis", k.Quelle, art, station+"|"+pflanze+"|"+f[1]+"|"+f[4], pflanze, tag, tag.AddDate(0, 0, 1),
			lat, lon, uint32(0), "", (*float32)(nil), "", map[string]string{"station": station, "objekt": f[3], "qualitaet": f[2]}, abgerufen); err != nil {
			return err
		}
	}
	return nil
}

func (p *Phaenologie) stationsliste(quelle string, zeilen []string, abgerufen time.Time, aus Ausgabe) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, z := range zeilen {
		f := strings.Split(z, ";")
		if len(f) < 5 {
			continue
		}
		for i := range f {
			f[i] = strings.TrimSpace(f[i])
		}
		lat, e1 := strconv.ParseFloat(f[2], 32)
		lon, e2 := strconv.ParseFloat(f[3], 32)
		if e1 != nil || e2 != nil {
			continue
		}
		station := strings.TrimLeft(f[0], "0")
		p.stationen[station] = [2]float32{float32(lat), float32(lon)}
		var hoehe *float32
		if h, err := strconv.ParseFloat(f[4], 32); err == nil {
			x := float32(h)
			hoehe = &x
		}
		daten := map[string]string{}
		if len(f) > 6 {
			daten["naturraumgruppe"] = f[6]
		}
		if err := aus.Fuege("umwelt_ort", quelle, station, f[1], float32(lat), float32(lon), hoehe, "", daten, abgerufen); err != nil {
			return err
		}
	}
	return nil
}
