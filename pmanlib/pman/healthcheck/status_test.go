package healthcheck_test

import (
	"testing"
	"time"

	"gotest.tools/v3/assert"

	"github.com/ngicks/pman/common/model"
	"github.com/ngicks/pman/pmanlib/pman/healthcheck"
)

const runStartedAt = "2026-12-19T00:00:00Z"

var run = &model.CommandState{StartedAt: runStartedAt, MonitorPID: 42, RestartCount: 1}

var runStart = time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)

func probeAt(after time.Duration, exitCode int) healthcheck.ProbeResult {
	return healthcheck.ProbeResult{
		Start:    runStart.Add(after),
		End:      runStart.Add(after + time.Millisecond),
		ExitCode: exitCode,
	}
}

func testHealthcheck() model.Healthcheck {
	return model.Healthcheck{
		Test:        []string{"true"},
		Interval:    model.Duration(time.Second),
		Timeout:     model.Duration(time.Second),
		StartPeriod: model.Duration(10 * time.Second),
		Retries:     2,
		OnFailure:   model.HealthOnFailureNone,
	}
}

func TestCurrent(t *testing.T) {
	hc := testHealthcheck()
	stored := &model.HealthState{
		Status:          model.HealthStatusHealthy,
		RunStartedAt:    runStartedAt,
		RunMonitorPid:   42,
		RunRestartCount: 1,
		Log:             []model.HealthLogEntry{{ExitCode: 0}},
	}
	starting := &model.HealthState{
		Status:          model.HealthStatusStarting,
		RunStartedAt:    runStartedAt,
		RunMonitorPid:   42,
		RunRestartCount: 1,
	}
	running := model.EventTypeRunning

	assert.Assert(t, healthcheck.Current(nil, running, run, stored) == nil)
	assert.Assert(t, healthcheck.Current(&hc, model.EventTypeExited, run, stored) == nil)
	assert.Assert(t, healthcheck.Current(&hc, model.EventTypeStarting, run, stored) == nil)
	assert.DeepEqual(t, healthcheck.Current(&hc, running, run, nil), starting)
	assert.DeepEqual(t, healthcheck.Current(&hc, running, run, stored), stored)

	// A health of an earlier run of the command starts over.
	for name, mutate := range map[string]func(h *model.HealthState){
		"started earlier":     func(h *model.HealthState) { h.RunStartedAt = "2026-12-18T00:00:00Z" },
		"another monitor":     func(h *model.HealthState) { h.RunMonitorPid = 7 },
		"restarted by policy": func(h *model.HealthState) { h.RunRestartCount = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			other := *stored
			mutate(&other)
			assert.DeepEqual(t, healthcheck.Current(&hc, running, run, &other), starting)
		})
	}
}

func TestNext(t *testing.T) {
	hc := testHealthcheck()
	type step struct {
		probe      healthcheck.ProbeResult
		wantStatus model.HealthStatus
		wantStreak int
	}
	for _, tc := range []struct {
		name  string
		steps []step
	}{
		{
			name: "a pass during the start period turns healthy",
			steps: []step{
				{probeAt(time.Second, 0), model.HealthStatusHealthy, 0},
			},
		},
		{
			name: "failures during the start period count for nothing",
			steps: []step{
				{probeAt(time.Second, 1), model.HealthStatusStarting, 0},
				{probeAt(2*time.Second, 1), model.HealthStatusStarting, 0},
				{probeAt(3*time.Second, 1), model.HealthStatusStarting, 0},
			},
		},
		{
			name: "failures after the start period turn unhealthy at retries",
			steps: []step{
				{probeAt(11*time.Second, 1), model.HealthStatusStarting, 1},
				{probeAt(12*time.Second, 1), model.HealthStatusUnhealthy, 2},
				{probeAt(13*time.Second, 1), model.HealthStatusUnhealthy, 3},
				{probeAt(14*time.Second, 0), model.HealthStatusHealthy, 0},
			},
		},
		{
			name: "a healthy command counts failures within the start period",
			steps: []step{
				{probeAt(time.Second, 0), model.HealthStatusHealthy, 0},
				{probeAt(2*time.Second, 1), model.HealthStatusHealthy, 1},
				{probeAt(3*time.Second, 0), model.HealthStatusHealthy, 0},
				{probeAt(4*time.Second, 1), model.HealthStatusHealthy, 1},
				{probeAt(5*time.Second, 1), model.HealthStatusUnhealthy, 2},
			},
		},
		{
			name: "a timeout fails",
			steps: []step{
				{
					healthcheck.ProbeResult{Start: runStart.Add(time.Minute), TimedOut: true},
					model.HealthStatusStarting, 1,
				},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := *healthcheck.Current(&hc, model.EventTypeRunning, run, nil)
			for i, s := range tc.steps {
				h = healthcheck.Next(hc, h, runStart, s.probe)
				assert.Equal(t, h.Status, s.wantStatus, "step %d", i)
				assert.Equal(t, h.FailingStreak, s.wantStreak, "step %d", i)
				assert.Equal(t, len(h.Log), i+1, "step %d", i)
				assert.Equal(t, h.RunStartedAt, runStartedAt)
			}
		})
	}
}

