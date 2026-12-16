package pman_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The tests below drive the hooks of compose stop, down and restart through
// the CLI, with the mark hooks of compose_hooks_run_test.go.

// commandNames lists the name of every command of the test's store.
func commandNames(ctx context.Context, t *testing.T, e *testEnv) []string {
	t.Helper()
	return strings.Fields(e.Cmd("ls", "--all", "--format", "{{.Name}}").Run(ctx, t))
}

// fileLines returns the lines of path, sorted, or nil when it does not exist.
func fileLines(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	must(t, err)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	slices.Sort(lines)
	return lines
}

// progressErrorWith reports whether any event of the trace carries an error
// containing want.
func progressErrorWith(events []progressEvent, want string) bool {
	return slices.ContainsFunc(events, func(ev progressEvent) bool {
		return strings.Contains(ev.Error, want)
	})
}

func TestComposeHooksDownRunsTeardownHooks(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newTestEnv(t)
	wd := composeWorkdir(t)
	project := "tc-hooks-down"
	marker := filepath.Join(wd, "marker.txt")
	released := filepath.Join(wd, "released.txt")
	composePath := writeComposeFile(t, wd, markedWebYAML(project, marker, "v1", 2)+fmt.Sprintf(
		`      - name: scratch
        resource: scratch
        create_pre: [sh, -c, "echo scratch-$$PMAN_COMPOSE_SCALE_INDEX"]
        remove_post: [sh, -c, %q]
`, `echo "$$PMAN_COMPOSE_SCALE_INDEX $$PMAN_COMPOSE_RESOURCE_VALUE" >> `+
			shellQuote(released)))
	t.Cleanup(func() {
		ctx := context.Background()
		cleanupProject(ctx, env, wd, project)
		cleanupIntermediates(ctx, env, wd, project)
	})
	compose := func(args ...string) *Cmd {
		return env.Cmd(append([]string{"compose", "--workdir", wd, "-f", composePath}, args...)...)
	}

	compose("up").Run(ctx, t)
	for idx := 1; idx <= 2; idx++ {
		env.waitForState(ctx, replicaID(ctx, t, env, wd, project, "web", idx), "running",
			defaultTimeout)
	}
	clearMarker(t, marker)

	compose("down").Run(ctx, t)

	want := []string{"v1 stop_pre", "v1 stop_post", "v1 remove_pre", "v1 remove_post"}
	for idx := 1; idx <= 2; idx++ {
		if got := markedEvents(t, marker, "web", idx); !slices.Equal(got, want) {
			t.Errorf("hooks of web-%d = %q, want %q", idx, got, want)
		}
	}
	if got, want := fileLines(t, released), []string{"1 scratch-1", "2 scratch-2"}; !slices.Equal(
		got, want) {
		t.Errorf("released = %q, want %q", got, want)
	}
	if names := commandNames(ctx, t, env); len(names) != 0 {
		t.Errorf("down should leave no command, holder or hook command behind: %q", names)
	}
}

func TestComposeHooksStopReleasesStartResource(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newTestEnv(t)
	wd := composeWorkdir(t)
	project := "tc-hooks-stop"
	marker := filepath.Join(wd, "marker.txt")
	counter := filepath.Join(wd, "counter.txt")
	released := filepath.Join(wd, "released.txt")
	acquire := fmt.Sprintf(`n=$$(cat %[1]s 2>/dev/null || echo 0); n=$$((n+1)); `+
		`echo $$n > %[1]s; echo port-$$n`, shellQuote(counter))
	release := `echo "$$PMAN_COMPOSE_RESOURCE_VALUE" >> ` + shellQuote(released)
	composePath := writeComposeFile(t, wd, markedWebYAML(project, marker, "v1", 1)+fmt.Sprintf(
		`      - name: port
        resource: port
        start_pre: [sh, -c, %q]
        stop_post: [sh, -c, %q]
`, acquire, release))
	t.Cleanup(func() {
		ctx := context.Background()
		cleanupProject(ctx, env, wd, project)
		cleanupIntermediates(ctx, env, wd, project)
	})
	compose := func(args ...string) *Cmd {
		return env.Cmd(append([]string{"compose", "--workdir", wd, "-f", composePath}, args...)...)
	}

	compose("up").Run(ctx, t)
	env.waitForState(ctx, replicaID(ctx, t, env, wd, project, "web", 1), "running",
		defaultTimeout)
	if got := compose("resource", "get", "web", "port").Run(ctx, t); got != "port-1" {
		t.Fatalf("resource after up = %q, want port-1", got)
	}
	clearMarker(t, marker)

	compose("stop").Run(ctx, t)

	if got, want := markedEvents(t, marker, "web", 1), []string{
		"v1 stop_pre", "v1 stop_post",
	}; !slices.Equal(got, want) {
		t.Errorf("hooks of the stop = %q, want %q", got, want)
	}
	if got := fileLines(t, released); !slices.Equal(got, []string{"port-1"}) {
		t.Errorf("released = %q, want [port-1]", got)
	}
	compose("resource", "get", "web", "port").ExpectFail(ctx, t)

	compose("start").Run(ctx, t)

	if got := compose("resource", "get", "web", "port").Run(ctx, t); got != "port-2" {
		t.Errorf("resource after start = %q, want port-2", got)
	}
}

