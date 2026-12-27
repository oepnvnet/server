package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/cespare/xxhash/v2"
	"github.com/oepnvnet/server/internal/absturz"

	"github.com/oepnvnet/server/internal/abfrage"
	"github.com/oepnvnet/server/internal/api"
	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/gattung"
	"github.com/oepnvnet/server/internal/grenzen"
	"github.com/oepnvnet/server/internal/kalender"
	"github.com/oepnvnet/server/internal/nutzung"
	"github.com/oepnvnet/server/internal/oberflaeche"
	"github.com/oepnvnet/server/internal/rekonstruktion"
	"github.com/oepnvnet/server/internal/sperre"
	"github.com/oepnvnet/server/internal/status"
)

// befehlAuskunft startet den Dienst für die Rekonstruktion von Reisen.
func befehlAuskunft(e einstellungen.Einstellungen, getenv func(string) string) error {
	log := dienstLog("auskunft")
	signale, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, brichAb := context.WithCancelCause(signale)
	defer brichAb(nil)
	ch, err := verbindeMitWarten(ctx, e, getenv, log)
	if err != nil {
		return err
	}
	defer ch.Schliesse()
	a := e.Auskunft
	geo := rekonstruktion.NeueGeo(a.PhotonURL, a.PhotonParameter, e.Abruf.Nutzeragent, a.GeoZeitlimit.D())
	quelle := rekonstruktion.CHQuelle{CH: ch}
	if a.FahrplanStand != "" {
		if quelle.FahrplanStand, err = time.Parse(time.DateOnly, a.FahrplanStand); err != nil {
			return fmt.Errorf("auskunft.fahrplan_stand %q ist kein Datum: %w", a.FahrplanStand, err)
		}
		log.Info("Fahrplan eines vergangenen Tages (auskunft.fahrplan_stand); nur für den Neuaufbau alter Fakten", "stand", a.FahrplanStand)
	}
	ak, err := rekonstruktion.NeueAuskunft(a, quelle, geo, log)
	if err != nil {
		return err
	}
	if err := ak.MitBetreibern(e.Editor); err != nil {
		return err
	}
	ob := oberflaeche.Neu(a.OberflaecheOrdner, e.Editor)
	if err := ob.Pruefe(); err != nil {
		log.Warn(err.Error()) // die Auskunft läuft trotzdem; die Seiten antworten bis dahin mit 503
	}
	ak.MitOberflaeche(ob)
	gattungen, err := gattung.Lies(a.Gattungen)
	if err != nil {
		return err
	}
	if len(a.SperrLaender) > 0 {
		sp, err := sperre.Neu(sperre.Optionen{Laender: a.SperrLaender, QuelleV4: a.SperrQuelleV4, QuelleV6: a.SperrQuelleV6, Auffrischen: a.SperrAuffrischen.D(),
			Wiederholen: a.SperrWiederholen.D(), Zeitlimit: a.SperrZeitlimit.D(), MaxBytes: int64(a.SperrMaxMB) << 20, Ordner: a.SperrOrdner,
			Ausnahmen: a.SperrAusnahmen, IPKopf: a.SperrIPKopf, Text: a.SperrText, Agent: e.Abruf.Nutzeragent}, dienstLog("sperre"))
		if err != nil {
			return err
		}
		ak.MitSperre(sp)
		go sp.Lauf(ctx)
		log.Info("Länder-Sperre aktiv", "laender", a.SperrLaender, "ausnahmen", len(a.SperrAusnahmen))
	}
	if st := e.Statistik; st.Aktiv {
		z, err := baueZaehler(st, a.Zeitzone, ch)
		if err != nil {
			return err
		}
		ak.MitNutzung(z)
		go z.Lauf(ctx)
		go raeumeNutzungAuf(ctx, ch, st.Aufbewahrung, log)
	}
	vorab := []func(context.Context) error{func(ctx context.Context) error { _, err := ak.Startzahlen(ctx); return err }}
	if ed := e.Editor; ed.Aktiv {
		lesepasswort := getenv("CLICKHOUSE_EDITOR_PASSWORT")
		if lesepasswort == "" {
			return fmt.Errorf("CLICKHOUSE_EDITOR_PASSWORT ist nicht gesetzt. Kennwort für den Leser %s in deploy/.env eintragen oder editor.aktiv = false setzen.", ed.ClickHouseBenutzer)
		}
		if err := ch.RichteLeserEin(ctx, e.ClickHouse.Datenbank, ed.ClickHouseBenutzer, lesepasswort, ed.MaxDauer.D(), ed.MaxSpeicher); err != nil {
			return err
		}
		if err := ch.TeileAnkunftNachTagen(ctx, log); err != nil {
			return err
		}
		if ed.FaktenSchreiben { // nur eine Auskunft schreibt; daneben liest eine zweite weiter
			if err := ch.RichteAktuelleEin(ctx); err != nil {
				return err
			}
		}
		leser, err := datenbank.VerbindeLeser(ctx, e.ClickHouse, ed.ClickHouseBenutzer, lesepasswort)
		if err != nil {
			return err
		}
		defer leser.Schliesse()
		v, err := abfrage.LadeVerzeichnis(ed, gattungen)
		if err != nil {
			return err
		}
		dienst := abfrage.NeuerDienst(v, leser, ed)
		dienst.MitStatistik(e.Statistik)
		dienst.MitStationen(ak)
		dienst.MitGleisen(a.KarteStreckenDatei, a.KarteGleisePruefen.D())
		dienst.MitStrassen(a.KarteStrassenDatei, a.KarteGleisePruefen.D())
		dienst.MitStrecken(ak.StreckenBereit, func(h uint64) (float64, float64, int32, bool) {
			s, ok := ak.FahrtStrecke(h)
			return s.Meter, s.WegMeter, s.DauerS, ok
		})
		ob.MitKenntnis(dienst.Kenntnis(), dienst.OrtSatz) // Titel, Beschreibung und Kanon je Seite
		go dienst.LadeWege()
		vorab = append(vorab, dienst.Aufwaermen)
		ak.MitRouten(dienst.Routen)
		ak.MitEbenen(abfrage.KartenEbenen())
		if e.API.Aktiv {
			offen := api.Neu(e.API, ed.SeoAdresse, ak, dienst, dienstLog("api"))
			ak.MitRouten(offen.Routen)
			ak.MitMetriken(offen.Metriken())
		}
		var schreiber atomic.Pointer[rekonstruktion.Faktenschreiber]
		ak.MitInternenRouten(rekonstruktion.FaktenNeuRoute(&schreiber, ed.NeuSchreibenMaxTage))
		ak.NamenFolgen(true)
		go func() {
			// Grenzen im Hintergrund: der Abruf der Gemeinden dauert, die Auskunft antwortet schon
			g, err := warteAufGebiete(ctx, ed, e.Abruf.Nutzeragent, a.TagDateien, log)
			if err != nil {
				brichAb(err)
				return
			}
			// Ein Absturz ab hier beendet mit Absicht den Dienst: Die Fakten bleiben für immer, und nach dem Neustart prüft der
			// Faktenschreiber alles, was er halb geschrieben hat.
			if g.MitGemeinden() {
				ak.MitGemeinden(func(lat, lon float64) string { return g.Bestimme(lat, lon).Gemeinde })
				ak.BenenneStationen()
			} else {
				ak.NamenFolgen(false)
			}
			if ctx.Err() == nil {
				var kal *kalender.Kalender
				if ed.FeiertageURL != "" {
					kal = kalender.Neu(ed.FeiertageURL, ed.FerienURL, e.Abruf.Nutzeragent, ed.KalenderZeitlimit.D(), ed.KalenderPause.D())
				}
				fs := rekonstruktion.NeuerFaktenschreiber(ak, quelle, ed, g, kal)
				fs.BeiLoeschen(func(tag string) { dienst.VergissTag(tag); ak.BeiwerkNeu() }) // fakten-neu: alle Antworten verwerfen
				fs.NachRunde(dienst.NeueFakten)                                              // neue Zeilen: Antworten zu offenen Tagen verwerfen
				if !ed.FaktenSchreiben {
					log.Info("Diese Auskunft schreibt keine Fakten (editor.fakten_schreiben = false)")
					return
				}
				if ed.Verdichten {
					fakten, einmal := make(chan struct{}), sync.Once{}
					fs.NachRunde(func() { dienst.NeueFakten(); einmal.Do(func() { close(fakten) }) })
					go fuelleNach(ctx, ch, ed.Zeitzone, fakten, log)
				}
				schreiber.Store(fs)
				fs.Lauf(ctx)
			}
		}()
	}
	l, err := net.Listen("tcp", a.Adresse)
	if err != nil {
		return fmt.Errorf("Die Auskunft kann %s nicht belegen: %w. auskunft.adresse ändern.", a.Adresse, err)
	}
	srv := &http.Server{Handler: ak.Handler(), ReadHeaderTimeout: e.Status.KopfFrist.D()}
	go srv.Serve(l)
	var oeff *http.Server
	var oeffHoerer atomic.Pointer[net.TCPListener]
	if a.OeffentlichAdresse != "" {
		oeff = &http.Server{Handler: ak.OeffentlicherHandler(), ReadHeaderTimeout: e.Status.KopfFrist.D()}
		oeffne := func() error {
			lo, err := net.Listen("tcp", a.OeffentlichAdresse)
			if err != nil {
				return fmt.Errorf("Die öffentlichen Seiten der Auskunft können %s nicht belegen: %w. auskunft.oeffentlich_adresse ändern oder leer lassen.", a.OeffentlichAdresse, err)
			}
			oeffHoerer.Store(lo.(*net.TCPListener))
			go oeff.Serve(lo)
			log.Info("Öffentliche Seiten laufen", "adresse", lo.Addr().String())
			return nil
		}
		if a.OeffentlichAb == "start" {
			if err := oeffne(); err != nil {
				return err
			}
		} else {
			go func() {
				if ak.WarteOeffentlich(ctx) {
					if err := oeffne(); err != nil {
						brichAb(err)
					}
				}
			}()
		}
	}
	go func() { // die ersten Besucher nach dem Start sollen nicht auf die teuersten Zahlen warten
		for _, f := range vorab {
			if err := absturz.Sicher(log, "Rechnen vorab", func() error { return f(ctx) }); err != nil && ctx.Err() == nil {
				log.Warn("Zahlen nicht vorab gerechnet; sie entstehen bei der ersten Anfrage", "fehler", err)
			}
		}
	}()
	log.Info("Auskunft läuft", "adresse", l.Addr().String(), "fahrplan", a.FahrplanQuelle, "echtzeit", a.EchtzeitVorrang)
	if w, err := stillstandswaechter(e, getenv, log, ch); err != nil {
		return err
	} else if w != nil {
		go w.Lauf(ctx)
	}
	ak.Lauf(ctx)
	var abbruch error
	if signale.Err() == nil { // nicht von außen beendet
		abbruch = context.Cause(ctx)
	}
	abschalt, stop2 := context.WithTimeout(context.Background(), e.Status.Abschaltfrist.D())
	defer stop2()
	if oeff != nil {
		// Erst nichts mehr annehmen, dann beenden: Eine Verbindung, die im selben Augenblick ankam, kennt Shutdown noch nicht
		if l := oeffHoerer.Load(); l != nil {
			l.Close()
			time.Sleep(500 * time.Millisecond)
		}
		oeff.Shutdown(abschalt)
	}
	return errors.Join(abbruch, srv.Shutdown(abschalt))
}

