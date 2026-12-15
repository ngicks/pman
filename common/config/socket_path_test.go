package config_test

import (
	"testing"

	"gotest.tools/v3/assert"

	"github.com/ngicks/cmdman/common/config"
)

func TestConfigSocketPaths(t *testing.T) {
	methods := map[string]func(config.Config, string) (string, error){
		"pmon.sock": config.Config.PmonSocketPath,
		"attach":    config.Config.AttachSocketPath,
	}
	for name, call := range methods {
		t.Run(name, func(t *testing.T) {
			got, err := call(config.Config{RuntimeDir: "/run/cmdman"}, "abc")
			assert.NilError(t, err)
			assert.Equal(t, got, "/run/cmdman/cmd/abc/"+name)

			_, err = call(config.Config{}, "abc")
			assert.ErrorContains(t, err, "runtime dir is empty")

			_, err = call(config.Config{RuntimeDir: "/run/cmdman"}, "")
			assert.ErrorContains(t, err, "command id is empty")
		})
	}
}
