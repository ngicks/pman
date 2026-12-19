package pman

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/ngicks/go-common/contextkey"

	"github.com/ngicks/pman/common/model"
	"github.com/ngicks/pman/pmanlib/pman/healthcheck"
	"github.com/ngicks/pman/pmanlib/pman/store"
)

// HealthcheckTimerFailure describes a healthcheck timer a start could not
// schedule. The start still succeeds; the command is probed only when its
// healthcheck is run explicitly.
type HealthcheckTimerFailure struct {
	CommandId string
	Err       error
}

// String describes the failure in one line.
func (f HealthcheckTimerFailure) String() string {
	return fmt.Sprintf("the healthcheck timer of %s was not scheduled: %v", f.CommandId, f.Err)
}

// WithHealthcheckScheduler makes s keep the healthcheck timers of its commands
// with sch. A Service without one keeps no timer.
func WithHealthcheckScheduler(sch healthcheck.Scheduler) ServiceOption {
	return func(s *Service) { s.healthcheckScheduler = sch }
}

// WithHealthcheckTimerFailureHandler installs h to receive every
// [HealthcheckTimerFailure] a start observes. A Service with no handler only
// logs the failure.
func WithHealthcheckTimerFailureHandler(
	h func(ctx context.Context, f HealthcheckTimerFailure),
) ServiceOption {
	return func(s *Service) { s.healthcheckTimerFailureHandler = h }
}

func (s *Service) scheduler() healthcheck.Scheduler {
	if s.healthcheckScheduler == nil {
		return healthcheck.None{}
	}
	return s.healthcheckScheduler
}

// keepsTimers reports whether s has a scheduler that keeps timers. Without one
// a start has no timer to schedule, so a missing argv builder is no failure.
func (s *Service) keepsTimers() bool {
	switch s.healthcheckScheduler.(type) {
	case nil, healthcheck.None, *healthcheck.None:
		return false
	}
	return true
}

// scheduleHealthcheck schedules the healthcheck timer of id once a start has
// made the command run. A command without a healthcheck, with its timer
// disabled, or that is no longer running gets none. A timer that cannot be
// scheduled never fails the start: it is logged and handed to the handler of
// [WithHealthcheckTimerFailureHandler].
func (s *Service) scheduleHealthcheck(
	ctx context.Context,
	st *store.Store,
	id string,
	cfg *model.CommandConfig,
) {
	hc := cfg.Healthcheck
	if hc == nil || hc.NoTimer || !s.keepsTimers() {
		return
	}
	if state, _, _, err := s.commandState(ctx, st, id); err != nil ||
		state != model.EventTypeRunning {
		return
	}
	argv, err := s.cfg.HealthcheckArgv(id)
	if err == nil {
		err = s.scheduler().Schedule(ctx, healthcheck.Timer{
			CommandId: id,
			Interval:  time.Duration(hc.Interval),
			Argv:      argv,
			Env:       timerEnv(s.cfg.DefaultEnvironment),
		})
	}
	if err == nil {
		return
	}
	failure := HealthcheckTimerFailure{CommandId: id, Err: err}
	contextkey.ValueSlogLoggerDefault(ctx).WarnContext(ctx, "healthcheck timer",
		slog.String("detail", failure.String()))
	if s.healthcheckTimerFailureHandler != nil {
		s.healthcheckTimerFailureHandler(ctx, failure)
	}
}

// timerEnv returns the entries of env a healthcheck run needs to act as this
// process would: PATH to find the pmon binary, HOME and XDG_* for the default
// config, data and runtime locations and the service manager's bus, and
// PMAN_* for the settings the environment layer of the config holds,
// $PMAN_CONF included. A timer's run does not inherit the rest.
func timerEnv(env []string) []string {
	var out []string
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		if key == "PATH" || key == "HOME" ||
			strings.HasPrefix(key, "XDG_") || strings.HasPrefix(key, "PMAN_") {
			out = append(out, kv)
		}
	}
	return out
}

// unscheduleHealthcheck removes the healthcheck timer of id. A failure is only
// logged: a timer left behind finds the command not running at its next run
// and unschedules itself then.
func (s *Service) unscheduleHealthcheck(ctx context.Context, id string) {
	if err := s.scheduler().Unschedule(ctx, id); err != nil {
		contextkey.ValueSlogLoggerDefault(ctx).WarnContext(ctx, "healthcheck timer",
			slog.String("id", id), slog.String("error", err.Error()))
	}
}
