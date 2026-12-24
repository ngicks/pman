package config_test

import (
	"strings"
	"testing"

	"gotest.tools/v3/assert"

	"github.com/ngicks/pman/common/config"
)

func TestConfigSocketPaths(t *testing.T) {
	methods := map[string]func(config.Config, string) (string, error){
		"pmon.sock": config.Config.PmonSocketPath,
		"attach":    config.Config.AttachSocketPath,
	}
	for name, call := range methods {
		t.Run(name, func(t *testing.T) {
			got, err := call(config.Config{RuntimeDir: "/run/pman"}, "abc")
			assert.NilError(t, err)
			assert.Equal(t, got, "/run/pman/cmd/abc/"+name)

			_, err = call(config.Config{}, "abc")
			assert.ErrorContains(t, err, "runtime dir is empty")

			_, err = call(config.Config{RuntimeDir: "/run/pman"}, "")
			assert.ErrorContains(t, err, "command id is empty")

			// sun_path holds 104 bytes with its terminator on the BSDs, less than
			// on Linux. The longest uid and a generated id have to fit.
			got, err = call(config.Config{
				RuntimeDir:     "/run/user/4294967295/pman",
				TransientStore: true,
			}, strings.Repeat("a", 32))
			assert.NilError(t, err)
			assert.Assert(t, len(got) < 104, "%d bytes: %s", len(got), got)
		})
	}
}
