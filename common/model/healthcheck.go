package model

import (
	"errors"
	"fmt"
	"time"
)

// Healthcheck is the probe of [CommandConfig.Healthcheck]. A timer runs the
// probe of a running command every Interval; the probe passes when Test exits
// 0 within Timeout.
type Healthcheck struct {
	// Test is the argv of the probe.
	Test []string `json:"test"`
	// Interval is the time between two probes.
	Interval Duration `json:"interval"`
	// Timeout bounds one probe. A probe that runs out of it fails.
	Timeout Duration `json:"timeout"`
	// StartPeriod is the time after the start of a run during which a failed
	// probe does not count toward Retries while the command is still starting.
	StartPeriod Duration `json:"start_period,omitzero"`
	// StartInterval is the time between two probes while the command is
	// starting and within StartPeriod of the run's start. Zero uses Interval.
	StartInterval Duration `json:"start_interval,omitzero"`
	// Retries is the number of consecutive failed probes that turn the command
	// unhealthy.
	Retries int `json:"retries"`
	// OnFailure is what happens to the command once it turns unhealthy.
	OnFailure HealthOnFailure `json:"on_failure"`
	// NoTimer keeps the probe from running on a timer: only an explicit
	// healthcheck run probes the command.
	NoTimer bool `json:"no_timer,omitzero"`
	// Startup is the probe that has to pass before Test runs for the first
	// time in a run. Nil runs Test from the start.
	Startup *StartupHealthcheck `json:"startup,omitzero"`
	// MaxLogCount is the number of probes [HealthState.Log] keeps, zero being
	// all of them. Nil keeps [DefaultHealthMaxLogCount].
	MaxLogCount *int `json:"max_log_count,omitzero"`
	// MaxLogSize caps the bytes of output one [HealthLogEntry] keeps, zero
	// being no cap. Nil keeps [DefaultHealthMaxLogSize].
	MaxLogSize *int `json:"max_log_size,omitzero"`
}

// StartupHealthcheck is the startup probe of a [Healthcheck]. The command
// stays starting until the probe has passed.
type StartupHealthcheck struct {
	// Test is the argv of the startup probe.
	Test []string `json:"test"`
	// Interval is the time between two startup probes.
	Interval Duration `json:"interval"`
	// Timeout bounds one startup probe. A probe that runs out of it fails.
	Timeout Duration `json:"timeout"`
	// Retries is the number of failed startup probes of a run that restarts
	// the command. Zero never restarts it.
	Retries int `json:"retries,omitzero"`
	// Success is the number of passed startup probes of a run that ends the
	// startup. Zero ends it at the first one.
	Success int `json:"success,omitzero"`
}

// Defaults of the [Healthcheck] fields the creator leaves unset.
const (
	DefaultHealthcheckInterval = 30 * time.Second
	DefaultHealthcheckTimeout  = 30 * time.Second
	DefaultHealthcheckRetries  = 3
	DefaultHealthMaxLogCount   = 5
	DefaultHealthMaxLogSize    = 4096
)

// LogCount returns the number of probes [HealthState.Log] keeps, zero being
// all of them.
func (h *Healthcheck) LogCount() int {
	if h.MaxLogCount == nil {
		return DefaultHealthMaxLogCount
	}
	return *h.MaxLogCount
}

// LogSize returns the cap in bytes on the output of one [HealthLogEntry], zero
// being no cap.
func (h *Healthcheck) LogSize() int {
	if h.MaxLogSize == nil {
		return DefaultHealthMaxLogSize
	}
	return *h.MaxLogSize
}

// Validate rejects a healthcheck that cannot run.
func (h *Healthcheck) Validate() error {
	if len(h.Test) == 0 || h.Test[0] == "" {
		return errors.New("healthcheck: test needs a program name")
	}
	if h.Interval <= 0 {
		return fmt.Errorf(
			"healthcheck: interval must be positive: %s", time.Duration(h.Interval))
	}
	if h.Timeout <= 0 {
		return fmt.Errorf(
			"healthcheck: timeout must be positive: %s", time.Duration(h.Timeout))
	}
	if h.StartPeriod < 0 {
		return fmt.Errorf(
			"healthcheck: start_period must be non-negative: %s", time.Duration(h.StartPeriod))
	}
	if h.StartInterval < 0 {
		return fmt.Errorf(
			"healthcheck: start_interval must be non-negative: %s",
			time.Duration(h.StartInterval))
	}
	if h.Retries < 1 {
		return fmt.Errorf("healthcheck: retries must be at least 1: %d", h.Retries)
	}
	if !IsHealthOnFailure(string(h.OnFailure)) {
		return fmt.Errorf("healthcheck: invalid on_failure %q", h.OnFailure)
	}
	if h.LogCount() < 0 {
		return fmt.Errorf("healthcheck: max_log_count must be non-negative: %d", h.LogCount())
	}
	if h.LogSize() < 0 {
		return fmt.Errorf("healthcheck: max_log_size must be non-negative: %d", h.LogSize())
	}
	if h.Startup != nil {
		return h.Startup.validate()
	}
	return nil
}

