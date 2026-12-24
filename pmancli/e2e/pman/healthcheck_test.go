package pman_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// newHealthEnv is newTestEnv with no healthcheck timer: the tests run every
// probe themselves with `healthcheck run`.
func newHealthEnv(t *testing.T) *testEnv {
	t.Helper()
	env := newTestEnv(t)
	must(t, os.WriteFile(env.confPath, []byte(`{"healthcheck_scheduler": "none"}`), 0o644))
	return env
}

// healthFlag returns the path of a file a probe tests for, and a func that
// makes the probe pass from then on.
func healthFlag(t *testing.T) (path string, pass func()) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "healthy")
	return path, func() { must(t, os.WriteFile(path, nil, 0o644)) }
}

// healthcheckRun runs `healthcheck run` and returns its stdout and exit code.
func (e *testEnv) healthcheckRun(ctx context.Context, idOrName string) (string, int) {
	e.t.Helper()
	res := e.Cmd("healthcheck", "run", idOrName).Exec(ctx)
	if res.Err == nil {
		return res.Stdout, 0
	}
	var exitErr *exec.ExitError
	if !errors.As(res.Err, &exitErr) {
		e.t.Fatalf("healthcheck run %s: %v\nstderr:\n%s", idOrName, res.Err, res.Stderr)
	}
	return res.Stdout, exitErr.ExitCode()
}

// inspectHealth returns the Health object of `inspect`, nil when it has none.
func (e *testEnv) inspectHealth(ctx context.Context, idOrName string) map[string]any {
	e.t.Helper()
	h, _ := e.inspectJSON(ctx, idOrName)["Health"].(map[string]any)
	return h
}

func (e *testEnv) assertHealth(ctx context.Context, idOrName, status string, streak int) {
	e.t.Helper()
	h := e.inspectHealth(ctx, idOrName)
	if h == nil {
		e.t.Fatalf("inspect %s has no Health", idOrName)
	}
	if h["status"] != status {
		e.t.Fatalf(
			"health status of %s = %v, want %s (health %v)",
			idOrName,
			h["status"],
			status,
			h,
		)
	}
	if got, _ := h["failing_streak"].(float64); int(got) != streak {
		e.t.Fatalf("failing streak of %s = %v, want %d", idOrName, h["failing_streak"], streak)
	}
}

func (e *testEnv) runHealthy(ctx context.Context, name string, args ...string) string {
	e.t.Helper()
	id := e.Cmd(slices.Concat([]string{"run", "-n", name}, args)...).Run(ctx, e.t)
	e.t.Cleanup(func() { e.cleanupCommand(context.Background(), name) })
	return id
}

func TestHealthcheck_StartingToHealthy(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newHealthEnv(t)
	flag, pass := healthFlag(t)

	env.runHealthy(ctx, "hc", "--health-cmd", "test -f "+flag, "--", "sleep", "300")
	env.assertHealth(ctx, "hc", "starting", 0)

	out, code := env.healthcheckRun(ctx, "hc")
	if code != 1 || out != "starting" {
		t.Fatalf("failed probe: stdout %q, exit %d; want %q, 1", out, code, "starting")
	}
	env.assertHealth(ctx, "hc", "starting", 1)

	pass()
	out, code = env.healthcheckRun(ctx, "hc")
	if code != 0 || out != "" {
		t.Fatalf("passed probe: stdout %q, exit %d; want empty, 0", out, code)
	}
	env.assertHealth(ctx, "hc", "healthy", 0)
	log, _ := env.inspectHealth(ctx, "hc")["log"].([]any)
	if len(log) != 2 {
		t.Fatalf("health log holds %d probes, want 2: %v", len(log), log)
	}

	if got := env.run(ctx, "ls", "--format", "{{.Name}} {{health .Health}}"); got != "hc healthy" {
		t.Fatalf("ls health = %q, want %q", got, "hc healthy")
	}
	table := env.run(ctx, "ls")
	header, row, _ := strings.Cut(table, "\n")
	if !strings.Contains(header, "HEALTH") || !strings.Contains(row, "healthy") {
		t.Fatalf("ls table lacks the health column:\n%s", table)
	}
}

