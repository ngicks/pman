// Package ghosttyvt is a terminal emulator backed by libghostty-vt.
//
// The library runs as Go code translated from its WebAssembly build, so the
// package needs neither cgo nor a WebAssembly runtime.
package ghosttyvt

import (
	"errors"
	"fmt"
	"math"
)

var (
	// ErrClosed reports a call on a closed Terminal.
	ErrClosed = errors.New("ghosttyvt: terminal closed")
	// ErrTrapped reports a crash inside the library. The Terminal it came
	// from stays unusable, because the crash may have left its memory
	// inconsistent.
	ErrTrapped = errors.New("ghosttyvt: library trapped")
	// ErrInvalidArgument reports a size, position or range the terminal
	// cannot have.
	ErrInvalidArgument = errors.New("ghosttyvt: invalid argument")
)

// TerminalOption configures New.
type TerminalOption struct {
	Cols, Rows int
	// Scrollback limits the lines kept above the screen. 0 keeps none.
	//
	// The library stores history in blocks of about 45,000 cells, 570 lines
	// at 80 columns, and frees a whole block when the history passes the
	// limit. Up to one block less than Scrollback may therefore remain. A
	// limit smaller than a block keeps up to one block.
	Scrollback int
	// GraphemeClusters starts the terminal with mode 2027 set: the characters
	// of a cluster, such as a flag or a joined emoji, share the cells of one
	// character. The program can change the mode, and a full reset clears it.
	GraphemeClusters bool
	Handlers         Handlers
}

// Handlers receives what the program in the terminal asks for. A nil field
// ignores the request.
//
// Handlers run on the goroutine calling Write or Resize, in input order,
// after the terminal has processed the whole input. They may call methods of
// the Terminal.
type Handlers struct {
	Bell func()
	// Title receives the title set by OSC 0 or OSC 2.
	Title func(title string)
	// WorkingDir receives the payload of OSC 7, OSC 9;9 or OSC 1337
	// CurrentDir as the program sent it. For OSC 7 that is a file:// URI.
	WorkingDir func(dir string)
	// Notification receives desktop notifications sent with OSC 9 or OSC 777.
	Notification func(n Notification)
	// Reply receives the answers to terminal queries. The caller writes them
	// to the input of the program.
	Reply func(p []byte)
}

// Notification is a desktop notification request. Title is empty for OSC 9.
type Notification struct {
	Title, Body string
}

// Terminal is one emulated terminal. Every Terminal owns a separate copy of
// the library with its own memory, so different Terminals can be used
// concurrently. A single Terminal is not safe for concurrent use.
type Terminal struct {
	lib      *instance
	handle   uint32
	input    uint32
	scratch  uint32
	handlers Handlers
	pending  []func()
	err      error
}

// inputSize bounds the module memory that input occupies.
const inputSize = 64 << 10

// New creates a terminal. Close releases its memory.
func New(opt TerminalOption) (*Terminal, error) {
	if err := validateSize(opt.Cols, opt.Rows); err != nil {
		return nil, err
	}
	if opt.Scrollback < 0 || opt.Scrollback > math.MaxInt32 {
		return nil, fmt.Errorf("%w: scrollback %d", ErrInvalidArgument, opt.Scrollback)
	}
	t := &Terminal{lib: newInstance(), handlers: opt.Handlers}
	if err := t.do(func() error { return t.init(opt) }); err != nil {
		return nil, fmt.Errorf("creating terminal: %w", err)
	}
	if opt.GraphemeClusters {
		if _, err := t.Write([]byte("\x1b[?2027h")); err != nil {
			return nil, fmt.Errorf("creating terminal: %w", err)
		}
	}
	return t, nil
}

func validateSize(cols, rows int) error {
	if cols < 1 || cols > math.MaxUint16 || rows < 1 || rows > math.MaxUint16 {
		return fmt.Errorf("%w: size %dx%d", ErrInvalidArgument, cols, rows)
	}
	return nil
}

func (t *Terminal) init(opt TerminalOption) error {
	if err := t.allocBuffers(); err != nil {
		return err
	}
	var err error
	if t.handle, err = t.lib.newTerminal(t.scratch, opt.Cols, opt.Rows); err != nil {
		return err
	}
	if err := t.setScrollback(uint32(opt.Scrollback)); err != nil {
		return err
	}
	t.lib.putUint32(t.scratch, maxContinuation)
	if err := t.set(optContinuationMaxBytes, t.scratch); err != nil {
		return err
	}
	return t.registerHandlers()
}

