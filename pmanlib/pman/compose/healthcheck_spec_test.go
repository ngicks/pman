package compose_test

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v4"
	"gotest.tools/v3/assert"
	"gotest.tools/v3/assert/cmp"

	"github.com/ngicks/go-common/contextkey"
	"github.com/ngicks/pman/common/model"
	"github.com/ngicks/pman/pmanlib/pman/compose"
)

// healthcheckYAML appends fields to the only command of a compose file.
func healthcheckYAML(fields string) string {
	return `name: hc-test
commands:
  foo:
    args: ["./foo"]
    env:
      - PORT=8080
` + fields
}

func TestHealthcheckNormalize(t *testing.T) {
	for _, tc := range []struct {
		name   string
		fields string
		want   *model.Healthcheck
	}{
		{name: "absent", fields: ""},
		{
			name:   "CMD list",
			fields: "    healthcheck:\n      test: [CMD, curl, -f, localhost]\n",
			want:   &model.Healthcheck{Test: []string{"curl", "-f", "localhost"}},
		},
		{
			name:   "CMD-SHELL list",
			fields: "    healthcheck:\n      test: [CMD-SHELL, \"curl -f localhost || exit 1\"]\n",
			want: &model.Healthcheck{
				Test: []string{"sh", "-c", "curl -f localhost || exit 1"},
			},
		},
		{
			name:   "plain string is CMD-SHELL",
			fields: "    healthcheck:\n      test: curl -f localhost\n",
			want:   &model.Healthcheck{Test: []string{"sh", "-c", "curl -f localhost"}},
		},
		{
			name:   "test interpolates with the command env",
			fields: "    healthcheck:\n      test: [CMD, curl, \"localhost:${PORT}\"]\n",
			want:   &model.Healthcheck{Test: []string{"curl", "localhost:8080"}},
		},
		{
			name:   "escaped dollar reaches the probe",
			fields: "    healthcheck:\n      test: kill -0 \"$$PMAN_MAIN_PID\"\n",
			want: &model.Healthcheck{
				Test: []string{"sh", "-c", `kill -0 "$PMAN_MAIN_PID"`},
			},
		},
		{
			name: "every option",
			fields: `    healthcheck:
      test: [CMD, "true"]
      interval: 10s
      timeout: 3
      start_period: 1m
      retries: 5
      on_failure: restart
`,
			want: &model.Healthcheck{
				Test:        []string{"true"},
				Interval:    model.Duration(10 * time.Second),
				Timeout:     model.Duration(3 * time.Second),
				StartPeriod: model.Duration(time.Minute),
				Retries:     5,
				OnFailure:   model.HealthOnFailureRestart,
			},
		},
		{
			name: "start interval, startup and log limits",
			fields: `    healthcheck:
      test: [CMD, "true"]
      start_interval: 2s
      startup_test: curl "localhost:${PORT}"
      startup_interval: 1
      startup_timeout: 4s
      startup_retries: 10
      startup_success: 2
      max_log_count: 0
      max_log_size: 100
`,
			want: &model.Healthcheck{
				Test:          []string{"true"},
				StartInterval: model.Duration(2 * time.Second),
				Startup: &model.StartupHealthcheck{
					Test:     []string{"sh", "-c", `curl "localhost:8080"`},
					Interval: model.Duration(time.Second),
					Timeout:  model.Duration(4 * time.Second),
					Retries:  10,
					Success:  2,
				},
				MaxLogCount: new(0),
				MaxLogSize:  new(100),
			},
		},
		{
			name: "startup test NONE",
			fields: "    healthcheck:\n      test: [CMD, \"true\"]\n" +
				"      startup_test: [NONE]\n      startup_retries: 3\n",
			want: &model.Healthcheck{Test: []string{"true"}},
		},
		{
			name:   "zero start period",
			fields: "    healthcheck:\n      test: [CMD, \"true\"]\n      start_period: 0s\n",
			want:   &model.Healthcheck{Test: []string{"true"}},
		},
		{
			name:   "interval disable",
			fields: "    healthcheck:\n      test: [CMD, \"true\"]\n      interval: disable\n",
			want:   &model.Healthcheck{Test: []string{"true"}, NoTimer: true},
		},
		{
			name:   "NONE",
			fields: "    healthcheck:\n      test: [NONE]\n",
		},
		{
			name:   "disable",
			fields: "    healthcheck:\n      disable: true\n      interval: 5s\n",
		},
		{
			name:   "disable with NONE",
			fields: "    healthcheck:\n      disable: true\n      test: [NONE]\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec, err := normalizeYAML(t, t.Context(), healthcheckYAML(tc.fields))
			assert.NilError(t, err)
			assert.DeepEqual(t, spec.Commands[0].Healthcheck, tc.want)
		})
	}
}