func TestComposeHooksDownReleasesStartResourceOfExitedReplica(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newTestEnv(t)
	wd := composeWorkdir(t)
	project := "tc-hooks-down-exited"
	released := filepath.Join(wd, "released.txt")
	release := `echo "$$PMAN_COMPOSE_RESOURCE_VALUE" >> ` + shellQuote(released)
	composePath := writeComposeFile(t, wd, fmt.Sprintf(`name: %s
commands:
  web:
    args: ["true"]
    hooks:
      - name: port
        resource: port
        start_pre: [echo, port-1]
        stop_post: [sh, -c, %q]
`, project, release))
	t.Cleanup(func() {
		ctx := context.Background()
		cleanupProject(ctx, env, wd, project)
		cleanupIntermediates(ctx, env, wd, project)
	})
	compose := func(args ...string) *Cmd {
		return env.Cmd(append([]string{"compose", "--workdir", wd, "-f", composePath}, args...)...)
	}

	compose("up").Run(ctx, t)
	env.waitForState(ctx, replicaID(ctx, t, env, wd, project, "web", 1), "exited",
		defaultTimeout)
	if got := compose("resource", "get", "web", "port").Run(ctx, t); got != "port-1" {
		t.Fatalf("resource after up = %q, want port-1", got)
	}

	// web exited on its own, so down runs no stop hooks for it.
	stdout := compose("down", "--progress", "json").Run(ctx, t)

	if got := fileLines(t, released); !slices.Equal(got, []string{"port-1"}) {
		t.Errorf("released = %q, want [port-1]", got)
	}
	if !hasHookRecord(hookProgress(t, stdout), "web", "port", "stop_post", "hook-succeeded") {
		t.Errorf("down should report the stop_post release:\n%s", stdout)
	}
	if names := commandNames(ctx, t, env); len(names) != 0 {
		t.Errorf("down should leave no command or holder behind: %q", names)
	}
}

func TestComposeHooksRecreateReleasesStartResourceOfExitedReplica(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newTestEnv(t)
	wd := composeWorkdir(t)
	project := "tc-hooks-recreate-exited"
	counter := filepath.Join(wd, "counter.txt")
	released := filepath.Join(wd, "released.txt")
	acquire := fmt.Sprintf(`n=$$(cat %[1]s 2>/dev/null || echo 0); n=$$((n+1)); `+
		`echo $$n > %[1]s; echo port-$$n`, shellQuote(counter))
	release := `echo "$$PMAN_COMPOSE_RESOURCE_VALUE" >> ` + shellQuote(released)
	// tag is an argument true ignores, so editing it only recreates web.
	webYAML := func(tag string) string {
		return fmt.Sprintf(`name: %s
commands:
  web:
    args: ["true", %q]
    hooks:
      - name: port
        resource: port
        start_pre: [sh, -c, %q]
        stop_post: [sh, -c, %q]
`, project, tag, acquire, release)
	}
	composePath := writeComposeFile(t, wd, webYAML("v1"))
	t.Cleanup(func() {
		ctx := context.Background()
		cleanupProject(ctx, env, wd, project)
		cleanupIntermediates(ctx, env, wd, project)
	})
	compose := func(args ...string) *Cmd {
		return env.Cmd(append([]string{"compose", "--workdir", wd, "-f", composePath}, args...)...)
	}

	compose("up").Run(ctx, t)
	env.waitForState(ctx, replicaID(ctx, t, env, wd, project, "web", 1), "exited",
		defaultTimeout)
	if got := compose("resource", "get", "web", "port").Run(ctx, t); got != "port-1" {
		t.Fatalf("resource after up = %q, want port-1", got)
	}

	writeComposeFile(t, wd, webYAML("v2"))
	// web exited on its own, so the recreate runs no stop hooks for it.
	stdout := compose("up", "--progress", "json").Run(ctx, t)

	if got := fileLines(t, released); !slices.Equal(got, []string{"port-1"}) {
		t.Errorf("released = %q, want [port-1]", got)
	}
	if !hasHookRecord(hookProgress(t, stdout), "web", "port", "stop_post", "hook-succeeded") {
		t.Errorf("the recreate should report the stop_post release:\n%s", stdout)
	}
	if got := compose("resource", "get", "web", "port").Run(ctx, t); got != "port-2" {
		t.Errorf("resource after the recreate = %q, want port-2", got)
	}
}

