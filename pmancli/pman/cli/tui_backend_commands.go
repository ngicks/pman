package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"sync"

	"github.com/ngicks/pman/common/model"
	"github.com/ngicks/pman/pmanlib/pman/lifecycle"

	"github.com/muesli/cancelreader"
	"github.com/ngicks/go-common/iopipe"

	"github.com/ngicks/pman/common/logdriver"
	"github.com/ngicks/pman/pmancli/pman/tui"
	"github.com/ngicks/pman/pmanlib/pkg/realpath"
	"github.com/ngicks/pman/pmanlib/pman"
	"github.com/ngicks/pman/pmanlib/pman/compose"
	"github.com/ngicks/pman/pmanlib/pman/store"
)

// ListCommands lists every command. Compose-managed commands (carrying the
// project and workdir labels) and the intermediates lifecycle hooks created
// for them are grouped by project; standalone commands keep an empty project
// and group under their working directory.
//
// The listing carries no runtime state: the TUI subscribes to every live
// command's monitor through WatchRuntimeState and keeps what those streams
// push, so dialing each monitor once more per reload would only add a second
// writer racing the pushes. `ls` / `ps`, which have no subscription to fill
// their columns, keep the one-shot fan-out.
func (b *serviceBackend) ListCommands(ctx context.Context) ([]tui.CommandInfo, error) {
	entries, err := b.svc.List(ctx, pman.ListRequest{AllStates: true})
	if err != nil {
		return nil, err
	}
	return commandInfos(entries), nil
}

// commandInfos projects store entries to command rows. A compose-managed
// command (carrying both the project and workdir labels) reports its compose
// project name and the labelled workdir; a standalone command reports an empty
// project and falls back to its configured working directory, so it still
// appears in the TUI rather than being dropped. The runtime fields are left
// zero: no store entry speaks for them, and the TUI's watcher lays what the
// monitors push over the rows.
//
// Scale is projected only for a command that is one replica among several:
// every compose-created command carries a scale index (an unscaled command's
// sole instance has index 1), so the single-replica case is collapsed to the
// zero value here rather than reported as replica 1 of 1.
//
// An intermediate, a command lifecycle hooks created for a replica, is grouped
// under the project of that replica and named after it (see
// intermediateName), with the replica's scale.
//
// A compose job, the command a compose verb runs in the background (see
// compose.LabelJob), is left out. It belongs to no project, so it would be
// listed as a standalone command of the project's directory, and the widget
// that launched it reports what it does.
func commandInfos(entries []store.CommandEntry) []tui.CommandInfo {
	byName := make(map[string]store.CommandEntry, len(entries))
	for _, e := range entries {
		byName[e.Name] = e
	}
	var out []tui.CommandInfo
	for _, e := range entries {
		var labels map[string]string
		var driver logdriver.LogDriver
		var dir string
		var tty bool
		if e.ConfigJSON != nil {
			labels = e.ConfigJSON.Labels
			driver = e.ConfigJSON.LogDriver
			dir = e.ConfigJSON.Dir
			tty = e.ConfigJSON.Tty
		}
		if labels[compose.LabelJob] != "" {
			continue
		}
		project := labels[compose.LabelProject]
		workdir, hasWorkdir := labels[compose.LabelWorkdir]
		name := e.Name
		if cmd := labels[compose.LabelCommand]; cmd != "" {
			name = cmd
		}
		scaleLabels := labels
		if labels[lifecycle.LabelIntermediate] != "" {
			var owner map[string]string
			if o, ok := byName[labels[lifecycle.LabelOwner]]; ok && o.ConfigJSON != nil {
				owner = o.ConfigJSON.Labels
			}
			project = labels[compose.LabelHooksProject]
			workdir, hasWorkdir = labels[compose.LabelHooksWorkdir]
			name = intermediateName(e.Name, labels, owner)
			scaleLabels = owner
		}
		if !hasWorkdir {
			workdir = dir
		}
		scaleIndex, scaleCount := compose.ScaleOf(scaleLabels)
		if scaleIndex <= 0 || scaleCount <= 1 {
			scaleIndex, scaleCount = 0, 0
		}
		out = append(out, tui.CommandInfo{
			ID:          e.ID,
			Name:        name,
			Project:     project,
			Workdir:     realpath.Resolve(workdir),
			State:       e.State,
			ExitCode:    e.ExitCode,
			LogDriver:   driver,
			Tty:         tty,
			ForceKilled: e.StateJSON != nil && e.StateJSON.ForceKilled,
			Unhealthy:   e.Health != nil && e.Health.Status == model.HealthStatusUnhealthy,
			ScaleIndex:  scaleIndex,
			ScaleCount:  scaleCount,
		})
	}
	return out
}

