package rekonstruktion

import (
	"bufio"
	"cmp"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/gleise"
)

// Verläufe der Fahrzeugkarte: je Paar von Stationen die Linie auf den Gleisen (Streckendatei des Dienstes gleise) oder
// auf der Straße (Dienst strassen), je Stufe vereinfacht, so kodiert wie in der Datei (Polyline, Genauigkeit 1e-5).
// Kodiert gehalten, weil die Antworten sie kodiert weitergeben; nur die Richtung wird bei Bedarf umgedreht.

// wegNetz hält die Verläufe einer Streckendatei, sortiert nach dem Paar der Stationen (kleinere zuerst). Alle Verläufe
// liegen am Stück in daten (je Paar anzahl Stufen hintereinander, grenzen dazwischen): die Straßendatei hat rund
// 770.000 Paare, als einzelne Zeichenketten kosteten sie 104 statt 73 MB.
type wegNetz struct {
	schluessel []uint64 // min<<32 | max der Stationen
	daten      []byte
	grenzen    []uint32 // len(schluessel)*anzahl + 1
	anzahl     int      // Stufen je Paar (fehlende Stufen wiederholen die gröbste vorhandene)
	// Tempo je Paar in Richtung der Datei: je Lauf Meter (uvarint) und km/h (ein Byte); leer ohne Tempo
	tempo        []byte
	tempoGrenzen []uint32 // len(schluessel) + 1
}

// paarSchluessel: von<<32 | nach, in der Richtung der Datei. Ein Paar steht einmal (gilt für beide Richtungen) oder, wo
// die Rückrichtung einen eigenen Verlauf hat (Einbahnstraßen, getrennte Fahrbahnen), je Richtung einmal.
func paarSchluessel(x, y int32) uint64 { return uint64(uint32(x))<<32 | uint64(uint32(y)) }

// suche liefert den Eintrag für x nach y und ob er umgedreht werden muss: zuerst der eigene der Richtung, sonst der
// der Gegenrichtung.
func (n *wegNetz) suche(x, y int32) (int, bool, bool) {
	if i, ok := slices.BinarySearch(n.schluessel, paarSchluessel(x, y)); ok {
		return i, false, true
	}
	if i, ok := slices.BinarySearch(n.schluessel, paarSchluessel(y, x)); ok {
		return i, true, true
	}
	return 0, false, false
}

// liesStrecken ruft f für jede Strecke der Datei auf, ohne die ganze Datei im Speicher zu halten, und liefert die
// Toleranzen der Stufen.
func liesStrecken(pfad string, f func(gleise.Strecke)) ([]float64, error) {
	d, err := os.Open(pfad)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	var r io.Reader = d
	if strings.HasSuffix(pfad, ".gz") {
		g, err := gzip.NewReader(d)
		if err != nil {
			return nil, err
		}
		defer g.Close()
		r = g
	}
	dec := json.NewDecoder(bufio.NewReaderSize(r, 1<<20))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, fmt.Errorf("Streckendatei %s beginnt nicht mit einem JSON-Objekt", pfad)
	}
	var toleranzen []float64
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, err
		}
		switch t {
		case "toleranzen_m":
			if err := dec.Decode(&toleranzen); err != nil {
				return nil, err
			}
		case "strecken":
			if t, err := dec.Token(); err != nil || t != json.Delim('[') {
				return nil, fmt.Errorf("Streckendatei %s: strecken ist keine Liste", pfad)
			}
			for dec.More() {
				var s gleise.Strecke
				if err := dec.Decode(&s); err != nil {
					return nil, err
				}
				f(s)
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
		default:
			var weg json.RawMessage
			if err := dec.Decode(&weg); err != nil {
				return nil, err
			}
		}
	}
	return toleranzen, nil
}