// baueZaehler baut den Zähler der Nutzung aus [statistik]; die Muster sind beim Laden der Einstellungen geprüft.
func baueZaehler(st einstellungen.Statistik, zeitzone string, ch *datenbank.ClickHouse) (*nutzung.Zaehler, error) {
	zone, err := time.LoadLocation(zeitzone)
	if err != nil {
		return nil, fmt.Errorf("auskunft.zeitzone %q ist unbekannt: %w", zeitzone, err)
	}
	bots, err1 := regexp.Compile(st.Bots)
	mobil, err2 := regexp.Compile(st.Mobil)
	if err := errors.Join(err1, err2); err != nil {
		return nil, fmt.Errorf("statistik.bots oder statistik.mobil ist kein gültiges Muster: %w", err)
	}
	return nutzung.Neu(nutzung.Optionen{Zone: zone, Takt: st.Takt.D(), IPKopf: st.IPKopf, Bots: bots, Mobil: mobil, DNT: st.DNT, Ereignisse: st.Ereignisse,
		SchluesselMax: st.SchluesselMax, JeMinute: st.JeMinute, SchluesselJeTag: st.SchluesselJeTag, DauerStufen: dauerStufen(st.DauerStufen), OhneDauer: st.OhneDauer}, ch, dienstLog("nutzung")), nil
}

