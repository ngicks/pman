package monitor

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"capnproto.org/go/capnp/v3"
	"capnproto.org/go/capnp/v3/rpc"
	"github.com/creack/pty"
	"gotest.tools/v3/assert"

	"github.com/ngicks/cmdman/common/attachframe"
	"github.com/ngicks/cmdman/common/logdriver"
	"github.com/ngicks/cmdman/common/model"
	"github.com/ngicks/cmdman/common/wire"
)

// serveTestMonitor serves m on fresh sockets, filling in what a bare Monitor
// literal leaves out, and returns a client of its control socket.
func serveTestMonitor(t *testing.T, m *Monitor) *Client {
	t.Helper()
	if m.Logger == nil {
		m.Logger = slog.New(slog.DiscardHandler)
	}
	if m.cfg == nil {
		m.cfg = &model.CommandConfig{}
	}
	if m.runtimeState == nil {
		m.runtimeState = newCommandRuntimeState()
	}
	if m.ring == nil {
		m.ring = newRingBuffer(4096)
	}
	if m.terminalState == nil {
		m.terminalState = newTerminalPaneState()
	}
	if m.outputBridge == nil {
		m.outputBridge = newBroadcaster[logdriver.LogLine]()
	}
	if m.stateChangeBridge == nil {
		m.stateChangeBridge = newBroadcaster[monitorStateChange]()
	}
	if m.attachHub == nil {
		m.attachHub = newAttachHub()
	}
	m.serving = newServeState()

	dir := t.TempDir()
	m.sockPath = filepath.Join(dir, "pmon.sock")
	m.attachSockPath = filepath.Join(dir, "attach")
	assert.NilError(t, m.listen())
	m.startServing()
	t.Cleanup(func() {
		m.closeOutput()
		m.stateChangeBridge.Close()
		m.stopServing()
		_ = m.Close()
	})

	client, err := Dial(t.Context(), m.sockPath)
	assert.NilError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func dialTestAttach(t *testing.T, m *Monitor) *AttachStream {
	t.Helper()
	a, err := DialAttach(t.Context(), m.attachSockPath)
	assert.NilError(t, err)
	t.Cleanup(func() { _ = a.Close() })
	return a
}

// feedOutput hands data to m as one chunk of command output.
func feedOutput(m *Monitor, data string) {
	m.logCommandOutput(0, logdriver.StreamStdout, []byte(data))
}

// readAttachUntil reads a until the received output contains want.
func readAttachUntil(t *testing.T, a *AttachStream, want string) string {
	t.Helper()
	var got bytes.Buffer
	for !strings.Contains(got.String(), want) {
		_, p, err := a.Read()
		assert.NilError(t, err, "got so far: %q", got.String())
		got.Write(p)
	}
	return got.String()
}

func TestAttachTwoClientsBothReceiveOutput(t *testing.T) {
	m := &Monitor{}
	serveTestMonitor(t, m)
	feedOutput(m, "before\n")

	first := dialTestAttach(t, m)
	second := dialTestAttach(t, m)
	// The replay proves both are registered before the live output.
	readAttachUntil(t, first, "before\n")
	readAttachUntil(t, second, "before\n")

	feedOutput(m, "live\n")
	readAttachUntil(t, first, "live\n")
	readAttachUntil(t, second, "live\n")

	m.closeOutput()
	for _, a := range []*AttachStream{first, second} {
		_, _, err := a.Read()
		assert.Assert(t, errors.Is(err, io.EOF), "err = %v", err)
	}
}

func TestAttachDropsSlowClientAndKeepsFastOne(t *testing.T) {
	m := &Monitor{}
	serveTestMonitor(t, m)

	slow := dialTestAttach(t, m)
	fast := dialTestAttach(t, m)
	// Both get the (empty) replay before any output exists; a marker makes
	// sure both are registered.
	feedOutput(m, "start\n")
	readAttachUntil(t, slow, "start\n")
	readAttachUntil(t, fast, "start\n")

	var received atomic.Int64
	fastDone := make(chan error, 1)
	go func() {
		for {
			_, p, err := fast.Read()
			if err != nil {
				fastDone <- err
				return
			}
			received.Add(int64(len(p)))
		}
	}()

	chunk := strings.Repeat("x", outputReadSize)
	total := 0
	for total < attachClientQueueBytes*3 {
		feedOutput(m, chunk)
		total += len(chunk)
		// Pace the feed by the fast client so only the slow one falls behind.
		waitUntil(t, 10*time.Second, func() bool {
			return int(received.Load()) > total-attachClientQueueBytes/4
		}, "the fast client fell behind")
	}
	m.closeOutput()

	err := <-fastDone
	assert.Assert(t, errors.Is(err, io.EOF), "fast client: %v", err)
	assert.Equal(t, int(received.Load()), total)

	for {
		_, _, err := slow.Read()
		if err != nil {
			assert.Assert(t, errors.Is(err, ErrAttachCut), "slow client: %v", err)
			break
		}
	}
}

func TestAttachStdinFrames(t *testing.T) {
	r, w, err := os.Pipe()
	assert.NilError(t, err)
	defer r.Close()
	defer w.Close()

	m := &Monitor{stdin: w}
	serveTestMonitor(t, m)
	a := dialTestAttach(t, m)

	assert.NilError(t, a.WriteStdin([]byte("typed")))
	buf := make([]byte, 5)
	_, err = io.ReadFull(r, buf)
	assert.NilError(t, err)
	assert.Equal(t, string(buf), "typed")

	// The end of the client's stdin ends its stream and leaves the command's
	// stdin open.
	assert.NilError(t, a.CloseStdin())
	for {
		_, _, err := a.Read()
		if err != nil {
			assert.Assert(t, errors.Is(err, io.EOF), "err = %v", err)
			break
		}
	}
	m.procMu.Lock()
	stdin := m.stdin
	m.procMu.Unlock()
	_, err = stdin.Write([]byte("x"))
	assert.NilError(t, err)
}

func TestAttachClientCloseFrameEndsConnection(t *testing.T) {
	m := &Monitor{}
	serveTestMonitor(t, m)
	a := dialTestAttach(t, m)

	a.writeMu.Lock()
	err := attachframe.WriteEnd(a.conn, attachframe.StreamOne)
	a.writeMu.Unlock()
	assert.NilError(t, err)
	for {
		_, _, err := a.Read()
		if err != nil {
			assert.Assert(t, errors.Is(err, ErrAttachCut), "err = %v", err)
			break
		}
	}
}

func TestSubscribeLogsBackpressureDoesNotBlockOtherCalls(t *testing.T) {
	m := &Monitor{}
	subscriber := serveTestMonitor(t, m)

	sub, err := subscriber.SubscribeLogs(t.Context())
	assert.NilError(t, err)
	defer sub.Close()
	ev, err := sub.Recv()
	assert.NilError(t, err)
	assert.Assert(t, ev.Offset != nil)

	// The subscriber reads nothing from here on, so the monitor's flow limit
	// fills and its handler blocks.
	line := strings.Repeat("y", 1023) + "\n"
	for range 4 * streamFlowLimit / len(line) {
		feedOutput(m, line)
		time.Sleep(10 * time.Microsecond)
	}

	other, err := Dial(t.Context(), m.sockPath)
	assert.NilError(t, err)
	defer other.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	_, err = other.Version(ctx)
	assert.NilError(t, err)
	_, err = other.Status(ctx)
	assert.NilError(t, err)
	// The same connection stays usable too: the stream runs off the call queue.
	_, err = subscriber.Status(ctx)
	assert.NilError(t, err)
}

func TestSubscribeLogsEndsWhenSubscriberGoesAway(t *testing.T) {
	m := &Monitor{}
	client := serveTestMonitor(t, m)

	sub, err := client.SubscribeLogs(t.Context())
	assert.NilError(t, err)
	_, err = sub.Recv()
	assert.NilError(t, err)
	assert.Equal(t, subscriberCount(m.outputBridge), 1)

	// No output flows: only the closed connection can end the handler.
	_ = sub.Close()
	_ = client.Close()
	waitUntil(t, 5*time.Second, func() bool {
		return subscriberCount(m.outputBridge) == 0
	}, "the handler outlived its subscriber")
}

func TestSubscribeLogsDeliversLinesAndEnds(t *testing.T) {
	m := &Monitor{}
	client := serveTestMonitor(t, m)

	sub, err := client.SubscribeLogs(t.Context())
	assert.NilError(t, err)
	defer sub.Close()
	ev, err := sub.Recv()
	assert.NilError(t, err)
	assert.Assert(t, ev.Offset != nil)

	m.logCommandOutput(0, logdriver.StreamStderr, []byte("one\ntw"))
	ev, err = sub.Recv()
	assert.NilError(t, err)
	assert.Equal(t, string(ev.Line.Line), "one\n")
	assert.Equal(t, ev.Line.Stream, logdriver.StreamStderr)
	assert.Assert(t, !ev.Line.Time.IsZero())
	ev, err = sub.Recv()
	assert.NilError(t, err)
	assert.Equal(t, string(ev.Line.Line), "tw")
	assert.Assert(t, ev.Line.Partial)

	m.closeOutput()
	_, err = sub.Recv()
	assert.Assert(t, errors.Is(err, io.EOF), "err = %v", err)
}

func subscriberCount[T any](b *broadcaster[T]) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subscribers)
}

