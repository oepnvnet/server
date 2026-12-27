package rekonstruktion

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/oepnvnet/server/internal/zwischenspeicher"
)

// Verkehrsklasse fasst route_type für die Karte zusammen: zug, sbahn, stadtbahn, bus, faehre, sonst.
func Verkehrsklasse(typ uint16) string {
	switch Verkehrsmittel(typ) {
	case "Zug":
		return "zug"
	case "S-Bahn":
		return "sbahn"
	case "U-Bahn", "Straßenbahn":
		return "stadtbahn"
	case "Bus", "O-Bus", "Rufbus":
		return "bus"
	case "Fähre":
		return "faehre"
	}
	return "sonst"
}

// klassenBit: Verkehrsklasse als Bit in der Reihenfolge von alleKlassen (Antworten der Karte).
func klassenBit(k string) uint8 {
	for i, x := range alleKlassen {
		if x == k {
			return 1 << i
		}
	}
	return 0
}

// kartenOrt ist ein Bahnhof oder Halt der Karte; Bahnsteige zählen zu ihrer Station. n zählt alle bedienten
// Halte, echt die mit Echtzeit; summe und max stammen nur aus Halten mit Echtzeit (Fahrplanzeiten ohne
// Echtzeit zählten sonst als pünktlich).
type kartenHalt struct {
	n, ausfall, echt int32
	summe            int64
	max              int64
	klassen          uint8
}

type kartenKante struct {
	n                 int32
	zuwachs, verspaet int64
	klassen           uint8
	linien            map[int32]int32 // Linie → Fahrten
}

// Kartenlage ist die Verspätungslage aller Halte und Abschnitte in einem Zeitfenster.
type Kartenlage struct {
	p      *Fahrplan
	netz   *Streckennetz
	gleis  *gleisStrecken
	halte  map[int32]*kartenHalt
	kanten map[[2]int32]*kartenKante
}

type kartenSchluessel struct {
	plan    string // Fahrplan.kennung
	zeit    int64
	ist     bool
	verkehr string
	rahmen  [4]float64 // leer: ganz Deutschland
	bis     int64      // so weit zählt die Lage, wenn ihr Fenster noch nicht vorbei ist; sonst 0
}

type kartenSpeicher struct {
	mu    sync.Mutex
	p     *Fahrplan
	netz  *Streckennetz
	gleis *gleisStrecken
	// berechnete Lagen je Minute, Wissen und Verkehr, begrenzt nach Bytes (auskunft.karte_zwischenspeicher_mb)
	lagen   *zwischenspeicher.Speicher[kartenSchluessel, gemerkt[*Kartenlage]]
	gleiche rechnungen[kartenSchluessel, *Kartenlage]
	// gleisLesen hält, wer die Streckendatei liest (gleisStreckenVon); kaputt und kaputtUm: ihr Stand, als sie zuletzt nicht lesbar war
	gleisLesen sync.Mutex
	kaputt     dateiStand
	kaputtUm   time.Time
}

// groesse schätzt den Speicher einer Lage: je Halt Eintrag und Zähler, je Abschnitt Eintrag, Zähler und die Map der
// Linien. Abgeglichen am 17.12.2026 mit dem Heap echter Lagen: ganz Deutschland mit 308.000 Halten und 284.000
// Abschnitten 81,8 MB (geschätzt 86), nur Züge und S-Bahnen mit 6.900 Halten 2,0 MB (geschätzt 2,2).
func (k *Kartenlage) groesse() int64 {
	n := int64(len(k.halte))*80 + int64(len(k.kanten))*200
	for _, x := range k.kanten {
		n += int64(len(x.linien)) * 16
	}
	return n
}

// streckennetz liefert das Netz des Fahrplans, einmal je Fahrplan gebaut.
func (a *Auskunft) streckennetz(p *Fahrplan) *Streckennetz {
	a.karte.mu.Lock()
	defer a.karte.mu.Unlock()
	if a.karte.p != p {
		if !a.istGeltend(p) {
			if len(a.e.KarteStreckeKlassen) == 0 {
				return nil
			}
			return NeuesStreckennetz(p, a.e.KarteStreckeKlassen, float64(a.e.KarteStreckeAb), a.e.KarteStreckeUmweg)
		}
		a.karte.p, a.karte.netz = p, nil
	}
	if a.karte.netz == nil && len(a.e.KarteStreckeKlassen) > 0 {
		a.karte.netz = NeuesStreckennetz(p, a.e.KarteStreckeKlassen, float64(a.e.KarteStreckeAb), a.e.KarteStreckeUmweg)
	}
	return a.karte.netz
}

