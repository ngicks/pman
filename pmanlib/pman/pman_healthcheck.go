package pman

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/ngicks/pman/common/config"
	"github.com/ngicks/pman/common/model"
	"github.com/ngicks/pman/pmanlib/pman/healthcheck"
	"github.com/ngicks/pman/pmanlib/pman/store"
)

// ErrNoHealthcheck reports a command that has no healthcheck.
var ErrNoHealthcheck = errors.New("command has no healthcheck")

// ErrNotRunning reports a healthcheck run of a command that is not running.
var ErrNotRunning = errors.New("command is not running")

// Event attrs of [model.EventTypeHealthStatus].
const (
	EventAttrHealthStatus  = "health_status"
	EventAttrFailingStreak = "failing_streak"
)

// HealthcheckRunResult is the outcome of [Service.HealthcheckRun].
type HealthcheckRunResult struct {
	Id string
	// Status is the command's health once the probe is recorded.
	Status        model.HealthStatus
	FailingStreak int
	// Passed reports that the probe exited 0 within its timeout.
	Passed bool
	// ExitCode is the probe's exit code, or -1 when it did not exit on its own.
	ExitCode int
	// Output is the probe's combined output, cut at [model.HealthOutputLimit]
	// bytes.
	Output   string
	TimedOut bool
	// Recorded reports that the probe went into the command's health. A probe
	// that outlived the run it probed is not recorded.
	Recorded bool
	// Action is the on-failure action this run carried out, or empty when it
	// carried out none. A run whose command was stopped or restarted while it
	// probed carries out none.
	Action model.HealthOnFailure
}

// HealthcheckRun probes command idOrName once, records the result in the
// command's health, and carries out the command's on-failure action when the
// result is unhealthy.
//
// A command without a healthcheck fails with [ErrNoHealthcheck]. A command
// that is not running fails with [ErrNotRunning], and a command that is gone
// with [store.ErrCommandNotFound]; both also unschedule the command's timer,
// which a timer that outlived its run needs. A starting command keeps its
// timer.
//
// A failed on-failure action returns the result along with the error.
func (s *Service) HealthcheckRun(
	ctx context.Context,
	idOrName string,
) (HealthcheckRunResult, error) {
	st, err := s.openStore(ctx, true)
	if err != nil {
		return HealthcheckRunResult{}, fmt.Errorf("open store: %w", err)
	}
	id, name, cfg, err := st.GetCommandConfig(idOrName)
	if errors.Is(err, store.ErrCommandNotFound) {
		// The timer names the command by its exact id.
		s.unscheduleHealthcheck(ctx, idOrName)
	}
	if err != nil {
		return HealthcheckRunResult{}, fmt.Errorf("resolve command: %w", err)
	}
	hc := cfg.Healthcheck
	if hc == nil {
		return HealthcheckRunResult{}, fmt.Errorf("%s: %w", idOrName, ErrNoHealthcheck)
	}

	state, _, stateJSON, err := s.commandState(ctx, st, id)
	if miss := lookupMiss(err, idOrName); miss != nil {
		s.unscheduleHealthcheck(ctx, id)
		return HealthcheckRunResult{}, fmt.Errorf("resolve command: %w", miss)
	}
	if err != nil {
		return HealthcheckRunResult{}, fmt.Errorf("get command state: %w", err)
	}
	if state != model.EventTypeRunning {
		// A starting command is on its way to a run the timer is meant for.
		if state != model.EventTypeStarting {
			s.unscheduleHealthcheck(ctx, id)
		}
		return HealthcheckRunResult{}, fmt.Errorf("%s is %s: %w", idOrName, state, ErrNotRunning)
	}
	run := stateJSON

	env := config.WithCommandContextEnv(cfg.Env, s.cfg, id, name, cfg.CommandDir)
	env = config.WithStopCommandEnv(env, s.mainPid(ctx, stateJSON))
	probe, err := healthcheck.RunProbe(ctx, healthcheck.Probe{
		Argv:    hc.Test,
		Dir:     cfg.Dir,
		Env:     env,
		Timeout: time.Duration(hc.Timeout),
	})
	if err != nil {
		return HealthcheckRunResult{}, fmt.Errorf("run probe: %w", err)
	}
	res := HealthcheckRunResult{
		Id:       id,
		Passed:   probe.Passed(),
		ExitCode: probe.ExitCode,
		Output:   probe.Output,
		TimedOut: probe.TimedOut,
	}

	// The run may have ended while the probe ran, and what the probe saw says
	// nothing about the run after it.
	state, _, stateJSON, err = s.commandState(ctx, st, id)
	if _, removed := commandRemoved(err); removed {
		return res, fmt.Errorf("%s: %w", idOrName, ErrNotRunning)
	}
	if err != nil {
		return res, fmt.Errorf("get command state: %w", err)
	}
	if state != model.EventTypeRunning {
		return res, fmt.Errorf("%s is %s: %w", idOrName, state, ErrNotRunning)
	}
	if !model.NewHealthState(run).BelongsTo(stateJSON) {
		res.Status = model.HealthStatusStarting
		return res, nil
	}

	runStart, _ := time.Parse(time.RFC3339, run.StartedAt)
	var transition bool
	_, next, err := st.UpdateCommandHealth(ctx, id,
		func(prev *model.HealthState) (*model.HealthState, error) {
			current := healthcheck.Current(hc, state, run, prev)
			next := healthcheck.Next(*hc, *current, runStart, probe)
			transition = next.Status != current.Status
			return &next, nil
		})
	if err != nil {
		return res, fmt.Errorf("record health: %w", err)
	}
	res.Recorded = true
	res.Status = next.Status
	res.FailingStreak = next.FailingStreak
	if transition {
		s.emitEvent(ctx, model.Event{
			Time: time.Now().UTC(),
			Type: model.EventTypeHealthStatus,
			ID:   id,
			Name: name,
			Attrs: map[string]string{
				EventAttrHealthStatus:  string(next.Status),
				EventAttrFailingStreak: strconv.Itoa(next.FailingStreak),
			},
		})
	}

	if next.Status != model.HealthStatusUnhealthy || hc.OnFailure == model.HealthOnFailureNone {
		return res, nil
	}
	acted, err := s.healthcheckAction(ctx, st, id, next, hc.OnFailure)
	if acted {
		res.Action = hc.OnFailure
	}
	if err != nil {
		return res, fmt.Errorf("on failure %s: %w", hc.OnFailure, err)
	}
	return res, nil
}