// neuesWegNetz liest eine Streckendatei für den Fahrplan p; nil, wenn sie fehlt oder unlesbar ist.
func neuesWegNetz(p *Fahrplan, pfad string, log func(msg string, args ...any)) *wegNetz {
	if pfad == "" {
		return nil
	}
	type eintrag struct {
		k      uint64
		stufen []uint32  // Anfang je Stufe in roh, dazu das Ende
		tempo  [2]uint32 // Anfang und Ende in tempoRoh
	}
	var l []eintrag
	var roh, tempoRoh []byte
	toleranzen, err := liesStrecken(pfad, func(s gleise.Strecke) {
		x, okX := p.HaltNach[s.Von]
		y, okY := p.HaltNach[s.Nach]
		if !okX || !okY || len(s.Stufen) == 0 {
			return
		}
		x, y = ort(p, x), ort(p, y)
		if x == y {
			return
		}
		e := eintrag{k: paarSchluessel(x, y)}
		for _, st := range s.Stufen {
			e.stufen = append(e.stufen, uint32(len(roh)))
			roh = append(roh, st...)
		}
		e.stufen = append(e.stufen, uint32(len(roh)))
		e.tempo[0] = uint32(len(tempoRoh))
		tempoRoh = packeTempo(tempoRoh, s.Tempo)
		e.tempo[1] = uint32(len(tempoRoh))
		l = append(l, e)
	})
	if err != nil {
		log("Streckendatei für die Fahrzeugkarte nicht lesbar; die Fahrzeuge fahren dort auf der Luftlinie", "datei", pfad, "fehler", err)
		return nil
	}
	slices.SortStableFunc(l, func(a, b eintrag) int { return cmp.Compare(a.k, b.k) })
	l = slices.CompactFunc(l, func(a, b eintrag) bool { return a.k == b.k }) // ein Paar zweimal: das erste gilt
	n := &wegNetz{schluessel: make([]uint64, len(l)), anzahl: max(1, len(toleranzen))}
	for _, e := range l {
		n.anzahl = max(n.anzahl, len(e.stufen)-1)
	}
	n.grenzen = make([]uint32, 0, len(l)*n.anzahl+1)
	n.daten = make([]byte, 0, len(roh))
	n.tempoGrenzen = make([]uint32, 0, len(l)+1)
	n.tempo = make([]byte, 0, len(tempoRoh))
	for i, e := range l {
		n.schluessel[i] = e.k
		n.tempoGrenzen = append(n.tempoGrenzen, uint32(len(n.tempo)))
		n.tempo = append(n.tempo, tempoRoh[e.tempo[0]:e.tempo[1]]...)
		for k := range n.anzahl {
			k = min(k, len(e.stufen)-2)
			n.grenzen = append(n.grenzen, uint32(len(n.daten)))
			n.daten = append(n.daten, roh[e.stufen[k]:e.stufen[k+1]]...)
		}
	}
	n.grenzen = append(n.grenzen, uint32(len(n.daten)))
	n.tempoGrenzen = append(n.tempoGrenzen, uint32(len(n.tempo)))
	return n
}

// punkte liefert den Verlauf von x nach y in Stufe stufe (die gröbste, wenn stufe darüber liegt), sonst false.
func (n *wegNetz) punkte(x, y int32, stufe int) ([]gleise.Punkt, bool) {
	if n == nil {
		return nil, false
	}
	i, umdrehen, ok := n.suche(x, y)
	if !ok {
		return nil, false
	}
	j := i*n.anzahl + max(0, min(stufe, n.anzahl-1))
	pk, err := gleise.Dekodiere(string(n.daten[n.grenzen[j]:n.grenzen[j+1]]))
	if err != nil || len(pk) < 2 {
		return nil, false
	}
	if umdrehen {
		slices.Reverse(pk)
	}
	return pk, true
}

// packeTempo hängt die Läufe einer Strecke (Meter und km/h im Wechsel) an b: je Lauf Meter als uvarint und km/h als ein
// Byte. Unvollständige oder unsinnige Listen fallen weg (Strecke ohne Tempo).
func packeTempo(b []byte, liste []int) []byte {
	if len(liste) < 2 || len(liste)%2 != 0 {
		return b
	}
	for i := 0; i < len(liste); i += 2 {
		if liste[i] < 0 || liste[i+1] < 1 || liste[i+1] > 255 {
			return b
		}
	}
	for i := 0; i < len(liste); i += 2 {
		b = binary.AppendUvarint(b, uint64(liste[i]))
		b = append(b, byte(liste[i+1]))
	}
	return b
}

