// Package pmonclient is the client of a pmon monitor's two sockets: the
// Cap'n Proto control socket ([Dial], [Client]) and the raw attach socket
// ([DialAttach], [AttachStream]).
package pmonclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"syscall"
	"time"

	"capnproto.org/go/capnp/v3"
	"capnproto.org/go/capnp/v3/exc"
	"capnproto.org/go/capnp/v3/rpc"

	"github.com/ngicks/cmdman/common/logdriver"
	"github.com/ngicks/cmdman/common/wire"
)

var (
	// ErrMonitorUnavailable reports a monitor that cannot be reached: its
	// socket is gone or refuses connections, or the connection broke during a
	// call. The monitor of a command that is not running answers this way.
	ErrMonitorUnavailable = errors.New("monitor unavailable")
	// ErrUnimplemented reports a call the monitor does not know, which means
	// the monitor speaks an older protocol than the caller.
	ErrUnimplemented = errors.New("monitor does not implement the call")
)

// RemoteError is an error the monitor answered a call with.
type RemoteError struct {
	Message string
}

func (e *RemoteError) Error() string { return e.Message }

// mapError turns an error of the RPC system into the errors of this package.
func mapError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case exc.IsType(err, exc.Disconnected):
		return fmt.Errorf("%w: %w", ErrMonitorUnavailable, err)
	case exc.IsType(err, exc.Unimplemented):
		return fmt.Errorf("%w: %w", ErrUnimplemented, err)
	}
	var e *exc.Exception
	if errors.As(err, &e) && e.Type == exc.Failed {
		return &RemoteError{Message: remoteMessage(e)}
	}
	return err
}

// remoteMessage strips what the RPC system wrapped around the message the
// monitor answered with.
func remoteMessage(e *exc.Exception) string {
	var cause error = e
	for {
		inner, ok := cause.(interface{ Unwrap() error })
		if !ok {
			break
		}
		next := inner.Unwrap()
		if next == nil {
			break
		}
		cause = next
	}
	return cause.Error()
}

// mapDialError reports a socket that is missing or refuses connections as an
// unavailable monitor.
func mapDialError(err error) error {
	if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) {
		return fmt.Errorf("%w: %w", ErrMonitorUnavailable, err)
	}
	return fmt.Errorf("connect to monitor: %w", err)
}