func TestHealthcheckNormalizeInvalid(t *testing.T) {
	for _, tc := range []struct {
		name   string
		fields string
		want   string
	}{
		{
			name:   "no test",
			fields: "    healthcheck:\n      interval: 5s\n",
			want:   "healthcheck: test is required",
		},
		{
			name:   "CMD without program",
			fields: "    healthcheck:\n      test: [CMD]\n",
			want:   "needs a program name",
		},
		{
			name:   "CMD-SHELL with two strings",
			fields: "    healthcheck:\n      test: [CMD-SHELL, a, b]\n",
			want:   "takes exactly one command string",
		},
		{
			name:   "unknown leading word",
			fields: "    healthcheck:\n      test: [curl, localhost]\n",
			want:   `test must start with CMD, CMD-SHELL or NONE, got "curl"`,
		},
		{
			name:   "NONE with arguments",
			fields: "    healthcheck:\n      test: [NONE, x]\n",
			want:   "takes no arguments",
		},
		{
			name:   "disable with a test",
			fields: "    healthcheck:\n      disable: true\n      test: [CMD, \"true\"]\n",
			want:   "disable and test cannot be set together",
		},
		{
			name:   "zero interval",
			fields: "    healthcheck:\n      test: [CMD, \"true\"]\n      interval: 0s\n",
			want:   `invalid interval "0s"`,
		},
		{
			name:   "bad timeout",
			fields: "    healthcheck:\n      test: [CMD, \"true\"]\n      timeout: soon\n",
			want:   `invalid timeout "soon"`,
		},
		{
			name:   "negative start period",
			fields: "    healthcheck:\n      test: [CMD, \"true\"]\n      start_period: -1s\n",
			want:   `invalid start_period "-1s"`,
		},
		{
			name:   "zero retries",
			fields: "    healthcheck:\n      test: [CMD, \"true\"]\n      retries: 0\n",
			want:   "retries must be at least 1: 0",
		},
		{
			name:   "bad on_failure",
			fields: "    healthcheck:\n      test: [CMD, \"true\"]\n      on_failure: explode\n",
			want:   `invalid on_failure "explode"`,
		},
		{
			name:   "zero start interval",
			fields: "    healthcheck:\n      test: [CMD, \"true\"]\n      start_interval: 0\n",
			want:   `invalid start_interval "0"`,
		},
		{
			name:   "startup option without startup test",
			fields: "    healthcheck:\n      test: [CMD, \"true\"]\n      startup_retries: 0\n",
			want:   "startup_retries needs startup_test",
		},
		{
			name:   "startup test unknown leading word",
			fields: "    healthcheck:\n      test: [CMD, \"true\"]\n      startup_test: [curl]\n",
			want:   `startup_test must start with CMD, CMD-SHELL or NONE, got "curl"`,
		},
		{
			name: "negative startup success",
			fields: "    healthcheck:\n      test: [CMD, \"true\"]\n" +
				"      startup_test: [CMD, \"true\"]\n      startup_success: -1\n",
			want: "startup_success must be non-negative: -1",
		},
		{
			name:   "negative log count",
			fields: "    healthcheck:\n      test: [CMD, \"true\"]\n      max_log_count: -1\n",
			want:   "max_log_count must be non-negative: -1",
		},
		{
			name:   "negative log size",
			fields: "    healthcheck:\n      test: [CMD, \"true\"]\n      max_log_size: -2\n",
			want:   "max_log_size must be non-negative: -2",
		},
		{
			name:   "test interpolation",
			fields: "    healthcheck:\n      test: \"${PMAN_TEST_HC_UNSET_VAR:?must be set}\"\n",
			want:   "healthcheck: test interpolation",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := normalizeYAML(t, t.Context(), healthcheckYAML(tc.fields))
			assert.Assert(t, cmp.ErrorContains(err, tc.want))
			assert.Assert(t, cmp.ErrorContains(err, `command "foo"`))
		})
	}
}

func TestHealthcheckDecodeInvalidForm(t *testing.T) {
	_, err := decodeYAML(t, healthcheckYAML("    healthcheck:\n      test: {a: b}\n"))
	assert.ErrorContains(t, err, "healthcheck test must be a list or a string")
}

