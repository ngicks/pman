package pmonctl

import (
	"bytes"
	"database/sql"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gotest.tools/v3/assert"

	cmdstore "github.com/ngicks/cmdman/cmdmanlib/cmdman/store"
	"github.com/ngicks/cmdman/common/config"
	"github.com/ngicks/cmdman/common/model"
	"github.com/ngicks/cmdman/common/monstate"
	"github.com/ngicks/go-common/contextkey"
)

// insertFoldCommand stores id in state with its command dir where the fold
// looks for the state files, and returns that dir.
func insertFoldCommand(
	t *testing.T,
	st *cmdstore.Store,
	cfg config.Config,
	id string,
	state model.EventType,
	autoRemove bool,
) string {
	t.Helper()
	dir, err := cfg.CommandDir(id)
	assert.NilError(t, err)
	assert.NilError(t, os.MkdirAll(dir, 0o700))
	cmdCfg := &model.CommandConfig{
		Argv:            []string{"/bin/true"},
		Dir:             "/tmp",
		Env:             testEnv(),
		RestartPolicy:   model.RestartPolicyNo,
		ScrollbackBytes: config.DefaultScrollbackBytes,
		LogDriver:       model.DefaultLogDriver,
		CommandDir:      dir,
	}
	if autoRemove {
		cmdCfg.Annotations = map[string]string{cmdstore.AnnotationAutoRemove: "true"}
	}
	assert.NilError(t, st.InsertCommandConfig(id, "", cmdCfg))
	assert.NilError(t, st.InsertCommandState(id, state, &model.CommandState{MonitorPID: 99999999}))
	return dir
}

func writeExited(t *testing.T, dir string, code int) {
	t.Helper()
	assert.NilError(t, monstate.AppendExit(dir, monstate.Exit{
		Timestamp: "2026-12-10T09:00:01.000000000Z", ExitCode: code,
	}))
	assert.NilError(t, monstate.WriteState(dir, monstate.State{
		State:    model.EventTypeExited,
		ExitCode: &code,
		Detail:   model.CommandState{FinishedAt: "2026-12-10T09:00:01Z"},
	}))
}

func assertGone(t *testing.T, st *cmdstore.Store, cfg config.Config, id, dir string) {
	t.Helper()
	_, _, _, err := st.GetCommandState(id)
	assert.Assert(t, errors.Is(err, sql.ErrNoRows), "err = %v", err)
	_, err = os.Stat(dir)
	assert.Assert(t, errors.Is(err, fs.ErrNotExist), "command dir: %v", err)
	runtimeDir, err := cfg.MonitorRuntimeDir(id)
	assert.NilError(t, err)
	_, err = os.Stat(runtimeDir)
	assert.Assert(t, errors.Is(err, fs.ErrNotExist), "runtime dir: %v", err)
}

func cleanupErr(_ Folded, err error) error {
	return err
}

func TestFoldAndCleanupAutoRemovesExitedRun(t *testing.T) {
	st := testStore(t)
	cfg := testConfig(t, t.TempDir())
	const id = "fold-rm"
	dir := insertFoldCommand(t, st, cfg, id, model.EventTypeRunning, true)
	writeExited(t, dir, 4)

	folded, err := FoldAndCleanup(t.Context(), st, cfg, id)
	assert.NilError(t, err)
	assert.Assert(t, folded.Removed)
	assert.Equal(t, folded.State, model.EventTypeExited)
	assert.DeepEqual(t, folded.ExitCode, new(4))

	assertGone(t, st, cfg, id, dir)
	assert.NilError(
		t,
		cleanupErr(FoldAndCleanup(t.Context(), st, cfg, id)),
		"a gone record is no error",
	)
}

func TestFoldAndCleanupWaitsForTheLockOfAnExitingMonitor(t *testing.T) {
	st := testStore(t)
	cfg := testConfig(t, t.TempDir())
	const id = "fold-rm-exiting"
	dir := insertFoldCommand(t, st, cfg, id, model.EventTypeRunning, true)
	writeExited(t, dir, 0)

	// Stands in for the monitor, which writes the run end before it lets go
	// of the lock.
	release, held, err := HoldPIDLock(cfg, id)
	assert.NilError(t, err)
	assert.Assert(t, held)
	go func() {
		time.Sleep(100 * time.Millisecond)
		release()
	}()

	assert.NilError(t, cleanupErr(FoldAndCleanup(t.Context(), st, cfg, id)))
	assertGone(t, st, cfg, id, dir)
}

