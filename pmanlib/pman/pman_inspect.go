package pman

import (
	"context"
	"fmt"

	"github.com/ngicks/pman/common/model"
	"github.com/ngicks/pman/pmanlib/pman/store"
)

// InspectOutput is the merged command definition, state, and history.
//
// This is a CLI-output type: it is rendered as JSON by default and through
// `--format` Go templates, where users reference fields by their Go names
// (.ExitCode, .StateJSON). It therefore carries no json field-name tags, so the
// `{{json .}}` helper and `{{.Field}}` access agree on the same names. The
// nested Config/StateJSON/ExitHistory keep their own tags as documented on
// those types.
type InspectOutput struct {
	ID          string
	Name        string `json:",omitzero"`
	Config      *model.CommandConfig
	State       model.EventType
	ExitCode    *int `json:",omitzero"`
	StateJSON   *model.CommandState
	ExitHistory []store.ExitRecord `json:",omitzero"`
	ConfigPath  string             `json:",omitzero"`
	LiveStatus  *LiveStatusInfo    `json:",omitzero"`
	// Health is the health of the current run. It is nil for a command
	// without a healthcheck or that is not running.
	Health *model.HealthState `json:",omitzero"`
}

// LiveStatusInfo is the live status from the monitor's status call: the
// process facts plus what the command said about itself during this run
// (RuntimeState, nil when the monitor served none).
// CLI-output type; see InspectOutput for why it carries no json name tags.
type LiveStatusInfo struct {
	State        string
	ExitCode     int32
	PID          int32
	RuntimeState *RuntimeState `json:",omitzero"`
}

func (s *Service) Inspect(ctx context.Context, idOrName string) (*InspectOutput, error) {
	st, err := s.openStore(ctx, true)
	if err != nil {
		return nil, fmt.Errorf("open store: %w", err)
	}
	id, name, cfg, err := st.GetCommandConfig(idOrName)
	if err != nil {
		return nil, fmt.Errorf("resolve command: %w", err)
	}
	state, exitCode, stateJSON, err := s.commandState(ctx, st, id)
	if miss := lookupMiss(err, idOrName); miss != nil {
		return nil, fmt.Errorf("resolve command: %w", miss)
	}
	if err != nil {
		return nil, fmt.Errorf("get state: %w", err)
	}
	exitHistory, _ := st.GetExitHistory(id)
	health, err := commandHealth(ctx, st, id, cfg, state, stateJSON)
	if err != nil {
		return nil, fmt.Errorf("get health: %w", err)
	}

	out := &InspectOutput{
		ID:          id,
		Name:        name,
		Config:      cfg,
		State:       state,
		ExitCode:    exitCode,
		StateJSON:   stateJSON,
		ExitHistory: exitHistory,
		ConfigPath:  store.CommandConfigPath(cfg.CommandDir),
		Health:      health,
	}

	if stateJSON.SocketPath != "" {
		if live := s.getLiveStatus(ctx, id); live != nil {
			out.LiveStatus = live
		}
	}
	return out, nil
}

func (s *Service) getLiveStatus(ctx context.Context, id string) *LiveStatusInfo {
	client, _, err := s.connectMonitorByName(ctx, id)
	if err != nil {
		return nil
	}
	defer client.Close()

	resp, err := client.Status(ctx)
	if err != nil {
		return nil
	}
	rs := runtimeStateFromMonitor(resp.Runtime)
	return &LiveStatusInfo{
		State:        resp.State,
		ExitCode:     resp.ExitCode,
		PID:          resp.Pid,
		RuntimeState: &rs,
	}
}
