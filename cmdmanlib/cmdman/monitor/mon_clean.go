package monitor

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"

	cmdstore "github.com/ngicks/cmdman/cmdmanlib/cmdman/store"
	"github.com/ngicks/cmdman/common/config"
	"github.com/ngicks/cmdman/common/model"
	"github.com/ngicks/cmdman/common/pkg/flock"
	"github.com/ngicks/go-common/contextkey"
)

// CleanStaleEntries checks for stale monitors and marks them as failed.
func CleanStaleEntries(ctx context.Context, st *cmdstore.Store, cfg config.Config) error {
	entries, err := st.ListCommands(true, nil)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := cleanStaleEntry(
			ctx,
			st,
			cfg,
			e.ID,
			e.State,
			e.ConfigJSON,
		); err != nil {
			return err
		}
	}
	return nil
}

func cleanStaleEntry(
	ctx context.Context,
	st *cmdstore.Store,
	cfg config.Config,
	id string,
	state model.EventType,
	configJSON *model.CommandConfig,
) error {
	if !isStaleCheckState(state) {
		return nil
	}

	stale, err := isStaleMonitor(cfg, id)
	if err != nil {
		// An unexpected probe error (permissions, I/O) must not be treated as
		// a dead monitor: skip the entry and let the ctx logger record it.
		contextkey.ValueSlogLoggerDefault(ctx).Warn(
			"clean stale entries: probe monitor liveness failed",
			slog.String("id", id),
			slog.String("error", err.Error()),
		)
		return nil
	}
	if !stale {
		return nil
	}

	// The monitor records the end of the run before it lets go of the lock, so
	// a monitor that exited cleanly between the caller's read and the probe also
	// reads as stale. Only the state read after the probe tells the two apart.
	state, _, stateJSON, err := st.GetCommandState(id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("get command state: %w", err)
	}
	if !isStaleCheckState(state) {
		return nil
	}

	return MarkMonitorDied(ctx, st, cfg, id, stateJSON, configJSON)
}

const monitorDiedError = "monitor died unexpectedly"

// DiedUnexpectedly reports whether state is the failure MarkMonitorDied
// records, as opposed to a run the monitor itself saw end. A run the monitor
// recorded is over; a monitor that died short of recording it may have left the
// command running.
func DiedUnexpectedly(state *model.CommandState) bool {
	return state != nil && state.Error == monitorDiedError
}

// MarkMonitorDied flips a command whose monitor has died to failed state,
// honoring auto-remove. It is exported for the Service stop path, which calls
// it when the monitor socket is unreachable.
func MarkMonitorDied(
	ctx context.Context,
	st *cmdstore.Store,
	cfg config.Config,
	id string,
	stateJSON *model.CommandState,
	configJSON *model.CommandConfig,
) error {
	stateJSON.Error = monitorDiedError
	if err := st.UpdateCommandState(id, model.EventTypeFailed, nil, stateJSON); err != nil {
		return err
	}
	// Auto-remove if requested.
	if configJSON.Annotations[cmdstore.AnnotationAutoRemove] == "true" {
		if err := st.DeleteCommand(id); err != nil {
			return err
		}
		logger := contextkey.ValueSlogLoggerDefault(ctx)
		if err := os.RemoveAll(configJSON.CommandDir); err != nil {
			logger.Warn("auto-remove dir failed", slog.String("error", err.Error()))
		}
		runtimeDir, err := cfg.MonitorRuntimeDir(id)
		if err == nil {
			if err := os.RemoveAll(runtimeDir); err != nil {
				logger.Warn("auto-remove runtime dir failed", slog.String("error", err.Error()))
			}
		}
	}
	return nil
}

func isStaleCheckState(state model.EventType) bool {
	return state == model.EventTypeStarting || state == model.EventTypeRunning
}

// HoldPIDLock takes the lock on id's PID file in place of a monitor, creating
// the file when there is none, and keeps it until release is called. No monitor
// of id comes up meanwhile: one that starts finds the lock busy and exits.
// held is false, and release nil, when a live monitor already holds the lock.
//
// A caller that acts on id having no monitor, by removing its record say, holds
// the lock across the check and the act. Probing the PID file for a live
// monitor and acting afterwards leaves a monitor that was spawned a moment
// earlier the time in between to take the lock and run the command whose record
// is about to go.
func HoldPIDLock(cfg config.Config, id string) (release func(), held bool, err error) {
	pidPath, err := cfg.MonitorPIDPath(id)
	if err != nil {
		return nil, false, err
	}
	if err := os.MkdirAll(filepath.Dir(pidPath), 0o700); err != nil {
		return nil, false, fmt.Errorf("create runtime dir: %w", err)
	}
	f, err := os.OpenFile(pidPath, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, false, fmt.Errorf("open pid file %q: %w", pidPath, err)
	}
	acquired, err := flock.TryLockExclusive(f)
	if err != nil {
		_ = f.Close()
		return nil, false, fmt.Errorf("lock pid file %q: %w", pidPath, err)
	}
	if !acquired {
		_ = f.Close()
		return nil, false, nil
	}
	return func() { _ = f.Close() }, true, nil
}

// isStaleMonitor reports whether the monitor for id has died. It probes
// liveness by attempting a non-blocking exclusive flock on the monitor's PID
// file (cfg.MonitorPIDPath). A live monitor holds that lock for its whole
// lifetime (see Monitor.init), so:
//   - lock held by another process (try-lock busy) -> alive (not stale);
//   - lock acquired here, or the PID file is absent -> stale;
//   - unexpected open/flock errors are returned to the caller unclassified.
//
// Unlike a PID + Signal(0) check, this is immune to PID reuse: a recycled PID
// cannot resurrect a released advisory lock.
func isStaleMonitor(cfg config.Config, id string) (bool, error) {
	pidPath, err := cfg.MonitorPIDPath(id)
	if err != nil {
		return false, err
	}

	// Do not create the file: absence means the monitor already exited (it
	// removes its PID file on shutdown) and is therefore stale.
	f, err := os.OpenFile(pidPath, os.O_RDWR, 0o644)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return true, nil
		}
		return false, fmt.Errorf("open pid file %q: %w", pidPath, err)
	}
	defer f.Close()

	acquired, err := flock.TryLockExclusive(f)
	if err != nil {
		return false, fmt.Errorf("lock pid file %q: %w", pidPath, err)
	}
	if acquired {
		// No monitor holds the lock; release it and treat the entry as stale.
		_ = flock.Unlock(f)
		return true, nil
	}
	// The lock is busy, so a live monitor is holding it.
	return false, nil
}