// intermediateName names the intermediate called name the way compose names it
// after its replica's pman name, but after the replica's compose command
// instead, so its row reads like the replica's: "web.res.scratch". labels are
// the intermediate's and owner the replica's, nil when the replica is gone. It
// falls back to name when the command is not known.
func intermediateName(name string, labels, owner map[string]string) string {
	command := owner[compose.LabelCommand]
	if command == "" {
		command = labels[compose.LabelResourceCommand]
	}
	if command == "" {
		return name
	}
	switch labels[lifecycle.LabelIntermediate] {
	case lifecycle.IntermediateHolder:
		return lifecycle.HolderName(command, labels[lifecycle.LabelResourceKey])
	case lifecycle.IntermediateExec:
		return lifecycle.ExecCommandName(command, labels[lifecycle.LabelHook],
			model.LifecycleEvent(labels[lifecycle.LabelHookEvent]))
	default:
		return name
	}
}

func (b *serviceBackend) Start(ctx context.Context, id string) error {
	return b.svc.Start(ctx, pman.StartRequest{IDOrName: id})
}

func (b *serviceBackend) Stop(ctx context.Context, id string) error {
	res, err := b.svc.Stop(ctx, pman.StopRequest{Targets: []string{id}})
	if err != nil {
		return err
	}
	return firstStopErr(res)
}

func (b *serviceBackend) Restart(ctx context.Context, id string) error {
	res, err := b.svc.Restart(ctx, pman.RestartRequest{Targets: []string{id}})
	if err != nil {
		return err
	}
	return firstRestartErr(res)
}

func (b *serviceBackend) Remove(ctx context.Context, id string, force bool) error {
	res, err := b.svc.Remove(ctx, pman.RemoveRequest{Targets: []string{id}, Force: force})
	if err != nil {
		return err
	}
	return firstRemoveErr(res)
}

// Events subscribes to the local event-log tail and emits a coalesced change
// signal per record.
func (b *serviceBackend) Events(ctx context.Context) (tui.EventStream, error) {
	sub, err := b.svc.Events(ctx, pman.EventsRequest{})
	if err != nil {
		return nil, err
	}
	es := &eventStream{sub: sub, ch: make(chan tui.EventSignal, 1)}
	go es.pump()
	return es, nil
}

type eventStream struct {
	sub *pman.EventsSubscription
	ch  chan tui.EventSignal
}

func (e *eventStream) pump() {
	defer close(e.ch)
	for rec := range e.sub.Records() {
		sig := tui.EventSignal{}
		if rec.Err != nil {
			sig.Err = rec.Err
		}
		select {
		case e.ch <- sig:
		default:
		}
	}
}

func (e *eventStream) Signals() <-chan tui.EventSignal { return e.ch }
func (e *eventStream) Close() error                    { return e.sub.Close() }

// WatchRuntimeState subscribes to one command's monitor runtime-state stream:
// the monitor answers with a snapshot and then pushes on change, until it
// leaves an active state and the channel closes.
func (b *serviceBackend) WatchRuntimeState(
	ctx context.Context,
	id string,
) (tui.RuntimeStateStream, error) {
	sub, err := b.svc.WatchRuntimeState(ctx, id)
	if err != nil {
		return nil, err
	}
	rs := &runtimeStateStream{
		sub:  sub,
		ch:   make(chan tui.RuntimeStateUpdate, 16),
		done: make(chan struct{}),
	}
	go rs.pump()
	return rs, nil
}

// Unlike eventStream, which may drop a coalesced re-list cue, every runtime
// state carries what a row renders — so the pump parks on a full channel like
// logStream's and lets Close unblock it, rather than dropping the push that
// would have corrected the row.
type runtimeStateStream struct {
	sub       *pman.RuntimeStateSubscription
	ch        chan tui.RuntimeStateUpdate
	done      chan struct{}
	closeOnce sync.Once
}

func (r *runtimeStateStream) pump() {
	defer close(r.ch)
	for rec := range r.sub.Records() {
		update := tui.RuntimeStateUpdate{
			State: tui.RuntimeStateView{
				Title:      rec.State.Title,
				Status:     rec.State.Status,
				Detail:     rec.State.Detail,
				BellUnread: rec.State.BellUnread,
			},
			Err: rec.Err,
		}
		select {
		case r.ch <- update:
		case <-r.done:
			return
		}
	}
}

func (r *runtimeStateStream) Updates() <-chan tui.RuntimeStateUpdate { return r.ch }

func (r *runtimeStateStream) Close() error {
	r.closeOnce.Do(func() { close(r.done) })
	return r.sub.Close()
}

// Logs opens a sticky Tail+Follow reader and streams its lines. Sticky keeps
// the preview live across command restarts: when the running instance exits, a
// meta line records it and the reader resumes on the next start — so the
// preview keeps showing live output without the user re-selecting the command
// (a plain Follow reader would stop at the first exit and never reconnect).
func (b *serviceBackend) Logs(ctx context.Context, id string, tail int) (tui.LogStream, error) {
	rdr, err := b.svc.Logs(ctx, pman.LogsRequest{IDOrName: id, Tail: tail, Sticky: true})
	if err != nil {
		return nil, err
	}
	ls := &logStream{rdr: rdr, ch: make(chan tui.LogLine, 64), done: make(chan struct{})}
	go ls.pump()
	return ls, nil
}