// laeufe hängt das Tempo von x nach y an aus (in Fahrtrichtung); false, wenn das Paar fehlt oder kein Tempo hat.
func (n *wegNetz) laeufe(x, y int32, aus []gleise.Lauf) ([]gleise.Lauf, bool) {
	if n == nil || len(n.tempoGrenzen) == 0 {
		return aus, false
	}
	i, umdrehen, ok := n.suche(x, y)
	if !ok {
		return aus, false
	}
	b := n.tempo[n.tempoGrenzen[i]:n.tempoGrenzen[i+1]]
	if len(b) == 0 {
		return aus, false
	}
	anfang := len(aus)
	for len(b) > 0 {
		m, k := binary.Uvarint(b)
		if k <= 0 || k >= len(b) {
			return aus[:anfang], false
		}
		aus = append(aus, gleise.Lauf{Meter: float64(m), Kmh: b[k]})
		b = b[k+1:]
	}
	if umdrehen {
		slices.Reverse(aus[anfang:])
	}
	return aus, true
}

// tempo liefert das Tempo über die Stationen kette (in Fahrtrichtung) für die Antwort: Meter und km/h im Wechsel,
// gleiche Geschwindigkeiten an den Grenzen der Paare zusammengefasst. nil, wenn einem Paar das Tempo fehlt (die Seite
// bewegt das Fahrzeug dann wie ohne Tempo).
func (w *fahrzeugWege) tempo(kette []int32, klasse string) []int {
	netz, _ := w.netzFuer(klasse)
	if netz == nil || len(kette) < 2 {
		return nil
	}
	var l []gleise.Lauf
	for i := 1; i < len(kette); i++ {
		var ok bool
		if l, ok = netz.laeufe(kette[i-1], kette[i], l); !ok {
			return nil
		}
	}
	return gleise.TempoListe(gleise.FasseLaeufe(l, 0))
}

// bytes schätzt den Speicher des Netzes.
func (n *wegNetz) bytes() int64 {
	if n == nil {
		return 0
	}
	return int64(len(n.schluessel))*9 + int64(len(n.grenzen))*4 + int64(len(n.daten)) + int64(len(n.tempoGrenzen))*4 + int64(len(n.tempo))
}

// fahrzeugWege sind die Verläufe beider Dateien zu einem Fahrplan.
type fahrzeugWege struct {
	p       *Fahrplan
	gleis   *wegNetz
	strasse *wegNetz
	// Stand der Dateien, aus denen sie stammen
	gleisStand, strasseStand dateiStand
}

// Art eines Verlaufs in den Antworten.
const (
	wegGleis     = "gleis"
	wegStrasse   = "strasse"
	wegLuftlinie = "luftlinie"
	wegGemischt  = "gemischt" // teils auf Gleis oder Straße, teils Luftlinie
)

// netzFuer wählt die Datei zur Verkehrsklasse: Busse auf Straßen, Bahnen auf Gleisen, sonst keine.
func (w *fahrzeugWege) netzFuer(klasse string) (*wegNetz, string) {
	switch klasse {
	case "bus":
		return w.strasse, wegStrasse
	case "zug", "sbahn", "stadtbahn":
		return w.gleis, wegGleis
	}
	return nil, ""
}

