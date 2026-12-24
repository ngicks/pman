// Package healthcheck runs the healthchecks of commands: the timers that fire
// them, the probe, and the health status a probe result leads to.
//
// A probe never runs inside the monitor. A [Scheduler] fires a command line
// (pman's `healthcheck run`) every interval, and that process probes the
// command and records the result in the store.
package healthcheck

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/ngicks/pman/common/config"
	"github.com/ngicks/pman/common/model"
)

// Scheduler keeps a timer per command that runs an argv every interval.
//
// Schedule makes the timer of timer.Phase the one timer of the command: it
// creates that timer unless the command has it, and removes the timers of the
// other phases. It removes them last, because the caller may be a run of one of
// them, and the removal then ends the caller. Unschedule removes the timers of
// every phase. Both are idempotent.
type Scheduler interface {
	Schedule(ctx context.Context, timer Timer) error
	Unschedule(ctx context.Context, commandId string) error
}

// Timer is a timer a [Scheduler] keeps.
type Timer struct {
	CommandId string
	// Phase tells the timers of one command apart.
	Phase model.HealthPhase
	// Interval is the time between two runs of Argv. The first run comes one
	// interval after the timer is scheduled.
	Interval time.Duration
	// Argv is the whole command line the timer runs, the executable included.
	Argv []string
	// Env is the environment, as KEY=VALUE entries, Argv runs with. A driver
	// whose runs do not inherit the environment of the process that
	// schedules the timer passes these on.
	Env []string
}

// NewScheduler returns the driver kind names. The systemd driver talks to the
// user's service manager, or to the system's when the process runs as root.
func NewScheduler(kind config.HealthcheckScheduler) (Scheduler, error) {
	switch kind {
	case config.HealthcheckSchedulerSystemd:
		return NewSystemd(SystemdOption{User: os.Getuid() != 0}), nil
	case config.HealthcheckSchedulerNone, "":
		return None{}, nil
	}
	return nil, fmt.Errorf("healthcheck: unknown scheduler %q", kind)
}

// None is the Scheduler that keeps no timer. A command is probed only when
// something runs its healthcheck explicitly.
type None struct{}

func (None) Schedule(context.Context, Timer) error    { return nil }
func (None) Unschedule(context.Context, string) error { return nil }
