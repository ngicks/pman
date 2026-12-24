package commands

import (
	"testing"
	"time"

	"github.com/spf13/cobra"
	"gotest.tools/v3/assert"

	"github.com/ngicks/pman/common/model"
)

func TestParseHealthFlags(t *testing.T) {
	for _, tc := range []struct {
		name    string
		args    []string
		want    *model.Healthcheck
		wantErr string
	}{
		{name: "none", args: nil, want: nil},
		{
			name: "shell form",
			args: []string{"--health-cmd", "test -f /tmp/ok"},
			want: &model.Healthcheck{Test: []string{"sh", "-c", "test -f /tmp/ok"}},
		},
		{
			name: "JSON form",
			args: []string{"--health-cmd", `["test", "-f", "/tmp/ok"]`},
			want: &model.Healthcheck{Test: []string{"test", "-f", "/tmp/ok"}},
		},
		{
			name: "every option",
			args: []string{
				"--health-cmd", "true",
				"--health-interval", "5",
				"--health-timeout", "2s",
				"--health-retries", "4",
				"--health-start-period", "1m",
				"--health-on-failure", "restart",
			},
			want: &model.Healthcheck{
				Test:        []string{"sh", "-c", "true"},
				Interval:    model.Duration(5 * time.Second),
				Timeout:     model.Duration(2 * time.Second),
				Retries:     4,
				StartPeriod: model.Duration(time.Minute),
				OnFailure:   model.HealthOnFailureRestart,
			},
		},
		{
			name: "interval disable and zero start period",
			args: []string{
				"--health-cmd", "true",
				"--health-interval", "disable",
				"--health-start-period", "0",
			},
			want: &model.Healthcheck{Test: []string{"sh", "-c", "true"}, NoTimer: true},
		},
		{
			name: "start interval, startup and log limits",
			args: []string{
				"--health-cmd", "true",
				"--health-start-interval", "2",
				"--health-startup-cmd", `["pg_up"]`,
				"--health-startup-interval", "1s",
				"--health-startup-timeout", "3",
				"--health-startup-retries", "10",
				"--health-startup-success", "2",
				"--health-max-log-count", "0",
				"--health-max-log-size", "100",
			},
			want: &model.Healthcheck{
				Test:          []string{"sh", "-c", "true"},
				StartInterval: model.Duration(2 * time.Second),
				Startup: &model.StartupHealthcheck{
					Test:     []string{"pg_up"},
					Interval: model.Duration(time.Second),
					Timeout:  model.Duration(3 * time.Second),
					Retries:  10,
					Success:  2,
				},
				MaxLogCount: new(0),
				MaxLogSize:  new(100),
			},
		},
		{
			name: "startup shell form",
			args: []string{"--health-cmd", "true", "--health-startup-cmd", "test -f x"},
			want: &model.Healthcheck{
				Test:    []string{"sh", "-c", "true"},
				Startup: &model.StartupHealthcheck{Test: []string{"sh", "-c", "test -f x"}},
			},
		},
		{name: "cmd none", args: []string{"--health-cmd", "none"}, want: nil},
		{name: "cmd NONE in JSON", args: []string{"--health-cmd", `["NONE"]`}, want: nil},
		{
			name: "cmd that starts with none",
			args: []string{"--health-cmd", "none-such x"},
			want: &model.Healthcheck{Test: []string{"sh", "-c", "none-such x"}},
		},
		{
			name:    "cmd none with an option",
			args:    []string{"--health-cmd", "none", "--health-retries", "2"},
			wantErr: "--health-cmd none conflicts with the other health flags",
		},
		{
			name:    "cmd none with no-healthcheck",
			args:    []string{"--health-cmd", "none", "--no-healthcheck"},
			wantErr: "--no-healthcheck conflicts",
		},
		{
			name:    "no-healthcheck with startup cmd",
			args:    []string{"--no-healthcheck", "--health-startup-cmd", "true"},
			wantErr: "--no-healthcheck conflicts",
		},
		{
			name:    "startup cmd without cmd",
			args:    []string{"--health-startup-cmd", "true"},
			wantErr: "--health-startup-cmd needs --health-cmd",
		},
		{
			name: "startup options without startup cmd",
			args: []string{
				"--health-cmd", "true",
				"--health-startup-retries", "2", "--health-startup-interval", "1",
			},
			wantErr: "--health-startup-interval, --health-startup-retries needs --health-startup-cmd",
		},
		{
			name:    "empty startup cmd",
			args:    []string{"--health-cmd", "true", "--health-startup-cmd", " "},
			wantErr: "--health-startup-cmd is empty",
		},
		{
			name:    "zero start interval",
			args:    []string{"--health-cmd", "true", "--health-start-interval", "0"},
			wantErr: "--health-start-interval: timeout must be positive",
		},
		{
			name:    "negative log count",
			args:    []string{"--health-cmd", "true", "--health-max-log-count", "-1"},
			wantErr: "--health-max-log-count must be non-negative: -1",
		},
		{
			name: "negative startup success",
			args: []string{
				"--health-cmd", "true", "--health-startup-cmd", "true",
				"--health-startup-success", "-1",
			},
			wantErr: "--health-startup-success must be non-negative: -1",
		},
		{name: "no-healthcheck", args: []string{"--no-healthcheck"}, want: nil},
		{
			name:    "option without cmd",
			args:    []string{"--health-retries", "2", "--health-interval", "1s"},
			wantErr: "--health-interval, --health-retries needs --health-cmd",
		},
		{
			name:    "no-healthcheck with cmd",
			args:    []string{"--no-healthcheck", "--health-cmd", "true"},
			wantErr: "--no-healthcheck conflicts",
		},
		{
			name: "shell test brackets",
			args: []string{"--health-cmd", "[ -f /run/app.pid ]"},
			want: &model.Healthcheck{Test: []string{"sh", "-c", "[ -f /run/app.pid ]"}},
		},
		{
			name:    "empty JSON",
			args:    []string{"--health-cmd", `[]`},
			wantErr: "needs a program name",
		},
		{
			name:    "zero retries",
			args:    []string{"--health-cmd", "true", "--health-retries", "0"},
			wantErr: "at least 1",
		},
		{
			name:    "zero interval",
			args:    []string{"--health-cmd", "true", "--health-interval", "0"},
			wantErr: "--health-interval: timeout must be positive",
		},
		{
			name:    "bad action",
			args:    []string{"--health-cmd", "true", "--health-on-failure", "panic"},
			wantErr: `invalid action "panic"`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := &cobra.Command{}
			var f createFlags
			bindCreateFlags(cmd, &f)
			assert.NilError(t, cmd.Flags().Parse(tc.args))

			got, err := parseHealthFlags(cmd.Flags(), f.Health)
			if tc.wantErr != "" {
				assert.ErrorContains(t, err, tc.wantErr)
				return
			}
			assert.NilError(t, err)
			assert.DeepEqual(t, got, tc.want)
		})
	}
}
