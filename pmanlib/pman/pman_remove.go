package pman

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"

	"github.com/ngicks/go-common/contextkey"
	"github.com/ngicks/pman/common/model"
	"github.com/ngicks/pman/pmanlib/pman/lifecycle"
	"github.com/ngicks/pman/pmanlib/pman/store"
)

// RemoveRequest defines a remove operation across explicit targets and/or labels.
type RemoveRequest struct {
	Targets []string
	Labels  map[string]string
	// Force removes a starting or running command, stopping it first. That
	// stop runs no stop hook; the stored stop releases run after the removal
	// unless Lifecycle.KeepStopReleases is set.
	Force bool
	// Lifecycle configures the remove hooks this remove runs.
	Lifecycle LifecycleOption
}

type RemoveResult struct {
	ID  string
	Err error
	// Removed reports that the command is gone. A remove_post hook or a stop
	// release that fails after the removal sets Err along with Removed.
	Removed bool
	// FailedReleases are the resource releases the remove ran that failed,
	// whatever their on_error.
	FailedReleases []lifecycle.FailedRelease
}

func (s *Service) Remove(ctx context.Context, req RemoveRequest) ([]RemoveResult, error) {
	st, err := s.openStore(ctx, true)
	if err != nil {
		return nil, fmt.Errorf("open store: %w", err)
	}
	ids, err := resolveTargets(st, req.Targets, req.Labels)
	if err != nil {
		return nil, err
	}

	results := make([]RemoveResult, 0, len(ids))
	for _, id := range ids {
		results = append(results, s.removeWithHooks(ctx, st, id, req.Force, req.Lifecycle))
	}
	return results, nil
}

// removeWithHooks removes id as [Service.removeOne] does, inside its remove
// hooks. A remove_pre that fails under on_error fail leaves the command in
// place.
func (s *Service) removeWithHooks(
	ctx context.Context,
	st *store.Store,
	id string,
	force bool,
	opt LifecycleOption,
) RemoveResult {
	remove := func(ctx context.Context) error { return s.removeOne(ctx, st, id, force) }
	if _, err := st.CommandName(id); errors.Is(err, sql.ErrNoRows) {
		// The remove of an earlier target of the same call can take this one
		// along: an owner removes the hook commands its failed hooks left.
		return RemoveResult{ID: id, Removed: true}
	}
	_, name, cfg, err := st.GetCommandConfig(id)
	if err != nil || len(cfg.LifecycleHooks) == 0 {
		err := remove(ctx)
		return RemoveResult{ID: id, Err: err, Removed: err == nil}
	}
	out, err := s.lifecycleRunner().
		Remove(ctx, lifecycleOwner(id, name, cfg), opt.options(), remove)
	return RemoveResult{ID: id, Err: err, Removed: out.Removed, FailedReleases: out.FailedReleases}
}

// removeOne removes id without lifecycle hooks and records the removal.
func (s *Service) removeOne(ctx context.Context, st *store.Store, id string, force bool) error {
	if err := s.rmOne(ctx, st, id, force); err != nil {
		return err
	}
	s.emitEvent(ctx, model.Event{
		Time: time.Now().UTC(),
		Type: model.EventTypeRemoved,
		ID:   id,
	})
	return nil
}

func (s *Service) rmOne(ctx context.Context, st *store.Store, id string, force bool) error {
	state, _, stateJSON, err := s.commandState(ctx, st, id)
	if _, removed := commandRemoved(err); removed {
		// The fold behind the read removed an auto-remove command whose run had
		// exited, its directories included.
		return nil
	}
	switch {
	case errors.Is(err, sql.ErrNoRows):
		// A create that died between writing the config row and the state row
		// leaves a record with no state. Starting reads the state first, so no
		// monitor ever ran for it, and there is nothing to stop.
		state, stateJSON = model.EventTypeCreated, &model.CommandState{}
	case err != nil:
		return err
	}

	// Read before the stop below: the fold of a command created with
	// auto-remove deletes its record once it stops, and its directory still has
	// to go.
	_, _, commandCfg, err := st.GetCommandConfig(id)
	if errors.Is(err, sql.ErrNoRows) {
		// The fold behind the state read removed an auto-remove command whose
		// run had exited.
		return nil
	}
	if err != nil {
		return err
	}

	live := state == model.EventTypeRunning || state == model.EventTypeStarting
	if live && !force {
		return fmt.Errorf("command is %s, use --force to remove", state)
	}
	// Unschedule ahead of the stop: a healthcheck run the timer fires during
	// the stop grace could otherwise restart the command.
	if commandCfg.Healthcheck != nil {
		s.unscheduleHealthcheck(ctx, id)
	}
	if live {
		if err := s.stopForRemoval(ctx, st, id, stateJSON.MonitorPID); err != nil {
			if commandCfg.Healthcheck != nil {
				s.scheduleHealthcheck(ctx, st, id, commandCfg)
			}
			return err
		}
	}

	if err := st.DeleteCommand(id); err != nil {
		return fmt.Errorf("delete from db: %w", err)
	}
	if commandCfg.CommandDir != "" {
		_ = os.RemoveAll(commandCfg.CommandDir)
	}
	runtimeDir, err := s.cfg.MonitorRuntimeDir(id)
	if err != nil {
		return err
	}
	_ = os.RemoveAll(runtimeDir)
	return nil
}

// stopForRemoval stops id the way the stop verb does, so the monitor sweeps the
// processes the run left behind before the record goes. Killing the monitor
// first would orphan the command and everything it spawned. The removal goes
// ahead when the monitor does not answer or the stop fails. In that case
// stopForRemoval kills the monitor, so no monitor outlives its record. A
// cancelled ctx aborts the removal.
func (s *Service) stopForRemoval(
	ctx context.Context,
	st *store.Store,
	id string,
	monitorPID int,
) error {
	unreachable, _, err := s.stopReportingUnreachable(ctx, st, id, "", nil)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("stop: %w", ctxErr)
	}
	if err == nil && !unreachable {
		return nil
	}
	if err != nil {
		contextkey.ValueSlogLoggerDefault(ctx).WarnContext(ctx,
			"rm: stop through the monitor failed, killing the monitor",
			"id", id, "error", err)
	}
	if monitorPID > 0 {
		proc, err := os.FindProcess(monitorPID)
		if err == nil {
			_ = proc.Signal(syscall.SIGKILL)
		}
	}
	return nil
}
