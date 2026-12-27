package monitor

import (
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ngicks/pman/common/model"
	ghosttyvt "github.com/ngicks/pman/libghostty-vt-go"
)

// notificationEvent is a desktop notification a command asked for through
// OSC 9 or OSC 777.
type notificationEvent struct {
	Title string
	Body  string
	At    time.Time
}

// reportedStatus is the vocabulary a command uses to report its own progress
// (D12). It is set through the status RPCs, not parsed out of the output.
type reportedStatus string

const (
	reportedStatusNone    reportedStatus = ""
	reportedStatusWorking reportedStatus = "working"
	reportedStatusWaiting reportedStatus = "waiting"
	reportedStatusDone    reportedStatus = "done"
)

// runtimeSnapshot is a consistent copy of a command's latched runtime state.
// Gen changes whenever any other field does, so a consumer woken by a
// coalesced change signal can tell a real update from a spurious wake.
type runtimeSnapshot struct {
	Gen          uint64
	Title        string
	TitleSet     bool
	Cwd          string
	CwdSet       bool
	Status       reportedStatus
	Detail       string
	BellUnread   bool
	Notification *notificationEvent
}

// runtimeView is the part of a snapshot that goes on the wire. Comparing views
// instead of Gen keeps changes a consumer cannot see (a notification, a repeat)
// from costing a stream message.
type runtimeView struct {
	Title string
	// Cwd is the latched OSC 7 payload parsed into a filesystem path - see
	// cwdPath for why the two forms differ.
	Cwd        string
	Status     reportedStatus
	Detail     string
	BellUnread bool
}

func (s runtimeSnapshot) view() runtimeView {
	return runtimeView{
		Title:      s.Title,
		Cwd:        cwdPath(s.Cwd),
		Status:     s.Status,
		Detail:     s.Detail,
		BellUnread: s.BellUnread,
	}
}

// commandRuntimeState holds what a TTY command reports about itself through its
// own output: window title, working directory, unread bell, and the latest
// desktop notification.
// It lives only in memory and only for the current run - Monitor.runOnce resets
// it, so a restarted command never shows the previous run's title or bell.
//
// The latch methods run inside emulator callbacks, which fire from screenTracker.feed
// while Monitor.logCommandOutput holds outputMu. Nothing reachable from them may
// take outputMu or re-enter the emulator: mu is a leaf lock, and the change
// signal is sent after mu is released so the callback never holds two locks.
// Readers (snapshot, subscribeChange) take mu / the broadcaster's lock only,
// never outputMu.
type commandRuntimeState struct {
	mu         sync.Mutex
	gen        uint64
	title      string
	titleSet   bool
	cwd        string
	cwdSet     bool
	status     reportedStatus
	detail     string
	bellUnread bool
	notif      *notificationEvent
	// attached counts live Attach streams, pairing attachBegin with attachEnd.
	// It is not per-run state: an attach survives a restart, so reset leaves it
	// alone.
	attached int

	changes *broadcaster[struct{}]
	// dispatchHook hands a captured sequence to the hook dispatcher. It is
	// called from the latch path, so it must only enqueue - see hookDispatcher.
	dispatchHook func(hookEvent)
}

func newCommandRuntimeState() *commandRuntimeState {
	return &commandRuntimeState{changes: newBroadcaster[struct{}]()}
}

// setHookSink installs the hook dispatch sink. The monitor calls it once,
// before the state observes any output, so no lock guards it.
func (s *commandRuntimeState) setHookSink(dispatch func(hookEvent)) {
	s.dispatchHook = dispatch
}

func (s *commandRuntimeState) emitHook(ev hookEvent) {
	if s.dispatchHook == nil {
		return
	}
	s.dispatchHook(ev)
}

// terminalHandlers returns the emulator callbacks that feed s. Passthrough to
// attached viewers happens on the byte path, which the emulator does not gate.
func (s *commandRuntimeState) terminalHandlers() ghosttyvt.Handlers {
	return ghosttyvt.Handlers{
		Bell:  s.latchBell,
		Title: s.latchTitle,
		WorkingDir: func(dir string) {
			// OSC 9;9 and OSC 1337 carry a bare path. Shells send them on every
			// prompt, often next to an OSC 7. The latch holds an OSC 7 payload,
			// which an attach replays as such, so the path becomes one.
			if strings.HasPrefix(dir, "/") {
				dir = cwdURL(dir)
			}
			s.latchCwd(dir)
		},
		Notification: func(n ghosttyvt.Notification) {
			// The emulator reports `OSC 9 ;` too, which says nothing.
			if n != (ghosttyvt.Notification{}) {
				s.latchNotification(n.Title, n.Body)
			}
		},
	}
}

