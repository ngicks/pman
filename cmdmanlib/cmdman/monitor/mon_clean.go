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
	"time"

	cmdstore "github.com/ngicks/cmdman/cmdmanlib/cmdman/store"
	"github.com/ngicks/cmdman/common/config"
	"github.com/ngicks/cmdman/common/model"
	"github.com/ngicks/cmdman/common/monstate"
	"github.com/ngicks/cmdman/common/pkg/flock"
	"github.com/ngicks/go-common/contextkey"
)

// CleanStaleEntries folds the monitor state files of every command into st and
// marks the commands whose monitor has died as failed.
func CleanStaleEntries(ctx context.Context, st *cmdstore.Store, cfg config.Config) error {
	entries, err := st.ListCommands(true, nil)
	if err != nil {
		return err
	}
	for _, e := range entries {
		state := e.State
		res, fromFile, err := foldCommand(ctx, st, cfg, e.ID)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			continue
		case err != nil:
			warnFoldFailed(ctx, e.ID, err)
		case fromFile:
			state = res.State
			if state == model.EventTypeExited && autoRemove(e.ConfigJSON) {
				if err := autoRemoveExited(ctx, st, cfg, e.ID, e.ConfigJSON); err != nil {
					// One command that cannot be removed must not fail the listing
					// of all of them; a later fold tries again.
					contextkey.ValueSlogLoggerDefault(ctx).WarnContext(ctx,
						"clean stale entries: auto-remove failed",
						slog.String("id", e.ID),
						slog.String("error", err.Error()),
					)
				}
			}
		}
		if err := cleanStaleEntry(ctx, st, cfg, e.ID, state); err != nil {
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
) error {
	if !isStaleCheckState(state) {
		return nil
	}

	// The probe does not create the PID file, unlike HoldPIDLock below, so a
	// running command with a live monitor costs no file write.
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

	release, held, err := HoldPIDLock(cfg, id)
	if err != nil {
		contextkey.ValueSlogLoggerDefault(ctx).Warn(
			"clean stale entries: lock pid file failed",
			slog.String("id", id),
			slog.String("error", err.Error()),
		)
		return nil
	}
	if !held {
		// A monitor took the lock since the probe: the command is alive.
		return nil
	}
	defer release()
	defer dropRuntimeDirOfGoneRecord(ctx, st, cfg, id)

	_, err = markMonitorDied(ctx, st, cfg, id, true)
	return err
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
//
// marked is false when the state, read after a fold of the monitor's state
// files, is no longer starting or running: the monitor recorded the end of the
// run before it went, or the record is gone.
//
// A monitor that does not answer may still hold its PID lock, a monitor still
// coming up for one. The row is marked failed anyway, as the caller asked, but
// state.json is left to that monitor.
func MarkMonitorDied(
	ctx context.Context,
	st *cmdstore.Store,
	cfg config.Config,
	id string,
) (marked bool, err error) {
	release, held, err := HoldPIDLock(cfg, id)
	if err != nil {
		return false, err
	}
	if held {
		defer release()
		defer dropRuntimeDirOfGoneRecord(ctx, st, cfg, id)
	}
	return markMonitorDied(ctx, st, cfg, id, held)
}

// markMonitorDied is MarkMonitorDied for a caller that took id's PID lock
// itself, or failed to: locked reports whether the lock is held.
//
// The state files are folded once more here, after the caller's liveness
// probe: the monitor records the end of the run before it lets go of the lock,
// so a monitor that exited cleanly between the caller's read and the probe also
// reads as dead. Only the state read after the probe tells the two apart.
func markMonitorDied(
	ctx context.Context,
	st *cmdstore.Store,
	cfg config.Config,
	id string,
	locked bool,
) (marked bool, err error) {
	commandDir, err := cfg.CommandDir(id)
	if err != nil {
		return false, err
	}
	if _, _, err := foldCommand(ctx, st, cfg, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		warnFoldFailed(ctx, id, err)
	}
	state, _, stateJSON, err := st.GetCommandState(id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("get command state: %w", err)
	}
	if !isStaleCheckState(state) {
		return false, nil
	}
	_, _, configJSON, err := st.GetCommandConfig(id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("get command config: %w", err)
	}

	stateJSON.Error = monitorDiedError
	if err := writeMonitorDied(ctx, st, commandDir, id, stateJSON, locked); err != nil {
		return false, err
	}
	if autoRemove(configJSON) {
		if err := removeCommand(ctx, st, cfg, id, configJSON); err != nil {
			return true, err
		}
	}
	return true, nil
}

// writeMonitorDied records the failure of markMonitorDied with detail
// stateJSON.
//
// The state files are the truth, so they say the monitor died too, or the next
// fold would bring the old state back. The row then comes from a fold of the
// rewritten file rather than a direct update: the fold skips exits.jsonl while
// the row equals state.json, and a monitor that died between appending an exit
// and replacing state.json left a line only this fold sees.
//
// A command without state.json had no monitor that writes one, and its row
// alone holds the state. Every monitor writes state.json as soon as it holds
// the PID lock, and only a fold puts starting or running into the row, so a
// command in either state has the file unless its record is on its way out.
func writeMonitorDied(
	ctx context.Context,
	st *cmdstore.Store,
	commandDir, id string,
	stateJSON *model.CommandState,
	locked bool,
) error {
	if locked {
		present, err := stateFilePresent(commandDir)
		if err != nil {
			return err
		}
		if present {
			if err := monstate.WriteState(commandDir, monstate.State{
				State:  model.EventTypeFailed,
				Detail: *stateJSON,
			}); err != nil {
				return err
			}
			_, err := st.FoldMonitorFiles(ctx, id, commandDir)
			return err
		}
	}
	return st.UpdateCommandState(id, model.EventTypeFailed, nil, stateJSON)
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

// holdPIDLockWait is [HoldPIDLock] retried while a live monitor holds the
// lock, for up to wait. held is false when the lock stayed busy or ctx ended.
func holdPIDLockWait(
	ctx context.Context,
	cfg config.Config,
	id string,
	wait time.Duration,
) (release func(), held bool, err error) {
	const poll = 20 * time.Millisecond
	deadline := time.Now().Add(wait)
	for {
		release, held, err = HoldPIDLock(cfg, id)
		if err != nil || held || !time.Now().Before(deadline) {
			return release, held, err
		}
		select {
		case <-ctx.Done():
			return nil, false, nil
		case <-time.After(poll):
		}
	}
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
