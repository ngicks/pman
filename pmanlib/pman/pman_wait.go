package pman

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ngicks/pman/common/eventlog"
	"github.com/ngicks/pman/common/model"
	"github.com/ngicks/pman/pmanlib/pman/store"
)

// WaitRequest defines a wait operation across explicit targets.
type WaitRequest struct {
	Targets   []string
	Condition model.EventType
	Interval  time.Duration
	Ignore    bool
}

// WaitResult reports per-command outcome of a Wait operation.
// ExitCode is nil when the command has not exited (e.g. when waiting for a
// non-terminal condition such as "running") or when the command has been
// removed from the store before any exit code was recorded.
type WaitResult struct {
	ID       string
	ExitCode *int
	Err      error
}

// Wait conditions accepted by Service.Wait. "stopped" is satisfied by either
// "exited" or "failed" states; the rest match the corresponding state
// verbatim.
const (
	WaitConditionStopped  = model.EventTypeStopped
	WaitConditionCreated  = model.EventTypeCreated
	WaitConditionStarting = model.EventTypeStarting
	WaitConditionRunning  = model.EventTypeRunning
	WaitConditionExited   = model.EventTypeExited
	WaitConditionFailed   = model.EventTypeFailed
	// WaitConditionHealthy is satisfied once the current run of a command
	// with a healthcheck is healthy. It names a health status, not an event
	// type.
	WaitConditionHealthy model.EventType = "healthy"
)

// ErrUnhealthy reports a command that turned unhealthy while a wait for the
// healthy condition waited for it.
var ErrUnhealthy = errors.New("command is unhealthy")

// ErrRunEnded reports a command whose run exited or failed while a wait for
// the healthy condition waited for it.
var ErrRunEnded = errors.New("command run ended")

// Wait blocks until each target reaches req.Condition (default "stopped",
// matching either EventTypeExited or EventTypeFailed), then returns one WaitResult
// per target in argument order. A target removed from the store while we
// poll is treated as terminal.
//
// The "healthy" condition fails a target without a healthcheck at once with
// [ErrNoHealthcheck], and a target that turns unhealthy or whose run ends
// while waiting with [ErrUnhealthy] or [ErrRunEnded]. A target that has not
// been started yet is waited for. With Ignore=true, targets that fail to
// resolve are skipped silently instead of being reported.
func (s *Service) Wait(ctx context.Context, req WaitRequest) ([]WaitResult, error) {
	condition := req.Condition
	if condition == "" {
		condition = WaitConditionStopped
	}
	if !validWaitCondition(condition) {
		return nil, fmt.Errorf("invalid wait condition %q", condition)
	}
	interval := req.Interval
	if interval <= 0 {
		interval = 250 * time.Millisecond
	}

	st, err := s.openStore(ctx, true)
	if err != nil {
		return nil, fmt.Errorf("open store: %w", err)
	}
	results := make([]WaitResult, 0, len(req.Targets))
	for _, target := range req.Targets {
		id, err := st.ResolveID(target)
		if err != nil {
			if req.Ignore {
				continue
			}
			results = append(results, WaitResult{
				ID:  target,
				Err: fmt.Errorf("resolve %q: %w", target, err),
			})
			continue
		}
		var exitCode *int
		if condition == WaitConditionHealthy {
			exitCode, err = s.waitForHealthy(ctx, st, id, interval)
		} else {
			exitCode, err = s.waitForCondition(ctx, st, id, condition, interval)
		}
		results = append(results, WaitResult{ID: id, ExitCode: exitCode, Err: err})
	}
	return results, nil
}

func validWaitCondition(c model.EventType) bool {
	switch c {
	case WaitConditionStopped, WaitConditionCreated, WaitConditionStarting,
		WaitConditionRunning, WaitConditionExited, WaitConditionFailed,
		WaitConditionHealthy:
		return true
	}
	return false
}

func matchesWaitCondition(state, condition model.EventType) bool {
	if condition == WaitConditionStopped {
		return state == model.EventTypeExited || state == model.EventTypeFailed
	}
	return state == condition
}