type logStream struct {
	rdr       logdriver.Reader
	ch        chan tui.LogLine
	done      chan struct{}
	closeOnce sync.Once
}

func (l *logStream) pump() {
	defer close(l.ch)
	for rec := range l.rdr.Records() {
		line := tui.LogLine{}
		if rec.Err != nil {
			line.Err = rec.Err
		} else {
			line.Text = string(rec.Line.Line)
		}
		select {
		case l.ch <- line:
		case <-l.done:
			return
		}
	}
}

func (l *logStream) Lines() <-chan tui.LogLine { return l.ch }

func (l *logStream) Close() error {
	l.closeOnce.Do(func() { close(l.done) })
	return l.rdr.Close()
}

// RawView opens a read-only attach session and streams its raw stdout (the
// monitor replays scrollback then follows live). It only ever calls Recv, never
// SendStdin/Resize, so the previewed command and any concurrent interactive
// attach are unaffected. Close releases the session, unblocking the pump.
func (b *serviceBackend) RawView(ctx context.Context, id string) (tui.RawStream, error) {
	session, err := b.svc.OpenAttachSession(ctx, id)
	if err != nil {
		return nil, err
	}
	rs := &rawStream{
		session: session,
		ch:      make(chan tui.RawChunk, 64),
		done:    make(chan struct{}),
	}
	go rs.pump()
	return rs, nil
}

type rawStream struct {
	session   *pman.Session
	ch        chan tui.RawChunk
	done      chan struct{}
	closeOnce sync.Once
}

func (r *rawStream) pump() {
	defer close(r.ch)
	for {
		m, err := r.session.RecvMessage()
		if err != nil {
			// io.EOF (the command exited or the stream ended) is a clean close:
			// the consumer observes the channel closing, keeping the last frame.
			if errors.Is(err, io.EOF) {
				return
			}
			select {
			case r.ch <- tui.RawChunk{Err: err}:
			case <-r.done:
			}
			return
		}
		chunk := tui.RawChunk{Bytes: m.Stdout}
		if m.Resize {
			chunk = tui.RawChunk{Resize: &tui.RawSize{Rows: m.Rows, Cols: m.Cols}}
		}
		select {
		case r.ch <- chunk:
		case <-r.done:
			return
		}
	}
}

func (r *rawStream) Chunks() <-chan tui.RawChunk { return r.ch }

func (r *rawStream) Close() error {
	r.closeOnce.Do(func() { close(r.done) })
	return r.session.Close()
}

// Attach opens an attach session and hands the terminal to cli.Attach directly
// (not the sticky Cobra path), so detach returns control to the TUI.
func (b *serviceBackend) Attach(ctx context.Context, id string) (string, error) {
	session, err := b.svc.OpenAttachSession(ctx, id)
	if err != nil {
		return "", err
	}

	// Registered before the cancels below so it runs after them: defers are
	// LIFO, and the forwarding goroutines only exit once attachCtx is done and
	// cancelreader has released a Read in flight on os.Stdin.
	var wg sync.WaitGroup
	defer wg.Wait()

	attachCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// The stdin controller reads os.Stdin through a cancelable reader:
	// canceling it on return stops reading os.Stdin entirely, leaving no
	// goroutine racing the TUI's input reader after detach. The stdout
	// controller writes os.Stdout directly and never closes it (the TUI
	// keeps using it after attach returns).
	cr, err := cancelreader.NewReader(os.Stdin)
	if err != nil {
		return "", err
	}
	defer cr.Cancel()

	stdinPipe := iopipe.NewReader(cr)
	stdoutPipe := iopipe.NewWriter(os.Stdout)
	wg.Go(func() { stdinPipe.Run(attachCtx) })
	wg.Go(func() { stdoutPipe.Run(attachCtx) })

	opts := AttachOptions{
		Stdin:      os.Stdin,
		Stdout:     os.Stdout,
		StdinPipe:  stdinPipe,
		StdoutPipe: stdoutPipe,
		DetachKeys: DefaultDetachKeys,
	}
	err = Attach(attachCtx, session, opts)
	switch {
	case err == nil:
		return tui.AttachDetached, nil
	case errors.Is(err, ErrRemoteEOF):
		return tui.AttachExited, nil
	default:
		return "", err
	}
}

func firstStopErr(res []pman.StopResult) error {
	for _, r := range res {
		if r.Err != nil {
			return r.Err
		}
	}
	return nil
}

func firstRestartErr(res []pman.RestartResult) error {
	for _, r := range res {
		if r.Err != nil {
			return r.Err
		}
	}
	return nil
}

func firstRemoveErr(res []pman.RemoveResult) error {
	for _, r := range res {
		if r.Err != nil {
			return r.Err
		}
	}
	return nil
}
