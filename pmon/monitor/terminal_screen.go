package monitor

import (
	"bytes"
	"errors"
	"fmt"

	"github.com/charmbracelet/x/ansi"

	ghosttyvt "github.com/ngicks/pman/libghostty-vt-go"
)

var (
	errScreenUnavailable = errors.New("terminal screen unavailable")
	errNoAltScreen       = errors.New("no alternate screen")
)

// screenScrollback makes the emulator keep at least 10,000 lines of history.
// The emulator drops history in blocks of about 45,000 cells, so what is left
// after a drop falls short of the limit by up to one block: 4,500 lines on a
// screen of 10 columns, and fewer on a wider one.
const screenScrollback = 15_000

// screenTracker preserves a TTY command's current screen after raw scrollback
// rotates. An emulator crash disables it, and callers fall back to raw
// scrollback. Terminal queries stay unanswered here: the terminal of an
// attached viewer receives them too and answers.
//
// The emulator is not safe for concurrent use, so callers hold the monitor's
// output mutex for every method, close included.
type screenTracker struct {
	term    *ghosttyvt.Terminal
	healthy bool
	// onCrash receives the error that disabled the tracker, at most once.
	onCrash func(error)
}

// newScreenTracker uses cols and rows as PTY dimensions. If either is
// nonpositive, both reset to their defaults.
// The emulator doubles as the capture point for the run's runtime state: it
// reports to st, which must not be nil. onCrash runs under the caller's output
// mutex and may be nil.
func newScreenTracker(
	cols, rows int, st *commandRuntimeState, onCrash func(error),
) *screenTracker {
	if cols <= 0 || rows <= 0 {
		cols, rows = int(defaultPtyCols), int(defaultPtyRows)
	}
	t := &screenTracker{healthy: true, onCrash: onCrash}
	var err error
	t.term, err = ghosttyvt.New(ghosttyvt.TerminalOption{
		Cols:       cols,
		Rows:       rows,
		Scrollback: screenScrollback,
		// Programs that measure text by cluster would otherwise find their
		// cursor in another column here than in the viewer's terminal.
		GraphemeClusters: true,
		Handlers:         st.terminalHandlers(),
	})
	if err != nil {
		t.crash(err)
	}
	return t
}

// feed applies a raw command-output chunk. A nil or unhealthy receiver and
// empty data are ignored; an emulator crash marks the tracker unhealthy.
func (t *screenTracker) feed(data []byte) {
	if t == nil || !t.healthy || len(data) == 0 {
		return
	}
	t.must(func() error {
		_, err := t.term.Write(data)
		return err
	})
}

// resize applies new PTY dimensions. A nil or unhealthy receiver and
// nonpositive dimensions are ignored; an emulator crash marks the tracker unhealthy.
func (t *screenTracker) resize(cols, rows int) {
	if t == nil || !t.healthy || cols <= 0 || rows <= 0 {
		return
	}
	t.must(func() error { return t.term.Resize(cols, rows) })
}

// snapshot returns a self-contained repaint. A nil or unhealthy receiver
// returns nil; an emulator crash marks the tracker unhealthy and returns nil.
func (t *screenTracker) snapshot() []byte {
	if t == nil || !t.healthy {
		return nil
	}
	var out []byte
	if !t.must(func() (err error) {
		out, err = t.repaint()
		return err
	}) {
		return nil
	}
	return out
}

func (t *screenTracker) repaint() ([]byte, error) {
	_, rows, err := t.term.Size()
	if err != nil {
		return nil, err
	}
	lines, err := t.term.RenderRows(
		ghosttyvt.RowRange{Last: rows - 1}, ghosttyvt.RenderOption{Escapes: true})
	if err != nil {
		return nil, err
	}
	alt, err := t.term.AltScreen()
	if err != nil {
		return nil, err
	}
	cursor, err := t.term.Cursor()
	if err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	if alt {
		// Preserve alternate-screen leave semantics for interactive clients.
		buf.WriteString("\x1b[?1049h")
	}
	buf.WriteString("\x1b[2J") // erase the whole screen before repainting
	for i, line := range lines {
		// Absolute positions prevent full-width rows from reflowing.
		fmt.Fprintf(&buf, "\x1b[%d;1H%s%s", i+1, ansi.ResetStyle, line)
	}
	fmt.Fprintf(&buf, "\x1b[%d;%dH%s", cursor.Y+1, cursor.X+1, ansi.ResetStyle)
	return buf.Bytes(), nil
}

// captureOptions selects what capture renders.
// Range values share one index space: 0 is the topmost visible row, rows-1 the
// bottommost, and -1 the newest history line.
type captureOptions struct {
	escapes                bool
	altScreen              bool
	quiet                  bool
	preserveTrailingSpaces bool
	start                  int
	startSet               bool
	startWholeHistory      bool
	end                    int
	endSet                 bool
	endWholeScreen         bool
}

// reachesHistory reports whether the range may include lines above the screen.
func (o captureOptions) reachesHistory() bool {
	return o.startWholeHistory || o.startSet && o.start < 0 || o.endSet && o.end < 0
}

