// Package sperre weist Besucher aus bestimmten Ländern ab (auskunft.sperr_laender). Die Adressen eines Landes stammen aus
// öffentlichen Listen mit einem Netz je Zeile (etwa ipdeny.com); die Sperre lädt sie beim Start aus dem Ordner
// auskunft.sperr_ordner, holt sie danach im Abstand auskunft.sperr_auffrischen neu und behält die alte Liste, wenn ein
// Abruf misslingt. Die Adresse des Besuchers steht in der Kopfzeile auskunft.sperr_ip_kopf, die der Proxy setzt.
package sperre

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oepnvnet/server/internal/absturz"
	"github.com/prometheus/client_golang/prometheus"
)

// Optionen sind die Einstellungen der Sperre (auskunft.sperr_*).
type Optionen struct {
	Laender     []string      // Ländercodes in Kleinbuchstaben (cn)
	QuelleV4    string        // Adresse der IPv4-Liste mit {land}
	QuelleV6    string        // Adresse der IPv6-Liste mit {land}
	Auffrischen time.Duration // so alt darf eine Liste werden, bevor sie neu geholt wird
	Wiederholen time.Duration // Wartezeit nach einem misslungenen Abruf
	Zeitlimit   time.Duration // Zeitlimit eines Abrufs
	MaxBytes    int64         // größte erlaubte Liste
	Ordner      string        // Zwischenspeicher der Listen; leer: nur im Arbeitsspeicher
	Ausnahmen   []string      // Netze und Adressen, die nie abgewiesen werden
	IPKopf      string        // Kopfzeile mit der Adresse des Besuchers; leer: Adresse der Verbindung
	Text        string        // Antworttext mit {land}
	Agent       string        // Browserkennung der Abrufe
	Client      *http.Client  // Vorgabe: eigener Client mit Zeitlimit
}

type bereich struct {
	von, bis netip.Addr
	land     string
}

type tabelle struct{ v4, v6 []bereich }

type liste struct {
	netze []netip.Prefix
	stand time.Time
}

// Sperre prüft Adressen gegen die Netze der gesperrten Länder.
type Sperre struct {
	o          Optionen
	log        *slog.Logger
	ausnahmen  []netip.Prefix
	tab        atomic.Pointer[tabelle]
	mu         sync.Mutex
	listen     map[string]*liste // "cn/4", "cn/6"
	abgewiesen *prometheus.CounterVec
	netzeAnz   *prometheus.GaugeVec
}

// Neu prüft die Optionen und legt die Sperre an. Sie sperrt erst, wenn Lauf oder Aktualisiere Listen geladen hat.
func Neu(o Optionen, log *slog.Logger) (*Sperre, error) {
	if len(o.Laender) == 0 {
		return nil, errors.New("Die Sperre braucht mindestens ein Land (auskunft.sperr_laender), etwa [\"cn\"].")
	}
	s := &Sperre{o: o, log: log, listen: map[string]*liste{}}
	for _, a := range o.Ausnahmen {
		p, err := parseNetz(a)
		if err != nil {
			return nil, fmt.Errorf("auskunft.sperr_ausnahmen enthält %q. Ein Netz wie 10.0.0.0/8 oder eine Adresse eintragen: %w", a, err)
		}
		s.ausnahmen = append(s.ausnahmen, p)
	}
	if o.Client == nil {
		s.o.Client = &http.Client{Timeout: o.Zeitlimit}
	}
	s.abgewiesen = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "fahrtenschreiber_sperre_abgewiesen_total", Help: "Anfragen, die die Länder-Sperre abgewiesen hat"}, []string{"land"})
	s.netzeAnz = prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "fahrtenschreiber_sperre_netze", Help: "Netze je gesperrtem Land und Adressfamilie"}, []string{"land", "familie"})
	return s, nil
}

// Registriere meldet die Zähler an.
func (s *Sperre) Registriere(r prometheus.Registerer) {
	r.MustRegister(s.abgewiesen, s.netzeAnz)
}

func parseNetz(s string) (netip.Prefix, error) {
	s = strings.TrimSpace(s)
	if p, err := netip.ParsePrefix(s); err == nil {
		return p.Masked(), nil
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, err
	}
	a = a.Unmap()
	return netip.PrefixFrom(a, a.BitLen()), nil
}

