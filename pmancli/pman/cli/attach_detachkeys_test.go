package cli

import (
	"bytes"
	"errors"
	"io"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"gotest.tools/v3/assert"
)

func TestParseDetachKeys(t *testing.T) {
	tests := []struct {
		input    string
		expected []byte
		wantErr  bool
	}{
		{"ctrl-p,ctrl-q", []byte{0x10, 0x11}, false},
		{"ctrl-a", []byte{0x01}, false},
		{"ctrl-z", []byte{0x1a}, false},
		{"ctrl-P,ctrl-Q", []byte{0x10, 0x11}, false},
		// tmux-style C- prefix, case-insensitive, mixable with ctrl-.
		{"C-p,C-q", []byte{0x10, 0x11}, false},
		{"c-a", []byte{0x01}, false},
		{"ctrl-p,C-q", []byte{0x10, 0x11}, false},
		// control-range edges: @=0x00, [=ESC 0x1b, _=0x1f.
		{"ctrl-@", []byte{0x00}, false},
		{"C-@", []byte{0x00}, false},
		{"ctrl-[", []byte{0x1b}, false},
		{"C-[", []byte{0x1b}, false},
		{"ctrl-_", []byte{0x1f}, false},
		// bare single char stays literal (distinct from its control form).
		{"a", []byte{'a'}, false},
		{"a,b,c", []byte{'a', 'b', 'c'}, false},
		{"@", []byte{'@'}, false},
		{"", nil, false},
		{"ctrl-", nil, true},
		{"ctrl-ab", nil, true},
		{"ctrl-1", nil, true},
		{"C-", nil, true},
		{"C-ab", nil, true},
		{"c-1", nil, true},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got, err := parseDetachKeys(tt.input)
			if tt.wantErr {
				assert.Assert(t, err != nil, "expected error for %q", tt.input)
				return
			}
			assert.NilError(t, err)
			assert.DeepEqual(t, got, tt.expected)
		})
	}
}

func TestDetachKeys_ProxyDetectsSequence(t *testing.T) {
	input := []byte("hello\x10\x11")
	r := newDetachKeyReader(bytes.NewReader(input), []byte{0x10, 0x11})

	buf := make([]byte, 1024)
	var output []byte
	var detached bool
	for {
		n, err := r.Read(buf)
		if n > 0 {
			output = append(output, buf[:n]...)
		}
		if errors.Is(err, errDetach) {
			detached = true
			break
		}
		if err != nil {
			break
		}
	}

	assert.Assert(t, detached, "expected detach")
	assert.Equal(t, string(output), "hello")
}

func TestDetachKeys_ProxyPartialMatchFlush(t *testing.T) {
	input := []byte("\x10a")
	r := newDetachKeyReader(bytes.NewReader(input), []byte{0x10, 0x11})

	var output []byte
	buf := make([]byte, 1024)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			output = append(output, buf[:n]...)
		}
		if errors.Is(err, errDetach) {
			t.Fatal("should not detach")
		}
		if err != nil {
			break
		}
	}

	assert.Equal(t, string(output), "\x10a")
}

func TestDetachKeys_ProxyNoSequence(t *testing.T) {
	input := []byte("hello world")
	r := newDetachKeyReader(bytes.NewReader(input), []byte{0x10, 0x11})

	data, err := io.ReadAll(r)
	assert.NilError(t, err)
	assert.Equal(t, string(data), "hello world")
}

func TestDetachKeys_ProxyOnlySequence(t *testing.T) {
	input := []byte{0x10, 0x11}
	r := newDetachKeyReader(bytes.NewReader(input), []byte{0x10, 0x11})

	buf := make([]byte, 1024)
	n, err := r.Read(buf)
	ok := errors.Is(err, errDetach)
	assert.Equal(t, n, 0)
	assert.Assert(t, ok)
}

// drainDetachKeyReader reads r to completion through a fixed-size buffer,
// exercising the cross-Read carry of partial matches and pending overflow. It
// returns everything forwarded and whether the detach sequence was hit.
func drainDetachKeyReader(t *testing.T, r io.Reader, bufSize int) (string, bool) {
	t.Helper()
	var out []byte
	buf := make([]byte, bufSize)
	for {
		n, err := r.Read(buf)
		out = append(out, buf[:n]...)
		if err == nil {
			continue
		}
		if errors.Is(err, errDetach) {
			return string(out), true
		}
		assert.Equal(t, err, io.EOF)
		return string(out), false
	}
}

func TestDetachKeyReader_ReassemblesThroughTinyBuffer(t *testing.T) {
	// A single-byte buffer forces every partial-match carry and pending spill
	// to cross a Read boundary.
	for _, bufSize := range []int{1, 2, 3, 7, 4096} {
		input := []byte("a\x10b\x10\x10\x11rest")
		out, detached := drainDetachKeyReader(
			t,
			newDetachKeyReader(bytes.NewReader(input), []byte{0x10, 0x11}),
			bufSize,
		)
		// The first 0x10 is a lone false start (followed by 'b'); the second
		// 0x10 is also a false start (followed by 0x10); the final 0x10,0x11
		// is the detach sequence, so "rest" is never forwarded.
		assert.Equal(t, out, "a\x10b\x10", "bufSize=%d", bufSize)
		assert.Assert(t, detached, "bufSize=%d", bufSize)
	}
}

