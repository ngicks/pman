package ghosttyvt

import (
	"bytes"
	"encoding/binary"
	"fmt"

	"github.com/ngicks/pman/libghostty-vt-go/internal/vtwasm"
)

// The constants mirror include/ghostty/vt/*.h. TestAbiMatchesLibrary checks
// the struct offsets against the description the library exports.

const (
	optWritePty             = 2
	optBell                 = 3
	optTitleChanged         = 6
	optPwdChanged           = 26
	optScrollbackMaxBytes   = 28
	optScrollbackMaxLines   = 29
	optDesktopNotification  = 30
	optContinuationMaxBytes = 32
)

const (
	dataCols           = 1
	dataRows           = 2
	dataCursorX        = 3
	dataCursorY        = 4
	dataActiveScreen   = 6
	dataCursorVisible  = 7
	dataTitle          = 12
	dataPwd            = 13
	dataScrollbackRows = 15
)

const (
	cellDataContentTag   = 2
	cellDataWide         = 3
	cellDataHasHyperlink = 7
	cellDataColorPalette = 10
	cellDataColorRgb     = 11
)

const (
	cellContentBgPalette = 2
	cellContentBgRgb     = 3
)

const (
	cellWideWide       = 1
	cellWideSpacerTail = 2
)

const (
	formatterOptEmit      = 1
	formatterOptUnwrap    = 2
	formatterOptTrim      = 3
	formatterOptSelection = 4
	formatterOptExtras    = 5
	formatterExtrasAll    = 0xfff
)

const (
	resultSuccess    = 0
	resultOutOfSpace = -3

	screenAlternate = 1
	pointTagActive  = 0
	pointTagScreen  = 2
)

const (
	pointSize    = 24
	pointXOffset = 8
	pointYOffset = 12

	selectionStartOffset     = 0
	selectionEndOffset       = 8
	selectionRectangleOffset = 16

	styleForegroundOffset     = 0
	styleBackgroundOffset     = 4
	styleUnderlineColorOffset = 8
	styleFlagsOffset          = 12

	notificationTitleOffset = 0
	notificationBodyOffset  = 8

	stringLenOffset = 4

	writerFuncOffset     = 0
	writerUserdataOffset = 4
)

// The scratch block holds call arguments and results. A selection and a point
// are live at the same time, and so are a grid reference and a result.
const (
	scratchPointOffset  = 32
	scratchResultOffset = scratchPointOffset + pointSize
	scratchSize         = scratchResultOffset + 16
)

// instance is one copy of the library and its linear memory.
type instance struct {
	mod *vtwasm.Module
}

func newInstance() *instance { return &instance{mod: vtwasm.New()} }

// bytes returns a view of module memory. Any call into the module may move
// the memory, so a view must not outlive the next call.
func (l *instance) bytes(p, n uint32) []byte {
	return (*l.mod.Xmemory().Slice())[p:][:n:n]
}

func (l *instance) copyOut(p, n uint32) []byte {
	return bytes.Clone(l.bytes(p, n))
}

func (l *instance) uint16(p uint32) uint16 { return binary.LittleEndian.Uint16(l.bytes(p, 2)) }
func (l *instance) uint32(p uint32) uint32 { return binary.LittleEndian.Uint32(l.bytes(p, 4)) }
func (l *instance) uint64(p uint32) uint64 { return binary.LittleEndian.Uint64(l.bytes(p, 8)) }

func (l *instance) putUint16(p uint32, v uint16) { binary.LittleEndian.PutUint16(l.bytes(p, 2), v) }
func (l *instance) putUint32(p, v uint32)        { binary.LittleEndian.PutUint32(l.bytes(p, 4), v) }

func (l *instance) putBool(p uint32, v bool) {
	var b byte
	if v {
		b = 1
	}
	l.bytes(p, 1)[0] = b
}

