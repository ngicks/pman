package healthcheck

import (
	"slices"
	"time"

	"github.com/ngicks/pman/common/model"
)

// Current returns the health of the current run of a command from the stored
// health. hc is the command's healthcheck, state its state and run the detail
// of its state.
//
// A command without a healthcheck or one that is not running has no health,
// and Current returns nil. A stored health of an earlier run, or none at all,
// reads as starting with no probe logged.
func Current(
	hc *model.Healthcheck,
	state model.EventType,
	run *model.CommandState,
	stored *model.HealthState,
) *model.HealthState {
	if hc == nil || state != model.EventTypeRunning || run == nil {
		return nil
	}
	if stored == nil || !stored.BelongsTo(run) {
		return model.NewHealthState(run)
	}
	h := *stored
	h.Log = slices.Clone(stored.Log)
	return &h
}

// Next returns the health that follows current, the health [Current] returned
// for the run, once the probe that ended with r is recorded. runStartedAt is
// when the run started.
//
// A passed probe makes the command healthy. A failed probe adds to the failing
// streak, and a streak of hc.Retries makes the command unhealthy. While the
// command is still starting, a probe that fails within hc.StartPeriod of the
// run's start is logged but counts for nothing.
func Next(
	hc model.Healthcheck,
	current model.HealthState,
	runStartedAt time.Time,
	r ProbeResult,
) model.HealthState {
	next := current
	next.Log = append(slices.Clone(current.Log), r.LogEntry())
	if over := len(next.Log) - model.HealthLogLimit; over > 0 {
		next.Log = next.Log[over:]
	}
	if r.Passed() {
		next.Status = model.HealthStatusHealthy
		next.FailingStreak = 0
		return next
	}
	if current.Status == model.HealthStatusStarting &&
		r.Start.Sub(runStartedAt) < time.Duration(hc.StartPeriod) {
		return next
	}
	next.FailingStreak++
	if next.FailingStreak >= hc.Retries {
		next.Status = model.HealthStatusUnhealthy
	}
	return next
}