// A read only tries the PID lock: a monitor that is shutting down holds it for
// seconds, and a listing must not wait for it.
func TestFoldedCommandStateSkipsAutoRemoveWhileLockIsHeld(t *testing.T) {
	st := testStore(t)
	cfg := testConfig(t, t.TempDir())
	const id = "fold-rm-locked"
	dir := insertFoldCommand(t, st, cfg, id, model.EventTypeRunning, true)
	writeExited(t, dir, 0)

	release, held, err := HoldPIDLock(cfg, id)
	assert.NilError(t, err)
	assert.Assert(t, held)

	start := time.Now()
	state, _, _, err := FoldedCommandState(t.Context(), st, cfg, id)
	assert.NilError(t, err)
	assert.Equal(t, state, model.EventTypeExited)
	assert.Assert(t, time.Since(start) < 500*time.Millisecond, "took %s", time.Since(start))

	// The first fold advanced the row already; the next one still removes.
	release()
	_, _, _, err = FoldedCommandState(t.Context(), st, cfg, id)
	assert.Assert(t, errors.Is(err, cmdstore.ErrCommandNotFound), "err = %v", err)
	assertGone(t, st, cfg, id, dir)
}

// The read whose fold removes the command hands back the exited state it read
// before the removal. A later read finds no record and nothing to hand back.
func TestFoldedCommandStateReportsTheRemoval(t *testing.T) {
	st := testStore(t)
	cfg := testConfig(t, t.TempDir())
	const id = "fold-rm-read"
	dir := insertFoldCommand(t, st, cfg, id, model.EventTypeRunning, true)
	writeExited(t, dir, 3)

	_, _, _, err := FoldedCommandState(t.Context(), st, cfg, id)
	assert.Assert(t, errors.Is(err, cmdstore.ErrCommandNotFound), "err = %v", err)
	removed, ok := errors.AsType[*RemovedError](err)
	assert.Assert(t, ok)
	assert.Assert(t, removed.Final != nil)
	assert.Equal(t, removed.Final.State, model.EventTypeExited)
	assert.DeepEqual(t, removed.Final.ExitCode, new(3))
	assert.Equal(t, removed.Final.Detail.FinishedAt, "2026-12-10T09:00:01Z")
	assertGone(t, st, cfg, id, dir)

	_, _, _, err = FoldedCommandState(t.Context(), st, cfg, id)
	removed, ok = errors.AsType[*RemovedError](err)
	assert.Assert(t, ok, "err = %v", err)
	assert.Assert(t, removed.Final == nil)
}

// A config row without a state row is a create that died half way, not a
// removed command.
func TestFoldedCommandStateMissingStateRowIsNoRemoval(t *testing.T) {
	st := testStore(t)
	cfg := testConfig(t, t.TempDir())
	const id = "fold-half-created"
	assert.NilError(t, st.InsertCommandConfig(id, "", &model.CommandConfig{
		Argv:            []string{"/bin/true"},
		Dir:             "/tmp",
		Env:             testEnv(),
		RestartPolicy:   model.RestartPolicyNo,
		ScrollbackBytes: config.DefaultScrollbackBytes,
		LogDriver:       model.DefaultLogDriver,
	}))

	_, _, _, err := FoldedCommandState(t.Context(), st, cfg, id)
	assert.Assert(t, errors.Is(err, sql.ErrNoRows), "err = %v", err)
	assert.Assert(t, !errors.Is(err, cmdstore.ErrCommandNotFound), "err = %v", err)
}

// A monitor whose own shutdown cut the run short records it as exited without
// a finish time. The monitor never saw the command end, and the command stays.
func TestFoldAndCleanupKeepsARunTheMonitorCutShort(t *testing.T) {
	st := testStore(t)
	cfg := testConfig(t, t.TempDir())
	const id = "fold-rm-cut"
	dir := insertFoldCommand(t, st, cfg, id, model.EventTypeRunning, true)
	code := -1
	assert.NilError(t, monstate.WriteState(dir, monstate.State{
		State:    model.EventTypeExited,
		ExitCode: &code,
	}))

	assert.NilError(t, cleanupErr(FoldAndCleanup(t.Context(), st, cfg, id)))
	state, exitCode, _, err := st.GetCommandState(id)
	assert.NilError(t, err)
	assert.Equal(t, state, model.EventTypeExited)
	assert.Equal(t, *exitCode, -1)
	_, err = os.Stat(dir)
	assert.NilError(t, err)
}

