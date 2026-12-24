package healthcheck_test

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"gotest.tools/v3/assert"

	"github.com/ngicks/pman/pmanlib/pman/healthcheck"
)

func shProbe(script string, timeout time.Duration) healthcheck.Probe {
	return healthcheck.Probe{
		Argv:    []string{"sh", "-c", script},
		Env:     os.Environ(),
		Timeout: timeout,
	}
}

func TestRunProbePasses(t *testing.T) {
	dir := t.TempDir()
	p := shProbe(`echo "$PWD $PROBE_VAR"; echo err >&2`, 5*time.Second)
	p.Dir = dir
	p.Env = append(p.Env, "PROBE_VAR=x")

	res, err := healthcheck.RunProbe(t.Context(), p)

	assert.NilError(t, err)
	assert.Assert(t, res.Passed())
	assert.Equal(t, res.ExitCode, 0)
	assert.Equal(t, res.Output, dir+" x\nerr\n")
	assert.Assert(t, !res.End.Before(res.Start))
}

func TestRunProbeNonZeroExit(t *testing.T) {
	res, err := healthcheck.RunProbe(t.Context(), shProbe("echo bad; exit 3", 5*time.Second))

	assert.NilError(t, err)
	assert.Assert(t, !res.Passed())
	assert.Equal(t, res.ExitCode, 3)
	assert.Assert(t, !res.TimedOut)
	assert.Equal(t, res.Output, "bad\n")
}

func TestRunProbeLooksUpTheProbeEnvPath(t *testing.T) {
	bin := t.TempDir()
	assert.NilError(t, os.WriteFile(filepath.Join(bin, "probe-only-here"),
		[]byte("#!/bin/sh\necho found\n"), 0o755))
	dir := t.TempDir()
	assert.NilError(t, os.Mkdir(filepath.Join(dir, "rel"), 0o755))
	assert.NilError(t, os.WriteFile(filepath.Join(dir, "rel", "probe-rel"),
		[]byte("#!/bin/sh\necho rel\n"), 0o755))

	for _, tc := range []struct {
		name     string
		argv0    string
		env      []string
		exitCode int
		output   string
	}{
		{
			name:   "found in the env PATH only",
			argv0:  "probe-only-here",
			env:    []string{"PATH=/nonexistent", "PATH=" + bin},
			output: "found\n",
		},
		{
			name:   "relative entry is relative to the probe dir",
			argv0:  "probe-rel",
			env:    []string{"PATH=rel"},
			output: "rel\n",
		},
		{
			name:     "missing from the env PATH",
			argv0:    "sh",
			env:      []string{"PATH=" + bin},
			exitCode: -1,
			output:   `start probe: exec: "sh": executable file not found in $PATH`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := healthcheck.RunProbe(t.Context(), healthcheck.Probe{
				Argv:    []string{tc.argv0},
				Dir:     dir,
				Env:     tc.env,
				Timeout: 5 * time.Second,
			})

			assert.NilError(t, err)
			assert.Equal(t, res.ExitCode, tc.exitCode)
			assert.Equal(t, res.Output, tc.output)
		})
	}
}

func TestRunProbeMissingProgram(t *testing.T) {
	res, err := healthcheck.RunProbe(t.Context(), healthcheck.Probe{
		Argv:    []string{filepath.Join(t.TempDir(), "missing")},
		Timeout: time.Second,
	})

	assert.NilError(t, err)
	assert.Assert(t, !res.Passed())
	assert.Equal(t, res.ExitCode, -1)
	assert.Assert(t, strings.HasPrefix(res.Output, "start probe: "), res.Output)
}

// A probe that runs out of its timeout fails, and the child it started in the
// background dies with it.
func TestRunProbeTimeoutKillsTheGroup(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	script := `sleep 30 & echo $! > ` + pidFile + `; wait`

	start := time.Now()
	res, err := healthcheck.RunProbe(t.Context(), shProbe(script, 300*time.Millisecond))

	assert.NilError(t, err)
	assert.Assert(t, time.Since(start) < 5*time.Second, "took %s", time.Since(start))
	assert.Assert(t, res.TimedOut)
	assert.Assert(t, !res.Passed())
	assert.Equal(t, res.ExitCode, -1)
	assert.Assert(t, strings.Contains(res.Output, "timed out"), res.Output)
	assertProcessGone(t, pidFile)
}

// A probe that exits 0 while a process it left behind still holds its output
// passes without waiting for that process, which is killed.
func TestRunProbeLeftoverHoldingOutput(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	script := `sleep 30 & echo $! > ` + pidFile + `; echo ok`

	start := time.Now()
	res, err := healthcheck.RunProbe(t.Context(), shProbe(script, 10*time.Second))

	assert.NilError(t, err)
	assert.Assert(t, time.Since(start) < 5*time.Second, "took %s", time.Since(start))
	assert.Assert(t, res.Passed(), "%+v", res)
	assert.Equal(t, res.Output, "ok\n")
	assertProcessGone(t, pidFile)
}

// Output past the cap is dropped without blocking the probe.
func TestRunProbeCapsOutput(t *testing.T) {
	script := `head -c 1000000 /dev/zero | tr '\0' a`

	for limit, want := range map[int]int{100: 100, 0: 1000000} {
		p := shProbe(script, 10*time.Second)
		p.OutputLimit = limit

		res, err := healthcheck.RunProbe(t.Context(), p)

		assert.NilError(t, err)
		assert.Assert(t, res.Passed(), "%+v", res.ExitCode)
		assert.Assert(t, res.Output == strings.Repeat("a", want),
			"limit %d kept %d bytes", limit, len(res.Output))
	}
}

func TestRunProbeCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := healthcheck.RunProbe(ctx, shProbe("true", time.Second))
	assert.ErrorIs(t, err, context.Canceled)
}

func assertProcessGone(t *testing.T, pidFile string) {
	t.Helper()
	data, err := os.ReadFile(pidFile)
	assert.NilError(t, err)
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	assert.NilError(t, err)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if syscall.Kill(pid, 0) != nil || isZombie(pid) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("process %d outlived the probe", pid)
}

// isZombie reports whether pid has exited and waits for its parent to reap it.
func isZombie(pid int) bool {
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return false
	}
	_, rest, ok := strings.Cut(string(data), ") ")
	return ok && strings.HasPrefix(rest, "Z")
}
