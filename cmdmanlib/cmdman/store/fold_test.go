package store

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"golang.org/x/sync/errgroup"
	"gotest.tools/v3/assert"

	"github.com/ngicks/cmdman/common/config"
	"github.com/ngicks/cmdman/common/model"
	"github.com/ngicks/cmdman/common/monstate"
)

func insertFoldTestCommand(t *testing.T, st *Store, id string, state model.EventType) {
	t.Helper()
	cfg := &model.CommandConfig{
		Argv:            []string{"/bin/true"},
		Dir:             "/tmp",
		Env:             testEnv(),
		RestartPolicy:   model.RestartPolicyNo,
		ScrollbackBytes: config.DefaultScrollbackBytes,
		LogDriver:       model.DefaultLogDriver,
	}
	assert.NilError(t, st.InsertCommandConfig(id, "", cfg))
	assert.NilError(t, st.InsertCommandState(id, state, &model.CommandState{}))
}

func insertExitRow(t *testing.T, st *Store, id, ts string, code int) {
	t.Helper()
	_, err := st.DB().Exec(
		`INSERT INTO CommandExitCode (ID, Timestamp, ExitCode) VALUES (?, ?, ?)`, id, ts, code)
	assert.NilError(t, err)
}

func appendExits(t *testing.T, dir string, exits ...monstate.Exit) {
	t.Helper()
	for _, e := range exits {
		assert.NilError(t, monstate.AppendExit(dir, e))
	}
}

func exitedState(code int) monstate.State {
	return monstate.State{
		State:    model.EventTypeExited,
		ExitCode: &code,
		Detail: model.CommandState{
			MonitorPID: 4242,
			SocketPath: "/run/x/pmon.sock",
			StartedAt:  "2026-12-10T09:00:00Z",
			FinishedAt: "2026-12-10T09:00:01Z",
		},
	}
}

func TestFoldMonitorFilesChangesRowsOnce(t *testing.T) {
	st := testStore(t)
	dir := t.TempDir()
	const id = "fold-once"
	insertFoldTestCommand(t, st, id, model.EventTypeRunning)
	file := exitedState(3)
	assert.NilError(t, monstate.WriteState(dir, file))
	appendExits(t, dir, monstate.Exit{Timestamp: "2026-12-10T09:00:01.000000001Z", ExitCode: 3})

	res, err := st.FoldMonitorFiles(t.Context(), id, dir)
	assert.NilError(t, err)
	assert.DeepEqual(t, res, FoldResult{State: model.EventTypeExited, Advanced: true})

	state, exitCode, stateJSON, err := st.GetCommandState(id)
	assert.NilError(t, err)
	assert.Equal(t, state, model.EventTypeExited)
	assert.Assert(t, exitCode != nil)
	assert.Equal(t, *exitCode, 3)
	assert.DeepEqual(t, *stateJSON, file.Detail)
	history, err := st.GetExitHistory(id)
	assert.NilError(t, err)
	assert.DeepEqual(t, history, []ExitRecord{
		{Timestamp: "2026-12-10T09:00:01.000000001Z", ExitCode: 3},
	})

	res, err = st.FoldMonitorFiles(t.Context(), id, dir)
	assert.NilError(t, err)
	assert.DeepEqual(t, res, FoldResult{State: model.EventTypeExited})
	history, err = st.GetExitHistory(id)
	assert.NilError(t, err)
	assert.Equal(t, len(history), 1)
}

func TestFoldMonitorFilesNullExitCode(t *testing.T) {
	st := testStore(t)
	dir := t.TempDir()
	const id = "fold-null"
	insertFoldTestCommand(t, st, id, model.EventTypeExited)
	code := 1
	assert.NilError(t, st.UpdateCommandState(id, model.EventTypeExited, &code, nil))
	assert.NilError(t, monstate.WriteState(dir, monstate.State{State: model.EventTypeRunning}))

	res, err := st.FoldMonitorFiles(t.Context(), id, dir)
	assert.NilError(t, err)
	assert.Assert(t, res.Advanced)

	state, exitCode, _, err := st.GetCommandState(id)
	assert.NilError(t, err)
	assert.Equal(t, state, model.EventTypeRunning)
	assert.Assert(t, exitCode == nil)
}

