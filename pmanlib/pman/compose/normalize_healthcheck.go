package compose

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/compose-spec/compose-go/v2/template"
	"github.com/ngicks/pman/common/model"
	"github.com/ngicks/pman/common/pkg/hrstr"
)

// Leading words of a healthcheck test: list.
const (
	healthcheckTestCmd   = "CMD"
	healthcheckTestShell = "CMD-SHELL"
	healthcheckTestNone  = "NONE"
)

// healthcheckIntervalDisable is the interval: value that keeps the probe off
// any timer.
const healthcheckIntervalDisable = "disable"

// normalizeHealthcheck resolves a command's healthcheck: to the probe pman
// stores. It returns nil when healthcheck: is absent or turned off by
// disable: true or test: ["NONE"]. The test and startup_test argvs interpolate
// with lookup, the lookup the command's own args use; a CMD-SHELL string runs as
// sh -c.
func normalizeHealthcheck(
	ctx context.Context,
	project, cmdName string,
	raw *RawHealthcheck,
	lookup template.Mapping,
) (*model.Healthcheck, error) {
	if raw == nil {
		return nil, nil
	}
	warnUnknownFields(
		ctx,
		raw.Unknown,
		"compose: ignoring unrecognized healthcheck field",
		"project", project,
		"command", cmdName,
	)
	isNone := len(raw.Test) > 0 && raw.Test[0] == healthcheckTestNone
	if raw.Disable {
		if len(raw.Test) > 0 && !isNone {
			return nil, errors.New("healthcheck: disable and test cannot be set together")
		}
		return nil, nil
	}
	if isNone {
		if len(raw.Test) > 1 {
			return nil, errors.New(`healthcheck: test ["NONE"] takes no arguments`)
		}
		return nil, nil
	}

	test, err := healthcheckTestArgv("test", raw.Test, lookup)
	if err != nil {
		return nil, err
	}

	hc := &model.Healthcheck{Test: test}
	if raw.Interval == healthcheckIntervalDisable {
		hc.NoTimer = true
	} else if raw.Interval != "" {
		d, err := parseHealthcheckDuration("interval", raw.Interval, false)
		if err != nil {
			return nil, err
		}
		hc.Interval = model.Duration(d)
	}
	if raw.Timeout != "" {
		d, err := parseHealthcheckDuration("timeout", raw.Timeout, false)
		if err != nil {
			return nil, err
		}
		hc.Timeout = model.Duration(d)
	}
	if raw.StartPeriod != "" {
		d, err := parseHealthcheckDuration("start_period", raw.StartPeriod, true)
		if err != nil {
			return nil, err
		}
		hc.StartPeriod = model.Duration(d)
	}
	if raw.StartInterval != "" {
		d, err := parseHealthcheckDuration("start_interval", raw.StartInterval, false)
		if err != nil {
			return nil, err
		}
		hc.StartInterval = model.Duration(d)
	}
	if raw.Retries != nil {
		if *raw.Retries < 1 {
			return nil, fmt.Errorf("healthcheck: retries must be at least 1: %d", *raw.Retries)
		}
		hc.Retries = *raw.Retries
	}
	if raw.OnFailure != "" {
		if !model.IsHealthOnFailure(raw.OnFailure) {
			return nil, fmt.Errorf(
				"healthcheck: invalid on_failure %q (allowed: none, kill, stop, restart)",
				raw.OnFailure,
			)
		}
		hc.OnFailure = model.HealthOnFailure(raw.OnFailure)
	}
	if hc.MaxLogCount, err = healthcheckCount("max_log_count", raw.MaxLogCount); err != nil {
		return nil, err
	}
	if hc.MaxLogSize, err = healthcheckCount("max_log_size", raw.MaxLogSize); err != nil {
		return nil, err
	}
	hc.Startup, err = normalizeStartupHealthcheck(raw, lookup)
	if err != nil {
		return nil, err
	}
	return hc, nil
}

