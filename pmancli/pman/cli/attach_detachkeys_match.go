package cli

import (
	"bytes"
	"unicode"

	uv "github.com/charmbracelet/ultraviolet"
)

// maxEncodedKeyLen caps the bytes held for one escape sequence.
const maxEncodedKeyLen = 64

// detachKeyMatcher recognizes the detach-key sequence in a byte stream. Each
// key matches as its raw byte or, for a control key, as one of the encodings
// [decodeEncodedKey] knows. Input that is no part of the sequence goes to out
// in its original encoding.
type detachKeyMatcher struct {
	keys    []byte
	matched int
	// held is the input consumed by the partial match, as it arrived.
	held []byte
	// esc is an escape sequence that may still become an encoded key.
	esc      []byte
	out      bytes.Buffer
	detached bool
}

func (m *detachKeyMatcher) holdsIncompleteEscape() bool {
	return len(m.esc) > 0
}

func (m *detachKeyMatcher) feed(b byte) {
	if m.detached {
		return
	}
	if len(m.esc) == 0 && b != 0x1b {
		m.key(b, []byte{b})
		return
	}

	m.esc = append(m.esc, b)
	switch {
	case len(m.esc) == 1:
		return
	case len(m.esc) == 2:
		if b == '[' {
			return
		}
	case b >= '0' && b <= ';': // digits, ':' and ';'
		if len(m.esc) < maxEncodedKeyLen {
			return
		}
	case b == '~' || b == 'u':
		key, kind := decodeEncodedKey(m.esc)
		seq := m.esc
		switch kind {
		case encodedKeyCtrl:
			m.esc = nil
			m.key(key, seq)
			return
		case encodedKeyRelease:
			// The release of one detach key arrives before the press of the
			// next, so it must not break the match.
			m.esc = nil
			if m.matched > 0 {
				m.held = append(m.held, seq...)
			} else {
				m.out.Write(seq)
			}
			return
		}
	}
	m.flushEscape()
}

// flushEscape treats the held escape sequence as plain bytes. The first byte
// is taken literally and the rest is scanned again, because an ESC in it can
// start an encoded key.
func (m *detachKeyMatcher) flushEscape() {
	if len(m.esc) == 0 {
		return
	}
	seq := m.esc
	m.esc = nil
	m.key(seq[0], seq[:1])
	for _, b := range seq[1:] {
		m.feed(b)
	}
}

// finish forwards everything held back; the stream has ended.
func (m *detachKeyMatcher) finish() {
	m.flushEscape()
	if !m.detached {
		m.flushHeld()
	}
}

func (m *detachKeyMatcher) flushHeld() {
	m.out.Write(m.held)
	m.held = m.held[:0]
	m.matched = 0
}

// key advances the match with one key, given as the byte it stands for and the
// input that encoded it.
func (m *detachKeyMatcher) key(b byte, seq []byte) {
	if b != m.keys[m.matched] {
		m.flushHeld()
		if b != m.keys[0] {
			m.out.Write(seq)
			return
		}
	}
	m.held = append(m.held, seq...)
	m.matched++
	m.detached = m.matched == len(m.keys)
}

type encodedKeyKind int

const (
	encodedKeyOther encodedKeyKind = iota
	// encodedKeyCtrl is a press or a repeat of a key with Ctrl alone.
	encodedKeyCtrl
	// encodedKeyRelease is the release of any key.
	encodedKeyRelease
)

// decodeEncodedKey decodes the escape sequences that terminals send in place
// of a control byte once a program asked for extended keys:
//
//   - xterm modifyOtherKeys: CSI 27 ; mod ; code ~
//   - CSI-u and the kitty keyboard protocol:
//     CSI code[:alternates] ; mod[:event] [; text] u
//
// seq starts with CSI and ends with '~' or 'u'. The returned byte is the
// control byte of an [encodedKeyCtrl].
func decodeEncodedKey(seq []byte) (byte, encodedKeyKind) {
	var decoder uv.EventDecoder
	n, ev := decoder.Decode(seq)
	if n != len(seq) {
		return 0, encodedKeyOther
	}

	var key uv.Key
	switch ev := ev.(type) {
	case uv.KeyReleaseEvent:
		return 0, encodedKeyRelease
	case uv.KeyPressEvent:
		key = uv.Key(ev)
	default:
		return 0, encodedKeyOther
	}

	var codes []rune
	switch key.Mod &^ (uv.ModCapsLock | uv.ModNumLock) {
	case uv.ModCtrl:
		// BaseCode is the key of the standard layout: a non-Latin layout
		// reports the Latin letter there.
		codes = []rune{unicode.ToLower(key.Code), unicode.ToLower(key.BaseCode)}
	case uv.ModCtrl | uv.ModShift:
		// Keys such as '@', '^' and '_' need Shift on common layouts. A
		// shifted letter stays upper case and matches nothing.
		codes = []rune{key.ShiftedCode}
	}
	for _, code := range codes {
		if code <= 0 || code > unicode.MaxASCII {
			continue
		}
		if b, ok := ctrlKeyBytes[byte(code)]; ok {
			return b, encodedKeyCtrl
		}
	}
	return 0, encodedKeyOther
}
