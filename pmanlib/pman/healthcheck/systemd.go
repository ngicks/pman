package healthcheck

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"time"

	"github.com/ngicks/pman/common/model"
)

// CommandRunner runs argv to its end and returns its combined output. A
// non-zero exit is an error.
type CommandRunner func(ctx context.Context, argv []string) ([]byte, error)

// SystemdOption configures [NewSystemd].
type SystemdOption struct {
	// User talks to the user's service manager (systemctl --user) instead of
	// the system's.
	User bool
	// Run runs systemctl and systemd-run. Nil runs them with os/exec.
	Run CommandRunner
}

// Systemd is the Scheduler that keeps each timer as a pair of transient
// systemd units, the .timer and the .service [UnitName] names, created with
// systemd-run.
type Systemd struct {
	user bool
	run  CommandRunner
}

// NewSystemd returns the systemd driver.
func NewSystemd(opt SystemdOption) *Systemd {
	run := opt.Run
	if run == nil {
		run = execRunner
	}
	return &Systemd{user: opt.User, run: run}
}

// phases are the phases a command may have units for.
var phases = []model.HealthPhase{
	model.HealthPhaseStartup,
	model.HealthPhaseStart,
	model.HealthPhaseRegular,
}

// UnitName returns the name, without suffix, of the timer and service units of
// command id for phase: pman-healthcheck-<id> for the regular phase, with
// -startup or -start appended for the other two.
func UnitName(commandId string, phase model.HealthPhase) string {
	name := "pman-healthcheck-" + commandId
	if phase == model.HealthPhaseRegular {
		return name
	}
	return name + "-" + string(phase)
}

// Schedule creates the timer of timer.CommandId for timer.Phase unless it is
// active already, then stops the units of the other phases.
//
// A command's healthcheck does not change while it exists, since a changed
// config is a new command, so an active timer already runs the right argv at
// the right interval.
//
// A timer that cannot be created leaves the other phases alone, so the command
// is still probed at the interval of the phase it had.
func (s *Systemd) Schedule(ctx context.Context, timer Timer) error {
	const op = "healthcheck: schedule"
	if len(timer.Argv) == 0 {
		return errors.New("healthcheck: schedule: empty argv")
	}
	if timer.Interval <= 0 {
		return fmt.Errorf("healthcheck: schedule: interval must be positive: %s", timer.Interval)
	}
	if !model.IsHealthPhase(string(timer.Phase)) {
		return fmt.Errorf("healthcheck: schedule: unknown phase %q", timer.Phase)
	}
	unit := UnitName(timer.CommandId, timer.Phase)
	if _, err := s.run(ctx, s.systemctl("is-active", "--quiet", unit+".timer")); err != nil {
		if err := s.create(ctx, op, unit, timer); err != nil {
			return err
		}
	}
	var others []string
	for _, phase := range phases {
		if phase != timer.Phase {
			others = append(others, UnitName(timer.CommandId, phase))
		}
	}
	return s.stop(ctx, op, others)
}

func (s *Systemd) create(ctx context.Context, op, unit string, timer Timer) error {
	// A transient unit that failed stays loaded under its name, and
	// systemd-run refuses to create a unit whose name is taken.
	_, _ = s.run(ctx, s.systemctl("reset-failed", unit+".timer", unit+".service"))

	interval := strconv.FormatInt(timer.Interval.Milliseconds(), 10) + "ms"
	argv := []string{"systemd-run"}
	if s.user {
		argv = append(argv, "--user")
	}
	argv = append(argv,
		"--unit="+unit,
		"--on-active="+interval,
		"--on-unit-inactive="+interval,
		"--timer-property=AccuracySec=1s",
		// An on-failure restart run by the service spawns the new monitor from
		// inside the service's cgroup. The default KillMode=control-group would
		// kill that monitor along with its command once the service ends or is
		// stopped.
		"--property=KillMode=process",
		// The default limit of 5 starts in 10 seconds refuses the runs of a timer
		// with an interval of a second or two.
		"--property=StartLimitIntervalSec=0",
		"--quiet",
	)
	for _, kv := range timer.Env {
		argv = append(argv, "--setenv="+kv)
	}
	argv = append(argv, "--")
	argv = append(argv, timer.Argv...)
	if out, err := s.run(ctx, argv); err != nil {
		return commandError(op, err, out)
	}
	return nil
}

// Unschedule stops the timers of commandId and the services they start, which
// ends a probe in progress. A unit that is not loaded is no error. A probe in
// progress ends shortly after Unschedule returns, not before.
func (s *Systemd) Unschedule(ctx context.Context, commandId string) error {
	units := make([]string, len(phases))
	for i, phase := range phases {
		units[i] = UnitName(commandId, phase)
	}
	return s.stop(ctx, "healthcheck: unschedule", units)
}

// stop stops the timer and the service of each of units and forgets their
// failures.
//
// The timer stop waits for its job, so a Schedule right after stop finds the
// timer inactive and creates it again. The service stop is only queued: a
// healthcheck run removes its own timer from inside the service, and a blocking
// stop of that service would wait for the very process that asks for it. The
// services come after every timer because stopping the caller's own service
// ends the caller.
func (s *Systemd) stop(ctx context.Context, op string, units []string) error {
	for _, unit := range units {
		out, err := s.run(ctx, s.systemctl("stop", unit+".timer"))
		if err != nil && !notLoaded(out) {
			return commandError(op, err, out)
		}
	}
	reset := []string{"reset-failed"}
	for _, unit := range units {
		out, err := s.run(ctx, s.systemctl("stop", "--no-block", unit+".service"))
		if err != nil && !notLoaded(out) {
			if ctx.Err() != nil {
				// The SIGTERM of the caller's own service cancels ctx, which
				// kills a systemctl call still in flight. The timers are
				// gone, so nothing is left to report.
				return nil
			}
			return commandError(op, err, out)
		}
		reset = append(reset, unit+".timer", unit+".service")
	}
	_, _ = s.run(ctx, s.systemctl(reset...))
	return nil
}

func notLoaded(out []byte) bool {
	return bytes.Contains(out, []byte("not loaded"))
}

// commandError describes a failed systemctl or systemd-run call. It leaves out
// the command id: callers add it, and errors that differ only in the id read
// as one cause.
func commandError(op string, err error, out []byte) error {
	if out = bytes.TrimSpace(out); len(out) > 0 {
		return fmt.Errorf("%s: %w: %s", op, err, out)
	}
	return fmt.Errorf("%s: %w", op, err)
}

func (s *Systemd) systemctl(args ...string) []string {
	argv := []string{"systemctl"}
	if s.user {
		argv = append(argv, "--user")
	}
	return append(argv, args...)
}

// execTimeout bounds one systemctl or systemd-run call, which never takes
// long unless the service manager hangs.
const execTimeout = 30 * time.Second

func execRunner(ctx context.Context, argv []string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, execTimeout)
	defer cancel()
	return exec.CommandContext(ctx, argv[0], argv[1:]...).CombinedOutput()
}
