package cmdman

import (
	"context"
	"fmt"
	"io"
	"maps"
	"sync"
	"time"

	pb "github.com/ngicks/cmdman/cmdmanlib/api/gen/proto/go/cmdman/v1"
	"github.com/ngicks/cmdman/cmdmanlib/cmdman/store"
	"github.com/ngicks/cmdman/common/logdriver"
	"github.com/ngicks/cmdman/common/logdriver/k8sfile"
	"github.com/ngicks/cmdman/common/model"
)

// LogsRequest defines a log read operation.
type LogsRequest struct {
	IDOrName string
	Follow   bool
	Since    time.Time
	Until    time.Time
	Head     int
	Tail     int
	// StartOffset begins the replay of stored output at one driver-specific
	// position instead of at the start of what is retained — see
	// [logdriver.ReaderOption.StartOffset]. A caller that noted where a log
	// stood before a run started reads back that run and nothing before it,
	// which is what a position rather than a time buys: a host clock that steps
	// backwards moves no boundary.
	StartOffset any
	// Sticky keeps the follow stream alive across command restarts: when the
	// running instance exits, an injected MetaPrefix-tagged line records the
	// exit (or other terminal state), and the reader waits for the next
	// `EventTypeRunning` on this command via the event log before resuming.
	// Sticky implies Follow. Detach by canceling ctx.
	Sticky bool
	// MetaPrefix is the line prefix used for sticky meta-event lines. Empty
	// defaults to "#|". Ignored when Sticky is false. The prefix lets users
	// distinguish injected meta lines from real log records.
	MetaPrefix string
}

// Logs opens a structured reader for command output. It replays persisted
// storage first; with Follow=true it then subscribes to the running monitor
// and bridges the storage/subscription race with a bounded reread.
//
// With Sticky=true the reader keeps producing across command restarts:
// after each run's stream EOFs, an injected meta line records the exit,
// and the reader waits for the next `EventTypeRunning` event before
// resuming. Cancel ctx to stop a sticky reader.
func (s *Service) Logs(ctx context.Context, req LogsRequest) (logdriver.Reader, error) {
	if req.Sticky {
		req.Follow = true
	}
	st, err := s.openStore(ctx, true)
	if err != nil {
		return nil, fmt.Errorf("open store: %w", err)
	}
	id, _, cfg, err := st.GetCommandConfig(req.IDOrName)
	if err != nil {
		return nil, fmt.Errorf("resolve command: %w", err)
	}
	opts := maps.Clone(cfg.LogOpts)
	storageReader, err := logdriver.NewReader(
		ctx,
		string(cfg.LogDriver),
		cfg.CommandDir,
		opts,
		logdriver.ReaderOption{
			Since:       req.Since,
			Until:       req.Until,
			Head:        req.Head,
			Tail:        req.Tail,
			StartOffset: req.StartOffset,
		},
	)
	if err != nil {
		return nil, err
	}

	// When following, capture where stored logs currently end. If the storage
	// replay yields nothing (e.g. Since=now filters out every stored record),
	// the subscription bridge resumes from here instead of byte zero, so it
	// does not re-emit already-stored history.
	var followStart any
	if req.Follow && cfg.LogDriver == logdriver.DriverK8sFile {
		end, err := k8sfile.CurrentEnd(cfg.CommandDir, opts)
		if err != nil {
			_ = storageReader.Close()
			return nil, fmt.Errorf("capture follow start offset: %w", err)
		}
		followStart = end
	}

	readerCtx, cancel := context.WithCancel(ctx)
	r := &serviceLogsReader{
		cancel: cancel,
		rec:    make(chan logdriver.Record),
	}
	r.wg.Go(func() {
		defer close(r.rec)
		if req.Sticky {
			s.runStickyStreaming(
				readerCtx, st, id, cfg, opts,
				req.MetaPrefix, storageReader, followStart, r.rec,
			)
			return
		}
		defer storageReader.Close()
		s.streamLogs(readerCtx, st, id, cfg, opts, req.Follow, storageReader, followStart, r.rec)
	})
	return r, nil
}

