package ghosttyvt_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	ghosttyvt "github.com/ngicks/pman/libghostty-vt-go"
	"golang.org/x/sync/errgroup"
	"gotest.tools/v3/assert"
)

func newTerminal(t testing.TB, opt ghosttyvt.TerminalOption) *ghosttyvt.Terminal {
	t.Helper()
	term, err := ghosttyvt.New(opt)
	assert.NilError(t, err)
	t.Cleanup(func() { assert.NilError(t, term.Close()) })
	return term
}

func write(t testing.TB, term *ghosttyvt.Terminal, s string) {
	t.Helper()
	n, err := term.Write([]byte(s))
	assert.NilError(t, err)
	assert.Equal(t, n, len(s))
}

func text(t testing.TB, term *ghosttyvt.Terminal) string {
	t.Helper()
	s, err := term.Text()
	assert.NilError(t, err)
	return s
}

func TestText(t *testing.T) {
	for _, tc := range []struct {
		name, input, want string
	}{
		{"empty", "", ""},
		{"plain", "hello\r\nworld", "hello\nworld"},
		{"cursor movement", "abc\x1b[2;3Hx\x1b[1;1HA\x1b[3Bz", "Abc\n  x\n\n z"},
		{"sgr is not text", "\x1b[1;31mred\x1b[0m plain", "red plain"},
		{"erase line", "abcdef\x1b[3D\x1b[K", "abc"},
		{"soft wrap", "0123456789ab", "0123456789\nab"},
		{"utf-8", "é ✳ ü", "é ✳ ü"},
		{"wide characters", "日本語", "日本語"},
		{"wide character at the edge", "012345678日", "012345678\n日"},
		{"combining mark", "e\u0301", "e\u0301"},
		{"scrolled out", "1\r\n2\r\n3\r\n4\r\n5", "2\n3\n4\n5"},
		{"malformed input", "a\xff\x1b[999999999999zb", "a\ufffdb"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			term := newTerminal(t, ghosttyvt.TerminalOption{Cols: 10, Rows: 4})
			write(t, term, tc.input)
			assert.Equal(t, text(t, term), tc.want)
		})
	}
}

func TestWriteSplitAnywhere(t *testing.T) {
	const input = "\x1b[1;31m日本\x1b[0m\x1b]2;✳ done\x07é"
	term := newTerminal(t, ghosttyvt.TerminalOption{Cols: 10, Rows: 2})
	for _, b := range []byte(input) {
		write(t, term, string([]byte{b}))
	}
	assert.Equal(t, text(t, term), "日本é")
	title, err := term.Title()
	assert.NilError(t, err)
	assert.Equal(t, title, "✳ done")
}

func TestWriteLargerThanInputBuffer(t *testing.T) {
	term := newTerminal(t, ghosttyvt.TerminalOption{Cols: 10, Rows: 2})
	write(t, term, strings.Repeat("0123456789\r\n", 20_000)+"end")
	assert.Equal(t, text(t, term), "0123456789\nend")
}

func TestAltScreen(t *testing.T) {
	term := newTerminal(t, ghosttyvt.TerminalOption{Cols: 10, Rows: 2, Scrollback: 100})
	alt := func() bool {
		t.Helper()
		alt, err := term.AltScreen()
		assert.NilError(t, err)
		return alt
	}

	write(t, term, "1\r\n2\r\nmain")
	assert.Assert(t, !alt())

	write(t, term, "\x1b[?1049h\x1b[Halt")
	assert.Assert(t, alt())
	assert.Equal(t, text(t, term), "alt")
	n, err := term.ScrollbackRows()
	assert.NilError(t, err)
	assert.Equal(t, n, 0)

	write(t, term, "\x1b[?1049l")
	assert.Assert(t, !alt())
	assert.Equal(t, text(t, term), "2\nmain")
}

