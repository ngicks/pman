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
	h := *healthcheck.Current(&hc, model.EventTypeRunning, run, nil)
	for i := range model.HealthLogLimit + 2 {
		h = healthcheck.Next(hc, h, runStart, probeAt(time.Duration(i)*time.Second, i))
	}
	assert.Equal(t, len(h.Log), model.HealthLogLimit)
	assert.Equal(t, h.Log[0].ExitCode, 2)
	assert.Equal(t, h.Log[model.HealthLogLimit-1].ExitCode, model.HealthLogLimit+1)
}
