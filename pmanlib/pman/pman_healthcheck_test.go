package pman

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gotest.tools/v3/assert"

	"github.com/ngicks/pman/common/config"
	"github.com/ngicks/pman/common/model"
	"github.com/ngicks/pman/common/monstate"
	"github.com/ngicks/pman/pmanlib/pman/healthcheck"
	"github.com/ngicks/pman/pmanlib/pman/pmonctl/pmontest"
	"github.com/ngicks/pman/pmanlib/pman/store"
)

// fakeScheduler records the timers a Service asks for.
type fakeScheduler struct {
	mu     sync.Mutex
	calls  []string
	timers []healthcheck.Timer
	err    error
	// onUnschedule, when set, runs on every Unschedule before it returns.
	onUnschedule func(commandId string)
	// onSchedule, when set, runs on every Schedule.
	onSchedule func()
}

func (f *fakeScheduler) Schedule(_ context.Context, timer healthcheck.Timer) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fmt.Sprintf("schedule %s %s %s",
		timer.CommandId, timer.Interval, strings.Join(timer.Argv, " ")))
	f.timers = append(f.timers, timer)
	if f.onSchedule != nil {
		f.onSchedule()
	}
	return f.err
}

func (f *fakeScheduler) Unschedule(_ context.Context, commandId string) error {
	f.mu.Lock()
	f.calls = append(f.calls, "unschedule "+commandId)
	hook := f.onUnschedule
	f.mu.Unlock()
	if hook != nil {
		hook(commandId)
	}
	return nil
}

func (f *fakeScheduler) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	calls := f.calls
	f.calls = nil
	return calls
}

func healthcheckArgv(_ config.Config, id string, phase model.HealthPhase) ([]string, error) {
	argv := []string{"pman", "healthcheck", "run", id}
	if phase != model.HealthPhaseRegular {
		argv = append(argv, string(phase))
	}
	return argv, nil
}

// healthcheckTestConfig is a config whose starts spawn a pmon built from
// source and whose healthcheck timers run healthcheckArgv.
func healthcheckTestConfig(t *testing.T) PmanConfig {
	t.Helper()
	// t.TempDir is named after the test, and a long name pushes the monitor's
	// socket path past its length limit.
	dir, err := os.MkdirTemp("", "hc-*")
	assert.NilError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	cfg := testConfig(t, dir)
	cfg.PmonPath = pmontest.Binary(t)
	// The monitor reads no config file of the user's.
	cfg.ConfigPath = filepath.Join(t.TempDir(), "config.json")
	assert.NilError(t, os.WriteFile(cfg.ConfigPath, []byte("{}"), 0o600))
	cfg.Reexec.Healthcheck = healthcheckArgv
	return cfg
}

// probeFlag is a file whose presence makes the probe of a healthcheckCommand
// pass.
type probeFlag string

func (f probeFlag) set(t *testing.T, healthy bool) {
	t.Helper()
	if healthy {
		assert.NilError(t, os.WriteFile(string(f), nil, 0o600))
		return
	}
	err := os.Remove(string(f))
	if !errors.Is(err, os.ErrNotExist) {
		assert.NilError(t, err)
	}
}

// createHealthcheckCommand creates a long-running command whose probe passes
// while flag exists and the command's own process is alive. It is removed with
// force at the end of the test, which also stops its monitor.
func createHealthcheckCommand(
	t *testing.T,
	svc *Service,
	name string,
	hc model.Healthcheck,
) (id string, flag probeFlag) {
	t.Helper()
	flag = probeFlag(filepath.Join(t.TempDir(), "healthy"))
	hc.Test = []string{"sh", "-c", fmt.Sprintf(
		`test -e %s && kill -0 "$PMAN_MAIN_PID"`, flag)}
	res, err := svc.Create(t.Context(), CreateRequest{
		Name:        name,
		Argv:        []string{"sleep", "300"},
		Env:         testEnv(),
		Healthcheck: &hc,
	})
	assert.NilError(t, err)
	t.Cleanup(func() {
		results, err := svc.Remove(context.Background(), RemoveRequest{
			Targets: []string{res.ID},
			Force:   true,
		})
		if errors.Is(err, store.ErrCommandNotFound) {
			return
		}
		assert.NilError(t, err)
		for _, r := range results {
			assert.NilError(t, r.Err)
		}
	})
	return res.ID, flag
}

func commandRun(t *testing.T, svc *Service, id string) (model.EventType, *model.CommandState) {
	t.Helper()
	out, err := svc.Inspect(t.Context(), id)
	assert.NilError(t, err)
	return out.State, out.StateJSON
}

// healthEvents returns the health_status events of id in the event log.
func healthEvents(t *testing.T, cfg PmanConfig, id string) []model.Event {
	t.Helper()
	path, err := cfg.EventLogPath()
	assert.NilError(t, err)
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	assert.NilError(t, err)
	defer f.Close()
	var out []model.Event
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var e model.Event
		assert.NilError(t, json.Unmarshal(sc.Bytes(), &e))
		if e.Type == model.EventTypeHealthStatus && e.ID == id {
			out = append(out, e)
		}
	}
	assert.NilError(t, sc.Err())
	return out
}

