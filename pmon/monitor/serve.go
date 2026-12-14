package monitor

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"capnproto.org/go/capnp/v3"
	"capnproto.org/go/capnp/v3/rpc"

	"github.com/ngicks/cmdman/common/wire"
)

// shutdownGrace bounds how long the monitor's shutdown waits for the streams
// still running - log subscriptions, runtime-state watches and attach clients -
// to deliver what the run ended with, and for their clients to hang up. A
// subscriber that does not read for that long is cut off.
const shutdownGrace = 5 * time.Second

// serveState tracks what the monitor serves on its sockets, so the shutdown can
// let the streams finish before it closes every connection.
type serveState struct {
	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	closing bool
	// conns maps each connection to whether it carried a stream. The shutdown
	// waits for those to hang up; an idle one is closed at once.
	conns map[io.Closer]bool
	// drained is closed once closing is set and every connection that carried
	// a stream is gone.
	drained     chan struct{}
	drainedOnce sync.Once
	// streams counts the handlers that end on their own once the run's output
	// is over. Additions happen under mu and stop once closing is set, so no
	// Add races the Wait of the shutdown.
	streams sync.WaitGroup
}

func newServeState() *serveState {
	ctx, cancel := context.WithCancel(context.Background())
	return &serveState{
		ctx:     ctx,
		cancel:  cancel,
		conns:   make(map[io.Closer]bool),
		drained: make(chan struct{}),
	}
}

// beginStream registers a stream on conn. It returns false once the shutdown
// began.
func (s *serveState) beginStream(conn io.Closer) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return false
	}
	if _, ok := s.conns[conn]; ok {
		s.conns[conn] = true
	}
	s.streams.Add(1)
	return true
}

func (s *serveState) endStream() { s.streams.Done() }

func (s *serveState) track(c io.Closer) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return false
	}
	s.conns[c] = false
	return true
}

func (s *serveState) untrack(c io.Closer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.conns, c)
	s.checkDrainedLocked()
}

func (s *serveState) checkDrainedLocked() {
	if !s.closing {
		return
	}
	for _, streamed := range s.conns {
		if streamed {
			return
		}
	}
	s.drainedOnce.Do(func() { close(s.drained) })
}

// shutdown waits up to grace for the streams to finish and for the clients of
// the streams to close their connections, then cancels every call still
// running and closes every connection left.
//
// The clients close first because the last message of a stream - the return
// of the call - is still on its way when the handler returns, and closing the
// connection under it would turn a stream that ended into a broken one.
func (s *serveState) shutdown(grace time.Duration) {
	s.mu.Lock()
	s.closing = true
	s.checkDrainedLocked()
	s.mu.Unlock()

	done := make(chan struct{})
	go func() {
		s.streams.Wait()
		close(done)
	}()
	timer := time.NewTimer(grace)
	select {
	case <-done:
		select {
		case <-s.drained:
		case <-timer.C:
		}
	case <-timer.C:
	}
	timer.Stop()

	s.cancel()
	s.mu.Lock()
	for c := range s.conns {
		_ = c.Close()
	}
	s.mu.Unlock()
	<-done
}

// listen opens the control socket and the attach socket.
func (m *Monitor) listen() error {
	lis, err := listenUnixSocket(m.sockPath)
	if err != nil {
		return err
	}
	m.lis = lis
	m.cleanUp = append(m.cleanUp,
		func() error { return os.Remove(m.sockPath) },
		lis.Close,
	)

	attachLis, err := listenUnixSocket(m.attachSockPath)
	if err != nil {
		return err
	}
	m.attachLis = attachLis
	m.cleanUp = append(m.cleanUp,
		func() error { return os.Remove(m.attachSockPath) },
		attachLis.Close,
	)
	return nil
}

func listenUnixSocket(sockPath string) (net.Listener, error) {
	if sockPath == "" {
		return nil, errors.New("socket path is empty")
	}
	if err := os.MkdirAll(filepath.Dir(sockPath), 0o700); err != nil {
		return nil, err
	}
	_ = os.Remove(sockPath)
	return net.Listen("unix", sockPath)
}

// startServing accepts on both sockets until stopServing.
func (m *Monitor) startServing() {
	m.wg.Go(func() { m.acceptLoop(m.lis, m.serveControlConn) })
	m.wg.Go(func() { m.acceptLoop(m.attachLis, m.serveAttach) })
}

// stopServing stops accepting, lets the streams finish within shutdownGrace,
// closes every connection, and joins every goroutine the serving started.
func (m *Monitor) stopServing() {
	_ = m.lis.Close()
	_ = m.attachLis.Close()
	m.serving.shutdown(shutdownGrace)
	m.wg.Wait()
}

func (m *Monitor) acceptLoop(lis net.Listener, serve func(net.Conn)) {
	for {
		conn, err := lis.Accept()
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				m.Logger.Error("accept", slog.String("error", err.Error()))
			}
			return
		}
		if !m.serving.track(conn) {
			_ = conn.Close()
			continue
		}
		m.wg.Go(func() {
			defer m.serving.untrack(conn)
			serve(conn)
		})
	}
}

func (m *Monitor) serveControlConn(conn net.Conn) {
	connDone := make(chan struct{})
	srv := &monitorServer{monitor: m, conn: conn, connDone: connDone}
	rc := rpc.NewConn(rpc.NewStreamTransport(conn), &rpc.Options{
		BootstrapClient: capnp.Client(wire.Monitor_ServerToClient(srv)),
	})
	select {
	case <-rc.Done():
	case <-m.serving.ctx.Done():
		_ = rc.Close()
		<-rc.Done()
	}
	close(connDone)
}

func (m *Monitor) serveAttach(conn net.Conn) {
	if !m.serving.beginStream(conn) {
		_ = conn.Close()
		return
	}
	defer m.serving.endStream()
	m.serveAttachConn(m.serving.ctx, conn)
}
