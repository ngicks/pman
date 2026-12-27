package ghosttyvt

import (
	"encoding/binary"
	"fmt"
	"strings"
)

// gridRef resolves a cell and stores the reference at out.
func (t *Terminal) gridRef(x, y int, out uint32) error {
	history := int(t.mustGetUint32(dataScrollbackRows))
	if y < -history || y >= t.mustGetUint16(dataRows) {
		return fmt.Errorf("%w: row %d", ErrInvalidArgument, y)
	}
	// The library finds a row of the visible part faster than one counted from
	// the oldest line.
	tag, row := uint32(pointTagActive), y
	if y < 0 {
		tag, row = pointTagScreen, history+y
	}
	point := t.scratch + scratchPointOffset
	t.lib.putUint32(point, tag)
	t.lib.putUint16(point+pointXOffset, uint16(x))
	t.lib.putUint32(point+pointYOffset, uint32(row))
	return check("ghostty_terminal_grid_ref",
		t.lib.mod.Xghostty_terminal_grid_ref(int32(t.handle), int32(point), int32(out)))
}

// row appends the cells of row y to dst.
func (t *Terminal) row(dst []Cell, y int) ([]Cell, error) {
	for x := range t.mustGetUint16(dataCols) {
		c, err := t.cell(x, y)
		if err != nil {
			return nil, err
		}
		dst = append(dst, c)
	}
	return dst, nil
}

func (t *Terminal) cell(x, y int) (Cell, error) {
	ref, out := t.scratch, t.scratch+scratchResultOffset
	if err := t.gridRef(x, y, ref); err != nil {
		return Cell{}, err
	}
	lib, mod := t.lib, t.lib.mod

	if err := check("ghostty_grid_ref_style",
		mod.Xghostty_grid_ref_style(int32(ref), int32(out))); err != nil {
		return Cell{}, err
	}
	flags := lib.uint16(out + styleFlagsOffset)
	c := Cell{
		Width: 1,
		Style: Style{
			Foreground:     lib.color(out + styleForegroundOffset),
			Background:     lib.color(out + styleBackgroundOffset),
			UnderlineColor: lib.color(out + styleUnderlineColorOffset),
			Attributes:     Attributes(flags & 0xff),
			Underline:      Underline(flags >> 8 & 0x7),
		},
	}

	if err := check("ghostty_grid_ref_cell",
		mod.Xghostty_grid_ref_cell(int32(ref), int32(out))); err != nil {
		return Cell{}, err
	}
	raw := int64(lib.uint64(out))
	get := func(data int32) uint32 {
		lib.putUint32(out, 0)
		if err := check("ghostty_cell_get",
			mod.Xghostty_cell_get(raw, data, int32(out))); err != nil {
			panic(err)
		}
		return lib.uint32(out)
	}
	switch get(cellDataWide) {
	case cellWideWide:
		c.Width = 2
	case cellWideSpacerTail:
		c.Width = 0
	}
	// Erasing with a background colour stores the colour in the cell itself
	// instead of in a style.
	switch get(cellDataContentTag) {
	case cellContentBgPalette:
		c.Style.Background = Color{Kind: ColorPalette, Index: uint8(get(cellDataColorPalette))}
		return c, nil
	case cellContentBgRgb:
		v := get(cellDataColorRgb)
		c.Style.Background = Color{
			Kind: ColorRgb, R: uint8(v), G: uint8(v >> 8), B: uint8(v >> 16),
		}
		return c, nil
	}

	var err error
	if c.Content, err = t.graphemes(ref); err != nil {
		return Cell{}, err
	}
	if get(cellDataHasHyperlink)&0xff != 0 {
		uri, err := t.readSized("ghostty_grid_ref_hyperlink_uri", 1, func(p, n, out int32) int32 {
			return mod.Xghostty_grid_ref_hyperlink_uri(int32(ref), p, n, out)
		})
		if err != nil {
			return Cell{}, err
		}
		c.Hyperlink = string(uri)
	}
	return c, nil
}

func (t *Terminal) graphemes(ref uint32) (string, error) {
	buf, err := t.readSized("ghostty_grid_ref_graphemes", 4, func(p, n, out int32) int32 {
		return t.lib.mod.Xghostty_grid_ref_graphemes(int32(ref), p, n, out)
	})
	if err != nil {
		return "", err
	}
	var s strings.Builder
	for i := 0; i < len(buf); i += 4 {
		s.WriteRune(rune(binary.LittleEndian.Uint32(buf[i:])))
	}
	return s.String(), nil
}

// readSized calls a function that fills a buffer and reports the element
// count it needs when the buffer is too small.
func (t *Terminal) readSized(
	op string,
	elemSize uint32,
	call func(p, n, out int32) int32,
) ([]byte, error) {
	out := t.scratch + scratchResultOffset
	t.lib.putUint32(out, 0)
	switch r := call(0, 0, int32(out)); r {
	case resultSuccess:
		return nil, nil
	case resultOutOfSpace:
	default:
		return nil, check(op, r)
	}
	n := t.lib.uint32(out)
	p, err := t.lib.alloc(n * elemSize)
	if err != nil {
		return nil, err
	}
	defer t.lib.free(p, n*elemSize)
	if err := check(op, call(int32(p), int32(n), int32(out))); err != nil {
		return nil, err
	}
	return t.lib.copyOut(p, t.lib.uint32(out)*elemSize), nil
}

func (l *instance) color(p uint32) Color {
	b := l.bytes(p, 4)
	switch c := (Color{Kind: ColorKind(b[0])}); c.Kind {
	case ColorPalette:
		c.Index = b[1]
		return c
	case ColorRgb:
		c.R, c.G, c.B = b[1], b[2], b[3]
		return c
	default:
		return Color{}
	}
}
