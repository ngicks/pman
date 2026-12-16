package compose

import (
	"context"
	"fmt"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/ngicks/go-common/contextkey"
	"github.com/ngicks/pman/pmanlib/pman"
)

// StopOption configures a Stop operation.
type StopOption struct {
	// Targets optionally narrows the stop to specific compose commands or
	// replicas. Empty targets the whole project. Dependents of a targeted command
	// are stopped too, every replica of them. A replica index must name a stored
	// replica.
	Targets []Target
	// Timeout is how long the stop of each replica waits after the stop signal
	// before it sends SIGKILL. Nil waits each replica's stored stop timeout. A
	// non-positive value fails the stop before any replica is stopped.
	Timeout *time.Duration
}

// StopResult is the aggregated result of a compose stop operation.
type StopResult struct {
	Stops []StopOutcome
}

// StopOutcome records the result of stopping a single compose command.
type StopOutcome struct {
	Command string
	Err     error
	// ForceKilled reports that the stop of at least one replica of Command ran
	// out its grace period and ended the replica with SIGKILL.
	ForceKilled bool
}

// Stop stops project-labeled commands.
//
// When selection carries a Spec (compose file loaded), commands are stopped by
// an up walk of the reconcile graph: dependents are stopped before the
// dependencies they rely on, and independent branches stop concurrently. When
// targets are given, the targeted commands' recursive dependents are pulled in
// so a dependency is never stopped while a command that depends on it is still
// running. A targeted command stops only the replicas its targets select.
//
// When no Spec is loaded, the dependency graph is reconstructed from stored
// compose labels.
//
// Each live replica stops inside the stop hooks stored on it: stop_pre, the
// stop, then stop_post. A stop_pre that fails under on_error fail leaves its
// replica running, and either failing hook fails the command's outcome. At most
// the parallel limit of s ([WithParallelLimit]) of these stops run at once.
//
// An empty resolved target set is not an error: the caller should emit a
// structured-log event and return nil.
//
// Per resolved-decision 21, failures are aggregated; every command is attempted.
func (s *Service) Stop(
	ctx context.Context,
	selection ProjectSelection,
	opts StopOption,
) (*StopResult, error) {
	if err := checkStopTimeout(opts.Timeout); err != nil {
		return nil, err
	}
	entries, err := s.svc.List(ctx, pman.ListRequest{
		AllStates: true,
		Labels:    projectLabels(selection.WorkDir, selection.Project),
	})
	if err != nil {
		return nil, fmt.Errorf("list project commands: %w", err)
	}

	targets, err := resolveTargets(opts.Targets, storedReplicas(selection.Spec, entries))
	if err != nil {
		return nil, err
	}

	if len(entries) == 0 {
		contextkey.ValueSlogLoggerDefault(ctx).Warn("compose stop: no commands found for project",
			"project", selection.Project,
			"workdir", selection.WorkDir,
			"operation", "stop",
		)
		return &StopResult{}, nil
	}

	var stops []StopOutcome
	td := s.newTeardown(false, opts.Timeout)
	if selection.Spec != nil {
		stops, err = s.reconcileStop(ctx, *selection.Spec, targets, td)
		if err != nil {
			return nil, err
		}
	} else {
		spec, ok, err := reconstructProjectFromMeta(selection, entries)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, fmt.Errorf(
				"compose stop: stored dependency graph is ambiguous; pass -f or --project-name",
			)
		}
		stops, err = s.reconcileStop(ctx, spec, targets, td)
		if err != nil {
			return nil, err
		}
	}

	return &StopResult{Stops: stops}, nil
}

// stopAllConcurrent stops all entries concurrently, as far as the stop permits
// of td allow, each inside the stop hooks stored on it as td says, and returns
// outcomes.
func stopAllConcurrent(
	ctx context.Context,
	s *Service,
	entries []pmanEntry,
	project string,
	td *teardown,
) []StopOutcome {
	var (
		mu       sync.Mutex
		outcomes []StopOutcome
	)
	eg, _ := errgroup.WithContext(ctx)

	for _, entry := range entries {
		// Label replicas by scale index so a scaled command shows every replica
		// rather than collapsing them under the bare command name.
		name := entryDisplayName(entry)
		id := entry.ID
		eg.Go(func() error {
			s.report(name, PhaseStopping, nil, nil)
			forceKilled, err := s.teardownStop(ctx, td, entry)
			outcome := StopOutcome{Command: name, ForceKilled: forceKilled}
			if err != nil {
				outcome.Err = fmt.Errorf("stop command %q (%s): %w", name, id, err)
				contextkey.ValueSlogLoggerDefault(ctx).Warn("compose stop: stop failed",
					"project", project,
					"command", name,
					"id", id,
					"error", err,
				)
				s.report(name, PhaseError, outcome.Err, nil)
			} else {
				s.reportStopped(name, nil, forceKilled)
			}
			mu.Lock()
			outcomes = append(outcomes, outcome)
			mu.Unlock()
			return nil
		})
	}
	_ = eg.Wait()
	return outcomes
}

// checkStopTimeout rejects an explicit stop timeout that is not positive. pman
// would refuse each stop with it, but only after the stop_pre hooks of the
// replica had run.
func checkStopTimeout(timeout *time.Duration) error {
	if timeout != nil && *timeout <= 0 {
		return fmt.Errorf("stop timeout must be positive: %s", *timeout)
	}
	return nil
}

// firstStopErr returns the first per-target error carried by stop results, nil
// when every target stopped. pman.Service.Stop reports a per-target failure in
// the result rather than in its own error, so a caller that only checks the
// returned error would read a failed stop as a success.
func firstStopErr(results []pman.StopResult) error {
	for _, r := range results {
		if r.Err != nil {
			return r.Err
		}
	}
	return nil
}
