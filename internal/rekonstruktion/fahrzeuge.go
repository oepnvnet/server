package rekonstruktion

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oepnvnet/server/internal/absturz"
	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/gleise"
	"github.com/oepnvnet/server/internal/zwischenspeicher"
)

// Fahrzeugkarte: jedes Fahrzeug, das gerade fährt, an seiner Stelle. Alle karte_fahrzeuge_takt Sekunden entsteht ein
// Stand für ganz Deutschland aus Fahrplan und Echtzeit im Speicher (keine Abfrage an ClickHouse), an der Uhr
// ausgerichtet, damit alle Besucher dieselben Antworten teilen. Ein Stand nennt je Fahrzeug die Abschnitte bis
// mindestens zwei Takte weiter; die Seite bewegt es damit selbst, bis der nächste Stand kommt.

// fzBein ist ein Abschnitt zwischen zwei bedienten Halten (Positionen in der Fahrt) mit erwarteten und geplanten Zeiten.
type fzBein struct {
	von, nach      int32 // Positionen in der Fahrt
	ab, an         int64 // erwartet (ohne Echtzeit geplant), Unix-Sekunden
	abSoll, anSoll int64
	steht, faehrt  int64 // dazwischen stand das Fahrzeug vermutlich (stehzeit); beide 0: es fuhr gleichmäßig
}

// stehzeit schätzt, wann ein Fahrzeug zwischen zwei Halten stand: Kommt auf dem Abschnitt mindestens ab Sekunden
// Verspätung dazu, fuhr es davor und danach nach Plan und stand so lange, wie dazukam, bis zu der Meldung, die davon zuerst
// mindestens die Hälfte nannte. War die Verspätung schon vor der Abfahrt bekannt (Baustelle, Umleitung), fuhr es wohl
// langsamer; dann steht es nicht. seit nennt die Abrufzeit der ersten Meldung einer Verspätung am Halt.
// Ohne das führe der ICE 1084 am 15.12.2026 die 170 km von München nach Nürnberg 94 Minuten lang gleichmäßig langsam (#83).
func (b *fzBein) stehzeit(ab int64, seit func(pos int32, schwelle int16) (uint32, bool)) {
	davor := b.ab - b.abSoll
	dazu := b.an - b.anSoll - davor
	if ab <= 0 || seit == nil || dazu < ab || b.anSoll <= b.abSoll || davor+dazu/2 > math.MaxInt16 || davor+dazu/2 <= 0 {
		return
	}
	gemeldet, ok := seit(b.nach, int16(davor+dazu/2))
	if !ok || int64(gemeldet) <= b.ab {
		return
	}
	b.steht = max(b.ab, min(int64(gemeldet)-dazu, b.an-dazu))
	b.faehrt = b.steht + dazu
}

// fahrzeug ist eine fahrende Fahrt in einem Stand.
type fahrzeug struct {
	tag         Datum
	fahrt       int32
	klasse      uint8 // Index in einstellungen.FahrzeugKlassen
	echtzeit    bool
	verspaetung int32 // Sekunden, nur mit echtzeit
	lat, lon    float64
	ende        bool // der letzte Abschnitt endet am letzten bedienten Halt der Fahrt
	beine       []fzBein
}

// zelle zählt Fahrzeuge, die eine Stufe nicht einzeln zeigt.
type zelle struct {
	n          int32
	je         [6]int32 // je Klasse
	sLat, sLon float64  // Summe der Lagen, für den Schwerpunkt
}

// fzStufe ist eine Stufe eines Stands: Fahrzeuge und Zellen je Kachel.
type fzStufe struct {
	einstellungen.FahrzeugStufe
	klassen uint8                        // Bits der einzeln gezeigten Klassen
	kacheln map[uint64][]int32           // Kachel → Fahrzeuge
	zellen  map[uint64]map[uint64]*zelle // Kachel → Zelle (Zoom + 4) → Zahl
}