func TestFoldMonitorFilesExitAfterStoredSecondPrecisionRows(t *testing.T) {
	st := testStore(t)
	dir := t.TempDir()
	const id = "fold-mixed"
	insertFoldTestCommand(t, st, id, model.EventTypeExited)
	// As text, "…:00Z" sorts after "…:00.5…Z", though it is the earlier time.
	insertExitRow(t, st, id, "2026-12-10T08:00:00Z", 1)
	insertExitRow(t, st, id, "2026-12-10T09:00:00Z", 2)
	assert.NilError(t, monstate.WriteState(dir, exitedState(4)))
	appendExits(t, dir,
		monstate.Exit{Timestamp: "2026-12-10T08:59:59.900000000Z", ExitCode: 9},
		monstate.Exit{Timestamp: "2026-12-10T09:00:00.000000000Z", ExitCode: 9},
		monstate.Exit{Timestamp: "2026-12-10T09:00:00.500000000Z", ExitCode: 4},
	)

	res, err := st.FoldMonitorFiles(t.Context(), id, dir)
	assert.NilError(t, err)
	assert.Assert(t, res.Advanced)

	history, err := st.GetExitHistory(id)
	assert.NilError(t, err)
	assert.Equal(t, len(history), 3)
	assert.Assert(t, slices.Contains(history, ExitRecord{
		Timestamp: "2026-12-10T09:00:00.500000000Z", ExitCode: 4,
	}))
}

func TestFoldMonitorFilesSameSecondNanosecondLines(t *testing.T) {
	st := testStore(t)
	dir := t.TempDir()
	const id = "fold-nanos"
	insertFoldTestCommand(t, st, id, model.EventTypeRunning)
	assert.NilError(t, monstate.WriteState(dir, exitedState(0)))
	appendExits(t, dir,
		monstate.Exit{Timestamp: "2026-12-10T09:00:00.100000000Z", ExitCode: 1},
		monstate.Exit{Timestamp: "2026-12-10T09:00:00.200000000Z", ExitCode: 2},
	)
	_, err := st.FoldMonitorFiles(t.Context(), id, dir)
	assert.NilError(t, err)

	// The monitor replaces state.json after each exit line, as it does for the
	// run end of a restart.
	appendExits(t, dir, monstate.Exit{Timestamp: "2026-12-10T09:00:00.200000001Z", ExitCode: 0})
	next := exitedState(0)
	next.Detail.RestartCount = 1
	assert.NilError(t, monstate.WriteState(dir, next))
	res, err := st.FoldMonitorFiles(t.Context(), id, dir)
	assert.NilError(t, err)
	assert.Assert(t, res.Advanced)

	history, err := st.GetExitHistory(id)
	assert.NilError(t, err)
	assert.DeepEqual(t, history, []ExitRecord{
		{Timestamp: "2026-12-10T09:00:00.100000000Z", ExitCode: 1},
		{Timestamp: "2026-12-10T09:00:00.200000000Z", ExitCode: 2},
		{Timestamp: "2026-12-10T09:00:00.200000001Z", ExitCode: 0},
	})
}

func TestFoldMonitorFilesWithoutStateFileChangesNothing(t *testing.T) {
	st := testStore(t)
	dir := t.TempDir()
	const id = "fold-nostate"
	insertFoldTestCommand(t, st, id, model.EventTypeCreated)
	appendExits(t, dir, monstate.Exit{Timestamp: "2026-12-10T09:00:00.100000000Z", ExitCode: 1})

	res, err := st.FoldMonitorFiles(t.Context(), id, dir)
	assert.NilError(t, err)
	assert.DeepEqual(t, res, FoldResult{State: model.EventTypeCreated})

	history, err := st.GetExitHistory(id)
	assert.NilError(t, err)
	assert.Equal(t, len(history), 0)
}