func (t *Terminal) allocBuffers() error {
	var err error
	if t.scratch, err = t.lib.alloc(scratchSize); err != nil {
		return err
	}
	t.input, err = t.lib.alloc(inputSize)
	return err
}

// setScrollback also lifts the byte limit when lines are kept: the library
// stops at whichever limit it reaches first, and its default byte limit holds
// a single block.
func (t *Terminal) setScrollback(lines uint32) error {
	maxBytes := uint32(math.MaxUint32)
	if lines == 0 {
		maxBytes = 0
	}
	t.lib.putUint32(t.scratch, maxBytes)
	if err := t.set(optScrollbackMaxBytes, t.scratch); err != nil {
		return err
	}
	t.lib.putUint32(t.scratch, lines)
	return t.set(optScrollbackMaxLines, t.scratch)
}

// registerHandlers installs callbacks that only copy their arguments. The
// library must not be reentered while it parses, so the handlers run later.
func (t *Terminal) registerHandlers() error {
	h := t.handlers
	register := func(opt int32, fn any) error {
		return t.set(opt, t.lib.addFunc(fn))
	}
	if h.Bell != nil {
		err := register(optBell, func(_, _ int32) { t.enqueue(h.Bell) })
		if err != nil {
			return err
		}
	}
	if h.Title != nil {
		err := register(optTitleChanged, func(_, _ int32) {
			title := t.mustGetString(dataTitle)
			t.enqueue(func() { h.Title(title) })
		})
		if err != nil {
			return err
		}
	}
	if h.WorkingDir != nil {
		err := register(optPwdChanged, func(_, _ int32) {
			dir := t.mustGetString(dataPwd)
			t.enqueue(func() { h.WorkingDir(dir) })
		})
		if err != nil {
			return err
		}
	}
	if h.Notification != nil {
		err := register(optDesktopNotification, func(_, _, p int32) {
			n := Notification{
				Title: t.lib.str(uint32(p) + notificationTitleOffset),
				Body:  t.lib.str(uint32(p) + notificationBodyOffset),
			}
			t.enqueue(func() { h.Notification(n) })
		})
		if err != nil {
			return err
		}
	}
	if h.Reply != nil {
		err := register(optWritePty, func(_, _, p, n int32) {
			reply := t.lib.copyOut(uint32(p), uint32(n))
			t.enqueue(func() { h.Reply(reply) })
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (t *Terminal) enqueue(f func()) { t.pending = append(t.pending, f) }

func (t *Terminal) dispatch() {
	pending := t.pending
	t.pending = nil
	for _, f := range pending {
		f()
	}
}

// Write feeds program output to the terminal. Sequences and UTF-8 characters
// may be split across calls. Malformed input is no error.
func (t *Terminal) Write(p []byte) (int, error) {
	var n int
	err := t.do(func() error {
		for n < len(p) {
			c := copy(t.lib.bytes(t.input, inputSize), p[n:])
			t.lib.mod.Xghostty_terminal_vt_write(int32(t.handle), int32(t.input), int32(c))
			n += c
		}
		return nil
	})
	t.dispatch()
	return n, err
}

// Resize changes the size. Wrapped lines of the main screen reflow; the
// alternate screen does not.
func (t *Terminal) Resize(cols, rows int) error {
	if err := validateSize(cols, rows); err != nil {
		return err
	}
	err := t.do(func() error {
		return check("ghostty_terminal_resize", t.lib.mod.Xghostty_terminal_resize(
			int32(t.handle), int32(cols), int32(rows), 0, 0))
	})
	t.dispatch()
	return err
}

// Reset does a full reset (RIS): it clears the screen, the scrollback and
// every mode.
func (t *Terminal) Reset() error {
	return t.do(func() error {
		t.lib.mod.Xghostty_terminal_reset(int32(t.handle))
		return nil
	})
}

// Close releases the terminal. Closing twice is no error.
func (t *Terminal) Close() error {
	if errors.Is(t.err, ErrClosed) {
		return nil
	}
	// The instance is garbage once unreferenced, so nothing in it is freed
	// one by one.
	t.lib = nil
	t.pending = nil
	t.err = ErrClosed
	return nil
}

// do runs f, which calls into the library, and turns a trap into an error.
func (t *Terminal) do(f func() error) (err error) {
	if t.err != nil {
		return t.err
	}
	defer func() {
		if r := recover(); r != nil {
			t.err = fmt.Errorf("%w: %v", ErrTrapped, r)
			t.pending = nil
			err = t.err
		}
	}()
	return f()
}
