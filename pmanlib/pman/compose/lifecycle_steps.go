package compose

import (
	"context"
	"fmt"
	"sync"
	"time"

	"golang.org/x/sync/semaphore"

	"github.com/ngicks/pman/pmanlib/pman"
	"github.com/ngicks/pman/pmanlib/pman/lifecycle"
)

// Every replica carries its lifecycle hooks in its own command config, and
// pman runs them around the verbs compose calls. The helpers here call those
// verbs for one replica with an observer that turns hook progress into the
// replica's progress events, and keep the failed releases a verb reports for
// the release recorder ctx carries.

// hookObserver returns the observer that reports the hook runs of the replica
// display, at scaleIndex, through the reporter of s. It returns nil when s has
// no reporter.
func (s *Service) hookObserver(display string, scaleIndex int) lifecycle.Observer {
	if s.reporter == nil {
		return nil
	}
	return lifecycle.ObserverFunc(func(ev lifecycle.HookEvent) {
		s.reporter.Report(Event{
			Command:    display,
			Phase:      hookPhase(ev.Phase),
			Err:        ev.Err,
			ExitCode:   ev.ExitCode,
			ScaleIndex: scaleIndex,
			Hook:       ev.Hook,
			Lifecycle:  ev.Event,
			Exec:       ev.Exec,
			Stream:     ev.Stream,
			Line:       ev.Line,
		})
	})
}

// hookPhase maps the phase of a hook run to its progress phase.
func hookPhase(p lifecycle.Phase) Phase {
	switch p {
	case lifecycle.PhaseRunning:
		return PhaseHookRunning
	case lifecycle.PhaseOutput:
		return PhaseHookOutput
	case lifecycle.PhaseSucceeded:
		return PhaseHookSucceeded
	case lifecycle.PhaseWarning:
		return PhaseHookWarning
	case lifecycle.PhaseIgnored:
		return PhaseHookIgnored
	default:
		return PhaseHookFailed
	}
}

// createReplica creates the replica req describes inside the create hooks req
// carries. display and scaleIndex label its hook progress.
func (s *Service) createReplica(
	ctx context.Context,
	display string,
	scaleIndex int,
	req pman.CreateRequest,
) error {
	req.Lifecycle = pman.LifecycleOption{Observer: s.hookObserver(display, scaleIndex)}
	_, err := s.svc.Create(ctx, req)
	return err
}

// startReplica starts the stored replica e of cmd inside the start hooks
// stored on it.
func (s *Service) startReplica(ctx context.Context, cmd Command, e pmanEntry) error {
	index := scaleIndexOf(e)
	return s.svc.Start(ctx, pman.StartRequest{
		IDOrName: e.Name,
		Lifecycle: pman.LifecycleOption{
			Observer: s.hookObserver(instanceDisplayName(cmd, index), index),
		},
	})
}

// stopWithHooks stops the replica id, labelled display at scaleIndex, inside
// the stop hooks stored on it and waits for it to terminate. The stop waits
// timeout before SIGKILL, nil for the replica's stored stop timeout. force lets
// every hook failure pass as on_error continue. hookFailed reports that err is
// the failure of a hook rather than of the stop: the replica still runs after
// a failed stop_pre and has stopped after a failed stop_post. forceKilled
// reports that the stop ran out the grace period and ended the replica with
// SIGKILL; a failed stop_post does not take it back.
func (s *Service) stopWithHooks(
	ctx context.Context,
	display string,
	scaleIndex int,
	id string,
	timeout *time.Duration,
	force bool,
) (hookFailed, forceKilled bool, err error) {
	results, err := s.svc.Stop(ctx, pman.StopRequest{
		Targets: []string{id},
		Timeout: timeout,
		Lifecycle: pman.LifecycleOption{
			Observer: s.hookObserver(display, scaleIndex),
			Force:    force,
		},
	})
	if err != nil {
		return false, false, err
	}
	for _, r := range results {
		forceKilled = forceKilled || r.ForceKilled
		releaseRecorderFrom(ctx).recordAll(display, r.FailedReleases)
	}
	err = firstStopErr(results)
	return lifecycle.IsHookError(err), forceKilled, err
}

// removeWithHooks removes the replica req targets, labelled display at
// scaleIndex, inside the remove hooks stored on it. Once the replica is gone,
// pman removes the exec commands its failed hooks left for inspection.
// stopped tells whether the caller stopped the replica in the same operation:
// one it did not stop never ran the stop_pre or stop_post release of a
// resource a start acquired, so pman runs those releases after the removal.
// A failed remove_post leaves the replica removed, which removed reports.
func (s *Service) removeWithHooks(
	ctx context.Context,
	display string,
	scaleIndex int,
	req pman.RemoveRequest,
	stopped, force bool,
) (removed bool, err error) {
	req.Lifecycle = pman.LifecycleOption{
		Observer:         s.hookObserver(display, scaleIndex),
		Force:            force,
		KeepStopReleases: stopped,
	}
	results, err := s.svc.Remove(ctx, req)
	if err != nil {
		return false, err
	}
	removed = len(results) > 0
	for _, res := range results {
		releaseRecorderFrom(ctx).recordAll(display, res.FailedReleases)
		removed = removed && res.Removed
		if res.Err != nil {
			return res.Removed, res.Err
		}
	}
	return removed, nil
}

// removeEntry removes the stored replica e as [Service.removeWithHooks] does.
func (s *Service) removeEntry(
	ctx context.Context,
	e pmanEntry,
	req pman.RemoveRequest,
	stopped bool,
) error {
	_, err := s.removeWithHooks(ctx, entryDisplayName(e), scaleIndexOf(e), req, stopped, false)
	return err
}

