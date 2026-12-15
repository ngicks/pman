package cmdman_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// hermeticEnviron is os.Environ() with every CMDMAN_* variable removed and
// SHELL pinned to /bin/sh.
//
// CMDMAN_* goes because, when the suite itself runs under a cmdman-supervised
// command, ambient identity (e.g. CMDMAN_CMD_ID) must not reach the child.
//
// SHELL is pinned because a tmux server takes its default-shell from the SHELL
// of the process that starts it, and every pane the mux driver splits or
// creates runs that shell until the driver respawns it with a viewer. The
// driver titles a pane just before that respawn, so a login shell whose rc sets
// the terminal title on startup can land its title in between and overwrite the
// pane name for good: no later write restores it. Which pane loses depends on
// how fast the developer's shell starts, which is what made title assertions
// flaky under load.
func hermeticEnviron() []string {
	env := slices.DeleteFunc(os.Environ(), func(s string) bool {
		return strings.HasPrefix(s, "CMDMAN_") || strings.HasPrefix(s, "SHELL=")
	})
	return append(env, "SHELL=/bin/sh")
}

func must(t *testing.T, err error) {
	if err != nil {
		t.Fatalf("%v", err)
	}
}

const defaultTimeout = 10 * time.Second

// cmdmanBin is the path to the built cmdman binary, set once by TestMain.
var cmdmanBin string

// pmonBin is the path to the built pmon binary, set once by TestMain.
// TestMain puts its directory first on the PATH of the test process, so every
// cmdman a test runs finds it, through tmux servers and panes included.
var pmonBin string

func TestMain(m *testing.M) {
	os.Exit(runMain(m))
}

// runMain holds TestMain's body so its deferred removal of the binary's temp
// directory runs: os.Exit in TestMain skips deferred calls.
func runMain(m *testing.M) int {
	// Build the cmdman binary into a temp directory.
	tmp, err := os.MkdirTemp("", "cmdman-e2e-bin-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "create temp dir: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmp)

	bin := filepath.Join(tmp, "cmdman")
	build := exec.Command("go", "build", "-o", bin, "./cmd/cmdman")
	// Build from the repository root.
	build.Dir = repoRoot()
	build.Stdout = os.Stdout
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "build cmdman: %v\n", err)
		return 1
	}
	cmdmanBin = bin

	// pmon goes to a directory of its own so that putting it on PATH
	// does not put the cmdman under test there too.
	pmonDir := filepath.Join(tmp, "pmon")
	pmon := filepath.Join(pmonDir, "pmon")
	build = exec.Command("go", "build", "-o", pmon, "./cmd/pmon")
	build.Dir = filepath.Join(filepath.Dir(repoRoot()), "pmon")
	build.Stdout = os.Stdout
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "build pmon: %v\n", err)
		return 1
	}
	pmonBin = pmon
	if err := os.Setenv(
		"PATH",
		pmonDir+string(os.PathListSeparator)+os.Getenv("PATH"),
	); err != nil {
		fmt.Fprintf(os.Stderr, "set PATH: %v\n", err)
		return 1
	}

	return m.Run()
}

// repoRoot returns the root of the cmdmancli module.
func repoRoot() string {
	// Walk up from the test file location to find go.mod.
	dir, _ := os.Getwd()
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			panic("could not find repo root")
		}
		dir = parent
	}
}

type testEnv struct {
	t          *testing.T
	dataHome   string
	runtimeDir string
	confPath   string
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	base, err := os.MkdirTemp("", "cmdman-e2e-test-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	env := &testEnv{
		t:          t,
		dataHome:   filepath.Join(base, "data"),
		runtimeDir: filepath.Join(base, "run"),
		confPath:   filepath.Join(base, "no-such-config.json"),
	}
	must(t, os.MkdirAll(env.dataHome, 0o755))
	must(t, os.MkdirAll(env.runtimeDir, 0o755))
	return env
}

// The exec* / run* helpers below are the pre-builder spelling of testEnv.Cmd,
// kept so tests that have not moved to the builder keep working off the same
// single environment composition.

func (e *testEnv) exec(ctx context.Context, args ...string) (string, string, error) {
	return e.execFull(ctx, "", nil, args...)
}

// execWithExtraEnv is like exec but appends additional environment variables.
func (e *testEnv) execWithExtraEnv(
	ctx context.Context,
	extraEnv []string,
	args ...string,
) (string, string, error) {
	return e.execFull(ctx, "", extraEnv, args...)
}

// execInDir is like exec but runs the binary with its working directory set to
// dir, so compose file auto-discovery (cmd-compose.yaml in CWD) is exercised.
func (e *testEnv) execInDir(
	ctx context.Context,
	dir string,
	args ...string,
) (string, string, error) {
	return e.execFull(ctx, dir, nil, args...)
}

// execFull runs the binary with an optional working directory (dir, "" inherits
// the parent CWD) and extra environment variables appended.
func (e *testEnv) execFull(
	ctx context.Context,
	dir string,
	extraEnv []string,
	args ...string,
) (string, string, error) {
	e.t.Helper()
	res := e.Cmd(args...).InDir(dir).WithEnv(extraEnv...).Exec(ctx)
	return res.Stdout, res.Stderr, res.Err
}

func (e *testEnv) run(ctx context.Context, args ...string) string {
	e.t.Helper()
	return e.Cmd(args...).Run(ctx, e.t)
}

func (e *testEnv) runExpectFail(ctx context.Context, args ...string) (string, string) {
	e.t.Helper()
	res := e.Cmd(args...).ExpectFail(ctx, e.t)
	return res.Stdout, res.Stderr
}