func TestPtySize(t *testing.T) {
	t.Run("no pty", func(t *testing.T) {
		client := serveTestMonitor(t, &Monitor{})
		_, _, ok, err := client.PtySize(t.Context())
		assert.NilError(t, err)
		assert.Assert(t, !ok)
	})
	t.Run("pty", func(t *testing.T) {
		ptmx, tty, err := pty.Open()
		assert.NilError(t, err)
		defer ptmx.Close()
		defer tty.Close()

		client := serveTestMonitor(t, &Monitor{ptmx: ptmx})
		assert.NilError(t, client.Resize(t.Context(), 33, 101))
		rows, cols, ok, err := client.PtySize(t.Context())
		assert.NilError(t, err)
		assert.Assert(t, ok)
		assert.Equal(t, rows, uint16(33))
		assert.Equal(t, cols, uint16(101))
	})
}

func TestReportedStatusRoundTrip(t *testing.T) {
	m := &Monitor{}
	client := serveTestMonitor(t, m)

	assert.NilError(t, client.SetReportedStatus(t.Context(), "waiting", "input"))
	status, detail, err := client.GetReportedStatus(t.Context())
	assert.NilError(t, err)
	assert.Equal(t, status, "waiting")
	assert.Equal(t, detail, "input")

	st, err := client.Status(t.Context())
	assert.NilError(t, err)
	assert.Equal(t, st.Runtime.ReportedStatus, "waiting")

	err = client.SetReportedStatus(t.Context(), "", "")
	var remote *RemoteError
	assert.Assert(t, errors.As(err, &remote), "err = %v", err)
	assert.Equal(t, remote.Message, "unknown status unspecified")

	assert.NilError(t, client.DeleteReportedStatus(t.Context()))
	status, _, err = client.GetReportedStatus(t.Context())
	assert.NilError(t, err)
	assert.Equal(t, status, "")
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
		go func() {
			conn, err := lis.Accept()
			if err != nil {
				return
			}
			srv := &stallingStatusServer{
				monitor: &Monitor{},
				entered: entered,
			}
			rc := rpc.NewConn(rpc.NewStreamTransport(conn), &rpc.Options{
				BootstrapClient: capnp.Client(wire.Monitor_ServerToClient(srv)),
			})
			<-entered
			// The monitor process dies: its end of the socket closes without
			// a word on the protocol.
			_ = conn.Close()
			<-rc.Done()
		}()

		client, err := Dial(t.Context(), sockPath)
		assert.NilError(t, err)
		defer client.Close()
		_, err = client.Status(t.Context())
		assert.Assert(t, errors.Is(err, ErrMonitorUnavailable), "err = %v", err)
	})

	t.Run("unimplemented", func(t *testing.T) {
		client := serveTestMonitor(t, &Monitor{})
		ans, release := capnp.Client(client.mon).SendCall(t.Context(), capnp.Send{
			Method: capnp.Method{
				InterfaceID:   wire.Monitor_TypeID,
				MethodID:      999,
				InterfaceName: "pmon.capnp:Monitor",
				MethodName:    "fromTheFuture",
			},
		})
		defer release()
		_, err := ans.Struct()
		assert.Assert(t, errors.Is(mapError(err), ErrUnimplemented), "err = %v", err)
	})
}