// fuelleNach hält ankunft_drittel und gleis_tag auf dem Stand ihrer Quellen (datenbank.FuelleNach), alle 10 Minuten und zuerst,
// wenn die laufenden Fakten stehen (fakten), spätestens nach 15 Minuten. Nach jedem Tag pausiert es so lang, wie er brauchte,
// höchstens 10 s: So bleibt der Datenbank beim ersten Mal, wenn alle Tage fehlen, die Hälfte der Zeit für die Seite.
func fuelleNach(ctx context.Context, ch *datenbank.ClickHouse, zone string, fakten <-chan struct{}, log *slog.Logger) {
	warte := func(d time.Duration, bis <-chan struct{}) error {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-bis:
		case <-t.C:
		}
		return nil
	}
	if warte(15*time.Minute, fakten) != nil {
		return
	}
	var ganz time.Time // letzter Lauf, der gleis_tag über alle Tage prüfte
	for {
		beginn, alle := time.Now(), time.Since(ganz) >= 24*time.Hour
		n := 0
		err := absturz.Sicher(log, "Nachfüllen", func() (err error) {
			n, err = ch.FuelleNach(ctx, zone, alle, func(s datenbank.Nachschritt) error {
				log.Debug("Tag nachgefüllt", "tabelle", s.Tabelle, "tag", s.Tag.Format(time.DateOnly), "sekunden", s.Dauer.Seconds())
				return warte(min(s.Dauer, 10*time.Second), nil)
			})
			return err
		})
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Warn("Drittel der Fahrt und Gleiswechsel nicht nachgefüllt; Fragen dazu rechnen so lange über alle Halte", "tage", n, "fehler", err)
		} else if alle {
			ganz = beginn
		}
		if n > 5 {
			log.Info("Drittel der Fahrt und Gleiswechsel nachgefüllt", "tage", n, "minuten", time.Since(beginn).Minutes())
		}
		if warte(10*time.Minute, nil) != nil {
			return
		}
	}
}

