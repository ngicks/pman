//go:build linux

package monitor

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman/store"
	"github.com/ngicks/cmdman/common/config"
	"github.com/ngicks/cmdman/common/model"
	"golang.org/x/sys/unix"
	"gotest.tools/v3/assert"
)

// The environment tells the helper process which survivors to start and where
// to report their pids.
const (
	sweepHelperDetachedEnv = "CMDMAN_TEST_SWEEP_DETACHED_PID"
	sweepHelperOrphanEnv   = "CMDMAN_TEST_SWEEP_ORPHAN_PID"
	sweepHelperOwnGroupEnv = "CMDMAN_TEST_SWEEP_OWN_GROUP_PID"
	sweepHelperWrapEnv     = "CMDMAN_TEST_SWEEP_WRAPPED_CHILD_PID"
)

// A command can leave processes behind. One stays in the command's own session
// - a helper that simply outlived the process that started it - and the sweep
// reaps it before the run finishes, instead of handing it to init where it
// would go on holding whatever it holds and stack up across restarts. Another
// breaks away into a session of its own - the way a deliberately detached daemon
// such as a shared multiplexer server that must outlive the run does - and the
// sweep leaves it alone. Both are children of the monitor once their parent
// exits; the session id is what tells the leftover to reap from the daemon to
// spare.
func TestMonitorRunSweepsWhatTheCommandLeftBehind(t *testing.T) {
	// The sweep only reaches what is reparented to this process. In the monitor
	// RunMonitor arranges that; here the test process is the monitor.
	becomeSubreaperForTest(t)

	dir := t.TempDir()
	var (
		detachedPidPath = filepath.Join(dir, "detached.pid")
		orphanPidPath   = filepath.Join(dir, "orphan.pid")
	)
	t.Cleanup(func() {
		killSurvivor(t, detachedPidPath)
		killSurvivor(t, orphanPidPath)
	})

	m, _, _ := newSurvivorMonitor(t, dir, "test-monitor-sweep-survivors", []string{
		sweepHelperDetachedEnv + "=" + detachedPidPath,
		sweepHelperOrphanEnv + "=" + orphanPidPath,
	})

	// A hook keeps the monitor's session, so the sweep must leave it alone even
	// though it is a child of the monitor just like the survivors are.
	hook := exec.CommandContext(t.Context(), "sleep", "30")
	prepHookAttrs(hook)
	assert.NilError(t, hook.Start())
	t.Cleanup(func() {
		_ = hook.Process.Kill()
		_ = hook.Wait()
	})

	assert.Equal(t, runOnceWithin(t, m, 30*time.Second), 0)

	detached, ok := readPidFile(t, detachedPidPath)
	assert.Assert(t, ok, "the helper in a session of its own never reported a pid")
	orphan, ok := readPidFile(t, orphanPidPath)
	assert.Assert(t, ok, "the helper in the command's session never reported a pid")

	// The one that stayed in the command's session is reaped: it is a child of
	// the monitor once its parent exits, and its session id still matches the
	// run's, so the scan finds it.
	assert.Assert(
		t,
		survivorGone(t, orphan),
		"the process the command left in its own session outlived the run",
	)
	// The one that broke away into a session of its own is spared, the way a
	// shared multiplexer server that must outlive the run is spared. Its session
	// id no longer matches the run's, so the scan passes it by even though it is
	// a child of the monitor too. This is the guarantee that keeps the sweep from
	// tearing down a deliberately detached daemon.
	detachedStat, detachedFound := procStatOf(t, detached)
	assert.Assert(
		t,
		detachedFound && detachedStat.state != "Z",
		"the sweep took down a process that had broken away into its own session",
	)

	hookStat, hookFound := procStatOf(t, hook.Process.Pid)
	assert.Assert(
		t,
		hookFound && hookStat.state != "Z",
		"the sweep took the running hook down with the command's leftovers",
	)

	assert.Assert(t, len(m.runAnomalies) == 0, "the run reported %v", m.runAnomalies)
}

