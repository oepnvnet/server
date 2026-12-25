//go:build !unix

package waechter

// gesperrt: ohne flock gibt es kein Ausrollen, das sperren könnte.
func gesperrt(string) (bool, error) { return false, nil }
