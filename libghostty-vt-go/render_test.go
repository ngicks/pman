package ghosttyvt_test

import (
	"fmt"
	"strings"
	"testing"

	ghosttyvt "github.com/ngicks/pman/libghostty-vt-go"
	"gotest.tools/v3/assert"
)

func renderRows(
	t testing.TB, term *ghosttyvt.Terminal, first, last int, opt ghosttyvt.RenderOption,
) []string {
	t.Helper()
	rows, err := term.RenderRows(ghosttyvt.RowRange{First: first, Last: last}, opt)
	assert.NilError(t, err)
	return rows
}

func TestRenderRows(t *testing.T) {
	const link = "\x1b]8;;https://example.com\x1b\\"
	for _, tc := range []struct {
		name, input              string
		plain, padded, withStyle string
	}{
		{"empty", "", "", "        ", ""},
		{"trailing spaces", "ab  ", "ab", "ab      ", "ab"},
		{"gap", "a\x1b[1;4Hb", "a  b", "a  b    ", "a  b"},
		{"wide", "日本x", "日本x", "日本x   ", "日本x"},
		{"control characters", "a\x7fb\u009dc", "a bc", "a bc    ", "a bc"},
		{"grapheme", "e\u0301", "e\u0301", "e\u0301       ", "e\u0301"},
		{
			"style", "a\x1b[1;31mb\x1b[0m c",
			"ab c", "ab c    ", "a\x1b[0;1;31mb\x1b[0m c",
		},
		{
			"colours", "\x1b[92;48;5;200;4:3;58;2;1;2;3mx\x1b[0;38;2;4;5;6;104;53my",
			"xy", "xy      ",
			"\x1b[0;4:3;92;48;5;200;58:2::1:2:3mx\x1b[0;53;38;2;4;5;6;104my\x1b[0m",
		},
		{
			"erased with a background", "x\x1b[44m\x1b[2X",
			"x  ", "x       ", "x\x1b[0;44m  \x1b[0m",
		},
		{
			"hyperlink", "a\x1b]8;;https://example.com\x07b\x1b]8;;\x07c",
			"abc", "abc     ", "a" + link + "b\x1b]8;;\x1b\\c",
		},
		{
			"hyperlink to the edge", "\x1b]8;;https://example.com\x0712345678",
			"12345678", "12345678", link + "12345678\x1b]8;;\x1b\\",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			term := newTerminal(t, ghosttyvt.TerminalOption{Cols: 8, Rows: 1})
			write(t, term, tc.input)
			for _, v := range []struct {
				opt  ghosttyvt.RenderOption
				want string
			}{
				{ghosttyvt.RenderOption{}, tc.plain},
				{ghosttyvt.RenderOption{Pad: true}, tc.padded},
				{ghosttyvt.RenderOption{Escapes: true}, tc.withStyle},
			} {
				assert.DeepEqual(t, renderRows(t, term, 0, 0, v.opt), []string{v.want})
			}
		})
	}
}

func TestRenderRowsRange(t *testing.T) {
	term := newTerminal(t, ghosttyvt.TerminalOption{Cols: 8, Rows: 2, Scrollback: 10})
	write(t, term, "\x1b[31m1\r\n2\r\n3\r\n")
	red := func(s string) string { return "\x1b[0;31m" + s + "\x1b[0m" }
	got := renderRows(t, term, -2, 1, ghosttyvt.RenderOption{Escapes: true})
	assert.DeepEqual(t, got, []string{red("1"), red("2"), red("3"), ""})

	for _, r := range []ghosttyvt.RowRange{{First: 1, Last: 0}, {First: -3}, {Last: 2}} {
		_, err := term.RenderRows(r, ghosttyvt.RenderOption{})
		assert.ErrorIs(t, err, ghosttyvt.ErrInvalidArgument)
	}
	write(t, term, "still usable")
}

// A terminal showing the rendered rows must hold the same cells.
func TestRenderRowsRoundTrip(t *testing.T) {
	src := newTerminal(t, ghosttyvt.TerminalOption{Cols: 20, Rows: 3})
	write(
		t,
		src,
		"\x1b[1;2;3;5;7;8;9;53mall\x1b[0m \x1b[4mone\x1b[4:2mtwo\x1b[4:5;58:5:9mdash\x1b[0m\r\n"+
			"\x1b[33;45m日\x1b[0m\x1b[93;105m本\x1b[0m\x1b[38;5;99;48;2;1;2;3mx\x1b[0m\r\n"+
			"\x1b]8;;https://a.example\x07a\x1b]8;;https://b.example\x07b\x1b]8;;\x07c",
	)

	dst := newTerminal(t, ghosttyvt.TerminalOption{Cols: 20, Rows: 3})
	write(t, dst, strings.Join(
		renderRows(t, src, 0, 2, ghosttyvt.RenderOption{Escapes: true}), "\r\n"))
	for y := range 3 {
		want, err := src.Row(y)
		assert.NilError(t, err)
		got, err := dst.Row(y)
		assert.NilError(t, err)
		for x := range got {
			// A gap comes back as a written space.
			if got[x].Content == " " && want[x].Content == "" {
				got[x].Content = ""
			}
		}
		assert.DeepEqual(t, got, want)
	}
}

func TestCloneReachesMainScreenBehindAltScreen(t *testing.T) {
	const lines = 3000
	for _, mode := range []int{47, 1047, 1049} {
		t.Run(fmt.Sprint(mode), func(t *testing.T) {
			var titles []string
			term := newTerminal(t, ghosttyvt.TerminalOption{
				Cols: 20, Rows: 3, Scrollback: 10_000,
				Handlers: ghosttyvt.Handlers{
					Title: func(title string) { titles = append(titles, title) },
				},
			})
			for i := range lines {
				write(t, term, fmt.Sprintf("line %d\r\n", i))
			}
			n, err := term.ScrollbackRows()
			assert.NilError(t, err)
			want := renderRows(t, term, -n, 2, ghosttyvt.RenderOption{})

			// The clone is taken in the middle of a sequence.
			write(t, term, fmt.Sprintf("\x1b[?%dh\x1b[Halt\x1b]2;tit", mode))
			clone, err := term.Clone()
			assert.NilError(t, err)
			defer clone.Close()
			assert.Assert(t, strings.HasPrefix(text(t, clone), "alt"))

			write(t, clone, "\x18\x1b[?1047l")
			got, err := clone.ScrollbackRows()
			assert.NilError(t, err)
			assert.Equal(t, got, n)
			assert.DeepEqual(t, renderRows(t, clone, -n, 2, ghosttyvt.RenderOption{}), want)

			write(t, term, "le\x07!")
			assert.DeepEqual(t, titles, []string{"title"})
			assert.Assert(t, strings.HasPrefix(text(t, term), "alt!"))
		})
	}
}

func TestCloneFailsInsideOversizedSequence(t *testing.T) {
	term := newTerminal(t, ghosttyvt.TerminalOption{Cols: 10, Rows: 2})
	write(t, term, "a\x1bP"+strings.Repeat("x", 2<<20))
	_, err := term.Clone()
	assert.ErrorContains(t, err, "ghostty_snapshot_encode")

	write(t, term, "\x1b\\b")
	clone, err := term.Clone()
	assert.NilError(t, err)
	assert.Equal(t, text(t, clone), "ab")
}
