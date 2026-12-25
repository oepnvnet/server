// fahrtenschreiber zeichnet Bahn- und ÖPNV-Daten auf.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"net"
	"net/http"

	"github.com/pelletier/go-toml/v2"

	"github.com/oepnvnet/server/internal/datenbank"
	"github.com/oepnvnet/server/internal/verarbeitung"

	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/kalender"
	"github.com/oepnvnet/server/internal/rekonstruktion"
	"github.com/oepnvnet/server/internal/sammler"
	"github.com/oepnvnet/server/internal/umwelt"
	"github.com/oepnvnet/server/internal/version"
	"github.com/oepnvnet/server/internal/werkzeuge"
	"github.com/oepnvnet/server/internal/zusammenhang"
)

const hilfe = `Befehle:
  sammler       Quellen laufend abrufen und im Rohspeicher ablegen
  rohauszug     Inhalt eines Stroms wiederherstellen (-quelle, -tag, -strom, -bis)
  rohbericht    Speicherbedarf je Quelle und Tag als Markdown-Tabelle (-von, -bis)
  woerterbuch   zstd-Wörterbuch für eine Quelle trainieren (-quelle, -tag)
  nachverdichten Segment eines Tages mit der Nachverdichtungsstufe neu packen (-quelle, -tag)
  inhalt-ablegen ZIP-Antworten eines Tages inhaltsgleich ablegen und prüfen (-quelle, -tag; sonst nachts im Sammler)
  antwort-ablegen Echtzeit-Antworten eines Tages als Unterschied zur vorigen ablegen und prüfen (-quelle, -tag; sonst nachts im Sammler)
  verlaeufe-nachtragen Verläufe (shapes.txt) des Fahrplans eines Tages aus dem Rohspeicher nach ClickHouse schreiben (-quelle, -tag)
  nachtrag      Geschichte einer Quelle einmalig holen (-quelle, -von, -bis, -pause); legt sie in <quelle>.nachtrag ab
  verarbeiter   Rohdaten laufend nach ClickHouse verarbeiten
  umwelt        Umweltlauf einmal: Kalender, Tageslicht, Zuordnung der Messorte, Tabellen von Hand (sonst im Verarbeiter mit umwelt.aktiv)
  neuaufbau     Zeilen einer Quelle löschen und den Stand zurücksetzen (-quelle, -von, -bis); Verarbeiter vorher stoppen
  messbericht   Stand der Datenbank als Markdown (-von, -bis; Vorgabe: letzte 7 Tage)
  einstellungen wirksame Einstellungen anzeigen und prüfen
  auskunft      Dienst für die Rekonstruktion von Reisen (API /reise, /health)
  reise         Reise rekonstruieren über den Dienst auskunft (-von, -nach, -ab, -json, -dienst)
  zuordnung     Echtzeit eines Tages laden wie die Auskunft und die Zuordnung je Quelle zeigen (-tag); schreibt nichts
  sollzeiten    für eine Fahrt ohne Sollzeiten zeigen, woran der Ersatz scheitert (-fahrt); schreibt nichts
  fakten-neu    Tage der Faktentabelle ankunft löschen und neu schreiben lassen, über den Dienst auskunft (-von, -bis, -dienst)
  gleise        Strecken der Karte auf den Gleisen von OpenStreetMap rechnen (Dienst; -einmal für eine Runde; -netz strassen für Busse auf Straßen)
  waechter      Störungen, die Prometheus feststellt, an benachrichtigung.ziele melden: Beginn und Ende je einmal
  meldetest     eine Testmeldung an benachrichtigung.ziele schicken (Mail, ntfy), um den Versand zu prüfen
  melde         eine Meldung an benachrichtigung.ziele schicken (-titel, -text, -dringend); für den Wächter auf dem Server
  version       Versionsnummer anzeigen
Alle Befehle lesen -konfig oder die Umgebungsvariable FAHRTENSCHREIBER_KONFIG.`

func main() {
	if err := fuehreAus(os.Args[1:], os.Stdout, os.Getenv); err != nil {
		fmt.Fprintln(os.Stderr, "Fehler:", err)
		os.Exit(1)
	}
}