func TestComposeHooksScaleDownReleasesStartResourceOfExitedReplica(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newTestEnv(t)
	wd := composeWorkdir(t)
	project := "tc-hooks-scale-exited"
	released := filepath.Join(wd, "released.txt")
	release := `echo "$$PMAN_COMPOSE_RESOURCE_VALUE" >> ` + shellQuote(released)
	composePath := writeComposeFile(t, wd, fmt.Sprintf(`name: %s
commands:
  web:
    scale: 2
    args: ["true"]
    hooks:
      - name: port
        resource: port
        start_pre: [sh, -c, "echo port-$$PMAN_COMPOSE_SCALE_INDEX"]
        stop_post: [sh, -c, %q]
`, project, release))
	t.Cleanup(func() {
		ctx := context.Background()
		cleanupProject(ctx, env, wd, project)
		cleanupIntermediates(ctx, env, wd, project)
	})
	compose := func(args ...string) *Cmd {
		return env.Cmd(append([]string{"compose", "--workdir", wd, "-f", composePath}, args...)...)
	}

	compose("up").Run(ctx, t)
	for idx := 1; idx <= 2; idx++ {
		env.waitForState(ctx, replicaID(ctx, t, env, wd, project, "web", idx), "exited",
			defaultTimeout)
	}
	replica1 := composeReplica(ctx, env, wd, project, "web", 1)["Name"].(string)
	replica2 := composeReplica(ctx, env, wd, project, "web", 2)["Name"].(string)

	// web-2 exited on its own, so the scale-down runs no stop hooks for it.
	stdout := compose("scale", "--progress", "json", "web=1").Run(ctx, t)

	if got := fileLines(t, released); !slices.Equal(got, []string{"port-2"}) {
		t.Errorf("released = %q, want [port-2]", got)
	}
	if !hasHookRecord(hookProgress(t, stdout), "web-2", "port", "stop_post", "hook-succeeded") {
		t.Errorf("the scale-down should report the stop_post release:\n%s", stdout)
	}
	names := commandNames(ctx, t, env)
	if holder := replica2 + ".res.port"; slices.Contains(names, holder) {
		t.Errorf("the release should remove the holder %s: %q", holder, names)
	}
	if holder := replica1 + ".res.port"; !slices.Contains(names, holder) {
		t.Errorf("the kept replica should keep its holder %s: %q", holder, names)
	}
}

func TestComposeHooksRestartRunsStopThenStartHooks(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newTestEnv(t)
	wd := composeWorkdir(t)
	project := "tc-hooks-restart"
	marker := filepath.Join(wd, "marker.txt")
	composePath := writeComposeFile(t, wd, markedWebYAML(project, marker, "v1", 1))
	t.Cleanup(func() {
		ctx := context.Background()
		cleanupProject(ctx, env, wd, project)
		cleanupIntermediates(ctx, env, wd, project)
	})
	compose := func(args ...string) *Cmd {
		return env.Cmd(append([]string{"compose", "--workdir", wd, "-f", composePath}, args...)...)
	}

	compose("up").Run(ctx, t)
	env.waitForState(ctx, replicaID(ctx, t, env, wd, project, "web", 1), "running",
		defaultTimeout)
	clearMarker(t, marker)

	compose("restart").Run(ctx, t)

	want := []string{"v1 stop_pre", "v1 stop_post", "v1 start_pre", "v1 start_post"}
	if got := markedEvents(t, marker, "web", 1); !slices.Equal(got, want) {
		t.Fatalf("hooks of the restart = %q, want %q", got, want)
	}
}