// snapshot returns the current state. The returned notification is never
// mutated in place - a new one replaces the pointer.
func (s *commandRuntimeState) snapshot() runtimeSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return runtimeSnapshot{
		Gen:          s.gen,
		Title:        s.title,
		TitleSet:     s.titleSet,
		Cwd:          s.cwd,
		CwdSet:       s.cwdSet,
		Status:       s.status,
		Detail:       s.detail,
		BellUnread:   s.bellUnread,
		Notification: s.notif,
	}
}

// subscribeChange returns a wake channel and its unsubscribe function. The
// channel carries wakes, not values: a woken consumer reads snapshot for the
// current state, so a dropped wake on a full channel loses nothing.
func (s *commandRuntimeState) subscribeChange() (<-chan struct{}, func()) {
	return s.changes.Subscribe()
}

// sanitizeTermString makes a string captured from raw terminal bytes safe to
// store. The emulator hands over OSC 7 and OSC 9 payloads as the command wrote
// them, and it cuts a title at 1024 bytes even mid-rune. One invalid latched
// string would fail the encoding of every Status / WatchRuntimeState response,
// which readers render as no runtime state at all: every column goes dark, not
// just the title. Sanitizing at the latch covers the wire, the hook dispatcher
// and any future consumer at once; the replacement rune keeps a mangled string
// visible instead of silently dropping it.
func sanitizeTermString(s string) string {
	return strings.ToValidUTF8(s, "�")
}

// latchTitle records the window title. The hook fires on a real change only: a
// shell retitles on every prompt, and a title is a value, not an occurrence.
// titleSet distinguishes an explicit empty title from no title sequence, so a
// new attach can faithfully clear a viewer's pre-existing title.
func (s *commandRuntimeState) latchTitle(title string) {
	title = sanitizeTermString(title)
	changed := s.mutate(func() bool {
		if s.titleSet && s.title == title {
			return false
		}
		s.titleSet = true
		s.title = title
		return true
	})
	if changed {
		s.emitHook(hookEvent{Kind: model.HookEventTitle, Title: title})
	}
}

// latchCwd records the working directory an OSC 7 reports. Like a title it is a
// value, not an occurrence - a shell re-emits it on every prompt - so only a
// real change counts, and cwdSet separates an explicitly empty payload from a
// command that never reported one.
//
// The payload is kept verbatim, host part and all (`file://host/path`): a later
// re-emit to an attached viewer has to reproduce the bytes the command sent, so
// there is nothing to gain from parsing it here and a round-trip to lose. The
// wire view parses its own copy - see cwdPath.
func (s *commandRuntimeState) latchCwd(payload string) {
	payload = sanitizeTermString(payload)
	s.mutate(func() bool {
		if s.cwdSet && s.cwd == payload {
			return false
		}
		s.cwdSet = true
		s.cwd = payload
		return true
	})
}

// seedCwd latches the command's configured working directory as the run's
// baseline, so a command that never emits OSC 7 - a pipe-wired one cannot, it
// has no emulator - still reports where it was started from. It goes through
// the same latch as a real report, so the child's first OSC 7 simply replaces
// it. An empty directory seeds nothing: reporting the bare `file://localhost`
// a blank path encodes to would be worse than reporting nothing.
func (s *commandRuntimeState) seedCwd(dir string) {
	if dir == "" {
		return
	}
	s.latchCwd(cwdURL(dir))
}

// cwdURL encodes a directory the way an OSC 7 payload carries one,
// `file://localhost/path`, percent-encoding what the path needs. localhost is
// the host a path on this machine takes.
func cwdURL(dir string) string {
	u := url.URL{Scheme: "file", Host: "localhost", Path: dir}
	return u.String()
}