func TestScrollback(t *testing.T) {
	const lines = 5000
	term := newTerminal(t, ghosttyvt.TerminalOption{Cols: 20, Rows: 3, Scrollback: 10_000})
	for i := range lines {
		write(t, term, fmt.Sprintf("line %d\r\n", i))
	}
	n, err := term.ScrollbackRows()
	assert.NilError(t, err)
	assert.Equal(t, n, lines-2)

	assert.Equal(t, text(t, term), "line 4998\nline 4999")
	all, err := term.Format(ghosttyvt.FormatOption{Rows: &ghosttyvt.RowRange{First: -n, Last: 2}})
	assert.NilError(t, err)
	got := strings.Split(all, "\n")
	assert.Equal(t, len(got), lines)
	assert.Equal(t, got[0], "line 0")

	some, err := term.Format(ghosttyvt.FormatOption{Rows: &ghosttyvt.RowRange{First: -2, Last: 0}})
	assert.NilError(t, err)
	assert.Equal(t, some, "line 4996\nline 4997\nline 4998")

	row, err := term.Row(-n)
	assert.NilError(t, err)
	assert.Equal(t, row[5].Content, "0")
}

func TestScrollbackLimit(t *testing.T) {
	for _, tc := range []struct {
		limit, atLeast, atMost int
	}{
		{0, 0, 0},
		{1000, 400, 1000},
		{5000, 4400, 5000},
	} {
		t.Run(fmt.Sprint(tc.limit), func(t *testing.T) {
			term := newTerminal(
				t,
				ghosttyvt.TerminalOption{Cols: 80, Rows: 24, Scrollback: tc.limit},
			)
			write(t, term, strings.Repeat("x\r\n", 50_000))
			n, err := term.ScrollbackRows()
			assert.NilError(t, err)
			assert.Assert(t, n >= tc.atLeast && n <= tc.atMost, "kept %d rows", n)
		})
	}
}

func TestResizeReflows(t *testing.T) {
	term := newTerminal(t, ghosttyvt.TerminalOption{Cols: 10, Rows: 4, Scrollback: 100})
	write(t, term, "0123456789abcde")
	assert.NilError(t, term.Resize(20, 4))
	assert.Equal(t, text(t, term), "0123456789abcde")
	assert.NilError(t, term.Resize(5, 4))
	assert.Equal(t, text(t, term), "01234\n56789\nabcde")
	cols, rows, err := term.Size()
	assert.NilError(t, err)
	assert.DeepEqual(t, []int{cols, rows}, []int{5, 4})
}

func TestCursor(t *testing.T) {
	term := newTerminal(t, ghosttyvt.TerminalOption{Cols: 10, Rows: 4})
	write(t, term, "\x1b[3;5H")
	c, err := term.Cursor()
	assert.NilError(t, err)
	assert.Equal(t, c, ghosttyvt.Cursor{X: 4, Y: 2, Visible: true})
	write(t, term, "\x1b[?25l")
	c, err = term.Cursor()
	assert.NilError(t, err)
	assert.Assert(t, !c.Visible)
}

func TestRow(t *testing.T) {
	palette := func(i uint8) ghosttyvt.Color {
		return ghosttyvt.Color{Kind: ghosttyvt.ColorPalette, Index: i}
	}
	term := newTerminal(t, ghosttyvt.TerminalOption{Cols: 8, Rows: 2})
	write(t, term, "\x1b[1;3;31;48;2;1;2;3mA\x1b[0m"+
		"\x1b[4:3;58:5:9mB\x1b[0m"+
		"日"+
		"\x1b]8;;https://example.com\x1b\\e\u0301\x1b]8;;\x1b\\"+
		"\x1b[44m\x1b[K\x1b[0m"+
		"\r\n\x1b[48;2;7;8;9m\x1b[K")

	row, err := term.Row(0)
	assert.NilError(t, err)
	erased := ghosttyvt.Cell{Width: 1, Style: ghosttyvt.Style{Background: palette(4)}}
	assert.DeepEqual(t, row, []ghosttyvt.Cell{
		{Content: "A", Width: 1, Style: ghosttyvt.Style{
			Foreground: palette(1),
			Background: ghosttyvt.Color{Kind: ghosttyvt.ColorRgb, R: 1, G: 2, B: 3},
			Attributes: ghosttyvt.AttributeBold | ghosttyvt.AttributeItalic,
		}},
		{Content: "B", Width: 1, Style: ghosttyvt.Style{
			UnderlineColor: palette(9),
			Underline:      ghosttyvt.UnderlineCurly,
		}},
		{Content: "日", Width: 2},
		{Width: 0},
		{Content: "e\u0301", Width: 1, Hyperlink: "https://example.com"},
		erased, erased, erased,
	})

	row, err = term.Row(1)
	assert.NilError(t, err)
	assert.Equal(t, row[0].Style.Background,
		ghosttyvt.Color{Kind: ghosttyvt.ColorRgb, R: 7, G: 8, B: 9})
}

