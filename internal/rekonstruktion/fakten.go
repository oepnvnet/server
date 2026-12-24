package rekonstruktion

import (
	"time"

	"github.com/oepnvnet/server/internal/grenzen"
)

// faktenKontext enthält, was für die Zeilen der Faktentabelle ankunft eines Betriebstags gebraucht wird.
type faktenKontext struct {
	p        *Fahrplan
	z        *Zeitleiste
	tag      Datum
	zone     *time.Location
	ort      func(station int32) grenzen.Gebiet
	namen    *stationsnamen             // Halte gleichen Namens mit Stadt, nil: Namen aus dem Fahrplan
	kalender func(ags string) [3]string // Tagesart, Feiertag, Ferien
	wetter   *Wetterlage
	schwelle int16 // editor.vorlauf_schwelle in Sekunden
	jetzt    time.Time
	quelle   string
	bisSoll  int64 // vorläufige Zeilen: nur Halte mit Soll bis zu diesem Zeitpunkt (Unix); 0: alle Halte
}

// zeilen liefert je Halt der Fahrt eine Zeile für ankunft (Reihenfolge wie datenbank.Spalten["ankunft"]).
// l ist die Lage der Fahrt mit dem Wissensstand Ist.
func (k *faktenKontext) zeilen(fahrt int32, l *Lage) [][]any {
	p := k.p
	s, e := p.Positionen(fahrt)
	basis := k.tag.Basis(p.Zone)
	f := p.Fahrten[fahrt]
	li := p.Linien[f.Linie]
	klasse := Verkehrsklasse(li.Typ)
	tagZeit := k.tag.Zeit()
	fahrplan := p.Quelle + " " + p.Version
	// gtfs.de meldet Ausfälle als „alle Halte ausgelassen“, ohne Status für die Fahrt
	ausfall := l.Ausgefallen
	if l.Echtzeit && !ausfall {
		ausfall = true
		for _, b := range l.Bedient {
			if b {
				ausfall = false
				break
			}
		}
	}
	echtzeitQuelle := k.z.QuelleVon(fahrt)
	aus := make([][]any, 0, e-s)
	for i := int32(0); i < e-s; i++ {
		h := p.HaltIdx[s+i]
		st := ort(p, h)
		sollSek, ist := p.An[s+i], l.An[i]
		if i == 0 { // am ersten Halt zählt die Abfahrt
			sollSek, ist = p.Ab[s], l.Ab[0]
		}
		if k.bisSoll != 0 && basis+int64(sollSek) > k.bisSoll {
			continue
		}
		soll := time.Unix(basis+int64(sollSek), 0).UTC()
		ortszeit := soll.In(k.zone)
		var istAn *time.Time
		var verspaetung int32
		var vorlauf *int32
		status := "gefahren"
		mitEchtzeit := l.Echtzeit && !f.OhneSollzeiten
		switch {
		case f.OhneSollzeiten:
			status = "ohne_sollzeiten"
		case !l.Echtzeit:
			status = "ohne_echtzeit"
		case ausfall:
			status = "ausgefallen"
		case !l.Bedient[i]:
			status = "ausgelassen"
		default:
			t := time.Unix(ist, 0).UTC()
			istAn = &t
			verspaetung = int32(ist - soll.Unix())
		}
		echtzeit := uint8(0)
		if mitEchtzeit {
			echtzeit = 1
			if t0, ok := k.z.ErsteAbweichung(fahrt, int(i), k.schwelle); ok {
				v := int32(soll.Unix() - int64(t0))
				vorlauf = &v
			}
		}
		wochentag := uint8(ortszeit.Weekday())
		if wochentag == 0 {
			wochentag = 7
		}
		sh := p.Halte[st]
		g := k.ort(st)
		schwere, ereignis := k.wetter.Bei(g.AGS, soll.Unix())
		var tagesart [3]string
		if k.kalender != nil {
			tagesart = k.kalender(g.AGS)
		}
		lage := "unterwegs"
		switch i {
		case 0:
			lage = "start"
		case e - s - 1:
			lage = "ziel"
		}
		aus = append(aus, []any{
			tagZeit, f.ID, uint16(i), soll, istAn, verspaetung, status, echtzeit, vorlauf,
			uint8(ortszeit.Hour()), uint16(ortszeit.Hour()*60 + ortszeit.Minute()), wochentag,
			li.Name, f.Nummer, f.Ziel, klasse, li.Typ, li.Betreiber,
			sh.ID, k.namen.von(p, st), p.Halte[h].Name, float32(sh.Lat), float32(sh.Lon), g.Land,
			fahrplan, k.jetzt.UTC(), k.quelle, echtzeitQuelle, lage, g.Kreis, g.Gemeinde, g.AGS, tagesart[0], tagesart[1], tagesart[2], schwere, ereignis,
		})
	}
	return aus
}
