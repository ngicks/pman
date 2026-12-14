package monitor

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gotest.tools/v3/assert"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman/store"
	"github.com/ngicks/cmdman/common/config"
	"github.com/ngicks/cmdman/common/model"
	"github.com/ngicks/cmdman/common/pkg/flock"
	"github.com/ngicks/go-common/contextkey"
)

func testStore(t *testing.T) *store.Store {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	st, err := store.OpenStore(t.Context(), dbPath, true)
	assert.NilError(t, err)
	t.Cleanup(func() { st.Close() })
	return st
}

func TestStaleEntryCleanup(t *testing.T) {
	st := testStore(t)

	cfg := &model.CommandConfig{
		Argv:            []string{"/bin/true"},
		Dir:             "/tmp",
		Env:             testEnv(),
		RestartPolicy:   model.RestartPolicyNo,
		ScrollbackBytes: config.DefaultScrollbackBytes,
		LogDriver:       model.DefaultLogDriver,
		CommandDir:      "/tmp/cmd/stale-1",
	}
	assert.NilError(t, st.InsertCommandConfig("stale-1", "", cfg))
	// Set a PID that's definitely not alive (PID 1 is init, but use a very high PID).
	stateJSON := &model.CommandState{MonitorPID: 99999999}
	assert.NilError(t, st.InsertCommandState("stale-1", model.EventTypeRunning, stateJSON))

	cfgForCleanup := testConfig(t, t.TempDir())
	assert.NilError(t, CleanStaleEntries(t.Context(), st, cfgForCleanup))

	state, _, _, err := st.GetCommandState("stale-1")
	assert.NilError(t, err)
	assert.Equal(t, state, model.EventTypeFailed)
}

func TestIsStaleMonitor(t *testing.T) {
	cfg := testConfig(t, t.TempDir())

	const id = "probe-1"

	// No PID file: the monitor never started or already exited -> stale.
	stale, err := isStaleMonitor(cfg, id)
	assert.NilError(t, err)
	assert.Assert(t, stale)

	// Simulate a live monitor holding the flock on its PID file.
	pidPath, err := cfg.MonitorPIDPath(id)
	assert.NilError(t, err)
	assert.NilError(t, os.MkdirAll(filepath.Dir(pidPath), 0o700))
	f, err := os.OpenFile(pidPath, os.O_RDWR|os.O_CREATE, 0o644)
	assert.NilError(t, err)
	defer f.Close()
	acquired, err := flock.TryLockExclusive(f)
	assert.NilError(t, err)
	assert.Assert(t, acquired)

	// A held lock reads as alive (not stale), even though a stale PID would
	// have passed the old Signal(0) check.
	stale, err = isStaleMonitor(cfg, id)
	assert.NilError(t, err)
	assert.Assert(t, !stale)

	// Releasing the lock (monitor crashed without removing its PID file)
	// reads as stale again.
	assert.NilError(t, flock.Unlock(f))
	stale, err = isStaleMonitor(cfg, id)
	assert.NilError(t, err)
	assert.Assert(t, stale)

	// An unexpected open failure (here a directory where the PID file should
	// be, which fails with something other than fs.ErrNotExist) is returned
	// to the caller, not silently classified as stale.
	const errID = "probe-err"
	errPidPath, err := cfg.MonitorPIDPath(errID)
	assert.NilError(t, err)
	assert.NilError(t, os.MkdirAll(errPidPath, 0o700))
	_, err = isStaleMonitor(cfg, errID)
	assert.Assert(t, err != nil)
	assert.Assert(t, !errors.Is(err, fs.ErrNotExist))
}