// ort liefert die Station eines Halts, sonst den Halt selbst.
func ort(p *Fahrplan, h int32) int32 {
	if s := p.Halte[h].Station; s >= 0 {
		return s
	}
	return h
}

// kartenTage liefert die Betriebstage, deren Fahrten das Fenster um t erreichen können. Andere Tage
// lädt die Karte gar nicht erst.
func (a *Auskunft) kartenTage(p *Fahrplan, t time.Time) []Datum {
	halb := int64(a.e.KarteFenster.D().Seconds() / 2)
	von, bis := t.Unix()-halb, t.Unix()+halb
	puffer := int64(a.e.VerspaetungPuffer.D().Seconds())
	frueh, spaet := p.Zeitraum()
	d := DatumAus(t.In(a.zone))
	var tage []Datum
	for tag := d - 1; tag <= d+1; tag++ {
		if b := tag.Basis(p.Zone); b+int64(spaet)+puffer >= von && b+int64(frueh)-puffer <= bis {
			tage = append(tage, tag)
		}
	}
	return tage
}

// kartenFahrten ruft f für jede Fahrt im Fenster auf, die zu den gewählten Verkehrsklassen passt.
// Mit arbeiter > 1 laufen die Aufrufe auf so vielen Goroutinen; w ist die Nummer der Goroutine,
// damit f ohne Sperren je Goroutine eigene Ergebnisse sammeln kann.
// muster (nil: alle) beschränkt auf markierte Muster des Index.
func (a *Auskunft) kartenFahrten(ctx context.Context, p *Fahrplan, t time.Time, ist bool, verkehr map[string]bool, arbeiter int, muster []bool, f func(w int, basis int64, fahrt int32, l *Lage, von, bis int64)) error {
	halb := int64(a.e.KarteFenster.D().Seconds() / 2)
	von, bis := t.Unix()-halb, t.Unix()+halb
	wissen := uint32(t.Unix())
	if ist {
		wissen = Ist
	}
	puffer := int64(a.e.VerspaetungPuffer.D().Seconds())
	type kandidat struct {
		basis int64
		fahrt int32
		z     *Zeitleiste
	}
	var liste []kandidat
	for _, tag := range a.kartenTage(p, t) {
		z, err := a.tag(ctx, p, tag)
		if err != nil {
			return err
		}
		basis := tag.Basis(p.Zone)
		fahrten := p.Aktiv(tag)
		if idx := p.index(); idx != nil { // nur Fahrten, die im Fenster unterwegs sein können; Reihenfolge wie Aktiv
			kandidaten := ordneTagFahrten(idx.fahrtenImFenster(p, tag, basis, von, bis, puffer, p.aktivBits(tag), z.HatEchtzeit, muster, nil))
			fahrten = make([]int32, len(kandidaten))
			for i, k := range kandidaten {
				fahrten[i] = k.fahrt
			}
		}
		for _, fahrt := range fahrten {
			if !verkehr[Verkehrsklasse(p.Linien[p.Fahrten[fahrt].Linie].Typ)] || p.Fahrten[fahrt].OhneSollzeiten {
				continue
			}
			erste, letzte := p.Spanne(fahrt)
			if basis+int64(letzte)+puffer < von || basis+int64(erste)-puffer > bis {
				continue
			}
			liste = append(liste, kandidat{basis, fahrt, z})
		}
	}
	arbeiter = max(1, min(arbeiter, len(liste)))
	fehler := make([]error, arbeiter)
	var wg sync.WaitGroup
	for w := range arbeiter {
		wg.Go(func() {
			defer a.fange("Rechnen der Karte", &fehler[w])
			var l Lage
			for i := w; i < len(liste); i += arbeiter { // verschränkt: Tage und Linien verteilen sich gleichmäßig
				k := liste[i]
				k.z.Lage(p, k.fahrt, k.basis, wissen, &l)
				f(w, k.basis, k.fahrt, &l, von, bis)
			}
		})
	}
	wg.Wait()
	return cmp.Or(errors.Join(fehler...), ctx.Err())
}