// fahrzeugStand ist der Stand aller Fahrzeuge zu einem Zeitpunkt.
type fahrzeugStand struct {
	p         *Fahrplan
	wege      *fahrzeugWege
	stand     int64
	takt      int64
	fz        []fahrzeug
	stufen    []fzStufe
	ausfaelle ausfallZaehler // ausgefallene Abfahrten der nächsten Stunde je Station
	dauer     time.Duration  // Rechenzeit
	aus       tagHerkunft
	beiwerk   uint64 // wie in gemerkt
	nr        uint64 // je Rechnung eine andere, in den Schlüsseln der Kacheln
}

// fahrzeugSpeicher hält die jüngsten Stände, vergangene Zeitpunkte und fertige Kacheln.
type fahrzeugSpeicher struct {
	wege      wegeLaden
	mu        sync.Mutex
	rechnen   sync.Mutex // ein Stand zugleich
	live      map[int64]*fahrzeugStand
	alt       *zwischenspeicher.Speicher[int64, *fahrzeugStand] // Stände vergangener Zeitpunkte (zeit=)
	kacheln   *zwischenspeicher.Speicher[kachelSchluessel, []byte]
	gefragt   atomic.Int64 // Unix-Sekunden der letzten Anfrage nach dem laufenden Stand
	einmal    sync.Once
	stufen    []einstellungen.FahrzeugStufe
	stufenErr error
}

// kachelSchluessel nennt mit der Rechnung des Stands auch Fahrplan, Zeit, Beiwerk und Alter: Gilt der Stand nicht mehr, fragt niemand
// mehr nach seinen Kacheln.
type kachelSchluessel struct {
	nr      uint64 // fahrzeugStand.nr
	z, x, y int
}

var (
	speicherFahrzeuge = zwischenspeicher.Neu("fahrzeuge")
	speicherKacheln   = zwischenspeicher.Neu("fahrzeug_kacheln")
)

func (a *Auskunft) fahrzeugStufen() ([]einstellungen.FahrzeugStufe, error) {
	s := &a.fahrzeuge
	s.einmal.Do(func() {
		s.stufen, s.stufenErr = a.e.FahrzeugStufen()
		mb := int64(max(a.e.KarteFahrzeugeMB, 0)) << 20
		s.alt = zwischenspeicher.NeuerSpeicher[int64, *fahrzeugStand](speicherFahrzeuge, mb/2)
		s.kacheln = zwischenspeicher.NeuerSpeicher[kachelSchluessel, []byte](speicherKacheln, mb/2)
		s.live = map[int64]*fahrzeugStand{}
	})
	return s.stufen, s.stufenErr
}

func (a *Auskunft) fahrzeugTakt() int64 { return max(1, int64(a.e.KarteFahrzeugeTakt.D().Seconds())) }

// klassenIndex liefert den Index der Verkehrsklasse in einstellungen.FahrzeugKlassen.
func klassenIndex(k string) uint8 {
	if i := slices.Index(einstellungen.FahrzeugKlassen, k); i >= 0 {
		return uint8(i)
	}
	return uint8(len(einstellungen.FahrzeugKlassen) - 1)
}

// FahrzeugStand liefert den Stand zum Zeitpunkt t (abgerundet auf den Takt). Der laufende Stand kommt aus dem
// Speicher, vergangene aus dem Zwischenspeicher; sonst wird er gerechnet.
func (a *Auskunft) fahrzeugStand(ctx context.Context, t time.Time) (*fahrzeugStand, error) {
	if _, err := a.fahrzeugStufen(); err != nil {
		return nil, err
	}
	a.mu.RLock()
	p := a.p
	a.mu.RUnlock()
	if p == nil {
		return nil, ErrNichtBereit
	}
	takt := a.fahrzeugTakt()
	stand := t.Unix() / takt * takt
	jetzt := a.jetzt().Unix() / takt * takt
	laufend := stand >= jetzt-takt && stand <= jetzt+takt
	s := &a.fahrzeuge
	if laufend {
		s.gefragt.Store(a.jetzt().Unix())
	}
	if !laufend { // vor dem Platz: Der laufende Stand soll nicht auf eine Datei warten
		if _, err := a.neueFahrzeugWege(ctx, p); err != nil {
			return nil, err
		}
	}
	hole := func() (*fahrzeugStand, bool) {
		var x *fahrzeugStand
		ok := false
		if laufend {
			s.mu.Lock()
			x, ok = s.live[stand]
			s.mu.Unlock()
		} else {
			x, ok = s.alt.Hole(stand)
		}
		return x, ok && x.p == p && gemerkt[*fahrzeugStand]{x, x.aus, laufend, x.beiwerk}.nimm(ctx, a)
	}
	if x, ok := hole(); ok {
		return x, nil
	}
	s.rechnen.Lock()
	defer s.rechnen.Unlock()
	if x, ok := hole(); ok {
		return x, nil
	}
	g, err := rechneGemerkt(ctx, a, laufend, func(ctx context.Context) (*fahrzeugStand, error) { return a.rechneFahrzeugStand(ctx, p, stand) })
	if err != nil {
		return nil, err
	}
	x := g.wert
	x.aus, x.beiwerk, x.nr = g.aus, g.beiwerk, zaehlerStaende.Add(1)
	a.legeFuer(p, func() { a.legeFahrzeugStand(x, laufend, jetzt) })
	return x, nil
}

