//go:build unix

package waechter

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestGesperrt(t *testing.T) {
	pfad := filepath.Join(t.TempDir(), "umbau.lock")
	pruefe := func(wo string, soll bool) {
		t.Helper()
		if ist, err := gesperrt(pfad); ist != soll || err != nil {
			t.Fatalf("%s: %v %v", wo, ist, err)
		}
	}
	pruefe("ohne Datei", false)
	f, err := os.Create(pfad)
	if err != nil {
		t.Fatal(err)
	}
	pruefe("niemand hält sie", false)
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	pruefe("gehalten", true)
	f.Close() // wie das Ende des Skripts
	pruefe("Halter beendet", false)
}
