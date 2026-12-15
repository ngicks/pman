package pidlock_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"gotest.tools/v3/assert"

	"github.com/ngicks/cmdman/common/pidlock"
	"github.com/ngicks/cmdman/common/pkg/flock"
)

// lockAsMonitor takes the lock on path the way a live monitor does.
func lockAsMonitor(t *testing.T, path string) *os.File {
	t.Helper()
	assert.NilError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	assert.NilError(t, err)
	t.Cleanup(func() { _ = f.Close() })
	acquired, err := flock.TryLockExclusive(f)
	assert.NilError(t, err)
	assert.Assert(t, acquired)
	return f
}

func TestStale(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cmd", "probe-1", "monitor.pid")

	// No PID file: the monitor never started or already exited -> stale.
	stale, err := pidlock.Stale(path)
	assert.NilError(t, err)
	assert.Assert(t, stale)
	_, err = os.Stat(path)
	assert.Assert(t, errors.Is(err, fs.ErrNotExist), "the probe created the file: %v", err)

	f := lockAsMonitor(t, path)
	stale, err = pidlock.Stale(path)
	assert.NilError(t, err)
	assert.Assert(t, !stale)

	// A monitor that crashed without removing its PID file reads as stale.
	assert.NilError(t, flock.Unlock(f))
	stale, err = pidlock.Stale(path)
	assert.NilError(t, err)
	assert.Assert(t, stale)

	// An open failure other than fs.ErrNotExist (here a directory where the PID
	// file should be) is returned, not classified as stale.
	errPath := filepath.Join(t.TempDir(), "monitor.pid")
	assert.NilError(t, os.MkdirAll(errPath, 0o700))
	_, err = pidlock.Stale(errPath)
	assert.Assert(t, err != nil)
	assert.Assert(t, !errors.Is(err, fs.ErrNotExist))
}

func TestHold(t *testing.T) {
	t.Run("keeps others out until released", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "cmd", "hold-1", "monitor.pid")

		release, held, err := pidlock.Hold(path)
		assert.NilError(t, err)
		assert.Assert(t, held)

		_, held, err = pidlock.Hold(path)
		assert.NilError(t, err)
		assert.Assert(t, !held, "a second holder took a lock already held")
		stale, err := pidlock.Stale(path)
		assert.NilError(t, err)
		assert.Assert(t, !stale)

		release()
		release, held, err = pidlock.Hold(path)
		assert.NilError(t, err)
		assert.Assert(t, held, "the lock was not given back on release")
		release()
	})

	t.Run("reports a live monitor without taking its lock", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "monitor.pid")
		lockAsMonitor(t, path)

		release, held, err := pidlock.Hold(path)
		assert.NilError(t, err)
		assert.Assert(t, !held)
		assert.Assert(t, release == nil)
	})
}
