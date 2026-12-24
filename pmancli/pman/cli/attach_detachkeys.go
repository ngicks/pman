package cli

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"time"
)

// detachEscTimeout bounds how long an incomplete escape sequence is held back.
// A lone ESC may be the Escape key or the first byte of an encoded key whose
// rest is still in flight, and only the passage of time tells them apart. The
// value is the delay a press of Escape suffers on its way to the command.
const detachEscTimeout = 50 * time.Millisecond

// detachKeyReader wraps stdin and scans for the detach-key sequence, returning
// [errDetach] once the full sequence is seen. Everything else is forwarded
// verbatim, in order; see [detachKeyMatcher].
type detachKeyReader struct {
	src        io.Reader
	matcher    detachKeyMatcher
	escTimeout time.Duration
	err        error

	buf []byte
	// reading is true while a goroutine owns buf and is blocked in src.Read.
	reading bool
	results chan detachReadResult
}

type detachReadResult struct {
	n   int
	err error
}

func newDetachKeyReader(r io.Reader, detachKeys []byte) io.Reader {
	if len(detachKeys) == 0 {
		return r
	}
	return &detachKeyReader{
		src:        r,
		matcher:    detachKeyMatcher{keys: bytes.Clone(detachKeys)},
		escTimeout: detachEscTimeout,
		buf:        make([]byte, 32*1024),
		// Buffered so that an abandoned read ends as soon as src returns.
		results: make(chan detachReadResult, 1),
	}
}

func (r *detachKeyReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		if r.matcher.out.Len() > 0 {
			return r.matcher.out.Read(p)
		}
		if r.matcher.detached {
			return 0, errDetach
		}
		if r.err != nil {
			return 0, r.err
		}
		r.fill()
	}
}

// fill feeds the matcher with one read of src, or gives up on an incomplete
// escape sequence when src stays silent for escTimeout.
func (r *detachKeyReader) fill() {
	holding := r.matcher.holdsIncompleteEscape()
	if !holding && !r.reading {
		n, err := r.src.Read(r.buf)
		r.accept(detachReadResult{n, err})
		return
	}

	if !r.reading {
		// src offers no read deadline, so the read that may outlive the timeout
		// needs its own goroutine. The next fill picks up its result.
		r.reading = true
		go func() {
			n, err := r.src.Read(r.buf)
			r.results <- detachReadResult{n, err}
		}()
	}
	var timeout <-chan time.Time
	if holding {
		timeout = time.After(r.escTimeout)
	}
	select {
	case res := <-r.results:
		r.reading = false
		r.accept(res)
	case <-timeout:
		r.matcher.flushEscape()
	}
}

func (r *detachKeyReader) accept(res detachReadResult) {
	for _, b := range r.buf[:res.n] {
		r.matcher.feed(b)
	}
	if res.err != nil {
		r.err = res.err
		r.matcher.finish()
	}
}

// wait joins the read a timeout left behind. It blocks until src returns, so
// the owner of src must close it.
func (r *detachKeyReader) wait() {
	if r.reading {
		<-r.results
		r.reading = false
	}
}

// ctrlKeyBytes maps the key part of a control-key token (the character after a
// "ctrl-"/"c-" prefix) to the ASCII control byte it produces: the 0x00..0x1f
// block, i.e. @ a-z [ \ ] ^ _. Keys are lower-cased because parseDetachKeys
// lower-cases input before lookup. Edit this table to add or change a mapping.
var ctrlKeyBytes = map[byte]byte{
	'@': 0x00,
	'a': 0x01, 'b': 0x02, 'c': 0x03, 'd': 0x04, 'e': 0x05, 'f': 0x06, 'g': 0x07,
	'h': 0x08, 'i': 0x09, 'j': 0x0a, 'k': 0x0b, 'l': 0x0c, 'm': 0x0d, 'n': 0x0e, 'o': 0x0f,
	'p': 0x10, 'q': 0x11, 'r': 0x12, 's': 0x13, 't': 0x14, 'u': 0x15, 'v': 0x16, 'w': 0x17,
	'x': 0x18, 'y': 0x19, 'z': 0x1a,
	'[': 0x1b, '\\': 0x1c, ']': 0x1d, '^': 0x1e, '_': 0x1f,
}

// detachKeyPrefixes is the nested lookup table for "<prefix><key>" detach
// tokens: the outer key is the spelled prefix, the inner table maps the single
// key character to its byte. ctrl- and the tmux-style C- share one inner table,
// so teaching the parser a new spelling is a single extra row. (Lower-cased;
// see parseDetachKeys.)
var detachKeyPrefixes = map[string]map[byte]byte{
	"ctrl-": ctrlKeyBytes,
	"c-":    ctrlKeyBytes,
}

// parseDetachKeys parses a detach-key sequence string into the raw byte
// sequence that signals detach. Tokens are comma-separated; each is either a
// single literal character or a control key spelled "ctrl-<c>" or the tmux-
// style "C-<c>" (case-insensitive), where <c> is one of @ A-Z [ \ ] ^ _ (the
// 0x00..0x1f control range). An empty string disables detach.
//
// e.g. "ctrl-p,ctrl-q" and "C-p,C-q" both parse to {0x10, 0x11}.
func parseDetachKeys(detachKeys string) ([]byte, error) {
	if detachKeys == "" {
		return nil, nil
	}
	var codes []byte
	for token := range strings.SplitSeq(strings.ToLower(detachKeys), ",") {
		code, err := parseDetachKeyToken(token)
		if err != nil {
			return nil, err
		}
		codes = append(codes, code)
	}
	return codes, nil
}

// parseDetachKeyToken resolves one token through the nested prefix/key table. A
// single character is a literal byte; otherwise the token splits into its last
// character (the key) and everything before it (the prefix), and both must hit
// the table. token is assumed already lower-cased.
func parseDetachKeyToken(token string) (byte, error) {
	if len(token) == 1 {
		return token[0], nil
	}
	prefix, key := token[:len(token)-1], token[len(token)-1]
	keys, ok := detachKeyPrefixes[prefix]
	if !ok {
		return 0, fmt.Errorf("invalid detach key %q", token)
	}
	code, ok := keys[key]
	if !ok {
		return 0, fmt.Errorf("detach key %q is not a control character", token)
	}
	return code, nil
}
