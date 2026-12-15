package pmonctl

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
	"github.com/ngicks/go-common/contextkey"
)

// Folded is a command's state as a fold left it.
type Folded struct {
	State    model.EventType
	ExitCode *int
	Detail   *model.CommandState
	// Removed reports that the fold auto-removed the command. The other fields
	// then hold the exited state the fold read just before the removal.
	Removed bool
}

// RemovedError reports that a command has no record. It wraps
// [cmdstore.ErrCommandNotFound].
//
// Final is the exited state the fold of the call that returned the error read
// before it auto-removed the command. It is nil when the record was gone
// before that fold: removed by another process, which leaves nothing to read.
type RemovedError struct {
	Id    string
	Final *Folded
}

func (e *RemovedError) Error() string {
	return fmt.Sprintf("%v matching %q", cmdstore.ErrCommandNotFound, e.Id)
}

func (e *RemovedError) Unwrap() error {
	return cmdstore.ErrCommandNotFound
}

// FoldedCommandState returns id's state as [cmdstore.Store.GetCommandState]
// does, after folding the monitor's state files into st as [FoldAndCleanup]
// does. A command without a record fails with a [*RemovedError], whose Final
// is set when this call's fold auto-removed the command.
//
// The auto-remove here only tries the PID lock and leaves the command be when
// the lock is busy: every listing folds every command, and none of them may
// stall on a monitor that is shutting down.
//
// A fold that fails for any reason other than a missing record is logged and
// the row is read as it is: a corrupt state file of one command must not fail
// every listing.
func FoldedCommandState(
	ctx context.Context,
	st *cmdstore.Store,
	cfg config.Config,
	id string,
) (model.EventType, *int, *model.CommandState, error) {
	folded, err := foldAndCleanup(ctx, st, cfg, id, 0)
	if err != nil {
		warnFoldFailed(ctx, id, err)
	}
	if folded.Removed {
		return "", nil, nil, &RemovedError{Id: id, Final: &folded}
	}
	state, exitCode, stateJSON, err := st.GetCommandState(id)
	if errors.Is(err, sql.ErrNoRows) {
		// A config row without a state row is a create that died between the
		// two writes, and it is no removed command.
		if _, nameErr := st.CommandName(id); errors.Is(nameErr, sql.ErrNoRows) {
			return "", nil, nil, &RemovedError{Id: id}
		}
	}
	return state, exitCode, stateJSON, err
}

// MonitorShutdownWait bounds a wait for the PID lock of a monitor whose run has
// ended. A monitor holds the lock until its shutdown ends, which lets the
// streams finish for up to 5 seconds; the bound outlasts that.
const MonitorShutdownWait = 7 * time.Second

// FoldAndCleanup folds the state files of id's monitor into st and performs the
// auto-remove of a run the files record as exited. A command whose record is
// gone has nothing to fold, and FoldAndCleanup reports no error for it.
//
// folded is the state the fold left in st, or the state it read before the
// removal when folded.Removed is set. It is zero when there is no state.json.
//
// The auto-remove happens under id's PID lock. A monitor that recorded the
// exit still holds the lock while it shuts down, so the lock is waited for up
// to [MonitorShutdownWait]. A monitor still holding it after that is left be, and
// a later fold removes the command.
func FoldAndCleanup(
	ctx context.Context,
	st *cmdstore.Store,
	cfg config.Config,
	id string,
) (folded Folded, err error) {
	return foldAndCleanup(ctx, st, cfg, id, MonitorShutdownWait)
}

// foldAndCleanup is [FoldAndCleanup] that waits up to lockWait for the PID
// lock; zero tries the lock once.
func foldAndCleanup(
	ctx context.Context,
	st *cmdstore.Store,
	cfg config.Config,
	id string,
	lockWait time.Duration,
) (Folded, error) {
	res, fromFile, err := foldCommand(ctx, st, cfg, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Folded{}, nil
	}
	if err != nil {
		return Folded{}, err
	}
	if !fromFile {
		return Folded{}, nil
	}
	folded := foldedOf(res)
	if res.State != model.EventTypeExited {
		return folded, nil
	}
	_, _, configJSON, err := st.GetCommandConfig(id)
	if errors.Is(err, sql.ErrNoRows) {
		return folded, nil
	}
	if err != nil {
		return folded, fmt.Errorf("get command config: %w", err)
	}
	if !autoRemove(configJSON) {
		return folded, nil
	}
	removed, err := autoRemoveExited(ctx, st, cfg, id, configJSON, lockWait)
	if err != nil || !removed.Removed {
		return folded, err
	}
	return removed, nil
}

func foldedOf(res cmdstore.FoldResult) Folded {
	return Folded{State: res.State, ExitCode: res.ExitCode, Detail: res.Detail}
}

// foldCommand folds id's state files into st. fromFile reports that state.json
// exists and res carries the folded state; without it res is zero.
//
// The stat ahead of the fold keeps a command whose monitor wrote no state file
// at one stat, without touching the database.
func foldCommand(
	ctx context.Context,
	st *cmdstore.Store,
	cfg config.Config,
	id string,
) (res cmdstore.FoldResult, fromFile bool, err error) {
	dir, err := cfg.CommandDir(id)
	if err != nil {
		return cmdstore.FoldResult{}, false, err
	}
	present, err := stateFilePresent(dir)
	if err != nil || !present {
		return cmdstore.FoldResult{}, false, err
	}
	res, err = st.FoldMonitorFiles(ctx, id, dir)
	if err != nil {
		return cmdstore.FoldResult{}, false, err
	}
	return res, true, nil
}

