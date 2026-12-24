package pman

import (
	"context"
	"fmt"
	"time"

	"github.com/ngicks/pman/common/model"
	"github.com/ngicks/pman/pmanlib/pman/lifecycle"
	"github.com/ngicks/pman/pmanlib/pman/store"
)

// RestartRequest defines a restart operation across explicit targets.
// Restart is the equivalent of running Stop followed by Start on each target.
type RestartRequest struct {
	Targets []string
	Signal  string
	// Timeout is [StopRequest.Timeout] for the stop phase.
	Timeout *time.Duration
	// Lifecycle configures the stop and start hooks this restart runs.
	Lifecycle LifecycleOption
	// keepTimer is that of [StartRequest].
	keepTimer bool
}

type RestartResult struct {
	ID  string
	Err error
	// ForceKilled is [StopResult.ForceKilled] for the stop phase.
	ForceKilled bool
	// FailedReleases is [StopResult.FailedReleases] for both phases.
	FailedReleases []lifecycle.FailedRelease
}

// Restart restarts each target. A target with a healthcheck keeps its
// healthcheck timer across the restart, unless the new run begins in another
// phase than that of the timer.
func (s *Service) Restart(ctx context.Context, req RestartRequest) ([]RestartResult, error) {
	if err := checkStopTimeout(req.Timeout); err != nil {
		return nil, err
	}
	st, err := s.openStore(ctx, true)
	if err != nil {
		return nil, fmt.Errorf("open store: %w", err)
	}
	ids, err := resolveTargets(st, req.Targets, nil)
	if err != nil {
		return nil, err
	}

	results := make([]RestartResult, 0, len(ids))
	for _, id := range ids {
		forceKilled, failed, err := s.restart(ctx, st, id, req)
		results = append(results, RestartResult{
			ID:             id,
			Err:            err,
			ForceKilled:    forceKilled,
			FailedReleases: failed,
		})
	}
	return results, nil
}

// restart stops id inside its stop hooks when it is starting or running, then
// starts it inside its start hooks.
func (s *Service) restart(
	ctx context.Context,
	st *store.Store,
	id string,
	req RestartRequest,
) (forceKilled bool, failed []lifecycle.FailedRelease, err error) {
	state, _, _, err := s.commandState(ctx, st, id)
	if miss := lookupMiss(err, id); miss != nil {
		return false, nil, fmt.Errorf("get command config: %w", miss)
	}
	if err != nil {
		return false, nil, fmt.Errorf("get command state: %w", err)
	}
	if state == model.EventTypeStarting || state == model.EventTypeRunning {
		var out lifecycle.Outcome
		forceKilled, out, err = s.stopWithHooks(
			ctx, st, id, req.Signal, req.Timeout, req.Lifecycle)
		failed = out.FailedReleases
		if err != nil {
			return forceKilled, failed, fmt.Errorf("stop: %w", err)
		}
	}
	if err := s.Start(ctx, StartRequest{
		IDOrName:  id,
		Lifecycle: req.Lifecycle,
		keepTimer: req.keepTimer,
	}); err != nil {
		return forceKilled, failed, fmt.Errorf("start: %w", err)
	}
	return forceKilled, failed, nil
}