// Kartenlage berechnet die Lage für einen Zeitpunkt in ganz Deutschland (zwischengespeichert je Minute).
func (a *Auskunft) Kartenlage(ctx context.Context, t time.Time, ist bool, verkehr map[string]bool) (*Kartenlage, error) {
	return a.KartenlageIm(ctx, t, ist, verkehr, nil)
}

// volleMinute: Die Lage zählt je Minute, damit alle Besucher derselben Minute sich eine Rechnung teilen. Sie rechnet dann auch mit
// der vollen Minute, sonst hinge die gemeinsame Antwort an den Sekunden des Ersten.
func volleMinute(t time.Time) time.Time { return t.Truncate(time.Minute) }

// KartenlageIm berechnet die Lage im Rahmen (w, s, o, n; nil: ganz Deutschland). Sie rechnet nur Fahrten, deren
// Muster den Rahmen berührt, und zählt nur Halte darin und Abschnitte mit einem Ende darin: Halte, Abschnitte und
// Summe im Rahmen sind dieselben wie in der Lage für ganz Deutschland. Sie zählt nur, was bis jetzt geschah: Was der
// Fahrplan oder eine Prognose für später sagt, ist keine Lage.
func (a *Auskunft) KartenlageIm(ctx context.Context, t time.Time, ist bool, verkehr map[string]bool, rahmen *[4]float64) (*Kartenlage, error) {
	t = volleMinute(t)
	a.mu.RLock()
	p := a.p
	a.mu.RUnlock()
	if p == nil {
		return nil, ErrNichtBereit
	}
	var namen []string
	for k, ja := range verkehr {
		if ja {
			namen = append(namen, k)
		}
	}
	sort.Strings(namen)
	sch := kartenSchluessel{plan: p.kennung(), zeit: t.Unix(), ist: ist, verkehr: strings.Join(namen, ",")}
	bisJetzt := volleMinute(a.jetzt()).Unix()
	if t.Unix()+int64(a.e.KarteFenster.D().Seconds()/2) > bisJetzt {
		sch.bis = bisJetzt
	}
	var muster []bool
	drin := func(int32) bool { return true }
	if rahmen != nil {
		sch.rahmen = *rahmen
		if idx := p.index(); idx != nil {
			muster = idx.musterImRahmen(*rahmen)
		}
		drin = func(h int32) bool { return imRahmen(p.Halte[h], *rahmen) }
	}
	a.gleisStreckenVon(ctx, p) // eine neue Datei hebt den Zähler des Beiwerks, bevor die Rechnung ihn liest
	return merke(ctx, a, p, &a.karte.gleiche, sch, sch.bis > 0, func() (gemerkt[*Kartenlage], bool) { return a.karte.lagen.Hole(sch) },
		func(x gemerkt[*Kartenlage]) { a.karte.lagen.Lege(sch, x, x.wert.groesse()) },
		func(ctx context.Context) (*Kartenlage, error) {
			gleis := a.gleisStreckenVon(ctx, p)
			brauchtWege(ctx, gleis == nil && a.e.KarteStreckenDatei != "")
			return a.rechneLage(ctx, p, a.streckennetz(p), gleis, t, ist, verkehr, muster, drin, bisJetzt)
		})
}

