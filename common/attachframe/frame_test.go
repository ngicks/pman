package attachframe_test

import (
	"bytes"
	"errors"
	"io"
	"testing"
	"testing/iotest"

	"gotest.tools/v3/assert"

	"github.com/ngicks/cmdman/common/attachframe"
)

type countingWriter struct {
	bytes.Buffer
	writes []int
}

func (w *countingWriter) Write(p []byte) (int, error) {
	w.writes = append(w.writes, len(p))
	return w.Buffer.Write(p)
}

func TestRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	assert.NilError(t, attachframe.Write(&buf, attachframe.StreamZero, []byte("hello")))
	assert.NilError(t, attachframe.Write(&buf, attachframe.StreamOne, []byte("oops")))
	assert.NilError(t, attachframe.WriteEnd(&buf, attachframe.StreamOne))
	assert.NilError(t, attachframe.WriteEnd(&buf, attachframe.StreamZero))

	type frame struct {
		s attachframe.Stream
		p string
	}
	want := []frame{
		{attachframe.StreamZero, "hello"},
		{attachframe.StreamOne, "oops"},
		{attachframe.StreamOne, ""},
		{attachframe.StreamZero, ""},
	}
	rbuf := make([]byte, 64)
	for i, w := range want {
		s, p, err := attachframe.Read(&buf, rbuf)
		assert.NilError(t, err, "frame %d", i)
		assert.Equal(t, s, w.s, "frame %d", i)
		assert.Equal(t, string(p), w.p, "frame %d", i)
	}
	_, _, err := attachframe.Read(&buf, rbuf)
	assert.Assert(t, errors.Is(err, io.EOF), "err = %v", err)
}

func TestHeaderLayout(t *testing.T) {
	var buf bytes.Buffer
	assert.NilError(t, attachframe.Write(&buf, attachframe.StreamOne, []byte{0xaa, 0xbb, 0xcc}))
	assert.DeepEqual(t, buf.Bytes(), []byte{0x80, 0x03, 0xaa, 0xbb, 0xcc})

	buf.Reset()
	assert.NilError(t, attachframe.WriteEnd(&buf, attachframe.StreamZero))
	assert.DeepEqual(t, buf.Bytes(), []byte{0x00, 0x00})
}

func TestWriteSplitsAtMaxPayload(t *testing.T) {
	for _, tc := range []struct {
		name  string
		size  int
		sizes []int
	}{
		{"exactly max", attachframe.MaxPayload, []int{attachframe.MaxPayload}},
		{"max plus one", attachframe.MaxPayload + 1, []int{attachframe.MaxPayload, 1}},
		{
			"three frames",
			2*attachframe.MaxPayload + 10,
			[]int{attachframe.MaxPayload, attachframe.MaxPayload, 10},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := make([]byte, tc.size)
			for i := range payload {
				payload[i] = byte(i)
			}
			var w countingWriter
			assert.NilError(t, attachframe.Write(&w, attachframe.StreamOne, payload))

			wantWrites := make([]int, len(tc.sizes))
			for i, n := range tc.sizes {
				wantWrites[i] = n + 2
			}
			assert.DeepEqual(t, w.writes, wantWrites)

			var got []byte
			for range tc.sizes {
				s, p, err := attachframe.Read(&w, nil)
				assert.NilError(t, err)
				assert.Equal(t, s, attachframe.StreamOne)
				got = append(got, p...)
			}
			assert.DeepEqual(t, got, payload)
		})
	}
}

func TestWriteEmptyWritesNothing(t *testing.T) {
	var w countingWriter
	assert.NilError(t, attachframe.Write(&w, attachframe.StreamZero, nil))
	assert.Equal(t, len(w.writes), 0)
}

func TestWriteRejectsInvalidStream(t *testing.T) {
	var buf bytes.Buffer
	err := attachframe.Write(&buf, 2, []byte("x"))
	assert.Assert(t, errors.Is(err, attachframe.ErrInvalidStream), "err = %v", err)
	err = attachframe.WriteEnd(&buf, 2)
	assert.Assert(t, errors.Is(err, attachframe.ErrInvalidStream), "err = %v", err)
	assert.Equal(t, buf.Len(), 0)
}

func TestReadAliasesBufWhenItFits(t *testing.T) {
	var buf bytes.Buffer
	assert.NilError(t, attachframe.Write(&buf, attachframe.StreamZero, []byte("abcd")))
	assert.NilError(t, attachframe.Write(&buf, attachframe.StreamZero, []byte("abcdefgh")))

	rbuf := make([]byte, 4)
	_, p, err := attachframe.Read(&buf, rbuf)
	assert.NilError(t, err)
	assert.Equal(t, &p[0], &rbuf[0])

	_, p, err = attachframe.Read(&buf, rbuf)
	assert.NilError(t, err)
	assert.Equal(t, string(p), "abcdefgh")
	assert.Assert(t, &p[0] != &rbuf[0])
}

func TestReadShortReads(t *testing.T) {
	var buf bytes.Buffer
	assert.NilError(t, attachframe.Write(&buf, attachframe.StreamOne, []byte("split me")))
	s, p, err := attachframe.Read(iotest.OneByteReader(&buf), nil)
	assert.NilError(t, err)
	assert.Equal(t, s, attachframe.StreamOne)
	assert.Equal(t, string(p), "split me")
}

func TestReadTruncated(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input []byte
	}{
		{"half header", []byte{0x00}},
		{"header only", []byte{0x00, 0x03}},
		{"partial payload", []byte{0x00, 0x03, 'a', 'b'}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := attachframe.Read(bytes.NewReader(tc.input), nil)
			assert.Assert(t, errors.Is(err, io.ErrUnexpectedEOF), "err = %v", err)
		})
	}
}
