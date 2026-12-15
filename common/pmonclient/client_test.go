package pmonclient

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"testing"

	"capnproto.org/go/capnp/v3"
	"capnproto.org/go/capnp/v3/rpc"
	"gotest.tools/v3/assert"

	"github.com/ngicks/cmdman/common/wire"
)

// stallingStatusServer answers status by waiting until the call is cancelled.
// The embedded nil interface stands in for every other method, which these
// tests never call.
type stallingStatusServer struct {
	wire.Monitor_Server
	entered chan struct{}
}

func (s *stallingStatusServer) Status(ctx context.Context, _ wire.Monitor_status) error {
	close(s.entered)
	<-ctx.Done()
	return ctx.Err()
}

// serveOne serves srv on the first connection lis accepts and returns the
// accepted connection and its rpc conn on the channel.
func serveOne(lis net.Listener, srv wire.Monitor_Server) <-chan servedConn {
	served := make(chan servedConn, 1)
	go func() {
		conn, err := lis.Accept()
		if err != nil {
			close(served)
			return
		}
		rc := rpc.NewConn(rpc.NewStreamTransport(conn), &rpc.Options{
			BootstrapClient: capnp.Client(wire.Monitor_ServerToClient(srv)),
		})
		served <- servedConn{conn: conn, rc: rc}
	}()
	return served
}

type servedConn struct {
	conn net.Conn
	rc   *rpc.Conn
}

func TestClientErrorMapping(t *testing.T) {
	t.Run("missing socket", func(t *testing.T) {
		_, err := Dial(t.Context(), filepath.Join(t.TempDir(), "pmon.sock"))
		assert.Assert(t, errors.Is(err, ErrMonitorUnavailable), "err = %v", err)
		_, err = DialAttach(t.Context(), filepath.Join(t.TempDir(), "attach"))
		assert.Assert(t, errors.Is(err, ErrMonitorUnavailable), "err = %v", err)
	})

	t.Run("stale socket file", func(t *testing.T) {
		sockPath := filepath.Join(t.TempDir(), "pmon.sock")
		lis, err := net.Listen("unix", sockPath)
		assert.NilError(t, err)
		lis.(*net.UnixListener).SetUnlinkOnClose(false)
		assert.NilError(t, lis.Close())

		_, err = Dial(t.Context(), sockPath)
		assert.Assert(t, errors.Is(err, ErrMonitorUnavailable), "err = %v", err)
	})

	t.Run("server gone mid-call", func(t *testing.T) {
		sockPath := filepath.Join(t.TempDir(), "pmon.sock")
		lis, err := net.Listen("unix", sockPath)
		assert.NilError(t, err)
		defer lis.Close()

		entered := make(chan struct{})
		served := serveOne(lis, &stallingStatusServer{entered: entered})
		go func() {
			s, ok := <-served
			if !ok {
				return
			}
			<-entered
			// The monitor process dies: its end of the socket closes without
			// a word on the protocol.
			_ = s.conn.Close()
			<-s.rc.Done()
		}()

		client, err := Dial(t.Context(), sockPath)
		assert.NilError(t, err)
		defer client.Close()
		_, err = client.Status(t.Context())
		assert.Assert(t, errors.Is(err, ErrMonitorUnavailable), "err = %v", err)
	})

	t.Run("unimplemented", func(t *testing.T) {
		sockPath := filepath.Join(t.TempDir(), "pmon.sock")
		lis, err := net.Listen("unix", sockPath)
		assert.NilError(t, err)
		defer lis.Close()
		served := serveOne(lis, &stallingStatusServer{})

		client, err := Dial(t.Context(), sockPath)
		assert.NilError(t, err)
		defer client.Close()
		ans, release := capnp.Client(client.mon).SendCall(t.Context(), capnp.Send{
			Method: capnp.Method{
				InterfaceID:   wire.Monitor_TypeID,
				MethodID:      999,
				InterfaceName: "pmon.capnp:Monitor",
				MethodName:    "fromTheFuture",
			},
		})
		defer release()
		_, err = ans.Struct()
		assert.Assert(t, errors.Is(mapError(err), ErrUnimplemented), "err = %v", err)

		s := <-served
		_ = s.rc.Close()
	})
}