func TestHealthcheck_RetriesTurnUnhealthy(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newHealthEnv(t)
	flag, _ := healthFlag(t)

	env.runHealthy(ctx, "hc",
		"--health-cmd", fmt.Sprintf(`["test", "-f", %q]`, flag),
		"--health-retries", "2",
		"--", "sleep", "300")

	if out, code := env.healthcheckRun(ctx, "hc"); code != 1 || out != "starting" {
		t.Fatalf("first failed probe: stdout %q, exit %d", out, code)
	}
	if out, code := env.healthcheckRun(ctx, "hc"); code != 1 || out != "unhealthy" {
		t.Fatalf("second failed probe: stdout %q, exit %d", out, code)
	}
	env.assertHealth(ctx, "hc", "unhealthy", 2)
	// The default on-failure action leaves the command running.
	if state := env.inspectJSON(ctx, "hc")["State"]; state != "running" {
		t.Fatalf("state = %v, want running", state)
	}
}

func TestHealthcheck_ShellFormRunsInShell(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newHealthEnv(t)
	flag, pass := healthFlag(t)
	pass()

	env.runHealthy(ctx, "hc",
		"--health-cmd", "test -f "+flag+" && exit 0 || exit 1",
		"--", "sleep", "300")

	cfg, _ := env.inspectJSON(ctx, "hc")["Config"].(map[string]any)
	hc, _ := cfg["healthcheck"].(map[string]any)
	want := []any{"sh", "-c", "test -f " + flag + " && exit 0 || exit 1"}
	if test, _ := hc["test"].([]any); !slices.Equal(test, want) {
		t.Fatalf("healthcheck test = %v, want %v", hc["test"], want)
	}
	if _, code := env.healthcheckRun(ctx, "hc"); code != 0 {
		t.Fatalf("shell probe exit %d, want 0", code)
	}
}

func TestHealthcheck_StartPeriodKeepsStarting(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newHealthEnv(t)

	env.runHealthy(ctx, "hc",
		"--health-cmd", "false",
		"--health-retries", "1",
		"--health-start-period", "1h",
		"--", "sleep", "300")

	for range 2 {
		if out, code := env.healthcheckRun(ctx, "hc"); code != 1 || out != "starting" {
			t.Fatalf("probe in the start period: stdout %q, exit %d", out, code)
		}
	}
	env.assertHealth(ctx, "hc", "starting", 0)
}

func TestHealthcheck_StartInterval(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newHealthEnv(t)

	env.runHealthy(ctx, "hc",
		"--health-cmd", "false",
		"--health-retries", "1",
		"--health-start-period", "1h",
		"--health-start-interval", "2",
		"--", "sleep", "300")

	cfg, _ := env.inspectJSON(ctx, "hc")["Config"].(map[string]any)
	hc, _ := cfg["healthcheck"].(map[string]any)
	if hc["start_interval"] != "2s" || hc["interval"] != "30s" {
		t.Fatalf("healthcheck = %v, want start_interval 2s and interval 30s", hc)
	}
	// The command line a timer of the start phase runs.
	res := env.Cmd("healthcheck", "run", "--phase", "start", "hc").Exec(ctx)
	if res.Err == nil || res.Stdout != "starting" {
		t.Fatalf("probe in the start phase: %+v", res)
	}
	env.assertHealth(ctx, "hc", "starting", 0)

	env.Cmd("create", "--health-cmd", "true", "--health-start-interval", "0", "--", "true").
		ExpectFail(ctx, t, "--health-start-interval")
	env.Cmd("healthcheck", "run", "--phase", "later", "hc").
		ExpectFail(ctx, t, `unknown healthcheck phase "later"`)
}

