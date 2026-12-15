package cmdman

import (
	"errors"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gotest.tools/v3/assert"

	cmdmanv1pb "github.com/ngicks/cmdman/cmdmanlib/api/gen/proto/go/cmdman/v1"
)

func TestMonitorVersionSkew(t *testing.T) {
	answer := func(lib string) *cmdmanv1pb.VersionResponse {
		return &cmdmanv1pb.VersionResponse{LibraryVersion: lib, BinaryVersion: "v0.0.1"}
	}
	cases := map[string]struct {
		lib      string
		resp     *cmdmanv1pb.VersionResponse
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
		"unimplemented": {
			lib:  "v0.1.3",
			err:  status.Error(codes.Unimplemented, "x"),
			warn: true,
		},
		"monitor unavailable": {
			lib:      "v0.1.3",
			err:      status.Error(codes.Unavailable, "x"),
			checkErr: true,
		},
		"no socket": {lib: "v0.1.3", err: errors.New("no socket path"), checkErr: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			skew, warn, checkErr := monitorVersionSkew(tc.lib, tc.resp, tc.err)
			assert.Equal(t, warn, tc.warn)
			assert.Equal(t, checkErr != nil, tc.checkErr, "checkErr = %v", checkErr)
			assert.Equal(t, skew.LibraryVersion, tc.lib)
			assert.Equal(t, skew.Unreported, status.Code(tc.err) == codes.Unimplemented)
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
		"the monitor of abc (pmon v0.1.2) links cmdmanlib v0.1.2,"+
			" older than this cmdman's cmdmanlib v0.1.3; update pmon")

	unreported := VersionSkew{CommandId: "abc", LibraryVersion: "v0.1.3", Unreported: true}
	assert.Equal(t, unreported.String(),
		"the monitor of abc does not report its version; pmon is likely older"+
			" than this cmdman (cmdmanlib v0.1.3)")
}
