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

// FoldedCommandState returns id's state as [cmdstore.Store.GetCommandState]
// does, after folding the monitor's state files into st with [FoldAndCleanup].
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
	if err := FoldAndCleanup(ctx, st, cfg, id); err != nil {
		warnFoldFailed(ctx, id, err)
	}
	return st.GetCommandState(id)
}

// FoldAndCleanup folds the state files of id's monitor into st and performs the
// auto-remove of a run the files record as exited. A command whose record is
// gone has nothing to fold, and FoldAndCleanup reports no error for it.
//
// The auto-remove happens under id's PID lock. A monitor that recorded the
// exit still holds the lock while it shuts down, so the lock is waited for up
// to [autoRemoveLockWait]. A monitor still holding it after that is left be,
// and a later fold removes the command.
func FoldAndCleanup(ctx context.Context, st *cmdstore.Store, cfg config.Config, id string) error {
	res, fromFile, err := foldCommand(ctx, st, cfg, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fromFile || res.State != model.EventTypeExited {
		return nil
	}
	_, _, configJSON, err := st.GetCommandConfig(id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("get command config: %w", err)
	}
	if !autoRemove(configJSON) {
		return nil
	}
	return autoRemoveExited(ctx, st, cfg, id, configJSON)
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

// autoRemoveLockWait bounds how long an auto-remove waits for the PID lock of
// a monitor that recorded the exit and is shutting down.
const autoRemoveLockWait = 2 * time.Second

// autoRemoveExited removes id, its command dir and its runtime dir when its
// state files still record an exited run once the PID lock is held. The fold
// under the lock rules out a run that a monitor started between the caller's
// fold and the lock. configJSON is id's config, which asks for auto-remove.
//
// A run the monitor's own shutdown cut short is recorded as exited with no
// FinishedAt, and it is not removed: the monitor never saw the command end.
func autoRemoveExited(
	ctx context.Context,
	st *cmdstore.Store,
	cfg config.Config,
	id string,
	configJSON *model.CommandConfig,
) error {
	// Checked ahead of the lock as well, so reads of a command that stays never
	// contend with a start for its PID lock.
	if skip, err := noAutoRemove(st, id); err != nil || skip {
		return err
	}
	release, held, err := holdPIDLockWait(ctx, cfg, id, autoRemoveLockWait)
	if err != nil {
		return err
	}
	if !held {
		return nil
	}
	defer release()
	defer dropRuntimeDirOfGoneRecord(ctx, st, cfg, id)

	res, fromFile, err := foldCommand(ctx, st, cfg, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fromFile || res.State != model.EventTypeExited {
		return nil
	}
	if skip, err := noAutoRemove(st, id); err != nil || skip {
		return err
	}
	contextkey.ValueSlogLoggerDefault(ctx).InfoContext(ctx,
		"auto-removing command", slog.String("id", id))
	return removeCommand(ctx, st, cfg, id, configJSON)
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