func dialUnix(ctx context.Context, socketPath string) (net.Conn, error) {
	if socketPath == "" {
		return nil, errors.New("no socket path for command")
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", socketPath)
	if err != nil {
		return nil, mapDialError(err)
	}
	return conn, nil
}

// Client is a connection to the control socket of one monitor.
type Client struct {
	rc        *rpc.Conn
	mon       wire.Monitor
	closeOnce sync.Once
	closeErr  error
}

// Dial connects to the monitor control socket at socketPath.
func Dial(ctx context.Context, socketPath string) (*Client, error) {
	conn, err := dialUnix(ctx, socketPath)
	if err != nil {
		return nil, err
	}
	rc := rpc.NewConn(rpc.NewStreamTransport(conn), nil)
	return &Client{rc: rc, mon: wire.Monitor(rc.Bootstrap(ctx))}, nil
}

// Close releases the connection. It is safe to call more than once.
func (c *Client) Close() error {
	c.closeOnce.Do(func() {
		c.mon.Release()
		c.closeErr = c.rc.Close()
	})
	return c.closeErr
}

// VersionInfo is what a monitor reports about its versions.
type VersionInfo struct {
	// LibraryVersion is the version of the common module linked into the
	// monitor.
	LibraryVersion string
	// BinaryVersion is the version of the monitor binary itself.
	BinaryVersion string
	// ProtocolVersion is the version of the protocol the monitor speaks.
	ProtocolVersion uint32
}

// Version asks the monitor for its versions.
func (c *Client) Version(ctx context.Context) (VersionInfo, error) {
	f, release := c.mon.Version(ctx, nil)
	defer release()
	res, err := f.Struct()
	if err != nil {
		return VersionInfo{}, mapError(err)
	}
	lib, err := res.LibraryVersion()
	if err != nil {
		return VersionInfo{}, err
	}
	bin, err := res.BinaryVersion()
	if err != nil {
		return VersionInfo{}, err
	}
	return VersionInfo{
		LibraryVersion:  lib,
		BinaryVersion:   bin,
		ProtocolVersion: res.ProtocolVersion(),
	}, nil
}

// RuntimeState is what the monitor knows about the current run beyond the
// process state.
type RuntimeState struct {
	// Title is the window title the command last set.
	Title string
	// ReportedStatus is the status the command reported about itself: one of
	// "working", "waiting" and "done", or "" for none.
	ReportedStatus string
	// Detail accompanies ReportedStatus.
	Detail string
	// BellUnread is true when a bell rang and nobody has looked since.
	BellUnread bool
	// Cwd is the command's reported working directory, "" when unknown.
	Cwd string
}

// Status is the monitor's view of its command.
type Status struct {
	State    string
	ExitCode int32
	Pid      int32
	Runtime  RuntimeState
}

// Status asks the monitor for the state of its command.
func (c *Client) Status(ctx context.Context) (Status, error) {
	f, release := c.mon.Status(ctx, nil)
	defer release()
	res, err := f.Struct()
	if err != nil {
		return Status{}, mapError(err)
	}
	state, err := res.State()
	if err != nil {
		return Status{}, err
	}
	rs, err := res.Runtime()
	if err != nil {
		return Status{}, err
	}
	runtime, err := decodeRuntimeState(rs)
	if err != nil {
		return Status{}, err
	}
	return Status{
		State:    state,
		ExitCode: res.ExitCode(),
		Pid:      res.Pid(),
		Runtime:  runtime,
	}, nil
}

// Stop stops the command and keeps the restart policy from starting it again.
// timeout is the grace after which the monitor escalates to SIGKILL on its own;
// zero leaves the escalation to the caller.
func (c *Client) Stop(ctx context.Context, sig int32, timeout time.Duration) error {
	f, release := c.mon.Stop(ctx, func(p wire.Monitor_stop_Params) error {
		p.SetSignal(sig)
		p.SetTimeoutNanos(int64(timeout))
		return nil
	})
	defer release()
	_, err := f.Struct()
	return mapError(err)
}

// Signal sends sig to the command's process group.
func (c *Client) Signal(ctx context.Context, sig int32) error {
	f, release := c.mon.Signal(ctx, func(p wire.Monitor_signal_Params) error {
		p.SetSignal(sig)
		return nil
	})
	defer release()
	_, err := f.Struct()
	return mapError(err)
}

// WriteStdin writes data to the command's standard input.
func (c *Client) WriteStdin(ctx context.Context, data []byte) error {
	f, release := c.mon.WriteStdin(ctx, func(p wire.Monitor_writeStdin_Params) error {
		return p.SetData(data)
	})
	defer release()
	_, err := f.Struct()
	return mapError(err)
}

// Resize changes the size of the command's PTY.
func (c *Client) Resize(ctx context.Context, rows, cols uint16) error {
	f, release := c.mon.Resize(ctx, func(p wire.Monitor_resize_Params) error {
		p.SetRows(rows)
		p.SetCols(cols)
		return nil
	})
	defer release()
	_, err := f.Struct()
	return mapError(err)
}

// PtySize returns the size of the command's PTY. ok is false for a command
// without one.
func (c *Client) PtySize(ctx context.Context) (rows, cols uint16, ok bool, err error) {
	f, release := c.mon.PtySize(ctx, nil)
	defer release()
	res, err := f.Struct()
	if err != nil {
		return 0, 0, false, mapError(err)
	}
	return res.Rows(), res.Cols(), res.Ok(), nil
}

// CaptureOptions selects what [Client.CaptureScreen] renders. The fields
// mirror the options of tmux capture-pane.
type CaptureOptions struct {
	Escapes                bool
	AltScreen              bool
	Quiet                  bool
	PreserveTrailingSpaces bool
	HasStart               bool
	StartLine              int32
	StartExtreme           bool
	HasEnd                 bool
	EndLine                int32
	EndExtreme             bool
}

// CaptureScreen renders the command's terminal screen. A non-empty
// unavailableReason tells, in a sentence for the user, why there is nothing to
// capture.
func (c *Client) CaptureScreen(
	ctx context.Context,
	opts CaptureOptions,
) (content []byte, unavailableReason string, err error) {
	f, release := c.mon.CaptureScreen(ctx, func(p wire.Monitor_captureScreen_Params) error {
		o, err := p.NewOpts()
		if err != nil {
			return err
		}
		o.SetEscapes(opts.Escapes)
		o.SetAltScreen(opts.AltScreen)
		o.SetQuiet(opts.Quiet)
		o.SetPreserveTrailingSpaces(opts.PreserveTrailingSpaces)
		o.SetHasStart(opts.HasStart)
		o.SetStartLine(opts.StartLine)
		o.SetStartExtreme(opts.StartExtreme)
		o.SetHasEnd(opts.HasEnd)
		o.SetEndLine(opts.EndLine)
		o.SetEndExtreme(opts.EndExtreme)
		return nil
	})
	defer release()
	res, err := f.Struct()
	if err != nil {
		return nil, "", mapError(err)
	}
	reason, err := res.UnavailableReason()
	if err != nil {
		return nil, "", err
	}
	if reason != "" {
		return nil, reason, nil
	}
	data, err := res.Content()
	if err != nil {
		return nil, "", err
	}
	return append([]byte(nil), data...), "", nil
}

// SetReportedStatus replaces the status the command reports about itself.
// status is one of "working", "waiting" and "done".
func (c *Client) SetReportedStatus(ctx context.Context, status, detail string) error {
	f, release := c.mon.SetReportedStatus(ctx, func(p wire.Monitor_setReportedStatus_Params) error {
		p.SetStatus(wireReportedStatusName(status))
		return p.SetDetail(detail)
	})
	defer release()
	_, err := f.Struct()
	return mapError(err)
}

// GetReportedStatus returns the status the command last reported about itself,
// "" for none.
func (c *Client) GetReportedStatus(ctx context.Context) (status, detail string, err error) {
	f, release := c.mon.GetReportedStatus(ctx, nil)
	defer release()
	res, err := f.Struct()
	if err != nil {
		return "", "", mapError(err)
	}
	detail, err = res.Detail()
	if err != nil {
		return "", "", err
	}
	return reportedStatusNameOf(res.Status()), detail, nil
}

// DeleteReportedStatus clears the status the command reported about itself.
func (c *Client) DeleteReportedStatus(ctx context.Context) error {
	f, release := c.mon.DeleteReportedStatus(ctx, nil)
	defer release()
	_, err := f.Struct()
	return mapError(err)
}

// LogOffset is where the log the monitor writes stood when a subscription
// began, in the encoding of its driver.
type LogOffset struct {
	Driver string
	Offset []byte
}

// LogEvent is one record of a log subscription: the offset first, then lines.
type LogEvent struct {
	Offset *LogOffset
	Line   *logdriver.LogLine
}

// LogSubscription delivers the records of [Client.SubscribeLogs].
type LogSubscription struct {
	stream *sinkStream[LogEvent]
}

// SubscribeLogs subscribes to the monitor's log: the current offset, then
// every live line, until the command leaves an active state.
func (c *Client) SubscribeLogs(ctx context.Context) (*LogSubscription, error) {
	s := newSinkStream[LogEvent](ctx)
	f, release := c.mon.SubscribeLogs(s.ctx, func(p wire.Monitor_subscribeLogs_Params) error {
		return p.SetSink(wire.LogSink_ServerToClient(&logSink{s: s}))
	})
	s.start(f.Future, release)
	return &LogSubscription{stream: s}, nil
}

// Recv returns the next record. It returns io.EOF once the subscription ended
// on the monitor's side.
func (sub *LogSubscription) Recv() (LogEvent, error) { return sub.stream.recv() }

// Close ends the subscription.
func (sub *LogSubscription) Close() error { return sub.stream.close() }

type logSink struct {
	s *sinkStream[LogEvent]
}

func (k *logSink) Offset(_ context.Context, call wire.LogSink_offset) error {
	args := call.Args()
	driver, err := args.Driver()
	if err != nil {
		return err
	}
	offset, err := args.Offset()
	if err != nil {
		return err
	}
	return k.s.push(LogEvent{Offset: &LogOffset{
		Driver: driver,
		Offset: append([]byte(nil), offset...),
	}})
}

func (k *logSink) Line(_ context.Context, call wire.LogSink_line) error {
	l, err := call.Args().Line()
	if err != nil {
		return err
	}
	data, err := l.Line()
	if err != nil {
		return err
	}
	line := logdriver.LogLine{
		Stream:  logStreamOf(l.Stream()),
		Partial: l.Partial(),
		Line:    append([]byte(nil), data...),
	}
	if ns := l.TimeUnixNanos(); ns != 0 {
		line.Time = time.Unix(0, ns)
	}
	return k.s.push(LogEvent{Line: &line})
}

func (k *logSink) Done(context.Context, wire.LogSink_done) error { return nil }

// RuntimeStateWatch delivers the records of [Client.WatchRuntimeState].
type RuntimeStateWatch struct {
	stream *sinkStream[RuntimeState]
}

// WatchRuntimeState subscribes to the runtime state: the current one first,
// then one per change, until the command leaves an active state.
func (c *Client) WatchRuntimeState(ctx context.Context) (*RuntimeStateWatch, error) {
	s := newSinkStream[RuntimeState](ctx)
	f, release := c.mon.WatchRuntimeState(
		s.ctx,
		func(p wire.Monitor_watchRuntimeState_Params) error {
			return p.SetSink(wire.RuntimeStateSink_ServerToClient(&runtimeStateSink{s: s}))
		},
	)
	s.start(f.Future, release)
	return &RuntimeStateWatch{stream: s}, nil
}

// Recv returns the next runtime state. It returns io.EOF once the watch ended
// on the monitor's side.
func (w *RuntimeStateWatch) Recv() (RuntimeState, error) { return w.stream.recv() }

// Close ends the watch.
func (w *RuntimeStateWatch) Close() error { return w.stream.close() }

type runtimeStateSink struct {
	s *sinkStream[RuntimeState]
}

func (k *runtimeStateSink) State(_ context.Context, call wire.RuntimeStateSink_state) error {
	rs, err := call.Args().State()
	if err != nil {
		return err
	}
	state, err := decodeRuntimeState(rs)
	if err != nil {
		return err
	}
	return k.s.push(state)
}

func (k *runtimeStateSink) Done(context.Context, wire.RuntimeStateSink_done) error {
	return nil
}

// sinkStream hands what a sink capability receives to a reader. A push blocks
// until the reader takes the record, and the monitor's flow control turns that
// into backpressure on the monitor's side.
type sinkStream[T any] struct {
	ctx    context.Context
	cancel context.CancelFunc
	ch     chan T
	// ended is closed once the streaming call returned; err is its error.
	ended chan struct{}
	err   error
	wait  sync.WaitGroup
}

func newSinkStream[T any](ctx context.Context) *sinkStream[T] {
	ctx, cancel := context.WithCancel(ctx)
	return &sinkStream[T]{
		ctx:    ctx,
		cancel: cancel,
		ch:     make(chan T),
		ended:  make(chan struct{}),
	}
}

func (s *sinkStream[T]) start(f *capnp.Future, release capnp.ReleaseFunc) {
	s.wait.Go(func() {
		defer close(s.ended)
		defer release()
		_, err := f.Struct()
		s.err = mapError(err)
	})
}

func (s *sinkStream[T]) push(v T) error {
	select {
	case s.ch <- v:
		return nil
	case <-s.ctx.Done():
		return s.ctx.Err()
	}
}

func (s *sinkStream[T]) recv() (T, error) {
	var zero T
	select {
	case v := <-s.ch:
		return v, nil
	case <-s.ended:
		// The monitor finishes every push before its call returns, but a
		// push may still be waiting when the call failed.
		select {
		case v := <-s.ch:
			return v, nil
		default:
		}
		if s.err != nil {
			return zero, s.err
		}
		return zero, io.EOF
	case <-s.ctx.Done():
		return zero, s.ctx.Err()
	}
}

func (s *sinkStream[T]) close() error {
	s.cancel()
	s.wait.Wait()
	return nil
}

func decodeRuntimeState(rs wire.RuntimeState) (RuntimeState, error) {
	title, err := rs.Title()
	if err != nil {
		return RuntimeState{}, err
	}
	detail, err := rs.Detail()
	if err != nil {
		return RuntimeState{}, err
	}
	cwd, err := rs.Cwd()
	if err != nil {
		return RuntimeState{}, err
	}
	return RuntimeState{
		Title:          title,
		ReportedStatus: reportedStatusNameOf(rs.Status()),
		Detail:         detail,
		BellUnread:     rs.BellUnread(),
		Cwd:            cwd,
	}, nil
}

func reportedStatusNameOf(s wire.ReportedStatus) string {
	switch s {
	case wire.ReportedStatus_working:
		return "working"
	case wire.ReportedStatus_waiting:
		return "waiting"
	case wire.ReportedStatus_done:
		return "done"
	default:
		return ""
	}
}

func wireReportedStatusName(name string) wire.ReportedStatus {
	switch name {
	case "working":
		return wire.ReportedStatus_working
	case "waiting":
		return wire.ReportedStatus_waiting
	case "done":
		return wire.ReportedStatus_done
	default:
		return wire.ReportedStatus_unspecified
	}
}

func logStreamOf(s wire.LogStream) logdriver.Stream {
	if s == wire.LogStream_stderr {
		return logdriver.StreamStderr
	}
	return logdriver.StreamStdout
}
