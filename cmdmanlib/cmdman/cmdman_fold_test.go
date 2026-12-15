package cmdman

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gotest.tools/v3/assert"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman/pmonctl"
	"github.com/ngicks/cmdman/cmdmanlib/cmdman/store"
	"github.com/ngicks/cmdman/common/model"
	"github.com/ngicks/cmdman/common/monstate"
)

// writeExitedRun writes the state files a monitor leaves for a run that exited
// with code into commandDir.
func writeExitedRun(t *testing.T, commandDir string, code int) {
	t.Helper()
	assert.NilError(t, monstate.AppendExit(commandDir, monstate.Exit{
		Timestamp: "2026-12-10T09:00:01.000000000Z", ExitCode: code,
	}))
	assert.NilError(t, monstate.WriteState(commandDir, monstate.State{
		State:    model.EventTypeExited,
		ExitCode: &code,
		Detail:   model.CommandState{FinishedAt: "2026-12-10T09:00:01Z"},
	}))
}

func createForFold(t *testing.T, svc *Service, req CreateRequest) (id, commandDir string) {
	t.Helper()
	res, err := svc.Create(t.Context(), req)
	assert.NilError(t, err)
	commandDir, err = svc.Config().CommandDir(res.ID)
	assert.NilError(t, err)
	return res.ID, commandDir
}

func TestListFoldsMonitorFiles(t *testing.T) {
	svc := NewService(testConfig(t, t.TempDir()))
	defer svc.Close()
	id, dir := createForFold(t, svc, CreateRequest{Name: "folded", Argv: []string{"true"}})
	writeExitedRun(t, dir, 2)

	entries, err := svc.List(t.Context(), ListRequest{AllStates: true})

	assert.NilError(t, err)
	assert.Equal(t, len(entries), 1)
	assert.Equal(t, entries[0].ID, id)
	assert.Equal(t, entries[0].State, model.EventTypeExited)
	assert.Assert(t, entries[0].ExitCode != nil)
	assert.Equal(t, *entries[0].ExitCode, 2)
}

func TestInspectFoldsMonitorFiles(t *testing.T) {
	svc := NewService(testConfig(t, t.TempDir()))
	defer svc.Close()
	id, dir := createForFold(t, svc, CreateRequest{Name: "folded", Argv: []string{"true"}})
	writeExitedRun(t, dir, 3)

	out, err := svc.Inspect(t.Context(), id)

	assert.NilError(t, err)
	assert.Equal(t, out.State, model.EventTypeExited)
	assert.Assert(t, out.ExitCode != nil)
	assert.Equal(t, *out.ExitCode, 3)
	assert.Equal(t, len(out.ExitHistory), 1)
	assert.Equal(t, out.ExitHistory[0].ExitCode, 3)
}

func TestListAutoRemovesFoldedExit(t *testing.T) {
	svc := NewService(testConfig(t, t.TempDir()))
	defer svc.Close()
	_, dir := createForFold(t, svc, CreateRequest{
		Name: "once", Argv: []string{"true"}, AutoRemove: true,
	})
	writeExitedRun(t, dir, 0)

	entries, err := svc.List(t.Context(), ListRequest{AllStates: true})

	assert.NilError(t, err)
	assert.Equal(t, len(entries), 0)
	_, err = os.Stat(dir)
	assert.Assert(t, errors.Is(err, fs.ErrNotExist), "command dir: %v", err)
}

// Reads leave a command whose monitor still holds the PID lock be, without
// waiting. The cleanup waits for the lock and removes the command.
func TestFoldAndCleanupWaitsForTheMonitorsLock(t *testing.T) {
	svc := NewService(testConfig(t, t.TempDir()))
	defer svc.Close()
	id, dir := createForFold(t, svc, CreateRequest{
		Name: "once", Argv: []string{"true"}, AutoRemove: true,
	})
	writeExitedRun(t, dir, 0)
	release, held, err := pmonctl.HoldPIDLock(svc.Config(), id)
	assert.NilError(t, err)
	assert.Assert(t, held)

	out, err := svc.Inspect(t.Context(), id)
	assert.NilError(t, err)
	assert.Equal(t, out.State, model.EventTypeExited)

	go func() {
		time.Sleep(100 * time.Millisecond)
		release()
	}()
	assert.NilError(t, svc.FoldAndCleanup(t.Context(), id))
	_, err = svc.Inspect(t.Context(), id)
	assert.Assert(t, errors.Is(err, store.ErrCommandNotFound), "err = %v", err)
	assert.NilError(t, svc.FoldAndCleanup(t.Context(), id), "a removed command is no error")
}