func TestHoldPIDLock(t *testing.T) {
	t.Run("keeps a monitor from coming up until released", func(t *testing.T) {
		cfg := testConfig(t, t.TempDir())
		const id = "hold-1"

		release, held, err := HoldPIDLock(cfg, id)
		assert.NilError(t, err)
		assert.Assert(t, held)

		_, held, err = HoldPIDLock(cfg, id)
		assert.NilError(t, err)
		assert.Assert(t, !held, "a second holder took a lock already held")

		release()
		release, held, err = HoldPIDLock(cfg, id)
		assert.NilError(t, err)
		assert.Assert(t, held, "the lock was not given back on release")
		release()
	})

	t.Run("reports a live monitor without taking its lock", func(t *testing.T) {
		cfg := testConfig(t, t.TempDir())
		const id = "hold-2"

		pidPath, err := cfg.MonitorPIDPath(id)
		assert.NilError(t, err)
		assert.NilError(t, os.MkdirAll(filepath.Dir(pidPath), 0o700))
		f, err := os.OpenFile(pidPath, os.O_RDWR|os.O_CREATE, 0o644)
		assert.NilError(t, err)
		defer f.Close()
		acquired, err := flock.TryLockExclusive(f)
		assert.NilError(t, err)
		assert.Assert(t, acquired)

		release, held, err := HoldPIDLock(cfg, id)
		assert.NilError(t, err)
		assert.Assert(t, !held)
		assert.Assert(t, release == nil)
	})
}

func TestCleanStaleEntrySkipsProbeError(t *testing.T) {
	st := testStore(t)

	cfg := testConfig(t, t.TempDir())

	const id = "probe-skip"
	cmdCfg := &model.CommandConfig{
		Argv:            []string{"/bin/true"},
		Dir:             "/tmp",
		Env:             testEnv(),
		RestartPolicy:   model.RestartPolicyNo,
		ScrollbackBytes: config.DefaultScrollbackBytes,
		LogDriver:       model.DefaultLogDriver,
		CommandDir:      "/tmp/cmd/" + id,
	}
	assert.NilError(t, st.InsertCommandConfig(id, "", cmdCfg))
	stateJSON := &model.CommandState{MonitorPID: os.Getpid()}
	assert.NilError(t, st.InsertCommandState(id, model.EventTypeRunning, stateJSON))

	// Force the liveness probe to fail with an unexpected error by putting a
	// directory where the PID file is expected.
	pidPath, err := cfg.MonitorPIDPath(id)
	assert.NilError(t, err)
	assert.NilError(t, os.MkdirAll(pidPath, 0o700))

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))
	ctx := contextkey.WithSlogLogger(context.Background(), logger)

	// The probe error is logged and the entry is skipped, not aborted...
	assert.NilError(t, cleanStaleEntry(ctx, st, cfg, id, model.EventTypeRunning))
	assert.Assert(t, strings.Contains(logBuf.String(), "probe monitor liveness failed"))

	// ...and the entry is left running rather than being marked failed.
	state, _, _, err := st.GetCommandState(id)
	assert.NilError(t, err)
	assert.Equal(t, state, model.EventTypeRunning)
}

// A monitor that recorded the end of its run and exited after the caller read
// the state keeps that end; one that died short of recording it is marked dead.
func TestCleanStaleEntryRereadsStateAfterProbe(t *testing.T) {
	for _, tc := range []struct {
		name      string
		stored    model.EventType
		wantState model.EventType
		wantError string
	}{
		{name: "exited", stored: model.EventTypeExited, wantState: model.EventTypeExited},
		{
			name:      "running",
			stored:    model.EventTypeRunning,
			wantState: model.EventTypeFailed,
			wantError: monitorDiedError,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := testStore(t)
			cfg := testConfig(t, t.TempDir())

			const id = "reread"
			cmdCfg := &model.CommandConfig{
				Argv:            []string{"/bin/true"},
				Dir:             "/tmp",
				Env:             testEnv(),
				RestartPolicy:   model.RestartPolicyNo,
				ScrollbackBytes: config.DefaultScrollbackBytes,
				LogDriver:       model.DefaultLogDriver,
				CommandDir:      t.TempDir(),
			}
			assert.NilError(t, st.InsertCommandConfig(id, "", cmdCfg))
			assert.NilError(t, st.InsertCommandState(id, tc.stored, &model.CommandState{
				StartedAt: "2026-01-02T03:04:05Z",
			}))

			assert.NilError(t, cleanStaleEntry(
				t.Context(), st, cfg, id, model.EventTypeRunning,
			))

			state, _, stateJSON, err := st.GetCommandState(id)
			assert.NilError(t, err)
			assert.Equal(t, state, tc.wantState)
			assert.Equal(t, stateJSON.Error, tc.wantError)
		})
	}
}