// rechneLage zählt die Lage um t, nur Muster aus muster (nil: alle) und Halte, für die drin gilt, bis zum Zeitpunkt bisJetzt.
func (a *Auskunft) rechneLage(ctx context.Context, p *Fahrplan, netz *Streckennetz, gleis *gleisStrecken, t time.Time, ist bool, verkehr map[string]bool, muster []bool, drin func(int32) bool, bisJetzt int64) (*Kartenlage, error) {
	arbeiter := max(1, a.e.KarteRechenkerne)
	teile := make([]*Kartenlage, arbeiter)
	for i := range teile {
		teile[i] = &Kartenlage{p: p, netz: netz, gleis: gleis, halte: map[int32]*kartenHalt{}, kanten: map[[2]int32]*kartenKante{}}
	}
	err := a.kartenFahrten(ctx, p, t, ist, verkehr, arbeiter, muster, func(w int, basis int64, fahrt int32, l *Lage, von, bis int64) {
		bis = min(bis, bisJetzt)
		k := teile[w]
		s := p.Start[fahrt]
		klasse := klassenBit(Verkehrsklasse(p.Linien[p.Fahrten[fahrt].Linie].Typ))
		vorher := -1
		for i := range l.Bedient {
			h := ort(p, p.HaltIdx[s+int32(i)])
			sollAn := basis + int64(p.An[s+int32(i)])
			if sollAn >= von && sollAn <= bis && drin(h) {
				kh := k.halte[h]
				if kh == nil {
					kh = &kartenHalt{}
					k.halte[h] = kh
				}
				kh.klassen |= klasse
				if !l.Bedient[i] || i > 0 && l.AnAus[i] {
					kh.ausfall++
				} else {
					kh.n++
					if l.Echtzeit {
						v := l.An[i] - sollAn
						kh.echt++
						kh.summe += v
						kh.max = max(kh.max, v)
					}
				}
			}
			if !l.Bedient[i] {
				continue
			}
			if l.Echtzeit && vorher >= 0 && !l.AbAus[vorher] && !l.AnAus[i] && l.Ab[vorher] >= von && l.Ab[vorher] <= bis { // Abschnitte nur mit Echtzeit
				hv := ort(p, p.HaltIdx[s+int32(vorher)])
				if hv != h && (drin(hv) || drin(h)) {
					sch := [2]int32{min(hv, h), max(hv, h)}
					kk := k.kanten[sch]
					if kk == nil {
						kk = &kartenKante{linien: map[int32]int32{}}
						k.kanten[sch] = kk
					}
					kk.linien[p.Fahrten[fahrt].Linie]++
					an := l.An[i] - sollAn
					ab := l.Ab[vorher] - (basis + int64(p.Ab[s+int32(vorher)]))
					kk.n++
					kk.zuwachs += an - ab
					kk.verspaet += an
					kk.klassen |= klasse
				}
			}
			vorher = i
		}
	})
	if err != nil {
		return nil, err
	}
	k := teile[0]
	for _, t := range teile[1:] {
		k.fuegeHinzu(t)
	}
	return k, nil
}

// fuegeHinzu zählt eine Teil-Lage (andere Fahrten desselben Zeitpunkts) dazu.
func (k *Kartenlage) fuegeHinzu(t *Kartenlage) {
	for h, x := range t.halte {
		y := k.halte[h]
		if y == nil {
			k.halte[h] = x
			continue
		}
		y.n, y.ausfall, y.echt, y.summe = y.n+x.n, y.ausfall+x.ausfall, y.echt+x.echt, y.summe+x.summe
		y.max, y.klassen = max(y.max, x.max), y.klassen|x.klassen
	}
	for s, x := range t.kanten {
		y := k.kanten[s]
		if y == nil {
			k.kanten[s] = x
			continue
		}
		y.n, y.zuwachs, y.verspaet, y.klassen = y.n+x.n, y.zuwachs+x.zuwachs, y.verspaet+x.verspaet, y.klassen|x.klassen
		for l, c := range x.linien {
			y.linien[l] += c
		}
	}
}

// KartenSumme fasst eine Lage im Rahmen zusammen: Ankünfte und Ausfälle aller Halte, die mittlere Verspätung der Ankünfte
// mit Echtzeit und die Zahl der Halte und Abschnitte.
type KartenSumme struct {
	Ankuenfte   int64    `json:"ankuenfte"`
	Ausfaelle   int64    `json:"ausfaelle"`
	MitEchtzeit int64    `json:"mit_echtzeit"`
	MittelMin   *float64 `json:"mittel_min"` // nil ohne Echtzeit
	Halte       int      `json:"halte"`
	Abschnitte  int      `json:"abschnitte"`
}

// Summe zählt über alle Halte und Abschnitte im Rahmen (w, s, o, n), ohne Grenze der Objekte.
func (k *Kartenlage) Summe(rahmen [4]float64) KartenSumme {
	var s KartenSumme
	var verspaetung int64
	for h, x := range k.halte {
		if !imRahmen(k.p.Halte[h], rahmen) {
			continue
		}
		s.Halte++
		s.Ankuenfte += int64(x.n)
		s.Ausfaelle += int64(x.ausfall)
		s.MitEchtzeit += int64(x.echt)
		verspaetung += x.summe
	}
	for sch := range k.kanten {
		if imRahmen(k.p.Halte[sch[0]], rahmen) || imRahmen(k.p.Halte[sch[1]], rahmen) {
			s.Abschnitte++
		}
	}
	if s.MitEchtzeit > 0 {
		m := runde(float64(verspaetung) / float64(s.MitEchtzeit) / 60)
		s.MittelMin = &m
	}
	return s
}

