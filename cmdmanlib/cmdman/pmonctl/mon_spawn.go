package pmonctl

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman/store"
	"github.com/ngicks/cmdman/common/config"
	"github.com/ngicks/cmdman/common/model"
)

// This file holds the platform-independent parts of monitor spawning.
// SpawnMonitor lives in mon_spawn_<os>.go so a Windows implementation can be
// added as a sibling file with no change to this one.

// StateMark is a command's state record as read right before a monitor is
// spawned for it. [WaitForState] tells the spawned run apart from it.
type StateMark struct {
	State model.EventType
	// MonitorPID is the PID of the monitor that last wrote the record, or 0.
	MonitorPID int
}

// WaitForState polls the command's state, folding the monitor's state files
// into the store at each poll, until the command reaches the desired state or
// the timeout is reached. Returns the final state observed.
//
// since is the record before the spawn. The state has progressed once it
// differs from since, or once a monitor other than since's has written it,
// which a new monitor does with its first write. A leftover EventTypeFailed or
// EventTypeExited (e.g. when restarting a previously stopped command) is
// therefore not treated as the end of a new run. Once the state has
// progressed, a transition into EventTypeFailed is reported as an error and a
// transition into EventTypeExited returns that state with no error: a run that
// has already ended can no longer reach the desired state, and polling on
// would only wait out the timeout.
func WaitForState(
	ctx context.Context,
	st *store.Store,
	cfg config.Config,
	id string,
	desiredState model.EventType,
	since StateMark,
	maxAttempts int,
) (model.EventType, error) {
	progressed := false
	for range maxAttempts {
		state, _, stateJSON, err := FoldedCommandState(ctx, st, cfg, id)
		if removed, ok := errors.AsType[*RemovedError](err); ok && removed.Final != nil {
			// The spawned run exited and the fold auto-removed the command.
			return removed.Final.State, nil
		}
		if err != nil {
			return "", err
		}
		if state != since.State || stateJSON.MonitorPID != since.MonitorPID {
			progressed = true
		}
		if state == desiredState {
			return state, nil
		}
		if progressed {
			switch state {
			case model.EventTypeFailed:
				return state, fmt.Errorf("monitor entered failed state")
			case model.EventTypeExited:
				return state, nil
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	state, _, _, _ := st.GetCommandState(id)
	return state, fmt.Errorf("timeout waiting for state %q, last state: %q", desiredState, state)
}
