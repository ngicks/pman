package tui

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/charmbracelet/x/ansi"
	"github.com/ngicks/pman/common/logdriver"
	"github.com/ngicks/pman/common/model"
	"github.com/ngicks/pman/pmancli/pman/tui/internal/core"
)

// previewMaxLines caps the in-memory preview buffer.
const previewMaxLines = 5000

// rawRefreshInterval throttles terminal-view repaints. Raw bytes are drained
// into the emulator off the update loop; the frame is repainted on this fixed
// cadence instead of once per chunk, so a high-rate live program cannot pin the
// Update/View loop (which starves keypresses and tears frames).
const rawRefreshInterval = 80 * time.Millisecond

// Default terminal-view emulator size used until the command's real PTY size
// arrives as the first attach resize report.
const (
	defaultPreviewCols = 80
	defaultPreviewRows = 24
)

// --- events / debounced re-list --------------------------------------------

func (m Model) subscribeEventsCmd() tea.Cmd { return core.SubscribeCmd(m.bgCtx(), m.backend) }

func (m Model) onEventsSubscribed(msg core.EventsSubscribedMsg) (tea.Model, tea.Cmd) {
	if msg.Err != nil {
		m.status = fmt.Sprintf("events: %v", msg.Err)
		return m, nil
	}
	m.events = msg.Stream
	return m, core.WaitEventCmd(msg.Stream)
}

func (m Model) onEventSignal(msg core.EventSignalMsg) (tea.Model, tea.Cmd) {
	if msg.Closed {
		m.events = nil
		return m, nil // subscription ended; stop waiting
	}
	if msg.Err != nil {
		// Surface event-tail errors without closing the TUI; keep listening.
		m.status = fmt.Sprintf("events: %v", msg.Err)
		return m, core.WaitEventCmd(m.events)
	}
	// A lifecycle change occurred: bump the debounce generation and schedule a
	// re-list, while continuing to listen for further events.
	m.reloadGen++
	return m, tea.Batch(core.WaitEventCmd(m.events), core.DebounceCmd(m.reloadGen))
}

func (m Model) onReloadTick(msg core.ReloadTickMsg) (tea.Model, tea.Cmd) {
	if msg.Gen != m.reloadGen {
		return m, nil // a newer event arrived; let the latest tick win
	}
	return m, tea.Batch(m.loadCommandsCmd(), m.loadProjectsCmd())
}

// --- live runtime state -----------------------------------------------------

// runtimeWatchReadyMsg arms the merged runtime-state receive. Init hands the
// arming over as a message so the receive — which only returns when a monitor
// pushes — is started from an Update arm, the same shape the event
// subscription has (SubscribeCmd → EventsSubscribedMsg → WaitEventCmd).
type runtimeWatchReadyMsg struct{}

func armRuntimeWatchCmd() tea.Cmd {
	return func() tea.Msg { return runtimeWatchReadyMsg{} }
}

// onRuntimeUpdate folds one pushed runtime state into the model and rearms the
// receive. The watcher's own close is the one message that ends the loop: with
// no id there is no stream left to hear from.
func (m Model) onRuntimeUpdate(msg core.RuntimeUpdateMsg) (tea.Model, tea.Cmd) {
	switch {
	case msg.Closed && msg.ID == "":
		return m, nil
	case msg.Closed:
		// One command's monitor left an active state. Its row keeps what it last
		// showed until the lifecycle re-list corrects it, and only a later
		// Reconcile that still lists the command live redials.
		return m, core.WaitRuntimeUpdateCmd(m.watcher)
	case msg.Err != nil:
		// A monitor that stopped answering is not the user's problem: the row
		// stays as it was, exactly as it does for a monitor that was never
		// dialable, and the stream's close follows this error.
		return m, core.WaitRuntimeUpdateCmd(m.watcher)
	}
	m.applyRuntimeState(msg.ID, msg.State)
	return m, core.WaitRuntimeUpdateCmd(m.watcher)
}

