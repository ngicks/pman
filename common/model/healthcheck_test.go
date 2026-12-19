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

	cfg.Healthcheck = nil
	data, err = json.Marshal(cfg)
	assert.NilError(t, err)
	assert.Assert(t, !jsonHasKey(t, data, "healthcheck"))
}

func TestIsEventTypeHealthStatus(t *testing.T) {
	assert.Assert(t, IsEventType(string(EventTypeHealthStatus)))
}
