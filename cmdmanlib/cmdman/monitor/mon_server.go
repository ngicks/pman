package monitor

import (
	"context"
	"encoding"
	"errors"
	"fmt"
	"io"
	"syscall"
	"time"
	"unicode/utf8"

	"capnproto.org/go/capnp/v3/flowcontrol"

	"github.com/ngicks/cmdman/cmdmanlib/internal/libver"
	"github.com/ngicks/cmdman/common/logdriver"
	"github.com/ngicks/cmdman/common/wire"
)

// streamFlowLimit bounds the bytes of streamed records a subscriber has not
// acknowledged yet. A flow limiter fails a single message larger than the
// limit, so the limit sits well above the largest record: a log line is cut
// from one read of the command's output (outputReadSize), and a runtime state
// carries a few strings of at most maxStreamedText each.
const streamFlowLimit = 1 << 20

// maxStreamedText caps each string of a streamed runtime state. A title or a
// working directory comes from the command's output, which bounds neither.
const maxStreamedText = 64 << 10

// maxReportedDetail bounds the detail a command reports about itself.
const maxReportedDetail = maxStreamedText

// errShuttingDown answers a stream asked for while the monitor shuts down.
var errShuttingDown = errors.New("monitor is shutting down")

// monitorServer serves the Monitor capability of one control connection. Each
// connection gets its own, so a call that blocks on one connection never holds
// up another; the calls that stream or may block call Go for the same reason
// within a connection.
type monitorServer struct {
	monitor *Monitor
	// conn is the connection the server serves, the key the monitor tracks it
	// under.
	conn io.Closer
	// connDone is closed once the connection is gone. A handler waiting on
	// something other than its subscriber watches it, so a subscriber that went
	// away ends the handler even while no record flows.
	connDone <-chan struct{}
}

