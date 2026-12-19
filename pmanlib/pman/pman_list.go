package pman

import (
	"context"
	"fmt"

	"github.com/ngicks/pman/pmanlib/pman/healthcheck"
	"github.com/ngicks/pman/pmanlib/pman/pmonctl"
	"github.com/ngicks/pman/pmanlib/pman/store"
)

// ListRequest defines list filtering.
type ListRequest struct {
	AllStates bool
	Labels    map[string]string
}

// List lists the stored commands with their folded state and the health of
// their current run.
func (s *Service) List(ctx context.Context, req ListRequest) ([]store.CommandEntry, error) {
	st, err := s.openStore(ctx, true)
	if err != nil {
		return nil, fmt.Errorf("open store: %w", err)
	}
	if err := pmonctl.CleanStaleEntries(ctx, st, s.cfg); err != nil {
		return nil, fmt.Errorf("clean stale entries: %w", err)
	}

	entries, err := st.ListCommands(req.AllStates, req.Labels)
	if err != nil {
		return nil, fmt.Errorf("list commands: %w", err)
	}
	health, err := st.ListCommandHealth(ctx)
	if err != nil {
		return nil, err
	}
	for i, e := range entries {
		if e.ConfigJSON == nil {
			continue
		}
		entries[i].Health = healthcheck.Current(
			e.ConfigJSON.Healthcheck, e.State, e.StateJSON, health[e.ID])
	}
	return entries, nil
}