// verlauf setzt den Verlauf über die Stationen kette (in Fahrtrichtung) zusammen. Paare ohne Verlauf in der Datei
// gehen als Großkreis zwischen den Stationen ein.
func (w *fahrzeugWege) verlauf(p *Fahrplan, kette []int32, klasse string, stufe int) ([]gleise.Punkt, string) {
	netz, art := w.netzFuer(klasse)
	var aus []gleise.Punkt
	gefunden, fehlt := 0, 0
	for i := 1; i < len(kette); i++ {
		x, y := kette[i-1], kette[i]
		teil, ok := netz.punkte(x, y, stufe)
		if ok {
			gefunden++
		} else {
			fehlt++
			a, b := p.Halte[x], p.Halte[y]
			teil = grosskreis(gleise.Punkt{a.Lat, a.Lon}, gleise.Punkt{b.Lat, b.Lon})
		}
		if len(aus) > 0 {
			teil = teil[1:] // Anschlusspunkt nicht doppelt
		}
		aus = append(aus, teil...)
	}
	if len(aus) == 0 { // Halt an derselben Station: ein Punkt
		h := p.Halte[kette[0]]
		aus = []gleise.Punkt{{h.Lat, h.Lon}, {h.Lat, h.Lon}}
	}
	switch {
	case fehlt == 0 && gefunden > 0:
		return aus, art
	case gefunden == 0:
		return aus, wegLuftlinie
	}
	return aus, wegGemischt
}

// grosskreisSchritt: so lang sind die Stücke des Großkreises zwischen zwei Halten ohne bekannten Verlauf.
const grosskreisSchritt = 20000.0

// grosskreis liefert Punkte auf dem Großkreis von a nach b, alle grosskreisSchritt Meter einer.
func grosskreis(a, b gleise.Punkt) []gleise.Punkt {
	d := entfernung(a[0], a[1], b[0], b[1])
	n := int(d / grosskreisSchritt)
	if n < 1 {
		return []gleise.Punkt{a, b}
	}
	rad := math.Pi / 180
	la1, lo1, la2, lo2 := a[0]*rad, a[1]*rad, b[0]*rad, b[1]*rad
	x1, y1, z1 := math.Cos(la1)*math.Cos(lo1), math.Cos(la1)*math.Sin(lo1), math.Sin(la1)
	x2, y2, z2 := math.Cos(la2)*math.Cos(lo2), math.Cos(la2)*math.Sin(lo2), math.Sin(la2)
	winkel := math.Acos(max(-1, min(1, x1*x2+y1*y2+z1*z2)))
	aus := []gleise.Punkt{a}
	for i := 1; i <= n; i++ {
		f := float64(i) / float64(n+1)
		s1, s2 := math.Sin((1-f)*winkel)/math.Sin(winkel), math.Sin(f*winkel)/math.Sin(winkel)
		x, y, z := s1*x1+s2*x2, s1*y1+s2*y2, s1*z1+s2*z2
		aus = append(aus, gleise.Punkt{math.Atan2(z, math.Hypot(x, y)) / rad, math.Atan2(y, x) / rad})
	}
	return append(aus, b)
}

// punktBei liefert den Punkt beim Anteil anteil (0 bis 1) der Länge eines Verlaufs, gemessen entlang der Linie. So
// rechnet auch die Seite, wenn sie ein Fahrzeug zwischen zwei Ständen bewegt.
func punktBei(v []gleise.Punkt, anteil float64) gleise.Punkt {
	if len(v) == 0 {
		return gleise.Punkt{}
	}
	if anteil <= 0 || len(v) == 1 {
		return v[0]
	}
	if anteil >= 1 {
		return v[len(v)-1]
	}
	var gesamt float64
	for i := 1; i < len(v); i++ {
		gesamt += entfernung(v[i-1][0], v[i-1][1], v[i][0], v[i][1])
	}
	ziel := anteil * gesamt
	for i := 1; i < len(v); i++ {
		m := entfernung(v[i-1][0], v[i-1][1], v[i][0], v[i][1])
		if ziel <= m && m > 0 {
			f := ziel / m
			return gleise.Punkt{v[i-1][0] + f*(v[i][0]-v[i-1][0]), v[i-1][1] + f*(v[i][1]-v[i-1][1])}
		}
		ziel -= m
	}
	return v[len(v)-1]
}