type stallingStatusServer struct {
	monitorServer
	entered chan struct{}
}

func (s *stallingStatusServer) Status(ctx context.Context, _ wire.Monitor_status) error {
	close(s.entered)
	<-ctx.Done()
	return ctx.Err()
}

func TestRuntimeStateStreamCapsText(t *testing.T) {
	m := &Monitor{}
	client := serveTestMonitor(t, m)

	err := client.SetReportedStatus(t.Context(), "working", strings.Repeat("d", streamFlowLimit))
	var remote *RemoteError
	assert.Assert(t, errors.As(err, &remote), "err = %v", err)

	watch, err := client.WatchRuntimeState(t.Context())
	assert.NilError(t, err)
	defer watch.Close()
	_, err = watch.Recv()
	assert.NilError(t, err)

	// A title larger than the flow limit would fail the stream, or worse.
	m.runtimeState.latchTitle(strings.Repeat("t", 2*streamFlowLimit))
	got, err := watch.Recv()
	assert.NilError(t, err)
	assert.Equal(t, len(got.Title), maxStreamedText)
}

// A client that keeps a control connection open without a stream does not hold
// the monitor once its command is over.
func TestMonitorExitIgnoresIdleConnection(t *testing.T) {
	dir := t.TempDir()
	appCfg := testConfig(t, dir)
	st := stateFiles{appCfg}

	id := "idle-conn"
	commandDir, err := appCfg.CommandDir(id)
	assert.NilError(t, err)
	trigger := filepath.Join(dir, "trigger")
	cfg := &model.CommandConfig{
		Argv: []string{
			"/bin/sh", "-c", "until [ -e '" + trigger + "' ]; do sleep 0.05; done",
		},
		Dir:             dir,
		Env:             testEnv(),
		RestartPolicy:   model.RestartPolicyNo,
		ScrollbackBytes: 4096,
		LogDriver:       model.DefaultLogDriver,
		CommandDir:      commandDir,
	}
	assert.NilError(t, model.WriteCommandConfig(cfg.CommandDir, cfg))

	done := make(chan error, 1)
	go func() {
		done <- RunMonitor(t.Context(), id, appCfg, slog.New(slog.DiscardHandler))
	}()
	waitUntil(t, 10*time.Second, func() bool {
		state, _, _, err := st.GetCommandState(id)
		return err == nil && state == model.EventTypeRunning
	}, "monitor never reached running")

	sockPath, err := appCfg.PmonSocketPath(id)
	assert.NilError(t, err)
	client, err := Dial(t.Context(), sockPath)
	assert.NilError(t, err)
	defer client.Close()
	_, err = client.Version(t.Context())
	assert.NilError(t, err)

	assert.NilError(t, os.WriteFile(trigger, nil, 0o600))
	select {
	case err := <-done:
		assert.NilError(t, err)
	case <-time.After(shutdownGrace - time.Second):
		t.Fatal("the monitor waited for an idle connection")
	}
}