// applyRuntimeState caches a pushed view and patches its row in place. An
// update for a command the list no longer shows with a live monitor is
// dropped, cache included: it was buffered before the watcher dropped the
// stream, and caching it again would outlive the eviction that already ran.
func (m *Model) applyRuntimeState(id string, v core.RuntimeStateView) {
	row := m.liveRow(id)
	if row == nil {
		return
	}
	m.runtime[id] = v
	applyRuntimeView(row, v)
}

// liveRow returns the row for id when the list has it in a state whose monitor
// serves a runtime-state stream, and nil otherwise.
func (m *Model) liveRow(id string) *core.CommandRow {
	for gi := range m.commands.groups {
		cmds := m.commands.groups[gi].Commands
		for ci := range cmds {
			if cmds[ci].ID != id {
				continue
			}
			if !liveMonitor(cmds[ci].State) {
				return nil
			}
			return &cmds[ci]
		}
	}
	return nil
}

// mergeRuntime lays the cached pushes over freshly grouped rows: a list load
// carries none, so without this a re-list would blank every title until each
// monitor pushed again.
//
// The same walk is what bounds the cache — it holds only ids the list still
// shows with a live monitor. Sweeping against the list rather than against the
// ids the reconcile dropped is what forgets a command whose stream ended on its
// own: the watcher drops such a stream itself, so no later reconcile names it,
// and a run that came back would otherwise be painted with the last run's words
// (D13) until its first push.
func (m *Model) mergeRuntime(groups []core.ProjectGroup) {
	live := make(map[string]struct{}, len(m.runtime))
	for gi := range groups {
		cmds := groups[gi].Commands
		for ci := range cmds {
			if !liveMonitor(cmds[ci].State) {
				continue
			}
			live[cmds[ci].ID] = struct{}{}
			if v, ok := m.runtime[cmds[ci].ID]; ok {
				applyRuntimeView(&cmds[ci], v)
			}
		}
	}
	maps.DeleteFunc(m.runtime, func(id string, _ core.RuntimeStateView) bool {
		_, ok := live[id]
		return !ok
	})
}

// liveMonitor reports whether a row's state is one whose monitor serves a
// runtime-state stream — the model's own copy of what the watcher subscribes
// by, and the one predicate the cache is kept against.
func liveMonitor(state model.EventType) bool {
	return state == model.EventTypeStarting || state == model.EventTypeRunning
}

// applyRuntimeView writes a pushed view onto a row: the four fields a command
// reports about itself, and nothing the store speaks for.
func applyRuntimeView(row *core.CommandRow, v core.RuntimeStateView) {
	row.Title = v.Title
	row.Status = v.Status
	row.Detail = v.Detail
	row.Bell = v.BellUnread
}

// --- preview ----------------------------------------------------------------

type previewOpenedMsg struct {
	cmdID  string
	stream LogStream
	err    error
}

type previewLineMsg struct {
	cmdID  string
	line   string
	err    error
	closed bool
}

// reconcilePreview ensures the preview reflects the currently selected command,
// starting or cancelling the live log reader as needed. It returns a command to
// open a new reader, or nil when nothing changed.
func (m *Model) reconcilePreview() tea.Cmd {
	if m.active != TabCommands {
		return nil // preview is a Commands-tab concern; leave it as-is
	}
	c, ok := m.commands.selectedCommand()
	if !ok {
		m.stopPreview()
		m.commands.preview = previewState{status: previewEmpty}
		return nil
	}
	if m.commands.preview.cmdID == c.ID {
		return nil // already showing/loading this command; leave its reader alone
	}
	m.stopPreview()
	// Terminal-view mode: a running, TTY-backed command has a faithful raw PTY
	// stream, so render it through a vt emulator. Everything else (exited, or a
	// non-TTY log-only command) falls back to the sanitized log text below. A
	// crashed emulator (termPreviewDisabled) makes every command fall back too.
	if c.State == model.EventTypeRunning && c.Tty && !m.termPreviewDisabled {
		m.commands.preview = previewState{cmdID: c.ID, status: previewLoading, terminal: true}
		return m.openRawCmd(c.ID)
	}
	if c.LogDriver == logdriver.DriverNone {
		m.commands.preview = previewState{cmdID: c.ID, status: previewNoStorage}
		return nil
	}
	m.commands.preview = previewState{cmdID: c.ID, status: previewLoading}
	return m.openPreviewCmd(c.ID)
}

