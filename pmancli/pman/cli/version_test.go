package cli

import (
	"runtime/debug"
	"strings"
	"testing"

	"gotest.tools/v3/assert"

	"github.com/ngicks/pman/pmancli/internal/versioninfo"
)

func TestVersion(t *testing.T) {
	t.Run("every field", func(t *testing.T) {
		var b strings.Builder
		err := Version(&b, versioninfo.Info{
			Version:    "v0.1.0",
			LibVersion: "v0.2.0",
			Commit:     "abc",
			CommitTime: "2026-01-02T03:04:05Z",
			Modified:   true,
			GoVersion:  "go1.27.4",
			BuildSettings: []debug.BuildSetting{
				{Key: "-compiler", Value: "gc"},
				{Key: "CGO_CFLAGS", Value: ""},
				{Key: "CGO_ENABLED", Value: "1"},
				{Key: "DefaultGODEBUG", Value: "x=1"},
			},
		})
		assert.NilError(t, err)
		assert.Equal(t, b.String(), `version:        v0.1.0
lib version:    v0.2.0
commit:         abc (modified)
commit time:    2026-01-02T03:04:05Z
go version:     go1.27.4
-compiler:      gc
CGO_CFLAGS:
CGO_ENABLED:    1
DefaultGODEBUG: x=1
`)
	})

	t.Run("no build info", func(t *testing.T) {
		var b strings.Builder
		err := Version(&b, versioninfo.Info{Version: "v0.1.0", LibVersion: "v0.2.0"})
		assert.NilError(t, err)
		assert.Equal(t, b.String(), `version:     v0.1.0
lib version: v0.2.0
`)
	})
}