func TestComposeHooksRestartStartsReplicaThatNeverStarted(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newTestEnv(t)
	wd := composeWorkdir(t)
	project := "tc-hooks-restart-created"
	marker := filepath.Join(wd, "marker.txt")
	composePath := writeComposeFile(t, wd, markedWebYAML(project, marker, "v1", 1))
	t.Cleanup(func() {
		ctx := context.Background()
		cleanupProject(ctx, env, wd, project)
		cleanupIntermediates(ctx, env, wd, project)
	})
	compose := func(args ...string) *Cmd {
		return env.Cmd(append([]string{"compose", "--workdir", wd, "-f", composePath}, args...)...)
	}

	compose("create").Run(ctx, t)
	if st := composeReplicaState(ctx, env, wd, project, "web", 1); st != "created" {
		t.Fatalf("web should be created, got %q", st)
	}
	clearMarker(t, marker)

	compose("restart").Run(ctx, t)

	want := []string{"v1 start_pre", "v1 start_post"}
	if got := markedEvents(t, marker, "web", 1); !slices.Equal(got, want) {
		t.Errorf("hooks of the restart = %q, want %q", got, want)
	}
	env.waitForState(ctx, replicaID(ctx, t, env, wd, project, "web", 1), "running",
		defaultTimeout)
}

func TestComposeHooksRestartProgress(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newTestEnv(t)
	wd := composeWorkdir(t)
	project := "tc-hooks-restart-progress"
	marker := filepath.Join(wd, "marker.txt")
	composePath := writeComposeFile(t, wd, markedWebYAML(project, marker, "v1", 1)+
		`      - name: warn
        stop_pre:
          args: [sh, -c, "exit 1"]
          on_error: continue
`)
	t.Cleanup(func() {
		ctx := context.Background()
		cleanupProject(ctx, env, wd, project)
		cleanupIntermediates(ctx, env, wd, project)
	})
	compose := func(args ...string) *Cmd {
		return env.Cmd(append([]string{"compose", "--workdir", wd, "-f", composePath}, args...)...)
	}

	compose("up").Run(ctx, t)
	env.waitForState(ctx, replicaID(ctx, t, env, wd, project, "web", 1), "running",
		defaultTimeout)

	stdout := compose("restart", "--progress", "json").Run(ctx, t)

	events := hookProgress(t, stdout)
	for _, want := range []struct{ hook, lifecycle, phase string }{
		{"mark", "stop_pre", "hook-succeeded"},
		{"mark", "stop_post", "hook-succeeded"},
		{"mark", "start_pre", "hook-running"},
		{"mark", "start_post", "hook-succeeded"},
		{"warn", "stop_pre", "hook-warning"},
	} {
		if !hasHookRecord(events, "web", want.hook, want.lifecycle, want.phase) {
			t.Errorf("no %s record of %s %s:\n%s", want.phase, want.hook, want.lifecycle, stdout)
		}
	}
	for _, ev := range parseProgress(t, stdout) {
		if ev.Op != "restart" {
			t.Errorf("a restart record names op %q:\n%s", ev.Op, stdout)
			break
		}
	}
	if !hasResultLine(stdout, "restarted", "web") {
		t.Errorf("restart should still print its result line:\n%s", stdout)
	}
}

func TestComposeHooksDownKeepsReplicaWhoseStopPreFails(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newTestEnv(t)
	wd := composeWorkdir(t)
	project := "tc-hooks-down-keep"
	composePath := writeComposeFile(t, wd, fmt.Sprintf(`name: %s
commands:
  web:
    scale: 2
    args: [sleep, "300"]
    hooks:
      - name: gate
        stop_pre: [sh, -c, '[ "$$PMAN_COMPOSE_SCALE_INDEX" != 1 ]']
  db:
    args: [sleep, "300"]
`, project))
	t.Cleanup(func() {
		ctx := context.Background()
		cleanupProject(ctx, env, wd, project)
		cleanupIntermediates(ctx, env, wd, project)
	})
	compose := func(args ...string) *Cmd {
		return env.Cmd(append([]string{"compose", "--workdir", wd, "-f", composePath}, args...)...)
	}

	compose("up").Run(ctx, t)
	keptID := replicaID(ctx, t, env, wd, project, "web", 1)
	env.waitForState(ctx, keptID, "running", defaultTimeout)
	env.waitForState(ctx, replicaID(ctx, t, env, wd, project, "web", 2), "running",
		defaultTimeout)
	env.waitForState(ctx, replicaID(ctx, t, env, wd, project, "db", 1), "running",
		defaultTimeout)

	res := compose("down", "--progress", "json").ExpectFail(ctx, t,
		"compose down operation(s) failed")

	if status := exitStatusOf(t, res.Err); status != 1 {
		t.Errorf("down exited %d, want 1", status)
	}
	if st := env.inspectJSON(ctx, keptID)["State"]; st != "running" {
		t.Errorf("the replica whose stop_pre failed should keep running, got %v", st)
	}
	events := parseProgress(t, res.Stdout)
	if !progressReached(events, "web-1", "skipped") ||
		!progressErrorWith(events, "kept after a failed stop hook") {
		t.Errorf("web-1 should be reported kept:\n%s", res.Stdout)
	}
	if composeReplica(ctx, env, wd, project, "web", 2) != nil {
		t.Errorf("web-2 should be removed despite the failure of web-1")
	}
	if composeReplica(ctx, env, wd, project, "db", 1) != nil {
		t.Errorf("db should be removed despite the failure of web-1")
	}

	compose("down", "--force").Run(ctx, t)

	if names := commandNames(ctx, t, env); len(names) != 0 {
		t.Errorf("down --force should leave nothing behind: %q", names)
	}
}