func TestDetachKeyReader_ForwardsTrailingPartialMatchAtEOF(t *testing.T) {
	for _, bufSize := range []int{1, 1024} {
		input := []byte("done\x10")
		out, detached := drainDetachKeyReader(
			t,
			newDetachKeyReader(bytes.NewReader(input), []byte{0x10, 0x11}),
			bufSize,
		)
		assert.Equal(t, out, "done\x10", "bufSize=%d", bufSize)
		assert.Assert(t, !detached, "bufSize=%d", bufSize)
	}
}

// TestDetachKeyReader_ReturnsAvailableWithoutBlocking guards the io.Reader
// contract against a blocking source (a real pipe/terminal, unlike the
// bytes.Reader the other tests use): a single byte must come back promptly
// rather than stalling while the reader tries to fill the whole buffer.
func TestDetachKeyReader_ReturnsAvailableWithoutBlocking(t *testing.T) {
	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pr.Close() })
	r := newDetachKeyReader(pr, []byte{0x10, 0x11})

	go func() { _, _ = pw.Write([]byte("r")) }()

	type result struct {
		n   int
		err error
	}
	done := make(chan result, 1)
	go func() {
		buf := make([]byte, 32*1024)
		n, err := r.Read(buf)
		done <- result{n, err}
	}()

	select {
	case got := <-done:
		assert.NilError(t, got.err)
		assert.Equal(t, got.n, 1)
	case <-time.After(2 * time.Second):
		t.Fatal("Read blocked instead of returning the available byte")
	}
}

// chunkReader returns one chunk per Read.
type chunkReader struct{ chunks [][]byte }

func (r *chunkReader) Read(p []byte) (int, error) {
	if len(r.chunks) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.chunks[0])
	r.chunks = r.chunks[1:]
	return n, nil
}