// dauerStufen wandelt die Sekundenwerte aus statistik.dauer_stufen in Zeitspannen.
func dauerStufen(sek []int) []time.Duration {
	d := make([]time.Duration, len(sek))
	for i, s := range sek {
		d[i] = time.Duration(s) * time.Second
	}
	return d
}

// raeumeNutzungAuf löscht beim Start und dann täglich die Summen, die älter sind als statistik.aufbewahrung_tage.
func raeumeNutzungAuf(ctx context.Context, ch *datenbank.ClickHouse, tage int, log *slog.Logger) {
	t := time.NewTicker(24 * time.Hour)
	defer t.Stop()
	for {
		grenze := time.Now().UTC().AddDate(0, 0, -tage).Truncate(24 * time.Hour)
		if err := absturz.Sicher(log, "Löschen alter Nutzungszahlen", func() error { return ch.Loesche(ctx, "nutzung", "tag < ?", grenze) }); err != nil && ctx.Err() == nil {
			log.Warn("Alte Nutzungszahlen nicht gelöscht; neuer Versuch morgen", "fehler", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// stillstandswaechter baut den Wächter für stille Quellen aus benachrichtigung.stillstand_*; inaktive Quellen
// übergeht er. nil: keine Quelle zu beobachten.
func stillstandswaechter(e einstellungen.Einstellungen, getenv func(string) string, log *slog.Logger, ch *datenbank.ClickHouse) (*rekonstruktion.Stillstandswaechter, error) {
	b := e.Benachrichtigung
	var quellen []string
	for _, q := range b.StillstandQuellen {
		// ohne Ziele entstehen nur die Kennzahlen für Prometheus (Dienst waechter), auch für Quellen, die ein anderer Sammler abruft
		if e.Quellen[q].Aktiv || len(b.Ziele) == 0 {
			quellen = append(quellen, q)
		}
	}
	if len(quellen) == 0 {
		return nil, nil
	}
	melder, err := status.BaueMelder(b, getenv, &http.Client{Timeout: e.Abruf.Zeitlimit.D()})
	if err != nil {
		return nil, err
	}
	zone, err := time.LoadLocation(e.Auskunft.Zeitzone)
	if err != nil {
		return nil, fmt.Errorf("auskunft.zeitzone %q ist unbekannt: %w", e.Auskunft.Zeitzone, err)
	}
	jeQuelle := map[string]time.Duration{}
	for q, d := range b.StillstandNachJeQuelle {
		jeQuelle[q] = d.D()
	}
	return &rekonstruktion.Stillstandswaechter{Quellen: quellen, Nach: b.StillstandNach.D(), NachJeQuelle: jeQuelle, Abstand: b.StillstandPruefabstand.D(),
		Rueckschau: b.StillstandRueckschau.D(), Zone: zone, Q: rekonstruktion.CHQuelle{CH: ch}, Melder: melder, Log: log}, nil
}

// befehlMelde schickt eine Meldung an benachrichtigung.ziele; der Wächter auf dem Server nutzt sie für Neustartschleifen, Speichermangel
// und Container mit altem Stand.
func befehlMelde(e einstellungen.Einstellungen, getenv func(string) string, titel, text string, dringend bool, aus io.Writer) error {
	b := e.Benachrichtigung
	if len(b.Ziele) == 0 {
		return fmt.Errorf("benachrichtigung.ziele ist leer. Ein Ziel eintragen, etwa [\"mail:betrieb@example.org\"] mit smtp_server und smtp_absender.")
	}
	if strings.TrimSpace(titel) == "" || strings.TrimSpace(text) == "" {
		return fmt.Errorf("-titel und -text fehlen. Beides angeben, etwa -titel \"fahrtenschreiber: Dienst startet neu\" -text \"verarbeiter wurde 5-mal neu gestartet\".")
	}
	melder, err := status.BaueMelder(b, getenv, &http.Client{Timeout: e.Abruf.Zeitlimit.D()})
	if err != nil {
		return err
	}
	ctx, stop := context.WithTimeout(context.Background(), 2*e.Abruf.Zeitlimit.D())
	defer stop()
	if err := melder.Melde(ctx, titel, text, dringend); err != nil {
		return err
	}
	_, err = fmt.Fprintf(aus, "Meldung verschickt an %s.\n", strings.Join(b.Ziele, ", "))
	return err
}

// befehlMeldetest schickt eine Testmeldung an benachrichtigung.ziele, wie sie Sammler und Auskunft verschicken.
func befehlMeldetest(e einstellungen.Einstellungen, getenv func(string) string, aus io.Writer) error {
	b := e.Benachrichtigung
	if len(b.Ziele) == 0 {
		return fmt.Errorf("benachrichtigung.ziele ist leer. Ein Ziel eintragen, etwa [\"mail:betrieb@example.org\"] mit smtp_server und smtp_absender.")
	}
	melder, err := status.BaueMelder(b, getenv, &http.Client{Timeout: e.Abruf.Zeitlimit.D()})
	if err != nil {
		return err
	}
	ctx, stop := context.WithTimeout(context.Background(), 2*e.Abruf.Zeitlimit.D())
	defer stop()
	text := fmt.Sprintf("Testmeldung von %s (%s). So kommen Meldungen über Störungen an. Zu tun ist nichts.", e.Editor.AnsichtName, time.Now().UTC().Format("02.01.2006 15:04 UTC"))
	if err := melder.Melde(ctx, e.Waechter.Name+": Testmeldung", text, false); err != nil {
		return err
	}
	_, err = fmt.Fprintf(aus, "Testmeldung verschickt an %s.\n", strings.Join(b.Ziele, ", "))
	return err
}

// befehlReise fragt den Dienst auskunft und gibt die Antwort als Text oder JSON aus.
func befehlReise(e einstellungen.Einstellungen, von, nach, ab string, alsJSON bool, dienst string, aus io.Writer) error {
	if von == "" || nach == "" || ab == "" {
		return fmt.Errorf("-von, -nach und -ab angeben, etwa: reise -von \"Kassel Hbf\" -nach \"Göttingen\" -ab \"2026-10-06 08:00\".")
	}
	if dienst == "" {
		dienst = strings.Replace(e.Auskunft.Adresse, "0.0.0.0", "127.0.0.1", 1)
	}
	if !strings.Contains(dienst, "://") {
		dienst = "http://" + dienst
	}
	q := url.Values{"von": {von}, "nach": {nach}, "ab": {ab}}
	c := &http.Client{Timeout: 10 * e.Auskunft.GeoZeitlimit.D()}
	resp, err := c.Get(dienst + "/reise?" + q.Encode())
	if err != nil {
		return fmt.Errorf("Der Dienst auskunft unter %s ist nicht erreichbar: %v. Läuft der Container auskunft? Sonst -dienst angeben.", dienst, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return fmt.Errorf("Antwort des Dienstes auskunft ist unvollständig: %w. Erneut versuchen.", err)
	}
	if resp.StatusCode != http.StatusOK {
		var f struct{ Fehler string }
		if json.Unmarshal(b, &f) == nil && f.Fehler != "" {
			return fmt.Errorf("%s", f.Fehler)
		}
		return fmt.Errorf("Der Dienst auskunft antwortet mit Status %d. Log des Dienstes prüfen.", resp.StatusCode)
	}
	if alsJSON {
		_, err := aus.Write(b)
		return err
	}
	var ant rekonstruktion.Antwort
	if err := json.Unmarshal(b, &ant); err != nil {
		return fmt.Errorf("Antwort des Dienstes auskunft ist nicht lesbar: %w", err)
	}
	_, err = io.WriteString(aus, rekonstruktion.Text(&ant))
	return err
}

// warteAufGebiete liefert die Gebiete, sobald alle eingestellten Grenzen da sind. Ohne sie schreibt niemand Fakten: Ein Tag, der
// ohne Orte abgeschlossen ist, bleibt so, auch der letzte Lauf eines Neuaufbaus, der wie der laufende Betrieb startet. Solange
// etwas fehlt, versucht sie es nach zehn Pausen (editor.grenzen_pause) wieder; mit editor.bis_tag endet sie mit einem Fehler,
// damit der Neuaufbau nicht unbemerkt stehen bleibt.
func warteAufGebiete(ctx context.Context, ed einstellungen.Editor, nutzeragent, ordner string, log *slog.Logger) (*grenzen.Gebiete, error) {
	warte := max(10*ed.GrenzenPause.D(), time.Second)
	for {
		var g *grenzen.Gebiete
		fehlt := []string{"Grenzen"} // nach einem Absturz: noch einmal
		absturz.Sicher(log, "Laden der Grenzen", func() error {
			g, fehlt = ladeGebiete(ctx, ed, nutzeragent, ordner, log)
			return nil
		})
		if len(fehlt) == 0 || ctx.Err() != nil {
			return g, ctx.Err()
		}
		was := strings.Join(fehlt, ", ")
		if ed.BisTag != "" {
			return nil, fmt.Errorf("%s fehlen. Der Neuaufbau (editor.bis_tag) schreibt ohne sie keinen Tag; der nächste Start versucht es erneut.", was)
		}
		log.Error("Grenzen fehlen; bis sie da sind, entstehen keine Fakten. Adressen in den Einstellungen prüfen (editor.grenzen_url, gemeinden_url, kreise_url) oder leeren, wer ohne Orte auskommt",
			"fehlt", was, "neuer_versuch_in", warte.String())
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(warte):
		}
	}
}

// ladeGebiete holt Landesgrenzen, Gemeinden und Kreise, je bis zu editor.grenzen_versuche Mal, und legt sie in ordner ab
// (leer: nirgends). Ist eine Adresse nicht erreichbar, gelten die zuletzt abgelegten. fehlt nennt, was es auch dort nicht
// gibt.
func ladeGebiete(ctx context.Context, ed einstellungen.Editor, nutzeragent, ordner string, log *slog.Logger) (g *grenzen.Gebiete, fehlt []string) {
	hole := func(was, url string, f grenzen.Felder) *grenzen.Grenzen {
		if url == "" {
			return nil
		}
		datei := ""
		if ordner != "" {
			datei = filepath.Join(ordner, fmt.Sprintf("grenzen-%016x.json.gz", xxhash.Sum64String(url)))
		}
		for versuch := 1; ; versuch++ {
			beginn := time.Now()
			g, err := grenzen.LadeMit(ctx, url, nutzeragent, ed.GrenzenZeitlimit.D(), f, datei)
			if errors.Is(err, grenzen.ErrNichtAbgelegt) {
				log.Warn(was+" geladen, aber nicht abgelegt; ist die Adresse beim nächsten Start nicht erreichbar, fehlen sie", "fehler", err)
				err = nil
			}
			if err == nil {
				log.Info(was+" geladen", "adresse", url, "flaechen", len(g.Alle()), "sekunden", int(time.Since(beginn).Seconds()))
				return g
			}
			if versuch >= ed.GrenzenVersuche || ctx.Err() != nil {
				if datei != "" {
					if g, e := grenzen.LiesDatei(datei, f); e == nil {
						log.Warn(was+" nicht geladen; es gelten die zuletzt abgelegten", "fehler", err, "versuche", versuch, "datei", datei)
						return g
					}
				}
				fehlt = append(fehlt, was)
				log.Warn(was+" nicht geladen, auch keine abgelegten gefunden",
					"fehler", err, "versuche", versuch)
				return nil
			}
			log.Warn(was+" nicht geladen; neuer Versuch nach editor.grenzen_pause", "fehler", err, "versuch", versuch)
			select {
			case <-ctx.Done():
			case <-time.After(ed.GrenzenPause.D()):
			}
		}
	}
	laender := hole("Landesgrenzen", ed.GrenzenURL, grenzen.Felder{Name: []string{"GEN", "gen", "name", "NAME"}})
	gemeinden := hole("Gemeinden", ed.GemeindenURL, grenzen.Felder{Name: []string{"gen", "GEN"}, Schluessel: []string{"ags", "AGS"}})
	var kreise *grenzen.Grenzen
	if gemeinden != nil {
		kreise = hole("Kreise", ed.KreiseURL, grenzen.Felder{Name: []string{"gen", "GEN"}, Schluessel: []string{"ags", "AGS"}, Zusatz: []string{"bez"}})
	}
	g = grenzen.NeueGebiete(laender, gemeinden, kreise, "unbekannt")
	g.NenneUm(einstellungen.GemeindeNamen(ed.GemeindeNamen))
	return g, fehlt
}

// befehlFaktenNeu merkt Tage zum Neuschreiben der Faktentabelle beim Dienst auskunft vor.
func befehlFaktenNeu(e einstellungen.Einstellungen, von, bis, dienst string, aus io.Writer) error {
	if von == "" {
		return fmt.Errorf("-von fehlt. Ersten Tag angeben, etwa: fakten-neu -von 2026-10-06 -bis 2026-10-07.")
	}
	if dienst == "" {
		dienst = strings.Replace(e.Auskunft.Adresse, "0.0.0.0", "127.0.0.1", 1)
	}
	if !strings.Contains(dienst, "://") {
		dienst = "http://" + dienst
	}
	q := url.Values{"von": {von}}
	if bis != "" {
		q.Set("bis", bis)
	}
	c := &http.Client{Timeout: e.Auskunft.GeoZeitlimit.D()}
	resp, err := c.Post(dienst+"/fakten/neu?"+q.Encode(), "", nil)
	if err != nil {
		return fmt.Errorf("Der Dienst auskunft unter %s ist nicht erreichbar: %v. Läuft der Container auskunft? Sonst -dienst angeben.", dienst, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("Antwort des Dienstes auskunft ist unvollständig: %w. Erneut versuchen.", err)
	}
	if resp.StatusCode != http.StatusAccepted {
		var f struct{ Fehler string }
		if json.Unmarshal(b, &f) == nil && f.Fehler != "" {
			return fmt.Errorf("%s", f.Fehler)
		}
		return fmt.Errorf("Der Dienst auskunft antwortet mit Status %d. Log des Dienstes prüfen.", resp.StatusCode)
	}
	var a rekonstruktion.FaktenNeuAntwort
	if err := json.Unmarshal(b, &a); err != nil {
		return fmt.Errorf("Antwort des Dienstes auskunft ist nicht lesbar: %w", err)
	}
	_, err = fmt.Fprintf(aus, "Vorgemerkt: %s. Die nächste Runde des Faktenschreibers löscht die Tage, die folgenden schreiben sie neu (Log der Auskunft: „Faktentabelle geschrieben“, je Runde höchstens editor.nachholen_je_runde nicht geladene Tage).\n", strings.Join(a.Tage, ", "))
	return err
}
