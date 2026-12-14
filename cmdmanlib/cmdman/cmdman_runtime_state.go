package cmdman

import (
	"context"
	"time"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman/monitor"
	"github.com/ngicks/cmdman/cmdmanlib/cmdman/store"
	"github.com/ngicks/cmdman/common/model"
	"golang.org/x/sync/errgroup"
)

// Reported status values as they are spelled on the CLI and in --format
// templates. The wire form is an enum; these are its rendering.
const (
	ReportedStatusWorking = "working"
	ReportedStatusWaiting = "waiting"
	ReportedStatusDone    = "done"
)

// RuntimeState is the state a monitor holds for the run it is supervising: what
// the command said about itself through its output or through the status RPCs.
// It is never persisted - a command with no live monitor simply has none.
//
// CLI-output type; see InspectOutput for why it carries no json name tags.
type RuntimeState struct {
	Title      string
	Status     string `json:",omitzero"` // working, waiting, done, or empty
	Detail     string `json:",omitzero"`
	BellUnread bool
	// Cwd is the command's reported working directory as an absolute path,
	// parsed from its OSC 7 report or seeded from the configured dir; empty
	// when the monitor could not make a path of it.
	Cwd string `json:",omitzero"`
}

// RuntimeStatesOption tunes the fan-out of RuntimeStates. The zero value uses
// the defaults.
type RuntimeStatesOption struct {
	// Parallelism bounds concurrent dials. <= 0 uses defaultRuntimeStateDials.
	Parallelism int
	// Timeout bounds a single dial+call. <= 0 uses defaultRuntimeStateTimeout.
	Timeout time.Duration
}

const (
	defaultRuntimeStateDials   = 8
	defaultRuntimeStateTimeout = 300 * time.Millisecond
)

// RuntimeStatesBudget caps what a whole runtime-state fan-out may add to a
// listing. RuntimeStates does not apply it itself — its own timeout is per
// dial, which alone would let a long list of dead sockets add a batch of it per
// group of workers — so every caller that lists at a glance (`ls`, compose `ps`
// and `status`, the TUI refresh) hands it a context deadlined by this. A
// command whose monitor did not answer in time costs its own columns, not the
// listing's responsiveness.
const RuntimeStatesBudget = time.Second

// RuntimeStates dials the monitors of the given commands concurrently and
// returns their runtime state keyed by command ID.
//
// Every failure is an absent entry, never an error: listing commands is a
// read-only glance, and a monitor that died between the store read and the dial
// must cost the caller an empty column, not the whole listing. The per-dial
// timeout keeps one wedged monitor from holding up the rest.
func (s *Service) RuntimeStates(
	ctx context.Context,
	entries []store.CommandEntry,
	opt RuntimeStatesOption,
) map[string]RuntimeState {
	parallelism := opt.Parallelism
	if parallelism <= 0 {
		parallelism = defaultRuntimeStateDials
	}
	timeout := opt.Timeout
	if timeout <= 0 {
		timeout = defaultRuntimeStateTimeout
	}

	// Indexed results instead of a shared map: the workers never meet.
	found := make([]*RuntimeState, len(entries))
	eg, _ := errgroup.WithContext(ctx)
	eg.SetLimit(parallelism)
	for i, entry := range entries {
		if entry.StateJSON == nil || entry.StateJSON.SocketPath == "" {
			continue
		}
		state := entry.StateJSON
		eg.Go(func() error {
			found[i] = s.runtimeState(ctx, state, timeout)
			return nil
		})
	}
	_ = eg.Wait()

	out := make(map[string]RuntimeState, len(entries))
	for i, rs := range found {
		if rs != nil {
			out[entries[i].ID] = *rs
		}
	}
	return out
}

func (s *Service) runtimeState(
	ctx context.Context,
	state *model.CommandState,
	timeout time.Duration,
) *RuntimeState {
	// A per-dial budget, not a shared one: a slow monitor early in the list
	// must not eat the time left for the ones behind it.
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	client, err := s.connectMonitor(ctx, state)
	if err != nil {
		return nil
	}
	defer client.Close()

	resp, err := client.Status(ctx)
	if err != nil {
		return nil
	}
	rs := runtimeStateFromMonitor(resp.Runtime)
	return &rs
}

func runtimeStateFromMonitor(state monitor.RuntimeState) RuntimeState {
	return RuntimeState{
		Title:      state.Title,
		Status:     state.ReportedStatus,
		Detail:     state.Detail,
		BellUnread: state.BellUnread,
		Cwd:        state.Cwd,
	}
}