func TestHealthcheckRun(t *testing.T) {
	cfg := healthcheckTestConfig(t)
	sch := &fakeScheduler{}
	svc := NewService(cfg, WithHealthcheckScheduler(sch))
	defer svc.Close()
	ctx := t.Context()
	id, flag := createHealthcheckCommand(t, svc, "hc", model.Healthcheck{
		Interval: model.Duration(time.Minute),
		Retries:  2,
	})

	assert.NilError(t, svc.Start(ctx, StartRequest{IDOrName: id}))
	assert.DeepEqual(t, sch.take(), []string{
		"schedule " + id + " 1m0s pman healthcheck run " + id,
	})
	out, err := svc.Inspect(ctx, id)
	assert.NilError(t, err)
	assert.DeepEqual(t, out.Health, model.NewHealthState(out.StateJSON))
	assert.Assert(t, out.Health.RunMonitorPid != 0)

	res, err := svc.HealthcheckRun(ctx, HealthcheckRunRequest{IdOrName: "hc"})
	assert.NilError(t, err)
	assert.Equal(t, res.Id, id)
	assert.Assert(t, !res.Passed)
	assert.Equal(t, res.ExitCode, 1)
	assert.Equal(t, res.Status, model.HealthStatusStarting)
	assert.Equal(t, res.FailingStreak, 1)
	assert.Assert(t, res.Recorded)
	assert.Equal(t, res.Action, model.HealthOnFailure(""))

	res, err = svc.HealthcheckRun(ctx, HealthcheckRunRequest{IdOrName: id})
	assert.NilError(t, err)
	assert.Equal(t, res.Status, model.HealthStatusUnhealthy)
	assert.Equal(t, res.FailingStreak, 2)
	assert.Equal(t, res.Action, model.HealthOnFailure(""))

	flag.set(t, true)
	res, err = svc.HealthcheckRun(ctx, HealthcheckRunRequest{IdOrName: id})
	assert.NilError(t, err)
	assert.Assert(t, res.Passed, "output: %s", res.Output)
	assert.Equal(t, res.Status, model.HealthStatusHealthy)
	assert.Equal(t, res.FailingStreak, 0)

	res, err = svc.HealthcheckRun(ctx, HealthcheckRunRequest{IdOrName: id})
	assert.NilError(t, err)
	assert.Equal(t, res.Status, model.HealthStatusHealthy)

	out, err = svc.Inspect(ctx, id)
	assert.NilError(t, err)
	assert.Equal(t, out.Health.Status, model.HealthStatusHealthy)
	assert.Equal(t, len(out.Health.Log), 4)
	entries, err := svc.List(ctx, ListRequest{})
	assert.NilError(t, err)
	assert.Equal(t, len(entries), 1)
	assert.DeepEqual(t, entries[0].Health, out.Health)

	var got []string
	for _, e := range healthEvents(t, cfg, id) {
		got = append(got, e.Attrs[EventAttrHealthStatus]+"/"+e.Attrs[EventAttrFailingStreak])
	}
	assert.DeepEqual(t, got, []string{"unhealthy/2", "healthy/0"})

	// A stopped command has no health, loses its timer, and its healthcheck
	// does not run.
	results, err := svc.Stop(ctx, StopRequest{Targets: []string{id}})
	assert.NilError(t, err)
	assert.NilError(t, results[0].Err)
	assert.DeepEqual(t, sch.take(), []string{"unschedule " + id})
	out, err = svc.Inspect(ctx, id)
	assert.NilError(t, err)
	assert.Assert(t, out.Health == nil)

	_, err = svc.HealthcheckRun(ctx, HealthcheckRunRequest{IdOrName: id})
	assert.Assert(t, errors.Is(err, ErrNotRunning), "err = %v", err)
	assert.DeepEqual(t, sch.take(), []string{"unschedule " + id})
}

func TestHealthcheckRunOnFailure(t *testing.T) {
	for _, action := range []model.HealthOnFailure{
		model.HealthOnFailureKill,
		model.HealthOnFailureStop,
		model.HealthOnFailureRestart,
	} {
		t.Run(string(action), func(t *testing.T) {
			cfg := healthcheckTestConfig(t)
			sch := &fakeScheduler{}
			svc := NewService(cfg, WithHealthcheckScheduler(sch))
			defer svc.Close()
			ctx := t.Context()
			id, _ := createHealthcheckCommand(t, svc, "hc", model.Healthcheck{
				Retries:   1,
				OnFailure: action,
			})
			assert.NilError(t, svc.Start(ctx, StartRequest{IDOrName: id}))
			_, before := commandRun(t, svc, id)
			sch.take()

			res, err := svc.HealthcheckRun(ctx, HealthcheckRunRequest{IdOrName: id})

			assert.NilError(t, err)
			assert.Equal(t, res.Status, model.HealthStatusUnhealthy)
			assert.Equal(t, res.Action, action)
			state, after := commandRun(t, svc, id)
			switch action {
			case model.HealthOnFailureKill, model.HealthOnFailureStop:
				assert.Assert(t,
					state == model.EventTypeExited || state == model.EventTypeFailed,
					"state = %s", state)
				assert.DeepEqual(t, sch.take(), []string{"unschedule " + id})
			case model.HealthOnFailureRestart:
				assert.Equal(t, state, model.EventTypeRunning)
				assert.Assert(t, after.MonitorPID != before.MonitorPID)
				// The health of the run the restart ended does not carry over,
				// even when the new run started within the same second.
				out, err := svc.Inspect(ctx, id)
				assert.NilError(t, err)
				assert.Equal(t, out.Health.Status, model.HealthStatusStarting)
				// The start of the restart finds the timer active and keeps it.
				assert.DeepEqual(t, sch.take(), []string{
					"schedule " + id + " 30s pman healthcheck run " + id,
				})
			}
		})
	}
}