// releaseRetryYAML declares web with a scratch resource whose release fails
// until the file ok exists, and appends the value it releases to released.
func releaseRetryYAML(project, ok, released string) string {
	release := fmt.Sprintf(`test -e %s && echo "$$PMAN_COMPOSE_RESOURCE_VALUE" >> %s`,
		shellQuote(ok), shellQuote(released))
	return fmt.Sprintf(`name: %s
commands:
  web:
    args: [sleep, "300"]
    hooks:
      - name: scratch
        resource: scratch
        create_pre: [echo, scratch-value]
        remove_post: [sh, -c, %q]
`, project, release)
}

func TestComposeHooksDownRetriesFailedRelease(t *testing.T) {
	t.Parallel()
	for _, fileless := range []bool{false, true} {
		t.Run(fmt.Sprintf("fileless=%t", fileless), func(t *testing.T) {
			t.Parallel()
			ctx := testContext(t)
			env := newTestEnv(t)
			wd := composeWorkdir(t)
			project := "tc-hooks-release-retry"
			ok := filepath.Join(wd, "ok")
			released := filepath.Join(wd, "released.txt")
			composePath := writeComposeFile(t, wd, releaseRetryYAML(project, ok, released))
			t.Cleanup(func() {
				ctx := context.Background()
				cleanupProject(ctx, env, wd, project)
				cleanupIntermediates(ctx, env, wd, project)
			})
			compose := func(args ...string) *Cmd {
				return env.Cmd(append(
					[]string{"compose", "--workdir", wd, "-f", composePath}, args...)...)
			}

			compose("up").Run(ctx, t)
			replica := composeReplica(ctx, env, wd, project, "web", 1)["Name"].(string)

			res := compose("down", "--progress", "json").ExpectFail(ctx, t)

			if !progressErrorWith(parseProgress(t, res.Stdout), `value "scratch-value"`) {
				t.Errorf("the error should name the value the release keeps:\n%s", res.Stdout)
			}
			if composeReplica(ctx, env, wd, project, "web", 1) != nil {
				t.Errorf("the replica should be removed before remove_post")
			}
			holder := replica + ".res.scratch"
			if names := commandNames(ctx, t, env); !slices.Equal(names, []string{holder}) {
				t.Fatalf("only the holder %s should be left, got %q", holder, names)
			}

			must(t, os.WriteFile(ok, nil, 0o644))
			retry := compose("down")
			if fileless {
				must(t, os.Remove(composePath))
				retry = env.Cmd("compose", "--workdir", wd, "-p", project, "down").
					InDir(t.TempDir())
			}
			retry.Run(ctx, t)

			if got := fileLines(t, released); !slices.Equal(got, []string{"scratch-value"}) {
				t.Errorf("released = %q, want [scratch-value]", got)
			}
			if names := commandNames(ctx, t, env); len(names) != 0 {
				t.Errorf("the retried release should remove the holder: %q", names)
			}
		})
	}
}