// capture renders bare lines joined by "\n", unlike snapshot's repaint: no
// erase, no cursor addressing, so any sub-range pastes as-is. Callers must
// already hold the monitor's output mutex; capture locks nothing itself.
//
// A nil or unhealthy receiver returns errScreenUnavailable, and an emulator
// crash marks the tracker unhealthy and returns the same. Asking for the
// alternate screen while it is inactive returns errNoAltScreen unless quiet is
// set, in which case the capture is empty. While the alternate screen is
// active but not requested, the visible rows are the alternate screen's while
// history stays the main screen's.
func (t *screenTracker) capture(opts captureOptions) ([]byte, error) {
	if t == nil || !t.healthy {
		return nil, fmt.Errorf("capture: %w", errScreenUnavailable)
	}
	var out []byte
	err := t.guard(func() error {
		var err error
		out, err = t.captureLines(opts)
		return err
	})
	switch {
	case !t.healthy:
		return nil, fmt.Errorf("capture: %w: %w", errScreenUnavailable, err)
	case err != nil:
		return nil, fmt.Errorf("capture: %w", err)
	}
	return out, nil
}

func (t *screenTracker) captureLines(opts captureOptions) ([]byte, error) {
	alt, err := t.term.AltScreen()
	if err != nil {
		return nil, err
	}
	if opts.altScreen && !alt {
		if opts.quiet {
			return nil, nil
		}
		return nil, errNoAltScreen
	}
	_, rows, err := t.term.Size()
	if err != nil {
		return nil, err
	}

	history, histLen := t.term, 0
	if !opts.altScreen && opts.reachesHistory() {
		if alt {
			if history, err = mainScreen(t.term); err != nil {
				return nil, err
			}
			defer history.Close()
		}
		if histLen, err = history.ScrollbackRows(); err != nil {
			return nil, err
		}
	}

	start, end := captureRange(opts, histLen, rows)
	var buf bytes.Buffer
	if err := captureRows(&buf, history, start, min(end, -1), opts); err != nil {
		return nil, err
	}
	if err := captureRows(&buf, t.term, max(start, 0), end, opts); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// mainScreen returns a copy of term that shows the main screen. The emulator
// reads the active screen only, and switching term itself would disturb it.
func mainScreen(term *ghosttyvt.Terminal) (*ghosttyvt.Terminal, error) {
	clone, err := term.Clone()
	if err != nil {
		return nil, fmt.Errorf("copying the main screen: %w", err)
	}
	// CAN ends a sequence the command has not finished yet.
	if _, err := clone.Write([]byte("\x18\x1b[?1047l")); err != nil {
		return nil, errors.Join(err, clone.Close())
	}
	return clone, nil
}

// captureRows writes rows start to end of term, or nothing when end is before
// start.
func captureRows(
	buf *bytes.Buffer, term *ghosttyvt.Terminal, start, end int, opts captureOptions,
) error {
	if end < start {
		return nil
	}
	lines, err := term.RenderRows(
		ghosttyvt.RowRange{First: start, Last: end},
		ghosttyvt.RenderOption{Escapes: opts.escapes, Pad: opts.preserveTrailingSpaces})
	if err != nil {
		return err
	}
	for _, line := range lines {
		if opts.escapes && line != "" {
			line = ansi.ResetStyle + line + ansi.ResetStyle
		}
		buf.WriteString(line)
		buf.WriteByte('\n')
	}
	return nil
}

// captureRange clamps the requested range to the lines that exist rather
// than rejecting it.
func captureRange(opts captureOptions, histLen, rows int) (start, end int) {
	first, last := -histLen, rows-1
	clamp := func(v int) int { return min(max(v, first), last) }

	start = 0
	switch {
	case opts.startWholeHistory:
		start = first
	case opts.startSet:
		start = clamp(opts.start)
	}
	end = last
	if opts.endSet && !opts.endWholeScreen {
		end = clamp(opts.end)
	}
	return start, end
}

// close releases the emulator. A nil receiver is a no-op.
func (t *screenTracker) close() {
	if t == nil {
		return
	}
	t.healthy = false
	if t.term != nil {
		_ = t.term.Close()
	}
}

// must is guard for uses that have no caller to report an error to. A mirror
// that missed one no longer matches the terminal, so any error disables it.
func (t *screenTracker) must(f func() error) bool {
	err := t.guard(f)
	if err != nil && t.healthy {
		t.crash(err)
	}
	return err == nil
}

// guard runs f, which uses the emulator, and disables the tracker when the
// emulator crashes. A panic comes from the callbacks, because the emulator
// turns its own into ErrTrapped.
func (t *screenTracker) guard(f func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("terminal emulator panicked: %v", r)
			t.crash(err)
		}
	}()
	err = f()
	if errors.Is(err, ghosttyvt.ErrTrapped) {
		t.crash(err)
	}
	return err
}

func (t *screenTracker) crash(err error) {
	t.close()
	if t.onCrash != nil {
		t.onCrash(err)
	}
}
