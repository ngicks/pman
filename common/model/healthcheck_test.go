package model

import (
	"encoding/json"
	"testing"
	"time"

	"gotest.tools/v3/assert"
)

func validHealthcheck() *Healthcheck {
	return &Healthcheck{
		Test:      []string{"true"},
		Interval:  Duration(DefaultHealthcheckInterval),
		Timeout:   Duration(DefaultHealthcheckTimeout),
		Retries:   DefaultHealthcheckRetries,
		OnFailure: HealthOnFailureNone,
	}
}

func validStartup() *StartupHealthcheck {
	return &StartupHealthcheck{
		Test:     []string{"true"},
		Interval: Duration(DefaultHealthcheckInterval),
		Timeout:  Duration(DefaultHealthcheckTimeout),
	}
}

func TestCommandConfigValidateHealthcheck(t *testing.T) {
	for _, tc := range []struct {
		name    string
		mutate  func(h *Healthcheck)
		wantErr string
	}{
		{name: "valid", mutate: func(*Healthcheck) {}},
		{
			name:   "start period",
			mutate: func(h *Healthcheck) { h.StartPeriod = Duration(time.Second) },
		},
		{
			name:    "no test",
			mutate:  func(h *Healthcheck) { h.Test = nil },
			wantErr: "healthcheck: test needs a program name",
		},
		{
			name:    "empty program name",
			mutate:  func(h *Healthcheck) { h.Test = []string{"", "x"} },
			wantErr: "healthcheck: test needs a program name",
		},
		{
			name:    "zero interval",
			mutate:  func(h *Healthcheck) { h.Interval = 0 },
			wantErr: "healthcheck: interval must be positive: 0s",
		},
		{
			name:    "negative timeout",
			mutate:  func(h *Healthcheck) { h.Timeout = Duration(-time.Second) },
			wantErr: "healthcheck: timeout must be positive: -1s",
		},
		{
			name:    "negative start period",
			mutate:  func(h *Healthcheck) { h.StartPeriod = Duration(-time.Second) },
			wantErr: "healthcheck: start_period must be non-negative: -1s",
		},
		{
			name:    "zero retries",
			mutate:  func(h *Healthcheck) { h.Retries = 0 },
			wantErr: "healthcheck: retries must be at least 1: 0",
		},
		{
			name:    "unknown on failure",
			mutate:  func(h *Healthcheck) { h.OnFailure = "reboot" },
			wantErr: `healthcheck: invalid on_failure "reboot"`,
		},
		{
			name:    "empty on failure",
			mutate:  func(h *Healthcheck) { h.OnFailure = "" },
			wantErr: `healthcheck: invalid on_failure ""`,
		},
		{
			name: "start interval, startup and unlimited log",
			mutate: func(h *Healthcheck) {
				h.StartInterval = Duration(time.Second)
				h.Startup = validStartup()
				h.MaxLogCount = new(0)
				h.MaxLogSize = new(0)
			},
		},
		{
			name:    "negative start interval",
			mutate:  func(h *Healthcheck) { h.StartInterval = Duration(-time.Second) },
			wantErr: "healthcheck: start_interval must be non-negative: -1s",
		},
		{
			name:    "negative log count",
			mutate:  func(h *Healthcheck) { h.MaxLogCount = new(-1) },
			wantErr: "healthcheck: max_log_count must be non-negative: -1",
		},
		{
			name:    "negative log size",
			mutate:  func(h *Healthcheck) { h.MaxLogSize = new(-1) },
			wantErr: "healthcheck: max_log_size must be non-negative: -1",
		},
		{
			name: "startup without test",
			mutate: func(h *Healthcheck) {
				h.Startup = validStartup()
				h.Startup.Test = nil
			},
			wantErr: "healthcheck: startup test needs a program name",
		},
		{
			name: "startup zero interval",
			mutate: func(h *Healthcheck) {
				h.Startup = validStartup()
				h.Startup.Interval = 0
			},
			wantErr: "healthcheck: startup interval must be positive: 0s",
		},
		{
			name: "startup zero timeout",
			mutate: func(h *Healthcheck) {
				h.Startup = validStartup()
				h.Startup.Timeout = 0
			},
			wantErr: "healthcheck: startup timeout must be positive: 0s",
		},
		{
			name: "startup negative retries",
			mutate: func(h *Healthcheck) {
				h.Startup = validStartup()
				h.Startup.Retries = -1
			},
			wantErr: "healthcheck: startup retries must be non-negative: -1",
		},
		{
			name: "startup negative success",
			mutate: func(h *Healthcheck) {
				h.Startup = validStartup()
				h.Startup.Success = -1
			},
			wantErr: "healthcheck: startup success must be non-negative: -1",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validCommandConfig()
			cfg.Healthcheck = validHealthcheck()
			tc.mutate(cfg.Healthcheck)
			err := cfg.ValidateCreate()
			if tc.wantErr == "" {
				assert.NilError(t, err)
				return
			}
			assert.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func TestIsHealthOnFailure(t *testing.T) {
	for _, s := range []string{"none", "kill", "stop", "restart"} {
		assert.Assert(t, IsHealthOnFailure(s), s)
	}
	assert.Assert(t, !IsHealthOnFailure(""))
	assert.Assert(t, !IsHealthOnFailure("ignore"))
}

func TestCommandConfigHealthcheckRoundTrip(t *testing.T) {
	cfg := validCommandConfig()
	cfg.Healthcheck = validHealthcheck()
	cfg.Healthcheck.NoTimer = true

	data, err := json.Marshal(cfg)
	assert.NilError(t, err)
	var m map[string]json.RawMessage
	assert.NilError(t, json.Unmarshal(data, &m))
	assert.Equal(t, string(m["healthcheck"]),
		`{"test":["true"],"interval":"30s","timeout":"30s","retries":3,`+
			`"on_failure":"none","no_timer":true}`)

	var back CommandConfig
	assert.NilError(t, json.Unmarshal(data, &back))
	assert.DeepEqual(t, back.Healthcheck, cfg.Healthcheck)

	cfg.Healthcheck.StartInterval = Duration(2 * time.Second)
	cfg.Healthcheck.Startup = validStartup()
	cfg.Healthcheck.Startup.Retries = 4
	cfg.Healthcheck.Startup.Success = 2
	// An explicit zero, no limit, is told apart from an unset limit.
	cfg.Healthcheck.MaxLogCount = new(0)
	cfg.Healthcheck.MaxLogSize = new(0)
	data, err = json.Marshal(cfg)
	assert.NilError(t, err)
	assert.NilError(t, json.Unmarshal(data, &m))
	assert.Equal(t, string(m["healthcheck"]),
		`{"test":["true"],"interval":"30s","timeout":"30s","start_interval":"2s","retries":3,`+
			`"on_failure":"none","no_timer":true,`+
			`"startup":{"test":["true"],"interval":"30s","timeout":"30s","retries":4,"success":2},`+
			`"max_log_count":0,"max_log_size":0}`)
	back = CommandConfig{}
	assert.NilError(t, json.Unmarshal(data, &back))
	assert.DeepEqual(t, back.Healthcheck, cfg.Healthcheck)

	cfg.Healthcheck = nil
	data, err = json.Marshal(cfg)
	assert.NilError(t, err)
	assert.Assert(t, !jsonHasKey(t, data, "healthcheck"))
}

func TestHealthcheckLogLimits(t *testing.T) {
	h := validHealthcheck()
	assert.Equal(t, h.LogCount(), 5)
	assert.Equal(t, h.LogSize(), 4096)
	h.MaxLogCount, h.MaxLogSize = new(0), new(7)
	assert.Equal(t, h.LogCount(), 0)
	assert.Equal(t, h.LogSize(), 7)
}

func TestIsHealthPhase(t *testing.T) {
	for _, s := range []string{"startup", "start", "regular"} {
		assert.Assert(t, IsHealthPhase(s), s)
	}
	assert.Assert(t, !IsHealthPhase(""))
	assert.Assert(t, !IsHealthPhase("later"))
}

func TestIsEventTypeHealthStatus(t *testing.T) {
	assert.Assert(t, IsEventType(string(EventTypeHealthStatus)))
}