// runRelease runs the release stored in holder h, whose replica is gone or has
// stopped, as the release hook would have run (see
// [pman.Service.LifecycleRelease]). force turns on_error fail into continue.
func (s *Service) runRelease(
	ctx context.Context,
	h lifecycle.Holder,
	force bool,
) (warning, err error) {
	display, index := holderDisplay(h)
	warning, out, err := s.svc.LifecycleRelease(ctx, h, pman.LifecycleOption{
		Observer: s.hookObserver(display, index),
		Force:    force,
	})
	releaseRecorderFrom(ctx).recordAll(display, out.FailedReleases)
	return warning, err
}

// stopReplica stops the live replica e inside the stop hooks stored on it, as
// [Service.stopWithHooks] does.
func (s *Service) stopReplica(
	ctx context.Context,
	e pmanEntry,
	force bool,
	timeout *time.Duration,
) (hookFailed, forceKilled bool, err error) {
	return s.stopWithHooks(ctx, entryDisplayName(e), scaleIndexOf(e), e.ID, timeout, force)
}

// WithParallelLimit bounds the replica stops of one compose stop, down or
// restart to n at a time. Each such operation keeps its own count, so two
// operations running at once may stop up to 2n replicas together. A limit below
// 1 stops every replica at once, as a Service built without the option does.
// Starts are not bounded.
func WithParallelLimit(n int) ServiceOption {
	return func(s *Service) { s.parallelLimit = n }
}

// newTeardown returns the teardown of one compose stop, down or restart, with
// stop permits of its own sized to the parallel limit of s.
func (s *Service) newTeardown(force bool, timeout *time.Duration) *teardown {
	td := &teardown{force: force, timeout: timeout}
	if s.parallelLimit > 0 {
		td.stops = semaphore.NewWeighted(int64(s.parallelLimit))
	}
	return td
}

// teardown is what the replicas one compose stop, down or restart stops share.
// It is safe for concurrent use.
type teardown struct {
	// force lets every hook failure pass as on_error continue.
	force bool
	// timeout is how long every stop waits before SIGKILL. Nil waits each
	// replica's stored stop timeout.
	timeout *time.Duration
	// stops holds a permit for each replica stop that may run at once. Nil
	// leaves the stops unbounded.
	stops *semaphore.Weighted

	mu sync.Mutex
	// kept maps the ID of every replica a failed stop hook keeps from being
	// removed to that failure.
	kept map[string]error
	// stopped holds the name of every replica t set out to stop.
	stopped map[string]bool
	// removed holds the name of every replica t removed.
	removed map[string]bool
}

// acquireStop waits for a stop permit of t and returns the func that gives it
// back. A stop holds its permit from its stop_pre through its stop_post and
// waits on no other permit meanwhile, so the permits cannot deadlock. A ctx
// that ends during the wait fails it with the ctx error.
func (t *teardown) acquireStop(ctx context.Context) (release func(), err error) {
	if t.stops == nil {
		return func() {}, nil
	}
	if err := t.stops.Acquire(ctx, 1); err != nil {
		return nil, fmt.Errorf("wait for a stop slot: %w", err)
	}
	return func() { t.stops.Release(1) }, nil
}

// keptBy returns the stop hook failure that keeps the replica id, or nil.
func (t *teardown) keptBy(id string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.kept[id]
}

func (t *teardown) markStopped(name string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stopped == nil {
		t.stopped = make(map[string]bool)
	}
	t.stopped[name] = true
}

func (t *teardown) markRemoved(name string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.removed == nil {
		t.removed = make(map[string]bool)
	}
	t.removed[name] = true
}

// releaseLeft reports whether t removed the replica h is held for without
// running the release of h: the release is a stop event, and t removed the
// replica without stopping it, as happens to a replica that is not starting or
// running. Every other release of a removed replica ran with the stop or
// remove hooks of t, or was skipped along with them when a step before it
// failed or the hooks could not be read. Such a release waits for the next
// down.
func (t *teardown) releaseLeft(h lifecycle.Holder) bool {
	if !h.ReleasedAtStop() {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.removed[h.Owner] && !t.stopped[h.Owner]
}

// teardownStop stops the live replica e for t inside the stop hooks stored on
// it, holding a stop permit of t throughout. A failed stop hook keeps e from the
// removal that follows in a down; a failed stop alone does not, as down removes
// such a replica by force. A wait for the permit that fails counts as a failed
// stop, and e runs no stop hook. forceKilled reports as [Service.stopWithHooks]
// does. It is read off the stop itself, ahead of any removal that would take
// the replica's state with it.
func (s *Service) teardownStop(
	ctx context.Context,
	t *teardown,
	e pmanEntry,
) (forceKilled bool, err error) {
	release, err := t.acquireStop(ctx)
	if err != nil {
		return false, err
	}
	defer release()
	t.markStopped(e.Name)
	hookFailed, forceKilled, err := s.stopReplica(ctx, e, t.force, t.timeout)
	if hookFailed {
		t.mu.Lock()
		if t.kept == nil {
			t.kept = make(map[string]error)
		}
		t.kept[e.ID] = err
		t.mu.Unlock()
	}
	return forceKilled, err
}

// teardownRemove removes the replica e for t, by force should it still run,
// inside the remove hooks stored on it, with t.force. The stop releases of a
// replica t did not stop are left to [Service.releaseStranded].
func (s *Service) teardownRemove(ctx context.Context, t *teardown, e pmanEntry) error {
	removed, err := s.removeWithHooks(ctx, entryDisplayName(e), scaleIndexOf(e),
		pman.RemoveRequest{Targets: []string{e.ID}, Force: true}, true, t.force)
	if removed {
		t.markRemoved(e.Name)
	}
	return err
}