// Liest eine Liste mit einem Netz je Zeile; Leerzeilen und Zeilen mit # davor werden übergangen. Eine Antwort, die kaum
// aus Netzen besteht (eine Fehlerseite), gilt als Fehler.
func leseListe(r io.Reader, max int64) ([]netip.Prefix, error) {
	lr := &io.LimitedReader{R: r, N: max + 1}
	sc := bufio.NewScanner(lr)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	var netze []netip.Prefix
	schlecht := 0
	for sc.Scan() {
		z := strings.TrimSpace(sc.Text())
		if z == "" || strings.HasPrefix(z, "#") {
			continue
		}
		p, err := parseNetz(z)
		if err != nil {
			schlecht++
			continue
		}
		netze = append(netze, p)
	}
	if lr.N <= 0 {
		return nil, fmt.Errorf("Die Liste ist größer als %d Bytes (auskunft.sperr_max_mb)", max)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(netze) == 0 || schlecht*20 > len(netze) {
		return nil, fmt.Errorf("Die Antwort ist keine Liste von Netzen (%d gültige, %d ungültige Zeilen)", len(netze), schlecht)
	}
	return netze, nil
}

func letzte(p netip.Prefix) netip.Addr {
	a := p.Masked().Addr()
	b := a.As16()
	bits := p.Bits()
	if a.Is4() {
		bits += 96
	}
	for i := bits; i < 128; i++ {
		b[i/8] |= 1 << (7 - i%8)
	}
	r := netip.AddrFrom16(b)
	if a.Is4() {
		r = r.Unmap()
	}
	return r
}

func ordne(b []bereich) []bereich {
	sort.Slice(b, func(i, j int) bool { return b[i].von.Compare(b[j].von) < 0 })
	var aus []bereich
	for _, e := range b {
		if n := len(aus); n > 0 {
			nach := aus[n-1].bis.Next()
			if !nach.IsValid() || e.von.Compare(nach) <= 0 {
				if e.bis.Compare(aus[n-1].bis) > 0 {
					aus[n-1].bis = e.bis
				}
				continue
			}
		}
		aus = append(aus, e)
	}
	return aus
}

func suche(b []bereich, a netip.Addr) (string, bool) {
	i := sort.Search(len(b), func(i int) bool { return b[i].von.Compare(a) > 0 }) - 1
	if i >= 0 && a.Compare(b[i].bis) <= 0 {
		return b[i].land, true
	}
	return "", false
}

// baue setzt die Tabelle aus allen geladenen Listen neu zusammen. Der Aufrufer hält s.mu.
func (s *Sperre) baue() {
	var t tabelle
	for _, land := range s.o.Laender {
		for _, fam := range []string{"4", "6"} {
			l := s.listen[land+"/"+fam]
			if l == nil {
				continue
			}
			for _, p := range l.netze {
				b := bereich{von: p.Masked().Addr(), bis: letzte(p), land: land}
				if b.von.Is4() {
					t.v4 = append(t.v4, b)
				} else {
					t.v6 = append(t.v6, b)
				}
			}
			s.netzeAnz.WithLabelValues(land, fam).Set(float64(len(l.netze)))
		}
	}
	t.v4, t.v6 = ordne(t.v4), ordne(t.v6)
	s.tab.Store(&t)
}

// Gesperrt meldet das Land, dessen Liste die Adresse nennt. Adressen aus den Ausnahmen und unlesbare Adressen sind nie
// gesperrt.
func (s *Sperre) Gesperrt(adresse string) (land string, ok bool) {
	a, err := netip.ParseAddr(strings.TrimSpace(adresse))
	if err != nil {
		return "", false
	}
	a = a.Unmap()
	for _, p := range s.ausnahmen {
		if p.Contains(a) {
			return "", false
		}
	}
	t := s.tab.Load()
	if t == nil {
		return "", false
	}
	if a.Is4() {
		return suche(t.v4, a)
	}
	return suche(t.v6, a)
}

// Adresse liefert die Adresse des Besuchers: die erste Adresse der Kopfzeile, sonst die der Verbindung.
func (s *Sperre) Adresse(r *http.Request) string {
	if k := s.o.IPKopf; k != "" {
		if v := strings.TrimSpace(strings.Split(r.Header.Get(k), ",")[0]); v != "" {
			return v
		}
	}
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

// Handler weist Anfragen aus gesperrten Ländern mit 403 und einem Text ab, der Land und nächsten Schritt nennt.
func (s *Sperre) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if land, ok := s.Gesperrt(s.Adresse(r)); ok {
			s.abgewiesen.WithLabelValues(land).Inc()
			k := w.Header()
			k.Set("Content-Type", "text/plain; charset=utf-8")
			k.Set("Cache-Control", "no-store")
			k.Set("X-Robots-Tag", "noindex")
			w.WriteHeader(http.StatusForbidden)
			if r.Method != http.MethodHead {
				io.WriteString(w, strings.ReplaceAll(s.o.Text, "{land}", strings.ToUpper(land)))
			}
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Sperre) datei(land, fam string) string {
	if s.o.Ordner == "" {
		return ""
	}
	return filepath.Join(s.o.Ordner, land+"-v"+fam+".zone")
}

// LadeZwischenspeicher liest die Listen aus dem Ordner; der Stand ist die Änderungszeit der Datei.
func (s *Sperre) LadeZwischenspeicher() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, land := range s.o.Laender {
		for _, fam := range []string{"4", "6"} {
			pfad := s.datei(land, fam)
			if pfad == "" {
				continue
			}
			f, err := os.Open(pfad)
			if err != nil {
				continue
			}
			netze, err := leseListe(f, s.o.MaxBytes)
			st, _ := f.Stat()
			f.Close()
			if err != nil {
				s.log.Warn("Zwischengespeicherte Sperrliste unbrauchbar, sie wird neu geholt", "datei", pfad, "fehler", err)
				continue
			}
			stand := time.Time{}
			if st != nil {
				stand = st.ModTime()
			}
			s.listen[land+"/"+fam] = &liste{netze: netze, stand: stand}
		}
	}
	s.baue()
}

func (s *Sperre) hole(ctx context.Context, url string) ([]netip.Prefix, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, nil, err
	}
	if s.o.Agent != "" {
		req.Header.Set("User-Agent", s.o.Agent)
	}
	res, err := s.o.Client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("Die Quelle antwortet mit Status %d", res.StatusCode)
	}
	roh, err := io.ReadAll(io.LimitReader(res.Body, s.o.MaxBytes+1))
	if err != nil {
		return nil, nil, err
	}
	netze, err := leseListe(strings.NewReader(string(roh)), s.o.MaxBytes)
	return netze, roh, err
}