// Create creates a command and registers its removal, so a test that only needs
// a command to exist does not carry the teardown half itself.
func (e *testEnv) Create(ctx context.Context, name string, argv ...string) string {
	e.t.Helper()
	id := e.Cmd(slices.Concat([]string{"create", "-n", name, "--"}, argv)...).Run(ctx, e.t)
	// Not ctx: cleanup runs after the test's context is already cancelled.
	e.t.Cleanup(func() { e.cleanupCommand(context.Background(), name) })
	return id
}

// Run is Create for a command that has to be running: create and start in one,
// with the same registered removal.
func (e *testEnv) Run(ctx context.Context, name string, argv ...string) string {
	e.t.Helper()
	id := e.Cmd(slices.Concat([]string{"run", "-n", name, "--"}, argv)...).Run(ctx, e.t)
	// Not ctx: cleanup runs after the test's context is already cancelled.
	e.t.Cleanup(func() { e.cleanupCommand(context.Background(), name) })
	return id
}

// waitForState polls "cmdman inspect" until the command reaches the desired state
// or the timeout is reached.
func (e *testEnv) waitForState(ctx context.Context, idOrName, state string, timeout time.Duration) {
	e.t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		stdout, _, _ := e.exec(ctx, "inspect", idOrName)
		if stdout == "" {
			time.Sleep(50 * time.Millisecond)
			continue
		}
		var result map[string]any
		if err := json.Unmarshal([]byte(stdout), &result); err != nil {
			time.Sleep(50 * time.Millisecond)
			continue
		}
		if result["State"] == state {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	// One last attempt for the error message.
	stdout, _, _ := e.exec(ctx, "inspect", idOrName)
	e.t.Fatalf("timed out waiting for state %q; last inspect output:\n%s", state, stdout)
}

// inspectJSON runs "cmdman inspect" and returns the parsed JSON.
func (e *testEnv) inspectJSON(ctx context.Context, idOrName string) map[string]any {
	e.t.Helper()
	stdout := e.run(ctx, "inspect", idOrName)
	var result map[string]any
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		e.t.Fatalf("parse inspect output: %v\nraw output:\n%s", err, stdout)
	}
	return result
}

// resolvedID returns the command id behind a name. The verbs that report per
// target name the id, while `run -n` echoes back the name it was given.
func (e *testEnv) resolvedID(ctx context.Context, idOrName string) string {
	e.t.Helper()
	id, _ := e.inspectJSON(ctx, idOrName)["ID"].(string)
	if id == "" {
		e.t.Fatalf("no ID in inspect output for %q", idOrName)
	}
	return id
}

// lsJSON runs "cmdman ls --format '{{json .}}'" and returns the parsed entries.
// Each line of output is a separate JSON object.
func (e *testEnv) lsJSON(ctx context.Context, extraArgs ...string) []map[string]any {
	e.t.Helper()
	args := append([]string{"ls", "--format", "{{json .}}", "-a"}, extraArgs...)
	stdout := e.run(ctx, args...)
	stdout = strings.TrimSpace(stdout)
	if stdout == "" {
		return nil
	}
	var result []map[string]any
	for line := range strings.SplitSeq(stdout, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			e.t.Fatalf("parse ls line: %v\nraw line:\n%s", err, line)
		}
		result = append(result, entry)
	}
	return result
}

// cleanupCommand stops and removes a command, ignoring errors.
func (e *testEnv) cleanupCommand(ctx context.Context, idOrName string) {
	e.t.Helper()
	// Callers register this with t.Cleanup, and the test's context is already
	// cancelled by then: a cancelled ctx would kill each invocation before it
	// stops anything, leaking the monitor and its child. Cmd.Exec still bounds
	// every invocation with its own timeout.
	ctx = context.WithoutCancel(ctx)
	e.exec(ctx, "stop", idOrName)
	// Wait a moment for the monitor to exit.
	time.Sleep(200 * time.Millisecond)
	e.exec(ctx, "rm", "-f", idOrName)
}

// waitUntil polls fn until it returns true or the timeout is reached.
func waitUntil(t *testing.T, timeout time.Duration, fn func() bool, msgAndArgs ...any) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	if len(msgAndArgs) > 0 {
		format, _ := msgAndArgs[0].(string)
		t.Fatalf(format, msgAndArgs[1:]...)
	} else {
		t.Fatal("waitUntil timed out")
	}
}

// readPidFile waits until path carries a pid and returns it. A command that
// records a pid for the test to observe writes it as its first act, so the
// wait only covers the gap between the CLI returning and the shell running.
func readPidFile(t *testing.T, path string) int {
	t.Helper()
	var pid int
	waitUntil(t, defaultTimeout, func() bool {
		b, err := os.ReadFile(path)
		if err != nil {
			return false
		}
		n, err := strconv.Atoi(strings.TrimSpace(string(b)))
		if err != nil || n <= 0 {
			return false
		}
		pid = n
		return true
	}, "pid file %s never carried a pid", path)
	return pid
}

// processExists reports whether /proc still lists pid. A zombie keeps its
// entry, so this only goes false once the process has also been reaped -
// which is what a caller checking that a run left nothing behind wants.
func processExists(pid int) bool {
	_, err := os.Stat("/proc/" + strconv.Itoa(pid))
	return err == nil
}

// killIfAlive sends SIGKILL to pid, ignoring a process that is already gone.
// SIGKILL rather than SIGTERM: a test survivor is only interesting because it
// ignores SIGTERM, and an ignored disposition survives exec.
func killIfAlive(pid int) {
	if pid > 0 {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
}
