package pmonclient

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"sync"

	"github.com/ngicks/cmdman/common/attachframe"
)

// ErrAttachCut reports an attach stream the monitor closed before the end of
// the command's output: the monitor shut down mid-stream, or it dropped the
// client for falling behind.
var ErrAttachCut = errors.New("attach stream closed before the end of output")

// AttachStream is one connection to the attach socket of a monitor: the
// command's output from the replay on, and the command's stdin.
type AttachStream struct {
	conn      net.Conn
	r         *bufio.Reader
	buf       []byte
	writeMu   sync.Mutex
	closeOnce sync.Once
	closeErr  error
}

// DialAttach connects to the monitor attach socket at socketPath.
func DialAttach(ctx context.Context, socketPath string) (*AttachStream, error) {
	conn, err := dialUnix(ctx, socketPath)
	if err != nil {
		return nil, err
	}
	return &AttachStream{
		conn: conn,
		r:    bufio.NewReaderSize(conn, 64<<10),
		buf:  make([]byte, attachframe.MaxPayload),
	}, nil
}

// Read returns the next chunk of output and the stream it belongs to. It
// returns io.EOF once the output is over, and [ErrAttachCut] when the monitor
// closed the connection before that. Read must not be called concurrently.
func (a *AttachStream) Read() (attachframe.Stream, []byte, error) {
	s, p, err := attachframe.Read(a.r, a.buf)
	switch {
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return 0, nil, ErrAttachCut
	case err != nil:
		return 0, nil, err
	case len(p) == 0:
		return s, nil, io.EOF
	}
	return s, append([]byte(nil), p...), nil
}

// WriteStdin writes p to the command's stdin.
func (a *AttachStream) WriteStdin(p []byte) error {
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	return attachframe.Write(a.conn, attachframe.StreamZero, p)
}

// CloseStdin tells the monitor this client has no more stdin. The monitor
// then ends the stream: Read returns io.EOF.
func (a *AttachStream) CloseStdin() error {
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	return attachframe.WriteEnd(a.conn, attachframe.StreamZero)
}

// Close closes the connection and unblocks a pending Read. It is safe to call
// more than once.
func (a *AttachStream) Close() error {
	a.closeOnce.Do(func() { a.closeErr = a.conn.Close() })
	return a.closeErr
}