func TestFoldAndCleanupKeepsCommandsTheFilesDoNotEnd(t *testing.T) {
	t.Run("exited row without state file", func(t *testing.T) {
		st := testStore(t)
		cfg := testConfig(t, t.TempDir())
		const id = "fold-row-exited"
		insertFoldCommand(t, st, cfg, id, model.EventTypeExited, true)

		assert.NilError(t, cleanupErr(FoldAndCleanup(t.Context(), st, cfg, id)))
		state, _, _, err := st.GetCommandState(id)
		assert.NilError(t, err)
		assert.Equal(t, state, model.EventTypeExited)
	})

	t.Run("failed run", func(t *testing.T) {
		st := testStore(t)
		cfg := testConfig(t, t.TempDir())
		const id = "fold-failed"
		dir := insertFoldCommand(t, st, cfg, id, model.EventTypeRunning, true)
		assert.NilError(t, monstate.WriteState(dir, monstate.State{State: model.EventTypeFailed}))

		assert.NilError(t, cleanupErr(FoldAndCleanup(t.Context(), st, cfg, id)))
		state, _, _, err := st.GetCommandState(id)
		assert.NilError(t, err)
		assert.Equal(t, state, model.EventTypeFailed)
	})

	t.Run("without auto-remove", func(t *testing.T) {
		st := testStore(t)
		cfg := testConfig(t, t.TempDir())
		const id = "fold-keep"
		dir := insertFoldCommand(t, st, cfg, id, model.EventTypeRunning, false)
		writeExited(t, dir, 0)

		assert.NilError(t, cleanupErr(FoldAndCleanup(t.Context(), st, cfg, id)))
		state, _, _, err := st.GetCommandState(id)
		assert.NilError(t, err)
		assert.Equal(t, state, model.EventTypeExited)
	})
}

func TestFoldedCommandStateKeepsRowOnUndecodableStateFile(t *testing.T) {
	st := testStore(t)
	cfg := testConfig(t, t.TempDir())
	const id = "fold-corrupt"
	dir := insertFoldCommand(t, st, cfg, id, model.EventTypeRunning, false)
	assert.NilError(t, os.WriteFile(
		filepath.Join(dir, monstate.StateFileName), []byte("{"), 0o600))

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))
	ctx := contextkey.WithSlogLogger(t.Context(), logger)

	state, _, _, err := FoldedCommandState(ctx, st, cfg, id)
	assert.NilError(t, err)
	assert.Equal(t, state, model.EventTypeRunning)
	assert.Assert(t, strings.Contains(logBuf.String(), "fold monitor state files failed"))
}

// The monitor writes the end of its run to the state files before it releases
// its PID lock. A row that still says running when the probe finds the lock
// free takes the files' end, not the monitor's death.
func TestCleanStaleEntryFoldsAfterProbe(t *testing.T) {
	st := testStore(t)
	cfg := testConfig(t, t.TempDir())
	const id = "stale-folds"
	dir := insertFoldCommand(t, st, cfg, id, model.EventTypeRunning, false)
	writeExited(t, dir, 5)

	assert.NilError(t, cleanStaleEntry(t.Context(), st, cfg, id, model.EventTypeRunning))

	state, exitCode, stateJSON, err := st.GetCommandState(id)
	assert.NilError(t, err)
	assert.Equal(t, state, model.EventTypeExited)
	assert.Assert(t, exitCode != nil)
	assert.Equal(t, *exitCode, 5)
	assert.Assert(t, !DiedUnexpectedly(stateJSON))
	history, err := st.GetExitHistory(id)
	assert.NilError(t, err)
	assert.Equal(t, len(history), 1)
}

func TestMarkMonitorDiedWritesExistingStateFile(t *testing.T) {
	st := testStore(t)
	cfg := testConfig(t, t.TempDir())
	const id = "stale-file"
	dir := insertFoldCommand(t, st, cfg, id, model.EventTypeStarting, false)
	assert.NilError(t, monstate.WriteState(dir, monstate.State{
		State:  model.EventTypeRunning,
		Detail: model.CommandState{MonitorPID: 99999999},
	}))

	assert.NilError(t, CleanStaleEntries(t.Context(), st, cfg))

	file, err := monstate.ReadState(dir)
	assert.NilError(t, err)
	assert.Equal(t, file.State, model.EventTypeFailed)
	assert.Assert(t, DiedUnexpectedly(&file.Detail))

	// A later fold must not bring the running state back.
	state, _, stateJSON, err := FoldedCommandState(t.Context(), st, cfg, id)
	assert.NilError(t, err)
	assert.Equal(t, state, model.EventTypeFailed)
	assert.Assert(t, DiedUnexpectedly(stateJSON))
}

