package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/ngicks/pman/common/model"
	"github.com/ngicks/pman/common/pkg/hrstr"
)

// healthOptionFlags are the healthcheck flags that refine --health-cmd.
var healthOptionFlags = []string{
	"health-interval",
	"health-timeout",
	"health-retries",
	"health-start-period",
	"health-on-failure",
	"health-start-interval",
	"health-startup-cmd",
	"health-startup-interval",
	"health-startup-timeout",
	"health-startup-retries",
	"health-startup-success",
	"health-max-log-count",
	"health-max-log-size",
}

// healthStartupOptionFlags are the healthcheck flags that refine
// --health-startup-cmd.
var healthStartupOptionFlags = []string{
	"health-startup-interval",
	"health-startup-timeout",
	"health-startup-retries",
	"health-startup-success",
}

// changedFlags returns those of names the user set, each with its dashes.
func changedFlags(fs *pflag.FlagSet, names []string) []string {
	var changed []string
	for _, name := range names {
		if fs.Changed(name) {
			changed = append(changed, "--"+name)
		}
	}
	return changed
}

// healthIntervalDisable is the --health-interval value that runs no timer.
const healthIntervalDisable = "disable"

// parseHealthFlags returns the healthcheck f describes, or nil when the
// command gets none. fs tells which flags the user set: an unset option takes
// the default the service fills in.
func parseHealthFlags(fs *pflag.FlagSet, f healthFlags) (*model.Healthcheck, error) {
	changed := changedFlags(fs, healthOptionFlags)
	hasCmd := fs.Changed("health-cmd")
	if f.None {
		if hasCmd || len(changed) > 0 {
			return nil, errors.New("--no-healthcheck conflicts with the other health flags")
		}
		return nil, nil
	}
	if !hasCmd {
		if len(changed) > 0 {
			return nil, fmt.Errorf("%s needs --health-cmd", strings.Join(changed, ", "))
		}
		return nil, nil
	}

	if isHealthCmdNone(f.Cmd) {
		if len(changed) > 0 {
			return nil, fmt.Errorf(
				"--health-cmd %s conflicts with the other health flags", f.Cmd)
		}
		return nil, nil
	}

	test, err := parseHealthCmd("health-cmd", f.Cmd)
	if err != nil {
		return nil, err
	}
	hc := &model.Healthcheck{Test: test}
	if fs.Changed("health-interval") {
		if f.Interval == healthIntervalDisable {
			hc.NoTimer = true
		} else {
			d, err := hrstr.ParseTimeout(f.Interval)
			if err != nil {
				return nil, fmt.Errorf("--health-interval: %w", err)
			}
			hc.Interval = model.Duration(d)
		}
	}
	if fs.Changed("health-timeout") {
		d, err := hrstr.ParseTimeout(f.Timeout)
		if err != nil {
			return nil, fmt.Errorf("--health-timeout: %w", err)
		}
		hc.Timeout = model.Duration(d)
	}
	if fs.Changed("health-retries") {
		if f.Retries < 1 {
			return nil, fmt.Errorf("--health-retries must be at least 1: %d", f.Retries)
		}
		hc.Retries = f.Retries
	}
	if fs.Changed("health-start-period") {
		d, err := parseStartPeriod(f.StartPeriod)
		if err != nil {
			return nil, fmt.Errorf("--health-start-period: %w", err)
		}
		hc.StartPeriod = model.Duration(d)
	}
	if fs.Changed("health-on-failure") {
		if !model.IsHealthOnFailure(f.OnFailure) {
			return nil, fmt.Errorf(
				"--health-on-failure: invalid action %q (allowed: none, kill, stop, restart)",
				f.OnFailure,
			)
		}
		hc.OnFailure = model.HealthOnFailure(f.OnFailure)
	}
	if fs.Changed("health-start-interval") {
		d, err := hrstr.ParseTimeout(f.StartInterval)
		if err != nil {
			return nil, fmt.Errorf("--health-start-interval: %w", err)
		}
		hc.StartInterval = model.Duration(d)
	}
	if hc.MaxLogCount, err = healthCount(fs, "health-max-log-count", f.MaxLogCount); err != nil {
		return nil, err
	}
	if hc.MaxLogSize, err = healthCount(fs, "health-max-log-size", f.MaxLogSize); err != nil {
		return nil, err
	}
	hc.Startup, err = parseHealthStartupFlags(fs, f)
	if err != nil {
		return nil, err
	}
	return hc, nil
}