// The sweep signals what the command left behind one pid at a time and never
// the command's process group. When a stop ends the run, a process still
// handling that stop may have forked a helper into the group, and a group-wide
// signal from the sweep would kill that helper before it is done. kill takes a
// negative pid, or zero, as a process group, so every pid the sweep hands it
// must be positive.
func TestMonitorRunSweepNeverSignalsTheProcessGroup(t *testing.T) {
	assert.NilError(t, becomeSubreaper())

	dir := t.TempDir()
	orphanPidPath := filepath.Join(dir, "orphan.pid")
	t.Cleanup(func() { killSurvivor(t, orphanPidPath) })

	m, _, _ := newSurvivorMonitor(t, dir, "test-monitor-sweep-no-group-signal", []string{
		sweepHelperOrphanEnv + "=" + orphanPidPath,
	})

	// The stub still delivers every signal, so the leftover is taken down and
	// the run ends the way it would without the recording. The slice is read
	// only once runOnceWithin has received the run's outcome, which orders it
	// after every append.
	var signalled []int
	m.sweepFn = func(
		ctx context.Context,
		logger *slog.Logger,
		pgid int,
		stopRequested func() bool,
	) int {
		opts := defaultSweepOptions()
		opts.stopRequested = stopRequested
		opts.kill = func(pid int, sig syscall.Signal) error {
			signalled = append(signalled, pid)
			return unix.Kill(pid, sig)
		}
		return sweepRunSurvivorsWith(ctx, logger, pgid, opts)
	}

	assert.Equal(t, runOnceWithin(t, m, 30*time.Second), 0)

	for _, pid := range signalled {
		assert.Assert(t, pid > 0, "the sweep signalled a process group: kill(%d)", pid)
	}
	orphan, ok := readPidFile(t, orphanPidPath)
	assert.Assert(t, ok, "the helper in the command's session never reported a pid")
	// A sweep that signalled nothing at all would pass the check above, so the
	// leftover must have been signalled by its own pid.
	assert.Assert(
		t,
		slices.Contains(signalled, orphan),
		"the sweep never signalled the leftover %d; it signalled %v", orphan, signalled,
	)
	assert.Assert(
		t,
		survivorGone(t, orphan),
		"the process the command left in its own session outlived the run",
	)
	assert.Assert(t, len(m.runAnomalies) == 0, "the run reported %v", m.runAnomalies)
}

// A process wedged in an uninterruptible wait ignores SIGKILL as well, so the
// sweep gives up at its bound instead of holding the run open on it, and the
// run reports how many it left behind.
func TestMonitorRunReportsSurvivorsTheSweepCouldNotReap(t *testing.T) {
	becomeSubreaperForTest(t)

	dir := t.TempDir()
	survivorPidPath := filepath.Join(dir, "survivor.pid")
	t.Cleanup(func() { killSurvivor(t, survivorPidPath) })

	id := "test-monitor-sweep-bound"
	m, appCfg, st := newSurvivorMonitor(t, dir, id, []string{
		sweepHelperOrphanEnv + "=" + survivorPidPath,
	})

	// Signals that deliver nothing stand in for a process that will not die, so
	// the sweep runs its whole course and gives up on something still alive.
	// The bound here is the test's; the monitor's is ten seconds.
	m.sweepFn = func(
		ctx context.Context,
		logger *slog.Logger,
		pgid int,
		stopRequested func() bool,
	) int {
		ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		defer cancel()
		return sweepRunSurvivorsWith(ctx, logger, pgid, sweepOptions{
			grace:         50 * time.Millisecond,
			kill:          func(int, syscall.Signal) error { return nil },
			stopRequested: stopRequested,
		})
	}

	assert.Equal(t, runOnceWithin(t, m, 30*time.Second), 0)

	// runLoop is what publishes the outcome of a run; do what it does so the
	// anomaly can be read back where a user would find it.
	m.setExited(0)

	eventPath, err := appCfg.EventLogPath()
	assert.NilError(t, err)
	exited := lastEventOfType(t, eventPath, model.EventTypeExited)
	// The count is whatever the sweep found, not only this test's helper:
	// anything else still in the command's session is a leftover of the run too.
	unreaped, err := strconv.Atoi(exited.Attrs["survivors_unreaped"])
	assert.NilError(t, err, "the exited event carries no survivor count: %v", exited.Attrs)
	assert.Assert(t, unreaped >= 1, "the sweep reported %d survivors", unreaped)

	_, _, stateJSON, err := st.GetCommandState(id)
	assert.NilError(t, err)
	assert.DeepEqual(t, stateJSON.Warnings, []string{
		fmt.Sprintf("%d survivor(s) still alive after sweep bound", unreaped),
	})
}