func TestHealthcheck_StartupGatesTheRegularProbe(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newHealthEnv(t)
	flag, pass := healthFlag(t)
	ran := filepath.Join(t.TempDir(), "ran")

	env.runHealthy(ctx, "hc",
		"--health-cmd", "touch "+ran,
		"--health-startup-cmd", "test -f "+flag,
		"--health-startup-success", "2",
		"--", "sleep", "300")

	if out, code := env.healthcheckRun(ctx, "hc"); code != 1 || out != "starting" {
		t.Fatalf("failed startup probe: stdout %q, exit %d; want starting, 1", out, code)
	}
	env.assertHealth(ctx, "hc", "starting", 0)

	pass()
	for range 2 {
		if out, code := env.healthcheckRun(ctx, "hc"); code != 0 || out != "" {
			t.Fatalf("passed startup probe: stdout %q, exit %d; want empty, 0", out, code)
		}
	}
	env.assertHealth(ctx, "hc", "starting", 0)
	startup, _ := env.inspectHealth(ctx, "hc")["startup"].(map[string]any)
	if startup["passed"] != true {
		t.Fatalf("startup = %v, want passed", startup)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("the regular probe ran before the startup probe had passed")
	}

	if _, code := env.healthcheckRun(ctx, "hc"); code != 0 {
		t.Fatalf("regular probe exit %d, want 0", code)
	}
	env.assertHealth(ctx, "hc", "healthy", 0)
	if _, err := os.Stat(ran); err != nil {
		t.Fatalf("the regular probe did not run: %v", err)
	}
}

func TestHealthcheck_StartupRetriesRestart(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newHealthEnv(t)
	monitorPid := func() any {
		st, _ := env.inspectJSON(ctx, "hc")["StateJSON"].(map[string]any)
		return st["monitor_pid"]
	}

	env.runHealthy(ctx, "hc",
		"--health-cmd", "true",
		"--health-startup-cmd", "false",
		"--health-startup-retries", "2",
		"--", "sleep", "300")
	before := monitorPid()

	env.healthcheckRun(ctx, "hc")
	if after := monitorPid(); after != before {
		t.Fatalf(
			"the first failed startup probe restarted the command: pid %v -> %v",
			before,
			after,
		)
	}
	if out, code := env.healthcheckRun(ctx, "hc"); code != 1 || out != "starting" {
		t.Fatalf("last startup probe: stdout %q, exit %d; want starting, 1", out, code)
	}
	if after := monitorPid(); after == before {
		t.Fatalf("exhausted startup retries kept monitor pid %v", after)
	}
	if state := env.inspectJSON(ctx, "hc")["State"]; state != "running" {
		t.Fatalf("state after the restart = %v, want running", state)
	}
	// The new run counts from zero.
	if h := env.inspectHealth(ctx, "hc"); h["startup"] != nil || h["log"] != nil {
		t.Fatalf("health after the restart = %v, want no startup progress and no log", h)
	}
}

func TestHealthcheck_LogLimits(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newHealthEnv(t)
	probe := "head -c 6000 /dev/zero | tr '\\0' a"
	probes := func(name string) []any {
		for range 6 {
			if _, code := env.healthcheckRun(ctx, name); code != 0 {
				t.Fatalf("probe of %s exit %d, want 0", name, code)
			}
		}
		log, _ := env.inspectHealth(ctx, name)["log"].([]any)
		return log
	}

	for _, tc := range []struct {
		name      string
		args      []string
		wantCount int
		wantSize  int
	}{
		{name: "default", wantCount: 5, wantSize: 4096},
		{
			name:      "limited",
			args:      []string{"--health-max-log-count", "2", "--health-max-log-size", "10"},
			wantCount: 2,
			wantSize:  10,
		},
		{
			name:      "unlimited",
			args:      []string{"--health-max-log-count", "0", "--health-max-log-size", "0"},
			wantCount: 6,
			wantSize:  6000,
		},
	} {
		args := slices.Concat(
			[]string{"--health-cmd", probe},
			tc.args,
			[]string{"--", "sleep", "300"},
		)
		env.runHealthy(ctx, tc.name, args...)

		log := probes(tc.name)
		if len(log) != tc.wantCount {
			t.Fatalf("%s: health log holds %d probes, want %d", tc.name, len(log), tc.wantCount)
		}
		entry, _ := log[0].(map[string]any)
		if out, _ := entry["output"].(string); len(out) != tc.wantSize {
			t.Fatalf("%s: probe output holds %d bytes, want %d", tc.name, len(out), tc.wantSize)
		}
	}
}

func TestHealthcheck_CmdNone(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newHealthEnv(t)

	env.runHealthy(ctx, "hc", "--health-cmd", "none", "--", "sleep", "300")
	env.Cmd("healthcheck", "run", "hc").ExpectFail(ctx, t, "command has no healthcheck")
	env.Cmd("create", "--health-cmd", "none", "--health-retries", "2", "--", "true").
		ExpectFail(ctx, t, "--health-cmd none conflicts")
}