func TestComposeHooksDownReleaseOnError(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		onError  string
		wantHeld bool
		phase    string
	}{
		{onError: "continue", wantHeld: true, phase: "hook-warning"},
		{onError: "ignore", wantHeld: false, phase: "hook-ignored"},
	} {
		t.Run(tc.onError, func(t *testing.T) {
			t.Parallel()
			ctx := testContext(t)
			env := newTestEnv(t)
			wd := composeWorkdir(t)
			project := "tc-hooks-release-" + tc.onError
			composePath := writeComposeFile(t, wd, fmt.Sprintf(`name: %s
commands:
  web:
    args: [sleep, "300"]
    hooks:
      - name: scratch
        resource: scratch
        create_pre: [echo, scratch-value]
        remove_post:
          args: [sh, -c, "exit 1"]
          on_error: %s
`, project, tc.onError))
			t.Cleanup(func() {
				ctx := context.Background()
				cleanupProject(ctx, env, wd, project)
				cleanupIntermediates(ctx, env, wd, project)
			})
			compose := func(args ...string) *Cmd {
				return env.Cmd(append(
					[]string{"compose", "--workdir", wd, "-f", composePath}, args...)...)
			}

			compose("up").Run(ctx, t)

			stdout := compose("down", "--progress", "json").Run(ctx, t)

			if !slices.ContainsFunc(hookProgress(t, stdout), func(ev hookProgressEvent) bool {
				return ev.Hook == "scratch" && ev.Lifecycle == "remove_post" &&
					ev.Phase == tc.phase
			}) {
				t.Errorf("no %s record of the release:\n%s", tc.phase, stdout)
			}
			held := len(resourceHolders(ctx, env, wd, project)) == 1
			if held != tc.wantHeld {
				t.Errorf("holder kept = %t, want %t", held, tc.wantHeld)
			}
		})
	}
}

// unreleasedYAML declares web with two resources acquired at start_pre whose
// stop_post release fails: dropped under on_error ignore, exiting 4, then kept
// under keptOnError, exiting 3.
func unreleasedYAML(project, keptOnError string) string {
	return fmt.Sprintf(`name: %s
commands:
  web:
    args: [sleep, "300"]
    hooks:
      - name: dropped
        resource: dropped
        start_pre: [echo, dropped-value]
        stop_post:
          args: [sh, -c, "exit 4"]
          on_error: ignore
      - name: kept
        resource: kept
        start_pre: [echo, kept-value]
        stop_post:
          args: [sh, -c, "exit 3"]
          on_error: %s
`, project, keptOnError)
}

func TestComposeHooksDownReportsUnreleasedResources(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		keptOnError string
		progress    string
		wantFail    bool
	}{
		{keptOnError: "continue", progress: "json"},
		{keptOnError: "continue", progress: "tty"},
		{keptOnError: "fail", progress: "json", wantFail: true},
	} {
		t.Run(tc.keptOnError+"-"+tc.progress, func(t *testing.T) {
			t.Parallel()
			ctx := testContext(t)
			env := newTestEnv(t)
			wd := composeWorkdir(t)
			project := "tc-hooks-unreleased-" + tc.keptOnError + "-" + tc.progress
			composePath := writeComposeFile(t, wd, unreleasedYAML(project, tc.keptOnError))
			t.Cleanup(func() {
				ctx := context.Background()
				cleanupProject(ctx, env, wd, project)
				cleanupIntermediates(ctx, env, wd, project)
			})
			compose := func(args ...string) *Cmd {
				return env.Cmd(append(
					[]string{"compose", "--workdir", wd, "-f", composePath}, args...)...)
			}

			compose("up").Run(ctx, t)
			env.waitForState(ctx, replicaID(ctx, t, env, wd, project, "web", 1), "running",
				defaultTimeout)

			down := compose("down", "--progress", tc.progress)
			var stdout string
			if tc.wantFail {
				// The failed release fails the stop, keeps web and stays
				// unreleased. Down counts it once.
				res := down.ExpectFail(ctx, t, ": 1 compose down operation(s) failed")
				if status := exitStatusOf(t, res.Err); status != 1 {
					t.Errorf("down exited %d, want 1", status)
				}
				stdout = res.Stdout
			} else {
				stdout = down.Run(ctx, t)
			}

			want := map[string]struct{ value, err string }{
				"dropped": {"dropped-value", "exited with code 4"},
				"kept":    {"kept-value", "exited with code 3"},
			}
			if tc.progress == "tty" {
				for key, w := range want {
					line := fmt.Sprintf("web: resource %s (%s) not released: ", key, w.value)
					if !slices.ContainsFunc(strings.Split(stdout, "\n"), func(l string) bool {
						return strings.Contains(l, line) && strings.Contains(l, w.err)
					}) {
						t.Errorf("no unreleased line %q with %q:\n%s", line, w.err, stdout)
					}
				}
			} else {
				var unreleased []progressEvent
				for _, ev := range parseProgress(t, stdout) {
					if ev.Phase == "unreleased" {
						unreleased = append(unreleased, ev)
					}
				}
				if len(unreleased) != len(want) {
					t.Errorf("want one unreleased record per resource, got %d:\n%s",
						len(unreleased), stdout)
				}
				// web stopped, so down ran each release once more before it gave up.
				for _, ev := range unreleased {
					w, ok := want[ev.Resource]
					if !ok || ev.Command != "web" || ev.Value != w.value || !ev.Retried ||
						!ev.Terminal || !strings.Contains(ev.Error, w.err) {
						t.Errorf("unreleased record wrong: %+v\n%s", ev, stdout)
					}
				}
			}

			holders := resourceHolders(ctx, env, wd, project)
			if len(holders) != 1 || !strings.HasSuffix(holders[0]["Name"].(string), ".res.kept") {
				t.Errorf("only the holder of kept should be left, got %v", holders)
			}
		})
	}
}