func (s *StartupHealthcheck) validate() error {
	if len(s.Test) == 0 || s.Test[0] == "" {
		return errors.New("healthcheck: startup test needs a program name")
	}
	if s.Interval <= 0 {
		return fmt.Errorf(
			"healthcheck: startup interval must be positive: %s", time.Duration(s.Interval))
	}
	if s.Timeout <= 0 {
		return fmt.Errorf(
			"healthcheck: startup timeout must be positive: %s", time.Duration(s.Timeout))
	}
	if s.Retries < 0 {
		return fmt.Errorf("healthcheck: startup retries must be non-negative: %d", s.Retries)
	}
	if s.Success < 0 {
		return fmt.Errorf("healthcheck: startup success must be non-negative: %d", s.Success)
	}
	return nil
}

// HealthPhase is the part of a run's healthcheck a timer probes for. Each
// phase has an interval of its own.
type HealthPhase string

const (
	// HealthPhaseStartup runs the startup probe until it has passed.
	HealthPhaseStartup HealthPhase = "startup"
	// HealthPhaseStart runs the regular probe every StartInterval while the
	// command is starting within its start period.
	HealthPhaseStart HealthPhase = "start"
	// HealthPhaseRegular runs the regular probe every Interval.
	HealthPhaseRegular HealthPhase = "regular"
)

// IsHealthPhase reports whether s is a known [HealthPhase].
func IsHealthPhase(s string) bool {
	switch HealthPhase(s) {
	case HealthPhaseStartup, HealthPhaseStart, HealthPhaseRegular:
		return true
	}
	return false
}

// HealthOnFailure is the action taken on a command that turns unhealthy.
type HealthOnFailure string

const (
	// HealthOnFailureNone only records the unhealthy status.
	HealthOnFailureNone HealthOnFailure = "none"
	// HealthOnFailureKill kills the command with SIGKILL. The restart policy
	// does not restart it.
	HealthOnFailureKill HealthOnFailure = "kill"
	// HealthOnFailureStop stops the command as a stop does. The restart policy
	// does not restart it.
	HealthOnFailureStop HealthOnFailure = "stop"
	// HealthOnFailureRestart restarts the command whatever its restart policy.
	HealthOnFailureRestart HealthOnFailure = "restart"
)

// IsHealthOnFailure reports whether s is a known [HealthOnFailure].
func IsHealthOnFailure(s string) bool {
	switch HealthOnFailure(s) {
	case HealthOnFailureNone, HealthOnFailureKill, HealthOnFailureStop, HealthOnFailureRestart:
		return true
	}
	return false
}

// HealthStatus is the health of a running command that has a healthcheck. The
// empty status means no health: the command has no healthcheck or is not
// running.
type HealthStatus string

const (
	HealthStatusStarting  HealthStatus = "starting"
	HealthStatusHealthy   HealthStatus = "healthy"
	HealthStatusUnhealthy HealthStatus = "unhealthy"
)

// HealthState is the health of one run of a command.
type HealthState struct {
	Status        HealthStatus `json:"status"`
	FailingStreak int          `json:"failing_streak"`
	// RunStartedAt, RunMonitorPid and RunRestartCount are the StartedAt,
	// MonitorPID and RestartCount of the [CommandState] of the run the state
	// belongs to. StartedAt alone has a resolution of one second, and a
	// restart can start the next run within the same second; a restart by
	// pman changes the monitor, and a restart under the restart policy the
	// restart count.
	RunStartedAt    string `json:"run_started_at"`
	RunMonitorPid   int    `json:"run_monitor_pid,omitzero"`
	RunRestartCount int    `json:"run_restart_count,omitzero"`
	// Startup is the progress of the startup probe.
	Startup StartupHealthState `json:"startup,omitzero"`
	// Log holds the last probes, oldest first.
	Log []HealthLogEntry `json:"log,omitzero"`
}

// StartupHealthState is the progress of the startup probe of one run of a
// command. A result of the other kind resets neither count.
type StartupHealthState struct {
	// Passed reports that the startup is over: the regular probe runs.
	Passed    bool `json:"passed,omitzero"`
	Successes int  `json:"successes,omitzero"`
	Failures  int  `json:"failures,omitzero"`
}

// NewHealthState returns the health a run that run describes has before any
// probe: starting, with no failure.
func NewHealthState(run *CommandState) *HealthState {
	return &HealthState{
		Status:          HealthStatusStarting,
		RunStartedAt:    run.StartedAt,
		RunMonitorPid:   run.MonitorPID,
		RunRestartCount: run.RestartCount,
	}
}

// BelongsTo reports whether h is the health of the run that run describes.
func (h *HealthState) BelongsTo(run *CommandState) bool {
	return h.RunStartedAt == run.StartedAt &&
		h.RunMonitorPid == run.MonitorPID &&
		h.RunRestartCount == run.RestartCount
}

// HealthLogEntry is the result of one probe.
type HealthLogEntry struct {
	Start    time.Time `json:"start"`
	End      time.Time `json:"end"`
	ExitCode int       `json:"exit_code"`
	// Output is the combined stdout and stderr of the probe, cut at
	// [Healthcheck.MaxLogSize] bytes.
	Output string `json:"output"`
}
