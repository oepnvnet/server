package abfrage

import (
	"cmp"
	"context"
	"math"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/ClickHouse/clickhouse-go/v2"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/gleise"
)

// Wege zwischen zwei aufeinanderfolgenden Halten, so genau wie die Daten es hergeben: zuerst auf den Gleisen von
// OpenStreetMap (Streckendatei des Dienstes gleise, Züge, S- und Stadtbahnen), dann über die Bahnhöfe, durch die
// ein Zug ohne Halt fährt (kürzester Weg im Netz der Streckendatei), dann das Stück aus dem Verlauf der Fahrt laut
// Fahrplan (shapes.txt, oft genau bei Straßenbahnen und Bussen), dann auf den Straßen (Dienst strassen, Busse), sonst
// gerade.

// gleisWege hält die Wege der Streckendatei: Schlüssel (kleinere Kennung, größere), der Weg so kodiert wie in der Datei
// (gleise.Dekodiere) und erst bei Bedarf als Punkte [lon, lat] ausgepackt. Ausgepackt belegten Gleis- und Straßendatei
// 375 MiB in 2,9 Mio. Objekten (17.12.2026). Die Datei wird höchstens alle pruefen auf eine neue Fassung geprüft.
type gleisWege struct {
	pfad    string
	pruefen time.Duration
	stufe   int
	umweg   float64 // Weg über durchfahrene Bahnhöfe höchstens so viel mal die Luftlinie (editor.netz_umweg_prozent)
	suche   int     // so viele Bahnhöfe besucht die Suche höchstens (editor.netz_gleis_suche_max)

	mu        sync.Mutex
	je        map[[2]string]gleisWeg
	netz      map[string][]gleisNachbar // Bahnhof -> Nachbarn auf den Gleisen
	lage      map[string][2]float64     // Bahnhof -> [lon, lat]
	geaendert time.Time
	geprueft  time.Time
}

// gleisWeg ist ein Weg der Streckendatei, kodiert; umgekehrt: die Datei nennt ihn von der größeren Kennung aus.
type gleisWeg struct {
	kodiert   string
	umgekehrt bool
}

// punkte packt den Weg aus, in Richtung von der kleineren Kennung.
func (w gleisWeg) punkte() [][2]float64 {
	punkte, err := gleise.Dekodiere(w.kodiert)
	if err != nil {
		return nil
	}
	v := make([][2]float64, len(punkte))
	for i, q := range punkte {
		v[i] = [2]float64{q[1], q[0]} // Länge, Breite
	}
	if w.umgekehrt {
		return umgekehrt(v)
	}
	return v
}

// gleisNachbar ist ein Bahnhof, der auf den Gleisen ohne weiteren Bahnhof dazwischen erreichbar ist.
type gleisNachbar struct {
	ziel  string
	meter float64
}

// MitGleisen gibt dem Dienst die Streckendatei (auskunft.karte_strecken_datei); pruefen: so oft auf eine neue Datei
// sehen. Ohne Datei bleiben die Wege bei den Verläufen des Fahrplans.
func (d *Dienst) MitGleisen(pfad string, pruefen time.Duration) {
	if pfad != "" {
		d.gleis = &gleisWege{pfad: pfad, pruefen: pruefen, stufe: d.e.NetzGleisStufe, umweg: float64(d.e.NetzUmwegProzent) / 100, suche: d.e.NetzGleisSucheMax}
	}
}

// MitStrassen gibt dem Dienst die Streckendatei der Busse auf Straßen (auskunft.karte_strassen_datei); sie gilt nach
// den Gleisen und dem Verlauf laut Fahrplan.
func (d *Dienst) MitStrassen(pfad string, pruefen time.Duration) {
	if pfad != "" {
		d.strasse = &gleisWege{pfad: pfad, pruefen: pruefen, stufe: d.e.NetzGleisStufe}
	}
}

// LadeWege liest Gleis- und Straßendatei schon beim Start, damit die erste Karte mit Linien nicht darauf wartet
// (Straßendatei rund 5 s, 11.10.2026).
func (d *Dienst) LadeWege() {
	for _, g := range []*gleisWege{d.gleis, d.strasse} {
		if g != nil {
			sicher(func() error {
				g.mu.Lock()
				defer g.mu.Unlock()
				g.lade()
				return nil
			})
		}
	}
}

