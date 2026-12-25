package abruf

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"time"
)

// StromZustand ist das Gedächtnis eines Stroms über Neustarts hinweg.
type StromZustand struct {
	ETag           string    `json:"etag,omitempty"`
	LastModified   string    `json:"last_modified,omitempty"`
	Groesse        int64     `json:"groesse,omitempty"`
	LetzterErfolg  time.Time `json:"letzter_erfolg"`
	LetzterVersuch time.Time `json:"letzter_versuch"`
	// Inhalt ist der Hash der zuletzt gespeicherten Antwort (rohspeicher.gleiche_inhalte_einmal).
	Inhalt string `json:"inhalt,omitempty"`
}

// GleicherInhalt meldet, ob inhalt der zuletzt gemeldeten Antwort des Stroms gleicht, und merkt sich
// ihn. Der Hash steht in der Zustandsdatei und gilt damit auch über Neustarts und Tage hinweg.
func (c *Client) GleicherInhalt(strom string, inhalt []byte) bool {
	s := sha256.Sum256(inhalt)
	h := hex.EncodeToString(s[:16])
	c.mu.Lock()
	defer c.mu.Unlock()
	z := c.zustand[strom]
	gleich := z.Inhalt == h
	z.Inhalt = h
	c.zustand[strom] = z
	return gleich
}

// Zustand liefert eine Kopie des Gedächtnisses aller Ströme.
func (c *Client) Zustand() map[string]StromZustand {
	c.mu.Lock()
	defer c.mu.Unlock()
	return maps.Clone(c.zustand)
}

// Strom liefert, was über einen Strom bekannt ist; die Nullwerte, wenn nichts.
func (c *Client) Strom(strom string) StromZustand {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.zustand[strom]
}

// Merke hält unter strom einen Zeitpunkt fest, ohne etwas abzurufen. Er steht in der Zustandsdatei und bleibt, solange ihn jemand
// öfter als alle rohspeicher.zustand_behalten erneuert.
func (c *Client) Merke(strom string, erfolg time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	z := c.zustand[strom]
	z.LetzterErfolg, z.LetzterVersuch = erfolg.UTC(), time.Now().UTC()
	c.zustand[strom] = z
}

// BeschneideZustand entfernt die Einträge, deren letzter Versuch vor vor liegt, und nennt ihre Zahl. Ein Strom, der nicht mehr
// abgerufen wird (eine vergangene Stunde bei IRIS, eine abgeschaltete Quelle), braucht sein Gedächtnis nicht mehr; ruft die
// Quelle ihn später doch wieder ab, beginnt er wie ein neuer. Einträge ohne Versuch bleiben.
func (c *Client) BeschneideZustand(vor time.Time) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for k, z := range c.zustand {
		if !z.LetzterVersuch.IsZero() && z.LetzterVersuch.Before(vor) {
			delete(c.zustand, k)
			n++
		}
	}
	return n
}

// SetzeZustand übernimmt ein gespeichertes Gedächtnis, etwa nach einem Neustart.
func (c *Client) SetzeZustand(z map[string]StromZustand) {
	c.mu.Lock()
	defer c.mu.Unlock()
	maps.Copy(c.zustand, z)
}

// LadeZustand liest die Zustandsdatei. Fehlt sie, ist das Ergebnis leer.
func LadeZustand(pfad string) (map[string]StromZustand, error) {
	b, err := os.ReadFile(pfad)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]StromZustand{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("Zustandsdatei %s lässt sich nicht lesen: %w. Rechte von rohspeicher.zustand_pfad prüfen.", pfad, err)
	}
	z := map[string]StromZustand{}
	if err := json.Unmarshal(b, &z); err != nil {
		return nil, fmt.Errorf("Zustandsdatei %s ist beschädigt: %v. Datei löschen; der Sammler legt sie neu an und ruft dann alle Quellen einmal vollständig ab.", pfad, err)
	}
	return z, nil
}

// SichereZustand schreibt die Zustandsdatei über eine Zwischendatei, damit sie nie halb geschrieben ist.
func SichereZustand(pfad string, z map[string]StromZustand) error {
	if err := os.MkdirAll(filepath.Dir(pfad), 0o755); err != nil {
		return fmt.Errorf("Verzeichnis für die Zustandsdatei lässt sich nicht anlegen: %w. rohspeicher.zustand_pfad prüfen.", err)
	}
	b, err := json.Marshal(z) // ohne Einrückung: bei Millionen Einträgen gut ein Drittel kleiner
	if err != nil {
		return err
	}
	tmp := pfad + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return fmt.Errorf("Zustandsdatei %s lässt sich nicht schreiben: %w. Freien Platz und Rechte prüfen.", tmp, err)
	}
	if err := os.Rename(tmp, pfad); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("Zustandsdatei %s lässt sich nicht ersetzen: %w", pfad, err)
	}
	return nil
}

// Erfolgreich meldet, ob ein Strom schon einmal erfolgreich abgerufen wurde (auch vor einem Neustart).
func (c *Client) Erfolgreich(strom string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.zustand[strom].LetzterErfolg.IsZero()
}

// LetzterVersuch liefert den Zeitpunkt des letzten Abrufs eines Stroms, gleich mit welchem Ergebnis.
func (c *Client) LetzterVersuch(strom string) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.zustand[strom].LetzterVersuch
}
