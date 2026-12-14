package cmdman

import (
	"context"
	"net"
	"path/filepath"
	"sync"
	"testing"

	"capnproto.org/go/capnp/v3"
	"capnproto.org/go/capnp/v3/rpc"
	"gotest.tools/v3/assert"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman/monitor"
	"github.com/ngicks/cmdman/common/wire"
)

// unimplementedMonitor answers every call as unimplemented. A fake monitor
// embeds it and overrides the calls it serves.
type unimplementedMonitor struct{}

func unimplemented(method string) error {
	return capnp.Unimplemented("fake monitor: " + method + " not implemented")
}

func (unimplementedMonitor) Version(context.Context, wire.Monitor_version) error {
	return unimplemented("version")
}

func (unimplementedMonitor) Status(context.Context, wire.Monitor_status) error {
	return unimplemented("status")
}

func (unimplementedMonitor) Stop(context.Context, wire.Monitor_stop) error {
	return unimplemented("stop")
}

func (unimplementedMonitor) Signal(context.Context, wire.Monitor_signal) error {
	return unimplemented("signal")
}

func (unimplementedMonitor) WriteStdin(context.Context, wire.Monitor_writeStdin) error {
	return unimplemented("writeStdin")
}

func (unimplementedMonitor) Resize(context.Context, wire.Monitor_resize) error {
	return unimplemented("resize")
}

func (unimplementedMonitor) CaptureScreen(context.Context, wire.Monitor_captureScreen) error {
	return unimplemented("captureScreen")
}

func (unimplementedMonitor) SetReportedStatus(
	context.Context,
	wire.Monitor_setReportedStatus,
) error {
	return unimplemented("setReportedStatus")
}

func (unimplementedMonitor) GetReportedStatus(
	context.Context,
	wire.Monitor_getReportedStatus,
) error {
	return unimplemented("getReportedStatus")
}

func (unimplementedMonitor) DeleteReportedStatus(
	context.Context,
	wire.Monitor_deleteReportedStatus,
) error {
	return unimplemented("deleteReportedStatus")
}

func (unimplementedMonitor) SubscribeLogs(context.Context, wire.Monitor_subscribeLogs) error {
	return unimplemented("subscribeLogs")
}

func (unimplementedMonitor) WatchRuntimeState(
	context.Context,
	wire.Monitor_watchRuntimeState,
) error {
	return unimplemented("watchRuntimeState")
}

func (unimplementedMonitor) PtySize(context.Context, wire.Monitor_ptySize) error {
	return unimplemented("ptySize")
}

// serveFakeMonitor serves srv on a Unix socket under the test's temp dir and
// returns its path. Every connection gets its own server object, as with the
// real monitor, so calls on different connections run at once.
func serveFakeMonitor(t *testing.T, srv wire.Monitor_Server) string {
	t.Helper()
	sockPath := filepath.Join(t.TempDir(), "pmon.sock")
	lis, err := net.Listen("unix", sockPath)
	assert.NilError(t, err)

	var (
		mu    sync.Mutex
		conns []*rpc.Conn
	)
	t.Cleanup(func() {
		_ = lis.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, rc := range conns {
			_ = rc.Close()
		}
	})

	go func() {
		for {
			conn, err := lis.Accept()
			if err != nil {
				return
			}
			rc := rpc.NewConn(rpc.NewStreamTransport(conn), &rpc.Options{
				BootstrapClient: capnp.Client(wire.Monitor_ServerToClient(srv)),
			})
			mu.Lock()
			conns = append(conns, rc)
			mu.Unlock()
		}
	}()
	return sockPath
}

// writeStatus fills the results of a status call.
func writeStatus(call wire.Monitor_status, state string, rs monitor.RuntimeState) error {
	res, err := call.AllocResults()
	if err != nil {
		return err
	}
	if err := res.SetState(state); err != nil {
		return err
	}
	w, err := res.NewRuntime()
	if err != nil {
		return err
	}
	if err := w.SetTitle(rs.Title); err != nil {
		return err
	}
	if err := w.SetDetail(rs.Detail); err != nil {
		return err
	}
	if err := w.SetCwd(rs.Cwd); err != nil {
		return err
	}
	w.SetBellUnread(rs.BellUnread)
	switch rs.ReportedStatus {
	case ReportedStatusWorking:
		w.SetStatus(wire.ReportedStatus_working)
	case ReportedStatusWaiting:
		w.SetStatus(wire.ReportedStatus_waiting)
	case ReportedStatusDone:
		w.SetStatus(wire.ReportedStatus_done)
	}
	return nil
}