func imRahmen(h Halt, r [4]float64) bool {
	return h.Lon >= r[0] && h.Lat >= r[1] && h.Lon <= r[2] && h.Lat <= r[3]
}

func klassenText(bits uint8) string {
	var k []string
	for i, x := range alleKlassen {
		if bits&(1<<i) != 0 {
			k = append(k, x)
		}
	}
	return strings.Join(k, ",")
}

func runde(v float64) float64 { return float64(int64(v*10+0.5*sign(v))) / 10 }

func sign(v float64) float64 {
	if v < 0 {
		return -1
	}
	return 1
}

// GeoJSON liefert Bahnhöfe und Abschnitte im Rahmen (w, s, o, n) als zwei FeatureCollections,
// jeweils höchstens grenze Objekte, die mit den meisten Fahrten zuerst. Abschnitte folgen den Gleisen
// (Streckendatei, Stufe stufe), sonst den Bahnhöfen auf dem Weg.
func (k *Kartenlage) GeoJSON(rahmen [4]float64, grenze int, stufe int) (map[string]any, map[string]any, int, int) {
	type hEintrag struct {
		h int32
		x *kartenHalt
	}
	var hs []hEintrag
	for h, x := range k.halte {
		if imRahmen(k.p.Halte[h], rahmen) {
			hs = append(hs, hEintrag{h, x})
		}
	}
	// gleich viele nach Nummer: Dieselbe Lage gibt immer dieselbe Antwort, auch hinter der Grenze
	slices.SortFunc(hs, func(a, b hEintrag) int {
		return cmp.Or(cmp.Compare(b.x.n+b.x.ausfall, a.x.n+a.x.ausfall), cmp.Compare(a.h, b.h))
	})
	alleH := len(hs)
	if len(hs) > grenze {
		hs = hs[:grenze]
	}
	halte := make([]any, 0, len(hs))
	for _, e := range hs {
		h := k.p.Halte[e.h]
		mittel, anteil := 0.0, 0.0
		if e.x.echt > 0 {
			mittel = float64(e.x.summe) / float64(e.x.echt) / 60
		}
		if e.x.n > 0 {
			anteil = float64(e.x.echt) / float64(e.x.n)
		}
		// kurze Schlüssel (Legende in /karte/konfig unter "schluessel"); Namen holt die Seite per Klick
		halte = append(halte, map[string]any{"type": "Feature", "geometry": map[string]any{"type": "Point", "coordinates": []float64{rundeGrad(h.Lon), rundeGrad(h.Lat)}},
			"properties": map[string]any{"i": h.ID, "n": e.x.n, "a": e.x.ausfall, "m": runde(mittel), "x": runde(float64(e.x.max) / 60),
				"e": runde(anteil * 100), "k": e.x.klassen}})
	}
	type kEintrag struct {
		s [2]int32
		x *kartenKante
	}
	var ks []kEintrag
	for s, x := range k.kanten {
		if imRahmen(k.p.Halte[s[0]], rahmen) || imRahmen(k.p.Halte[s[1]], rahmen) {
			ks = append(ks, kEintrag{s, x})
		}
	}
	slices.SortFunc(ks, func(a, b kEintrag) int {
		return cmp.Or(cmp.Compare(b.x.n, a.x.n), cmp.Compare(a.s[0], b.s[0]), cmp.Compare(a.s[1], b.s[1]))
	})
	alleK := len(ks)
	if len(ks) > grenze {
		ks = ks[:grenze]
	}
	kanten := make([]any, 0, len(ks))
	for _, e := range ks {
		von, nach := e.s[0], e.s[1]
		if k.p.Halte[von].Lon > k.p.Halte[nach].Lon { // von West nach Ost: der seitliche Versatz liegt für alle auf derselben Seite
			von, nach = nach, von
		}
		weg := k.netz.Weg(von, nach)
		var punkte [][]float64
		if g := k.gleis.gleisVerlauf(von, nach, stufe); g != nil {
			punkte = make([][]float64, len(g))
			for i, x := range g {
				punkte[i] = []float64{x[0], x[1]}
			}
		} else {
			for _, h := range append(append([]int32{von}, weg...), nach) {
				punkte = append(punkte, []float64{rundeGrad(k.p.Halte[h].Lon), rundeGrad(k.p.Halte[h].Lat)})
			}
		}
		a, b := k.p.Halte[von], k.p.Halte[nach]
		// u: Zahl der Bahnhöfe, die die Fahrten ohne Halt durchfahren
		kanten = append(kanten, map[string]any{"type": "Feature", "geometry": map[string]any{"type": "LineString", "coordinates": punkte},
			"properties": map[string]any{"v": a.ID, "w": b.ID, "n": e.x.n, "z": runde(float64(e.x.zuwachs) / float64(e.x.n) / 60),
				"d": runde(float64(e.x.verspaet) / float64(e.x.n) / 60), "k": e.x.klassen, "u": len(weg), "l": k.linienText(e.x.linien), "g": k.gleis.gleisVerlauf(von, nach, stufe) != nil}})
	}
	return map[string]any{"type": "FeatureCollection", "features": halte}, map[string]any{"type": "FeatureCollection", "features": kanten}, alleH, alleK
}

