package cmdman

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman/monitor"
	"github.com/ngicks/cmdman/cmdmanlib/cmdman/store"
	"github.com/ngicks/cmdman/common/model"
)

// StartRequest defines a start of one command.
type StartRequest struct {
	IDOrName string
	// Lifecycle configures the start hooks this start runs.
	Lifecycle LifecycleOption
}

// Start starts a command that is created, exited or failed. Its start_pre
// hooks run once the state allows the start, and its start_post hooks once the
// command runs. A start_pre that fails under on_error fail leaves the command
// as it is.
//
// The monitor runs as the pmon binary [monitor.ResolvePmonPath] finds.
// A missing binary fails the start before any hook runs, and leaves the
// command's state as it was. Once the command runs, Start asks the monitor for
// its versions and hands a [VersionSkew] to the handler of
// [WithVersionSkewHandler]; a skew never fails the start.
func (s *Service) Start(ctx context.Context, req StartRequest) error {
	st, err := s.openStore(ctx, true)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	id, name, cfg, err := s.startable(ctx, st, req.IDOrName)
	if err != nil {
		return err
	}
	pmon, err := monitor.ResolvePmonPath(s.cfg)
	if err != nil {
		return fmt.Errorf("spawn monitor: %w", err)
	}
	run := func(ctx context.Context) error {
		if err := s.start(ctx, id, pmon); err != nil {
			return err
		}
		s.checkMonitorVersion(ctx, st, id)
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
	if err != nil {
		return "", "", nil, fmt.Errorf("get command state: %w", err)
	}
	if err := checkStartable(idOrName, state); err != nil {
		return "", "", nil, err
	}
	return id, name, cfg, nil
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
	if err != nil {
		return fmt.Errorf("get command state: %w", err)
	}
	if err := checkStartable(idOrName, state); err != nil {
		return err
	}

	if err := monitor.SpawnMonitor(s.cfg, pmon, id, name); err != nil {
		return fmt.Errorf("spawn monitor: %w", err)
	}
	since := monitor.StateMark{State: state, MonitorPID: stateJSON.MonitorPID}
	if finalState, err := monitor.WaitForState(
		ctx, st, s.cfg, id, model.EventTypeRunning, since, 100,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if finalState == model.EventTypeExited {
			return nil
		}
		return fmt.Errorf("%w (state: %s)", err, finalState)
	}
	return nil
}
