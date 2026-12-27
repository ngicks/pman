package ghosttyvt

import "math"

// maxContinuation bounds the unfinished sequence Clone can carry over. The
// library allocates memory for it only while a sequence is unfinished.
const maxContinuation = 1 << 20

// Clone returns an independent copy of the terminal: both screens, the
// scrollback, the cursor, the modes and a sequence that is only partly
// written. The copy has no Handlers, and it keeps the whole scrollback
// whatever limit the original has.
//
// It fails while the terminal is inside a sequence longer than 1 MiB.
func (t *Terminal) Clone() (*Terminal, error) {
	var snapshot []byte
	err := t.do(func() error {
		var err error
		snapshot, err = t.lib.encodeSnapshot(t.scratch, t.handle)
		return err
	})
	if err != nil {
		return nil, err
	}
	c := &Terminal{lib: newInstance()}
	if err := c.do(func() error { return c.restore(snapshot) }); err != nil {
		return nil, err
	}
	return c, nil
}

func (t *Terminal) restore(snapshot []byte) error {
	if err := t.allocBuffers(); err != nil {
		return err
	}
	var err error
	if t.handle, err = t.lib.decodeSnapshot(t.scratch, snapshot); err != nil {
		return err
	}
	return t.setScrollback(math.MaxUint32)
}

func (l *instance) encodeSnapshot(scratch, terminal uint32) ([]byte, error) {
	var out []byte
	write := l.addFunc(func(_, p, n int32) int32 {
		out = append(out, l.bytes(uint32(p), uint32(n))...)
		return 1
	})
	defer l.removeLastFunc()
	l.putUint32(scratch+writerFuncOffset, write)
	l.putUint32(scratch+writerUserdataOffset, 0)
	err := check("ghostty_snapshot_encode",
		l.mod.Xghostty_snapshot_encode(int32(terminal), int32(scratch)))
	return out, err
}

func (l *instance) decodeSnapshot(scratch uint32, snapshot []byte) (uint32, error) {
	n := uint32(len(snapshot))
	p, err := l.alloc(n)
	if err != nil {
		return 0, err
	}
	defer l.free(p, n)
	copy(l.bytes(p, n), snapshot)

	if err := check("ghostty_snapshot_decoder_new_buf",
		l.mod.Xghostty_snapshot_decoder_new_buf(
			0, int32(scratch), int32(p), int32(n))); err != nil {
		return 0, err
	}
	decoder := int32(l.uint32(scratch))
	defer l.mod.Xghostty_snapshot_decoder_free(decoder)
	if err := check("ghostty_snapshot_decoder_decode",
		l.mod.Xghostty_snapshot_decoder_decode(decoder, int32(scratch))); err != nil {
		return 0, err
	}
	return l.uint32(scratch), nil
}