// runStickyStreaming drives the sticky logs loop: stream one run via
// [Service.streamLogs], emit a meta line on EOF, wait for the next start
// event, then open a fresh storage reader (Since=now so the new instance's
// fresh records are picked up without replaying the previous run) and
// repeat. Stops cleanly on ctx cancel; any error during reader open or
// event subscription surfaces as a logdriver.Record{Err: ...}.
func (s *Service) runStickyStreaming(
	ctx context.Context,
	st *store.Store,
	id string,
	cfg *model.CommandConfig,
	opts map[string]string,
	metaPrefix string,
	initialReader logdriver.Reader,
	initialFollowStart any,
	out chan<- logdriver.Record,
) {
	if metaPrefix == "" {
		metaPrefix = "#|"
	}

	reader := initialReader
	followStart := initialFollowStart

	for {
		s.streamLogs(ctx, st, id, cfg, opts, true, reader, followStart, out)
		_ = reader.Close()

		if ctx.Err() != nil {
			return
		}

		state, exitCode, _, err := s.commandState(ctx, st, id)
		if err != nil {
			sendRecordErr(ctx, out, fmt.Errorf("sticky logs: get state: %w", err))
			return
		}
		if !sendStickyMeta(ctx, out, metaPrefix, state, exitCode) {
			return
		}

		if err := s.waitForStart(ctx, id); err != nil {
			if ctx.Err() == nil {
				sendRecordErr(ctx, out, err)
			}
			return
		}
		if ctx.Err() != nil {
			return
		}

		resumeFrom := time.Now()
		newReader, err := logdriver.NewReader(
			ctx,
			string(cfg.LogDriver),
			cfg.CommandDir,
			opts,
			logdriver.ReaderOption{Since: resumeFrom},
		)
		if err != nil {
			sendRecordErr(ctx, out, fmt.Errorf("sticky logs: open new reader: %w", err))
			return
		}
		reader = newReader
		// Capture the new bridge start so streamLogs doesn't rewind past it.
		if cfg.LogDriver == logdriver.DriverK8sFile {
			end, err := k8sfile.CurrentEnd(cfg.CommandDir, opts)
			if err != nil {
				_ = newReader.Close()
				sendRecordErr(ctx, out, fmt.Errorf("sticky logs: capture resume offset: %w", err))
				return
			}
			followStart = end
		} else {
			followStart = nil
		}
	}
}