// HaltFahrt ist eine Fahrt an einem Bahnhof im Zeitfenster der Karte.
type HaltFahrt struct {
	Soll        time.Time  `json:"soll"`
	Ist         *time.Time `json:"ist,omitempty"`
	Verspaetung *float64   `json:"verspaetung_min,omitempty"`
	Linie       string     `json:"linie"`
	Zug         string     `json:"zug"` // wie auf der Anzeige: „ICE 556“, im Nahverkehr die Linie
	Richtung    string     `json:"richtung"`
	ZielName    string     `json:"ziel_name"` // richtung ausgeschrieben
	Verkehr     string     `json:"verkehr"`
	Halt        string     `json:"halt"`
	Status      string     `json:"status"` // planmäßig, ausgefallen, ohne Echtzeit
	// Durchfahrt: die Fahrt hält hier nicht; Soll und Ist sind nach dem Weg zwischen den Nachbarhalten geschätzt
	Durchfahrt bool `json:"durchfahrt,omitempty"`
}

// HaltFahrten liefert die Fahrten an einem Bahnhof (Station mit Bahnsteigen) im Zeitfenster.
func (a *Auskunft) HaltFahrten(ctx context.Context, id string, t time.Time, ist bool, verkehr map[string]bool) (string, []HaltFahrt, error) {
	a.mu.RLock()
	p := a.p
	a.mu.RUnlock()
	if p == nil {
		return "", nil, ErrNichtBereit
	}
	ziel, ok := p.HaltNach[id]
	if !ok {
		return "", nil, EingabeFehler{fmt.Errorf("Halt %q ist im Fahrplan unbekannt.", id)}
	}
	var liste []HaltFahrt
	netz := a.streckennetz(p)
	zh := p.Halte[ziel]
	err := a.kartenFahrten(ctx, p, t, ist, verkehr, 1, nil, func(_ int, basis int64, fahrt int32, l *Lage, von, bis int64) {
		s, e := p.Positionen(fahrt)
		if netz != nil {
			if x, ok := durchfahrt(p, netz, zh, ziel, fahrt, l, basis, von, bis); ok {
				x.Soll = x.Soll.In(a.zone)
				x.Zug, x.ZielName = a.zugname(p, fahrt), a.zielName(p, p.HaltIdx[e-1])
				if x.Ist != nil {
					it := x.Ist.In(a.zone)
					x.Ist = &it
				}
				liste = append(liste, x)
			}
		}
		for i := range l.Bedient {
			h := p.HaltIdx[s+int32(i)]
			if ort(p, h) != ziel {
				continue
			}
			soll, faehrt := basis+int64(p.Ab[s+int32(i)]), l.Bedient[i] && !l.AbAus[i]
			if s+int32(i) == e-1 {
				soll, faehrt = basis+int64(p.An[s+int32(i)]), l.Bedient[i]
			}
			if soll < von || soll > bis {
				continue
			}
			f := p.Fahrten[fahrt]
			x := HaltFahrt{Soll: time.Unix(soll, 0).In(a.zone), Linie: p.Linien[f.Linie].Name, Richtung: p.Halte[p.HaltIdx[e-1]].Name,
				Verkehr: Verkehrsklasse(p.Linien[f.Linie].Typ), Halt: p.Halte[h].Name, Status: "planmäßig",
				Zug: a.zugname(p, fahrt), ZielName: a.zielName(p, p.HaltIdx[e-1])}
			switch {
			case !faehrt:
				x.Status = "ausgefallen"
			case !l.Echtzeit:
				x.Status = "ohne Echtzeit"
			}
			if faehrt {
				istZeit := l.Ab[i]
				if s+int32(i) == e-1 {
					istZeit = l.An[i]
				}
				it := time.Unix(istZeit, 0).In(a.zone)
				v := runde(float64(istZeit-soll) / 60)
				x.Ist, x.Verspaetung = &it, &v
			}
			liste = append(liste, x)
		}
	})
	sort.Slice(liste, func(i, j int) bool { return liste[i].Soll.Before(liste[j].Soll) })
	return p.Halte[ziel].Name, liste, err
}