// healthcheckAction carries out action on command id, whose health turned
// unhealthy. It reports whether it carried the action out.
//
// Every probe that leaves the command unhealthy acts again, as podman does.
// The action targets the run health belongs to, and only while that run is
// still the current one: a stop or a restart since the probe started, by the
// user or by another healthcheck run, has replaced the unhealthy run, and an
// action would hit the run that replaced it.
//
// HealthcheckRun runs inside the timer's own unit when a timer fires it, and
// unscheduling stops that unit. A kill or a stop unschedules only once the
// command is down, as the last step. A restart keeps the timer, which the
// start of the restart finds active.
func (s *Service) healthcheckAction(
	ctx context.Context,
	st *store.Store,
	id string,
	health *model.HealthState,
	action model.HealthOnFailure,
) (bool, error) {
	state, _, run, err := s.commandState(ctx, st, id)
	if _, removed := commandRemoved(err); removed {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("get command state: %w", err)
	}
	if state != model.EventTypeRunning || !health.BelongsTo(run) {
		return false, nil
	}

	switch action {
	case model.HealthOnFailureKill:
		_, err = s.stop(ctx, st, id, "SIGKILL", nil)
	case model.HealthOnFailureStop:
		_, _, err = s.stopWithHooks(ctx, st, id, "", nil, LifecycleOption{})
	case model.HealthOnFailureRestart:
		_, _, err = s.restart(ctx, st, id, RestartRequest{})
		return true, err
	default:
		return false, fmt.Errorf("unknown action %q", action)
	}
	if err != nil {
		return true, err
	}
	s.unscheduleHealthcheck(ctx, id)
	return true, nil
}

// mainPidWait bounds the status call that asks the monitor for the pid of the
// command's process. A probe without it only misses PMAN_MAIN_PID.
const mainPidWait = 2 * time.Second

// mainPid returns the pid of the process of the run state describes, or 0 when
// the monitor does not tell.
func (s *Service) mainPid(ctx context.Context, state *model.CommandState) int {
	ctx, cancel := context.WithTimeout(ctx, mainPidWait)
	defer cancel()
	client, err := s.connectMonitor(ctx, state)
	if err != nil {
		return 0
	}
	defer client.Close()
	resp, err := client.Status(ctx)
	if err != nil {
		return 0
	}
	return int(resp.Pid)
}

// commandHealth returns the health of the current run of id. It is nil for a
// command without a healthcheck or that is not running.
func commandHealth(
	ctx context.Context,
	st *store.Store,
	id string,
	cfg *model.CommandConfig,
	state model.EventType,
	stateJSON *model.CommandState,
) (*model.HealthState, error) {
	if cfg.Healthcheck == nil || state != model.EventTypeRunning {
		return nil, nil
	}
	stored, err := st.GetCommandHealth(ctx, id)
	if err != nil {
		return nil, err
	}
	return healthcheck.Current(cfg.Healthcheck, state, stateJSON, stored), nil
}