func TestHealthcheck_OnFailure(t *testing.T) {
	t.Parallel()

	monitorPid := func(ctx context.Context, env *testEnv) float64 {
		st, _ := env.inspectJSON(ctx, "hc")["StateJSON"].(map[string]any)
		pid, _ := st["monitor_pid"].(float64)
		return pid
	}

	for _, action := range []string{"stop", "kill", "restart"} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()
			ctx := testContext(t)
			env := newHealthEnv(t)

			env.runHealthy(ctx, "hc",
				"--health-cmd", "false",
				"--health-retries", "1",
				"--health-on-failure", action,
				"--restart", "always",
				"--", "sleep", "300")
			before := monitorPid(ctx, env)

			if out, code := env.healthcheckRun(ctx, "hc"); code != 1 || out != "unhealthy" {
				t.Fatalf("failed probe: stdout %q, exit %d", out, code)
			}

			info := env.inspectJSON(ctx, "hc")
			if action != "restart" {
				// Neither action lets the restart policy start the command again.
				if info["State"] != "exited" && info["State"] != "failed" {
					t.Fatalf("state after %s = %v, want exited or failed", action, info["State"])
				}
				time.Sleep(500 * time.Millisecond)
				if state := env.inspectJSON(ctx, "hc")["State"]; state == "running" {
					t.Fatalf("the restart policy restarted the command after %s", action)
				}
				if h := env.inspectHealth(ctx, "hc"); h != nil {
					t.Fatalf("a command that is not running has health %v", h)
				}
				return
			}
			if info["State"] != "running" {
				t.Fatalf("state after restart = %v, want running", info["State"])
			}
			if after := monitorPid(ctx, env); after == before {
				t.Fatalf("restart kept monitor pid %v", after)
			}
			// The restarted run starts over.
			env.assertHealth(ctx, "hc", "starting", 0)
		})
	}
}

func TestHealthcheck_RunErrors(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newHealthEnv(t)

	env.Run(ctx, "plain", "sleep", "300")
	env.Cmd("healthcheck", "run", "plain").ExpectFail(ctx, t, "command has no healthcheck")

	env.Cmd("create", "-n", "hc", "--health-cmd", "true", "--", "sleep", "300").Run(ctx, t)
	t.Cleanup(func() { env.cleanupCommand(context.Background(), "hc") })
	env.Cmd("healthcheck", "run", "hc").ExpectFail(ctx, t, "command is not running")

	env.Cmd("healthcheck", "run", "no-such-command").ExpectFail(ctx, t)

	env.Cmd("create", "--health-retries", "2", "--", "true").
		ExpectFail(ctx, t, "--health-retries needs --health-cmd")
}

// A start whose systemd timer cannot be scheduled succeeds and says so in one
// line of standard error. The test needs a host without systemd-run.
func TestHealthcheck_SystemdTimerFailureWarns(t *testing.T) {
	if _, err := exec.LookPath("systemd-run"); err == nil {
		t.Skip("systemd-run exists: the timer would be scheduled")
	}
	t.Parallel()
	ctx := testContext(t)
	env := newTestEnv(t)
	must(t, os.WriteFile(env.confPath, []byte(`{"healthcheck_scheduler": "systemd"}`), 0o644))
	t.Cleanup(func() { env.cleanupCommand(context.Background(), "hc") })

	res := env.Cmd("run", "-n", "hc", "--health-cmd", "true", "--", "sleep", "300").Exec(ctx)

	if res.Err != nil {
		t.Fatalf("run failed: %v\nstderr:\n%s", res.Err, res.Stderr)
	}
	id := env.resolvedID(ctx, "hc")
	lines := strings.Split(res.Stderr, "\n")
	if len(lines) != 1 {
		t.Fatalf("stderr holds %d lines, want 1:\n%s", len(lines), res.Stderr)
	}
	line := lines[0]
	prefix := "warning: the healthcheck timer of " + id + " was not scheduled: "
	if !strings.HasPrefix(line, prefix) || !strings.Contains(line, "systemd-run") {
		t.Fatalf("stderr = %q, want a warning that starts %q and names systemd-run", line, prefix)
	}
	if strings.HasSuffix(line, ":") || strings.Count(line, id) != 1 {
		t.Fatalf("stderr = %q, want no trailing colon and the id once", line)
	}
	if state, _ := env.inspectJSON(ctx, "hc")["State"].(string); state != "running" {
		t.Fatalf("state of hc = %q, want running", state)
	}
}