// cwdPath decodes an OSC 7 payload into the filesystem path readers want. The
// two forms exist because the latch and the wire want different things: an
// attach replay has to re-emit the payload byte-exactly, so the raw URL stays
// in the latch, while a reader of inspect or status wants a path it can hand to
// a file API or print in a column - not `file://localhost/home/me/my%20project`.
// The view boundary is where that conversion belongs: it happens once per
// snapshot rather than once per reader, and no reader has to know an OSC 7
// payload is a URL at all.
//
// The host is dropped: OSC 7 uses it to say which machine the path is on, and a
// monitor only ever reports its own. Anything that is not a file URL - a bare
// path, some other scheme, a payload that does not parse - yields "" rather
// than a guess; the replay still re-emits it verbatim, so nothing is lost but
// the column.
func cwdPath(payload string) string {
	u, err := url.Parse(payload)
	if err != nil || u.Scheme != "file" {
		return ""
	}
	// The latch sanitized the payload, but percent-decoding can mint fresh
	// invalid UTF-8 out of clean ASCII (`%ff`), and one invalid string fails
	// proto marshaling of the whole runtime-state response - see the
	// sanitizeTermString comment above.
	if !utf8.ValidString(u.Path) {
		return ""
	}
	// A non-opaque file URL's path is already absolute or empty, so there is
	// nothing further to normalize.
	return u.Path
}

// latchBell marks the bell unread. It latches even while a viewer is attached:
// D11 reads "read" as "I actually looked at that command", and a stream that
// has been open for hours is not a look - a mux dashboard pane runs
// `pman attach` for its whole lifetime, and the monitor cannot see which pane
// is on screen. Opening the attach is the look, which is why attachBegin
// clears; a bell ringing after it is news again. Suppressing the latch for the
// length of the stream instead made the badge dead for every dashboarded
// command. Selection-level clearing (D22) is the switcher's, not the monitor's.
// The hook fires per bell either way: a repeat while already unread changes no
// state but is still a bell.
func (s *commandRuntimeState) latchBell() {
	s.mutate(func() bool {
		if s.bellUnread {
			return false
		}
		s.bellUnread = true
		return true
	})
	s.emitHook(hookEvent{Kind: model.HookEventBell})
}

// latchNotification records the newest notification. Every notification is an
// event of its own, so a repeat of an identical one still counts as a change.
func (s *commandRuntimeState) latchNotification(title, body string) {
	title, body = sanitizeTermString(title), sanitizeTermString(body)
	now := time.Now()
	s.mutate(func() bool {
		s.notif = &notificationEvent{Title: title, Body: body, At: now}
		return true
	})
	s.emitHook(hookEvent{Kind: model.HookEventNotification, Title: title, Body: body})
}

// clearBellLocked marks the bell read. Opening an attach is the only thing that
// reads a bell inside the monitor (D11), so there is no standalone dismiss;
// clearing on project selection (D22) belongs to the switcher, which is the only
// side that knows what is actually on screen.
func (s *commandRuntimeState) clearBellLocked() bool {
	if !s.bellUnread {
		return false
	}
	s.bellUnread = false
	return true
}

// attachBegin records a viewer looking at the command and clears the bell:
// opening an attach is what reads its bell (D11). It reads once, at the open -
// see latchBell for why the stream staying open afterwards does not keep
// reading. Every caller must pair it with attachEnd.
func (s *commandRuntimeState) attachBegin() {
	s.mutate(func() bool {
		s.attached++
		return s.clearBellLocked()
	})
}

func (s *commandRuntimeState) attachEnd() {
	s.mutate(func() bool {
		if s.attached > 0 {
			s.attached--
		}
		return false
	})
}

// setReport records the status the command reports about itself, replacing both
// fields at once so a report never mixes a new status with a stale detail.
func (s *commandRuntimeState) setReport(status reportedStatus, detail string) {
	s.mutate(func() bool {
		if s.status == status && s.detail == detail {
			return false
		}
		s.status, s.detail = status, detail
		return true
	})
}

// clearReport drops the reported status.
func (s *commandRuntimeState) clearReport() {
	s.setReport(reportedStatusNone, "")
}

// reset drops the state so the next run starts clean. The reported status goes
// with it (D13): a stale "working" on a process that has since restarted is
// worse than no status at all.
func (s *commandRuntimeState) reset() {
	s.mutate(func() bool {
		if !s.titleSet && !s.cwdSet && s.status == reportedStatusNone && s.detail == "" &&
			!s.bellUnread && s.notif == nil {
			return false
		}
		s.title, s.status, s.detail, s.bellUnread, s.notif = "", reportedStatusNone, "", false, nil
		s.titleSet = false
		s.cwd, s.cwdSet = "", false
		return true
	})
}

// mutate applies fn under mu, bumping the generation and waking subscribers
// when fn reports an actual change. The wake is sent after mu is released.
// It returns what fn reported.
func (s *commandRuntimeState) mutate(fn func() bool) bool {
	s.mu.Lock()
	changed := fn()
	if changed {
		s.gen++
	}
	s.mu.Unlock()
	if changed {
		s.changes.Send(struct{}{})
	}
	return changed
}