// legeFahrzeugStand legt einen Stand ab: laufende im Speicher der jüngsten (ältere als zwei Takte fallen weg),
// andere im Zwischenspeicher.
func (a *Auskunft) legeFahrzeugStand(x *fahrzeugStand, laufend bool, jetzt int64) {
	s := &a.fahrzeuge
	if !laufend {
		s.alt.Lege(x.stand, x, x.bytes())
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.live[x.stand] = x
	for k, v := range s.live {
		if k < jetzt-2*x.takt || v.p != x.p {
			delete(s.live, k)
		}
	}
}

// bytes schätzt den Speicher eines Stands.
func (x *fahrzeugStand) bytes() int64 {
	n := int64(len(x.fz)) * 96
	for _, f := range x.fz {
		n += int64(cap(f.beine)) * 40
	}
	for _, s := range x.stufen {
		n += int64(len(s.kacheln))*48 + int64(len(x.fz))*4
		for _, z := range s.zellen {
			n += int64(len(z)) * 96
		}
	}
	return n
}

// fahrzeugeVoraus rechnet den nächsten Stand kurz vor seiner Zeit, solange in den letzten karte_fahrzeuge_ruhe
// jemand nach der Fahrzeugkarte gefragt hat. So wartet am Takt niemand auf die Rechnung.
func (a *Auskunft) fahrzeugeVoraus(ctx context.Context) {
	if _, err := a.fahrzeugStufen(); err != nil {
		a.log.Error("Fahrzeugkarte aus: auskunft.karte_fahrzeuge_stufen ist ungültig", "fehler", err)
		return
	}
	takt := a.fahrzeugTakt()
	vorlauf := min(3, takt/3)
	for {
		jetzt := a.jetzt().Unix()
		naechster := (jetzt/takt + 1) * takt
		warte := time.Duration(naechster-vorlauf-jetzt) * time.Second
		if warte <= 0 {
			warte += time.Duration(takt) * time.Second
			naechster += takt
		}
		t := time.NewTimer(warte)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		if a.jetzt().Unix()-a.fahrzeuge.gefragt.Load() > int64(a.e.KarteFahrzeugeRuhe.D().Seconds()) {
			continue
		}
		if err := absturz.Sicher(a.log, "Rechnen der Fahrzeuge", func() error {
			_, err := a.fahrzeugStand(ctx, time.Unix(naechster, 0))
			return err
		}); err != nil && ctx.Err() == nil {
			a.log.Warn("Stand der Fahrzeugkarte nicht vorab gerechnet; die nächste Anfrage rechnet ihn", "fehler", err)
		}
	}
}

// rechneFahrzeugStand rechnet den Stand aller Fahrzeuge zum Zeitpunkt stand.
func (a *Auskunft) rechneFahrzeugStand(ctx context.Context, p *Fahrplan, stand int64) (*fahrzeugStand, error) {
	beginn := time.Now()
	stufen, err := a.fahrzeugStufen()
	if err != nil {
		return nil, err
	}
	takt := a.fahrzeugTakt()
	wege := a.fahrzeugWegeVon(p)
	brauchtWege(ctx, wege.fehlen(a.e))
	puffer := int64(a.e.VerspaetungPuffer.D().Seconds())
	von, bis := stand, stand+takt
	type kandidat struct {
		tag   Datum
		basis int64
		fahrt int32
		z     *Zeitleiste
	}
	type gruppe struct {
		tag     Datum
		basis   int64
		z       *Zeitleiste
		fahrten []int32
	}
	var gruppen []gruppe
	summe := 0
	for _, tag := range a.kartenTage(p, time.Unix(stand, 0)) {
		if p.Gueltig(tag) != nil {
			continue
		}
		z, err := a.tag(ctx, p, tag)
		if err != nil {
			return nil, err
		}
		g := gruppe{tag: tag, basis: tag.Basis(p.Zone), z: z}
		if idx := p.index(); idx != nil {
			k := idx.fahrtenImFenster(p, tag, g.basis, von, bis, puffer, p.aktivBits(tag), z.HatEchtzeit, nil, nil)
			g.fahrten = make([]int32, len(k))
			for i, x := range k {
				g.fahrten[i] = x.fahrt
			}
		} else {
			for _, f := range p.Aktiv(tag) {
				erste, letzte := p.Spanne(f)
				if g.basis+int64(letzte)+puffer >= von && g.basis+int64(erste)-puffer <= bis {
					g.fahrten = append(g.fahrten, f)
				}
			}
		}
		gruppen = append(gruppen, g)
		summe += len(g.fahrten)
	}
	liste := make([]kandidat, 0, summe)
	for _, g := range gruppen {
		for _, f := range g.fahrten {
			liste = append(liste, kandidat{g.tag, g.basis, f, g.z})
		}
	}
	klasseJeLinie := make([]uint8, len(p.Linien))
	for i, l := range p.Linien {
		klasseJeLinie[i] = klassenIndex(Verkehrsklasse(l.Typ))
	}
	stehtAb := int64(a.e.KarteStehtAb.D().Seconds())
	arbeiter := max(1, min(a.e.KarteRechenkerne, len(liste)))
	teile, ausfaelle := make([][]fahrzeug, arbeiter), make([]ausfallZaehler, arbeiter)
	fehler := make([]error, arbeiter)
	var wg sync.WaitGroup
	for w := range arbeiter {
		wg.Go(func() {
			defer a.fange("Rechnen der Fahrzeuge", &fehler[w])
			var l Lage
			var bedient []int32
			ausfaelle[w] = ausfallZaehler{}
			for i := w; i < len(liste); i += arbeiter {
				k := liste[i]
				if p.Fahrten[k.fahrt].OhneSollzeiten {
					continue
				}
				k.z.Lage(p, k.fahrt, k.basis, Ist, &l)
				ausfaelle[w].zaehle(p, k.fahrt, k.basis, &l, stand)
				if f, ok := baueFahrzeug(p, wege, k.fahrt, k.basis, &l, stand, takt, klasseJeLinie[p.Fahrten[k.fahrt].Linie], &bedient, stehtAb, meldungen(&l)); ok {
					f.tag = k.tag
					teile[w] = append(teile[w], f)
				}
			}
		})
	}
	wg.Wait()
	if err := cmp.Or(errors.Join(fehler...), ctx.Err()); err != nil {
		return nil, err
	}
	x := &fahrzeugStand{p: p, wege: wege, stand: stand, takt: takt, ausfaelle: ausfallZaehler{}}
	for _, t := range ausfaelle {
		for s, n := range t {
			x.ausfaelle[s] += n
		}
	}
	for _, t := range teile {
		x.fz = append(x.fz, t...)
	}
	// feste Reihenfolge: gleiche Stände geben gleiche Antworten (ETag), gleich wie viele Kerne rechnen
	slices.SortFunc(x.fz, func(a, b fahrzeug) int {
		if a.tag != b.tag {
			return int(a.tag - b.tag)
		}
		return int(a.fahrt - b.fahrt)
	})
	for _, s := range stufen {
		st := fzStufe{FahrzeugStufe: s, kacheln: map[uint64][]int32{}, zellen: map[uint64]map[uint64]*zelle{}}
		for _, k := range s.Klassen {
			st.klassen |= 1 << klassenIndex(k)
		}
		for i := range x.fz {
			f := &x.fz[i]
			if st.klassen&(1<<f.klasse) != 0 {
				k := kachelVon(s.KachelZoom, f.lat, f.lon)
				st.kacheln[k] = append(st.kacheln[k], int32(i))
				continue
			}
			k, zk := kachelVon(s.KachelZoom, f.lat, f.lon), kachelVon(s.KachelZoom+4, f.lat, f.lon)
			m := st.zellen[k]
			if m == nil {
				m = map[uint64]*zelle{}
				st.zellen[k] = m
			}
			c := m[zk]
			if c == nil {
				c = &zelle{}
				m[zk] = c
			}
			c.n++
			c.je[f.klasse]++
			c.sLat += f.lat
			c.sLon += f.lon
		}
		x.stufen = append(x.stufen, st)
	}
	x.dauer = time.Since(beginn)
	fahrzeugStandSekunden.Observe(x.dauer.Seconds())
	fahrzeugeImStand.Set(float64(len(x.fz)))
	return x, nil
}

// meldungen nennt die Abrufzeit der ersten Meldung einer Verspätung der Fahrt an einem Halt (für stehzeit).
func meldungen(l *Lage) func(int32, int16) (uint32, bool) {
	return func(pos int32, schwelle int16) (uint32, bool) { return l.ErsteAbweichung(int(pos), schwelle) }
}

// baueFahrzeug macht aus der Lage einer Fahrt das Fahrzeug zum Zeitpunkt stand; false, wenn die Fahrt dann nicht
// fährt (noch nicht los, schon da, ausgefallen, weniger als zwei bediente Halte).
// puffer ist eine Liste zum Wiederverwenden (nil: neu); stehtAb und seit wie in stehzeit.
func baueFahrzeug(p *Fahrplan, wege *fahrzeugWege, fahrt int32, basis int64, l *Lage, stand, takt int64, klasse uint8, puffer *[]int32, stehtAb int64, seit func(pos int32, schwelle int16) (uint32, bool)) (fahrzeug, bool) {
	if l.Ausgefallen {
		return fahrzeug{}, false
	}
	a := p.Start[fahrt]
	if puffer == nil {
		puffer = new([]int32)
	}
	bedient := (*puffer)[:0]
	for i, b := range l.Bedient {
		if b {
			bedient = append(bedient, int32(i))
		}
	}
	*puffer = bedient
	if len(bedient) < 2 {
		return fahrzeug{}, false
	}
	erste, letzte := bedient[0], bedient[len(bedient)-1]
	if l.Ab[erste] > stand+takt || l.An[letzte] <= stand {
		return fahrzeug{}, false
	}
	f := fahrzeug{fahrt: fahrt, klasse: klasse, echtzeit: l.Echtzeit}
	horizont := stand + 2*takt
	for k := 1; k < len(bedient); k++ {
		i, j := bedient[k-1], bedient[k]
		if l.An[j] <= stand {
			continue // schon vorbei
		}
		if len(f.beine) > 0 && f.beine[len(f.beine)-1].an >= horizont {
			break
		}
		b := fzBein{von: i, nach: j, ab: l.Ab[i], an: l.An[j], abSoll: basis + int64(p.Ab[a+i]), anSoll: basis + int64(p.An[a+j])}
		if l.Echtzeit {
			b.stehzeit(stehtAb, seit)
		}
		f.beine = append(f.beine, b)
	}
	if len(f.beine) == 0 {
		return fahrzeug{}, false
	}
	f.ende = f.beine[len(f.beine)-1].nach == letzte
	b := f.beine[0]
	if l.Echtzeit {
		if stand < b.ab {
			f.verspaetung = int32(b.ab - b.abSoll)
		} else {
			f.verspaetung = int32(b.an - b.anSoll)
		}
	}
	// Lage zum Stand, auf der gröbsten Stufe des Verlaufs (für Kachel und Zelle genügt das)
	v, _ := wege.verlauf(p, kette(p, fahrt, b.von, b.nach), einstellungen.FahrzeugKlassen[klasse], math.MaxInt)
	pt := punktBei(v, anteilBei(b, stand))
	f.lat, f.lon = pt[0], pt[1]
	return f, true
}

// anteilBei liefert, welcher Anteil des Abschnitts zum Zeitpunkt t gefahren ist: 0 vor der Abfahrt, 1 nach der Ankunft.
func anteilBei(b fzBein, t int64) float64 {
	if t <= b.ab {
		return 0
	}
	if t >= b.an {
		return 1
	}
	gefahren := t - b.ab // ohne die Zeit, in der es stand
	if t > b.steht {
		gefahren -= min(t, b.faehrt) - b.steht
	}
	return float64(gefahren) / float64(b.an-b.ab-(b.faehrt-b.steht))
}

// kette liefert die Stationen der Positionen von bis nach einer Fahrt (ausgelassene Halte dazwischen eingeschlossen),
// ohne direkt wiederholte Station.
func kette(p *Fahrplan, fahrt, von, nach int32) []int32 {
	a := p.Start[fahrt]
	aus := make([]int32, 0, nach-von+1)
	for i := von; i <= nach; i++ {
		h := ort(p, p.HaltIdx[a+i])
		if len(aus) == 0 || aus[len(aus)-1] != h {
			aus = append(aus, h)
		}
	}
	return aus
}

// kachelVon liefert die Web-Mercator-Kachel (XYZ) der Zoomstufe z, in der der Punkt liegt, als Schlüssel.
func kachelVon(z int, lat, lon float64) uint64 {
	x, y := kachelXY(z, lat, lon)
	return kachelSchl(z, x, y)
}

func kachelSchl(z, x, y int) uint64 { return uint64(z)<<56 | uint64(x)<<28 | uint64(y) }

func kachelXY(z int, lat, lon float64) (int, int) {
	n := float64(int(1) << z)
	lat = max(-85.0511, min(85.0511, lat))
	x := int((lon + 180) / 360 * n)
	r := lat * math.Pi / 180
	y := int((1 - math.Log(math.Tan(r)+1/math.Cos(r))/math.Pi) / 2 * n)
	m := int(n) - 1
	return max(0, min(m, x)), max(0, min(m, y))
}

// FahrzeugID ist die Kennung eines Fahrzeugs in den Antworten: Betriebstag und Hash der trip_id (cityHash64, wie
// ankunft.fahrt in ClickHouse), etwa 20261217-3k9x1d2f0a.
func (p *Fahrplan) fahrzeugID(tag Datum, fahrt int32) string {
	return tag.Zeit().Format("20060102") + "-" + strconv.FormatUint(p.fahrtHash[fahrt], 36)
}

// fahrtAusID findet Betriebstag und Fahrt zu einer Kennung; false, wenn sie nicht passt oder die Fahrt an dem Tag
// nicht verkehrt.
func (p *Fahrplan) fahrtAusID(id string) (Datum, int32, bool) {
	if len(id) < 10 || id[8] != '-' {
		return 0, 0, false
	}
	t, err := time.Parse("20060102", id[:8])
	if err != nil {
		return 0, 0, false
	}
	h, err := strconv.ParseUint(id[9:], 36, 64)
	if err != nil {
		return 0, 0, false
	}
	f, ok := p.FahrtNachHash(h)
	if !ok {
		return 0, 0, false
	}
	d := DatumAus(t)
	if p.Gueltig(d) != nil || !p.aktivBits(d).hat(f) {
		return 0, 0, false
	}
	return d, f, true
}

func (x *fahrzeugStand) String() string {
	return fmt.Sprintf("Stand %s: %d Fahrzeuge", time.Unix(x.stand, 0).UTC().Format(time.RFC3339), len(x.fz))
}

// gleiseStufe liefert die Stufe der Vereinfachung für die Stufe i der Fahrzeugkarte: die oberste Stufe am feinsten.
func gleiseStufe(i, stufen int) int { return max(0, stufen-1-i) }

// verlaufPunkte setzt den Verlauf eines Abschnitts einer Fahrt in der Stufe i der Karte zusammen.
func (x *fahrzeugStand) verlaufPunkte(f *fahrzeug, b fzBein, i int) ([]gleise.Punkt, string, string) {
	k := kette(x.p, f.fahrt, b.von, b.nach)
	klasse := einstellungen.FahrzeugKlassen[f.klasse]
	v, art := x.wege.verlauf(x.p, k, klasse, gleiseStufe(i, len(x.stufen)))
	_, netz := x.wege.netzFuer(klasse)
	return v, art, wegName(netz, k)
}