func TestHealthcheck_WaitHealthy(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newHealthEnv(t)
	flag, pass := healthFlag(t)

	env.runHealthy(ctx, "hc", "--health-cmd", "test -f "+flag, "--", "sleep", "300")

	waited := make(chan Result, 1)
	go func() {
		waited <- env.Cmd("wait", "--condition", "healthy", "hc").
			WithTimeout(30 * time.Second).Exec(ctx)
	}()

	// The wait blocks while the command is starting.
	select {
	case res := <-waited:
		t.Fatalf("wait returned before the command was healthy: %+v", res)
	case <-time.After(time.Second):
	}

	pass()
	if _, code := env.healthcheckRun(ctx, "hc"); code != 0 {
		t.Fatalf("probe exit %d, want 0", code)
	}
	res := <-waited
	if res.Err != nil || res.Stdout != "0" {
		t.Fatalf("wait --condition healthy: %+v", res)
	}

	env.Run(ctx, "plain", "sleep", "300")
	env.Cmd("wait", "--condition", "healthy", "plain").
		WithTimeout(10*time.Second).ExpectFail(ctx, t, "no healthcheck")
}

func composeHealthYAML(project, flag string) string {
	return fmt.Sprintf(`name: %s
commands:
  db:
    args: [sleep, "300"]
    healthcheck:
      test: ["CMD-SHELL", "test -f %s"]
      interval: disable
  api:
    args: [sleep, "300"]
    after:
      db:
        condition: healthy
`, project, flag)
}

func TestComposeHealthcheck_UpWaitsForHealthy(t *testing.T) {
	ctx := testContext(t)
	env := newHealthEnv(t)
	wd := composeWorkdir(t)
	project := "tc-health-up"
	flag, pass := healthFlag(t)
	composePath := writeComposeFile(t, wd, composeHealthYAML(project, flag))
	t.Cleanup(func() { cleanupProject(context.Background(), env, wd, project) })

	upDone := make(chan Result, 1)
	go func() {
		upDone <- env.Cmd("compose", "--workdir", wd, "-f", composePath, "up").
			WithTimeout(60 * time.Second).Exec(ctx)
	}()

	var dbId string
	waitUntil(t, defaultTimeout, func() bool {
		dbId = composeCommandID(ctx, env, wd, project, "db")
		return dbId != ""
	}, "db was not created")
	env.waitForState(ctx, dbId, "running", defaultTimeout)

	// up holds api back while db is not healthy.
	select {
	case res := <-upDone:
		t.Fatalf("up returned before db was healthy: %+v", res)
	case <-time.After(time.Second):
	}
	if apiId := composeCommandID(ctx, env, wd, project, "api"); apiId != "" {
		if state := env.inspectJSON(ctx, apiId)["State"]; state == "running" {
			t.Fatalf("api runs before db is healthy")
		}
	}

	pass()
	if _, code := env.healthcheckRun(ctx, dbId); code != 0 {
		t.Fatalf("probe of db exit %d, want 0", code)
	}
	res := <-upDone
	if res.Err != nil {
		t.Fatalf("compose up: %v\nstdout:\n%s\nstderr:\n%s", res.Err, res.Stdout, res.Stderr)
	}
	events := parseProgress(t, res.Stdout)
	if !progressReached(events, "db", "healthy") || !progressReached(events, "api", "running") {
		t.Fatalf("up progress lacks db healthy or api running:\n%s", res.Stdout)
	}

	ps := env.run(ctx, "compose", "--workdir", wd, "-f", composePath, "ps")
	header, _, _ := strings.Cut(ps, "\n")
	if !strings.Contains(header, "HEALTH") || !strings.Contains(ps, "healthy") {
		t.Fatalf("compose ps lacks the health column:\n%s", ps)
	}
	health := env.run(ctx, "compose", "--workdir", wd, "-f", composePath, "ps",
		"--format", "{{.Command}}={{healthStatus .Health}}")
	for _, want := range []string{"db=healthy", "api=-"} {
		if !strings.Contains(health, want) {
			t.Fatalf("compose ps --format lacks %q:\n%s", want, health)
		}
	}

	waited := env.run(ctx, "compose", "--workdir", wd, "-f", composePath,
		"wait", "--condition", "healthy", "db")
	if !strings.HasPrefix(waited, "done") {
		t.Fatalf("compose wait --condition healthy: %q", waited)
	}
}

