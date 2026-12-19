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
}

// healthIntervalDisable is the --health-interval value that runs no timer.
const healthIntervalDisable = "disable"

// parseHealthFlags returns the healthcheck f describes, or nil when the
// command gets none. fs tells which flags the user set: an unset option takes
// the default the service fills in.
func parseHealthFlags(fs *pflag.FlagSet, f healthFlags) (*model.Healthcheck, error) {
	var changed []string
	for _, name := range healthOptionFlags {
		if fs.Changed(name) {
			changed = append(changed, "--"+name)
		}
	}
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

	test, err := parseHealthCmd(f.Cmd)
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
	return hc, nil
}

// parseHealthCmd returns the probe argv of a --health-cmd value. A JSON array
// of strings is the argv itself. Any other value is a shell command line, the
// shell test `[ -f FILE ]` included.
func parseHealthCmd(s string) ([]string, error) {
	if strings.TrimSpace(s) == "" {
		return nil, errors.New("--health-cmd is empty")
	}
	var argv []string
	if err := json.Unmarshal([]byte(s), &argv); err != nil {
		return []string{"sh", "-c", s}, nil
	}
	if len(argv) == 0 || argv[0] == "" {
		return nil, errors.New("--health-cmd: the JSON array needs a program name")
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