// normalizeStartupHealthcheck resolves the startup_ keys of raw. It returns nil
// when startup_test: is absent or ["NONE"].
func normalizeStartupHealthcheck(
	raw *RawHealthcheck,
	lookup template.Mapping,
) (*model.StartupHealthcheck, error) {
	if len(raw.StartupTest) == 0 {
		for _, k := range []struct {
			name string
			set  bool
		}{
			{"startup_interval", raw.StartupInterval != ""},
			{"startup_timeout", raw.StartupTimeout != ""},
			{"startup_retries", raw.StartupRetries != nil},
			{"startup_success", raw.StartupSuccess != nil},
		} {
			if k.set {
				return nil, fmt.Errorf("healthcheck: %s needs startup_test", k.name)
			}
		}
		return nil, nil
	}
	if raw.StartupTest[0] == healthcheckTestNone {
		if len(raw.StartupTest) > 1 {
			return nil, errors.New(`healthcheck: startup_test ["NONE"] takes no arguments`)
		}
		return nil, nil
	}
	test, err := healthcheckTestArgv("startup_test", raw.StartupTest, lookup)
	if err != nil {
		return nil, err
	}
	startup := &model.StartupHealthcheck{Test: test}
	if raw.StartupInterval != "" {
		d, err := parseHealthcheckDuration("startup_interval", raw.StartupInterval, false)
		if err != nil {
			return nil, err
		}
		startup.Interval = model.Duration(d)
	}
	if raw.StartupTimeout != "" {
		d, err := parseHealthcheckDuration("startup_timeout", raw.StartupTimeout, false)
		if err != nil {
			return nil, err
		}
		startup.Timeout = model.Duration(d)
	}
	retries, err := healthcheckCount("startup_retries", raw.StartupRetries)
	if err != nil {
		return nil, err
	}
	if retries != nil {
		startup.Retries = *retries
	}
	success, err := healthcheckCount("startup_success", raw.StartupSuccess)
	if err != nil {
		return nil, err
	}
	if success != nil {
		startup.Success = *success
	}
	return startup, nil
}

// healthcheckCount returns n, the value of key, after rejecting a negative one.
func healthcheckCount(key string, n *int) (*int, error) {
	if n != nil && *n < 0 {
		return nil, fmt.Errorf("healthcheck: %s must be non-negative: %d", key, *n)
	}
	return n, nil
}

// healthcheckTestArgv returns the argv the CMD or CMD-SHELL list test, the
// value of key, runs, interpolated with lookup.
func healthcheckTestArgv(
	key string,
	test []string,
	lookup template.Mapping,
) ([]string, error) {
	argv, err := healthcheckTestCommand(key, test)
	if err != nil {
		return nil, err
	}
	for i, arg := range argv {
		v, err := template.Substitute(arg, lookup)
		if err != nil {
			return nil, fmt.Errorf("healthcheck: %s interpolation: %w", key, err)
		}
		argv[i] = v
	}
	return argv, nil
}

// healthcheckTestCommand is healthcheckTestArgv without the interpolation. The
// result is a fresh slice.
func healthcheckTestCommand(key string, test []string) ([]string, error) {
	if len(test) == 0 {
		return nil, fmt.Errorf("healthcheck: %s is required", key)
	}
	switch test[0] {
	case healthcheckTestCmd:
		if len(test) < 2 || test[1] == "" {
			return nil, fmt.Errorf(`healthcheck: %s ["CMD", ...] needs a program name`, key)
		}
		return slices.Clone(test[1:]), nil
	case healthcheckTestShell:
		if len(test) != 2 || test[1] == "" {
			return nil, fmt.Errorf(
				`healthcheck: %s ["CMD-SHELL", ...] takes exactly one command string`, key)
		}
		return []string{"sh", "-c", test[1]}, nil
	default:
		return nil, fmt.Errorf(
			"healthcheck: %s must start with CMD, CMD-SHELL or NONE, got %q", key, test[0])
	}
}

// parseHealthcheckDuration parses a healthcheck duration given as integer
// seconds or a Go duration. It accepts zero only when allowZero is set.
func parseHealthcheckDuration(key, s string, allowZero bool) (time.Duration, error) {
	if allowZero && isZeroDuration(s) {
		return 0, nil
	}
	d, err := hrstr.ParseTimeout(s)
	if err != nil {
		return 0, fmt.Errorf("healthcheck: invalid %s %q: %w", key, s, err)
	}
	return d, nil
}

func isZeroDuration(s string) bool {
	s = strings.TrimSpace(s)
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return n == 0
	}
	d, err := time.ParseDuration(s)
	return err == nil && d == 0
}

// validateHealthyConditions rejects an after: condition healthy on a
// dependency without a healthcheck, which would never turn healthy. The
// dependencies are known to exist ([ValidateDAG] ran first).
func validateHealthyConditions(cmds []Command) error {
	byName := make(map[string]*Command, len(cmds))
	for i := range cmds {
		byName[cmds[i].Name] = &cmds[i]
	}
	for _, c := range cmds {
		for _, a := range c.After {
			if a.Condition != ConditionHealthy {
				continue
			}
			if p := byName[a.Name]; p == nil || p.Healthcheck == nil {
				return fmt.Errorf(
					"command %q: after: dependency %q has no healthcheck for condition healthy",
					c.Name,
					a.Name,
				)
			}
		}
	}
	return nil
}