// The fields the sweep reads sit after comm, which is parenthesized and may
// hold spaces and parentheses of its own.
func TestParseProcIDs(t *testing.T) {
	for _, tc := range []struct {
		name string
		stat string
		want procIDs
		err  bool
	}{
		{
			name: "plain comm",
			stat: "4242 (sleep) S 100 4200 4100 0 -1 4194560 104 0 0 0\n",
			want: procIDs{ppid: 100, pgrp: 4200, session: 4100},
		},
		{
			name: "comm with spaces and parentheses",
			stat: "4242 (a (b) c) d)) S 100 4200 4100 0 -1 4194560 104 0 0 0\n",
			want: procIDs{ppid: 100, pgrp: 4200, session: 4100},
		},
		{
			name: "comm that looks like the fields",
			stat: "4242 (x) S 1 2 3) R 100 4200 4100 0 -1\n",
			want: procIDs{ppid: 100, pgrp: 4200, session: 4100},
		},
		{
			name: "no end of comm",
			stat: "4242 (sleep S 100 4200 4100 0\n",
			err:  true,
		},
		{
			name: "too few fields",
			stat: "4242 (sleep) S 100 4200\n",
			err:  true,
		},
		{
			name: "pgrp not a number",
			stat: "4242 (sleep) S 100 x 4100 0\n",
			err:  true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseProcIDs(tc.stat)
			if tc.err {
				assert.Assert(t, err != nil, "parsed %q as %+v", tc.stat, got)
				return
			}
			assert.NilError(t, err)
			assert.Equal(t, got, tc.want)
		})
	}
}

// TestSweepHelperProcess is not a test of its own: it is the command the sweep
// tests supervise. It starts the processes the environment asks for, reports
// their pids and exits without waiting for either, which is what leaves them
// for the monitor to deal with. Starting them from here rather than from a
// shell keeps the tests off setsid(1), which is not everywhere.
//
// With sweepHelperWrapEnv set it stays up instead, as a wrapper of a child that
// outlives it (see wrapTermIgnoringChild).
func TestSweepHelperProcess(t *testing.T) {
	var (
		detachedPidPath = os.Getenv(sweepHelperDetachedEnv)
		orphanPidPath   = os.Getenv(sweepHelperOrphanEnv)
		ownGroupPidPath = os.Getenv(sweepHelperOwnGroupEnv)
		wrappedPidPath  = os.Getenv(sweepHelperWrapEnv)
	)
	if detachedPidPath == "" && orphanPidPath == "" && ownGroupPidPath == "" &&
		wrappedPidPath == "" {
		t.Skip("helper process: runs only as the command of a sweep test")
	}
	if detachedPidPath != "" {
		startSurvivor(t, detachedPidPath, survivorOwnSession)
	}
	if orphanPidPath != "" {
		startSurvivor(t, orphanPidPath, survivorInGroup)
	}
	if ownGroupPidPath != "" {
		startSurvivor(t, ownGroupPidPath, survivorOwnGroup)
	}
	if wrappedPidPath != "" {
		wrapTermIgnoringChild(t, wrappedPidPath)
	}
}

// wrapTermIgnoringChild keeps the helper up as a wrapper that dies of SIGTERM
// while its child does not. The child stays in the command's session but leads
// a process group of its own, and ignores SIGTERM. The helper writes the
// child's pid to pidPath once the child's trap is in place and then waits. A
// Go program dies of SIGTERM by default, so a stop signal to the command's
// group ends the helper and leaves the child behind.
//
// The child sets its own trap rather than inherit an ignored SIGTERM the way
// startSurvivor arranges it: signal.Reset does not undo signal.Ignore, and the
// helper must stay killable by SIGTERM.
func wrapTermIgnoringChild(t *testing.T, pidPath string) {
	t.Helper()
	trapped := pidPath + ".trapped"
	child := exec.Command(
		"/bin/sh", "-c", `trap "" TERM; : >"$1"; exec sleep 300`, "sh", trapped)
	child.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	assert.NilError(t, child.Start())
	waitUntil(t, 10*time.Second, func() bool {
		_, err := os.Stat(trapped)
		return err == nil
	}, "the child never set its trap")
	assert.NilError(
		t, os.WriteFile(pidPath, []byte(strconv.Itoa(child.Process.Pid)), 0o600))
	time.Sleep(5 * time.Minute)
}

// survivorMode says where in the command's process tree a survivor sits.
type survivorMode int

const (
	// survivorInGroup stays in the command's session and process group, the way
	// a helper that simply outlived the process that started it does.
	survivorInGroup survivorMode = iota
	// survivorOwnSession breaks away into a session of its own, the way a
	// program that deliberately detaches itself does.
	survivorOwnSession
	// survivorOwnGroup stays in the command's session but leads a process group
	// of its own, the way a shell with job control places a background job, so
	// a signal to the command's group never reaches it. It ignores SIGTERM, so
	// only SIGKILL by its own pid ends it.
	survivorOwnGroup
)