// A run on behalf of a timer moves the command to the timer of the phase it is
// in once the probe is recorded; any other run leaves the timers alone.
func TestHealthcheckRunSwitchesPhase(t *testing.T) {
	cfg := healthcheckTestConfig(t)
	sch := &fakeScheduler{}
	svc := NewService(cfg, WithHealthcheckScheduler(sch))
	defer svc.Close()
	ctx := t.Context()
	up := probeFlag(filepath.Join(t.TempDir(), "up"))
	id, flag := createHealthcheckCommand(t, svc, "hc", model.Healthcheck{
		StartPeriod:   model.Duration(time.Hour),
		StartInterval: model.Duration(2 * time.Second),
		Startup: &model.StartupHealthcheck{
			Test:     []string{"test", "-e", string(up)},
			Interval: model.Duration(time.Second),
			Success:  2,
		},
	})
	run := func(phase model.HealthPhase) HealthcheckRunResult {
		t.Helper()
		res, err := svc.HealthcheckRun(ctx, HealthcheckRunRequest{IdOrName: id, Phase: phase})
		assert.NilError(t, err)
		return res
	}
	const (
		startup = model.HealthPhaseStartup
		start   = model.HealthPhaseStart
		regular = model.HealthPhaseRegular
	)
	assert.NilError(t, svc.Start(ctx, StartRequest{IDOrName: id}))
	startupTimer := "schedule " + id + " 1s pman healthcheck run " + id + " startup"
	startTimer := "schedule " + id + " 2s pman healthcheck run " + id + " start"
	regularTimer := "schedule " + id + " 30s pman healthcheck run " + id
	assert.DeepEqual(t, sch.take(), []string{startupTimer})

	// The regular probe would pass, but does not run before the startup ends.
	flag.set(t, true)
	assert.Assert(t, !run(startup).Passed)
	assert.Equal(t, len(sch.take()), 0)
	// A regular timer left from an earlier run probes for the startup too.
	assert.Assert(t, !run(regular).Passed)
	assert.DeepEqual(t, sch.take(), []string{startupTimer})

	up.set(t, true)
	assert.Equal(t, run(startup).Status, model.HealthStatusStarting)
	assert.Equal(t, len(sch.take()), 0)
	assert.Equal(t, run("").Status, model.HealthStatusStarting)
	assert.Equal(t, len(sch.take()), 0)

	// The startup is over: a late startup timer runs the regular probe.
	flag.set(t, false)
	assert.Assert(t, !run(startup).Passed)
	assert.DeepEqual(t, sch.take(), []string{startTimer})
	assert.Equal(t, run(start).Status, model.HealthStatusStarting)
	assert.Equal(t, len(sch.take()), 0)

	flag.set(t, true)
	assert.Equal(t, run(start).Status, model.HealthStatusHealthy)
	assert.DeepEqual(t, sch.take(), []string{regularTimer})
	run(regular)
	assert.Equal(t, len(sch.take()), 0)

	_, err := svc.HealthcheckRun(ctx, HealthcheckRunRequest{IdOrName: id, Phase: "late"})
	assert.ErrorContains(t, err, `unknown healthcheck phase "late"`)
}

func TestHealthcheckRunStartupRetriesRestart(t *testing.T) {
	cfg := healthcheckTestConfig(t)
	sch := &fakeScheduler{}
	svc := NewService(cfg, WithHealthcheckScheduler(sch))
	defer svc.Close()
	ctx := t.Context()
	id, _ := createHealthcheckCommand(t, svc, "hc", model.Healthcheck{
		Retries:   1,
		OnFailure: model.HealthOnFailureKill,
		Startup:   &model.StartupHealthcheck{Test: []string{"false"}, Retries: 2},
	})
	assert.NilError(t, svc.Start(ctx, StartRequest{IDOrName: id}))
	_, before := commandRun(t, svc, id)
	sch.take()
	req := HealthcheckRunRequest{IdOrName: id, Phase: model.HealthPhaseStartup}

	res, err := svc.HealthcheckRun(ctx, req)
	assert.NilError(t, err)
	assert.Equal(t, res.Action, model.HealthOnFailure(""))

	res, err = svc.HealthcheckRun(ctx, req)
	assert.NilError(t, err)
	assert.Equal(t, res.Action, model.HealthOnFailureRestart)
	assert.Equal(t, res.Status, model.HealthStatusStarting)

	state, after := commandRun(t, svc, id)
	assert.Equal(t, state, model.EventTypeRunning)
	assert.Assert(t, after.MonitorPID != before.MonitorPID)
	out, err := svc.Inspect(ctx, id)
	assert.NilError(t, err)
	assert.DeepEqual(t, out.Health, model.NewHealthState(after))
	assert.DeepEqual(t, sch.take(), []string{
		"schedule " + id + " 30s pman healthcheck run " + id + " startup",
	})
}

