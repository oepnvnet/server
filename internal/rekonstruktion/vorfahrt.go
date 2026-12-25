package rekonstruktion

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

// vorfahrt lässt Reisen der Seite vor denen der API rechnen. Beide teilen sich Platz und Speicher
// (auskunft.reise_zeiten_gleichzeitig). Beginnt auf der Seite eine Rechnung, bricht der laufende Tag der API sofort ab und
// beginnt neu, sobald die Seite fertig ist; die schon fertigen Tage bleiben. So wartet kein Besucher auf ein Programm. Nach
// jedem Tag ruht die API so lange, wie er gerechnet hat: Sie nimmt der übrigen Seite höchstens einen halben Kern.
type vorfahrt struct {
	mu        sync.Mutex
	amRechnen int // Rechnungen der Seite
	frei      chan struct{}
	laufend   map[*apiTag]bool
}

// apiTag ist ein Tag, den die API gerade rechnet.
type apiTag struct {
	n     *nachrang
	stopp func()
}

// nachrang kennzeichnet eine Rechnung der API. gehoben: Ein Besucher der Seite wartet auf dieselbe Rechnung
// (reiseAuftrag.hoere); geht er, gilt wieder der Rang der API.
type nachrang struct {
	gehoben atomic.Bool
	pause   atomic.Int64 // Rechenzeit des vorigen Tags in Nanosekunden, so lange ruht sie vor dem nächsten
}

type nachrangSchluessel struct{}

func mitNachrang(ctx context.Context, n *nachrang) context.Context {
	return context.WithValue(ctx, nachrangSchluessel{}, n)
}

func nachrangAus(ctx context.Context) *nachrang {
	n, _ := ctx.Value(nachrangSchluessel{}).(*nachrang)
	return n
}

// seite meldet eine Rechnung der Seite an und unterbricht die der API; die Rückgabe meldet sie ab.
func (v *vorfahrt) seite() func() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.amRechnen++; v.frei == nil {
		v.frei = make(chan struct{})
	}
	for t := range v.laufend {
		if !t.n.gehoben.Load() {
			t.stopp()
		}
	}
	return func() {
		v.mu.Lock()
		defer v.mu.Unlock()
		if v.amRechnen--; v.amRechnen == 0 {
			v.weiter()
		}
	}
}

func (v *vorfahrt) weiter() {
	if v.frei != nil {
		close(v.frei)
		v.frei = nil
	}
}

// hebe gibt einer Rechnung der API denselben Rang wie denen der Seite.
func (v *vorfahrt) hebe(n *nachrang) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if !n.gehoben.Swap(true) && v.frei != nil {
		v.weiter() // wer wartet, prüft neu
		v.frei = make(chan struct{})
	}
}

// mitNachrang führt rechne aus: sofort, wenn ctx zu einer Rechnung der Seite gehört, sonst nur, solange die Seite nicht
// rechnet, und von vorn, wenn sie dazwischenkam.
func (v *vorfahrt) mitNachrang(ctx context.Context, rechne func(context.Context) ([]ReiseFahrt, error)) ([]ReiseFahrt, error) {
	n := nachrangAus(ctx)
	if n != nil && !n.gehoben.Load() {
		select {
		case <-time.After(time.Duration(n.pause.Swap(0))):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	for {
		if n == nil || n.gehoben.Load() {
			return rechne(ctx)
		}
		v.mu.Lock()
		if v.amRechnen > 0 && !n.gehoben.Load() {
			warte := v.frei
			v.mu.Unlock()
			select {
			case <-warte:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		eigen, stopp := context.WithCancel(ctx)
		tag := &apiTag{n, stopp}
		if v.laufend == nil {
			v.laufend = map[*apiTag]bool{}
		}
		v.laufend[tag] = true
		v.mu.Unlock()
		beginn := time.Now()
		f, err := rechne(eigen)
		n.pause.Store(int64(time.Since(beginn)))
		v.mu.Lock()
		delete(v.laufend, tag)
		v.mu.Unlock()
		verdraengt := eigen.Err() != nil && ctx.Err() == nil
		stopp()
		if !verdraengt { // verdrängt zählt auch ein Ergebnis ohne Fehler nicht: die letzten Suchen können fehlen
			return f, err
		}
	}
}

// genutztBeimLaden ist die Zeit, nach der verdraenge einen neu geladenen Tag einordnet: Ein Tag, den nur die API braucht,
// gilt als lange ungenutzt und weicht als erster wieder. So verdrängen viele Fragen der API nach alten Tagen nicht die Tage,
// mit denen die Seite arbeitet. Braucht die Seite ihn auch, zählt er ab da wie jeder andere.
func genutztBeimLaden(ctx context.Context) time.Time {
	if nachrangAus(ctx) != nil {
		return time.Now().AddDate(-10, 0, 0)
	}
	return time.Now()
}