func TestFormat(t *testing.T) {
	term := newTerminal(t, ghosttyvt.TerminalOption{Cols: 10, Rows: 3})
	write(t, term, "\x1b[31mred\x1b[0m  \r\n0123456789ab")

	for _, tc := range []struct {
		name string
		opt  ghosttyvt.FormatOption
		want string
	}{
		{"trimmed", ghosttyvt.FormatOption{}, "red\n0123456789\nab"},
		{
			"trailing spaces",
			ghosttyvt.FormatOption{KeepTrailingSpaces: true},
			"red  \n0123456789\nab",
		},
		{"unwrap", ghosttyvt.FormatOption{Unwrap: true}, "red\n0123456789ab"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := term.Format(tc.opt)
			assert.NilError(t, err)
			assert.Equal(t, got, tc.want)
		})
	}

	html, err := term.Format(ghosttyvt.FormatOption{Format: ghosttyvt.FormatHtml})
	assert.NilError(t, err)
	assert.Assert(t, strings.Contains(html, "<div"), html)
}

// A second terminal fed with the VT output must show the same cells.
func TestFormatVtRoundTrip(t *testing.T) {
	src := newTerminal(t, ghosttyvt.TerminalOption{Cols: 12, Rows: 3})
	write(t, src, "\x1b[1;32mbold\x1b[0m \x1b[38;2;9;8;7mrgb\x1b[0m\r\n"+
		"\x1b[7m日本\x1b[0m\x1b]7;file:///tmp\x07\x1b[?25l\x1b[2;3H")

	for _, restore := range []bool{false, true} {
		t.Run(fmt.Sprintf("restore=%t", restore), func(t *testing.T) {
			out, err := src.Format(ghosttyvt.FormatOption{
				Format: ghosttyvt.FormatVt, RestoreState: restore,
			})
			assert.NilError(t, err)
			dst := newTerminal(t, ghosttyvt.TerminalOption{Cols: 12, Rows: 3})
			write(t, dst, out)
			for y := range 3 {
				want, err := src.Row(y)
				assert.NilError(t, err)
				got, err := dst.Row(y)
				assert.NilError(t, err)
				assert.DeepEqual(t, got, want)
			}

			srcCursor, err := src.Cursor()
			assert.NilError(t, err)
			dstCursor, err := dst.Cursor()
			assert.NilError(t, err)
			assert.Equal(t, srcCursor == dstCursor, restore)
			dir, err := dst.WorkingDir()
			assert.NilError(t, err)
			assert.Equal(t, dir == "file:///tmp", restore)
		})
	}
}

func TestHandlers(t *testing.T) {
	var got []string
	log := func(kind string) func(string) {
		return func(s string) { got = append(got, kind+" "+s) }
	}
	term := newTerminal(t, ghosttyvt.TerminalOption{
		Cols: 10, Rows: 2,
		Handlers: ghosttyvt.Handlers{
			Bell:       func() { log("bell")("") },
			Title:      log("title"),
			WorkingDir: log("dir"),
			Notification: func(n ghosttyvt.Notification) {
				log("notification")(n.Title + "|" + n.Body)
			},
			Reply: func(p []byte) { log("reply")(string(p)) },
		},
	})
	write(t, term, "\x1b]0;first\x07\x07"+
		"\x1b]2;✳ second\x1b\\"+
		"\x1b]7;file://host/tmp\x07"+
		"\x1b]9;body only\x07"+
		"\x1b]777;notify;head;body\x07"+
		"\x1b[6n")
	assert.DeepEqual(t, got, []string{
		"title first", "bell ", "title ✳ second", "dir file://host/tmp",
		"notification |body only", "notification head|body", "reply \x1b[1;1R",
	})
	assert.Equal(t, text(t, term), "")
}

func TestHandlerMayUseTerminal(t *testing.T) {
	var term *ghosttyvt.Terminal
	term = newTerminal(t, ghosttyvt.TerminalOption{
		Cols: 10, Rows: 2,
		Handlers: ghosttyvt.Handlers{Bell: func() { write(t, term, "!") }},
	})
	write(t, term, "a\x07b")
	assert.Equal(t, text(t, term), "ab!")
}

