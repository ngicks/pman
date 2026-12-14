// Package pidlock probes and takes the advisory lock on a monitor's PID file.
//
// A live monitor holds an exclusive flock on its PID file for its whole
// lifetime. The lock, not the PID written into the file, tells a live monitor
// apart from a dead one: a recycled PID cannot resurrect a released lock.
package pidlock

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/ngicks/cmdman/common/pkg/flock"
)

// Hold takes the lock on the PID file at path in place of a monitor, creating
// the file and its directory when there is none, and keeps it until release is
// called. held is false, and release nil, when a live monitor already holds the
// lock.
func Hold(path string) (release func(), held bool, err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, false, fmt.Errorf("create runtime dir: %w", err)
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, false, fmt.Errorf("open pid file %q: %w", path, err)
	}
	acquired, err := flock.TryLockExclusive(f)
	if err != nil {
		_ = f.Close()
		return nil, false, fmt.Errorf("lock pid file %q: %w", path, err)
	}
	if !acquired {
		_ = f.Close()
		return nil, false, nil
	}
	return func() { _ = f.Close() }, true, nil
}

// Stale reports whether no live monitor holds the lock on the PID file at path:
//   - lock held by another process (try-lock busy) -> alive (not stale);
//   - lock acquired here, or the PID file is absent -> stale;
//   - unexpected open/flock errors are returned to the caller unclassified.
//
// Unlike [Hold] it never creates the file, so probing a live monitor costs no
// file write.
func Stale(path string) (bool, error) {
	// Absence means the monitor already exited: it removes its PID file on
	// shutdown.
	f, err := os.OpenFile(path, os.O_RDWR, 0o644)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return true, nil
		}
		return false, fmt.Errorf("open pid file %q: %w", path, err)
	}
	defer f.Close()

	acquired, err := flock.TryLockExclusive(f)
	if err != nil {
		return false, fmt.Errorf("lock pid file %q: %w", path, err)
	}
	if acquired {
		_ = flock.Unlock(f)
		return true, nil
	}
	return false, nil
}