// callContext derives a context for one call that ends with the call, the
// connection, or the monitor's serving.
func (s *monitorServer) callContext(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	stopConn := context.AfterFunc(s.monitor.serving.ctx, cancel)
	go func() {
		select {
		case <-s.connDone:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, func() {
		stopConn()
		cancel()
	}
}

func (s *monitorServer) Version(_ context.Context, call wire.Monitor_version) error {
	res, err := call.AllocResults()
	if err != nil {
		return err
	}
	res.SetProtocolVersion(wire.ProtocolVersion)
	if err := res.SetLibraryVersion(libver.Version); err != nil {
		return err
	}
	return res.SetBinaryVersion(s.monitor.binaryVersion)
}

func (s *monitorServer) Status(_ context.Context, call wire.Monitor_status) error {
	res, err := call.AllocResults()
	if err != nil {
		return err
	}
	state, exitCode, pid := s.monitor.GetState()
	if err := res.SetState(string(state)); err != nil {
		return err
	}
	res.SetExitCode(int32(exitCode))
	res.SetPid(int32(pid))
	rs, err := res.NewRuntime()
	if err != nil {
		return err
	}
	return encodeRuntimeState(rs, s.monitor.runtimeState.snapshot().view())
}

func (s *monitorServer) Stop(_ context.Context, call wire.Monitor_stop) error {
	call.Go()
	args := call.Args()
	return s.monitor.StopProcess(
		syscall.Signal(args.Signal()),
		time.Duration(args.TimeoutNanos()),
	)
}

func (s *monitorServer) Signal(_ context.Context, call wire.Monitor_signal) error {
	return s.monitor.SignalProcess(syscall.Signal(call.Args().Signal()))
}

func (s *monitorServer) WriteStdin(ctx context.Context, call wire.Monitor_writeStdin) error {
	// A PTY write blocks for as long as the child stops draining its input.
	call.Go()
	data, err := call.Args().Data()
	if err != nil {
		return err
	}
	ctx, cancel := s.callContext(ctx)
	defer cancel()
	return s.monitor.QueueStdin(ctx, data)
}

func (s *monitorServer) Resize(_ context.Context, call wire.Monitor_resize) error {
	args := call.Args()
	return s.monitor.Resize(args.Rows(), args.Cols())
}

func (s *monitorServer) PtySize(_ context.Context, call wire.Monitor_ptySize) error {
	res, err := call.AllocResults()
	if err != nil {
		return err
	}
	rows, cols, ok := s.monitor.PtySize()
	res.SetRows(rows)
	res.SetCols(cols)
	res.SetOk(ok)
	return nil
}

// CaptureScreen renders the screen mirror the monitor keeps for a TTY command.
//
// Unlike attach, the content is not run through the hook filter. Attach
// forwards the bytes the command wrote, so a blocked sequence would otherwise
// reach the viewer verbatim; capture output is built from the emulator's cells
// instead, so no raw sequence of the command's survives into it to be blocked.
func (s *monitorServer) CaptureScreen(_ context.Context, call wire.Monitor_captureScreen) error {
	call.Go()
	req, err := call.Args().Opts()
	if err != nil {
		return err
	}
	opts := captureOptions{
		escapes:                req.Escapes(),
		altScreen:              req.AltScreen(),
		quiet:                  req.Quiet(),
		preserveTrailingSpaces: req.PreserveTrailingSpaces(),
		start:                  int(req.StartLine()),
		startSet:               req.HasStart(),
		startWholeHistory:      req.StartExtreme(),
		end:                    int(req.EndLine()),
		endSet:                 req.HasEnd(),
		endWholeScreen:         req.EndExtreme(),
	}

	// capture reads the emulator without locking, and every emulator write
	// happens under outputMu; the tracker itself is swapped under that lock on
	// each run, so it is read inside the section rather than before it.
	s.monitor.outputMu.Lock()
	content, err := s.monitor.screen.capture(opts)
	s.monitor.outputMu.Unlock()

	res, aerr := call.AllocResults()
	if aerr != nil {
		return aerr
	}
	switch {
	case errors.Is(err, errNoAltScreen):
		// A non-TTY command has no mirror at all, so it lands on the branch
		// below instead of here.
		return res.SetUnavailableReason("command has no alternate screen")
	case errors.Is(err, errScreenUnavailable):
		return res.SetUnavailableReason("terminal screen unavailable")
	case err != nil:
		return fmt.Errorf("capture screen: %w", err)
	}
	return res.SetContent(content)
}

func (s *monitorServer) SetReportedStatus(
	_ context.Context,
	call wire.Monitor_setReportedStatus,
) error {
	args := call.Args()
	reported, ok := reportedStatusFromWire(args.Status())
	if !ok || reported == reportedStatusNone {
		// Clearing is deleteReportedStatus, so an unset status here is a bug in
		// the caller, not a request to clear.
		return fmt.Errorf("unknown status %v", args.Status())
	}
	detail, err := args.Detail()
	if err != nil {
		return err
	}
	if len(detail) > maxReportedDetail {
		return fmt.Errorf("detail is %d bytes, more than %d", len(detail), maxReportedDetail)
	}
	s.monitor.runtimeState.setReport(reported, detail)
	return nil
}

func (s *monitorServer) GetReportedStatus(
	_ context.Context,
	call wire.Monitor_getReportedStatus,
) error {
	res, err := call.AllocResults()
	if err != nil {
		return err
	}
	snap := s.monitor.runtimeState.snapshot()
	res.SetStatus(wireReportedStatus(snap.Status))
	return res.SetDetail(snap.Detail)
}

func (s *monitorServer) DeleteReportedStatus(
	context.Context,
	wire.Monitor_deleteReportedStatus,
) error {
	s.monitor.runtimeState.clearReport()
	return nil
}

// SubscribeLogs sends the current log offset, then every live log record,
// until the monitor stops supervising.
func (s *monitorServer) SubscribeLogs(ctx context.Context, call wire.Monitor_subscribeLogs) error {
	call.Go()
	if !s.monitor.serving.beginStream(s.conn) {
		return errShuttingDown
	}
	defer s.monitor.serving.endStream()
	ctx, cancel := s.callContext(ctx)
	defer cancel()

	sink := call.Args().Sink().AddRef()
	defer sink.Release()
	sink.SetFlowLimiter(flowcontrol.NewFixedLimiter(streamFlowLimit))

	sub := s.monitor.subscribeOutput()
	defer sub.Unsub()

	offset, err := marshalOffset(sub.Offset)
	if err != nil {
		return err
	}
	err = sink.Offset(ctx, func(p wire.LogSink_offset_Params) error {
		if err := p.SetDriver(string(s.monitor.cfg.LogDriver)); err != nil {
			return err
		}
		return p.SetOffset(offset)
	})
	if err != nil {
		return err
	}

	for done := false; !done; {
		select {
		case line, ok := <-sub.Records:
			if !ok {
				done = true
				break
			}
			err := sink.Line(ctx, func(p wire.LogSink_line_Params) error {
				l, err := p.NewLine()
				if err != nil {
					return err
				}
				return encodeLogLine(l, line)
			})
			if err != nil {
				return err
			}
		case state, ok := <-sub.StateChanges:
			if !ok || !isMonitorActiveState(state.State) {
				done = true
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	return endStream(ctx, sink.WaitStreaming, func() error {
		f, release := sink.Done(ctx, nil)
		defer release()
		_, err := f.Struct()
		return err
	})
}

// WatchRuntimeState sends the runtime state, the current one first and then
// one per change, until the monitor stops supervising.
func (s *monitorServer) WatchRuntimeState(
	ctx context.Context,
	call wire.Monitor_watchRuntimeState,
) error {
	call.Go()
	if !s.monitor.serving.beginStream(s.conn) {
		return errShuttingDown
	}
	defer s.monitor.serving.endStream()
	ctx, cancel := s.callContext(ctx)
	defer cancel()

	sink := call.Args().Sink().AddRef()
	defer sink.Release()
	sink.SetFlowLimiter(flowcontrol.NewFixedLimiter(streamFlowLimit))

	states, unsubState := s.monitor.subscribeStateChange()
	defer unsubState()

	err := streamRuntimeState(
		ctx,
		s.monitor.runtimeState,
		states,
		defaultTitleThrottleInterval,
		func(v runtimeView) error {
			return sink.State(ctx, func(p wire.RuntimeStateSink_state_Params) error {
				rs, err := p.NewState()
				if err != nil {
					return err
				}
				v.Title = truncateText(v.Title, maxStreamedText)
				v.Cwd = truncateText(v.Cwd, maxStreamedText)
				v.Detail = truncateText(v.Detail, maxStreamedText)
				return encodeRuntimeState(rs, v)
			})
		},
	)
	if err != nil {
		return err
	}
	return endStream(ctx, sink.WaitStreaming, func() error {
		f, release := sink.Done(ctx, nil)
		defer release()
		_, err := f.Struct()
		return err
	})
}

// endStream waits until the subscriber took every record, then tells it the
// stream is over. Neither wait watches a context of its own, and the connection
// cannot shut down while a handler is parked in them, so they run aside and ctx
// cuts the handler loose: the shutdown, or the subscriber going away, then
// fails them.
func endStream(ctx context.Context, waitStreaming, done func() error) error {
	ch := make(chan error, 1)
	go func() {
		if err := waitStreaming(); err != nil {
			ch <- err
			return
		}
		ch <- done()
	}()
	select {
	case err := <-ch:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

type monitorSubscription struct {
	Records      <-chan logdriver.LogLine
	StateChanges <-chan monitorStateChange
	unsubRecords func()
	unsubState   func()
	Offset       any
}

func (s monitorSubscription) Unsub() {
	if s.unsubRecords != nil {
		s.unsubRecords()
	}
	if s.unsubState != nil {
		s.unsubState()
	}
}

// subscribeOutput subscribes to the live log records and captures the log
// offset they start after. Both happen under outputMu, so the offset and the
// first record meet exactly.
func (m *Monitor) subscribeOutput() monitorSubscription {
	m.outputMu.Lock()
	records, unsub := m.outputBridge.Subscribe()
	var offset any
	if ow, ok := m.logWriter.(logdriver.OffsetWriter); ok {
		offset = ow.CurrentOffset()
	}
	m.outputMu.Unlock()
	sub := monitorSubscription{
		Records:      records,
		unsubRecords: unsub,
		Offset:       offset,
	}
	sub.StateChanges, sub.unsubState = m.subscribeStateChange()
	return sub
}

func marshalOffset(offset any) ([]byte, error) {
	if offset == nil {
		return nil, nil
	}
	if m, ok := offset.(encoding.BinaryMarshaler); ok {
		return m.MarshalBinary()
	}
	return nil, nil
}

func encodeLogLine(l wire.LogLine, line logdriver.LogLine) error {
	if !line.Time.IsZero() {
		l.SetTimeUnixNanos(line.Time.UnixNano())
	}
	l.SetStream(wireLogStream(line.Stream))
	l.SetPartial(line.Partial)
	return l.SetLine(line.Line)
}

func wireLogStream(s logdriver.Stream) wire.LogStream {
	switch s {
	case logdriver.StreamStdout, "":
		return wire.LogStream_stdout
	case logdriver.StreamStderr:
		return wire.LogStream_stderr
	default:
		return wire.LogStream_unspecified
	}
}

// truncateText cuts s to at most n bytes without splitting a UTF-8 sequence.
func truncateText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func encodeRuntimeState(rs wire.RuntimeState, v runtimeView) error {
	if err := rs.SetTitle(v.Title); err != nil {
		return err
	}
	if err := rs.SetCwd(v.Cwd); err != nil {
		return err
	}
	rs.SetStatus(wireReportedStatus(v.Status))
	if err := rs.SetDetail(v.Detail); err != nil {
		return err
	}
	rs.SetBellUnread(v.BellUnread)
	return nil
}

func wireReportedStatus(s reportedStatus) wire.ReportedStatus {
	switch s {
	case reportedStatusWorking:
		return wire.ReportedStatus_working
	case reportedStatusWaiting:
		return wire.ReportedStatus_waiting
	case reportedStatusDone:
		return wire.ReportedStatus_done
	default:
		return wire.ReportedStatus_unspecified
	}
}

func reportedStatusFromWire(s wire.ReportedStatus) (reportedStatus, bool) {
	switch s {
	case wire.ReportedStatus_working:
		return reportedStatusWorking, true
	case wire.ReportedStatus_waiting:
		return reportedStatusWaiting, true
	case wire.ReportedStatus_done:
		return reportedStatusDone, true
	case wire.ReportedStatus_unspecified:
		return reportedStatusNone, true
	default:
		return reportedStatusNone, false
	}
}