// Scheduling the new run's timer can end the process, so a restart by a
// healthcheck run leaves it until the start hooks have run.
func TestHealthcheckRestartSchedulesAfterStartHooks(t *testing.T) {
	cfg := healthcheckTestConfig(t)
	sch := &fakeScheduler{}
	svc := NewService(cfg, WithHealthcheckScheduler(sch))
	defer svc.Close()
	ctx := t.Context()
	hooked := filepath.Join(t.TempDir(), "hooked")
	res, err := svc.Create(ctx, CreateRequest{
		Name: "hc",
		Argv: []string{"sleep", "300"},
		Env:  testEnv(),
		Healthcheck: &model.Healthcheck{
			Test: []string{"false"}, Retries: 1, OnFailure: model.HealthOnFailureRestart,
		},
		LifecycleHooks: []model.LifecycleHook{{
			Name: "h",
			Events: map[model.LifecycleEvent]model.LifecycleExec{
				model.LifecycleStartPost: {Args: []string{"touch", hooked}},
			},
		}},
	})
	assert.NilError(t, err)
	id := res.ID
	t.Cleanup(func() {
		_, _ = svc.Remove(context.Background(), RemoveRequest{Targets: []string{id}, Force: true})
	})
	assert.NilError(t, svc.Start(ctx, StartRequest{IDOrName: id}))
	assert.NilError(t, os.Remove(hooked))
	hookedAtSchedule := false
	sch.onSchedule = func() {
		_, err := os.Stat(hooked)
		hookedAtSchedule = err == nil
	}

	_, err = svc.HealthcheckRun(ctx, HealthcheckRunRequest{
		IdOrName: id, Phase: model.HealthPhaseRegular,
	})

	assert.NilError(t, err)
	assert.Assert(t, hookedAtSchedule)
}

// A probe that outlives the run it probed records nothing and acts on
// nothing, even when the probe fails.
func TestHealthcheckRunAcrossRestart(t *testing.T) {
	cfg := healthcheckTestConfig(t)
	sch := &fakeScheduler{}
	svc := NewService(cfg, WithHealthcheckScheduler(sch))
	defer svc.Close()
	ctx := t.Context()
	dir := t.TempDir()
	started := filepath.Join(dir, "started")
	release := filepath.Join(dir, "release")
	res, err := svc.Create(ctx, CreateRequest{
		Name: "hc",
		Argv: []string{"sleep", "300"},
		Env:  testEnv(),
		Healthcheck: &model.Healthcheck{
			Test: []string{"sh", "-c", fmt.Sprintf(
				`touch %s; while [ ! -e %s ]; do sleep 0.05; done; exit 1`, started, release)},
			Retries:   1,
			OnFailure: model.HealthOnFailureStop,
		},
	})
	assert.NilError(t, err)
	id := res.ID
	t.Cleanup(func() {
		_, _ = svc.Remove(context.Background(), RemoveRequest{Targets: []string{id}, Force: true})
	})
	assert.NilError(t, svc.Start(ctx, StartRequest{IDOrName: id}))
	before := model.HealthState{Status: model.HealthStatusHealthy, RunStartedAt: "earlier"}
	assert.NilError(t, putHealth(ctx, svc, id, before))

	type runResult struct {
		res HealthcheckRunResult
		err error
	}
	done := make(chan runResult, 1)
	go func() {
		res, err := svc.HealthcheckRun(ctx, HealthcheckRunRequest{IdOrName: id})
		done <- runResult{res, err}
	}()
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		select {
		case r := <-done:
			t.Fatalf("healthcheck run ended before its probe started: %+v %v", r.res, r.err)
		case <-time.After(20 * time.Millisecond):
		}
	}
	results, err := svc.Restart(ctx, RestartRequest{Targets: []string{id}})
	assert.NilError(t, err)
	assert.NilError(t, results[0].Err)
	_, restarted := commandRun(t, svc, id)
	assert.NilError(t, os.WriteFile(release, nil, 0o600))
	r := <-done

	assert.NilError(t, r.err)
	assert.Assert(t, !r.res.Passed)
	assert.Assert(t, !r.res.Recorded)
	assert.Equal(t, r.res.Action, model.HealthOnFailure(""))
	assert.Equal(t, len(healthEvents(t, cfg, id)), 0)
	st, err := svc.openStore(ctx, true)
	assert.NilError(t, err)
	stored, err := st.GetCommandHealth(ctx, id)
	assert.NilError(t, err)
	assert.DeepEqual(t, stored, &before)
	state, after := commandRun(t, svc, id)
	assert.Equal(t, state, model.EventTypeRunning)
	assert.Equal(t, after.MonitorPID, restarted.MonitorPID)
}

