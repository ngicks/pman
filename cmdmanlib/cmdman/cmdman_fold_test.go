package cmdman

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"gotest.tools/v3/assert"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman/pmonctl"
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

	assert.NilError(t, svc.FoldAndCleanup(t.Context(), id))
	out, err := svc.Inspect(t.Context(), id)
	assert.NilError(t, err)
	assert.Equal(t, out.State, model.EventTypeExited)

	release()
	assert.NilError(t, svc.FoldAndCleanup(t.Context(), id))
	_, err = svc.Inspect(t.Context(), id)
	assert.Assert(t, err != nil, "the command is removed")
	assert.NilError(t, svc.FoldAndCleanup(t.Context(), id), "a removed command is no error")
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
