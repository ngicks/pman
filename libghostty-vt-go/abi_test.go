package ghosttyvt

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"math"
	"testing"

	"gotest.tools/v3/assert"
)

type abiField struct {
	Offset uint32 `json:"offset"`
}

type abiType struct {
	Size   uint32              `json:"size"`
	Fields map[string]abiField `json:"fields"`
}

type abiDescription struct {
	Types map[string]abiType `json:"types"`
}

func TestAbiMatchesLibrary(t *testing.T) {
	l := newInstance()
	p := uint32(l.mod.Xghostty_type_json())
	raw, _, ok := bytes.Cut((*l.mod.Xmemory().Slice())[p:], []byte{0})
	assert.Assert(t, ok)
	var abi abiDescription
	assert.NilError(t, json.Unmarshal(raw, &abi))

	coordinate := abi.Types["GhosttyPointCoordinate"]
	point := abi.Types["GhosttyPoint"]
	assert.Equal(t, point.Size, uint32(pointSize))
	value := point.Fields["value"].Offset
	assert.Equal(t, value+coordinate.Fields["x"].Offset, uint32(pointXOffset))
	assert.Equal(t, value+coordinate.Fields["y"].Offset, uint32(pointYOffset))

	for _, tc := range []struct {
		typ, field string
		want       uint32
	}{
		{"GhosttySelection", "start", selectionStartOffset},
		{"GhosttySelection", "end", selectionEndOffset},
		{"GhosttySelection", "rectangle", selectionRectangleOffset},
		{"GhosttyStyle", "fg_color", styleForegroundOffset},
		{"GhosttyStyle", "bg_color", styleBackgroundOffset},
		{"GhosttyStyle", "underline_color", styleUnderlineColorOffset},
		{"GhosttyStyle", "flags", styleFlagsOffset},
		{"GhosttyTerminalDesktopNotification", "title", notificationTitleOffset},
		{"GhosttyTerminalDesktopNotification", "body", notificationBodyOffset},
		{"GhosttyString", "len", stringLenOffset},
		{"GhosttyWriter", "write", writerFuncOffset},
		{"GhosttyWriter", "userdata", writerUserdataOffset},
	} {
		f, ok := abi.Types[tc.typ].Fields[tc.field]
		assert.Assert(t, ok, "%s.%s", tc.typ, tc.field)
		assert.Equal(t, f.Offset, tc.want, "%s.%s", tc.typ, tc.field)
	}

	assert.Assert(t, abi.Types["GhosttySelection"].Size <= scratchPointOffset)
	assert.Assert(t, abi.Types["GhosttyStyle"].Size <= scratchSize-scratchResultOffset)
}

func TestFreedTerminalsLeaveNoMemoryBehind(t *testing.T) {
	l := newInstance()
	cycle := func() {
		term := &Terminal{lib: l}
		assert.NilError(t, term.init(TerminalOption{Cols: 80, Rows: 24, Scrollback: 1000}))
		_, err := term.Write(bytes.Repeat([]byte("\x1b[31m日本 text\x1b]2;title\x07\r\n"), 2000))
		assert.NilError(t, err)
		_, err = term.Text()
		assert.NilError(t, err)
		_, err = term.Row(0)
		assert.NilError(t, err)
		l.mod.Xghostty_terminal_free(int32(term.handle))
		l.free(term.input, inputSize)
		l.free(term.scratch, scratchSize)
	}
	for range 5 {
		cycle()
	}
	want := len(*l.mod.Xmemory().Slice())
	for range 200 {
		cycle()
	}
	assert.Equal(t, len(*l.mod.Xmemory().Slice()), want)
}

func TestReadingLeavesNoMemoryBehind(t *testing.T) {
	term, err := New(TerminalOption{Cols: 80, Rows: 24})
	assert.NilError(t, err)
	_, err = term.Write([]byte("\x1b]8;;https://example.com\x07e\u0301 link\x1b]8;;\x07"))
	assert.NilError(t, err)
	read := func() {
		_, err := term.Format(FormatOption{Format: FormatVt, RestoreState: true})
		assert.NilError(t, err)
		_, err = term.Row(0)
		assert.NilError(t, err)
		_, err = term.lib.encodeSnapshot(term.scratch, term.handle)
		assert.NilError(t, err)
	}
	read()
	want := len(*term.lib.mod.Xmemory().Slice())
	wantFuncs := len(*term.lib.mod.X__indirect_function_table())
	for range 2000 {
		read()
	}
	assert.Equal(t, len(*term.lib.mod.Xmemory().Slice()), want)
	assert.Equal(t, len(*term.lib.mod.X__indirect_function_table()), wantFuncs)
}

func TestTrapDisablesTerminal(t *testing.T) {
	term, err := New(TerminalOption{Cols: 10, Rows: 2})
	assert.NilError(t, err)
	term.handle = math.MaxUint32 - 15
	_, err = term.Write([]byte("x"))
	assert.ErrorIs(t, err, ErrTrapped)
	_, err = term.Text()
	assert.Assert(t, errors.Is(err, ErrTrapped))
	assert.NilError(t, term.Close())
}
