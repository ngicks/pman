package ghosttyvt

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

// RenderOption configures Terminal.RenderRows. Its zero value renders plain
// text without trailing blanks.
type RenderOption struct {
	// Escapes keeps colours, attributes and hyperlinks as SGR and OSC 8
	// sequences.
	Escapes bool
	// Pad renders trailing blanks as spaces, so every row fills the width of
	// the terminal.
	Pad bool
}

// RenderRows renders each row of r as one string of its own. A row starts and
// ends with the default style and without a hyperlink, so any subset of the
// rows can be shown anywhere.
//
// Unlike Format with FormatVt, it moves no cursor and erases nothing: a blank
// column is a space. The result therefore suits output that is not a terminal
// screen, such as a file or a part of another program's screen.
func (t *Terminal) RenderRows(r RowRange, opt RenderOption) ([]string, error) {
	if r.First > r.Last {
		return nil, fmt.Errorf("%w: rows %d to %d", ErrInvalidArgument, r.First, r.Last)
	}
	var rows []string
	err := t.do(func() error {
		var cells []Cell
		for y := r.First; y <= r.Last; y++ {
			var err error
			if cells, err = t.row(cells[:0], y); err != nil {
				return err
			}
			rows = append(rows, renderRow(cells, opt))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return rows, nil
}

func renderRow(cells []Cell, opt RenderOption) string {
	if !opt.Pad {
		for len(cells) > 0 && cells[len(cells)-1].blank() {
			cells = cells[:len(cells)-1]
		}
	}
	var b strings.Builder
	var pen Style
	var link string
	for _, c := range cells {
		if c.Width == 0 {
			continue
		}
		if opt.Escapes {
			if c.Style != pen {
				c.Style.writeSgr(&b)
				pen = c.Style
			}
			if c.Hyperlink != link {
				writeHyperlink(&b, c.Hyperlink)
				link = c.Hyperlink
			}
		}
		if text := strings.Map(dropControl, c.Content); text != "" {
			b.WriteString(text)
		} else {
			b.WriteByte(' ')
		}
	}
	if link != "" {
		writeHyperlink(&b, "")
	}
	if pen != (Style{}) {
		Style{}.writeSgr(&b)
	}
	return b.String()
}

// dropControl removes the control characters the library stores in cells, such
// as DEL. Another terminal would act on them instead of showing them.
func dropControl(r rune) rune {
	if unicode.IsControl(r) {
		return -1
	}
	return r
}

// blank reports whether the cell looks like one nothing was written to.
func (c Cell) blank() bool {
	return (c.Content == "" || c.Content == " ") && c.Style == Style{} && c.Hyperlink == ""
}

func writeHyperlink(b *strings.Builder, uri string) {
	b.WriteString("\x1b]8;;")
	b.WriteString(uri)
	b.WriteString("\x1b\\")
}

var attributeSgr = [...]struct {
	attribute Attributes
	param     string
}{
	{AttributeBold, "1"},
	{AttributeFaint, "2"},
	{AttributeItalic, "3"},
	{AttributeBlink, "5"},
	{AttributeInverse, "7"},
	{AttributeInvisible, "8"},
	{AttributeStrikethrough, "9"},
	{AttributeOverline, "53"},
}

// writeSgr writes the sequence that selects s whatever the previous style was.
func (s Style) writeSgr(b *strings.Builder) {
	b.WriteString("\x1b[0")
	for _, a := range attributeSgr {
		if s.Attributes&a.attribute != 0 {
			b.WriteByte(';')
			b.WriteString(a.param)
		}
	}
	switch s.Underline {
	case UnderlineNone:
	case UnderlineSingle:
		b.WriteString(";4")
	default:
		b.WriteString(";4:")
		b.WriteString(strconv.Itoa(int(s.Underline)))
	}
	s.Foreground.writeSgr(b, 30)
	s.Background.writeSgr(b, 40)
	// A terminal without underline colours skips a parameter with colons, but
	// would read the parts of a semicolon form as attributes.
	switch c := s.UnderlineColor; c.Kind {
	case ColorPalette:
		fmt.Fprintf(b, ";58:5:%d", c.Index)
	case ColorRgb:
		fmt.Fprintf(b, ";58:2::%d:%d:%d", c.R, c.G, c.B)
	}
	b.WriteByte('m')
}

// writeSgr writes the parameters of a foreground (base 30) or background
// (base 40) colour.
func (c Color) writeSgr(b *strings.Builder, base int) {
	switch c.Kind {
	case ColorPalette:
		switch {
		case c.Index < 8:
			fmt.Fprintf(b, ";%d", base+int(c.Index))
		case c.Index < 16:
			fmt.Fprintf(b, ";%d", base+60+int(c.Index)-8)
		default:
			fmt.Fprintf(b, ";%d;5;%d", base+8, c.Index)
		}
	case ColorRgb:
		fmt.Fprintf(b, ";%d;2;%d;%d;%d", base+8, c.R, c.G, c.B)
	}
}