// durchfahrt prüft, ob die Fahrt den Bahnhof ziel zwischen zwei Halten ohne Halt durchfährt, und schätzt die
// Zeit nach dem Anteil des Wegs. Nur Abschnitte, deren Umweg über ziel die Grenze des Netzes einhält.
func durchfahrt(p *Fahrplan, netz *Streckennetz, zh Halt, ziel, fahrt int32, l *Lage, basis, von, bis int64) (HaltFahrt, bool) {
	s, e := p.Positionen(fahrt)
	for i := 1; i < len(l.Bedient); i++ {
		vorher := i - 1
		{
			x, y := ort(p, p.HaltIdx[s+int32(vorher)]), ort(p, p.HaltIdx[s+int32(i)])
			if x != ziel && y != ziel {
				hx, hy := p.Halte[x], p.Halte[y]
				luft := entfernung(hx.Lat, hx.Lon, hy.Lat, hy.Lon)
				if luft >= netz.ab && entfernung(hx.Lat, hx.Lon, zh.Lat, zh.Lon)+entfernung(zh.Lat, zh.Lon, hy.Lat, hy.Lon) <= luft*netz.umweg {
					weg := netz.Weg(x, y)
					if k := slices.Index(weg, ziel); k >= 0 {
						kette := append(append([]int32{x}, weg...), y)
						var gesamt, bisZiel float64
						for j := 1; j < len(kette); j++ {
							m := netz.meter(kette[j-1], kette[j])
							gesamt += m
							if j <= k+1 {
								bisZiel += m
							}
						}
						anteil := bisZiel / max(gesamt, 1)
						sollAb, sollAn := basis+int64(p.Ab[s+int32(vorher)]), basis+int64(p.An[s+int32(i)])
						soll := sollAb + int64(anteil*float64(sollAn-sollAb))
						if soll < von || soll > bis {
							return HaltFahrt{}, false
						}
						f := p.Fahrten[fahrt]
						h := HaltFahrt{Soll: time.Unix(soll, 0), Linie: p.Linien[f.Linie].Name, Richtung: p.Halte[p.HaltIdx[e-1]].Name,
							Verkehr: Verkehrsklasse(p.Linien[f.Linie].Typ), Status: "Durchfahrt", Durchfahrt: true}
						if l.AbAus[vorher] || l.AnAus[i] {
							h.Status = "ausgefallen"
						} else if l.Echtzeit {
							ist := l.Ab[vorher] + int64(anteil*float64(l.An[i]-l.Ab[vorher]))
							it := time.Unix(ist, 0)
							v := runde(float64(ist-soll) / 60)
							h.Ist, h.Verspaetung = &it, &v
						}
						return h, true
					}
				}
			}
		}
	}
	return HaltFahrt{}, false
}

// linienText nennt die häufigsten Linien eines Abschnitts (höchstens drei, nach Fahrten), etwa „ICE 23 · IC 26“.
func (k *Kartenlage) linienText(linien map[int32]int32) string {
	l := make([]int32, 0, len(linien))
	for x := range linien {
		l = append(l, x)
	}
	slices.SortFunc(l, func(a, b int32) int {
		if linien[a] != linien[b] {
			return int(linien[b] - linien[a])
		}
		return strings.Compare(k.p.Linien[a].Name, k.p.Linien[b].Name)
	})
	var namen []string
	for _, x := range l {
		if n := k.p.Linien[x].Name; n != "" && !slices.Contains(namen, n) && len(namen) < 3 {
			namen = append(namen, n)
		}
	}
	return strings.Join(namen, " · ")
}