// stopPreview cancels the active follow reader and/or raw terminal stream, if
// any, and drops the emulator. The caller reassigns preview afterward.
func (m *Model) stopPreview() {
	if m.commands.preview.stream != nil {
		_ = m.commands.preview.stream.Close()
		m.commands.preview.stream = nil
	}
	if m.commands.preview.raw != nil {
		// Close off the update loop: a raw stream wraps an attach session, whose
		// Close tears down a control connection and can block. Closing unblocks
		// the drain goroutine (its Recv errors / Chunks() closes); the orphaned
		// emulator is then GC'd.
		closeRawAsync(m.commands.preview.raw)
		m.commands.preview.raw = nil
	}
	m.commands.preview.term = nil
	m.commands.preview.streaming = false
}

// closeRawAsync releases a raw attach stream off the update loop so a blocking
// Close can never stall bubbletea's Update/View goroutine. Each
// opened stream is closed exactly once (the underlying Close is idempotent).
func closeRawAsync(s RawStream) {
	go func(s RawStream) { _ = s.Close() }(s)
}

// previewTail sizes the snapshot to ~2x the preview viewport so small scrolls
// and resizes do not immediately re-read logs.
func (m Model) previewTail() int {
	viewport := m.height - 5
	if viewport < 1 {
		viewport = 20
	}
	return max(viewport*2, 50)
}

func (m Model) openPreviewCmd(id string) tea.Cmd {
	backend := m.backend
	ctx := m.bgCtx()
	tail := m.previewTail()
	return func() tea.Msg {
		stream, err := backend.Logs(ctx, id, tail)
		return previewOpenedMsg{cmdID: id, stream: stream, err: err}
	}
}

func readLineCmd(stream LogStream, id string) tea.Cmd {
	return func() tea.Msg {
		line, ok := <-stream.Lines()
		if !ok {
			return previewLineMsg{cmdID: id, closed: true}
		}
		return previewLineMsg{cmdID: id, line: line.Text, err: line.Err}
	}
}

func (m Model) onPreviewOpened(msg previewOpenedMsg) (tea.Model, tea.Cmd) {
	if msg.cmdID != m.commands.preview.cmdID {
		// Selection moved on; discard this stale reader.
		if msg.stream != nil {
			_ = msg.stream.Close()
		}
		return m, nil
	}
	if msg.err != nil {
		m.commands.preview.status = previewError
		m.commands.preview.errMsg = msg.err.Error()
		return m, nil
	}
	// A duplicate open for the same id (selection bounce A→B→A) can leave an
	// earlier reader in flight; close it before overwriting so its pump
	// goroutine and log reader are released.
	if m.commands.preview.stream != nil {
		_ = m.commands.preview.stream.Close()
	}
	m.commands.preview.stream = msg.stream
	return m, readLineCmd(msg.stream, msg.cmdID)
}

func (m Model) onPreviewLine(msg previewLineMsg) (tea.Model, tea.Cmd) {
	if msg.cmdID != m.commands.preview.cmdID {
		return m, nil // stale reader for a previously selected command
	}
	if msg.closed {
		return m, nil // reader finished; stop pulling
	}
	if msg.err != nil {
		m.commands.preview.status = previewError
		m.commands.preview.errMsg = msg.err.Error()
		return m, nil
	}
	p := &m.commands.preview
	if p.status != previewOK {
		p.status = previewOK
		p.lines = nil
	}
	p.lines = append(p.lines, sanitizePreviewLine(msg.line))
	if len(p.lines) > previewMaxLines {
		p.lines = p.lines[len(p.lines)-previewMaxLines:]
	}
	return m, readLineCmd(p.stream, msg.cmdID)
}

// --- terminal-view preview (vt emulator over a raw attach stream) -----------

type rawOpenedMsg struct {
	cmdID  string
	stream RawStream
	err    error
}

