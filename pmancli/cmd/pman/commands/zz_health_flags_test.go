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