func stateFilePresent(commandDir string) (bool, error) {
	_, err := os.Stat(filepath.Join(commandDir, monstate.StateFileName))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("stat state file: %w", err)
	}
	return true, nil
}

// autoRemoveExited removes id, its command dir and its runtime dir when its
// state files still record an exited run once the PID lock is held. The fold
// under the lock rules out a run that a monitor started between the caller's
// fold and the lock. configJSON is id's config, which asks for auto-remove.
// The lock is waited for up to lockWait.
//
// removed.Removed reports the removal, and removed then holds the exited state
// the fold under the lock read.
//
// A run the monitor's own shutdown cut short is recorded as exited with no
// FinishedAt, and it is not removed: the monitor never saw the command end.
func autoRemoveExited(
	ctx context.Context,
	st *cmdstore.Store,
	cfg config.Config,
	id string,
	configJSON *model.CommandConfig,
	lockWait time.Duration,
) (removed Folded, err error) {
	// Checked ahead of the lock as well, so reads of a command that stays never
	// contend with a start for its PID lock.
	if skip, err := noAutoRemove(st, id); err != nil || skip {
		return Folded{}, err
	}
	release, held, err := holdPIDLockWait(ctx, cfg, id, lockWait)
	if err != nil {
		return Folded{}, err
	}
	if !held {
		return Folded{}, nil
	}
	defer release()
	defer dropRuntimeDirOfGoneRecord(ctx, st, cfg, id)

	res, fromFile, err := foldCommand(ctx, st, cfg, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Folded{}, nil
	}
	if err != nil {
		return Folded{}, err
	}
	if !fromFile || res.State != model.EventTypeExited {
		return Folded{}, nil
	}
	if skip, err := noAutoRemove(st, id); err != nil || skip {
		return Folded{}, err
	}
	contextkey.ValueSlogLoggerDefault(ctx).InfoContext(ctx,
		"auto-removing command", slog.String("id", id))
	if err := removeCommand(ctx, st, cfg, id, configJSON); err != nil {
		return Folded{}, err
	}
	removed = foldedOf(res)
	removed.Removed = true
	return removed, nil
}

// noAutoRemove reports whether id's stored state rules the auto-remove out:
// the record is gone, or the run ended without a finish time, which is how the
// monitor records a run its own shutdown cut short.
func noAutoRemove(st *cmdstore.Store, id string) (bool, error) {
	_, _, stateJSON, err := st.GetCommandState(id)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("get command state: %w", err)
	}
	return stateJSON.FinishedAt == "", nil
}

func autoRemove(configJSON *model.CommandConfig) bool {
	return configJSON.Annotations[cmdstore.AnnotationAutoRemove] == "true"
}

// removeCommand deletes id's record, then its command dir and runtime dir. A
// directory that cannot be removed is logged: the record is gone, and nothing
// reads the directories of a command without one.
func removeCommand(
	ctx context.Context,
	st *cmdstore.Store,
	cfg config.Config,
	id string,
	configJSON *model.CommandConfig,
) error {
	if err := st.DeleteCommand(id); err != nil {
		return fmt.Errorf("auto-remove db: %w", err)
	}
	logger := contextkey.ValueSlogLoggerDefault(ctx)
	if configJSON.CommandDir != "" {
		if err := os.RemoveAll(configJSON.CommandDir); err != nil {
			logger.WarnContext(ctx, "auto-remove dir failed", slog.String("error", err.Error()))
		}
	}
	runtimeDir, err := cfg.MonitorRuntimeDir(id)
	if err == nil {
		if err := os.RemoveAll(runtimeDir); err != nil {
			logger.WarnContext(ctx, "auto-remove runtime dir failed",
				slog.String("error", err.Error()))
		}
	}
	return nil
}

// dropRuntimeDirOfGoneRecord removes id's runtime dir when id has no record.
// It runs while the caller holds id's PID lock: HoldPIDLock creates the PID
// file, and a remover that finished before the lock was taken left nobody to
// remove it.
func dropRuntimeDirOfGoneRecord(
	ctx context.Context,
	st *cmdstore.Store,
	cfg config.Config,
	id string,
) {
	if _, err := st.CommandName(id); !errors.Is(err, sql.ErrNoRows) {
		return
	}
	runtimeDir, err := cfg.MonitorRuntimeDir(id)
	if err != nil {
		return
	}
	if err := os.RemoveAll(runtimeDir); err != nil {
		contextkey.ValueSlogLoggerDefault(ctx).WarnContext(ctx,
			"remove runtime dir of removed command failed",
			slog.String("id", id),
			slog.String("error", err.Error()),
		)
	}
}

func warnFoldFailed(ctx context.Context, id string, err error) {
	contextkey.ValueSlogLoggerDefault(ctx).WarnContext(ctx,
		"fold monitor state files failed",
		slog.String("id", id),
		slog.String("error", err.Error()),
	)
}
