//go:build linux

package monitor

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/ngicks/pman/common/model"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sys/unix"
	"gotest.tools/v3/assert"
)

// The environment tells the helper process of these tests what to do.
const (
	adoptedHelperDirEnv  = "PMAN_TEST_ADOPTED_DIR"
	adoptedHelperRoleEnv = "PMAN_TEST_ADOPTED_ROLE"
)

// adoptedHelperExitCode is what the helper command exits with, a value no
// failure of the test binary itself produces.
const adoptedHelperExitCode = 7

// Processes the command orphans are children of the monitor, and only the
// monitor can wait on them. One that exits is reaped while the command is still
// running, whether it stayed in the command's session or made its own the way
// conmon does. One that is still alive in its own session is left alone, during
// the run and after it, and the command keeps its own exit status.
func TestRunMonitorReapsAdopted(t *testing.T) {
	becomeSubreaperForTest(t)

	const id = "reap-adopted"
	dir := t.TempDir()
	appCfg := testConfig(t, dir)
	exe, err := os.Executable()
	assert.NilError(t, err)
	commandDir, err := appCfg.CommandDir(id)
	assert.NilError(t, err)
	assert.NilError(t, model.WriteCommandConfig(commandDir, &model.CommandConfig{
		Argv: []string{exe, "-test.run=^TestAdoptedHelperProcess$"},
		Dir:  dir,
		Env: append(
			testEnv(), adoptedHelperDirEnv+"="+dir, adoptedHelperRoleEnv+"=command"),
		RestartPolicy:   model.RestartPolicyNo,
		ScrollbackBytes: 4096,
		LogDriver:       model.DefaultLogDriver,
		CommandDir:      commandDir,
	}))

	livePidPath := filepath.Join(dir, "live.pid")
	t.Cleanup(func() { killSurvivor(t, livePidPath) })

	ended := make(chan struct{})
	var runErr error
	go func() {
		defer close(ended)
		runErr = RunMonitor(t.Context(), id, appCfg, slog.New(slog.DiscardHandler))
	}()
	release := func() {
		assert.NilError(t, os.WriteFile(filepath.Join(dir, "release"), nil, 0o600))
	}
	t.Cleanup(func() {
		release()
		<-ended
	})

	waitUntil(t, 20*time.Second, func() bool {
		select {
		case <-ended:
			t.Fatalf("the monitor returned early: %v", runErr)
		default:
		}
		_, err := os.Stat(filepath.Join(dir, "ready"))
		return err == nil
	}, "the command never left its processes behind")

	for _, name := range []string{"same-session", "detached"} {
		pid, ok := readPidFile(t, filepath.Join(dir, name+".pid"))
		assert.Assert(t, ok, "no pid of the %s process", name)
		if !eventually(5*time.Second, func() bool { return survivorGone(t, pid) }) {
			st, _ := procStatOf(t, pid)
			t.Errorf("the %s process %d was never reaped while the command ran: "+
				"state %s, ppid %d (monitor %d), session %d",
				name, pid, st.state, st.ppid, os.Getpid(), st.session)
		}
	}

	release()
	<-ended
	assert.NilError(t, runErr)

	live, ok := readPidFile(t, livePidPath)
	assert.Assert(t, ok, "no pid of the live detached process")
	st, found := procStatOf(t, live)
	assert.Assert(t, found && st.state != "Z", "the live detached process did not survive")

	_, code, _, err := stateFiles{appCfg}.GetCommandState(id)
	assert.NilError(t, err)
	assert.Assert(t, code != nil)
	assert.Equal(t, *code, adoptedHelperExitCode)
}

// A daemon the command detached outlives the run. Once it exits on its own, the
// monitor reaps it even though the run that left it is over.
func TestReaperReapsDetachedProcessAfterTheRun(t *testing.T) {
	becomeSubreaperForTest(t)

	dir := t.TempDir()
	pidPath := filepath.Join(dir, "detached.pid")
	t.Cleanup(func() { killSurvivor(t, pidPath) })
	m, _, _ := newSurvivorMonitor(t, dir, "reap-after-run", []string{
		sweepHelperDetachedEnv + "=" + pidPath,
	})
	defer m.children.startReaper(t.Context())()

	assert.Equal(t, runOnceWithin(t, m, 30*time.Second), 0)
	detached, ok := readPidFile(t, pidPath)
	assert.Assert(t, ok, "the detached process never reported a pid")
	st, found := procStatOf(t, detached)
	assert.Assert(t, found && st.state != "Z", "the detached process did not outlive the run")

	assert.NilError(t, unix.Kill(detached, unix.SIGKILL))
	assert.Assert(
		t,
		eventually(5*time.Second, func() bool { return survivorGone(t, detached) }),
		"the detached process stayed a zombie",
	)
}

