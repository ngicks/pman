package pman_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// A command can orphan a process that exits while the command is still running.
// The monitor adopts it, in the command's session or in one of its own, and
// must not keep it as a zombie.
func TestRun_ReapsAdoptedProcess(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("the monitor adopts orphans on Linux only")
	}
	for _, tc := range []struct {
		name string
		// launcher is the command that starts the orphan's shell, "" for none.
		launcher string
	}{
		{name: "same-session"},
		{name: "detached", launcher: "setsid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.launcher != "" {
				if _, err := exec.LookPath(tc.launcher); err != nil {
					t.Skipf("needs %s(1)", tc.launcher)
				}
			}
			ctx := testContext(t)
			env := newTestEnv(t)

			dir := t.TempDir()
			// The orphan exits only once released, after the subshell that
			// started it is gone and the monitor has adopted it.
			script := `
(
	` + tc.launcher + ` sh -c 'echo $$ >"$1/pid"; until [ -e "$1/release" ]; do sleep 0.05; done' \
		sh "$1" &
)
: >"$1/orphaned"
exec sleep 300`
			env.run(ctx, "run", "-n", "orphaner", "--", "/bin/sh", "-c", script, "sh", dir)
			// Not ctx: cleanup runs after the test's context is already cancelled.
			t.Cleanup(func() { env.cleanupCommand(context.Background(), "orphaner") })

			orphan := readPidFile(t, filepath.Join(dir, "pid"))
			t.Cleanup(func() { killIfAlive(orphan) })
			waitUntil(t, defaultTimeout, func() bool {
				_, err := os.Stat(filepath.Join(dir, "orphaned"))
				return err == nil
			}, "the command never orphaned its process")
			if err := os.WriteFile(filepath.Join(dir, "release"), nil, 0o600); err != nil {
				t.Fatal(err)
			}

			waitUntil(t, 5*time.Second, func() bool { return !processExists(orphan) },
				"process %d is still in /proc after it exited", orphan)
			env.waitForState(ctx, "orphaner", "running", defaultTimeout)
		})
	}
}
