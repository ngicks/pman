package tui

import (
	"errors"
	"fmt"
	"sync"

	ghosttyvt "github.com/ngicks/pman/libghostty-vt-go"
)

// errPreviewTermCrashed marks a failure of the emulator behind the terminal
// preview. The emulator stays unusable after it.
var errPreviewTermCrashed = errors.New("terminal emulator crashed")

// previewEmulator is the part of [ghosttyvt.Terminal] the preview uses.
type previewEmulator interface {
	Write(p []byte) (int, error)
	Resize(cols, rows int) error
	Size() (cols, rows int, err error)
	RenderRows(r ghosttyvt.RowRange, opt ghosttyvt.RenderOption) ([]string, error)
}

// previewTerm shares an emulator between the goroutine that drains the attach
// stream and the update loop that renders it. Every error it returns wraps
// errPreviewTermCrashed.
type previewTerm struct {
	mu  sync.Mutex
	emu previewEmulator
	err error
}

// newPreviewTerm keeps no scrollback, because the preview shows the screen
// alone. It handles no query either: the preview never sends input to the
// command.
func newPreviewTerm(cols, rows int) (*previewTerm, error) {
	emu, err := ghosttyvt.New(ghosttyvt.TerminalOption{
		Cols: cols, Rows: rows,
		// The TUI measures the rendered lines by cluster too.
		GraphemeClusters: true,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errPreviewTermCrashed, err)
	}
	return &previewTerm{emu: emu}, nil
}

func (t *previewTerm) Write(p []byte) error {
	return t.do(func() error {
		_, err := t.emu.Write(p)
		return err
	})
}

func (t *previewTerm) Resize(cols, rows int) error {
	return t.do(func() error { return t.emu.Resize(cols, rows) })
}

// Render returns the screen, one self-contained styled string per row.
func (t *previewTerm) Render() ([]string, error) {
	var lines []string
	err := t.do(func() error {
		_, rows, err := t.emu.Size()
		if err != nil {
			return err
		}
		lines, err = t.emu.RenderRows(
			ghosttyvt.RowRange{Last: rows - 1}, ghosttyvt.RenderOption{Escapes: true})
		return err
	})
	return lines, err
}

func (t *previewTerm) do(f func() error) (err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.err != nil {
		return t.err
	}
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
		if err != nil {
			t.err = fmt.Errorf("%w: %w", errPreviewTermCrashed, err)
			err = t.err
		}
	}()
	return f()
}