func TestReset(t *testing.T) {
	term := newTerminal(t, ghosttyvt.TerminalOption{Cols: 10, Rows: 2, Scrollback: 10})
	write(t, term, "1\r\n2\r\n3\x1b[?1049h")
	assert.NilError(t, term.Reset())
	assert.Equal(t, text(t, term), "")
	n, err := term.ScrollbackRows()
	assert.NilError(t, err)
	assert.Equal(t, n, 0)
}

func TestErrors(t *testing.T) {
	for _, size := range [][2]int{{0, 1}, {1, 0}, {-1, 1}, {1 << 16, 1}} {
		_, err := ghosttyvt.New(ghosttyvt.TerminalOption{Cols: size[0], Rows: size[1]})
		assert.ErrorIs(t, err, ghosttyvt.ErrInvalidArgument)
	}
	_, err := ghosttyvt.New(ghosttyvt.TerminalOption{Cols: 1, Rows: 1, Scrollback: -1})
	assert.ErrorIs(t, err, ghosttyvt.ErrInvalidArgument)

	term := newTerminal(t, ghosttyvt.TerminalOption{Cols: 10, Rows: 2})
	assert.ErrorIs(t, term.Resize(0, 5), ghosttyvt.ErrInvalidArgument)
	for _, y := range []int{-1, 2} {
		_, err = term.Row(y)
		assert.ErrorIs(t, err, ghosttyvt.ErrInvalidArgument)
	}
	_, err = term.Format(ghosttyvt.FormatOption{Rows: &ghosttyvt.RowRange{First: 1, Last: 0}})
	assert.ErrorIs(t, err, ghosttyvt.ErrInvalidArgument)
	write(t, term, "still usable")

	assert.NilError(t, term.Close())
	assert.NilError(t, term.Close())
	_, err = term.Write([]byte("x"))
	assert.ErrorIs(t, err, ghosttyvt.ErrClosed)
	_, err = term.Text()
	assert.ErrorIs(t, err, ghosttyvt.ErrClosed)
}

func TestConcurrentTerminals(t *testing.T) {
	var eg errgroup.Group
	for i := range 16 {
		eg.Go(func() error {
			term, err := ghosttyvt.New(ghosttyvt.TerminalOption{Cols: 20, Rows: 3, Scrollback: 100})
			if err != nil {
				return err
			}
			defer term.Close()
			for line := range 500 {
				if _, err := fmt.Fprintf(
					term,
					"\r\n\x1b[3%dmterm %d line %d",
					i%8,
					i,
					line,
				); err != nil {
					return err
				}
			}
			got, err := term.Text()
			if err != nil {
				return err
			}
			lines := strings.Split(got, "\n")
			want := []string{
				fmt.Sprintf("term %d line 497", i),
				fmt.Sprintf("term %d line 498", i),
				fmt.Sprintf("term %d line 499", i),
			}
			if !slices.Equal(lines, want) {
				return fmt.Errorf("terminal %d shows %q", i, lines)
			}
			return nil
		})
	}
	assert.NilError(t, eg.Wait())
}

func TestGraphemeClusters(t *testing.T) {
	for _, tc := range []struct {
		on   bool
		want int
	}{{false, 6}, {true, 2}} {
		term := newTerminal(t, ghosttyvt.TerminalOption{
			Cols: 20, Rows: 2, GraphemeClusters: tc.on,
		})
		write(t, term, "👨\u200d👩\u200d👧")
		cursor, err := term.Cursor()
		assert.NilError(t, err)
		assert.Equal(t, cursor.X, tc.want)
	}
}

func BenchmarkWrite(b *testing.B) {
	for _, tc := range []struct{ name, line string }{
		{"plain", "the quick brown fox jumps over the lazy dog 0123456789\r\n"},
		{"sgr", "\x1b[1;31mred\x1b[0m \x1b[38;5;120mgreen\x1b[0m \x1b[48;2;1;2;3mbg\x1b[m\r\n"},
		{"utf-8", "日本語テキスト 漢字 émoji 🎉\r\n"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			term := newTerminal(b, ghosttyvt.TerminalOption{Cols: 80, Rows: 24, Scrollback: 10_000})
			chunk := []byte(strings.Repeat(tc.line, 4096/len(tc.line)))
			b.SetBytes(int64(len(chunk)))
			for b.Loop() {
				if _, err := term.Write(chunk); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
