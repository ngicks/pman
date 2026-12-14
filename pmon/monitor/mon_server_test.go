package monitor

import (
	"testing"

	"gotest.tools/v3/assert"

	"github.com/ngicks/cmdman/common"
	"github.com/ngicks/cmdman/common/wire"
)

func TestMonitorServerVersion(t *testing.T) {
	m := &Monitor{}
	WithBinaryVersion("v9.9.9")(m)

	resp, err := serveTestMonitor(t, m).Version(t.Context())
	assert.NilError(t, err)
	assert.Equal(t, resp.LibraryVersion, common.Version())
	assert.Equal(t, resp.BinaryVersion, "v9.9.9")
	assert.Equal(t, resp.ProtocolVersion, wire.ProtocolVersion)
}
