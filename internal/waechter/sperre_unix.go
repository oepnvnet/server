//go:build unix

package waechter

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

// gesperrt sagt, ob ein anderer Prozess die Datei mit flock hält (umbau_beginnt in deploy/zweit/lib.sh). Endet das Skript,
// auch hart, ist die Sperre von selbst weg. Ohne Datei hat seit dem Start der VM niemand ausgerollt.
func gesperrt(pfad string) (bool, error) {
	if pfad == "" {
		return false, nil
	}
	f, err := os.Open(pfad)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return true, nil
	}
	return false, err
}
