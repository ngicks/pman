package pman

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ngicks/pman/common/model"
	"github.com/ngicks/pman/common/pkg/hrstr"
	"github.com/ngicks/pman/pmanlib/pman/lifecycle"
	"github.com/ngicks/pman/pmanlib/pman/pmonctl"
	"github.com/ngicks/pman/pmanlib/pman/store"
)

// defaultStopTimeout is how long a stop waits for the command to go down before
// it escalates to SIGKILL, when neither the caller nor the command's stored
// config sets a timeout.
const defaultStopTimeout = 10 * time.Second

// StopRequest defines a stop operation across explicit targets and/or labels.
type StopRequest struct {
	Targets []string
	Signal  string
	// Timeout is how long each stop waits after the stop signal before it sends
	// SIGKILL. A target with a stop command first gives the stop command up to
	// the same time. Nil waits each target's stored stop timeout, else 10
	// seconds. A non-positive value fails the call before any target is stopped.
	Timeout *time.Duration
	// Lifecycle configures the stop hooks this stop runs. A target runs its
	// stop hooks only when it is starting or running.
	Lifecycle LifecycleOption
}

type StopResult struct {
	ID  string
	Err error
	// ForceKilled reports that the stop ran out its grace period and the run
	// ended on the SIGKILL that followed. A process that left the command's
	// session may have survived it.
	ForceKilled bool
	// FailedReleases are the resource releases the stop hooks ran that failed,
	// whatever their on_error.
	FailedReleases []lifecycle.FailedRelease
}

// Stop stops each target. A target with a healthcheck loses its healthcheck
// timer before the stop begins, so no healthcheck run that the timer fires
// during the stop grace can restart it. A target still running after a
// failed stop gets its timer back.
func (s *Service) Stop(ctx context.Context, req StopRequest) ([]StopResult, error) {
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

	results := make([]StopResult, 0, len(ids))
	for _, id := range ids {
		// Read ahead of the stop: the fold of a command created with
		// auto-remove deletes its record once it stops.
		_, _, cfg, cfgErr := st.GetCommandConfig(id)
		hasHealthcheck := cfgErr == nil && cfg.Healthcheck != nil
		if hasHealthcheck {
			s.unscheduleHealthcheck(ctx, id)
		}
		forceKilled, out, err := s.stopWithHooks(
			ctx, st, id, req.Signal, req.Timeout, req.Lifecycle)
		if err != nil && hasHealthcheck {
			s.scheduleHealthcheck(ctx, st, id, cfg)
		}
		results = append(results, StopResult{
			ID:             id,
			Err:            err,
			ForceKilled:    forceKilled,
			FailedReleases: out.FailedReleases,
		})
	}
	return results, nil
}

// stopWithHooks stops id as [Service.stop] does, inside its stop hooks when it
// is starting or running. A command in any other state is stopped already and
// runs no stop hook. A stop hook that fails under on_error fail fails the stop
// with a [*lifecycle.HookError]: after stop_pre the command still runs, after
// stop_post it has stopped.
func (s *Service) stopWithHooks(
	ctx context.Context,
	st *store.Store,
	id string,
	signalOverride string,
	timeoutOverride *time.Duration,
	opt LifecycleOption,
) (forceKilled bool, out lifecycle.Outcome, err error) {
	stop := func(ctx context.Context) error {
		forceKilled, err = s.stop(ctx, st, id, signalOverride, timeoutOverride)
		return err
	}
	state, _, _, stateErr := s.commandState(ctx, st, id)
	if stateErr != nil || (state != model.EventTypeRunning && state != model.EventTypeStarting) {
		err := stop(ctx)
		return forceKilled, out, err
	}
	_, name, cfg, cfgErr := st.GetCommandConfig(id)
	if cfgErr != nil || len(cfg.LifecycleHooks) == 0 {
		err := stop(ctx)
		return forceKilled, out, err
	}
	out, err = s.lifecycleRunner().Stop(ctx, lifecycleOwner(id, name, cfg), opt.options(), stop)
	return forceKilled, out, err
}

// checkStopTimeout rejects an explicit stop timeout that is not positive.
func checkStopTimeout(timeout *time.Duration) error {
	if timeout != nil && *timeout <= 0 {
		return fmt.Errorf("stop timeout must be positive: %s", *timeout)
	}
	return nil
}

// stopTimeout returns how long a stop of the command cfg describes waits before
// SIGKILL: override when set, else the command's stored stop timeout, else
// defaultStopTimeout.
func stopTimeout(override *time.Duration, cfg *model.CommandConfig) time.Duration {
	if override != nil {
		return *override
	}
	if cfg.StopTimeout != nil && *cfg.StopTimeout > 0 {
		return time.Duration(*cfg.StopTimeout)
	}
	return defaultStopTimeout
}