// parseHealthStartupFlags returns the startup probe f describes, or nil when
// the healthcheck has none.
func parseHealthStartupFlags(
	fs *pflag.FlagSet,
	f healthFlags,
) (*model.StartupHealthcheck, error) {
	if !fs.Changed("health-startup-cmd") {
		if changed := changedFlags(fs, healthStartupOptionFlags); len(changed) > 0 {
			return nil, fmt.Errorf("%s needs --health-startup-cmd", strings.Join(changed, ", "))
		}
		return nil, nil
	}
	test, err := parseHealthCmd("health-startup-cmd", f.StartupCmd)
	if err != nil {
		return nil, err
	}
	startup := &model.StartupHealthcheck{Test: test}
	if fs.Changed("health-startup-interval") {
		d, err := hrstr.ParseTimeout(f.StartupInterval)
		if err != nil {
			return nil, fmt.Errorf("--health-startup-interval: %w", err)
		}
		startup.Interval = model.Duration(d)
	}
	if fs.Changed("health-startup-timeout") {
		d, err := hrstr.ParseTimeout(f.StartupTimeout)
		if err != nil {
			return nil, fmt.Errorf("--health-startup-timeout: %w", err)
		}
		startup.Timeout = model.Duration(d)
	}
	if _, err := healthCount(fs, "health-startup-retries", f.StartupRetries); err != nil {
		return nil, err
	}
	startup.Retries = f.StartupRetries
	if _, err := healthCount(fs, "health-startup-success", f.StartupSuccess); err != nil {
		return nil, err
	}
	startup.Success = f.StartupSuccess
	return startup, nil
}

// healthCount returns n, the value of the flag name, or nil when the user did
// not set it. A negative n is an error.
func healthCount(fs *pflag.FlagSet, name string, n int) (*int, error) {
	if !fs.Changed(name) {
		return nil, nil
	}
	if n < 0 {
		return nil, fmt.Errorf("--%s must be non-negative: %d", name, n)
	}
	return &n, nil
}

// isHealthCmdNone reports whether s is the --health-cmd value that gives the
// command no healthcheck: none, or the JSON array of that one word, in any
// letter case.
func isHealthCmdNone(s string) bool {
	var argv []string
	if err := json.Unmarshal([]byte(s), &argv); err == nil {
		return len(argv) == 1 && strings.EqualFold(argv[0], "none")
	}
	return strings.EqualFold(strings.TrimSpace(s), "none")
}

// parseHealthCmd returns the probe argv of s, the value of the flag name. A JSON array
// of strings is the argv itself. Any other value is a shell command line, the
// shell test `[ -f FILE ]` included.
func parseHealthCmd(name, s string) ([]string, error) {
	if strings.TrimSpace(s) == "" {
		return nil, fmt.Errorf("--%s is empty", name)
	}
	var argv []string
	if err := json.Unmarshal([]byte(s), &argv); err != nil {
		return []string{"sh", "-c", s}, nil
	}
	if len(argv) == 0 || argv[0] == "" {
		return nil, fmt.Errorf("--%s: the JSON array needs a program name", name)
	}
	return argv, nil
}

// parseStartPeriod is [hrstr.ParseTimeout] that also accepts zero, which turns
// the start period off.
func parseStartPeriod(s string) (time.Duration, error) {
	t := strings.TrimSpace(s)
	if n, err := strconv.ParseInt(t, 10, 64); err == nil && n == 0 {
		return 0, nil
	}
	if d, err := time.ParseDuration(t); err == nil && d == 0 {
		return 0, nil
	}
	return hrstr.ParseTimeout(s)
}

// healthOnFailureCompletions offers the actions --health-on-failure accepts.
var healthOnFailureCompletions = cobra.FixedCompletions(
	[]cobra.Completion{
		string(model.HealthOnFailureNone),
		string(model.HealthOnFailureKill),
		string(model.HealthOnFailureStop),
		string(model.HealthOnFailureRestart),
	},
	cobra.ShellCompDirectiveNoFileComp,
)
