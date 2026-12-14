package cmdman

import (
	"strings"
	"testing"
	"time"

	"gotest.tools/v3/assert"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman/pmonctl"
	"github.com/ngicks/cmdman/common/config"
	"github.com/ngicks/cmdman/common/model"
)

// A start of a command whose run ended waits for the previous monitor to let
// go of the PID lock: a monitor spawned while it is held exits at once.
func TestStartableWaitsForThePreviousMonitor(t *testing.T) {
	appCfg := testConfig(t, t.TempDir())
	st := openStopTestStore(t, appCfg)
	svc := NewService(appCfg)
	defer svc.Close()
	const id = "test-start-after-stop"
	assert.NilError(t, st.InsertCommandConfig(id, "", startTestConfig(t, appCfg, id)))
	assert.NilError(t, st.InsertCommandState(id, model.EventTypeExited, &model.CommandState{}))

	release, held, err := pmonctl.HoldPIDLock(appCfg, id)
	assert.NilError(t, err)
	assert.Assert(t, held)
	const hold = 200 * time.Millisecond
	go func() {
		time.Sleep(hold)
		release()
	}()

	start := time.Now()
	_, _, _, err = svc.startable(t.Context(), st, id)
	assert.NilError(t, err)
	assert.Assert(t, time.Since(start) >= hold, "took %s", time.Since(start))
}

// A running command holds its monitor's PID lock. Its start fails at once,
// without waiting for the lock.
func TestStartableRefusesARunningCommandAtOnce(t *testing.T) {
	appCfg := testConfig(t, t.TempDir())
	st := openStopTestStore(t, appCfg)
	svc := NewService(appCfg)
	defer svc.Close()
	const id = "test-start-running"
	assert.NilError(t, st.InsertCommandConfig(id, "", startTestConfig(t, appCfg, id)))
	assert.NilError(t, st.InsertCommandState(id, model.EventTypeRunning, &model.CommandState{}))

	release, held, err := pmonctl.HoldPIDLock(appCfg, id)
	assert.NilError(t, err)
	assert.Assert(t, held)
	defer release()

	start := time.Now()
	_, _, _, err = svc.startable(t.Context(), st, id)
	assert.Assert(
		t,
		err != nil && strings.Contains(err.Error(), `state "running"`),
		"err = %v",
		err,
	)
	assert.Assert(t, time.Since(start) < time.Second, "took %s", time.Since(start))
}

func startTestConfig(t *testing.T, appCfg CmdmanConfig, id string) *model.CommandConfig {
	t.Helper()
	dir, err := appCfg.CommandDir(id)
	assert.NilError(t, err)
	return &model.CommandConfig{
		CommandDir:      dir,
		Argv:            []string{"/bin/true"},
		Env:             []string{"PATH=/usr/bin:/bin"},
		Dir:             "/tmp",
		RestartPolicy:   model.RestartPolicyNo,
		LogDriver:       model.DefaultLogDriver,
		ScrollbackBytes: config.DefaultScrollbackBytes,
	}
}