// str reads the GhosttyString at p.
func (l *instance) str(p uint32) string {
	return string(l.bytes(l.uint32(p), l.uint32(p+stringLenOffset)))
}

func (l *instance) alloc(n uint32) (uint32, error) {
	p := uint32(l.mod.Xghostty_wasm_alloc(int32(n)))
	if p == 0 {
		return 0, fmt.Errorf("ghostty_wasm_alloc: out of memory allocating %d bytes", n)
	}
	return p, nil
}

func (l *instance) free(p, n uint32) { l.mod.Xghostty_wasm_free(int32(p), int32(n)) }

// addFunc makes fn callable by the module and returns its C function pointer.
// The type of fn must match the C signature with every pointer and integer up
// to 32 bits as int32; a mismatch traps when the library calls it.
func (l *instance) addFunc(fn any) uint32 {
	table := l.mod.X__indirect_function_table()
	*table = append(*table, fn)
	return uint32(len(*table) - 1)
}

// removeLastFunc undoes the most recent addFunc.
func (l *instance) removeLastFunc() {
	table := l.mod.X__indirect_function_table()
	*table = (*table)[:len(*table)-1]
}

func (l *instance) newTerminal(out uint32, cols, rows int) (uint32, error) {
	err := check("ghostty_terminal_new",
		l.mod.Xghostty_terminal_new(0, int32(out), int32(cols), int32(rows)))
	if err != nil {
		return 0, err
	}
	return l.uint32(out), nil
}

func (l *instance) newFormatter(out, terminal uint32) (uint32, error) {
	err := check("ghostty_formatter_terminal_new",
		l.mod.Xghostty_formatter_terminal_new(0, int32(out), int32(terminal)))
	if err != nil {
		return 0, err
	}
	return l.uint32(out), nil
}

func (l *instance) runFormatter(scratch, formatter uint32) (string, error) {
	outPtr, outLen := scratch, scratch+4
	err := check("ghostty_formatter_format_alloc", l.mod.Xghostty_formatter_format_alloc(
		int32(formatter), 0, int32(outPtr), int32(outLen)))
	if err != nil {
		return "", err
	}
	p, n := l.uint32(outPtr), l.uint32(outLen)
	s := string(l.bytes(p, n))
	l.mod.Xghostty_free(0, int32(p), int32(n))
	return s, nil
}

func (t *Terminal) set(opt int32, value uint32) error {
	return check("ghostty_terminal_set",
		t.lib.mod.Xghostty_terminal_set(int32(t.handle), opt, int32(value)))
}

// mustGet panics on failure, which do reports as a trap: reading a known
// property of a live terminal cannot fail otherwise.
func (t *Terminal) mustGet(data int32) uint32 {
	p := t.scratch + scratchResultOffset
	err := check("ghostty_terminal_get",
		t.lib.mod.Xghostty_terminal_get(int32(t.handle), data, int32(p)))
	if err != nil {
		panic(err)
	}
	return p
}

func (t *Terminal) mustGetBool(
	data int32,
) bool {
	return t.lib.bytes(t.mustGet(data), 1)[0] != 0
}
func (t *Terminal) mustGetUint16(data int32) int    { return int(t.lib.uint16(t.mustGet(data))) }
func (t *Terminal) mustGetUint32(data int32) uint32 { return t.lib.uint32(t.mustGet(data)) }
func (t *Terminal) mustGetString(data int32) string { return t.lib.str(t.mustGet(data)) }

var resultNames = map[int32]string{
	-1:               "out of memory",
	-2:               "invalid value",
	resultOutOfSpace: "out of space",
	-4:               "no value",
	-5:               "i/o error",
	-6:               "limit exceeded",
	-7:               "rejected",
	-8:               "unsupported",
}

func check(op string, result int32) error {
	if result == resultSuccess {
		return nil
	}
	name, ok := resultNames[result]
	if !ok {
		name = fmt.Sprintf("unknown result %d", result)
	}
	return fmt.Errorf("%s: %s", op, name)
}
