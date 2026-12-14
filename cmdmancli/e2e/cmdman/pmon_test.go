package cmdman_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman"
)

// pathWithoutPmon is the PATH of the test process with every directory that
// holds a pmon left out.
func pathWithoutPmon() string {
	var dirs []string
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if _, err := os.Stat(filepath.Join(dir, "pmon")); err == nil {
			continue
		}
		dirs = append(dirs, dir)
	}
	return "PATH=" + strings.Join(dirs, string(os.PathListSeparator))
}

// runSupervised runs `cmdman run -n name -- sleep 60` with extraEnv, requires it
// to succeed and the command to reach running, and returns its stderr.
func runSupervised(
	ctx context.Context,
	t *testing.T,
	env *testEnv,
	name string,
	extraEnv ...string,
) string {
	t.Helper()
	t.Cleanup(func() { env.cleanupCommand(context.Background(), name) })
	res := env.Cmd("run", "-n", name, "--", "sleep", "60").WithEnv(extraEnv...).Exec(ctx)
	if res.Err != nil {
		t.Fatalf("run %s: %v\nstderr: %s", name, res.Err, res.Stderr)
	}
	env.waitForState(ctx, name, "running", defaultTimeout)
	return res.Stderr
}

// The monitor binary built from the same common module as cmdman reports the
// same library version, so a start through it prints no version warning.
func TestPmonFoundOnPath(t *testing.T) {
	ctx := t.Context()
	env := newTestEnv(t)

	stderr := runSupervised(ctx, t, env, "pmon-on-path")

	if strings.Contains(stderr, "warning:") {
		t.Fatalf("run warned with matching versions: %q", stderr)
	}

	// Silence also follows from a check that never reached the monitor, which
	// only the debug log tells apart.
	const name = "pmon-version-checked"
	t.Cleanup(func() { env.cleanupCommand(context.Background(), name) })
	res := env.Cmd("--log=text", "--log-level=debug", "run", "-n", name, "--", "sleep", "60").
		Exec(ctx)
	if res.Err != nil {
		t.Fatalf("run %s: %v\nstderr: %s", name, res.Err, res.Stderr)
	}
	for _, unwanted := range []string{"monitor version check skipped", "monitor version skew"} {
		if strings.Contains(res.Stderr, unwanted) {
			t.Fatalf("run logged %q: %s", unwanted, res.Stderr)
		}
	}
}

func TestPmonFromEnvironment(t *testing.T) {
	ctx := t.Context()
	env := newTestEnv(t)

	runSupervised(ctx, t, env, "pmon-from-env",
		pathWithoutPmon(), cmdman.ENV_CMDMAN_PMON_PATH+"="+pmonBin)
}

func TestPmonFromConfigFile(t *testing.T) {
	ctx := t.Context()
	env := newTestEnv(t)
	must(t, os.WriteFile(env.confPath, []byte(`{"pmon_path": "`+pmonBin+`"}`), 0o600))

	runSupervised(ctx, t, env, "pmon-from-config", pathWithoutPmon())
}

// A start that finds no pmon names both ways to provide one, and leaves
// the command created rather than stuck in starting.
func TestPmonMissing(t *testing.T) {
	ctx := t.Context()
	env := newTestEnv(t)
	env.Create(ctx, "pmon-missing", "sleep", "60")

	env.Cmd("start", "pmon-missing").WithEnv(pathWithoutPmon()).ExpectFail(ctx, t,
		"pmon not found",
		"pmon on PATH",
		"pmon_path",
		"$"+cmdman.ENV_CMDMAN_PMON_PATH,
	)
	if state := env.inspectJSON(ctx, "pmon-missing")["State"]; state != "created" {
		t.Fatalf("state after the failed start = %v, want created", state)
	}

	// A path that is set but names no binary does not fall back to PATH.
	missing := filepath.Join(t.TempDir(), "pmon")
	env.Cmd("start", "pmon-missing").
		WithEnv(cmdman.ENV_CMDMAN_PMON_PATH+"="+missing).
		ExpectFail(ctx, t, "pmon not found", missing)
	if state := env.inspectJSON(ctx, "pmon-missing")["State"]; state != "created" {
		t.Fatalf("state after the failed start = %v, want created", state)
	}

	// run creates the command, and its failed start leaves it created too.
	env.Cmd("run", "-n", "pmon-missing-run", "--", "sleep", "60").
		WithEnv(pathWithoutPmon()).
		ExpectFail(ctx, t, "pmon not found")
	t.Cleanup(func() { env.cleanupCommand(context.Background(), "pmon-missing-run") })
	if state := env.inspectJSON(ctx, "pmon-missing-run")["State"]; state != "created" {
		t.Fatalf("state after the failed run = %v, want created", state)
	}
}