// The monitor's own processes keep their exit status however soon they exit
// and however often the reaper looks.
func TestReaperLeavesExitStatusToTheOwner(t *testing.T) {
	const (
		starters = 4
		runs     = 10
	)
	r := newChildRegistry()

	ctx, cancel := context.WithCancel(t.Context())
	var reaper errgroup.Group
	reaper.Go(func() error {
		for ctx.Err() == nil {
			r.reapAdopted(ctx)
		}
		return nil
	})

	var g errgroup.Group
	for range starters {
		g.Go(func() error {
			for range runs {
				cmd := exec.Command("/bin/sh", "-c", "exit 3")
				// The process is given time to exit both before the registry has
				// recorded it and before its owner waits on it. Those are the two
				// moments the reaper could take it.
				if err := r.start(cmd, func() error {
					err := cmd.Start()
					time.Sleep(5 * time.Millisecond)
					return err
				}); err != nil {
					return err
				}
				time.Sleep(5 * time.Millisecond)
				err := r.wait(cmd)
				if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 3 {
					return fmt.Errorf("the exit status was lost: %w", err)
				}
			}
			return nil
		})
	}
	err := g.Wait()
	cancel()
	_ = reaper.Wait()
	assert.NilError(t, err)
	assert.Equal(t, len(r.owned), 0)
}

// The run-end sweep signals by pid, so the reaper must not free a pid of the
// session the sweep works on. Releasing the session makes the reaper look again
// without waiting for another child to exit.
func TestReaperLeavesSweptSessionAlone(t *testing.T) {
	r := newChildRegistry()

	// Not started through the registry, so it stands for an adopted process.
	cmd := exec.Command("/bin/sh", "-c", "exit 0")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	assert.NilError(t, cmd.Start())
	pid := cmd.Process.Pid
	t.Cleanup(func() { _ = cmd.Wait() })
	isZombie := func() bool {
		st, found := procStatOf(t, pid)
		return found && st.ppid == os.Getpid() && st.state == "Z"
	}
	waitUntil(t, 10*time.Second, isZombie, "the process never exited")

	release := r.claimSession(pid)
	r.reapAdopted(t.Context())
	assert.Assert(t, isZombie(), "the reaper took a process of the swept session")

	stop := r.startReaper(t.Context())
	defer stop()
	release()
	assert.Assert(
		t,
		eventually(5*time.Second, func() bool { return survivorGone(t, pid) }),
		"the reaper never looked again after the sweep released the session",
	)
}

// TestAdoptedHelperProcess is not a test of its own: it is the command the
// test above supervises. As the command it runs itself once more as the
// intermediate of a double fork, then stays up until it is released. The
// intermediate exits without waiting for what it started.
func TestAdoptedHelperProcess(t *testing.T) {
	dir := os.Getenv(adoptedHelperDirEnv)
	switch os.Getenv(adoptedHelperRoleEnv) {
	default:
		t.Skip("helper process: runs only as the command of an adopted process test")
	case "command":
		exe, err := os.Executable()
		assert.NilError(t, err)
		intermediate := exec.Command(exe, "-test.run=^TestAdoptedHelperProcess$")
		intermediate.Env = append(os.Environ(), adoptedHelperRoleEnv+"=intermediate")
		assert.NilError(t, intermediate.Run())
		assert.NilError(t, os.WriteFile(filepath.Join(dir, "ready"), nil, 0o600))
		if !eventually(time.Minute, func() bool {
			_, err := os.Stat(filepath.Join(dir, "release"))
			return err == nil
		}) {
			t.Fatal("never released")
		}
		os.Exit(adoptedHelperExitCode)
	case "intermediate":
		for _, p := range []struct {
			name, sleep string
			setsid      bool
		}{
			{name: "same-session", sleep: "0.3"},
			{name: "detached", sleep: "0.3", setsid: true},
			{name: "live", sleep: "300", setsid: true},
		} {
			cmd := exec.Command("sleep", p.sleep)
			cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: p.setsid}
			assert.NilError(t, cmd.Start())
			assert.NilError(t, os.WriteFile(
				filepath.Join(dir, p.name+".pid"),
				[]byte(strconv.Itoa(cmd.Process.Pid)), 0o600))
		}
	}
}

// eventually polls cond until it holds and reports whether it did within
// timeout.
func eventually(timeout time.Duration, cond func() bool) bool {
	for deadline := time.Now().Add(timeout); ; time.Sleep(10 * time.Millisecond) {
		if cond() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
	}
}
