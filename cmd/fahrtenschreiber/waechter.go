package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/oepnvnet/server/internal/einstellungen"
	"github.com/oepnvnet/server/internal/status"
	"github.com/oepnvnet/server/internal/waechter"
)

// befehlWaechter startet den Dienst, der Störungen meldet; mit zeigeStand oder pruefe liest es nur den Stand des laufenden.
func befehlWaechter(e einstellungen.Einstellungen, getenv func(string) string, zeigeStand, pruefe bool, aus io.Writer) error {
	zone, err := time.LoadLocation(e.Auskunft.Zeitzone)
	if err != nil {
		return fmt.Errorf("auskunft.zeitzone %q ist unbekannt: %w", e.Auskunft.Zeitzone, err)
	}
	if zeigeStand || pruefe {
		st, err := waechter.LiesStand(e.Waechter.Ordner)
		if err != nil {
			return fmt.Errorf("Der Wächter hat noch keinen Stand abgelegt: %w", err)
		}
		if zeigeStand {
			_, err = io.WriteString(aus, st.Beschreibe(time.Now(), zone))
			return err
		}
		if alt := time.Since(st.Lauf); alt > 3*e.Waechter.Takt.D()+time.Minute {
			return fmt.Errorf("Der letzte Durchgang ist %s her.", alt.Round(time.Second))
		}
		return nil
	}
	if len(e.Benachrichtigung.Ziele) == 0 {
		return fmt.Errorf("benachrichtigung.ziele ist leer, der Wächter könnte nichts melden. Ein Ziel eintragen, etwa [\"mail:betrieb@example.org\"] mit smtp_server und smtp_absender.")
	}
	melder, err := status.BaueMelder(e.Benachrichtigung, getenv, &http.Client{Timeout: e.Abruf.Zeitlimit.D()})
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	waechter.Neu(e.Waechter, zone, melder, dienstLog("waechter")).Lauf(ctx)
	return nil
}
