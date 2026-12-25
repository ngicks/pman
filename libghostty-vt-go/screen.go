package ghosttyvt

import (
	"fmt"
)

// Format selects the output of Terminal.Format.
type Format int32

const (
	FormatPlain Format = iota
	// FormatVt keeps colours, attributes and hyperlinks as escape sequences.
	FormatVt
	FormatHtml
)

// FormatOption selects what Terminal.Format renders. Its zero value renders
// the visible screen as plain text.
type FormatOption struct {
	Format Format
	// Rows limits the output. nil selects the visible screen.
	Rows *RowRange
	// Unwrap joins the rows of a line that wrapped at the right edge.
	Unwrap bool
	// KeepTrailingSpaces keeps the spaces a program wrote at the end of rows.
	KeepTrailingSpaces bool
	// RestoreState makes FormatVt output also restore the modes, the cursor,
	// the palette, the scrolling region, the working directory and the
	// keyboard state.
	RestoreState bool
}

// RowRange is an inclusive range of rows. Row 0 is the topmost visible row,
// and row -1 is the newest scrollback line.
type RowRange struct {
	First, Last int
}

// Cursor is the cursor position, counted from 0 at the top left.
type Cursor struct {
	X, Y    int
	Visible bool
}

// Cell is one column of a row.
type Cell struct {
	// Content is the grapheme cluster shown in the cell, or empty.
	Content string
	// Width is 2 for a wide character and 0 for the column it covers.
	Width     int
	Style     Style
	Hyperlink string
}

// Style is the look of a cell.
type Style struct {
	Foreground, Background, UnderlineColor Color
	Attributes                             Attributes
	Underline                              Underline
}

// ColorKind tells which fields of a Color are set.
type ColorKind uint8

const (
	// ColorDefault is the default colour of the terminal.
	ColorDefault ColorKind = iota
	ColorPalette
	ColorRgb
)

// Color is a cell colour.
type Color struct {
	Kind    ColorKind
	Index   uint8
	R, G, B uint8
}

// Attributes is a set of text attributes.
type Attributes uint8

const (
	AttributeBold Attributes = 1 << iota
	AttributeItalic
	AttributeFaint
	AttributeBlink
	AttributeInverse
	AttributeInvisible
	AttributeStrikethrough
	AttributeOverline
)

// Underline is an underline style.
type Underline uint8

const (
	UnderlineNone Underline = iota
	UnderlineSingle
	UnderlineDouble
	UnderlineCurly
	UnderlineDotted
	UnderlineDashed
)

// Text returns the visible screen as plain text without trailing spaces and
// trailing blank rows.
func (t *Terminal) Text() (string, error) {
	return t.Format(FormatOption{})
}

// Format renders rows of the active screen. The output has no trailing blank
// rows, so it can hold fewer lines than the requested range.
func (t *Terminal) Format(opt FormatOption) (string, error) {
	var out string
	err := t.do(func() error {
		var err error
		out, err = t.format(opt)
		return err
	})
	return out, err
}

func (t *Terminal) format(opt FormatOption) (string, error) {
	rows := RowRange{Last: t.mustGetUint16(dataRows) - 1}
	if opt.Rows != nil {
		rows = *opt.Rows
	}
	if rows.First > rows.Last {
		return "", fmt.Errorf("%w: rows %d to %d", ErrInvalidArgument, rows.First, rows.Last)
	}
	lib, scratch := t.lib, t.scratch
	formatter, err := lib.newFormatter(scratch, t.handle)
	if err != nil {
		return "", err
	}
	defer lib.mod.Xghostty_formatter_free(int32(formatter))

	set := func(opt int32) error {
		return check("ghostty_formatter_set",
			lib.mod.Xghostty_formatter_set(int32(formatter), opt, int32(scratch)))
	}
	lib.putUint32(scratch, uint32(opt.Format))
	if err := set(formatterOptEmit); err != nil {
		return "", err
	}
	lib.putBool(scratch, opt.Unwrap)
	if err := set(formatterOptUnwrap); err != nil {
		return "", err
	}
	lib.putBool(scratch, !opt.KeepTrailingSpaces)
	if err := set(formatterOptTrim); err != nil {
		return "", err
	}
	var extras uint32
	if opt.RestoreState {
		extras = formatterExtrasAll
	}
	lib.putUint32(scratch, extras)
	if err := set(formatterOptExtras); err != nil {
		return "", err
	}

	// A resolved reference stays valid here because nothing below changes
	// the terminal.
	if err := t.gridRef(0, rows.First, scratch+selectionStartOffset); err != nil {
		return "", err
	}
	lastCol := t.mustGetUint16(dataCols) - 1
	if err := t.gridRef(lastCol, rows.Last, scratch+selectionEndOffset); err != nil {
		return "", err
	}
	lib.putBool(scratch+selectionRectangleOffset, false)
	if err := set(formatterOptSelection); err != nil {
		return "", err
	}
	return lib.runFormatter(scratch, formatter)
}

// Row returns the cells of one row of the active screen, one per column. Row
// 0 is the topmost visible row, and row -1 is the newest scrollback line.
func (t *Terminal) Row(y int) ([]Cell, error) {
	var cells []Cell
	err := t.do(func() error {
		cols := t.mustGetUint16(dataCols)
		cells = make([]Cell, cols)
		for x := range cols {
			var err error
			if cells[x], err = t.cell(x, y); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return cells, nil
}

// Size returns the size in cells.
func (t *Terminal) Size() (cols, rows int, err error) {
	err = t.do(func() error {
		cols, rows = t.mustGetUint16(dataCols), t.mustGetUint16(dataRows)
		return nil
	})
	return cols, rows, err
}

// Cursor returns the cursor of the active screen.
func (t *Terminal) Cursor() (Cursor, error) {
	var c Cursor
	err := t.do(func() error {
		c = Cursor{
			X:       t.mustGetUint16(dataCursorX),
			Y:       t.mustGetUint16(dataCursorY),
			Visible: t.mustGetBool(dataCursorVisible),
		}
		return nil
	})
	return c, err
}

// AltScreen reports whether the alternate screen is active.
func (t *Terminal) AltScreen() (bool, error) {
	var alt bool
	err := t.do(func() error {
		alt = t.mustGetUint32(dataActiveScreen) == screenAlternate
		return nil
	})
	return alt, err
}

// ScrollbackRows returns the number of rows above the visible part of the
// active screen. The alternate screen has none.
func (t *Terminal) ScrollbackRows() (int, error) {
	var n int
	err := t.do(func() error {
		n = int(t.mustGetUint32(dataScrollbackRows))
		return nil
	})
	return n, err
}

// Title returns the last title the program set.
func (t *Terminal) Title() (string, error) { return t.getString(dataTitle) }

// WorkingDir returns the last working directory the program reported, in the
// form Handlers.WorkingDir describes.
func (t *Terminal) WorkingDir() (string, error) { return t.getString(dataPwd) }

func (t *Terminal) getString(data int32) (string, error) {
	var s string
	err := t.do(func() error {
		s = t.mustGetString(data)
		return nil
	})
	return s, err
}
