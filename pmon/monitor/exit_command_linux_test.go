package monitor

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"gotest.tools/v3/assert"

	"github.com/ngicks/cmdman/common/pmoncmd"
)

// The exit command outlives the monitor: spawnExitCommand returns without
// waiting, and the command leads a session of its own without the daemon
// marker in its environment.
func TestSpawnExitCommandDetaches(t *testing.T) {
	t.Setenv(pmoncmd.EnvDaemon, "1")
	out := filepath.Join(t.TempDir(), "out")
	script := `sleep 0.3; ` +
		`echo "$$ $(cut -d' ' -f6 /proc/$$/stat) ${` + pmoncmd.EnvDaemon + `:-unset}" > ` +
		out + `.tmp && mv ` + out + `.tmp ` + out

	start := time.Now()
	assert.NilError(t, spawnExitCommand(t.Context(), []string{"/bin/sh", "-c", script}))
	assert.Assert(t, time.Since(start) < 250*time.Millisecond, "spawnExitCommand waited")

	var got []byte
	waitUntil(t, 10*time.Second, func() bool {
		var err error
		got, err = os.ReadFile(out)
		return err == nil
	}, "the exit command never ran")
	fields := strings.Fields(string(got))
	assert.Equal(t, len(fields), 3, "output %q", got)
	pid, err := strconv.Atoi(fields[0])
	assert.NilError(t, err)
	sid, err := strconv.Atoi(fields[1])
	assert.NilError(t, err)
	assert.Equal(t, sid, pid, "the exit command does not lead its own session")
	assert.Equal(t, fields[2], "unset")
}

func TestSpawnExitCommandReportsAMissingExecutable(t *testing.T) {
	err := spawnExitCommand(t.Context(), []string{filepath.Join(t.TempDir(), "missing")})
	assert.ErrorContains(t, err, "missing")
}
