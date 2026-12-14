package monitor

import (
	"os"
	"testing"
	"time"

	"github.com/ngicks/cmdman/common/config"
	"github.com/ngicks/cmdman/common/model"
	"github.com/ngicks/cmdman/common/monstate"
	"gotest.tools/v3/assert"

	// Register the k8s-file log driver (model.DefaultLogDriver) for tests that
	// run the monitor loop directly via RunMonitor. In the cmdman binary the
	// driver is registered transitively through cmdman; the monitor
	// package's own test binary needs this blank import to make it available.
	_ "github.com/ngicks/cmdman/common/logdriver/k8sfile"
)

// stateFiles reads what the monitors of commands under cfg recorded in their
// state files, in the shape the store reports it.
type stateFiles struct {
	cfg config.Config
}

func (s stateFiles) GetCommandState(
	id string,
) (model.EventType, *int, *model.CommandState, error) {
	dir, err := s.cfg.CommandDir(id)
	if err != nil {
		return "", nil, nil, err
	}
	st, err := monstate.ReadState(dir)
	if err != nil {
		return "", nil, nil, err
	}
	return st.State, st.ExitCode, &st.Detail, nil
}

func (s stateFiles) GetExitHistory(id string) ([]monstate.Exit, error) {
	dir, err := s.cfg.CommandDir(id)
	if err != nil {
		return nil, err
	}
	return monstate.ReadExits(dir, time.Time{})
}

func testEnv() []string {
	return append([]string(nil), os.Environ()...)
}

// testConfig is the built-in default configuration with every path rooted at
// dir, i.e. what config.Load would return for a run whose data and runtime dirs
// point into the test's own directory.
func testConfig(t *testing.T, dir string) config.Config {
	t.Helper()
	cfg, err := config.DefaultConfig()
	assert.NilError(t, err)
	cfg.DataDir = dir
	cfg.RuntimeDir = dir
	cfg.DefaultWorkingDir = dir
	assert.NilError(t, cfg.Validate())
	return cfg
}