// The on-failure action targets the run that turned unhealthy. Once a restart
// has replaced that run, the action does nothing.
func TestHealthcheckActionSkipsAReplacedRun(t *testing.T) {
	cfg := healthcheckTestConfig(t)
	sch := &fakeScheduler{}
	svc := NewService(cfg, WithHealthcheckScheduler(sch))
	defer svc.Close()
	ctx := t.Context()
	id, _ := createHealthcheckCommand(t, svc, "hc", model.Healthcheck{
		Retries:   1,
		OnFailure: model.HealthOnFailureStop,
	})
	assert.NilError(t, svc.Start(ctx, StartRequest{IDOrName: id}))
	_, first := commandRun(t, svc, id)
	unhealthy := model.NewHealthState(first)
	unhealthy.Status = model.HealthStatusUnhealthy
	results, err := svc.Restart(ctx, RestartRequest{Targets: []string{id}})
	assert.NilError(t, err)
	assert.NilError(t, results[0].Err)
	_, second := commandRun(t, svc, id)
	sch.take()
	st, err := svc.openStore(ctx, true)
	assert.NilError(t, err)

	for _, action := range []model.HealthOnFailure{
		model.HealthOnFailureKill,
		model.HealthOnFailureStop,
		model.HealthOnFailureRestart,
	} {
		acted, err := svc.healthcheckAction(ctx, st, id, unhealthy, action)

		assert.NilError(t, err)
		assert.Assert(t, !acted, "action %s", action)
	}
	state, now := commandRun(t, svc, id)
	assert.Equal(t, state, model.EventTypeRunning)
	assert.Equal(t, now.MonitorPID, second.MonitorPID)
	assert.Equal(t, len(sch.take()), 0)

	// The action still hits the current run.
	acted, err := svc.healthcheckAction(ctx, st, id, model.NewHealthState(second),
		model.HealthOnFailureStop)
	assert.NilError(t, err)
	assert.Assert(t, acted)
	state, _ = commandRun(t, svc, id)
	assert.Assert(t, state == model.EventTypeExited || state == model.EventTypeFailed,
		"state = %s", state)
}

func TestHealthcheckRunErrors(t *testing.T) {
	cfg := healthcheckTestConfig(t)
	sch := &fakeScheduler{}
	svc := NewService(cfg, WithHealthcheckScheduler(sch))
	defer svc.Close()
	ctx := t.Context()

	_, err := svc.HealthcheckRun(ctx, HealthcheckRunRequest{IdOrName: "missing"})
	assert.Assert(t, errors.Is(err, store.ErrCommandNotFound), "err = %v", err)
	assert.DeepEqual(t, sch.take(), []string{"unschedule missing"})

	res, err := svc.Create(ctx, CreateRequest{Name: "plain", Argv: []string{"true"}})
	assert.NilError(t, err)
	_, err = svc.HealthcheckRun(ctx, HealthcheckRunRequest{IdOrName: res.ID})
	assert.Assert(t, errors.Is(err, ErrNoHealthcheck), "err = %v", err)

	id, _ := createHealthcheckCommand(t, svc, "hc", model.Healthcheck{})
	_, err = svc.HealthcheckRun(ctx, HealthcheckRunRequest{IdOrName: id})
	assert.Assert(t, errors.Is(err, ErrNotRunning), "err = %v", err)
	assert.DeepEqual(t, sch.take(), []string{"unschedule " + id})
}

// A timer can outlive a transient store whose runtime dir was cleared. Its next
// run removes it and creates no empty store in place of the old one.
func TestHealthcheckRunWithoutStoreCreatesNone(t *testing.T) {
	cfg := testConfig(t, t.TempDir())
	cfg.TransientStore = true
	sch := &fakeScheduler{}
	svc := NewService(cfg, WithHealthcheckScheduler(sch))
	defer svc.Close()

	_, err := svc.HealthcheckRun(t.Context(), HealthcheckRunRequest{
		IdOrName: "gone",
		Phase:    model.HealthPhaseRegular,
	})
	assert.Assert(t, errors.Is(err, store.ErrCommandNotFound), "err = %v", err)
	assert.DeepEqual(t, sch.take(), []string{"unschedule gone"})
	entries, err := os.ReadDir(cfg.RuntimeDir)
	assert.NilError(t, err)
	assert.Equal(t, len(entries), 0)
}