// wegeLaden hält das Laden der Verläufe: je Fahrplan einmal gelesen, die ersten Anfragen warten darauf. Danach prüft
// fahrzeugWegeVon alle auskunft.karte_gleise_pruefen, ob eine Datei neu ist, und liest sie im Hintergrund.
type wegeLaden struct {
	mu       sync.Mutex
	p        *Fahrplan
	fertig   chan struct{}
	w        *fahrzeugWege
	geprueft time.Time
	liest    chan struct{} // offen, solange jemand eine neue Datei liest, sonst nil
}

// dateiStand erkennt eine neue Datei an Zeitstempel und Größe; leer, wenn sie fehlt.
type dateiStand struct {
	zeit  time.Time
	bytes int64
}

func dateiStandVon(pfad string) dateiStand {
	if pfad == "" {
		return dateiStand{}
	}
	info, err := os.Stat(pfad)
	if err != nil {
		return dateiStand{}
	}
	return dateiStand{info.ModTime(), info.Size()}
}

// liesFahrzeugWege liest die Dateien, deren Stand von dem in alt abweicht, und übernimmt sonst das Netz aus alt. Fehlt
// eine Datei jetzt oder ist sie nicht lesbar (etwa halb kopiert), bleibt ihr bisheriges Netz. Der Stand entsteht vor dem
// Lesen: Ändert sich die Datei währenddessen, fällt das bei der nächsten Prüfung auf.
func (a *Auskunft) liesFahrzeugWege(p *Fahrplan, alt *fahrzeugWege) *fahrzeugWege {
	start := time.Now()
	w := &fahrzeugWege{p: p}
	if alt != nil {
		*w = *alt
	}
	lies := func(pfad string, netz **wegNetz, stand *dateiStand) {
		jetzt := dateiStandVon(pfad)
		if alt != nil && (jetzt == *stand || jetzt == dateiStand{}) {
			return
		}
		*stand = jetzt
		if n := neuesWegNetz(p, pfad, a.log.Warn); n != nil {
			*netz = n
		}
	}
	lies(a.e.KarteStreckenDatei, &w.gleis, &w.gleisStand)
	lies(a.e.KarteStrassenDatei, &w.strasse, &w.strasseStand)
	a.log.Info("Verläufe der Fahrzeugkarte gelesen", "gleis_paare", w.gleis.anzahlPaare(), "strassen_paare", w.strasse.anzahlPaare(),
		"mb", (w.gleis.bytes()+w.strasse.bytes())>>20, "sekunden", time.Since(start).Seconds())
	return w
}

// liesWegeSicher ist liesFahrzeugWege in einer eigenen Goroutine: Stürzt es ab, bleiben die bisherigen Verläufe (alt) oder keine, und
// weil ihr Stand nicht zur Datei passt, liest die nächste Prüfung (auskunft.karte_gleise_pruefen) sie noch einmal.
func (a *Auskunft) liesWegeSicher(p *Fahrplan, alt *fahrzeugWege) (w *fahrzeugWege) {
	var err error
	defer func() {
		if err == nil {
			return
		}
		if w = alt; w == nil {
			w = &fahrzeugWege{p: p}
		}
	}()
	defer a.fange("Lesen der Verläufe", &err)
	return a.liesFahrzeugWege(p, alt)
}