func TestHealthcheckUnknownFieldWarnings(t *testing.T) {
	var buf bytes.Buffer
	ctx := contextkey.WithSlogLogger(
		t.Context(),
		slog.New(slog.NewTextHandler(&buf, nil)),
	)
	_, err := normalizeYAML(t, ctx, healthcheckYAML(`    healthcheck:
      test: [CMD, "true"]
      kind: 1s
      command: x
`))
	assert.NilError(t, err)

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	assert.Equal(t, len(lines), 2, "one warning per unknown key:\n%s", buf.String())
	for i, field := range []string{"field=command", "field=kind"} {
		assert.Assert(t, cmp.Contains(lines[i], "ignoring unrecognized healthcheck field"))
		assert.Assert(t, cmp.Contains(lines[i], field))
		assert.Assert(t, cmp.Contains(lines[i], "command=foo"))
	}
}

func TestHealthyConditionNeedsHealthcheck(t *testing.T) {
	const base = `name: hc-test
commands:
  db:
    args: ["./db"]
%s  api:
    args: ["./api"]
    after:
      db:
        condition: healthy
`
	t.Run("without healthcheck", func(t *testing.T) {
		_, err := normalizeYAML(t, t.Context(), strings.Replace(base, "%s", "", 1))
		assert.ErrorContains(t, err,
			`command "api": after: dependency "db" has no healthcheck for condition healthy`)
	})
	t.Run("with disabled healthcheck", func(t *testing.T) {
		_, err := normalizeYAML(t, t.Context(), strings.Replace(
			base, "%s", "    healthcheck:\n      test: [NONE]\n", 1))
		assert.ErrorContains(t, err, `dependency "db" has no healthcheck`)
	})
	t.Run("with healthcheck", func(t *testing.T) {
		spec, err := normalizeYAML(t, t.Context(), strings.Replace(
			base, "%s", "    healthcheck:\n      test: [CMD, \"true\"]\n", 1))
		assert.NilError(t, err)
		assert.DeepEqual(t, spec.Commands[0].After, []compose.AfterSpec{
			{Name: "db", Condition: compose.ConditionHealthy},
		})
	})
}

func healthcheckCommand() compose.Command {
	return compose.Command{
		Name: "api",
		Args: []string{"./api"},
		Dir:  "/work",
	}
}

func TestHashHealthcheck(t *testing.T) {
	base, err := compose.Hash(healthcheckCommand())
	assert.NilError(t, err)

	withHC := func(hc model.Healthcheck) compose.Command {
		c := healthcheckCommand()
		c.Healthcheck = &hc
		return c
	}
	full := model.Healthcheck{
		Test:        []string{"curl", "-f", "localhost"},
		Interval:    model.Duration(10 * time.Second),
		Timeout:     model.Duration(time.Second),
		StartPeriod: model.Duration(time.Minute),
		Retries:     2,
		OnFailure:   model.HealthOnFailureStop,
	}
	fullHash, err := compose.Hash(withHC(full))
	assert.NilError(t, err)
	assert.Assert(t, fullHash != base, "adding a healthcheck must change the hash")

	again, err := compose.Hash(withHC(full))
	assert.NilError(t, err)
	assert.Equal(t, again, fullHash, "the hash must be stable")

	for _, tc := range []struct {
		name   string
		change func(*model.Healthcheck)
	}{
		{name: "test", change: func(h *model.Healthcheck) { h.Test = []string{"true"} }},
		{name: "interval", change: func(h *model.Healthcheck) { h.Interval = 0 }},
		{name: "timeout", change: func(h *model.Healthcheck) { h.Timeout = 0 }},
		{name: "start_period", change: func(h *model.Healthcheck) { h.StartPeriod = 0 }},
		{name: "retries", change: func(h *model.Healthcheck) { h.Retries = 3 }},
		{
			name:   "on_failure",
			change: func(h *model.Healthcheck) { h.OnFailure = model.HealthOnFailureKill },
		},
		{name: "no_timer", change: func(h *model.Healthcheck) { h.NoTimer = true }},
		{
			name:   "start_interval",
			change: func(h *model.Healthcheck) { h.StartInterval = model.Duration(time.Second) },
		},
		{
			name: "startup",
			change: func(h *model.Healthcheck) {
				h.Startup = &model.StartupHealthcheck{Test: []string{"true"}}
			},
		},
		{name: "max_log_count", change: func(h *model.Healthcheck) { h.MaxLogCount = new(0) }},
		{name: "max_log_size", change: func(h *model.Healthcheck) { h.MaxLogSize = new(0) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hc := full
			hc.Test = append([]string(nil), full.Test...)
			tc.change(&hc)
			h, err := compose.Hash(withHC(hc))
			assert.NilError(t, err)
			assert.Assert(t, h != fullHash, "changing %s must change the hash", tc.name)
		})
	}
}