func TestHealthcheckTimerScheduling(t *testing.T) {
	t.Run("no timer", func(t *testing.T) {
		cfg := healthcheckTestConfig(t)
		sch := &fakeScheduler{}
		svc := NewService(cfg, WithHealthcheckScheduler(sch))
		defer svc.Close()
		id, _ := createHealthcheckCommand(t, svc, "hc", model.Healthcheck{NoTimer: true})

		assert.NilError(t, svc.Start(t.Context(), StartRequest{IDOrName: id}))

		assert.Equal(t, len(sch.take()), 0)
	})

	t.Run("no scheduler needs no argv builder", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			opts []ServiceOption
		}{
			{name: "no option"},
			{name: "none driver", opts: []ServiceOption{WithHealthcheckScheduler(healthcheck.None{})}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				cfg := healthcheckTestConfig(t)
				cfg.Reexec.Healthcheck = nil
				var failures []HealthcheckTimerFailure
				opts := slices.Concat(tc.opts, []ServiceOption{WithHealthcheckTimerFailureHandler(
					func(_ context.Context, f HealthcheckTimerFailure) {
						failures = append(failures, f)
					})})
				svc := NewService(cfg, opts...)
				defer svc.Close()
				id, _ := createHealthcheckCommand(t, svc, "hc", model.Healthcheck{})

				assert.NilError(t, svc.Start(t.Context(), StartRequest{IDOrName: id}))

				assert.Equal(t, len(failures), 0)
			})
		}
	})

	t.Run("failures never fail the start", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			mutate  func(cfg *PmanConfig, sch *fakeScheduler)
			wantErr string
		}{
			{
				name:    "no builder",
				mutate:  func(cfg *PmanConfig, _ *fakeScheduler) { cfg.Reexec.Healthcheck = nil },
				wantErr: config.ErrNoReexecArgv.Error(),
			},
			{
				name:    "scheduler error",
				mutate:  func(_ *PmanConfig, sch *fakeScheduler) { sch.err = errors.New("no bus") },
				wantErr: "no bus",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				cfg := healthcheckTestConfig(t)
				sch := &fakeScheduler{}
				tc.mutate(&cfg, sch)
				var failures []HealthcheckTimerFailure
				svc := NewService(cfg,
					WithHealthcheckScheduler(sch),
					WithHealthcheckTimerFailureHandler(
						func(_ context.Context, f HealthcheckTimerFailure) {
							failures = append(failures, f)
						}),
				)
				defer svc.Close()
				id, _ := createHealthcheckCommand(t, svc, "hc", model.Healthcheck{})

				assert.NilError(t, svc.Start(t.Context(), StartRequest{IDOrName: id}))

				assert.Equal(t, len(failures), 1)
				assert.Equal(t, failures[0].CommandId, id)
				assert.ErrorContains(t, failures[0].Err, tc.wantErr)
				state, _ := commandRun(t, svc, id)
				assert.Equal(t, state, model.EventTypeRunning)
			})
		}
	})

	t.Run("restart keeps and remove drops the timer", func(t *testing.T) {
		cfg := healthcheckTestConfig(t)
		sch := &fakeScheduler{}
		svc := NewService(cfg, WithHealthcheckScheduler(sch))
		defer svc.Close()
		ctx := t.Context()
		id, _ := createHealthcheckCommand(t, svc, "hc", model.Healthcheck{})
		assert.NilError(t, svc.Start(ctx, StartRequest{IDOrName: id}))
		sch.take()

		results, err := svc.Restart(ctx, RestartRequest{Targets: []string{id}})
		assert.NilError(t, err)
		assert.NilError(t, results[0].Err)
		assert.DeepEqual(t, sch.take(), []string{
			"schedule " + id + " 30s pman healthcheck run " + id,
		})

		removed, err := svc.Remove(ctx, RemoveRequest{Targets: []string{id}, Force: true})
		assert.NilError(t, err)
		assert.NilError(t, removed[0].Err)
		assert.DeepEqual(t, sch.take(), []string{"unschedule " + id})
	})

	t.Run("timer env", func(t *testing.T) {
		cfg := healthcheckTestConfig(t)
		cfg.DefaultEnvironment = append(slices.Clone(cfg.DefaultEnvironment),
			"PATH=/opt/bin:/usr/bin",
			"HOME=/home/u",
			"XDG_RUNTIME_DIR=/run/user/1000",
			"PMAN_CONF=/etc/pman/config.json",
			"PMAN_DATA_DIR=/data",
			"PMAN_TRANSIENT_STORE=false",
			"SECRET_TOKEN=x",
			"PATHX=no",
		)
		// A flag selected the store against the variable.
		cfg.TransientStore = true
		sch := &fakeScheduler{}
		svc := NewService(cfg, WithHealthcheckScheduler(sch))
		defer svc.Close()
		id, _ := createHealthcheckCommand(t, svc, "hc", model.Healthcheck{})

		assert.NilError(t, svc.Start(t.Context(), StartRequest{IDOrName: id}))

		assert.Equal(t, len(sch.timers), 1)
		env := sch.timers[0].Env
		for _, kv := range env {
			key, _, _ := strings.Cut(kv, "=")
			assert.Assert(t, key == "PATH" || key == "HOME" ||
				strings.HasPrefix(key, "XDG_") || strings.HasPrefix(key, "PMAN_"),
				"unexpected entry %q", kv)
		}
		// The last entries win, as they would in the environment of a process.
		assert.DeepEqual(t, env[len(env)-6:], []string{
			"PATH=/opt/bin:/usr/bin",
			"HOME=/home/u",
			"XDG_RUNTIME_DIR=/run/user/1000",
			"PMAN_CONF=/etc/pman/config.json",
			"PMAN_DATA_DIR=/data",
			"PMAN_TRANSIENT_STORE=true",
		})
	})

	// A healthcheck run the timer fires during the stop grace must find no
	// timer to act for, so the timer goes while the command still runs.
	t.Run("stop and remove unschedule before the stop", func(t *testing.T) {
		cfg := healthcheckTestConfig(t)
		sch := &fakeScheduler{}
		svc := NewService(cfg, WithHealthcheckScheduler(sch))
		defer svc.Close()
		ctx := t.Context()
		var (
			mu     sync.Mutex
			states []model.EventType
		)
		sch.onUnschedule = func(id string) {
			out, err := svc.Inspect(context.Background(), id)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				states = append(states, model.EventType("error: "+err.Error()))
				return
			}
			states = append(states, out.State)
		}
		stopped, _ := createHealthcheckCommand(t, svc, "stopped", model.Healthcheck{})
		removed, _ := createHealthcheckCommand(t, svc, "removed", model.Healthcheck{})
		assert.NilError(t, svc.Start(ctx, StartRequest{IDOrName: stopped}))
		assert.NilError(t, svc.Start(ctx, StartRequest{IDOrName: removed}))
		sch.take()

		results, err := svc.Stop(ctx, StopRequest{Targets: []string{stopped}})
		assert.NilError(t, err)
		assert.NilError(t, results[0].Err)
		rmResults, err := svc.Remove(ctx, RemoveRequest{Targets: []string{removed}, Force: true})
		assert.NilError(t, err)
		assert.NilError(t, rmResults[0].Err)

		assert.DeepEqual(t, sch.take(), []string{"unschedule " + stopped, "unschedule " + removed})
		mu.Lock()
		defer mu.Unlock()
		assert.DeepEqual(
			t,
			states,
			[]model.EventType{model.EventTypeRunning, model.EventTypeRunning},
		)
	})

	t.Run("a failed stop schedules the timer again", func(t *testing.T) {
		cfg := healthcheckTestConfig(t)
		sch := &fakeScheduler{}
		svc := NewService(cfg, WithHealthcheckScheduler(sch))
		defer svc.Close()
		ctx := t.Context()
		id, _ := createHealthcheckCommand(t, svc, "hc", model.Healthcheck{})
		assert.NilError(t, svc.Start(ctx, StartRequest{IDOrName: id}))
		sch.take()

		results, err := svc.Stop(ctx, StopRequest{Targets: []string{id}, Signal: "NOSUCHSIG"})
		assert.NilError(t, err)
		assert.Assert(t, results[0].Err != nil)

		state, _ := commandRun(t, svc, id)
		assert.Equal(t, state, model.EventTypeRunning)
		assert.DeepEqual(t, sch.take(), []string{
			"unschedule " + id,
			"schedule " + id + " 30s pman healthcheck run " + id,
		})
	})

	t.Run("remove of a running command without force keeps the timer", func(t *testing.T) {
		cfg := healthcheckTestConfig(t)
		sch := &fakeScheduler{}
		svc := NewService(cfg, WithHealthcheckScheduler(sch))
		defer svc.Close()
		ctx := t.Context()
		id, _ := createHealthcheckCommand(t, svc, "hc", model.Healthcheck{})
		assert.NilError(t, svc.Start(ctx, StartRequest{IDOrName: id}))
		sch.take()

		results, err := svc.Remove(ctx, RemoveRequest{Targets: []string{id}})
		assert.NilError(t, err)
		assert.ErrorContains(t, results[0].Err, "use --force")

		assert.Equal(t, len(sch.take()), 0)
	})

	t.Run("commands without a healthcheck touch no timer", func(t *testing.T) {
		cfg := healthcheckTestConfig(t)
		sch := &fakeScheduler{}
		svc := NewService(cfg, WithHealthcheckScheduler(sch))
		defer svc.Close()
		ctx := t.Context()
		res, err := svc.Create(ctx, CreateRequest{Argv: []string{"sleep", "300"}})
		assert.NilError(t, err)
		assert.NilError(t, svc.Start(ctx, StartRequest{IDOrName: res.ID}))
		_, err = svc.Stop(ctx, StopRequest{Targets: []string{res.ID}})
		assert.NilError(t, err)
		_, err = svc.Remove(ctx, RemoveRequest{Targets: []string{res.ID}})
		assert.NilError(t, err)

		assert.Equal(t, len(sch.take()), 0)
	})
}