// Aktualisiere holt die Listen, die älter sind als auskunft.sperr_auffrischen, und nennt die Wartezeit bis zum nächsten
// Aufruf. Misslingt ein Abruf, bleibt die alte Liste gültig und der Aufruf kommt nach auskunft.sperr_wiederholen wieder.
func (s *Sperre) Aktualisiere(ctx context.Context) time.Duration {
	warte := s.o.Auffrischen
	for _, land := range s.o.Laender {
		for _, fam := range []string{"4", "6"} {
			s.mu.Lock()
			alt := s.listen[land+"/"+fam]
			s.mu.Unlock()
			if alt != nil {
				if rest := s.o.Auffrischen - time.Since(alt.stand); rest > 0 {
					warte = min(warte, rest)
					continue
				}
			}
			vorlage := s.o.QuelleV4
			if fam == "6" {
				vorlage = s.o.QuelleV6
			}
			url := strings.ReplaceAll(vorlage, "{land}", land)
			netze, roh, err := s.hole(ctx, url)
			if err != nil {
				if ctx.Err() != nil {
					return s.o.Wiederholen
				}
				bisher := 0
				if alt != nil {
					bisher = len(alt.netze)
				}
				s.log.Warn("Sperrliste ließ sich nicht holen; die bisherige Liste gilt weiter, neuer Versuch folgt",
					"land", land, "quelle", url, "fehler", err, "wiederholen", s.o.Wiederholen.String(), "bisher_netze", bisher)
				warte = min(warte, s.o.Wiederholen)
				continue
			}
			if pfad := s.datei(land, fam); pfad != "" {
				if err := schreibe(pfad, roh); err != nil {
					s.log.Warn("Sperrliste nicht zwischengespeichert; sie gilt bis zum Neustart", "datei", pfad, "fehler", err)
				}
			}
			s.setze(land+"/"+fam, &liste{netze: netze, stand: time.Now()})
			s.log.Info("Sperrliste geladen", "land", land, "familie", "IPv"+fam, "netze", len(netze))
		}
	}
	return max(warte, time.Millisecond) // Schutz vor einer Schleife ohne Pause
}

// setze nimmt eine Liste auf. Stürzt der Bau ab, gilt die bisherige weiter, und der nächste Aufruf holt sie noch einmal.
func (s *Sperre) setze(name string, neu *liste) {
	s.mu.Lock()
	defer s.mu.Unlock()
	alt, gebaut := s.listen[name], false
	defer func() {
		if !gebaut {
			s.listen[name] = alt
		}
	}()
	s.listen[name] = neu
	s.baue()
	gebaut = true
}

func schreibe(pfad string, inhalt []byte) error {
	if err := os.MkdirAll(filepath.Dir(pfad), 0o755); err != nil {
		return err
	}
	tmp := pfad + ".neu"
	if err := os.WriteFile(tmp, inhalt, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, pfad)
}

// Lauf lädt den Zwischenspeicher, holt fehlende oder alte Listen und wiederholt das bis zum Ende des Kontexts.
func (s *Sperre) Lauf(ctx context.Context) {
	absturz.Sicher(s.log, "Lesen der Sperrlisten", func() error { s.LadeZwischenspeicher(); return nil })
	for {
		warte := s.o.Wiederholen
		absturz.Sicher(s.log, "Laden der Sperrlisten", func() error { warte = s.Aktualisiere(ctx); return nil })
		select {
		case <-ctx.Done():
			return
		case <-time.After(warte):
		}
	}
}
