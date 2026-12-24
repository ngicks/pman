package pman

import (
	"context"
	"errors"
	"fmt"

	"github.com/ngicks/pman/common/model"
	"github.com/ngicks/pman/pmanlib/pman/pmonctl"
	"github.com/ngicks/pman/pmanlib/pman/store"
)

// StartRequest defines a start of one command.
type StartRequest struct {
	IDOrName string
	// Lifecycle configures the start hooks this start runs.
	Lifecycle LifecycleOption
	// keepTimer leaves the healthcheck timer of the command as it is.
	keepTimer bool
}

// Start starts a command that is created, exited or failed. Its start_pre
// hooks run once the state allows the start, and its start_post hooks once the
// command runs. A start_pre that fails under on_error fail leaves the command
// as it is.
//
// The monitor runs as the pmon binary [pmonctl.ResolvePmonPath] finds.
// A missing binary fails the start before any hook runs, and leaves the
// command's state as it was. Once the command runs, Start asks the monitor for
// its versions and hands a [VersionSkew] to the handler of
// [WithVersionSkewHandler]; a skew never fails the start. A running command
// with a healthcheck gets the timer of its first healthcheck phase, unless the healthcheck
// disables it; a timer that cannot be scheduled never fails the start either
// (see [WithHealthcheckTimerFailureHandler]).
func (s *Service) Start(ctx context.Context, req StartRequest) error {
	st, err := s.openStore(ctx, true)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	id, name, cfg, err := s.startable(ctx, st, req.IDOrName)
	if err != nil {
		return err
	}
	pmon, err := pmonctl.ResolvePmonPath(s.cfg)
	if err != nil {
		return fmt.Errorf("spawn monitor: %w", err)
	}
	run := func(ctx context.Context) error {
		if err := s.start(ctx, id, pmon); err != nil {
			return err
		}
		s.checkMonitorVersion(ctx, st, id)
		if !req.keepTimer {
			s.scheduleHealthcheck(ctx, st, id, cfg)
		}
		return nil
	}
	if len(cfg.LifecycleHooks) == 0 {
		return run(ctx)
	}
	_, err = s.lifecycleRunner().Start(ctx, lifecycleOwner(id, name, cfg),
		req.Lifecycle.options(), run)
	return err
}

// startable resolves idOrName to a command whose state allows a start.
func (s *Service) startable(
	ctx context.Context,
	st *store.Store,
	idOrName string,
) (id, name string, cfg *model.CommandConfig, err error) {
	id, name, cfg, err = st.GetCommandConfig(idOrName)
	if err != nil {
		return "", "", nil, fmt.Errorf("get command config: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return "", "", nil, fmt.Errorf("get command config: %w", err)
	}
	state, _, _, err := s.commandState(ctx, st, id)
	if miss := lookupMiss(err, idOrName); miss != nil {
		return "", "", nil, fmt.Errorf("get command config: %w", miss)
	}
	if err != nil {
		return "", "", nil, fmt.Errorf("get command state: %w", err)
	}
	if err := checkStartable(idOrName, state); err != nil {
		return "", "", nil, err
	}
	if err := s.awaitPreviousMonitor(ctx, st, idOrName, id, state); err != nil {
		return "", "", nil, err
	}
	return id, name, cfg, nil
}

// awaitPreviousMonitor waits for the monitor of id's previous run to finish its
// shutdown when state, id's folded state, says the run has ended. A monitor
// records the end of its run before its shutdown lets go of the PID lock, and
// a monitor spawned while the lock is held exits without running the command.
//
// A command whose lock stays held may have been started by another process in
// the meantime; it gets the answer a start of a running command gets.
func (s *Service) awaitPreviousMonitor(
	ctx context.Context,
	st *store.Store,
	idOrName, id string,
	state model.EventType,
) error {
	if state != model.EventTypeExited && state != model.EventTypeFailed {
		return nil
	}
	err := pmonctl.AwaitMonitorExit(ctx, s.cfg, id, pmonctl.MonitorShutdownWait)
	if !errors.Is(err, pmonctl.ErrMonitorShuttingDown) {
		return err
	}
	if now, _, _, stateErr := s.commandState(ctx, st, id); stateErr == nil {
		if err := checkStartable(idOrName, now); err != nil {
			return err
		}
	}
	return fmt.Errorf("start %s: %w", idOrName, err)
}

func checkStartable(idOrName string, state model.EventType) error {
	switch state {
	case model.EventTypeCreated, model.EventTypeExited, model.EventTypeFailed:
		return nil
	default:
		return fmt.Errorf(
			"command %s is in state %q, must be %q, %q, or %q",
			idOrName,
			state,
			model.EventTypeCreated,
			model.EventTypeExited,
			model.EventTypeFailed,
		)
	}
}

// start is Start without lifecycle hooks and without the version check. pmon
// is the pmon binary the monitor runs as.
func (s *Service) start(ctx context.Context, idOrName, pmon string) error {
	st, err := s.openStore(ctx, true)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	id, name, cfg, err := st.GetCommandConfig(idOrName)
	if err != nil {
		return fmt.Errorf("get command config: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("get command config: %w", err)
	}

	state, _, stateJSON, err := s.commandState(ctx, st, id)
	if miss := lookupMiss(err, idOrName); miss != nil {
		return fmt.Errorf("get command config: %w", miss)
	}
	if err != nil {
		return fmt.Errorf("get command state: %w", err)
	}
	if err := checkStartable(idOrName, state); err != nil {
		return err
	}
	if err := s.awaitPreviousMonitor(ctx, st, idOrName, id, state); err != nil {
		return err
	}

	if err := pmonctl.SpawnMonitor(s.cfg, pmon, id, name); err != nil {
		return fmt.Errorf("spawn monitor: %w", err)
	}
	since := pmonctl.StateMark{State: state, MonitorPID: stateJSON.MonitorPID}
	if finalState, err := pmonctl.WaitForState(
		ctx, st, s.cfg, id, model.EventTypeRunning, since, 100,
	); err != nil {
		if _, removed := commandRemoved(err); removed {
			return nil
		}
		if finalState == model.EventTypeExited {
			return nil
		}
		return fmt.Errorf("%w (state: %s)", err, finalState)
	}
	return nil
}