// rawTickMsg drives the throttled terminal-view repaint cadence. It carries the
// (cmdID, gen) of the loop that scheduled it so a stale tick from a superseded
// preview (fast A→B→A navigation) is ignored rather than spawning a duplicate
// repaint loop.
type rawTickMsg struct {
	cmdID string
	gen   int
}

// rawClosedMsg reports that the background drain finished: the raw stream's
// channel closed (command exited / detached) or yielded an error. It carries
// (cmdID, gen) so a close for a superseded preview is ignored.
type rawClosedMsg struct {
	cmdID string
	gen   int
	err   error // wraps errPreviewTermCrashed when the emulator failed
}

func (m Model) openRawCmd(id string) tea.Cmd {
	backend := m.backend
	ctx := m.bgCtx()
	return func() tea.Msg {
		stream, err := backend.RawView(ctx, id)
		return rawOpenedMsg{cmdID: id, stream: stream, err: err}
	}
}

// drainRawCmd pumps the whole raw stream into the shared emulator off the update
// loop: bytes never touch the bubbletea message loop. It returns a single
// rawClosedMsg when the stream channel closes or errors, or when the emulator
// crashes.
func drainRawCmd(term *previewTerm, stream RawStream, id string, gen int) tea.Cmd {
	return func() tea.Msg {
		for chunk := range stream.Chunks() {
			err := chunk.Err
			switch {
			case err != nil:
			case chunk.Resize != nil:
				if chunk.Resize.Cols > 0 && chunk.Resize.Rows > 0 {
					err = term.Resize(chunk.Resize.Cols, chunk.Resize.Rows)
				}
			case len(chunk.Bytes) > 0:
				err = term.Write(chunk.Bytes)
			}
			if err != nil {
				return rawClosedMsg{cmdID: id, gen: gen, err: err}
			}
		}
		return rawClosedMsg{cmdID: id, gen: gen}
	}
}

// rawTickCmd schedules the next throttled repaint for the (cmdID, gen) loop.
func rawTickCmd(id string, gen int) tea.Cmd {
	return tea.Tick(rawRefreshInterval, func(time.Time) tea.Msg {
		return rawTickMsg{cmdID: id, gen: gen}
	})
}

func (m Model) onRawOpened(msg rawOpenedMsg) (tea.Model, tea.Cmd) {
	if msg.cmdID != m.commands.preview.cmdID {
		// Selection moved on; discard this stale stream off the update loop.
		if msg.stream != nil {
			closeRawAsync(msg.stream)
		}
		return m, nil
	}
	if msg.err != nil {
		m.commands.preview.status = previewError
		m.commands.preview.errMsg = msg.err.Error()
		return m, nil
	}
	p := &m.commands.preview
	// A duplicate open for the same id (selection bounce A→B→A) can leave an
	// earlier stream in flight; close it (off the update loop) before overwriting
	// so its drain goroutine and attach session are released.
	if p.raw != nil {
		closeRawAsync(p.raw)
	}
	// Create the emulator at a default size; the command's real PTY size arrives
	// as the first resize chunk over the raw stream and resizes it (D9: the
	// remote PTY is never touched).
	term, err := newPreviewTerm(defaultPreviewCols, defaultPreviewRows)
	p.term = term
	p.raw = msg.stream
	if err != nil {
		return m.dropTermPreview(err)
	}
	p.status = previewOK
	p.streaming = true
	// Bump the monotonic generation so a tick/close from any superseded loop is
	// recognised as stale and dropped.
	m.previewGen++
	p.gen = m.previewGen
	// Start the background drain and the first repaint tick together: the drain
	// feeds the emulator continuously while the tick repaints it on a fixed
	// cadence, decoupling render frequency from the byte rate.
	return m, tea.Batch(
		drainRawCmd(term, msg.stream, msg.cmdID, p.gen),
		rawTickCmd(msg.cmdID, p.gen),
	)
}

