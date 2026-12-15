package pmonctl

import (
	"os"
	"testing"

	"gotest.tools/v3/assert"

	"github.com/ngicks/cmdman/common/config"
)

func testEnv() []string {
	return append([]string(nil), os.Environ()...)
}

// testConfig is the built-in default configuration with every path rooted at
// dir.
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