func TestNextKeepsTheLastProbes(t *testing.T) {
	hc := testHealthcheck()
	for _, tc := range []struct {
		name     string
		maxCount *int
		want     int
	}{
		{name: "default", want: 5},
		{name: "limit", maxCount: new(2), want: 2},
		{name: "unlimited", maxCount: new(0), want: 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hc.MaxLogCount = tc.maxCount
			h := *healthcheck.Current(&hc, model.EventTypeRunning, run, nil)
			for i := range 7 {
				h = healthcheck.Next(hc, h, runStart, probeAt(time.Duration(i)*time.Second, i))
			}
			assert.Equal(t, len(h.Log), tc.want)
			assert.Equal(t, h.Log[0].ExitCode, 7-tc.want)
			assert.Equal(t, h.Log[tc.want-1].ExitCode, 6)
		})
	}
}

// A clock that steps back dates a probe before the run it probed.
func TestNextWithoutStartPeriodCountsAnEarlyProbe(t *testing.T) {
	hc := testHealthcheck()
	hc.StartPeriod = 0
	h := *healthcheck.Current(&hc, model.EventTypeRunning, run, nil)

	h = healthcheck.Next(hc, h, runStart, probeAt(-8*time.Second, 1))

	assert.Equal(t, h.FailingStreak, 1)
}

func TestNextStartup(t *testing.T) {
	hc := testHealthcheck()
	hc.Startup = &model.StartupHealthcheck{Test: []string{"true"}}
	start := func() model.HealthState {
		return *healthcheck.Current(&hc, model.EventTypeRunning, run, nil)
	}

	t.Run("the first pass ends the startup by default", func(t *testing.T) {
		h := healthcheck.NextStartup(hc, start(), probeAt(time.Hour, 1))
		assert.DeepEqual(t, h.Startup, model.StartupHealthState{Failures: 1})
		// A failed startup probe never counts toward the retries of the
		// regular one, even past the start period.
		assert.Equal(t, h.FailingStreak, 0)
		h = healthcheck.NextStartup(hc, h, probeAt(time.Hour, 0))
		assert.DeepEqual(t, h.Startup,
			model.StartupHealthState{Passed: true, Successes: 1, Failures: 1})
		assert.Equal(t, h.Status, model.HealthStatusStarting)
		assert.Equal(t, len(h.Log), 2)
	})

	t.Run("passes add up over failures", func(t *testing.T) {
		hc := hc
		hc.Startup = &model.StartupHealthcheck{Test: []string{"true"}, Success: 2}
		h := healthcheck.NextStartup(hc, start(), probeAt(0, 0))
		h = healthcheck.NextStartup(hc, h, probeAt(0, 1))
		assert.Assert(t, !h.Startup.Passed)
		h = healthcheck.NextStartup(hc, h, probeAt(0, 0))
		assert.Assert(t, h.Startup.Passed)
	})

	t.Run("a late result is only logged", func(t *testing.T) {
		h := healthcheck.NextStartup(hc, start(), probeAt(0, 0))
		late := healthcheck.NextStartup(hc, h, probeAt(0, 1))
		assert.DeepEqual(t, late.Startup, h.Startup)
		assert.Equal(t, len(late.Log), 2)
	})
}

func TestStartupFailed(t *testing.T) {
	hc := testHealthcheck()
	failures := func(n int, passed bool) model.HealthState {
		return model.HealthState{Startup: model.StartupHealthState{Failures: n, Passed: passed}}
	}
	assert.Assert(t, !healthcheck.StartupFailed(hc, failures(9, false)))
	hc.Startup = &model.StartupHealthcheck{}
	assert.Assert(t, !healthcheck.StartupFailed(hc, failures(9, false)))
	hc.Startup.Retries = 2
	assert.Assert(t, !healthcheck.StartupFailed(hc, failures(1, false)))
	assert.Assert(t, healthcheck.StartupFailed(hc, failures(2, false)))
	assert.Assert(t, !healthcheck.StartupFailed(hc, failures(2, true)))
}

func TestPhase(t *testing.T) {
	plain := testHealthcheck()
	plain.Interval = model.Duration(time.Minute)
	withStart := plain
	withStart.StartInterval = model.Duration(time.Second)
	sameInterval := plain
	sameInterval.StartInterval = plain.Interval
	withStartup := withStart
	withStartup.Startup = &model.StartupHealthcheck{Interval: model.Duration(2 * time.Second)}

	starting := model.HealthState{Status: model.HealthStatusStarting}
	healthy := model.HealthState{Status: model.HealthStatusHealthy}
	passed := starting
	passed.Startup.Passed = true
	within, after := runStart.Add(9*time.Second), runStart.Add(10*time.Second)

	for _, tc := range []struct {
		name     string
		hc       model.Healthcheck
		health   model.HealthState
		now      time.Time
		want     model.HealthPhase
		interval time.Duration
	}{
		{"no start interval", plain, starting, within, model.HealthPhaseRegular, time.Minute},
		{"start period", withStart, starting, within, model.HealthPhaseStart, time.Second},
		{"start period over", withStart, starting, after, model.HealthPhaseRegular, time.Minute},
		{"healthy early", withStart, healthy, within, model.HealthPhaseRegular, time.Minute},
		{"same interval", sameInterval, starting, within, model.HealthPhaseRegular, time.Minute},
		{"startup", withStartup, starting, after, model.HealthPhaseStartup, 2 * time.Second},
		{"startup passed", withStartup, passed, within, model.HealthPhaseStart, time.Second},
		{"startup passed late", withStartup, passed, after, model.HealthPhaseRegular, time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := healthcheck.Phase(tc.hc, tc.health, runStart, tc.now)
			assert.Equal(t, got, tc.want)
			assert.Equal(t, healthcheck.PhaseInterval(tc.hc, got), tc.interval)
		})
	}
}
