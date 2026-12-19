package healthcheck_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"gotest.tools/v3/assert"

	"github.com/ngicks/pman/common/config"
	"github.com/ngicks/pman/pmanlib/pman/healthcheck"
)

// fakeSystemd records every command line and answers each through reply.
type fakeSystemd struct {
	calls [][]string
	reply func(argv []string) ([]byte, error)
}

func (f *fakeSystemd) run(_ context.Context, argv []string) ([]byte, error) {
	f.calls = append(f.calls, slices.Clone(argv))
	if f.reply == nil {
		return nil, nil
	}
	return f.reply(argv)
}

var errExit = errors.New("exit status 1")

// inactiveTimer answers is-active with "inactive" and everything else with
// success.
func inactiveTimer(argv []string) ([]byte, error) {
	if slices.Contains(argv, "is-active") {
		return nil, errExit
	}
	return nil, nil
}

func TestSystemdSchedule(t *testing.T) {
	for _, tc := range []struct {
		name   string
		user   bool
		prefix []string
	}{
		{name: "user", user: true, prefix: []string{"--user"}},
		{name: "system", user: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeSystemd{reply: inactiveTimer}
			s := healthcheck.NewSystemd(healthcheck.SystemdOption{User: tc.user, Run: f.run})

			err := s.Schedule(t.Context(), healthcheck.Timer{
				CommandId: "abc",
				Interval:  90 * time.Second,
				Argv:      []string{"/usr/bin/pman", "healthcheck", "run", "abc"},
				Env:       []string{"PATH=/usr/bin:/bin", "PMAN_CONF=/etc/pman/a b.json"},
			})

			assert.NilError(t, err)
			with := func(cmd string, args ...string) []string {
				return slices.Concat([]string{cmd}, tc.prefix, args)
			}
			assert.DeepEqual(t, f.calls, [][]string{
				with("systemctl", "is-active", "--quiet", "pman-healthcheck-abc.timer"),
				with("systemctl", "reset-failed",
					"pman-healthcheck-abc.timer", "pman-healthcheck-abc.service"),
				with("systemd-run",
					"--unit=pman-healthcheck-abc",
					"--on-active=90000ms",
					"--on-unit-inactive=90000ms",
					"--timer-property=AccuracySec=1s",
					"--property=KillMode=process",
					"--quiet",
					"--setenv=PATH=/usr/bin:/bin",
					"--setenv=PMAN_CONF=/etc/pman/a b.json",
					"--",
					"/usr/bin/pman", "healthcheck", "run", "abc",
				),
			})
		})
	}
}

func TestSystemdScheduleKeepsAnActiveTimer(t *testing.T) {
	f := &fakeSystemd{}
	s := healthcheck.NewSystemd(healthcheck.SystemdOption{User: true, Run: f.run})

	err := s.Schedule(t.Context(), healthcheck.Timer{
		CommandId: "abc", Interval: time.Second, Argv: []string{"pman"},
	})

	assert.NilError(t, err)
	assert.DeepEqual(t, f.calls, [][]string{
		{"systemctl", "--user", "is-active", "--quiet", "pman-healthcheck-abc.timer"},
	})
}

func TestSystemdScheduleFailure(t *testing.T) {
	f := &fakeSystemd{reply: func(argv []string) ([]byte, error) {
		if argv[0] == "systemd-run" {
			return []byte("Failed to connect to bus\n"), errExit
		}
		return inactiveTimer(argv)
	}}
	s := healthcheck.NewSystemd(healthcheck.SystemdOption{Run: f.run})

	err := s.Schedule(t.Context(), healthcheck.Timer{
		CommandId: "abc", Interval: time.Second, Argv: []string{"pman"},
	})

	assert.Error(t, err, "healthcheck: schedule: exit status 1: Failed to connect to bus")
}

func TestSystemdScheduleFailureWithoutOutput(t *testing.T) {
	f := &fakeSystemd{reply: func(argv []string) ([]byte, error) {
		if argv[0] == "systemd-run" {
			return []byte(" \n"), errExit
		}
		return inactiveTimer(argv)
	}}
	s := healthcheck.NewSystemd(healthcheck.SystemdOption{Run: f.run})

	err := s.Schedule(t.Context(), healthcheck.Timer{
		CommandId: "abc", Interval: time.Second, Argv: []string{"pman"},
	})

	assert.Error(t, err, "healthcheck: schedule: exit status 1")
}

func TestSystemdScheduleRejectsBadTimer(t *testing.T) {
	s := healthcheck.NewSystemd(healthcheck.SystemdOption{Run: (&fakeSystemd{}).run})
	err := s.Schedule(t.Context(), healthcheck.Timer{CommandId: "abc", Interval: time.Second})
	assert.ErrorContains(t, err, "empty argv")
	err = s.Schedule(t.Context(), healthcheck.Timer{CommandId: "abc", Argv: []string{"pman"}})
	assert.ErrorContains(t, err, "interval must be positive")
}

func TestSystemdUnschedule(t *testing.T) {
	f := &fakeSystemd{}
	s := healthcheck.NewSystemd(healthcheck.SystemdOption{User: true, Run: f.run})

	assert.NilError(t, s.Unschedule(t.Context(), "abc"))

	assert.DeepEqual(t, f.calls, [][]string{
		{"systemctl", "--user", "stop", "pman-healthcheck-abc.timer"},
		{"systemctl", "--user", "stop", "--no-block", "pman-healthcheck-abc.service"},
		{"systemctl", "--user", "reset-failed",
			"pman-healthcheck-abc.timer", "pman-healthcheck-abc.service"},
	})
}

func TestSystemdUnscheduleToleratesUnloadedUnits(t *testing.T) {
	f := &fakeSystemd{reply: func(argv []string) ([]byte, error) {
		if slices.Contains(argv, "stop") {
			unit := argv[len(argv)-1]
			return []byte("Failed to stop " + unit + ": Unit " + unit + " not loaded.\n"),
				errExit
		}
		return nil, errExit
	}}
	s := healthcheck.NewSystemd(healthcheck.SystemdOption{Run: f.run})

	assert.NilError(t, s.Unschedule(t.Context(), "abc"))
	assert.Equal(t, len(f.calls), 3)
}

func TestSystemdUnscheduleFailure(t *testing.T) {
	f := &fakeSystemd{reply: func([]string) ([]byte, error) {
		return []byte("Access denied\n"), errExit
	}}
	s := healthcheck.NewSystemd(healthcheck.SystemdOption{Run: f.run})

	err := s.Unschedule(t.Context(), "abc")

	assert.Error(t, err, "healthcheck: unschedule: exit status 1: Access denied")
}

func TestNewScheduler(t *testing.T) {
	s, err := healthcheck.NewScheduler(config.HealthcheckSchedulerNone)
	assert.NilError(t, err)
	assert.Equal(t, s, healthcheck.Scheduler(healthcheck.None{}))

	s, err = healthcheck.NewScheduler(config.HealthcheckSchedulerSystemd)
	assert.NilError(t, err)
	_, ok := s.(*healthcheck.Systemd)
	assert.Assert(t, ok)

	_, err = healthcheck.NewScheduler("cron")
	assert.Assert(t, err != nil && strings.Contains(err.Error(), `"cron"`))
}
