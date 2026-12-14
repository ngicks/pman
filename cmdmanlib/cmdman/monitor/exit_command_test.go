package monitor

import (
	"context"
	"log/slog"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"gotest.tools/v3/assert"

	"github.com/ngicks/cmdman/common/model"
	"github.com/ngicks/cmdman/common/monstate"
)

// exitCommandCall is one start of the exit command a test recorded, with what
// the monitor had left behind at that moment.
type exitCommandCall struct {
	argv       []string
	lockFree   bool
	stateFile  monstate.State
	stateErr   error
	exitsSoFar int
}

type exitCommandRecorder struct {
	mu   sync.Mutex
	list []exitCommandCall
}

func (r *exitCommandRecorder) calls() []exitCommandCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.list)
}

// recordExitCommands makes m record its exit command starts instead of
// starting a process.
func recordExitCommands(m *Monitor) *exitCommandRecorder {
	r := new(exitCommandRecorder)
	m.spawnExitCommandFn = func(_ context.Context, argv []string) error {
		call := exitCommandCall{argv: argv}
		stale, err := isStaleMonitor(m.Config, m.ID)
		call.lockFree = err == nil && stale
		call.stateFile, call.stateErr = monstate.ReadState(m.CommandDir)
		exits, _ := monstate.ReadExits(m.CommandDir, time.Time{})
		call.exitsSoFar = len(exits)
		r.mu.Lock()
		r.list = append(r.list, call)
		r.mu.Unlock()
		return nil
	}
	return r
}

func newExitCommandMonitor(t *testing.T, id string, cfg *model.CommandConfig) *Monitor {
	t.Helper()
	dir := t.TempDir()
	appCfg := testConfig(t, dir)
	commandDir, err := appCfg.CommandDir(id)
	assert.NilError(t, err)
	cfg.Dir = dir
	cfg.Env = testEnv()
	cfg.ScrollbackBytes = 4096
	cfg.LogDriver = model.DefaultLogDriver
	cfg.CommandDir = commandDir
	assert.NilError(t, model.WriteCommandConfig(commandDir, cfg))

	logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	m, err := newMonitor(t.Context(), id, appCfg, logger)
	assert.NilError(t, err)
	return m
}

// The exit command starts once per monitor, after the restarts the policy
// asked for, once the run end is written and the PID lock is free.
func TestMonitorStartsExitCommandOnceAfterReleasingTheLock(t *testing.T) {
	m := newExitCommandMonitor(t, "exit-cmd-once", &model.CommandConfig{
		Argv:          []string{"/bin/sh", "-c", "exit 1"},
		RestartPolicy: model.RestartPolicyOnFailure,
		MaxRetries:    2,
	})
	exits := recordExitCommands(m)
	argv := []string{"/bin/cmdman", "__cleanup", "--id", m.ID}
	WithExitCommand(argv)(m)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	assert.NilError(t, m.run(ctx))

	calls := exits.calls()
	assert.Equal(t, len(calls), 1)
	assert.DeepEqual(t, calls[0].argv, argv)
	assert.Assert(t, calls[0].lockFree, "the exit command started while the PID lock was held")
	assert.NilError(t, calls[0].stateErr)
	assert.Equal(t, calls[0].stateFile.State, model.EventTypeExited)
	assert.Equal(t, *calls[0].stateFile.ExitCode, 1)
	assert.Equal(t, calls[0].stateFile.Detail.RestartCount, 2)
	assert.Equal(t, calls[0].exitsSoFar, 3)
}

func TestMonitorStartsNoExitCommandWhenAnotherMonitorHoldsTheLock(t *testing.T) {
	m := newExitCommandMonitor(t, "exit-cmd-busy", &model.CommandConfig{
		Argv:          []string{"/bin/sh", "-c", "true"},
		RestartPolicy: model.RestartPolicyNo,
	})
	exits := recordExitCommands(m)
	WithExitCommand([]string{"/bin/sh", "-c", "true"})(m)

	release, held, err := HoldPIDLock(m.Config, m.ID)
	assert.NilError(t, err)
	assert.Assert(t, held)
	defer release()

	assert.ErrorContains(t, m.run(t.Context()), "already running")
	assert.Equal(t, len(exits.calls()), 0)
}

// A run the monitor's own shutdown cuts short is recorded as exited with -1, no
// finish time and no exit line, which is what keeps the fold from auto-removing
// the command for it.
func TestMonitorRecordsARunItsShutdownCutShort(t *testing.T) {
	m := newExitCommandMonitor(t, "cut-short", &model.CommandConfig{
		Argv:          []string{"/bin/sh", "-c", "sleep 30"},
		RestartPolicy: model.RestartPolicyNo,
		Annotations:   map[string]string{model.AnnotationAutoRemove: "true"},
	})
	t.Cleanup(func() { _ = m.Close() })
	// What an earlier run of the same monitor left behind.
	m.stateJSON.FinishedAt = "2026-12-10T09:00:01Z"

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	assert.NilError(t, m.runLoop(ctx))

	file, err := monstate.ReadState(m.CommandDir)
	assert.NilError(t, err)
	assert.Equal(t, file.State, model.EventTypeExited)
	assert.Equal(t, *file.ExitCode, -1)
	assert.Equal(t, file.Detail.FinishedAt, "")
	exits, err := monstate.ReadExits(m.CommandDir, time.Time{})
	assert.NilError(t, err)
	assert.Equal(t, len(exits), 0)
}

func TestMonitorWithoutExitCommandStartsNothing(t *testing.T) {
	m := newExitCommandMonitor(t, "exit-cmd-none", &model.CommandConfig{
		Argv:          []string{"/bin/sh", "-c", "true"},
		RestartPolicy: model.RestartPolicyNo,
	})
	exits := recordExitCommands(m)

	assert.NilError(t, m.run(t.Context()))
	assert.Equal(t, len(exits.calls()), 0)
}