// weg liefert den Weg von Station a nach b auf den Gleisen, sonst nil.
func (g *gleisWege) weg(a, b string) [][2]float64 {
	if g == nil || a == "" || b == "" || a == b {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.lade()
	return g.direkt(a, b)
}

func (g *gleisWege) lade() {
	if time.Since(g.geprueft) < g.pruefen {
		return
	}
	g.geprueft = time.Now()
	if info, err := os.Stat(g.pfad); err == nil && !info.ModTime().Equal(g.geaendert) {
		if je, err := liesGleisWege(g.pfad, g.stufe); err == nil {
			netz, lage := map[string][]gleisNachbar{}, map[string][2]float64{}
			for k, x := range je {
				if g.suche <= 0 { // Netz und Lage braucht nur die Suche über durchfahrene Bahnhöfe (durch)
					break
				}
				w := x.punkte()
				m := laenge(w)
				netz[k[0]] = append(netz[k[0]], gleisNachbar{k[1], m})
				netz[k[1]] = append(netz[k[1]], gleisNachbar{k[0], m})
				lage[k[0]], lage[k[1]] = w[0], w[len(w)-1]
			}
			g.je, g.netz, g.lage, g.geaendert = je, netz, lage, info.ModTime() // erst hier: nach einem Absturz gilt das Bisherige ganz
		}
	}
}

func (g *gleisWege) direkt(a, b string) [][2]float64 {
	x, ok := g.je[[2]string{min(a, b), max(a, b)}]
	if !ok {
		return nil
	}
	w := x.punkte()
	if a > b {
		return umgekehrt(w)
	}
	return w
}

// durch liefert den Weg von a nach b über Bahnhöfe, durch die ein Zug ohne Halt fährt: kürzester Weg im Netz der
// Streckendatei (A*), höchstens umweg mal die Luftlinie und mit höchstens suche besuchten Bahnhöfen; sonst nil.
func (g *gleisWege) durch(a, b string) [][2]float64 {
	if g == nil || a == "" || b == "" || a == b || g.suche <= 0 {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.lade()
	la, okA := g.lage[a]
	lb, okB := g.lage[b]
	if !okA || !okB {
		return nil
	}
	grenze := g.umweg * meterZwischen(la, lb)
	dist, vor := map[string]float64{a: 0}, map[string]string{}
	offen := &warteschlange{}
	offen.rein(a, meterZwischen(la, lb))
	for besucht := 0; offen.len() > 0 && besucht < g.suche; besucht++ {
		x := offen.raus()
		if x == b {
			break
		}
		for _, n := range g.netz[x] {
			dn := dist[x] + n.meter
			if alt, ok := dist[n.ziel]; (ok && dn >= alt) || dn > grenze {
				continue
			}
			dist[n.ziel], vor[n.ziel] = dn, x
			offen.rein(n.ziel, dn+meterZwischen(g.lage[n.ziel], lb))
		}
	}
	if _, ok := dist[b]; !ok {
		return nil
	}
	var stationen []string
	for x := b; x != a; x = vor[x] {
		stationen = append(stationen, x)
	}
	stationen = append(stationen, a)
	slices.Reverse(stationen)
	var w [][2]float64
	for i := 1; i < len(stationen); i++ {
		teil := g.direkt(stationen[i-1], stationen[i])
		if len(w) > 0 && len(teil) > 0 {
			teil = teil[1:]
		}
		w = append(w, teil...)
	}
	return w
}

// warteschlange ist eine Vorrangschlange der Suche: kleinste Schätzung zuerst.
type warteschlange struct {
	namen []string
	wert  []float64
}

func (q *warteschlange) len() int { return len(q.namen) }
func (q *warteschlange) rein(n string, w float64) {
	q.namen, q.wert = append(q.namen, n), append(q.wert, w)
	for i := len(q.namen) - 1; i > 0; {
		p := (i - 1) / 2
		if q.wert[p] <= q.wert[i] {
			break
		}
		q.namen[p], q.namen[i], q.wert[p], q.wert[i] = q.namen[i], q.namen[p], q.wert[i], q.wert[p]
		i = p
	}
}
func (q *warteschlange) raus() string {
	n := q.namen[0]
	letzte := len(q.namen) - 1
	q.namen[0], q.wert[0] = q.namen[letzte], q.wert[letzte]
	q.namen, q.wert = q.namen[:letzte], q.wert[:letzte]
	for i := 0; ; {
		l, r, k := 2*i+1, 2*i+2, i
		if l < len(q.wert) && q.wert[l] < q.wert[k] {
			k = l
		}
		if r < len(q.wert) && q.wert[r] < q.wert[k] {
			k = r
		}
		if k == i {
			break
		}
		q.namen[k], q.namen[i], q.wert[k], q.wert[i] = q.namen[i], q.namen[k], q.wert[i], q.wert[k]
		i = k
	}
	return n
}

// meterZwischen ist die Luftlinie zwischen zwei Punkten [lon, lat] in Metern.
func meterZwischen(a, b [2]float64) float64 {
	const r = 6371000.0
	p1, p2 := a[1]*math.Pi/180, b[1]*math.Pi/180
	dp, dl := p2-p1, (b[0]-a[0])*math.Pi/180
	h := math.Sin(dp/2)*math.Sin(dp/2) + math.Cos(p1)*math.Cos(p2)*math.Sin(dl/2)*math.Sin(dl/2)
	return 2 * r * math.Asin(math.Sqrt(h))
}

// laenge ist die Länge eines Wegs in Metern.
func laenge(w [][2]float64) float64 {
	s := 0.0
	for i := 1; i < len(w); i++ {
		s += meterZwischen(w[i-1], w[i])
	}
	return s
}

// liesGleisWege liest die Streckendatei in der Stufe stufe (0: am feinsten; fehlt sie, die feinste vorhandene).
func liesGleisWege(pfad string, stufe int) (map[[2]string]gleisWeg, error) {
	d, err := gleise.LiesDateiStrecken(pfad)
	if err != nil {
		return nil, err
	}
	je := make(map[[2]string]gleisWeg, len(d.Strecken))
	// Kennungen kommen in vielen Wegen vor: einmal ablegen; die kodierten Wege in große Blöcke statt einzeln
	namen := map[string]string{}
	name := func(n string) string {
		if x, ok := namen[n]; ok {
			return x
		}
		n = strings.Clone(n)
		namen[n] = n
		return n
	}
	var block []byte
	text := func(t string) string {
		if len(t) > cap(block)-len(block) {
			block = make([]byte, 0, max(1<<20, len(t)))
		}
		i := len(block)
		block = append(block, t...)
		return unsafe.String(&block[i], len(t))
	}
	for _, s := range d.Strecken {
		if len(s.Stufen) == 0 || s.Von == s.Nach {
			continue
		}
		kodiert := s.Stufen[min(stufe, len(s.Stufen)-1)]
		if punkte, err := gleise.Dekodiere(kodiert); err != nil || len(punkte) < 2 {
			continue
		}
		von, nach := name(s.Von), name(s.Nach)
		je[[2]string{min(von, nach), max(von, nach)}] = gleisWeg{text(kodiert), s.Von > s.Nach}
	}
	return je, nil
}

func umgekehrt(p [][2]float64) [][2]float64 {
	r := make([][2]float64, len(p))
	for i, x := range p {
		r[len(p)-1-i] = x
	}
	return r
}

// planWege liefert je Paar von Halten (Namen, kleinerer zuerst) den Weg in Richtung vom kleineren Namen.
func (d *Dienst) planWege(ctx context.Context, plan *planErgebnis) (map[[2]string][][2]float64, error) {
	wege, offen, brauche := map[[2]string][][2]float64{}, map[[2]string]bool{}, map[verlaufSchluessel]uint64{}
	for _, m := range plan.muster {
		for i := 1; i < len(m.halte); i++ {
			a, b := m.halte[i-1], m.halte[i]
			k := [2]string{min(a.name, b.name), max(a.name, b.name)}
			if _, ok := wege[k]; ok || a.name == b.name {
				continue
			}
			w := d.gleis.weg(a.station, b.station)
			if w == nil {
				w = d.gleis.durch(a.station, b.station)
			}
			if w != nil {
				if a.name > b.name {
					w = umgekehrt(w)
				}
				wege[k] = vereinfache(w, float64(d.e.NetzVerlaufToleranzM))
				delete(offen, k)
				continue
			}
			offen[k] = true
			if m.shape.shape != "" {
				brauche[m.shape] += m.fahrten
			}
		}
	}
	if len(offen) == 0 || d.e.NetzMaxVerlaeufe == 0 {
		return d.strassenWege(plan, wege, offen), nil
	}
	punkte, err := d.ladeVerlaufpunkte(ctx, brauche)
	if err != nil {
		return nil, err
	}
	for _, m := range plan.muster {
		p := punkte[m.shape]
		if len(p) < 2 {
			continue
		}
		ab := 0
		for i := 1; i < len(m.halte); i++ {
			a, b := m.halte[i-1], m.halte[i]
			ia := naechster(p, a.lon, a.lat, ab)
			ib := naechster(p, b.lon, b.lat, ia)
			ab = ib
			k := [2]string{min(a.name, b.name), max(a.name, b.name)}
			// mindestens ein Punkt zwischen den Halten: sonst ist der Verlauf hier nicht genauer als gerade
			if !offen[k] || ib-ia < 2 {
				continue
			}
			// nur, wenn der Verlauf vom geraden Weg abweicht: grobe Verläufe von Halt zu Halt bleiben offen für die Straßen
			w := vereinfache(slices.Clone(p[ia:ib+1]), float64(d.e.NetzVerlaufToleranzM))
			if len(w) < 3 {
				continue
			}
			if a.name > b.name {
				w = umgekehrt(w)
			}
			wege[k] = w
			delete(offen, k)
		}
	}
	return d.strassenWege(plan, wege, offen), nil
}

// strassenWege legt die noch offenen Paare auf die Straßen (Streckendatei des Dienstes strassen).
func (d *Dienst) strassenWege(plan *planErgebnis, wege map[[2]string][][2]float64, offen map[[2]string]bool) map[[2]string][][2]float64 {
	if d.strasse == nil || len(offen) == 0 {
		return wege
	}
	for _, m := range plan.muster {
		for i := 1; i < len(m.halte); i++ {
			a, b := m.halte[i-1], m.halte[i]
			k := [2]string{min(a.name, b.name), max(a.name, b.name)}
			if !offen[k] {
				continue
			}
			if w := d.strasse.weg(a.station, b.station); w != nil {
				if a.name > b.name {
					w = umgekehrt(w)
				}
				wege[k] = vereinfache(w, float64(d.e.NetzVerlaufToleranzM))
				delete(offen, k)
			}
		}
	}
	return wege
}

var abfrageLadeVerlaufpunkte = datenbank.Benenne("lade_verlaufpunkte")

// ladeVerlaufpunkte holt die Punkte der Verläufe, die meistgefahrenen zuerst, höchstens editor.netz_max_verlaeufe.
func (d *Dienst) ladeVerlaufpunkte(ctx context.Context, brauche map[verlaufSchluessel]uint64) (map[verlaufSchluessel][][2]float64, error) {
	liste := make([]verlaufSchluessel, 0, len(brauche))
	for k := range brauche {
		liste = append(liste, k)
	}
	slices.SortFunc(liste, func(a, b verlaufSchluessel) int {
		return cmp.Or(cmp.Compare(brauche[b], brauche[a]), strings.Compare(a.shape, b.shape))
	})
	liste = liste[:min(len(liste), d.e.NetzMaxVerlaeufe)]
	shapes, versionen := make([]string, len(liste)), []string{}
	for i, k := range liste {
		shapes[i] = k.shape
		if !slices.Contains(versionen, k.version) {
			versionen = append(versionen, k.version)
		}
	}
	rows, err := d.l.Zeilen(d.grenzen(ctx), abfrageLadeVerlaufpunkte, "SELECT version, shape_id, groupArray(lon), groupArray(lat) FROM (SELECT version, shape_id, seq, lon, lat FROM gtfs_verlaufpunkt"+
		" WHERE quelle = @plan AND version IN (@versionen) AND shape_id IN (@shapes) ORDER BY version, shape_id, seq) GROUP BY version, shape_id",
		clickhouse.Named("plan", d.e.NetzFahrplan), clickhouse.Named("versionen", versionen), clickhouse.Named("shapes", shapes))
	if err != nil {
		return nil, uebersetze(err)
	}
	defer rows.Close()
	punkte := map[verlaufSchluessel][][2]float64{}
	for rows.Next() {
		var k verlaufSchluessel
		var lon, lat []float32
		if err := rows.Scan(&k.version, &k.shape, &lon, &lat); err != nil {
			return nil, uebersetze(err)
		}
		p := make([][2]float64, len(lon))
		for i := range lon {
			p[i] = [2]float64{float64(lon[i]), float64(lat[i])}
		}
		punkte[k] = p
	}
	if err := rows.Err(); err != nil {
		return nil, uebersetze(err)
	}
	return punkte, nil
}

// naechster liefert den Punkt von p ab Index ab, der (lon, lat) am nächsten liegt.
func naechster(p [][2]float64, lon, lat float64, ab int) int {
	kx := math.Cos(lat * math.Pi / 180)
	best, wo := math.Inf(1), ab
	for i := ab; i < len(p); i++ {
		dx, dy := (p[i][0]-lon)*kx, p[i][1]-lat
		if d := dx*dx + dy*dy; d < best {
			best, wo = d, i
		}
	}
	return wo
}

// vereinfache lässt Punkte weg, die höchstens toleranz Meter von der Linie zwischen ihren Nachbarn liegen
// (Douglas-Peucker, Abstand in einer örtlichen Ebene), und rundet auf fünf Nachkommastellen (rund 1 m).
func vereinfache(p [][2]float64, toleranz float64) [][2]float64 {
	if len(p) < 3 {
		return p
	}
	kx := 111320 * math.Cos(p[0][1]*math.Pi/180) // Meter je Grad Länge
	const ky = 110540.0                          // Meter je Grad Breite
	behalte := make([]bool, len(p))
	behalte[0], behalte[len(p)-1] = true, true
	type stueck struct{ a, b int }
	stapel := []stueck{{0, len(p) - 1}}
	for len(stapel) > 0 {
		s := stapel[len(stapel)-1]
		stapel = stapel[:len(stapel)-1]
		ax, ay, bx, by := p[s.a][0]*kx, p[s.a][1]*ky, p[s.b][0]*kx, p[s.b][1]*ky
		dx, dy := bx-ax, by-ay
		laenge := dx*dx + dy*dy
		weit, wo := 0.0, -1
		for i := s.a + 1; i < s.b; i++ {
			px, py := p[i][0]*kx, p[i][1]*ky
			var abst float64
			if laenge == 0 {
				abst = math.Hypot(px-ax, py-ay)
			} else {
				u := max(0, min(1, ((px-ax)*dx+(py-ay)*dy)/laenge))
				abst = math.Hypot(px-(ax+u*dx), py-(ay+u*dy))
			}
			if abst > weit {
				weit, wo = abst, i
			}
		}
		if wo >= 0 && weit > toleranz {
			behalte[wo] = true
			stapel = append(stapel, stueck{s.a, wo}, stueck{wo, s.b})
		}
	}
	r := make([][2]float64, 0, len(p)/4+2)
	for i, x := range p {
		if behalte[i] {
			r = append(r, [2]float64{math.Round(x[0]*1e5) / 1e5, math.Round(x[1]*1e5) / 1e5})
		}
	}
	return r
}

// wegFuer liefert den Weg einer Kante in Richtung von Halt a (Name) zu b, sonst nil.
func wegFuer(wege map[[2]string][][2]float64, a, b string) [][2]float64 {
	w, ok := wege[[2]string{min(a, b), max(a, b)}]
	if !ok {
		return nil
	}
	if a > b {
		return umgekehrt(w)
	}
	return w
}