// failFirstRunScript returns a shell script that appends a line to counter on
// every run, so runCount reads the number of runs, and fails the first one only.
func failFirstRunScript(counter string) string {
	return fmt.Sprintf(`echo run >> %[1]s; [ "$$(grep -c . %[1]s)" -ge 2 ]`, shellQuote(counter))
}

// unreleasedRecords returns the unreleased records of a JSON progress trace.
func unreleasedRecords(t *testing.T, stdout string) []progressEvent {
	t.Helper()
	var out []progressEvent
	for _, ev := range parseProgress(t, stdout) {
		if ev.Phase == "unreleased" {
			out = append(out, ev)
		}
	}
	return out
}

func TestComposeHooksDownRetriesStopReleaseOfStoppedReplica(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newTestEnv(t)
	wd := composeWorkdir(t)
	project := "tc-hooks-stop-release-retry"
	counter := filepath.Join(wd, "counter.txt")
	composePath := writeComposeFile(t, wd, fmt.Sprintf(`name: %s
commands:
  web:
    args: [sleep, "300"]
    hooks:
      - name: net
        resource: net
        start_pre: [echo, net-value]
        stop_post:
          args: [sh, -c, %q]
          on_error: continue
`, project, failFirstRunScript(counter)))
	t.Cleanup(func() {
		ctx := context.Background()
		cleanupProject(ctx, env, wd, project)
		cleanupIntermediates(ctx, env, wd, project)
	})
	compose := func(args ...string) *Cmd {
		return env.Cmd(append([]string{"compose", "--workdir", wd, "-f", composePath}, args...)...)
	}

	compose("up").Run(ctx, t)
	env.waitForState(ctx, replicaID(ctx, t, env, wd, project, "web", 1), "running",
		defaultTimeout)

	stdout := compose("down", "--progress", "json").Run(ctx, t)

	if got := runCount(t, counter); got != 2 {
		t.Errorf("the release ran %d times, want 2", got)
	}
	events := hookProgress(t, stdout)
	for _, phase := range []string{"hook-warning", "hook-succeeded"} {
		if !hasHookRecord(events, "web", "net", "stop_post", phase) {
			t.Errorf("no %s record of the release:\n%s", phase, stdout)
		}
	}
	if got := unreleasedRecords(t, stdout); len(got) != 0 {
		t.Errorf("the retried release should leave nothing unreleased, got %+v", got)
	}
	if names := commandNames(ctx, t, env); len(names) != 0 {
		t.Errorf("down should leave no command, holder or hook command behind: %q", names)
	}
}

