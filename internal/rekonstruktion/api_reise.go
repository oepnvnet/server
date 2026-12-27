package rekonstruktion

import (
	"cmp"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/oepnvnet/server/internal/api/vertrag"
)

// Zusammenfassung von Reisezeiten je Verbindung, mit denselben Regeln wie die Seite „Verbindung“ (abfahrten.ts und
// rangliste.ts in oepnvnet/frontend): Eine Verbindung ist dieselbe Kette von Linien zur gleichen Zeit, Fahrzeiten zählen ab
// ihrer Abfahrt, und an derselben Stelle der Rangliste stehen beide.

const (
	reisePuenktlichBis = 5 // höchstens so viele Minuten später am Ziel gilt als pünktlich
	reiseGleicherZug   = 3 // dieselbe Kette bis zu so vielen Minuten früher oder später ist dieselbe Verbindung
)

type reisetag struct {
	tag            string
	ab, plan, wart int
	ist            *int
	verpasst       bool
	unbekannt      bool
	zuege, umstieg []string
}

func minuteAus(hhmm string) int {
	if len(hhmm) != 5 {
		return 0
	}
	z := func(i int) int { return int(hhmm[i]-'0')*10 + int(hhmm[i+1]-'0') }
	return z(0)*60 + z(3)
}

func median(w []int) int {
	s := slices.Sorted(slices.Values(w))
	h := len(s) / 2
	if len(s)%2 == 1 {
		return s[h]
	}
	return int(math.Round(float64(s[h-1]+s[h]) / 2))
}

func fasseZusammen(abfahrten []ReiseAbfahrt) []vertrag.Verbindung {
	alleTage := map[string]bool{}
	type gruppe struct {
		kette  string
		erstes int
		tage   map[string]reisetag
	}
	var gruppen []*gruppe
	for _, a := range abfahrten {
		raster := minuteAus(a.Ab)
		for _, f := range a.Fahrten {
			alleTage[f.Tag] = true
			if f.SollMin == nil || f.ZugAb == "" {
				continue // keine Verbindung im Plan
			}
			ab := minuteAus(f.ZugAb)
			if ab < raster-60 {
				ab += 24 * 60 // nach Mitternacht
			}
			t := reisetag{tag: f.Tag, ab: ab, wart: ab - raster, plan: raster + *f.SollMin - ab, unbekannt: f.OhneEchtzeit}
			var linien []string
			for i, x := range f.Abschnitte {
				linien, t.zuege = append(linien, x.Linie), append(t.zuege, x.Zug)
				if i < len(f.Abschnitte)-1 {
					t.umstieg = append(t.umstieg, x.Nach)
				}
			}
			if len(t.zuege) == 0 {
				linien, t.zuege = []string{f.Linie}, []string{cmp.Or(f.Zug, f.Linie)}
			}
			if f.IstMin != nil {
				t.ist = zeiger(raster + *f.IstMin - ab)
			}
			t.verpasst = f.Gerissen && slices.Contains(t.umstieg, f.Riss)
			kette := strings.Join(linien, "|")
			i := slices.IndexFunc(gruppen, func(g *gruppe) bool {
				return g.kette == kette && g.erstes-ab <= reiseGleicherZug && ab-g.erstes <= reiseGleicherZug
			})
			if i < 0 {
				gruppen = append(gruppen, &gruppe{kette, ab, map[string]reisetag{}})
				i = len(gruppen) - 1
			}
			// führen zwei Abfahrtszeiten an einem Tag zum selben Zug, zählt die mit der kürzesten Wartezeit
			if alt, ok := gruppen[i].tage[f.Tag]; !ok || t.wart < alt.wart {
				gruppen[i].tage[f.Tag] = t
			}
		}
	}
	aus := []vertrag.Verbindung{}
	for _, g := range gruppen {
		v := vertrag.Verbindung{UmstiegIn: []string{}}
		var plan, ist, ab []int
		namen := map[string]int{}
		for _, tag := range slices.Sorted(maps.Keys(g.tage)) {
			t := g.tage[tag]
			plan, ab = append(plan, t.plan), append(ab, t.ab)
			if len(v.UmstiegIn) == 0 && len(t.umstieg) > 0 {
				v.UmstiegIn = t.umstieg
			}
			k := strings.Join(t.zuege, "|")
			if namen[k]++; v.Zuege == nil || namen[k] > namen[strings.Join(v.Zuege, "|")] {
				v.Zuege = t.zuege
			}
			if t.unbekannt {
				continue
			}
			v.Tage++
			if t.verpasst {
				v.AnschlussVerpasstTage++
			}
			if t.ist == nil {
				v.NichtAngekommenTage++
				continue
			}
			ist = append(ist, *t.ist)
			if *t.ist-t.plan <= reisePuenktlichBis {
				v.PuenktlichTage++
			}
		}
		if v.Tage == 0 {
			continue
		}
		v.Ab, v.DauerGeplantMin = haeufigsteUhr(ab), median(plan)
		if len(ist) > 0 {
			v.DauerMeistMin, v.DauerHoechstensMin = zeiger(median(ist)), zeiger(slices.Max(ist))
		}
		aus = append(aus, v)
	}
	slices.SortStableFunc(aus, func(x, y vertrag.Verbindung) int {
		return cmp.Or(cmp.Compare(x.Ab, y.Ab), strings.Compare(strings.Join(x.Zuege, "|"), strings.Join(y.Zuege, "|")))
	})
	rang := make([]*vertrag.Verbindung, len(aus))
	for i := range aus {
		rang[i] = &aus[i]
	}
	// was an weniger als der Hälfte der Tage fuhr, empfiehlt auch die Seite nicht (selten in rangliste.ts); hier steht es hinten
	selten := func(v *vertrag.Verbindung) int { return map[bool]int{true: 1}[v.Tage < (len(alleTage)+1)/2] }
	slices.SortStableFunc(rang, func(x, y *vertrag.Verbindung) int { return cmp.Or(cmp.Compare(selten(x), selten(y)), reiseRang(x, y)) })
	for i, v := range rang {
		v.Rang = i + 1
	}
	return aus
}