// The cleanup pmon runs when a monitor exits drops the timer of a command it
// auto-removes. It leaves the timer of any other command alone: a restart may
// have started the next run already.
func TestFoldAndCleanupUnschedulesRemovedCommand(t *testing.T) {
	sch := &fakeScheduler{}
	svc := NewService(testConfig(t, t.TempDir()), WithHealthcheckScheduler(sch))
	defer svc.Close()
	hc := &model.Healthcheck{Test: []string{"true"}}
	kept, keptDir := createForFold(t, svc, CreateRequest{
		Name: "kept", Argv: []string{"true"}, Healthcheck: hc,
	})
	gone, goneDir := createForFold(t, svc, CreateRequest{
		Name: "gone", Argv: []string{"true"}, Healthcheck: hc, AutoRemove: true,
	})
	writeExitedRun(t, keptDir, 0)
	writeExitedRun(t, goneDir, 0)

	assert.NilError(t, svc.FoldAndCleanup(t.Context(), kept))
	assert.NilError(t, svc.FoldAndCleanup(t.Context(), gone))

	assert.DeepEqual(t, sch.take(), []string{"unschedule " + gone})
}

func TestCreateFillsHealthcheckDefaults(t *testing.T) {
	svc := NewService(testConfig(t, t.TempDir()))
	defer svc.Close()
	ctx := t.Context()
	res, err := svc.Create(ctx, CreateRequest{
		Argv:        []string{"true"},
		Healthcheck: &model.Healthcheck{Test: []string{"true"}, Retries: 5},
	})
	assert.NilError(t, err)

	out, err := svc.Inspect(ctx, res.ID)
	assert.NilError(t, err)
	assert.DeepEqual(t, out.Config.Healthcheck, &model.Healthcheck{
		Test:      []string{"true"},
		Interval:  model.Duration(30 * time.Second),
		Timeout:   model.Duration(30 * time.Second),
		Retries:   5,
		OnFailure: model.HealthOnFailureNone,

		MaxLogCount: new(5),
		MaxLogSize:  new(4096),
	})

	res, err = svc.Create(ctx, CreateRequest{
		Argv: []string{"true"},
		Healthcheck: &model.Healthcheck{
			Test:        []string{"true"},
			Startup:     &model.StartupHealthcheck{Test: []string{"up"}, Retries: 3},
			MaxLogCount: new(0),
			MaxLogSize:  new(0),
		},
	})
	assert.NilError(t, err)
	out, err = svc.Inspect(ctx, res.ID)
	assert.NilError(t, err)
	assert.DeepEqual(t, out.Config.Healthcheck.Startup, &model.StartupHealthcheck{
		Test:     []string{"up"},
		Interval: model.Duration(30 * time.Second),
		Timeout:  model.Duration(30 * time.Second),
		Retries:  3,
	})
	assert.Equal(t, *out.Config.Healthcheck.MaxLogCount, 0)
	assert.Equal(t, *out.Config.Healthcheck.MaxLogSize, 0)

	_, err = svc.Create(ctx, CreateRequest{
		Argv:        []string{"true"},
		Healthcheck: &model.Healthcheck{Test: []string{"true"}, Retries: -1},
	})
	assert.ErrorContains(t, err, "retries must be at least 1")
}