func TestComposeHooksDownRetryKeepsReplicaOfFailedStopHook(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newTestEnv(t)
	wd := composeWorkdir(t)
	project := "tc-hooks-stop-release-retry-kept"
	counter := filepath.Join(wd, "counter.txt")
	marker := filepath.Join(wd, "marker.txt")
	composePath := writeComposeFile(t, wd, fmt.Sprintf(`name: %s
commands:
  web:
    args: [sleep, "300"]
    hooks:
      - name: net
        resource: net
        start_pre: [echo, net-value]
        stop_post: [sh, -c, %q]
      - name: mark
        stop_post: [sh, -c, %q]
`, project, failFirstRunScript(counter), "touch "+shellQuote(marker)))
	t.Cleanup(func() {
		ctx := context.Background()
		cleanupProject(ctx, env, wd, project)
		cleanupIntermediates(ctx, env, wd, project)
	})
	compose := func(args ...string) *Cmd {
		return env.Cmd(append([]string{"compose", "--workdir", wd, "-f", composePath}, args...)...)
	}

	compose("up").Run(ctx, t)
	env.waitForState(ctx, replicaID(ctx, t, env, wd, project, "web", 1), "running",
		defaultTimeout)

	// The failed stop hook fails the stop and keeps web. Down counts it once.
	res := compose("down", "--progress", "json").ExpectFail(ctx, t,
		": 1 compose down operation(s) failed")

	if status := exitStatusOf(t, res.Err); status != 1 {
		t.Errorf("down exited %d, want 1", status)
	}
	if got := runCount(t, counter); got != 2 {
		t.Errorf("the release ran %d times, want 2", got)
	}
	if _, err := os.Stat(marker); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the stop_post after the failed release should not run: %v", err)
	}
	hooks := hookProgress(t, res.Stdout)
	if !hasHookRecord(hooks, "web", "net", "stop_post", "hook-succeeded") {
		t.Errorf("the retry of the release should succeed:\n%s", res.Stdout)
	}
	if slices.ContainsFunc(hooks, func(ev hookProgressEvent) bool { return ev.Hook == "mark" }) {
		t.Errorf("no record of mark should appear:\n%s", res.Stdout)
	}
	events := parseProgress(t, res.Stdout)
	if !progressReached(events, "web", "skipped") ||
		!progressErrorWith(events, "kept after a failed stop hook") {
		t.Errorf("web should be reported kept:\n%s", res.Stdout)
	}
	if got := unreleasedRecords(t, res.Stdout); len(got) != 0 {
		t.Errorf("the retried release should leave nothing unreleased, got %+v", got)
	}
	if holders := resourceHolders(ctx, env, wd, project); len(holders) != 0 {
		t.Errorf("the retried release should remove the holder, got %v", holders)
	}
	if st := composeReplicaState(ctx, env, wd, project, "web", 1); st != "exited" {
		t.Errorf("the replica should be kept stopped, got %q", st)
	}
}

func TestComposeHooksDownDoesNotRetryReleaseOfReplicaWhoseMonitorDied(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newTestEnv(t)
	wd := composeWorkdir(t)
	project := "tc-hooks-stop-release-monitor-died"
	counter := filepath.Join(wd, "counter.txt")
	workloadPID := filepath.Join(wd, "workload.pid")
	monitorPID := filepath.Join(wd, "monitor.pid")
	// The stop_pre of crash kills the monitor of web, which leaves the workload
	// running, as a monitor that crashes during a stop does.
	composePath := writeComposeFile(t, wd, fmt.Sprintf(`name: %s
commands:
  web:
    args: [sh, -c, %q]
    hooks:
      - name: crash
        stop_pre: [sh, -c, %q]
      - name: net
        resource: net
        start_pre: [echo, net-value]
        stop_post:
          args: [sh, -c, %q]
          on_error: continue
`, project,
		"echo $$$$ > "+shellQuote(workloadPID)+"; exec sleep 300",
		"kill -9 $$(cat "+shellQuote(monitorPID)+")",
		failFirstRunScript(counter)))
	t.Cleanup(func() {
		ctx := context.Background()
		cleanupProject(ctx, env, wd, project)
		cleanupIntermediates(ctx, env, wd, project)
	})
	compose := func(args ...string) *Cmd {
		return env.Cmd(append([]string{"compose", "--workdir", wd, "-f", composePath}, args...)...)
	}

	compose("up").Run(ctx, t)
	id := replicaID(ctx, t, env, wd, project, "web", 1)
	env.waitForState(ctx, id, "running", defaultTimeout)
	workload := readPidFile(t, workloadPID)
	t.Cleanup(func() { killIfAlive(workload) })
	state, _ := env.inspectJSON(ctx, id)["StateJSON"].(map[string]any)
	pid, _ := state["monitor_pid"].(float64)
	if pid <= 0 {
		t.Fatalf("no monitor pid for web: %v", state)
	}
	must(t, os.WriteFile(monitorPID, []byte(strconv.Itoa(int(pid))), 0o644))

	stdout := compose("down", "--progress", "json").Run(ctx, t)

	if !processExists(workload) {
		t.Fatalf("the workload of web should outlive its monitor")
	}
	if got := runCount(t, counter); got != 1 {
		t.Errorf("the release ran %d times, want 1", got)
	}
	unreleased := unreleasedRecords(t, stdout)
	if len(unreleased) != 1 {
		t.Fatalf("want one unreleased record, got %+v\n%s", unreleased, stdout)
	}
	if ev := unreleased[0]; ev.Command != "web" || ev.Resource != "net" ||
		ev.Value != "net-value" || ev.Retried || !strings.Contains(ev.Error, "exited with code 1") {
		t.Errorf("unreleased record wrong: %+v\n%s", ev, stdout)
	}
	if holders := resourceHolders(ctx, env, wd, project); len(holders) != 1 {
		t.Errorf("the holder of net should be kept, got %v", holders)
	}
}
