package compose

import (
	"context"
	"fmt"

	"github.com/ngicks/go-common/contextkey"
	"github.com/ngicks/pman/pmanlib/pman"
)

// StartOption configures a Start operation.
type StartOption struct {
	// Targets optionally narrows the start to a subset of commands or replicas.
	// Empty targets the whole project. When a compose file or stored dependency
	// graph is available, dependencies of the targeted commands are pulled in
	// automatically, every replica of them. A replica index must name a stored
	// replica.
	Targets []Target
}

// StartResult is the aggregated result of a compose start operation.
type StartResult struct {
	Starts []StartOutcome
}

// StartOutcome records the result of starting a single compose command.
type StartOutcome struct {
	// Command is the compose command name.
	Command string
	// Err holds a non-nil error when the start failed.
	Err error
}

// Start starts commands selected by the project selection, honoring
// after.Condition from either a loaded compose file or stored compose labels.
func (s *Service) Start(
	ctx context.Context,
	selection ProjectSelection,
	opts StartOption,
) (*StartResult, error) {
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

	if selection.Spec != nil {
		return s.startWithSpec(ctx, *selection.Spec, targets)
	}
	return s.startWithoutSpec(ctx, selection, entries, targets)
}

func (s *Service) startWithSpec(
	ctx context.Context,
	spec ComposeSpec,
	targets targetSet,
) (*StartResult, error) {
	starts, err := s.reconcileStart(ctx, spec, targets, nil)
	if err != nil {
		return nil, err
	}
	// A start never creates a history row, even holding a compose file: the file
	// it was pointed at is not necessarily the one the running commands came
	// from, so it must not overwrite what the last create recorded.
	s.bumpRecency(ctx, spec.WorkDir, spec.Project)
	return &StartResult{Starts: starts}, nil
}

func (s *Service) startWithoutSpec(
	ctx context.Context,
	selection ProjectSelection,
	entries []pmanEntry,
	targets targetSet,
) (*StartResult, error) {
	if len(entries) == 0 {
		contextkey.ValueSlogLoggerDefault(ctx).Warn("compose start: no commands found for project",
			"project", selection.Project,
			"workdir", selection.WorkDir,
			"operation", "start",
		)
		return &StartResult{}, nil
	}

	spec, ok, err := reconstructProjectFromMeta(selection, entries)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf(
			"compose start: stored dependency graph is ambiguous; pass -f or --project-name",
		)
	}
	starts, err := s.reconcileStart(ctx, spec, targets, nil)
	if err != nil {
		return nil, err
	}
	// A start bypasses Create, so it is the only bring-up path that has to bump
	// recency itself.
	s.bumpRecency(ctx, spec.WorkDir, spec.Project)
	return &StartResult{Starts: starts}, nil
}
