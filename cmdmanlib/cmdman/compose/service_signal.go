package compose

import (
	"context"
	"fmt"

	"golang.org/x/sync/errgroup"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman"
	"github.com/ngicks/cmdman/common/pkg/hrstr"
	"github.com/ngicks/go-common/contextkey"
)

// SignalOption configures a Signal operation.
type SignalOption struct {
	// Targets optionally narrows the target set to specific compose commands or
	// replicas. Empty targets the whole project. A replica index must name a
	// stored replica.
	Targets []Target
	// Signal is the signal name or number to send (required).
	// Accepted forms: "SIGTERM", "TERM", "15" (numeric).
	Signal string
}

// SignalResult is the aggregated result of a compose signal operation.
type SignalResult struct {
	Outcomes []SignalOutcome
}

// SignalOutcome records the result of signaling a single replica of a compose
// command.
type SignalOutcome struct {
	// Command labels the replica: the bare command name for an unscaled command,
	// "<command>-<index>" for a scaled one.
	Command string
	Err     error
}

// Signal sends a signal to project-labeled commands.
//
// Signal is required; an empty value returns an error before any network call.
// The signal value is parsed once via hrstr.ParseSignal; invalid values are
// rejected up front.
//
// Per resolved-decision 15, an empty project target set exits 0 with a
// structured log event. Per resolved-decision 21, failures are aggregated and
// every command in the set is attempted.
func (s *Service) Signal(
	ctx context.Context,
	selection ProjectSelection,
	opts SignalOption,
) (*SignalResult, error) {
	if opts.Signal == "" {
		return nil, fmt.Errorf("compose signal: --signal is required")
	}

	sig, _, err := hrstr.ParseSignal(opts.Signal)
	if err != nil {
		return nil, fmt.Errorf("compose signal: invalid signal %q: %w", opts.Signal, err)
	}

	entries, err := s.svc.List(ctx, cmdman.ListRequest{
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
	nameOf := replicaNamer(selection.Spec, entries)
	entries = targets.filter(entries)

	if len(entries) == 0 {
		contextkey.ValueSlogLoggerDefault(ctx).Warn("compose signal: no commands found for project",
			"project", selection.Project,
			"workdir", selection.WorkDir,
			"operation", "signal",
		)
		return &SignalResult{}, nil
	}

	outcomes := make([]SignalOutcome, len(entries))
	eg, _ := errgroup.WithContext(ctx)

	for i, entry := range entries {
		id := entry.ID
		name := nameOf(entry)

		eg.Go(func() error {
			err := s.svc.Signal(ctx, id, sig)
			outcomes[i] = SignalOutcome{Command: name}
			if err != nil {
				outcomes[i].Err = fmt.Errorf("signal command %q (%s): %w", name, id, err)
				contextkey.ValueSlogLoggerDefault(ctx).Warn("compose signal: signal failed",
					"project", selection.Project,
					"command", name,
					"id", id,
					"error", err,
				)
			}
			return nil // always nil — aggregate, never short-circuit
		})
	}

	_ = eg.Wait()
	return &SignalResult{Outcomes: outcomes}, nil
}