func TestHashStartupHealthcheck(t *testing.T) {
	hash := func(s model.StartupHealthcheck) string {
		c := healthcheckCommand()
		c.Healthcheck = &model.Healthcheck{Test: []string{"true"}, Startup: &s}
		h, err := compose.Hash(c)
		assert.NilError(t, err)
		return h
	}
	seen := map[string]string{hash(model.StartupHealthcheck{Test: []string{"a"}}): "base"}
	for name, s := range map[string]model.StartupHealthcheck{
		"test":     {Test: []string{"b"}},
		"interval": {Test: []string{"a"}, Interval: 1},
		"timeout":  {Test: []string{"a"}, Timeout: 1},
		"retries":  {Test: []string{"a"}, Retries: 1},
		"success":  {Test: []string{"a"}, Success: 1},
	} {
		h := hash(s)
		assert.Equal(t, seen[h], "", "%s hashes as another startup probe", name)
		seen[h] = name
	}
}

// The hash is what decides a recreate on up, so a healthcheck that uses none of
// the later fields must keep the hash it had without them.
func TestHashHealthcheckStable(t *testing.T) {
	c := healthcheckCommand()
	c.Healthcheck = &model.Healthcheck{
		Test: []string{"true"}, Interval: model.Duration(time.Second), Retries: 2,
	}
	h, err := compose.Hash(c)
	assert.NilError(t, err)
	assert.Equal(t, h, "sha256:b8bad03c27eea4cb8815cad431b5b7cb37c83fb2d14106f48954a099f2c1ca20")
}

func TestCanonicalizeHealthcheck(t *testing.T) {
	spec, err := normalizeYAML(t, t.Context(), `name: hc-test
commands:
  db:
    args: ["./db"]
    healthcheck:
      test: pg_isready
      interval: disable
      timeout: 5s
      start_period: 30
      retries: 2
      on_failure: kill
      start_interval: 1s
      startup_test: [CMD, pg_up]
      startup_interval: 2s
      startup_timeout: 3s
      startup_retries: 4
      startup_success: 5
      max_log_count: 0
      max_log_size: 0
  api:
    args: ["./api"]
    healthcheck:
      test: [CMD, curl, -f, localhost]
    after:
      db:
        condition: healthy
  plain:
    args: ["./plain"]
`)
	assert.NilError(t, err)

	got := compose.Canonicalize(spec)
	assert.DeepEqual(t, got.Commands["db"].Healthcheck, &compose.CanonicalHealthcheck{
		Test:        []string{"CMD", "sh", "-c", "pg_isready"},
		Interval:    "disable",
		Timeout:     "5s",
		StartPeriod: "30s",
		Retries:     2,
		OnFailure:   "kill",

		StartInterval:   "1s",
		StartupTest:     []string{"CMD", "pg_up"},
		StartupInterval: "2s",
		StartupTimeout:  "3s",
		StartupRetries:  4,
		StartupSuccess:  5,
		MaxLogCount:     new(0),
		MaxLogSize:      new(0),
	})
	assert.DeepEqual(t, got.Commands["api"].Healthcheck, &compose.CanonicalHealthcheck{
		Test: []string{"CMD", "curl", "-f", "localhost"},
	})
	assert.Assert(t, got.Commands["plain"].Healthcheck == nil)
	assert.Equal(t, got.Commands["api"].After["db"].Condition, "healthy")

	// The canonical document normalizes back to the same commands.
	out, err := yaml.Marshal(got)
	assert.NilError(t, err)
	again, err := normalizeYAML(t, t.Context(), string(out))
	assert.NilError(t, err)
	assert.Equal(t, len(again.Commands), len(spec.Commands))
	for i, c := range spec.Commands {
		assert.DeepEqual(t, again.Commands[i].Healthcheck, c.Healthcheck)
		want, err := compose.Hash(c)
		assert.NilError(t, err)
		h, err := compose.Hash(again.Commands[i])
		assert.NilError(t, err)
		assert.Equal(t, h, want, "command %s", c.Name)
	}
}
