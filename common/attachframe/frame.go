// Package attachframe encodes the raw byte streams of the pmon attach socket.
//
// A frame is a 2-byte big-endian header followed by its payload. The top bit
// of the header names the [Stream]; the low 15 bits hold the payload size. A
// frame with an empty payload ends its stream.
package attachframe

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// MaxPayload is the largest payload one frame carries.
const MaxPayload = 1<<15 - 1

const (
	headerSize = 2
	streamBit  = 1 << 15
)

// Stream names one of the two byte streams a connection multiplexes.
type Stream uint8

const (
	StreamZero Stream = 0 // stdout from the monitor, stdin from a client
	StreamOne  Stream = 1 // stderr from the monitor
)

// ErrInvalidStream reports a [Stream] other than [StreamZero] and [StreamOne].
var ErrInvalidStream = errors.New("attachframe: invalid stream")

// Write writes p to w as frames of stream s, splitting p into frames of at
// most [MaxPayload] bytes. An empty p writes nothing: only [WriteEnd] writes
// the frame that ends a stream.
//
// Each frame goes out in one w.Write call, so frames written to a stream
// socket by one goroutine at a time never interleave.
func Write(w io.Writer, s Stream, p []byte) error {
	if s > StreamOne {
		return fmt.Errorf("%w: %d", ErrInvalidStream, s)
	}
	if len(p) == 0 {
		return nil
	}
	buf := make([]byte, headerSize+min(len(p), MaxPayload))
	for len(p) > 0 {
		n := min(len(p), MaxPayload)
		putHeader(buf, s, n)
		copy(buf[headerSize:], p[:n])
		if _, err := w.Write(buf[:headerSize+n]); err != nil {
			return err
		}
		p = p[n:]
	}
	return nil
}

// WriteEnd writes the empty frame that ends stream s.
func WriteEnd(w io.Writer, s Stream) error {
	if s > StreamOne {
		return fmt.Errorf("%w: %d", ErrInvalidStream, s)
	}
	var buf [headerSize]byte
	putHeader(buf[:], s, 0)
	_, err := w.Write(buf[:])
	return err
}

// Read reads one frame from r and returns its stream and payload.
//
// p aliases buf when the payload fits in buf, and is a newly allocated slice
// otherwise. The end frame of a stream comes back as an empty p with a nil
// error; callers tell it from data by len(p) == 0, since [Write] never
// writes an empty data frame.
//
// Read returns io.EOF only when r ends on a frame boundary, and
// io.ErrUnexpectedEOF when r ends inside a header or a payload.
func Read(r io.Reader, buf []byte) (s Stream, p []byte, err error) {
	var header [headerSize]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, nil, err
	}
	h := binary.BigEndian.Uint16(header[:])
	if h&streamBit != 0 {
		s = StreamOne
	}
	size := int(h &^ streamBit)
	if size <= len(buf) {
		p = buf[:size]
	} else {
		p = make([]byte, size)
	}
	if _, err := io.ReadFull(r, p); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return 0, nil, err
	}
	return s, p, nil
}

func putHeader(buf []byte, s Stream, size int) {
	h := uint16(size)
	if s == StreamOne {
		h |= streamBit
	}
	binary.BigEndian.PutUint16(buf, h)
}
