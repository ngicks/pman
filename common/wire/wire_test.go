package wire_test

import (
	"context"
	"net"
	"path/filepath"
	"testing"

	"capnproto.org/go/capnp/v3"
	"capnproto.org/go/capnp/v3/rpc"
	"gotest.tools/v3/assert"

	"github.com/ngicks/cmdman/common/wire"
)

// versionOnly answers version. The embedded nil Monitor_Server stands in for
// the methods this test never calls.
type versionOnly struct {
	wire.Monitor_Server
}

func (versionOnly) Version(_ context.Context, call wire.Monitor_version) error {
	res, err := call.AllocResults()
	if err != nil {
		return err
	}
	res.SetProtocolVersion(wire.ProtocolVersion)
	if err := res.SetBinaryVersion("v0.0.0-bin"); err != nil {
		return err
	}
	return res.SetLibraryVersion("v0.0.0-lib")
}

func TestMonitorVersionOverUnixSocket(t *testing.T) {
	ctx := t.Context()
	sock := filepath.Join(t.TempDir(), "pmon.sock")
	lis, err := net.Listen("unix", sock)
	assert.NilError(t, err)
	t.Cleanup(func() { _ = lis.Close() })

	boot := wire.Monitor_ServerToClient(versionOnly{})
	t.Cleanup(boot.Release)
	served := make(chan error, 1)
	go func() {
		c, err := lis.Accept()
		if err != nil {
			served <- err
			return
		}
		conn := rpc.NewConn(rpc.NewStreamTransport(c), &rpc.Options{
			BootstrapClient: capnp.Client(boot).AddRef(),
		})
		<-conn.Done()
		served <- nil
	}()

	c, err := net.Dial("unix", sock)
	assert.NilError(t, err)
	conn := rpc.NewConn(rpc.NewStreamTransport(c), nil)
	mon := wire.Monitor(conn.Bootstrap(ctx))

	fut, release := mon.Version(ctx, nil)
	res, err := fut.Struct()
	assert.NilError(t, err)
	lib, err := res.LibraryVersion()
	assert.NilError(t, err)
	bin, err := res.BinaryVersion()
	assert.NilError(t, err)
	assert.Equal(t, lib, "v0.0.0-lib")
	assert.Equal(t, bin, "v0.0.0-bin")
	assert.Equal(t, res.ProtocolVersion(), wire.ProtocolVersion)
	release()

	mon.Release()
	assert.NilError(t, conn.Close())
	assert.NilError(t, <-served)
}