func (m Model) onRawTick(msg rawTickMsg) (tea.Model, tea.Cmd) {
	p := m.commands.preview
	if msg.cmdID != p.cmdID || msg.gen != p.gen || !p.streaming {
		return m, nil // a newer preview took over, or the stream closed; stop ticking
	}
	// Probe the render on the Update goroutine: a crash that only a render causes
	// cannot be handled in View (value receiver).
	if p.term != nil {
		if _, err := p.term.Render(); err != nil {
			return m.dropTermPreview(err)
		}
	}
	// The repaint is otherwise implicit: bubbletea renders after this Update and
	// renderPreview reads term.Render(). Keep the cadence for this preview.
	return m, rawTickCmd(msg.cmdID, msg.gen)
}

// dropTermPreview falls back to the sanitized log preview for the rest of the
// session after the emulator crashed on a command's output, and tells the user
// why the preview changed.
func (m Model) dropTermPreview(err error) (tea.Model, tea.Cmd) {
	m.termPreviewDisabled = true
	m.status = fmt.Sprintf("previews show logs until pman tui restarts: %v", err)
	m.stopPreview()
	m.commands.preview = previewState{}
	return m, (&m).reconcilePreview()
}

func (m Model) onRawClosed(msg rawClosedMsg) (tea.Model, tea.Cmd) {
	if msg.cmdID != m.commands.preview.cmdID || msg.gen != m.commands.preview.gen {
		return m, nil // stale stream for a superseded preview
	}
	if errors.Is(msg.err, errPreviewTermCrashed) {
		return m.dropTermPreview(msg.err)
	}
	if msg.err != nil {
		m.commands.preview.status = previewError
		m.commands.preview.errMsg = msg.err.Error()
		return m, nil
	}
	// Command exited / stream ended: stop the repaint tick and keep the last
	// rendered frame. The raw stream stays set so stopPreview releases the attach
	// session when the selection finally moves off this command.
	m.commands.preview.streaming = false
	return m, nil
}

// renderPreviewTerm renders the current emulator frame as preview lines. Each
// line is terminated with an SGR reset, because cropping to the pane may cut off
// the one it ends with.
func (m Model) renderPreviewTerm() []string {
	if m.commands.preview.term == nil {
		return nil
	}
	lines, err := m.commands.preview.term.Render()
	if err != nil {
		return []string{"(terminal preview unavailable)"}
	}
	for i := range lines {
		lines[i] += ansi.ResetStyle
	}
	return lines
}

// --- attach handoff ---------------------------------------------------------

type attachDoneMsg struct {
	name    string
	outcome string
	err     error
}

// attachExec adapts an in-process attach call to tea.ExecCommand so bubbletea
// releases the terminal for the duration of the attach. The std streams set by
// bubbletea are ignored: cli.Attach operates on the real os.Stdin/os.Stdout
// descriptors via the backend.
type attachExec struct {
	run func() error
}

func (a attachExec) Run() error          { return a.run() }
func (a attachExec) SetStdin(io.Reader)  {}
func (a attachExec) SetStdout(io.Writer) {}
func (a attachExec) SetStderr(io.Writer) {}

// startAttach builds the tea.Exec command that hands the terminal to the attach
// session and reports the result back as an attachDoneMsg.
func (m Model) startAttach(id, name string) tea.Cmd {
	backend := m.backend
	ctx := m.bgCtx()
	var outcome string
	exec := attachExec{run: func() error {
		o, err := backend.Attach(ctx, id)
		outcome = o
		return err
	}}
	return tea.Exec(exec, func(err error) tea.Msg {
		return attachDoneMsg{name: name, outcome: outcome, err: err}
	})
}

func (m Model) onAttachDone(msg attachDoneMsg) (tea.Model, tea.Cmd) {
	switch {
	case msg.err != nil:
		m.status = fmt.Sprintf("attach %s: %v", msg.name, msg.err)
	case msg.outcome == AttachExited:
		m.status = fmt.Sprintf("%s exited", msg.name)
	default:
		m.status = fmt.Sprintf("detached from %s", msg.name)
	}
	// Redraw cleanly, re-query terminal size, and refresh after the handoff.
	return m, tea.Batch(tea.ClearScreen, tea.RequestWindowSize, m.loadCommandsCmd())
}