// fahrzeugWegeVon liefert die Verläufe zum Fahrplan p und liest sie beim ersten Aufruf (beide Dateien, einige Sekunden).
// Liegt später eine neue Datei da, gelten die bisherigen Verläufe weiter, bis die neue gelesen ist.
func (a *Auskunft) fahrzeugWegeVon(p *Fahrplan) *fahrzeugWege {
	l := &a.fahrzeuge.wege
	l.mu.Lock()
	switch {
	case l.p != p && !a.istGeltend(p): // eine Anfrage von vor dem Wechsel: Sie holt die alten Wege nicht zurück
		l.mu.Unlock()
		return &fahrzeugWege{p: p}
	case l.p != p:
		l.p, l.fertig, l.w, l.geprueft = p, make(chan struct{}), nil, time.Now()
		fertig := l.fertig
		go func() {
			defer close(fertig)
			w := a.liesWegeSicher(p, nil)
			l.mu.Lock()
			if l.p == p {
				l.w = w
			}
			l.mu.Unlock()
			a.wegeNeu(nil, w)
		}()
	case l.w != nil && l.liest == nil && time.Since(l.geprueft) >= a.e.KarteGleisePruefen.D():
		l.geprueft = time.Now()
		if w := l.w; w.veraltet(a.e.KarteStreckenDatei, a.e.KarteStrassenDatei) {
			gelesen := make(chan struct{})
			l.liest = gelesen
			go func() {
				defer close(gelesen)
				neu := a.liesWegeSicher(p, w)
				l.mu.Lock()
				if l.p == p {
					l.w = neu
				}
				l.mu.Unlock()
				a.wegeNeu(w, neu)
				// Stände und Kacheln vergangener Zeitpunkte zeigen sonst weiter die alten Verläufe und halten sie im Speicher
				a.fahrzeuge.alt.Leere()
				a.fahrzeuge.kacheln.Leere()
				l.mu.Lock()
				l.liest = nil
				l.mu.Unlock()
			}()
		}
	}
	fertig := l.fertig
	l.mu.Unlock()
	<-fertig
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.w == nil || l.w.p != p {
		return &fahrzeugWege{p: p}
	}
	return l.w
}

// neueFahrzeugWege ist fahrzeugWegeVon für alles, was lange gilt: Liegt eine neue Datei da, wartet es, bis sie gelesen ist. Alle
// warten auf dasselbe Lesen. Für den laufenden Stand taugt das nicht, er kommt in ein paar Sekunden ohnehin neu.
func (a *Auskunft) neueFahrzeugWege(ctx context.Context, p *Fahrplan) (*fahrzeugWege, error) {
	w := a.fahrzeugWegeVon(p)
	l := &a.fahrzeuge.wege
	l.mu.Lock()
	gelesen := l.liest
	l.mu.Unlock()
	if gelesen == nil {
		return w, nil
	}
	select {
	case <-gelesen:
		return a.fahrzeugWegeVon(p), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// wegeNeu meldet geladene Verläufe als Beiwerk: Sie bestimmen auch, wo ein Fahrzeug steht und in welcher Kachel.
func (a *Auskunft) wegeNeu(alt, neu *fahrzeugWege) {
	if alt == nil {
		alt = &fahrzeugWege{}
	}
	if a.istGeltend(neu.p) && (neu.gleis != alt.gleis || neu.strasse != alt.strasse) {
		a.BeiwerkNeu()
	}
}

// fehlen meldet, ob eine eingestellte Datei noch nie lesbar war.
func (w *fahrzeugWege) fehlen(e einstellungen.Auskunft) bool {
	return e.KarteStreckenDatei != "" && w.gleis == nil || e.KarteStrassenDatei != "" && w.strasse == nil
}

// veraltet sagt, ob eine der Dateien da ist und einen anderen Stand hat als beim Lesen.
func (w *fahrzeugWege) veraltet(gleis, strasse string) bool {
	return neueDatei(gleis, w.gleisStand) || neueDatei(strasse, w.strasseStand)
}

func neueDatei(pfad string, gelesen dateiStand) bool {
	jetzt := dateiStandVon(pfad)
	return jetzt != dateiStand{} && jetzt != gelesen
}

func (n *wegNetz) anzahlPaare() int {
	if n == nil {
		return 0
	}
	return len(n.schluessel)
}

// wegName ist der Schlüssel eines Verlaufs in einer Antwort: Art der Datei und die Stationen der Kette (Index im
// Fahrplan, Basis 36). Gleich in allen Kacheln eines Stands.
func wegName(netz string, kette []int32) string {
	var b strings.Builder
	switch netz {
	case wegGleis:
		b.WriteByte('g')
	case wegStrasse:
		b.WriteByte('s')
	default:
		b.WriteByte('l')
	}
	for i, h := range kette {
		if i > 0 {
			b.WriteByte('.')
		}
		b.WriteString(strconv.FormatInt(int64(h), 36))
	}
	return b.String()
}
