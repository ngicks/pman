package pman

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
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

// HealthcheckRunRequest defines one run of a command's healthcheck.
type HealthcheckRunRequest struct {
	IdOrName string
	// Phase is the phase of the timer that runs the healthcheck, or empty when
	// no timer does. It does not choose the probe: a timer can lag behind the
	// phase the command is in.
	Phase model.HealthPhase
}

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
	// Output is the probe's combined output, cut at the healthcheck's MaxLogSize
	// bytes.
	Output   string
	TimedOut bool
	// Recorded reports that the probe went into the command's health. A probe
	// that outlived the run it probed is not recorded.
	Recorded bool
	// Action is the action this run carried out, or empty when it carried out
	// none: the on-failure action of an unhealthy command, or the restart of a
	// command whose startup probe ran out of retries. A run whose command was
	// stopped or restarted while it probed carries out none.
	Action model.HealthOnFailure
}

// HealthcheckRun probes a command once, records the result in the command's
// health, and carries out the command's on-failure action when the result is
// unhealthy. The startup probe runs in place of the regular one until it has
// passed; it restarts the command when it runs out of retries.
//
// The last thing a run on behalf of a timer does is to switch the command to
// the timer of the phase it is in by then.
//
// A command without a healthcheck fails with [ErrNoHealthcheck]. A command
// that is not running fails with [ErrNotRunning], and a command that is gone
// with [store.ErrCommandNotFound]; both also unschedule the command's timer,
// which a timer that outlived its run needs. A starting command keeps its
// timer.
//
// A failed action returns the result along with the error.
func (s *Service) HealthcheckRun(
	ctx context.Context,
	req HealthcheckRunRequest,
) (HealthcheckRunResult, error) {
	idOrName := req.IdOrName
	if req.Phase != "" && !model.IsHealthPhase(string(req.Phase)) {
		return HealthcheckRunResult{}, fmt.Errorf("unknown healthcheck phase %q", req.Phase)
	}
	dbPath, err := s.cfg.DBPath()
	if err != nil {
		return HealthcheckRunResult{}, err
	}
	if _, err := os.Stat(dbPath); errors.Is(err, fs.ErrNotExist) {
		// Opening the store would create it again for a timer that outlived it.
		s.unscheduleHealthcheck(ctx, idOrName)
		return HealthcheckRunResult{}, fmt.Errorf(
			"resolve command: %w matching %q", store.ErrCommandNotFound, idOrName)
	}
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

	health, err := commandHealth(ctx, st, id, cfg, state, run)
	if err != nil {
		return HealthcheckRunResult{}, fmt.Errorf("get command health: %w", err)
	}
	test, timeout := hc.Test, hc.Timeout
	startup := hc.Startup != nil && !health.Startup.Passed
	if startup {
		test, timeout = hc.Startup.Test, hc.Startup.Timeout
	}

	env := config.WithCommandContextEnv(cfg.Env, s.cfg, id, name, cfg.CommandDir)
	env = config.WithStopCommandEnv(env, s.mainPid(ctx, stateJSON))
	probe, err := healthcheck.RunProbe(ctx, healthcheck.Probe{
		Argv:        test,
		Dir:         cfg.Dir,
		Env:         env,
		Timeout:     time.Duration(timeout),
		OutputLimit: hc.LogSize(),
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
		s.switchHealthcheckTimer(ctx, st, id, cfg, req.Phase)
		return res, nil
	}

	var transition bool
	_, next, err := st.UpdateCommandHealth(ctx, id,
		func(prev *model.HealthState) (*model.HealthState, error) {
			current := healthcheck.Current(hc, state, run, prev)
			var next model.HealthState
			if startup {
				next = healthcheck.NextStartup(*hc, *current, probe)
			} else {
				next = healthcheck.Next(*hc, *current, runStartedAt(run), probe)
			}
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

	action, cause := model.HealthOnFailureNone, "on failure"
	switch {
	case startup && !res.Passed && healthcheck.StartupFailed(*hc, *next):
		action, cause = model.HealthOnFailureRestart, "on startup failure"
	case !startup && next.Status == model.HealthStatusUnhealthy:
		action = hc.OnFailure
	}
	if action != model.HealthOnFailureNone {
		acted, err := s.healthcheckAction(ctx, st, id, next, action)
		if acted {
			// The action left the timer the command needs.
			res.Action = action
		}
		if err != nil {
			return res, fmt.Errorf("%s %s: %w", cause, action, err)
		}
		if acted {
			return res, nil
		}
	}
	s.switchHealthcheckTimer(ctx, st, id, cfg, req.Phase)
	return res, nil
}

// runStartedAt returns when the run state describes started, or the zero time
// when state does not tell.
func runStartedAt(state *model.CommandState) time.Time {
	t, _ := time.Parse(time.RFC3339, state.StartedAt)
	return t
}

// healthcheckAction carries out action on command id, whose health turned
// unhealthy or whose startup failed. It reports whether it carried the action out.
//
// Every probe that leaves the command unhealthy acts again, as podman does.
// The action targets the run health belongs to, and only while that run is
// still the current one: a stop or a restart since the probe started, by the
// user or by another healthcheck run, has replaced the unhealthy run, and an
// action would hit the run that replaced it.
//
// HealthcheckRun runs inside the timer's own unit when a timer fires it, and
// unscheduling stops that unit. A kill or a stop unschedules only once the
// command is down, as the last step. A restart schedules the timer of the new
// run only once its start hooks have run, for the same reason: the new run may
// begin in another phase, and switching to it stops the unit too.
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
		_, _, err = s.restart(ctx, st, id, RestartRequest{keepTimer: true})
		// A start_post hook can fail the restart of a command that runs.
		if _, _, cfg, cfgErr := st.GetCommandConfig(id); cfgErr == nil {
			s.scheduleHealthcheck(ctx, st, id, cfg)
		}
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