// dienstLog legt das JSON-Log eines Dienstes an und vermerkt Befehl und Version.
func dienstLog(befehl string) *slog.Logger {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	log.Info("Fahrtenschreiber startet", "befehl", befehl, "version", version.Version)
	return log
}

// umweltLauf baut den Umweltlauf mit dem Kalender der OpenHolidays API (Adressen aus editor.feiertage_url und
// editor.ferien_url).
func umweltLauf(e einstellungen.Einstellungen, ch *datenbank.ClickHouse, log *slog.Logger) (*umwelt.Lauf, error) {
	ed := e.Editor
	kal := kalender.Neu(ed.FeiertageURL, ed.FerienURL, e.Abruf.Nutzeragent, ed.KalenderZeitlimit.D(), ed.KalenderPause.D())
	return umwelt.NeuerLauf(e, ch, log, kal)
}

func tagAus(s string) (time.Time, error) {
	if s == "" {
		return time.Now().UTC().Truncate(24 * time.Hour), nil
	}
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return t, fmt.Errorf("Tag %q hat nicht die Form JJJJ-MM-TT.", s)
	}
	return t, nil
}

func fuehreAus(args []string, aus io.Writer, getenv func(string) string) error {
	if len(args) == 0 {
		return fmt.Errorf("Befehl fehlt.\n%s", hilfe)
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	konfig := fs.String("konfig", getenv("FAHRTENSCHREIBER_KONFIG"), "Pfad der Konfigurationsdatei")
	quelle := fs.String("quelle", "", "Name der Quelle")
	tag := fs.String("tag", "", "UTC-Tag JJJJ-MM-TT (Vorgabe: heute)")
	fahrt := fs.String("fahrt", "", "Fahrt-ID (trip_id) des Fahrplans der Auskunft")
	einmal := fs.Bool("einmal", false, "gleise: nur eine Runde, danach beenden")
	erzwingen := fs.Bool("erzwingen", false, "gleise: Strecken neu rechnen, auch wenn die Datei aktuell ist")
	netz := fs.String("netz", "gleise", "gleise: welches Netz, gleise (Züge auf Gleisen) oder strassen (Busse auf Straßen)")
	fahrplanDatei := fs.String("fahrplan", "", "gleise: Abschnitte aus dieser Fahrplandatei (.fsplan der Auskunft) statt aus ClickHouse, etwa abseits des Servers")
	strom := fs.String("strom", "", "Strom, etwa eine URL oder fchg/8000105")
	bis := fs.String("bis", "", "Zeitpunkt RFC 3339 (rohauszug) oder letzter Tag JJJJ-MM-TT (rohbericht)")
	von := fs.String("von", "", "erster Tag JJJJ-MM-TT")
	groesse := fs.Int("groesse", 112640, "Größe des Wörterbuchs in Byte")
	proben := fs.Int("proben", 20000, "höchstens so viele Datensätze als Proben")
	nach := fs.String("nach", "", "Ziel der Reise: Adresse, lat,lon oder halt:<stop_id>")
	ab := fs.String("ab", "", "Abfahrt: 2026-10-06 08:00 (Ortszeit) oder RFC 3339")
	alsJSON := fs.Bool("json", false, "Antwort als JSON ausgeben")
	dienst := fs.String("dienst", "", "Adresse des Dienstes auskunft (Vorgabe aus auskunft.adresse)")
	titel := fs.String("titel", "", "melde: Betreff der Meldung")
	text := fs.String("text", "", "melde: Text der Meldung")
	dringend := fs.Bool("dringend", false, "melde: als dringend schicken (ntfy mit hoher Priorität)")
	zeigeStand := fs.Bool("stand", false, "waechter: offene Störungen des laufenden Wächters zeigen")
	pruefe := fs.Bool("pruefe", false, "waechter: Fehler, wenn der laufende Wächter nicht mehr nachsieht (healthcheck)")
	pause := fs.Duration("pause", 0, "nachtrag: Abstand zwischen zwei Abrufen (Vorgabe aus max_pro_minute der Quelle, mindestens 1s)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	laden := func() (einstellungen.Einstellungen, error) { return einstellungen.Lade(*konfig, os.Environ()) }

	switch args[0] {
	case "sammler":
		e, err := laden()
		if err != nil {
			return err
		}
		log := dienstLog("sammler")
		s, err := sammler.Baue(e, getenv, log)
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return s.Lauf(ctx)

	case "rohauszug":
		e, err := laden()
		if err != nil {
			return err
		}
		t, err := tagAus(*tag)
		if err != nil {
			return err
		}
		var grenze time.Time
		if *bis != "" {
			if grenze, err = time.Parse(time.RFC3339, *bis); err != nil {
				return fmt.Errorf("-bis %q ist kein Zeitpunkt nach RFC 3339, etwa 2026-10-05T12:00:00Z.", *bis)
			}
		}
		if *quelle == "" {
			return fmt.Errorf("-quelle fehlt. Name einer Quelle angeben, etwa gtfsde_rt.")
		}
		return werkzeuge.Rohauszug(aus, e.Rohspeicher, *quelle, t, *strom, grenze)

	case "rohbericht":
		e, err := laden()
		if err != nil {
			return err
		}
		a, err := tagAus(*von)
		if err != nil {
			return err
		}
		b, err := tagAus(*bis)
		if err != nil {
			return err
		}
		return werkzeuge.Rohbericht(aus, e.Rohspeicher, a, b)

	case "woerterbuch":
		e, err := laden()
		if err != nil {
			return err
		}
		t, err := tagAus(*tag)
		if err != nil {
			return err
		}
		if *quelle == "" {
			return fmt.Errorf("-quelle fehlt. Name einer Quelle angeben, etwa iris.")
		}
		pfad, id, err := werkzeuge.TrainiereWoerterbuch(e.Rohspeicher, *quelle, t, *groesse, *proben)
		if err != nil {
			return err
		}
		fmt.Fprintf(aus, "Wörterbuch %d für %s geschrieben: %s\nDer Sammler nutzt es nach dem nächsten Neustart.\n", id, *quelle, pfad)
		return nil

	case "nachverdichten":
		e, err := laden()
		if err != nil {
			return err
		}
		t, err := tagAus(*tag)
		if err != nil {
			return err
		}
		if *quelle == "" {
			return fmt.Errorf("-quelle fehlt. Name einer Quelle angeben, etwa gtfsde_rt.")
		}
		return werkzeuge.Nachverdichte(aus, e.Rohspeicher, *quelle, t)

	case "inhalt-ablegen":
		e, err := laden()
		if err != nil {
			return err
		}
		t, err := tagAus(*tag)
		if err != nil {
			return err
		}
		if *quelle == "" {
			return fmt.Errorf("-quelle fehlt. Name einer Quelle angeben, etwa regional_gtfs.")
		}
		return werkzeuge.LegeInhaltAbBefehl(aus, e.Rohspeicher, *quelle, t)

	case "antwort-ablegen":
		e, err := laden()
		if err != nil {
			return err
		}
		t, err := tagAus(*tag)
		if err != nil {
			return err
		}
		if *quelle == "" {
			return fmt.Errorf("-quelle fehlt. Name einer Quelle angeben, etwa delfi_original_rt.")
		}
		return werkzeuge.LegeAntwortenAbBefehl(aus, e.Rohspeicher, *quelle, t)

	case "verlaeufe-nachtragen":
		e, err := laden()
		if err != nil {
			return err
		}
		t, err := tagAus(*tag)
		if err != nil {
			return err
		}
		if *quelle == "" {
			return fmt.Errorf("-quelle fehlt. Name einer GTFS-Quelle angeben, etwa delfi_original_gtfs.")
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		ch, err := verbindeMitWarten(ctx, e, getenv, dienstLog("verlaeufe"))
		if err != nil {
			return err
		}
		defer ch.Schliesse()
		return werkzeuge.VerlaeufeNachtragen(ctx, aus, e, ch, *quelle, t)

	case "nachtrag":
		e, err := laden()
		if err != nil {
			return err
		}
		if *quelle == "" {
			return fmt.Errorf("-quelle fehlt. Name einer Umweltquelle angeben, etwa pegelonline.")
		}
		a, err := tagAus(*von)
		if err != nil {
			return err
		}
		if *von == "" {
			if a, err = tagAus(e.Umwelt.Ab); err != nil {
				return err
			}
		}
		b := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -1)
		if *bis != "" {
			if b, err = tagAus(*bis); err != nil {
				return err
			}
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return werkzeuge.Nachtrag(ctx, aus, e, werkzeuge.NachtragOptionen{Quelle: *quelle, Von: a, Bis: b, Pause: *pause, Getenv: getenv,
			Log: slog.New(slog.NewTextHandler(os.Stderr, nil))})

	case "umwelt":
		e, err := laden()
		if err != nil {
			return err
		}
		log := dienstLog("umwelt")
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		ch, err := verbindeMitWarten(ctx, e, getenv, log)
		if err != nil {
			return err
		}
		defer ch.Schliesse()
		ul, err := umweltLauf(e, ch, log)
		if err != nil {
			return err
		}
		return ul.Runde(ctx)

	case "verarbeiter":
		e, err := laden()
		if err != nil {
			return err
		}
		log := dienstLog("verarbeiter")
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		ch, err := verbindeMitWarten(ctx, e, getenv, log)
		if err != nil {
			return err
		}
		defer ch.Schliesse()
		v, err := verarbeitung.Neu(e, ch, log)
		if err != nil {
			return err
		}
		l, err := net.Listen("tcp", e.Verarbeiter.Adresse)
		if err != nil {
			return fmt.Errorf("Statusseite des Verarbeiters kann %s nicht belegen: %w. verarbeiter.adresse ändern.", e.Verarbeiter.Adresse, err)
		}
		srv := &http.Server{Handler: v.Handler(), ReadHeaderTimeout: e.Status.KopfFrist.D()}
		go srv.Serve(l)
		log.Info("Verarbeiter läuft", "quellen", len(v.Quellen()), "status", l.Addr().String())
		if e.Umwelt.Aktiv {
			ul, err := umweltLauf(e, ch, log)
			if err != nil {
				return err
			}
			go ul.Starte(ctx)
			go func() {
				if e.Editor.Verdichten { // nach dem Nachfüllen, nicht daneben
					ch.WarteNachgefuellt(ctx, 45*time.Minute)
				}
				zusammenhang.NeuerLauf(e, ch, log).Starte(ctx)
			}()
		}
		err = v.Lauf(ctx)
		abschalt, stop2 := context.WithTimeout(context.Background(), e.Status.Abschaltfrist.D())
		defer stop2()
		srv.Shutdown(abschalt)
		return err

	case "neuaufbau":
		e, err := laden()
		if err != nil {
			return err
		}
		if *quelle == "" {
			return fmt.Errorf("-quelle fehlt. Name einer Quelle angeben, etwa iris.")
		}
		a, err := tagAus(*von)
		if err != nil {
			return err
		}
		b := a
		if *bis != "" {
			if b, err = tagAus(*bis); err != nil {
				return err
			}
		}
		ch, err := datenbank.Verbinde(context.Background(), e.ClickHouse, getenv("CLICKHOUSE_PASSWORT"))
		if err != nil {
			return err
		}
		defer ch.Schliesse()
		if err := verarbeitung.Neuaufbau(context.Background(), e, ch, *quelle, a, b); err != nil {
			return err
		}
		fmt.Fprintf(aus, "Zeilen von %s für %s bis %s gelöscht, Stand auf %s gesetzt. Jetzt den Verarbeiter starten.\n", *quelle, a.Format(time.DateOnly), b.Format(time.DateOnly), a.Format(time.DateOnly))
		return nil

	case "messbericht":
		e, err := laden()
		if err != nil {
			return err
		}
		b, err := tagAus(*bis)
		if err != nil {
			return err
		}
		a := b.AddDate(0, 0, -6)
		if *von != "" {
			if a, err = tagAus(*von); err != nil {
				return err
			}
		}
		ch, err := datenbank.Verbinde(context.Background(), e.ClickHouse, getenv("CLICKHOUSE_PASSWORT"))
		if err != nil {
			return err
		}
		defer ch.Schliesse()
		return werkzeuge.Messbericht(context.Background(), aus, ch, a, b)

	case "auskunft":
		e, err := laden()
		if err != nil {
			return err
		}
		return befehlAuskunft(e, getenv)
	case "gleise":
		e, err := laden()
		if err != nil {
			return err
		}
		return befehlGleise(e, getenv, *einmal, *erzwingen, *netz, *fahrplanDatei)
	case "zuordnung":
		e, err := laden()
		if err != nil {
			return err
		}
		t, err := tagAus(*tag)
		if err != nil {
			return err
		}
		ctx := context.Background()
		ch, err := datenbank.Verbinde(ctx, e.ClickHouse, getenv("CLICKHOUSE_PASSWORT"))
		if err != nil {
			return err
		}
		defer ch.Schliesse()
		return rekonstruktion.Zuordnungsprobe(ctx, rekonstruktion.CHQuelle{CH: ch}, e.Auskunft, t, aus)

	case "sollzeiten":
		e, err := laden()
		if err != nil {
			return err
		}
		ctx := context.Background()
		ch, err := datenbank.Verbinde(ctx, e.ClickHouse, getenv("CLICKHOUSE_PASSWORT"))
		if err != nil {
			return err
		}
		defer ch.Schliesse()
		return rekonstruktion.Sollzeitenprobe(ctx, rekonstruktion.CHQuelle{CH: ch}, e.Auskunft, *fahrt, aus)

	case "reise":
		e, err := laden()
		if err != nil {
			return err
		}
		return befehlReise(e, *von, *nach, *ab, *alsJSON, *dienst, aus)
	case "fakten-neu":
		e, err := laden()
		if err != nil {
			return err
		}
		return befehlFaktenNeu(e, *von, *bis, *dienst, aus)
	case "waechter":
		e, err := laden()
		if err != nil {
			return err
		}
		return befehlWaechter(e, getenv, *zeigeStand, *pruefe, aus)
	case "meldetest":
		e, err := laden()
		if err != nil {
			return err
		}
		return befehlMeldetest(e, getenv, aus)
	case "melde":
		e, err := laden()
		if err != nil {
			return err
		}
		return befehlMelde(e, getenv, *titel, *text, *dringend, aus)
	case "version":
		_, err := fmt.Fprintln(aus, version.Version)
		return err

	case "einstellungen":
		e, err := laden()
		if err != nil {
			return err
		}
		b, err := toml.Marshal(e)
		if err != nil {
			return err
		}
		_, err = aus.Write(b)
		return err
	}
	return fmt.Errorf("Unbekannter Befehl %q.\n%s", args[0], hilfe)
}

// verbindeMitWarten versucht die Verbindung zu ClickHouse, bis sie steht oder ctx endet
// (ClickHouse startet nach einem Neustart des Servers oft später als der Verarbeiter).
func verbindeMitWarten(ctx context.Context, e einstellungen.Einstellungen, getenv func(string) string, log *slog.Logger) (*datenbank.ClickHouse, error) {
	passwort := getenv("CLICKHOUSE_PASSWORT")
	if passwort == "" {
		return nil, fmt.Errorf("CLICKHOUSE_PASSWORT ist nicht gesetzt. Passwort des ClickHouse-Benutzers in deploy/.env eintragen.")
	}
	for {
		ch, err := datenbank.Verbinde(ctx, e.ClickHouse, passwort)
		if err == nil {
			return ch, nil
		}
		log.Warn("ClickHouse noch nicht bereit, neuer Versuch nach der Wartezeit", "fehler", err)
		t := time.NewTimer(e.Verarbeiter.Warten.D())
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, ctx.Err()
		case <-t.C:
		}
	}
}
