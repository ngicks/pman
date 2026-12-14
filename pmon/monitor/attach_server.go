package monitor

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/ngicks/cmdman/common/attachframe"
	ansi "github.com/ngicks/cmdman/common/third_party/charmbracelet-x-ansi"
)

const (
	// attachClientQueueBytes bounds the output queued for one attach client.
	// A client that falls this far behind is dropped rather than handed a
	// stream with a hole in it: a terminal fed output with bytes missing in
	// the middle shows garbage that no later byte repairs. The bound is large
	// so that a reader that keeps up on average, but is scheduled late now and
	// then, is never dropped.
	attachClientQueueBytes = 16 << 20
	// attachWriteTimeout bounds one write to an attach client. A client whose
	// socket stays full this long is dropped as well, so a stalled viewer
	// never holds the monitor's shutdown.
	attachWriteTimeout = 10 * time.Second
	// attachWriteBufSize batches queued chunks into fewer socket writes.
	attachWriteBufSize = 64 << 10
)

// errAttachDropped reports a client dropped for falling behind.
var errAttachDropped = errors.New("attach client fell behind")

// attachHub fans the raw output of the command out to the attach clients. Its
// send and close run under outputMu, the lock the scrollback snapshot of a new
// client is taken under, so a client sees every byte after its snapshot
// exactly once.
type attachHub struct {
	mu      sync.Mutex
	clients map[*attachClient]struct{}
	closed  bool
}

func newAttachHub() *attachHub {
	return &attachHub{clients: make(map[*attachClient]struct{})}
}

// add registers c. A hub that is already closed ends c at once, so a client
// arriving after the output is over gets its snapshot and the end frame.
func (h *attachHub) add(c *attachClient) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		c.end()
		return
	}
	h.clients[c] = struct{}{}
}

func (h *attachHub) remove(c *attachClient) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.clients, c)
}

// send queues data for every client. It never blocks: a client whose queue
// would overflow is dropped and removed. A nil hub has no clients.
func (h *attachHub) send(data []byte) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	for c := range h.clients {
		if !c.push(data) {
			delete(h.clients, c)
		}
	}
}

// close ends every client after its queue drains, and every client added
// later at once.
func (h *attachHub) close() {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.closed = true
	for c := range h.clients {
		c.end()
		delete(h.clients, c)
	}
}

// attachClient is the output queue of one attach connection.
type attachClient struct {
	mu     sync.Mutex
	queue  [][]byte
	queued int
	// ended means the output is over: write what is queued, then the end frame.
	ended bool
	// finished means the client ended its stdin: write the end frame now.
	finished bool
	// dropped means the client fell behind.
	dropped bool
	wake    chan struct{}
}

func newAttachClient() *attachClient {
	return &attachClient{wake: make(chan struct{}, 1)}
}

func (c *attachClient) signal() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *attachClient) push(data []byte) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.queued+len(data) > attachClientQueueBytes {
		c.dropped = true
		c.queue = nil
		c.queued = 0
		c.signal()
		return false
	}
	c.queue = append(c.queue, data)
	c.queued += len(data)
	c.signal()
	return true
}

func (c *attachClient) end() {
	c.mu.Lock()
	c.ended = true
	c.mu.Unlock()
	c.signal()
}

func (c *attachClient) finish() {
	c.mu.Lock()
	c.finished = true
	c.mu.Unlock()
	c.signal()
}

type attachBatch struct {
	chunks   [][]byte
	end      bool
	finished bool
	dropped  bool
}

// next waits for queued output or a change of state and takes the queue.
func (c *attachClient) next(ctx context.Context) (attachBatch, error) {
	for {
		c.mu.Lock()
		b := attachBatch{
			chunks:   c.queue,
			end:      c.ended,
			finished: c.finished,
			dropped:  c.dropped,
		}
		c.queue = nil
		c.queued = 0
		c.mu.Unlock()
		if len(b.chunks) > 0 || b.end || b.finished || b.dropped {
			return b, nil
		}
		select {
		case <-c.wake:
		case <-ctx.Done():
			return attachBatch{}, ctx.Err()
		}
	}
}

// subscribeAttach registers c with the attach hub and returns the replay a
// new viewer starts from. Both happen under outputMu, and logCommandOutput
// holds it while writing both the ring and the hub, so the replay and the
// first live chunk meet exactly: no gap, no overlap.
func (m *Monitor) subscribeAttach(c *attachClient) (scrollback, terminalState []byte) {
	m.outputMu.Lock()
	defer m.outputMu.Unlock()
	m.attachHub.add(c)
	return m.replayLocked()
}