// A monitor that died between appending an exit line and replacing state.json
// leaves the line behind a state file the store already holds. Marking the
// monitor dead records the line.
func TestMarkMonitorDiedRecordsAnExitLineTheStateFileDoesNotShow(t *testing.T) {
	st := testStore(t)
	cfg := testConfig(t, t.TempDir())
	const id = "stale-orphan-exit"
	dir := insertFoldCommand(t, st, cfg, id, model.EventTypeCreated, false)
	assert.NilError(t, monstate.WriteState(dir, monstate.State{
		State:  model.EventTypeRunning,
		Detail: model.CommandState{MonitorPID: 99999999},
	}))
	state, _, _, err := FoldedCommandState(t.Context(), st, cfg, id)
	assert.NilError(t, err)
	assert.Equal(t, state, model.EventTypeRunning)

	assert.NilError(t, monstate.AppendExit(dir, monstate.NewExit(time.Now(), 3)))
	// The row equals state.json, so this fold leaves the line alone.
	_, _, _, err = FoldedCommandState(t.Context(), st, cfg, id)
	assert.NilError(t, err)
	history, err := st.GetExitHistory(id)
	assert.NilError(t, err)
	assert.Equal(t, len(history), 0)

	marked, err := MarkMonitorDied(t.Context(), st, cfg, id)
	assert.NilError(t, err)
	assert.Assert(t, marked)

	history, err = st.GetExitHistory(id)
	assert.NilError(t, err)
	assert.Equal(t, len(history), 1)
	assert.Equal(t, history[0].ExitCode, 3)
	state, _, stateJSON, err := st.GetCommandState(id)
	assert.NilError(t, err)
	assert.Equal(t, state, model.EventTypeFailed)
	assert.Assert(t, DiedUnexpectedly(stateJSON))
}

func TestMarkMonitorDiedGivesNoStateFileToACommandWithout(t *testing.T) {
	st := testStore(t)
	cfg := testConfig(t, t.TempDir())
	const id = "stale-nofile"
	dir := insertFoldCommand(t, st, cfg, id, model.EventTypeRunning, false)

	assert.NilError(t, CleanStaleEntries(t.Context(), st, cfg))

	state, _, _, err := st.GetCommandState(id)
	assert.NilError(t, err)
	assert.Equal(t, state, model.EventTypeFailed)
	_, err = os.Stat(filepath.Join(dir, monstate.StateFileName))
	assert.Assert(t, errors.Is(err, fs.ErrNotExist), "state file: %v", err)
}

func TestCleanStaleEntriesAutoRemovesFoldedExit(t *testing.T) {
	st := testStore(t)
	cfg := testConfig(t, t.TempDir())
	const id = "stale-rm"
	dir := insertFoldCommand(t, st, cfg, id, model.EventTypeRunning, true)
	writeExited(t, dir, 0)

	assert.NilError(t, CleanStaleEntries(t.Context(), st, cfg))

	assertGone(t, st, cfg, id, dir)
}

// Taking the PID lock creates the PID file. A record removed before the lock
// was taken leaves no runtime dir behind.
func TestPIDLockHoldersDropTheRuntimeDirOfAGoneRecord(t *testing.T) {
	t.Run("stale cleanup", func(t *testing.T) {
		st := testStore(t)
		cfg := testConfig(t, t.TempDir())
		const id = "gone-stale"

		assert.NilError(t, cleanStaleEntry(t.Context(), st, cfg, id, model.EventTypeRunning))

		runtimeDir, err := cfg.MonitorRuntimeDir(id)
		assert.NilError(t, err)
		_, err = os.Stat(runtimeDir)
		assert.Assert(t, errors.Is(err, fs.ErrNotExist), "runtime dir: %v", err)
	})

	t.Run("auto-remove", func(t *testing.T) {
		st := testStore(t)
		cfg := testConfig(t, t.TempDir())
		const id = "gone-rm"
		dir := insertFoldCommand(t, st, cfg, id, model.EventTypeRunning, true)
		writeExited(t, dir, 0)
		_, _, configJSON, err := st.GetCommandConfig(id)
		assert.NilError(t, err)
		// Another cleaner removes everything between this one's config read and
		// its lock.
		assert.NilError(t, removeCommand(t.Context(), st, cfg, id, configJSON))

		_, err = autoRemoveExited(t.Context(), st, cfg, id, configJSON, 0)
		assert.NilError(t, err)

		assertGone(t, st, cfg, id, dir)
	})
}