// stop stops id through its monitor, escalating to SIGKILL after the wait
// [stopWait] derives from the timeout [stopTimeout] resolves from
// timeoutOverride. A monitor that does not answer is taken for dead: stop marks
// the command failed and reports no error. forceKilled reports that the run
// this stop ended was force-killed (see [StopResult]).
func (s *Service) stop(
	ctx context.Context,
	st *store.Store,
	id string,
	signalOverride string,
	timeoutOverride *time.Duration,
) (forceKilled bool, err error) {
	_, forceKilled, err = s.stopReportingUnreachable(
		ctx, st, id, signalOverride, timeoutOverride)
	return forceKilled, err
}

// stopReportingUnreachable is stop that also reports whether the monitor did
// not answer and died short of recording the end of the run, for a caller that
// has its own way to deal with such a monitor.
//
// forceKilled is read from the state the monitor recorded for the end of the
// run, and only for a run this stop found live: a command that had stopped
// already reports what an earlier stop did to it, not what this one did.
func (s *Service) stopReportingUnreachable(
	ctx context.Context,
	st *store.Store,
	id string,
	signalOverride string,
	timeoutOverride *time.Duration,
) (unreachable, forceKilled bool, err error) {
	state, _, _, err := s.commandState(ctx, st, id)
	if _, removed := commandRemoved(err); removed {
		return false, false, nil
	}
	if err != nil {
		return false, false, fmt.Errorf("get command state: %w", err)
	}
	if state == model.EventTypeExited || state == model.EventTypeFailed {
		return false, false, nil
	}

	_, _, cfg, err := st.GetCommandConfig(id)
	if err != nil {
		return false, false, fmt.Errorf("get command config: %w", err)
	}
	timeout := stopTimeout(timeoutOverride, cfg)
	wait := stopWait(timeout, cfg)

	effective := cfg.StopSignal
	if signalOverride != "" {
		effective = signalOverride
	}
	if effective == "" {
		effective = model.DefaultStopSignal
	}
	sig, _, err := hrstr.ParseSignal(effective)
	if err != nil {
		return false, false, err
	}

	s.emitEvent(ctx, model.Event{
		Time: time.Now().UTC(),
		Type: model.EventTypeStopped,
		ID:   id,
		Attrs: map[string]string{
			"signal": fmt.Sprintf("%d", sig),
		},
	})

	if err := s.sendStop(ctx, st, id, sig, timeout); err != nil {
		if _, removed := commandRemoved(err); removed {
			// The run exited on its own since the read above, and the fold of
			// sendStop's read removed the command. Nothing this stop sent ended it.
			return false, false, nil
		}
		if isMonitorUnavailable(err) {
			// From the user's point of view, a monitor gone before the stop
			// reached it is a done stop.
			died, _, err := s.settleUnreachableMonitor(ctx, st, id, nil)
			return died, false, err
		}
		return false, false, err
	}
	// The monitor arms its own SIGKILL at the timeout, so a run that ignored the
	// stop signal can end force-killed within this wait already.
	if final, err := s.waitForStopped(ctx, st, id, wait); err == nil {
		return false, forceKilledIn(final), nil
	} else if !errors.Is(err, context.DeadlineExceeded) {
		return false, false, err
	}

	// The monitor escalates to SIGKILL on its own one timeout after the stop
	// signal. Without a stop command that is the end of this wait. With one, the
	// stop signal waits for the stop command, which runs for at most one timeout,
	// so the monitor's SIGKILL lands by about the end of this wait of two
	// timeouts, and earlier when the stop command finished early. This SIGKILL
	// stays anyway: a duplicate SIGKILL is harmless, and sending it here keeps
	// the wait below and its error reporting on the client's own clock. A SIGKILL
	// sent any earlier would cut a stop command short, so the client waits out
	// both timeouts the monitor may take.
	killSig, _, _ := hrstr.ParseSignal("SIGKILL")
	if err := s.sendStop(ctx, st, id, killSig, 0); err != nil {
		if final, removed := commandRemoved(err); removed {
			// A command that removes itself is gone from the store once the
			// monitor's own SIGKILL ended its run, which is the stop having
			// succeeded.
			return false, forceKilledIn(finalDetail(final)), nil
		}
		killErr := fmt.Errorf("timeout waiting for stop, and SIGKILL failed: %w", err)
		if isMonitorUnavailable(err) {
			// The client's SIGKILL never went out, and a monitor that died short
			// of recording the end of the run may never have sent its own, so
			// whatever ignored the stop's signal may still be running. A monitor
			// that did record the end of the run is the usual case: its own
			// SIGKILL ended the run and took the monitor down with it.
			died, final, err := s.settleUnreachableMonitor(ctx, st, id, killErr)
			if died || err != nil {
				return died, false, err
			}
			return false, forceKilledIn(final), nil
		}
		return false, false, killErr
	}
	final, err := s.waitForStopped(ctx, st, id, wait)
	if err != nil {
		return false, false, fmt.Errorf("timeout waiting for stop after SIGKILL: %w", err)
	}
	return false, forceKilledIn(final), nil
}