// writeRunning writes the state file of a monitor whose run started at
// startedAt.
func writeRunning(t *testing.T, commandDir, startedAt string) {
	t.Helper()
	assert.NilError(t, monstate.WriteState(commandDir, monstate.State{
		State:  model.EventTypeRunning,
		Detail: model.CommandState{StartedAt: startedAt},
	}))
}

// putHealth stores h as the health of id. It may be called from any
// goroutine.
func putHealth(ctx context.Context, svc *Service, id string, h model.HealthState) error {
	st, err := svc.openStore(ctx, true)
	if err != nil {
		return err
	}
	_, _, err = st.UpdateCommandHealth(ctx, id,
		func(*model.HealthState) (*model.HealthState, error) { return &h, nil })
	return err
}

// later runs f after d in a goroutine and reports its error to t once the test
// ends.
func later(t *testing.T, d time.Duration, f func() error) {
	t.Helper()
	errc := make(chan error, 1)
	go func() {
		time.Sleep(d)
		errc <- f()
	}()
	t.Cleanup(func() { assert.NilError(t, <-errc) })
}

func TestWaitHealthy(t *testing.T) {
	const startedAt = "2026-12-19T00:00:00Z"
	hc := &model.Healthcheck{Test: []string{"true"}}
	setup := func(t *testing.T, withHealthcheck bool) (*Service, string, string) {
		t.Helper()
		svc := NewService(testConfig(t, t.TempDir()))
		t.Cleanup(func() { svc.Close() })
		req := CreateRequest{Name: "w", Argv: []string{"true"}}
		if withHealthcheck {
			req.Healthcheck = hc
		}
		id, dir := createForFold(t, svc, req)
		writeRunning(t, dir, startedAt)
		return svc, id, dir
	}
	wait := func(t *testing.T, svc *Service, id string) error {
		t.Helper()
		results, err := svc.Wait(t.Context(), WaitRequest{
			Targets:   []string{id},
			Condition: WaitConditionHealthy,
			Interval:  20 * time.Millisecond,
		})
		assert.NilError(t, err)
		assert.Equal(t, len(results), 1)
		return results[0].Err
	}

	t.Run("no healthcheck", func(t *testing.T) {
		svc, id, _ := setup(t, false)
		err := wait(t, svc, id)
		assert.Assert(t, errors.Is(err, ErrNoHealthcheck), "err = %v", err)
	})

	t.Run("healthy", func(t *testing.T) {
		svc, id, _ := setup(t, true)
		// A healthy state of an earlier run does not count.
		assert.NilError(t, putHealth(t.Context(), svc, id, model.HealthState{
			Status: model.HealthStatusHealthy, RunStartedAt: "2026-12-18T00:00:00Z",
		}))
		later(t, 200*time.Millisecond, func() error {
			return putHealth(context.Background(), svc, id, model.HealthState{
				Status: model.HealthStatusHealthy, RunStartedAt: startedAt,
			})
		})
		start := time.Now()
		assert.NilError(t, wait(t, svc, id))
		assert.Assert(t, time.Since(start) >= 200*time.Millisecond)
	})

	t.Run("unhealthy", func(t *testing.T) {
		svc, id, _ := setup(t, true)
		later(t, 100*time.Millisecond, func() error {
			return putHealth(context.Background(), svc, id, model.HealthState{
				Status: model.HealthStatusUnhealthy, FailingStreak: 3, RunStartedAt: startedAt,
			})
		})
		err := wait(t, svc, id)
		assert.Assert(t, errors.Is(err, ErrUnhealthy), "err = %v", err)
	})

	t.Run("run ends", func(t *testing.T) {
		svc, id, dir := setup(t, true)
		later(t, 100*time.Millisecond, func() error {
			code := 4
			if err := monstate.AppendExit(dir, monstate.Exit{
				Timestamp: "2026-12-19T00:00:01.000000000Z", ExitCode: code,
			}); err != nil {
				return err
			}
			return monstate.WriteState(dir, monstate.State{
				State:    model.EventTypeExited,
				ExitCode: &code,
				Detail:   model.CommandState{StartedAt: startedAt},
			})
		})
		results, err := svc.Wait(t.Context(), WaitRequest{
			Targets:   []string{id},
			Condition: WaitConditionHealthy,
			Interval:  20 * time.Millisecond,
		})
		assert.NilError(t, err)
		assert.Assert(t, errors.Is(results[0].Err, ErrRunEnded), "err = %v", results[0].Err)
		assert.Assert(t, results[0].ExitCode != nil)
		assert.Equal(t, *results[0].ExitCode, 4)
	})
}