// A monitor that dies between appending the exit line and replacing state.json
// leaves a line the state does not reflect yet.
// The monitor appends an exit line before it replaces state.json. A line whose
// state.json never followed, from a monitor that died between the two writes,
// waits for the next change of state.json: writing the "monitor died" state is
// that change.
func TestFoldMonitorFilesExitLineAheadOfState(t *testing.T) {
	st := testStore(t)
	dir := t.TempDir()
	const id = "fold-ahead"
	insertFoldTestCommand(t, st, id, model.EventTypeStarting)
	running := monstate.State{State: model.EventTypeRunning}
	assert.NilError(t, monstate.WriteState(dir, running))
	_, err := st.FoldMonitorFiles(t.Context(), id, dir)
	assert.NilError(t, err)

	appendExits(t, dir, monstate.Exit{Timestamp: "2026-12-10T09:00:00.100000000Z", ExitCode: 7})
	res, err := st.FoldMonitorFiles(t.Context(), id, dir)
	assert.NilError(t, err)
	assert.DeepEqual(t, res, FoldResult{State: model.EventTypeRunning})
	history, err := st.GetExitHistory(id)
	assert.NilError(t, err)
	assert.Equal(t, len(history), 0)

	assert.NilError(t, monstate.WriteState(dir, monstate.State{
		State:  model.EventTypeFailed,
		Detail: model.CommandState{Error: "monitor died unexpectedly"},
	}))
	res, err = st.FoldMonitorFiles(t.Context(), id, dir)
	assert.NilError(t, err)
	assert.DeepEqual(t, res, FoldResult{State: model.EventTypeFailed, Advanced: true})
	history, err = st.GetExitHistory(id)
	assert.NilError(t, err)
	assert.DeepEqual(t, history, []ExitRecord{
		{Timestamp: "2026-12-10T09:00:00.100000000Z", ExitCode: 7},
	})
}

// A fold that finds the row equal to state.json reads neither exits.jsonl nor
// the exit history. An exits.jsonl that cannot be read shows which folds read
// it.
func TestFoldMonitorFilesSkipsExitsWhileRowMatchesStateFile(t *testing.T) {
	st := testStore(t)
	dir := t.TempDir()
	const id = "fold-skip"
	insertFoldTestCommand(t, st, id, model.EventTypeRunning)
	file := exitedState(0)
	assert.NilError(t, monstate.WriteState(dir, file))
	_, err := st.FoldMonitorFiles(t.Context(), id, dir)
	assert.NilError(t, err)

	assert.NilError(t, os.Mkdir(filepath.Join(dir, monstate.ExitsFileName), 0o700))
	res, err := st.FoldMonitorFiles(t.Context(), id, dir)
	assert.NilError(t, err)
	assert.DeepEqual(t, res, FoldResult{State: model.EventTypeExited})

	// A state.json that differs in its detail alone is a change.
	file.Detail.RestartCount = 1
	assert.NilError(t, monstate.WriteState(dir, file))
	_, err = st.FoldMonitorFiles(t.Context(), id, dir)
	assert.Assert(t, err != nil, "the fold of a changed state file did not read exits.jsonl")

	// So is an exit code alone.
	assert.NilError(t, os.Remove(filepath.Join(dir, monstate.ExitsFileName)))
	_, err = st.FoldMonitorFiles(t.Context(), id, dir)
	assert.NilError(t, err)
	assert.NilError(t, os.Mkdir(filepath.Join(dir, monstate.ExitsFileName), 0o700))
	code := 1
	file.ExitCode = &code
	assert.NilError(t, monstate.WriteState(dir, file))
	_, err = st.FoldMonitorFiles(t.Context(), id, dir)
	assert.Assert(t, err != nil, "the fold of a changed exit code did not read exits.jsonl")
}