// waitForCondition blocks until id reaches condition. It combines an
// event-log subscription (for prompt wake-ups when the monitor publishes
// a state-change event) with periodic polling of CommandState (as a
// fallback when the event log is missing or the publisher is slow).
func (s *Service) waitForCondition(
	ctx context.Context,
	st *store.Store,
	id string,
	condition model.EventType,
	interval time.Duration,
) (*int, error) {
	// Subscribe to events filtered by id BEFORE the first state read so
	// we don't miss an event that fires between the initial read and the
	// subscription opening.
	var events <-chan eventlog.Record
	if sub, err := s.Events(ctx, EventsRequest{
		IDFilter: []string{id},
	}); err == nil {
		defer sub.Close()
		events = sub.Records()
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	var lastExit *int
	for {
		state, exitCode, _, err := s.commandState(ctx, st, id)
		if final, removed := commandRemoved(err); removed {
			if final != nil {
				return final.ExitCode, nil
			}
			// Another process removed the command, taking its exit code along.
			// The monitor appends the exit event before it records the exit, so
			// the event is on disk by now, though the subscription may not have
			// delivered it yet.
			return awaitExitEvent(ctx, events, lastExit, interval), nil
		}
		if err != nil {
			return nil, err
		}
		if matchesWaitCondition(state, condition) {
			return exitCode, nil
		}
		select {
		case <-ctx.Done():
			return exitCode, ctx.Err()
		case <-ticker.C:
		case rec, ok := <-events:
			if !ok {
				events = nil
			}
			lastExit = exitOfRecord(rec, lastExit)
		}
	}
}

// waitForHealthy blocks until the current run of id is healthy. Health
// changes and run ends are both events of id, so the subscription wakes the
// wait on either; the poll covers a missing event log.
func (s *Service) waitForHealthy(
	ctx context.Context,
	st *store.Store,
	id string,
	interval time.Duration,
) (*int, error) {
	_, _, cfg, err := st.GetCommandConfig(id)
	if err != nil {
		return nil, err
	}
	if cfg.Healthcheck == nil {
		return nil, fmt.Errorf("%s: %w", id, ErrNoHealthcheck)
	}

	var events <-chan eventlog.Record
	if sub, err := s.Events(ctx, EventsRequest{
		IDFilter: []string{id},
	}); err == nil {
		defer sub.Close()
		events = sub.Records()
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		state, exitCode, stateJSON, err := s.commandState(ctx, st, id)
		if final, removed := commandRemoved(err); removed {
			if final != nil {
				exitCode = final.ExitCode
			}
			return exitCode, fmt.Errorf("%s: %w", id, ErrRunEnded)
		}
		if err != nil {
			return nil, err
		}
		if state == model.EventTypeExited || state == model.EventTypeFailed {
			return exitCode, fmt.Errorf("%s is %s: %w", id, state, ErrRunEnded)
		}
		health, err := commandHealth(ctx, st, id, cfg, state, stateJSON)
		if err != nil {
			return nil, err
		}
		if health != nil {
			switch health.Status {
			case model.HealthStatusHealthy:
				return nil, nil
			case model.HealthStatusUnhealthy:
				return nil, fmt.Errorf("%s: %w", id, ErrUnhealthy)
			}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		case _, ok := <-events:
			if !ok {
				events = nil
			}
		}
	}
}

// awaitExitEvent returns the exit code of the last exit event of events that
// arrives within wait, or lastExit when none does.
func awaitExitEvent(
	ctx context.Context,
	events <-chan eventlog.Record,
	lastExit *int,
	wait time.Duration,
) *int {
	if events == nil {
		return lastExit
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return lastExit
		case <-timer.C:
			return lastExit
		case rec, ok := <-events:
			if !ok {
				return lastExit
			}
			lastExit = exitOfRecord(rec, lastExit)
			if rec.Event.Type == model.EventTypeExited || rec.Event.Type == model.EventTypeFailed {
				return lastExit
			}
		}
	}
}

func exitOfRecord(rec eventlog.Record, lastExit *int) *int {
	if rec.Err != nil || rec.Event.ExitCode == nil {
		return lastExit
	}
	if rec.Event.Type != model.EventTypeExited && rec.Event.Type != model.EventTypeFailed {
		return lastExit
	}
	return rec.Event.ExitCode
}