// reiseRang ordnet nach Verlässlichkeit: ohne verpassten Anschluss zuerst, dann jeden Tag pünktlich vor meist vor oft zu
// spät, dann der Anteil pünktlicher Tage samt ihrer Zahl, dann die Verspätung eines gewöhnlichen und des schlechtesten Tags,
// zuletzt weniger Umstiege.
func reiseRang(x, y *vertrag.Verbindung) int {
	verpasst := func(v *vertrag.Verbindung) int { return min(v.AnschlussVerpasstTage, 1) }
	gruppe := func(v *vertrag.Verbindung) int {
		switch {
		case v.AnschlussVerpasstTage > 0 || v.DauerMeistMin == nil:
			return 2
		case v.PuenktlichTage == v.Tage:
			return 0
		case 3*v.PuenktlichTage >= 2*v.Tage:
			return 1
		}
		return 2
	}
	// 5 von 5 Tagen sagen mehr als 3 von 3: als wären je ein pünktlicher und ein unpünktlicher Tag schon dabei (Laplace)
	belegt := func(v *vertrag.Verbindung) float64 { return float64(v.PuenktlichTage+1) / float64(v.Tage+2) }
	spaeter := func(v *vertrag.Verbindung, dauer *int) int {
		if dauer == nil {
			return math.MaxInt
		}
		return max(0, *dauer-v.DauerGeplantMin)
	}
	hoechstens := func(v *vertrag.Verbindung) int {
		if v.NichtAngekommenTage > 0 {
			return math.MaxInt
		}
		return spaeter(v, v.DauerHoechstensMin)
	}
	return cmp.Or(cmp.Compare(verpasst(x), verpasst(y)), cmp.Compare(gruppe(x), gruppe(y)), cmp.Compare(belegt(y), belegt(x)),
		cmp.Compare(spaeter(x, x.DauerMeistMin), spaeter(y, y.DauerMeistMin)), cmp.Compare(hoechstens(x), hoechstens(y)), cmp.Compare(len(x.UmstiegIn), len(y.UmstiegIn)))
}

// haeufigsteUhr ist die häufigste Abfahrt als HH:MM, bei Gleichstand die früheste.
func haeufigsteUhr(ab []int) string {
	n := map[int]int{}
	for _, m := range ab {
		n[m]++
	}
	beste := ab[0]
	for m, k := range n {
		if k > n[beste] || k == n[beste] && m < beste {
			beste = m
		}
	}
	return uhrText(beste)
}

func uhrText(m int) string {
	m %= 24 * 60
	return string([]byte{byte('0' + m/600), byte('0' + m/60%10), ':', byte('0' + m%60/10), byte('0' + m%10)})
}
