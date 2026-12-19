package healthcheck

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"time"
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
// systemd units, pman-healthcheck-<id>.timer and the .service it starts,
// created with systemd-run.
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

// UnitName returns the name, without suffix, of the timer and service units of
// command id.
func UnitName(commandId string) string {
	return "pman-healthcheck-" + commandId
}

// Schedule creates the timer of timer.CommandId unless it is active already.
//
// A command's healthcheck does not change while it exists, since a changed
// config is a new command, so an active timer already runs the right argv at
// the right interval.
func (s *Systemd) Schedule(ctx context.Context, timer Timer) error {
	if len(timer.Argv) == 0 {
		return errors.New("healthcheck: schedule: empty argv")
	}
	if timer.Interval <= 0 {
		return fmt.Errorf("healthcheck: schedule: interval must be positive: %s", timer.Interval)
	}
	unit := UnitName(timer.CommandId)
	if _, err := s.run(ctx, s.systemctl("is-active", "--quiet", unit+".timer")); err == nil {
		return nil
	}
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
		"--quiet",
	)
	for _, kv := range timer.Env {
		argv = append(argv, "--setenv="+kv)
	}
	argv = append(argv, "--")
	argv = append(argv, timer.Argv...)
	if out, err := s.run(ctx, argv); err != nil {
		return commandError("healthcheck: schedule", err, out)
	}
	return nil
}

// Unschedule stops the timer of commandId and the service it starts, which
// ends a probe in progress. A unit that is not loaded is no error.
//
// The timer stop waits for its job, so a Schedule right after Unschedule finds
// the timer inactive and creates it again. The service stop is only queued: a
// healthcheck run unschedules its own timer from inside the service, and a
// blocking stop of that service would wait for the very process that asks for
// it. A probe in progress therefore ends shortly after Unschedule returns, not
// before.
func (s *Systemd) Unschedule(ctx context.Context, commandId string) error {
	unit := UnitName(commandId)
	for _, args := range [][]string{
		{"stop", unit + ".timer"},
		{"stop", "--no-block", unit + ".service"},
	} {
		out, err := s.run(ctx, s.systemctl(args...))
		if err != nil && !bytes.Contains(out, []byte("not loaded")) {
			return commandError("healthcheck: unschedule", err, out)
		}
	}
	_, _ = s.run(ctx, s.systemctl("reset-failed", unit+".timer", unit+".service"))
	return nil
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