// replayLocked returns what brings a fresh terminal to the command's current
// screen: the scrollback, then the terminal modes and the latched title and
// working directory. The caller holds outputMu.
func (m *Monitor) replayLocked() (scrollback, terminalState []byte) {
	// For a TTY command, hand over a coherent snapshot of the current screen
	// from the server-side mirror; it reconstructs exactly regardless of ring
	// rotation. Fall back to raw ring bytes when the mirror is absent or a vt
	// hazard disabled it.
	if m.cfg.Tty {
		scrollback = m.screen.snapshot()
	}
	if scrollback == nil {
		scrollback = m.ring.Bytes()
	}
	terminalState = m.terminalState.Replay()
	runtime := m.runtimeState.snapshot()
	if runtime.TitleSet {
		terminalState = append(terminalState, ansi.SetWindowTitle(runtime.Title)...)
	}
	if runtime.CwdSet {
		// The payload goes back out byte for byte. It was sanitized when it
		// was latched, and re-encoding it through a URL type would rewrite
		// what the command actually sent; a payload the terminal cannot
		// parse is the terminal's to ignore, not ours to repair. The
		// terminator is ST rather than BEL: the seed makes this sequence
		// part of every replay, and a viewer that blocks bells must not
		// receive a stray 0x07 from the monitor itself.
		terminalState = append(terminalState, "\x1b]7;"+runtime.Cwd+"\x1b\\"...)
	}
	return scrollback, terminalState
}

// serveAttachConn runs one attach client on conn until the output is over,
// the client goes away, or the client falls behind.
func (m *Monitor) serveAttachConn(ctx context.Context, conn net.Conn) {
	defer conn.Close()

	// Before anything that can fail: an attach clears the bell, and the paired
	// end must run even when the first write fails.
	m.runtimeState.attachBegin()
	defer m.runtimeState.attachEnd()

	client := newAttachClient()
	scrollback, terminalState := m.subscribeAttach(client)
	defer m.attachHub.remove(client)

	// Blocked sequences are removed here rather than at ingest, so the ring
	// buffer, the log file, and the monitor's own capture keep what the command
	// actually wrote. The filter is per client because it carries parse state
	// across chunks; the block set is sampled once, so an attach that outlives
	// a restart keeps the hook config it opened with until it reattaches.
	//
	// The filter starts at ground, and so does the viewer it feeds: a sequence
	// straddling the subscription point had its opening bytes written before
	// this attach existed, so its tail is visible text to the viewer's own
	// terminal with or without a filter in the way.
	filter := newHookFilter(m.hooks.blocks())

	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		// Closing the connection is what ends the reader below once the
		// output side is done.
		defer conn.Close()
		return m.writeAttach(gctx, conn, client, filter, scrollback, terminalState)
	})
	g.Go(func() error {
		err := m.readAttach(gctx, conn, client)
		if err != nil {
			// The client is gone or asked to leave: the writer has nobody to
			// write to.
			_ = conn.Close()
		}
		return err
	})
	if err := g.Wait(); err != nil && !isClosedConnErr(err) {
		m.Logger.DebugContext(ctx, "attach client ended", slog.String("error", err.Error()))
	}
}

func (m *Monitor) writeAttach(
	ctx context.Context,
	conn net.Conn,
	client *attachClient,
	filter *hookFilter,
	scrollback, terminalState []byte,
) error {
	w := bufio.NewWriterSize(&deadlineWriter{conn: conn}, attachWriteBufSize)
	write := func(data []byte) error {
		return attachframe.Write(w, attachframe.StreamZero, filter.filter(data))
	}
	if err := write(scrollback); err != nil {
		return err
	}
	if err := write(terminalState); err != nil {
		return err
	}
	if err := w.Flush(); err != nil {
		return err
	}
	for {
		b, err := client.next(ctx)
		if err != nil {
			return err
		}
		if b.dropped {
			m.Logger.WarnContext(ctx, "dropping attach client",
				slog.String("reason", errAttachDropped.Error()),
				slog.Int("queue_bytes", attachClientQueueBytes),
			)
			return errAttachDropped
		}
		if !b.finished {
			for _, chunk := range b.chunks {
				if err := write(chunk); err != nil {
					return err
				}
			}
		}
		if b.end || b.finished {
			if err := attachframe.WriteEnd(w, attachframe.StreamZero); err != nil {
				return err
			}
			return w.Flush()
		}
		if err := w.Flush(); err != nil {
			return err
		}
	}
}

// readAttach reads the client's frames: stdin, the end of stdin, and the
// request to close the connection. It returns nil once the client ended its
// stdin and the writer was told to finish.
func (m *Monitor) readAttach(ctx context.Context, conn net.Conn, client *attachClient) error {
	r := bufio.NewReader(conn)
	buf := make([]byte, attachframe.MaxPayload)
	for {
		s, p, err := attachframe.Read(r, buf)
		if err != nil {
			return err
		}
		if s == attachframe.StreamOne {
			return errAttachClosedByClient
		}
		if len(p) == 0 {
			// The end of a client's stdin ends its attach. The command's own
			// stdin stays open: another client may still write to it.
			client.finish()
			return nil
		}
		if err := m.QueueStdin(ctx, p); err != nil {
			return err
		}
	}
}

var errAttachClosedByClient = errors.New("attach client closed the connection")

// deadlineWriter bounds every write to conn by attachWriteTimeout.
type deadlineWriter struct {
	conn net.Conn
}

func (w *deadlineWriter) Write(p []byte) (int, error) {
	if err := w.conn.SetWriteDeadline(time.Now().Add(attachWriteTimeout)); err != nil {
		return 0, err
	}
	return w.conn.Write(p)
}

func isClosedConnErr(err error) bool {
	return errors.Is(err, net.ErrClosed) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, context.Canceled) ||
		errors.Is(err, errAttachClosedByClient)
}