// forceKilledIn reports whether final, the state the monitor recorded for the
// end of a run, says the run was force-killed. A nil final, from a command gone
// from the store, says nothing.
func forceKilledIn(final *model.CommandState) bool {
	return final != nil && final.ForceKilled
}

// finalDetail returns the detail of final, the state a fold read before it
// auto-removed a command, or nil.
func finalDetail(final *pmonctl.Folded) *model.CommandState {
	if final == nil {
		return nil
	}
	return final.Detail
}

// stopWait returns how long a stop of the command cfg describes waits for the
// command to go down at each of its two waits, given the stop's timeout. The
// monitor runs a stored stop command for up to timeout before it sends the stop
// signal and arms its own SIGKILL for timeout later, so such a command gets
// twice the timeout.
func stopWait(timeout time.Duration, cfg *model.CommandConfig) time.Duration {
	if cfg.StopCommand != nil {
		return 2 * timeout
	}
	return timeout
}

// settleUnreachableMonitor decides what a monitor the stop could not reach
// means. The state read before the connect can be stale by then: the command
// may have exited on its own in between, and the monitor escalates a stop by
// about the client's own deadline, so the run its SIGKILL ends often takes the
// monitor down before the client's own SIGKILL connects. The monitor records
// the terminal state before it closes its socket, so the state is read again
// here, and a terminal state or a removed command is a stop that succeeded.
// Marking that command failed would turn a clean end into a dead monitor.
//
// Anything else is a monitor that died on the way. Its death is recorded on top
// of the state just read, not the stale one, so nothing the monitor wrote since
// is lost. The caller passes what the stop reports in that case as retErr. A
// nil retErr means the monitor's death alone settles the stop. died reports
// that case, a death stale cleanup recorded included.
//
// final is the state the monitor recorded for the end of the run when the stop
// succeeded, or nil when nothing could read it.
func (s *Service) settleUnreachableMonitor(
	ctx context.Context,
	st *store.Store,
	id string,
	retErr error,
) (died bool, final *model.CommandState, err error) {
	state, _, stateJSON, err := s.commandState(ctx, st, id)
	if removedFinal, removed := commandRemoved(err); removed {
		return false, finalDetail(removedFinal), nil
	}
	if err != nil {
		return false, nil, errors.Join(retErr, fmt.Errorf("get command state: %w", err))
	}
	if pmonctl.DiedUnexpectedly(stateJSON) {
		// Stale cleanup got here first. Its failed state records the monitor's
		// death, not the end of the run, so whatever ignored the stop's signal may
		// still be running.
		return true, nil, retErr
	}
	if state == model.EventTypeExited || state == model.EventTypeFailed {
		return false, stateJSON, nil
	}
	marked, err := pmonctl.MarkMonitorDied(ctx, st, s.cfg, id)
	if err != nil {
		return true, nil, errors.Join(retErr, err)
	}
	if !marked {
		// The fold under the PID lock found the run's end, or the record gone.
		_, _, stateJSON, err := s.commandState(ctx, st, id)
		if removedFinal, removed := commandRemoved(err); removed {
			return false, finalDetail(removedFinal), nil
		}
		if err != nil {
			return false, nil, nil
		}
		return false, stateJSON, nil
	}
	return true, nil, retErr
}

func (s *Service) sendStop(
	ctx context.Context,
	st *store.Store,
	id string,
	sig int32,
	timeout time.Duration,
) error {
	_, _, stateJSON, err := s.commandState(ctx, st, id)
	if err != nil {
		return err
	}

	client, err := s.connectMonitor(ctx, stateJSON)
	if err != nil {
		return fmt.Errorf("%q: %w", id, err)
	}
	defer client.Close()

	return client.Stop(ctx, sig, max(timeout, 0))
}

// waitForStopped waits up to timeout for id to stop. final is the state the
// monitor recorded for the end of the run, or nil when the command is gone
// from the store and nothing could read it.
func (s *Service) waitForStopped(
	ctx context.Context,
	st *store.Store,
	id string,
	timeout time.Duration,
) (final *model.CommandState, err error) {
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()

	for {
		state, _, stateJSON, err := s.commandState(ctx, st, id)
		if removedFinal, removed := commandRemoved(err); removed {
			return finalDetail(removedFinal), nil
		}
		if err != nil {
			return nil, err
		}
		if state == model.EventTypeExited || state == model.EventTypeFailed {
			return stateJSON, nil
		}

		select {
		case <-waitCtx.Done():
			return nil, waitCtx.Err()
		case <-ticker.C:
		}
	}
}