func TestFoldMonitorFilesTornFiles(t *testing.T) {
	t.Run("torn exit line", func(t *testing.T) {
		st := testStore(t)
		dir := t.TempDir()
		const id = "fold-torn-exits"
		insertFoldTestCommand(t, st, id, model.EventTypeRunning)
		assert.NilError(t, monstate.WriteState(dir, exitedState(0)))
		appendExits(t, dir, monstate.Exit{Timestamp: "2026-12-10T09:00:00.100000000Z"})
		f, err := os.OpenFile(
			filepath.Join(dir, monstate.ExitsFileName), os.O_WRONLY|os.O_APPEND, 0o600)
		assert.NilError(t, err)
		_, err = f.WriteString(`{"timestamp":"2026-12-10T09:00:0`)
		assert.NilError(t, err)
		assert.NilError(t, f.Close())

		res, err := st.FoldMonitorFiles(t.Context(), id, dir)
		assert.NilError(t, err)
		assert.DeepEqual(t, res, FoldResult{State: model.EventTypeExited, Advanced: true})
		history, err := st.GetExitHistory(id)
		assert.NilError(t, err)
		assert.Equal(t, len(history), 1)
	})

	t.Run("undecodable state file", func(t *testing.T) {
		st := testStore(t)
		dir := t.TempDir()
		const id = "fold-torn-state"
		insertFoldTestCommand(t, st, id, model.EventTypeRunning)
		assert.NilError(t, os.WriteFile(
			filepath.Join(dir, monstate.StateFileName), []byte(`{"version":1,"sta`), 0o600))

		_, err := st.FoldMonitorFiles(t.Context(), id, dir)
		assert.Assert(t, err != nil)

		state, _, _, err := st.GetCommandState(id)
		assert.NilError(t, err)
		assert.Equal(t, state, model.EventTypeRunning)
	})
}

func TestFoldMonitorFilesMissingRecord(t *testing.T) {
	st := testStore(t)

	_, err := st.FoldMonitorFiles(t.Context(), "gone", t.TempDir())
	assert.Assert(t, errors.Is(err, sql.ErrNoRows), "err = %v", err)

	dir := t.TempDir()
	assert.NilError(t, monstate.WriteState(dir, exitedState(0)))
	_, err = st.FoldMonitorFiles(t.Context(), "gone", dir)
	assert.Assert(t, errors.Is(err, sql.ErrNoRows), "err = %v", err)
}

func TestFoldMonitorFilesConcurrentFolds(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	dir := t.TempDir()
	const id = "fold-concurrent"
	first, err := OpenStore(t.Context(), dbPath, true)
	assert.NilError(t, err)
	t.Cleanup(func() { first.Close() })
	insertFoldTestCommand(t, first, id, model.EventTypeRunning)
	assert.NilError(t, monstate.WriteState(dir, exitedState(0)))
	appendExits(t, dir,
		monstate.Exit{Timestamp: "2026-12-10T09:00:00.100000000Z", ExitCode: 1},
		monstate.Exit{Timestamp: "2026-12-10T09:00:00.200000000Z", ExitCode: 0},
	)

	var g errgroup.Group
	for range 8 {
		st, err := OpenStore(t.Context(), dbPath, true)
		assert.NilError(t, err)
		t.Cleanup(func() { st.Close() })
		g.Go(func() error {
			for range 5 {
				if _, err := st.FoldMonitorFiles(t.Context(), id, dir); err != nil {
					return err
				}
			}
			return nil
		})
	}
	assert.NilError(t, g.Wait())

	history, err := first.GetExitHistory(id)
	assert.NilError(t, err)
	assert.Equal(t, len(history), 2)
}