// waitForStart subscribes to the event log and returns when the next
// EventTypeRunning event for id arrives, or when ctx is canceled.
func (s *Service) waitForStart(ctx context.Context, id string) error {
	sub, err := s.Events(ctx, EventsRequest{
		IDFilter:   []string{id},
		TypeFilter: []model.EventType{model.EventTypeRunning},
	})
	if err != nil {
		return fmt.Errorf("sticky logs: subscribe events: %w", err)
	}
	defer sub.Close()
	select {
	case _, ok := <-sub.Records():
		if !ok {
			return ctx.Err()
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// sendStickyMeta sends a meta-line record describing the current terminal
// state of the command. The line is timestamped, prefixed with metaPrefix,
// and emitted on stderr so consumers can render it distinctly from stdout
// records. Returns false when the send is preempted by ctx.
func sendStickyMeta(
	ctx context.Context,
	out chan<- logdriver.Record,
	metaPrefix string,
	state model.EventType,
	exitCode *int,
) bool {
	now := time.Now()
	var msg string
	switch {
	case state == model.EventTypeExited && exitCode != nil:
		msg = fmt.Sprintf(
			"%s %s exited (code %d)",
			metaPrefix,
			now.Format(time.TimeOnly),
			*exitCode,
		)
	case state == model.EventTypeFailed && exitCode != nil:
		msg = fmt.Sprintf(
			"%s %s failed (code %d)",
			metaPrefix,
			now.Format(time.TimeOnly),
			*exitCode,
		)
	case state == "":
		msg = fmt.Sprintf("%s %s not running", metaPrefix, now.Format(time.TimeOnly))
	default:
		msg = fmt.Sprintf("%s %s %s", metaPrefix, now.Format(time.TimeOnly), state)
	}
	return sendRecord(ctx, out, logdriver.Record{
		Line: logdriver.LogLine{
			Time:   now,
			Stream: logdriver.StreamStderr,
			Line:   []byte(msg),
		},
	})
}

type serviceLogsReader struct {
	cancel context.CancelFunc
	rec    chan logdriver.Record
	wg     sync.WaitGroup
}

func (r *serviceLogsReader) Records() <-chan logdriver.Record {
	return r.rec
}

func (r *serviceLogsReader) Close() error {
	r.cancel()
	r.wg.Wait()
	return nil
}

func (s *Service) streamLogs(
	ctx context.Context,
	st *store.Store,
	id string,
	cfg *model.CommandConfig,
	opts map[string]string,
	follow bool,
	storageReader logdriver.Reader,
	followStart any,
	out chan<- logdriver.Record,
) {
	lastOffset, ok := forwardRecords(ctx, storageReader, out)
	if !ok || !follow {
		return
	}
	// With no replayed record to anchor on, fall back to the captured end of
	// stored logs so the bridge does not rewind to byte zero.
	if lastOffset == nil {
		lastOffset = followStart
	}

	state, _, _, err := s.commandState(ctx, st, id)
	if err != nil {
		sendRecordErr(ctx, out, fmt.Errorf("get command state: %w", err))
		return
	}
	if state != model.EventTypeStarting && state != model.EventTypeRunning {
		return
	}

	conn, err := s.connectMonitorByName(ctx, id)
	if err != nil {
		sendRecordErr(ctx, out, err)
		return
	}
	defer conn.Close()

	client := pb.NewCommandMonitorServiceClient(conn)
	sub, err := client.Subscribe(ctx, &pb.SubscribeRequest{})
	if err != nil {
		sendRecordErr(ctx, out, fmt.Errorf("subscribe logs: %w", err))
		return
	}

	first, err := sub.Recv()
	if err != nil {
		if err != io.EOF {
			sendRecordErr(ctx, out, fmt.Errorf("subscribe logs: %w", err))
		}
		return
	}
	captured := first.GetOffset()
	if captured == nil {
		sendRecordErr(ctx, out, fmt.Errorf("subscribe logs: missing initial offset"))
		return
	}
	if err := s.bridgeReread(ctx, cfg, opts, lastOffset, captured, out); err != nil {
		sendRecordErr(ctx, out, err)
		return
	}
	for {
		msg, err := sub.Recv()
		if err != nil {
			if err != io.EOF && ctx.Err() == nil {
				sendRecordErr(ctx, out, fmt.Errorf("subscribe logs: %w", err))
			}
			return
		}
		line := msg.GetLine()
		if line == nil {
			continue
		}
		if !sendRecord(ctx, out, logdriver.Record{Line: protoToLogLine(line)}) {
			return
		}
	}
}

func (s *Service) bridgeReread(
	ctx context.Context,
	cfg *model.CommandConfig,
	opts map[string]string,
	lastOffset any,
	captured *pb.SubscribeOffset,
	out chan<- logdriver.Record,
) error {
	if captured.GetDriver() != string(logdriver.DriverK8sFile) {
		return nil
	}
	if len(captured.GetOffset()) == 0 {
		return nil
	}
	var from k8sfile.Offset
	if lastOffset != nil {
		offset, ok := lastOffset.(k8sfile.Offset)
		if !ok {
			return fmt.Errorf("bridge reread: unexpected offset type %T", lastOffset)
		}
		from = offset
	}
	var to k8sfile.Offset
	if err := to.UnmarshalBinary(captured.GetOffset()); err != nil {
		return fmt.Errorf("bridge reread: decode offset: %w", err)
	}
	r, err := k8sfile.NewRangeReader(ctx, cfg.CommandDir, opts, from, to)
	if err != nil {
		return err
	}
	defer r.Close()
	_, ok := forwardRecords(ctx, r, out)
	if !ok {
		return ctx.Err()
	}
	return nil
}

func forwardRecords(
	ctx context.Context,
	r logdriver.Reader,
	out chan<- logdriver.Record,
) (any, bool) {
	var lastOffset any
	for rec := range r.Records() {
		if rec.Err != nil {
			return lastOffset, sendRecord(ctx, out, rec)
		}
		if rec.Offset != nil {
			lastOffset = rec.Offset
		}
		if !sendRecord(ctx, out, rec) {
			return lastOffset, false
		}
	}
	return lastOffset, true
}

func sendRecordErr(ctx context.Context, out chan<- logdriver.Record, err error) bool {
	return sendRecord(ctx, out, logdriver.Record{Err: err})
}

func sendRecord(ctx context.Context, out chan<- logdriver.Record, rec logdriver.Record) bool {
	select {
	case <-ctx.Done():
		return false
	case out <- rec:
		return true
	}
}

func protoToLogLine(line *pb.LogLine) logdriver.LogLine {
	var ts time.Time
	if line.GetTime() != nil {
		ts = line.GetTime().AsTime()
	}
	return logdriver.LogLine{
		Time:    ts,
		Stream:  logStreamFromProto(line.GetStream()),
		Partial: line.GetPartial(),
		Line:    line.GetLine(),
	}
}

func logStreamFromProto(s pb.LogStream) logdriver.Stream {
	switch s {
	case pb.LogStream_LOG_STREAM_STDERR:
		return logdriver.StreamStderr
	case pb.LogStream_LOG_STREAM_STDOUT, pb.LogStream_LOG_STREAM_UNSPECIFIED:
		return logdriver.StreamStdout
	default:
		return logdriver.StreamStdout
	}
}
