package compose

import (
	"context"
	"fmt"
	"slices"

	"github.com/ngicks/pman/pmanlib/pman"
)

// OpenAttachSession resolves one replica of a compose command to its backing
// pman command ID and opens an attach session against it.
//
// Unlike the project-wide compose operations, attach targets exactly one
// replica: a PTY can only be bound to one terminal. scaleIndex selects the
// replica (1-based); 0 means "the sole replica" and errors when the command is
// scaled to more than one.
//
// The CLI attach path resolves the id and opens the session in separate steps
// (it needs the id for its own hooks), so it does not call this; the bundled
// form is kept for programmatic callers that just want a session for a
// compose replica.
func (s *Service) OpenAttachSession(
	ctx context.Context,
	selection ProjectSelection,
	commandName string,
	scaleIndex int,
) (*pman.Session, error) {
	id, err := s.ResolveCommandID(ctx, selection, commandName, scaleIndex)
	if err != nil {
		return nil, err
	}
	return s.svc.OpenAttachSession(ctx, id)
}

// ResolveCommandID resolves one replica of a compose command to the pman
// command ID backing it within the selected project. scaleIndex selects the
// replica (1-based); 0 means "the sole replica" and errors when the command has
// more than one, prompting the caller to disambiguate. Exported so other
// single-service operations (e.g. `compose attach`) can share the lookup.
func (s *Service) ResolveCommandID(
	ctx context.Context,
	selection ProjectSelection,
	commandName string,
	scaleIndex int,
) (string, error) {
	replicas, err := s.ResolveReplicas(ctx, selection, commandName)
	if err != nil {
		return "", err
	}
	if scaleIndex <= 0 {
		if len(replicas) != 1 {
			return "", fmt.Errorf(
				"compose command %q has %d replicas; select one with a scale index (1..%d)",
				commandName, len(replicas), len(replicas))
		}
		return replicas[0].ID, nil
	}
	if scaleIndex > len(replicas) {
		return "", fmt.Errorf(
			"compose command %q has no replica %d (scale is %d)",
			commandName, scaleIndex, len(replicas))
	}
	return replicas[scaleIndex-1].ID, nil
}

// ResolveReplicas returns the existing replicas of commandName within the
// selected project, ordered by 1-based scale index (index 1 first). It errors
// when the command is unknown or has no created replicas.
func (s *Service) ResolveReplicas(
	ctx context.Context,
	selection ProjectSelection,
	commandName string,
) ([]pmanEntry, error) {
	entries, err := s.svc.List(ctx, pman.ListRequest{
		AllStates: true,
		Labels:    projectLabels(selection.WorkDir, selection.Project),
	})
	if err != nil {
		return nil, fmt.Errorf("list project commands: %w", err)
	}

	targets, err := resolveTargets(TargetsOf(commandName), storedReplicas(selection.Spec, entries))
	if err != nil {
		return nil, err
	}

	matched := targets.filter(entries)
	if len(matched) == 0 {
		return nil, fmt.Errorf(
			"compose command %q not found in project (has it been created?)", commandName)
	}
	slices.SortFunc(matched, func(a, b pmanEntry) int {
		return scaleIndexOf(a) - scaleIndexOf(b)
	})
	return matched, nil
}
