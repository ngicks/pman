package cmdman_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func (e *testEnv) commandDataDir(id string) string {
	return filepath.Join(e.dataHome, "commands", id)
}

func (e *testEnv) commandRuntimeDir(id string) string {
	return filepath.Join(e.runtimeDir, "cmd", id)
}

func pathGone(path string) bool {
	_, err := os.Stat(path)
	return errors.Is(err, fs.ErrNotExist)
}

func lsEntry(entries []map[string]any, id string) map[string]any {
	for _, e := range entries {
		if e["ID"] == id {
			return e
		}
	}
	return nil
}

// The exit command the monitor runs removes an auto-remove command once its run
// ends, with no further cmdman call. The command outlives `run`, so the removal
// cannot come from the fold of `run`'s own wait.
func TestCleanup_AutoRemoveNeedsNoFurtherCall(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newTestEnv(t)

	id := env.run(ctx, "run", "--rm", "--", "/bin/sh", "-c", "sleep 1")
	dataDir, runtimeDir := env.commandDataDir(id), env.commandRuntimeDir(id)
	if pathGone(dataDir) {
		t.Fatalf("command dir %s is gone while the command runs", dataDir)
	}

	waitUntil(t, defaultTimeout, func() bool {
		return pathGone(dataDir) && pathGone(runtimeDir)
	}, "the directories of %s were not removed", id)

	if e := lsEntry(env.lsJSON(ctx), id); e != nil {
		t.Fatalf("command %s is still listed: %v", id, e)
	}
}

// A monitor whose exit command cannot start leaves its state files to the next
// read. The command is started through a link to cmdman that is deleted right
// away: the monitor's exit command names that link.
func TestCleanup_MissingExitCommandLeavesStateToNextList(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newTestEnv(t)

	// A hard link rather than a copy: a parallel test that forks while this one
	// still holds the copy open for writing would make its exec fail with
	// ETXTBSY.
	doomed := filepath.Join(t.TempDir(), "cmdman")
	must(t, os.Link(cmdmanBin, doomed))

	id := env.Tool(doomed, "run", "--", "/bin/sh", "-c", "sleep 1; exit 3").Run(ctx, t)
	t.Cleanup(func() { env.cleanupCommand(ctx, id) })
	must(t, os.Remove(doomed))

	// The monitor removes its PID file on the way out, right before it would
	// start the exit command.
	pidPath := filepath.Join(env.commandRuntimeDir(id), "pid")
	waitUntil(t, defaultTimeout, func() bool { return pathGone(pidPath) },
		"the monitor of %s did not exit", id)
	// Leaves an exit command that did start the time to show itself.
	time.Sleep(200 * time.Millisecond)

	e := lsEntry(env.lsJSON(ctx), id)
	if e == nil {
		t.Fatalf("command %s is not listed", id)
	}
	if e["State"] != "exited" {
		t.Fatalf("state = %v, want exited", e["State"])
	}
	if code, _ := e["ExitCode"].(float64); code != 3 {
		t.Fatalf("exit code = %v, want 3", e["ExitCode"])
	}
}

// The exits of a command that keeps restarting show while its monitor still
// runs.
func TestCleanup_ExitHistoryOfARunningCommand(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newTestEnv(t)

	id := env.run(ctx, "run", "--restart", "always", "--", "/bin/sh", "-c", "sleep 0.2; exit 5")
	t.Cleanup(func() { env.cleanupCommand(ctx, id) })

	var info map[string]any
	waitUntil(t, defaultTimeout, func() bool {
		info = env.inspectJSON(ctx, id)
		history, _ := info["ExitHistory"].([]any)
		return len(history) >= 3
	}, "the exit history of %s did not grow", id)

	history, _ := info["ExitHistory"].([]any)
	for i, h := range history {
		entry, _ := h.(map[string]any)
		if code, _ := entry["ExitCode"].(float64); code != 5 {
			t.Errorf("exit %d: code = %v, want 5", i, entry["ExitCode"])
		}
	}
	stateDetail, _ := info["StateJSON"].(map[string]any)
	if count, _ := stateDetail["restart_count"].(float64); int(count) < len(history)-1 {
		t.Errorf("restart_count = %v with %d exits", count, len(history))
	}
}