func TestDetachKeyReader_EncodedKeys(t *testing.T) {
	ctrlPQ := []byte{0x10, 0x11}
	tests := []struct {
		name     string
		keys     []byte
		input    string
		want     string
		detached bool
	}{
		{"raw", ctrlPQ, "a\x10\x11z", "a", true},
		{"modifyOtherKeys", ctrlPQ, "a\x1b[27;5;112~\x1b[27;5;113~z", "a", true},
		{"csi-u", ctrlPQ, "a\x1b[112;5u\x1b[113;5uz", "a", true},
		{"uppercase code", ctrlPQ, "\x1b[27;5;80~\x1b[81;5u", "", true},
		{"caps lock and num lock", ctrlPQ, "\x1b[112;69u\x1b[27;197;113~", "", true},
		{
			"kitty alternates, press, repeat and text",
			ctrlPQ, "\x1b[112:80:112;5:1;112u\x1b[113::113;5:2;113:114u", "", true,
		},
		{
			"kitty releases between presses",
			ctrlPQ, "\x1b[112;5:1u\x1b[112;5:3u\x1b[57442;1:3u\x1b[113;5:1u", "", true,
		},
		{"raw then encoded", ctrlPQ, "\x10\x1b[27;5;113~", "", true},
		{"encoded then raw", ctrlPQ, "\x1b[112;5u\x11", "", true},
		{"encoded after a lone escape", ctrlPQ, "\x1b\x1b[112;5u\x11", "\x1b", true},
		{
			"encoded after an unfinished sequence",
			ctrlPQ, "\x1b[27;5\x1b[112;5u\x11", "\x1b[27;5", true,
		},
		{
			"restart on a repeated first key",
			ctrlPQ, "\x1b[112;5u\x10\x1b[27;5;112~\x11", "\x1b[112;5u\x10", true,
		},
		{
			"punctuation",
			[]byte{0x00, 0x1b, 0x1c, 0x1d, 0x1e, 0x1f},
			"\x1b[64;5u\x1b[91;5u\x1b[27;5;92~\x1b[93;5u\x1b[27;5;94~\x1b[95;5u", "", true,
		},
		{
			"shifted punctuation",
			[]byte{0x00, 0x1e, 0x1f}, "\x1b[50:64;6u\x1b[54:94;6u\x1b[45:95;6u", "", true,
		},
		{"base layout key", ctrlPQ, "\x1b[1079::112;5u\x1b[1081::113;5u", "", true},
		{"raw escape as detach key", []byte{0x1b, 0x11}, "\x1b\x11", "", true},
		{"raw escape as only detach key", []byte{0x1b}, "a\x1b", "a", true},

		{"diverging second key", ctrlPQ, "\x1b[112;5ua", "\x1b[112;5ua", false},
		{
			"diverging encoded second key",
			ctrlPQ, "\x10\x1b[27;5;97~\x11", "\x10\x1b[27;5;97~\x11", false,
		},
		{
			"diverging after a release",
			ctrlPQ, "\x1b[112;5u\x1b[112;5:3ux", "\x1b[112;5u\x1b[112;5:3ux", false,
		},
		{"diverging arrow key", ctrlPQ, "\x10\x1b[A\x11", "\x10\x1b[A\x11", false},
		{
			"release only",
			ctrlPQ, "\x1b[112;5:3u\x1b[113;5:3u", "\x1b[112;5:3u\x1b[113;5:3u", false,
		},
		{"no modifier", ctrlPQ, "\x1b[112u\x1b[113u", "\x1b[112u\x1b[113u", false},
		{"shift", ctrlPQ, "\x1b[112;2u\x1b[113;2u", "\x1b[112;2u\x1b[113;2u", false},
		{"ctrl+shift", ctrlPQ, "\x1b[112;6u\x1b[113;6u", "\x1b[112;6u\x1b[113;6u", false},
		{
			"ctrl+shift with shifted letter",
			ctrlPQ, "\x1b[112:80;6u\x1b[113:81;6u", "\x1b[112:80;6u\x1b[113:81;6u", false,
		},
		{
			"ctrl+alt",
			ctrlPQ, "\x1b[27;7;112~\x1b[27;7;113~", "\x1b[27;7;112~\x1b[27;7;113~", false,
		},
		{"ctrl+super", ctrlPQ, "\x1b[112;13u\x1b[113;13u", "\x1b[112;13u\x1b[113;13u", false},
		{"other CSI ~", ctrlPQ, "\x1b[3~\x1b[28;5;112~", "\x1b[3~\x1b[28;5;112~", false},
		{
			"code outside ASCII",
			ctrlPQ, "\x1b[368;5u\x1b[99999999999999999999;5u",
			"\x1b[368;5u\x1b[99999999999999999999;5u", false,
		},
		{"empty parameters", ctrlPQ, "\x1b[;;u\x1b[u\x1b[~", "\x1b[;;u\x1b[u\x1b[~", false},
		{"unfinished sequence at EOF", ctrlPQ, "\x10\x1b[27;5", "\x10\x1b[27;5", false},
		{
			"overlong sequence",
			ctrlPQ, "\x1b[" + string(bytes.Repeat([]byte("1"), 200)) + "u",
			"\x1b[" + string(bytes.Repeat([]byte("1"), 200)) + "u", false,
		},
		{
			"mouse, paste and alt keys",
			ctrlPQ, "\x1b[<0;1;2M\x1b[200~hi\x1b[201~\x1bp\x1bOP",
			"\x1b[<0;1;2M\x1b[200~hi\x1b[201~\x1bp\x1bOP", false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			check := func(what string, bufSize int, chunks ...[]byte) {
				t.Helper()
				r := newDetachKeyReader(&chunkReader{chunks}, tt.keys)
				// The chunks follow each other at once; a scheduling hiccup must
				// not read as silence.
				r.(*detachKeyReader).escTimeout = time.Minute
				out, detached := drainDetachKeyReader(t, r, bufSize)
				assert.Equal(t, out, tt.want, what)
				assert.Equal(t, detached, tt.detached, what)
			}
			input := []byte(tt.input)
			for i := range len(input) {
				check("split", 1024, input[:i], input[i:])
			}
			check("byte by byte", 1, slices.Collect(slices.Chunk(input, 1))...)
		})
	}
}

// TestDetachKeyReader_EscapeTimeout pins what a press of Escape costs: it
// reaches the command after the timeout, without a further key.
func TestDetachKeyReader_EscapeTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pr, pw := io.Pipe()
		defer pr.Close()
		r := newDetachKeyReader(pr, []byte{0x10, 0x11})
		buf := make([]byte, 16)
		read := func(input string) (string, time.Duration) {
			t.Helper()
			start := time.Now()
			go func() { _, _ = pw.Write([]byte(input)) }()
			n, err := r.Read(buf)
			assert.NilError(t, err)
			return string(buf[:n]), time.Since(start)
		}

		got, took := read("\x1b")
		assert.Equal(t, got, "\x1b")
		assert.Equal(t, took, detachEscTimeout)

		// The read started for the escape is still pending; its result must
		// not be lost, and a complete sequence must not wait.
		got, took = read("\x1b[A")
		assert.Equal(t, got, "\x1b[A")
		assert.Equal(t, took, time.Duration(0))

		// Escape breaks a partial match.
		got, took = read("\x10\x1b")
		assert.Equal(t, got, "\x10\x1b")
		assert.Equal(t, took, detachEscTimeout)

		// A partial match itself has no timeout.
		go func() {
			_, _ = pw.Write([]byte("\x1b[112;5u"))
			time.Sleep(time.Hour)
			_, _ = pw.Write([]byte("\x1b[113;5u"))
		}()
		n, err := r.Read(buf)
		assert.Equal(t, n, 0)
		assert.Assert(t, errors.Is(err, errDetach))
	})
}

func TestDetachKeyReader_EmptyKeysIsPassthrough(t *testing.T) {
	input := []byte("\x10\x11anything")
	r := newDetachKeyReader(bytes.NewReader(input), nil)

	data, err := io.ReadAll(r)
	assert.NilError(t, err)
	assert.Equal(t, string(data), string(input))
}