// A command the fold behind a read removes reads as unknown, with the error a
// lookup of an unknown name gives.
func TestInspectOfAnAutoRemovedCommandIsNotFound(t *testing.T) {
	svc := NewService(testConfig(t, t.TempDir()))
	defer svc.Close()
	_, dir := createForFold(t, svc, CreateRequest{
		Name: "once", Argv: []string{"true"}, AutoRemove: true,
	})
	writeExitedRun(t, dir, 0)

	_, err := svc.Inspect(t.Context(), "once")

	assert.Assert(t, errors.Is(err, store.ErrCommandNotFound), "err = %v", err)
	_, unknownErr := svc.Inspect(t.Context(), "once")
	assert.Equal(t, err.Error(), unknownErr.Error())
}

func TestWaitReportsTheExitCodeOfAnAutoRemovedRun(t *testing.T) {
	svc := NewService(testConfig(t, t.TempDir()))
	defer svc.Close()
	id, dir := createForFold(t, svc, CreateRequest{
		Name: "once", Argv: []string{"true"}, AutoRemove: true,
	})
	writeExitedRun(t, dir, 5)

	results, err := svc.Wait(t.Context(), WaitRequest{Targets: []string{id}})

	assert.NilError(t, err)
	assert.Equal(t, len(results), 1)
	assert.NilError(t, results[0].Err)
	assert.DeepEqual(t, results[0].ExitCode, new(5))
	_, err = os.Stat(dir)
	assert.Assert(t, errors.Is(err, fs.ErrNotExist), "command dir: %v", err)
}

// The fold behind the replace's read of the old command removes an exited
// auto-remove command. The replace then is a plain create.
func TestCreateReplaceOfAnExitedAutoRemoveCommand(t *testing.T) {
	for _, tc := range []struct {
		name  string
		hooks []model.LifecycleHook
	}{
		{name: "no hooks"},
		{name: "hooks", hooks: []model.LifecycleHook{{Name: "note",
			Events: map[model.LifecycleEvent]model.LifecycleExec{
				model.LifecycleStartPost: {Args: []string{"true"}},
			}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := NewService(testConfig(t, t.TempDir()))
			defer svc.Close()
			_, oldDir := createForFold(t, svc, CreateRequest{
				Name: "once", Argv: []string{"true"}, AutoRemove: true,
				LifecycleHooks: tc.hooks,
			})
			writeExitedRun(t, oldDir, 0)

			newID, _ := createForFold(t, svc, CreateRequest{
				Name: "once", Argv: []string{"true"}, Replace: true, LifecycleHooks: tc.hooks,
			})

			out, err := svc.Inspect(t.Context(), "once")
			assert.NilError(t, err)
			assert.Equal(t, out.ID, newID)
			assert.Equal(t, out.State, model.EventTypeCreated)
			_, err = os.Stat(oldDir)
			assert.Assert(t, errors.Is(err, fs.ErrNotExist), "old command dir: %v", err)
		})
	}
}

func TestCreateReplaceLeavesNoStateFilesBehind(t *testing.T) {
	svc := NewService(testConfig(t, t.TempDir()))
	defer svc.Close()
	_, oldDir := createForFold(t, svc, CreateRequest{Name: "web", Argv: []string{"true"}})
	writeExitedRun(t, oldDir, 1)

	newID, newDir := createForFold(t, svc, CreateRequest{
		Name: "web", Argv: []string{"true"}, Replace: true,
	})

	_, err := os.Stat(oldDir)
	assert.Assert(t, errors.Is(err, fs.ErrNotExist), "old command dir: %v", err)
	_, err = os.Stat(filepath.Join(newDir, monstate.StateFileName))
	assert.Assert(t, errors.Is(err, fs.ErrNotExist), "new state file: %v", err)
	out, err := svc.Inspect(t.Context(), newID)
	assert.NilError(t, err)
	assert.Equal(t, out.State, model.EventTypeCreated)
	assert.Equal(t, len(out.ExitHistory), 0)
}

func TestRemoveDropsStateFiles(t *testing.T) {
	svc := NewService(testConfig(t, t.TempDir()))
	defer svc.Close()
	id, dir := createForFold(t, svc, CreateRequest{Name: "web", Argv: []string{"true"}})
	writeExitedRun(t, dir, 0)

	results, err := svc.Remove(t.Context(), RemoveRequest{Targets: []string{id}})

	assert.NilError(t, err)
	assert.NilError(t, results[0].Err)
	_, err = os.Stat(dir)
	assert.Assert(t, errors.Is(err, fs.ErrNotExist), "command dir: %v", err)
}
