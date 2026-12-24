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
// for the run, once the regular probe that ended with r is recorded. runStartedAt is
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
	next.Log = appendLog(hc, current.Log, r)
	if r.Passed() {
		next.Status = model.HealthStatusHealthy
		next.FailingStreak = 0
		return next
	}
	if current.Status == model.HealthStatusStarting &&
		inStartPeriod(hc, runStartedAt, r.Start) {
		return next
	}
	next.FailingStreak++
	if next.FailingStreak >= hc.Retries {
		next.Status = model.HealthStatusUnhealthy
	}
	return next
}

// NextStartup is [Next] for a probe that ran hc.Startup. The command stays
// starting: a passed startup only lets the regular probe decide its health.
//
// The startup is over once hc.Startup.Success probes of the run have passed.
// Passes and failures add up over the run, as they do in podman: a failure
// between two passes does not start the count over. The result of a probe that
// raced with the one that ended the startup is only logged.
func NextStartup(
	hc model.Healthcheck,
	current model.HealthState,
	r ProbeResult,
) model.HealthState {
	next := current
	next.Log = appendLog(hc, current.Log, r)
	if current.Startup.Passed {
		return next
	}
	if !r.Passed() {
		next.Startup.Failures++
		return next
	}
	next.Startup.Successes++
	next.Startup.Passed = next.Startup.Successes >= max(hc.Startup.Success, 1)
	return next
}

// StartupFailed reports whether h has used up the retries of the startup
// probe, which restarts the command.
func StartupFailed(hc model.Healthcheck, h model.HealthState) bool {
	return hc.Startup != nil && hc.Startup.Retries > 0 &&
		!h.Startup.Passed && h.Startup.Failures >= hc.Startup.Retries
}

// Phase returns the phase the healthcheck hc of a run is in at now, given the
// health h of the run and when the run started.
func Phase(
	hc model.Healthcheck,
	h model.HealthState,
	runStartedAt, now time.Time,
) model.HealthPhase {
	switch {
	case hc.Startup != nil && !h.Startup.Passed:
		return model.HealthPhaseStartup
	case h.Status == model.HealthStatusStarting &&
		hc.StartInterval != 0 && hc.StartInterval != hc.Interval &&
		inStartPeriod(hc, runStartedAt, now):
		return model.HealthPhaseStart
	}
	return model.HealthPhaseRegular
}

// inStartPeriod reports whether at is within the start period of a run.
//
// The wall clock can step back, which puts at ahead of runStartedAt. A
// healthcheck without a start period must count its failures even then.
func inStartPeriod(hc model.Healthcheck, runStartedAt, at time.Time) bool {
	return hc.StartPeriod > 0 && at.Sub(runStartedAt) < time.Duration(hc.StartPeriod)
}

// PhaseInterval returns the time between two probes of phase.
func PhaseInterval(hc model.Healthcheck, phase model.HealthPhase) time.Duration {
	switch {
	case phase == model.HealthPhaseStartup && hc.Startup != nil:
		return time.Duration(hc.Startup.Interval)
	case phase == model.HealthPhaseStart && hc.StartInterval != 0:
		return time.Duration(hc.StartInterval)
	}
	return time.Duration(hc.Interval)
}

func appendLog(
	hc model.Healthcheck,
	log []model.HealthLogEntry,
	r ProbeResult,
) []model.HealthLogEntry {
	log = append(slices.Clone(log), r.LogEntry())
	if limit := hc.LogCount(); limit > 0 && len(log) > limit {
		log = log[len(log)-limit:]
	}
	return log
}
