package cmdman

import (
	"errors"
	"fmt"
	"testing"

	"gotest.tools/v3/assert"

	"github.com/ngicks/cmdman/common/pmonclient"
)

func TestMonitorVersionSkew(t *testing.T) {
	const protocol = 1
	answer := func(lib string) pmonclient.VersionInfo {
		return pmonclient.VersionInfo{
			LibraryVersion:  lib,
			BinaryVersion:   "v0.0.1",
			ProtocolVersion: protocol,
		}
	}
	otherProtocol := answer("v0.1.3")
	otherProtocol.ProtocolVersion = protocol + 1
	cases := map[string]struct {
		lib      string
		resp     pmonclient.VersionInfo
		err      error
		warn     bool
		checkErr bool
	}{
		"same":               {lib: "v0.1.3-devel", resp: answer("v0.1.3-devel")},
		"newer monitor":      {lib: "v0.1.3-devel", resp: answer("v0.2.0")},
		"older monitor":      {lib: "v0.1.3", resp: answer("v0.1.2"), warn: true},
		"devel before final": {lib: "v0.1.3", resp: answer("v0.1.3-devel"), warn: true},
		"unparsable monitor": {lib: "v0.1.3", resp: answer("devel"), warn: true},
		"unparsable caller":  {lib: "devel", resp: answer("v0.1.3"), checkErr: true},
		"other protocol":     {lib: "v0.1.3", resp: otherProtocol, warn: true},
		"other protocol, unparsable caller": {
			lib: "devel", resp: otherProtocol, warn: true,
		},
		"unimplemented": {
			lib:  "v0.1.3",
			err:  fmt.Errorf("%w: x", pmonclient.ErrUnimplemented),
			warn: true,
		},
		"monitor unavailable": {
			lib:      "v0.1.3",
			err:      fmt.Errorf("%w: x", pmonclient.ErrMonitorUnavailable),
			checkErr: true,
		},
		"no socket": {lib: "v0.1.3", err: errors.New("no socket path"), checkErr: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			skew, warn, checkErr := monitorVersionSkew(tc.lib, protocol, tc.resp, tc.err)
			assert.Equal(t, warn, tc.warn)
			assert.Equal(t, checkErr != nil, tc.checkErr, "checkErr = %v", checkErr)
			assert.Equal(t, skew.LibraryVersion, tc.lib)
			assert.Equal(t, skew.Unreported, errors.Is(tc.err, pmonclient.ErrUnimplemented))
		})
	}
}

func TestVersionSkewString(t *testing.T) {
	older := VersionSkew{
		CommandId:             "abc",
		LibraryVersion:        "v0.1.3",
		MonitorLibraryVersion: "v0.1.2",
		MonitorBinaryVersion:  "v0.1.2",
	}
	assert.Equal(t, older.String(),
		"the monitor of abc (pmon v0.1.2) links common v0.1.2,"+
			" older than this cmdman's common v0.1.3; update pmon")

	protocol := VersionSkew{
		CommandId:              "abc",
		LibraryVersion:         "v0.1.3",
		MonitorLibraryVersion:  "v0.1.3",
		MonitorBinaryVersion:   "v0.1.3",
		ProtocolVersion:        2,
		MonitorProtocolVersion: 1,
	}
	assert.Equal(t, protocol.String(),
		"the monitor of abc (pmon v0.1.3) speaks protocol version 1, this cmdman speaks 2;"+
			" use pmon and cmdman from the same release")

	unreported := VersionSkew{CommandId: "abc", LibraryVersion: "v0.1.3", Unreported: true}
	assert.Equal(t, unreported.String(),
		"the monitor of abc does not report its version; pmon is likely older"+
			" than this cmdman (common v0.1.3)")
}
