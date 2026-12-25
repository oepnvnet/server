package datenbank

import (
	"context"

	"github.com/ClickHouse/clickhouse-go/v2"
)

type kerneSchluessel struct{}

// MitKernen begrenzt die Kerne, die ClickHouse für die Abfragen unter ctx nutzt, damit Fragen der API den Besuchern der
// Seite Kerne lassen. Es gilt für Abfragen, die KerneAus oder BegrenzeKerne beachten.
func MitKernen(ctx context.Context, n int) context.Context {
	return context.WithValue(ctx, kerneSchluessel{}, n)
}

// KerneAus liefert die Grenze aus MitKernen; ok false ohne Grenze.
func KerneAus(ctx context.Context) (n int, ok bool) {
	n, ok = ctx.Value(kerneSchluessel{}).(int)
	return n, ok
}

// BegrenzeKerne setzt die Grenze aus MitKernen für eine Abfrage ohne eigene Einstellungen.
func BegrenzeKerne(ctx context.Context) context.Context {
	if n, ok := KerneAus(ctx); ok {
		return clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{"max_threads": n}))
	}
	return ctx
}