// startSurvivor starts a process that outlives this one and writes down the pid
// it runs under. Its output goes to the null device, so what these tests
// observe is the sweep alone and not the run's drain of the output a leftover
// holds open.
func startSurvivor(t *testing.T, pidPath string, mode survivorMode) {
	t.Helper()
	cmd := exec.Command("sleep", "300")
	switch mode {
	case survivorInGroup:
	case survivorOwnSession:
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	case survivorOwnGroup:
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		// An ignored disposition is inherited across the exec, while one this
		// process handles is reset to the default there.
		signal.Ignore(syscall.SIGTERM)
		defer signal.Reset(syscall.SIGTERM)
	}
	assert.NilError(t, cmd.Start())
	assert.NilError(t, os.WriteFile(pidPath, []byte(strconv.Itoa(cmd.Process.Pid)), 0o600))
}

// becomeSubreaperForTest makes the test process the subreaper until the test
// ends. PR_SET_CHILD_SUBREAPER is process-wide, so left set it would make every
// later test in the package the parent of whatever its commands orphan, and
// nothing there waits on those. The reset is registered first so it runs last,
// after the cleanups that reap the survivors already reparented here.
func becomeSubreaperForTest(t *testing.T) {
	t.Helper()
	assert.NilError(t, becomeSubreaper())
	t.Cleanup(func() {
		assert.NilError(t, unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 0, 0, 0, 0))
	})
}

// newSurvivorMonitor wires the helper process above as one non-TTY command, the
// way a monitor does for a run, and returns the monitor that supervises it. env
// is what tells the helper which survivors to start.
func newSurvivorMonitor(
	t *testing.T,
	dir, id string,
	env []string,
) (*Monitor, config.Config, *store.Store) {
	t.Helper()
	appCfg := testConfig(t, dir)
	dbPath, err := appCfg.DBPath()
	assert.NilError(t, err)

	st, err := store.OpenStore(t.Context(), dbPath, true)
	assert.NilError(t, err)
	t.Cleanup(func() { st.Close() })

	// os.Args[0] can be relative to the directory the tests were started in,
	// and the command runs elsewhere.
	exe, err := os.Executable()
	assert.NilError(t, err)

	commandDir, err := appCfg.CommandDir(id)
	assert.NilError(t, err)
	cfg := &model.CommandConfig{
		Argv:            []string{exe, "-test.run=^TestSweepHelperProcess$"},
		Dir:             dir,
		Env:             append(testEnv(), env...),
		RestartPolicy:   model.RestartPolicyNo,
		ScrollbackBytes: 4096,
		LogDriver:       model.DefaultLogDriver,
		CommandDir:      commandDir,
	}
	assert.NilError(t, st.InsertCommandConfig(id, "", cfg))
	assert.NilError(t, store.WriteCommandConfig(cfg.CommandDir, cfg))
	assert.NilError(t, st.InsertCommandState(id, model.EventTypeCreated, &model.CommandState{}))

	logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	m, err := newMonitor(t.Context(), id, appCfg, logger)
	assert.NilError(t, err)
	t.Cleanup(func() { m.Close() })
	return m, appCfg, st
}

// runOnceWithin runs the command once and returns its exit code. The run drives
// a goroutine of its own because a failed assertion calls FailNow, which only
// the test goroutine may do.
func runOnceWithin(t *testing.T, m *Monitor, timeout time.Duration) int {
	t.Helper()
	type outcome struct {
		code int
		err  error
	}
	done := make(chan outcome, 1)
	go func() {
		code, err := m.runOnce(t.Context())
		done <- outcome{code: code, err: err}
	}()
	select {
	case got := <-done:
		assert.NilError(t, got.err)
		return got.code
	case <-time.After(timeout):
		t.Fatal("the run never ended")
		return -1
	}
}

// readPidFile reads the pid a survivor wrote down for itself, reporting
// ok=false when it never got that far.
func readPidFile(t *testing.T, path string) (int, bool) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return 0, false
	}
	return pid, true
}

// killSurvivor ends the process named by the pid file and waits on it. The test
// process is the subreaper, so a survivor that is never waited on stays a
// zombie child for the rest of the package's tests.
func killSurvivor(t *testing.T, pidPath string) {
	t.Helper()
	killPidFile(t, pidPath)
	pid, ok := readPidFile(t, pidPath)
	if !ok {
		return
	}
	_ = waitGone(context.Background(), []int{pid}, 2*time.Second)
}

// survivorGone reports that pid is neither running nor waiting to be reaped.
func survivorGone(t *testing.T, pid int) bool {
	t.Helper()
	st, found := procStatOf(t, pid)
	if !found {
		return true
	}
	// A pid is handed out again once it has been reaped, so only an entry still
	// parented here speaks for the survivor.
	return st.ppid != os.Getpid()
}

// procStatOf reads pid's stat fields, reporting found=false when the process is
// gone.
func procStatOf(t *testing.T, pid int) (procStat, bool) {
	t.Helper()
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return procStat{}, false
	}
	return parseProcStat(t, string(b)), true
}