func TestComposeHealthcheck_UnhealthyFailsDependent(t *testing.T) {
	ctx := testContext(t)
	env := newHealthEnv(t)
	wd := composeWorkdir(t)
	project := "tc-health-unhealthy"
	flag, _ := healthFlag(t)
	yaml := strings.Replace(composeHealthYAML(project, flag),
		"      interval: disable\n", "      interval: disable\n      retries: 1\n", 1)
	composePath := writeComposeFile(t, wd, yaml)
	t.Cleanup(func() { cleanupProject(context.Background(), env, wd, project) })

	upDone := make(chan Result, 1)
	go func() {
		upDone <- env.Cmd("compose", "--workdir", wd, "-f", composePath, "up").
			WithTimeout(60 * time.Second).Exec(ctx)
	}()

	var dbId string
	waitUntil(t, defaultTimeout, func() bool {
		dbId = composeCommandID(ctx, env, wd, project, "db")
		return dbId != ""
	}, "db was not created")
	env.waitForState(ctx, dbId, "running", defaultTimeout)

	if out, code := env.healthcheckRun(ctx, dbId); code != 1 || out != "unhealthy" {
		t.Fatalf("probe of db: stdout %q, exit %d", out, code)
	}
	res := <-upDone
	if res.Err == nil {
		t.Fatalf("compose up succeeded with an unhealthy dependency:\n%s", res.Stdout)
	}
	if !progressReached(parseProgress(t, res.Stdout), "db", "unhealthy") {
		t.Fatalf("up progress lacks db unhealthy:\n%s", res.Stdout)
	}
	if apiId := composeCommandID(ctx, env, wd, project, "api"); apiId != "" {
		if state := env.inspectJSON(ctx, apiId)["State"]; state == "running" {
			t.Fatalf("api runs although db is unhealthy")
		}
	}
}

func TestComposeHealthcheck_RecreateOnChange(t *testing.T) {
	ctx := testContext(t)
	env := newHealthEnv(t)
	wd := composeWorkdir(t)
	project := "tc-health-recreate"
	yaml := func(retries int) string {
		return fmt.Sprintf(`name: %s
commands:
  alpha:
    args: [sleep, "300"]
    healthcheck:
      test: ["CMD", "true"]
      retries: %d
`, project, retries)
	}
	composePath := writeComposeFile(t, wd, yaml(3))
	t.Cleanup(func() { cleanupProject(context.Background(), env, wd, project) })

	env.run(ctx, "compose", "--workdir", wd, "-f", composePath, "up")
	idBefore := composeCommandID(ctx, env, wd, project, "alpha")

	stdout := env.run(ctx, "compose", "--workdir", wd, "-f", composePath, "up")
	if !progressReached(parseProgress(t, stdout), "alpha", "unchanged") {
		t.Fatalf("an unchanged healthcheck recreated alpha:\n%s", stdout)
	}

	writeComposeFile(t, wd, yaml(4))
	stdout = env.run(ctx, "compose", "--workdir", wd, "-f", composePath, "up")
	if !progressReached(parseProgress(t, stdout), "alpha", "recreated") {
		t.Fatalf("a healthcheck edit did not recreate alpha:\n%s", stdout)
	}
	idAfter := composeCommandID(ctx, env, wd, project, "alpha")
	if idAfter == "" || idAfter == idBefore {
		t.Fatalf("alpha id should have changed: before %s, after %s", idBefore, idAfter)
	}
	cfg, _ := env.inspectJSON(ctx, idAfter)["Config"].(map[string]any)
	hc, _ := cfg["healthcheck"].(map[string]any)
	if hc["retries"] != float64(4) {
		t.Fatalf("recreated healthcheck = %v, want retries 4", hc)
	}
}
