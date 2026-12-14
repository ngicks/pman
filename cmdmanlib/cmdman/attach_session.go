package cmdman

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman/monitor"
)

// Session is an attach session to one command: the monitor's attach stream
// for output and stdin, and its control connection for signals and resizes.
type Session struct {
	client *monitor.Client
	stream *monitor.AttachStream
	// sizeReport is the PTY size taken before the stream connected, handed out
	// as the first message.
	sizeReport *AttachMessage
	closeOnce  sync.Once
	closeErr   error
}

// Signal forwards a signal to the remote command.
func (s *Session) Signal(ctx context.Context, sig int32) error {
	return s.client.Signal(ctx, sig)
}

// Close closes the attach stream and the control connection, unblocking a
// pending Recv. It is safe to call more than once.
func (s *Session) Close() error {
	s.closeOnce.Do(func() {
		s.closeErr = errors.Join(s.stream.Close(), s.client.Close())
	})
	return s.closeErr
}

// CloseSend tells the monitor this session sends no more stdin, which ends the
// stream.
func (s *Session) CloseSend() error {
	return s.stream.CloseStdin()
}

// AttachMessage is one decoded attach-stream message: either raw stdout bytes or
// a PTY size report (Resize == true).
type AttachMessage struct {
	Stdout []byte
	Rows   int
	Cols   int
	Resize bool
}

// RecvMessage reads the next attach message. A command with a PTY reports its
// size first, so a viewer sizes its terminal emulator before the replay.
func (s *Session) RecvMessage() (AttachMessage, error) {
	if m := s.sizeReport; m != nil {
		s.sizeReport = nil
		return *m, nil
	}
	_, data, err := s.stream.Read()
	if err != nil {
		return AttachMessage{}, err
	}
	return AttachMessage{Stdout: data}, nil
}

// Recv reads the next stdout chunk, skipping PTY size reports (the interactive
// attach drives its own resizes and ignores server size reports).
func (s *Session) Recv() ([]byte, error) {
	for {
		m, err := s.RecvMessage()
		if err != nil {
			return nil, err
		}
		if m.Resize {
			continue
		}
		return m.Stdout, nil
	}
}

// SendStdin forwards stdin bytes to the remote command.
func (s *Session) SendStdin(data []byte) error {
	return s.stream.WriteStdin(data)
}

// resizeTimeout bounds a resize call. The attach loop resizes from its signal
// handler, which takes no context, and a lost resize only costs the layout.
const resizeTimeout = 5 * time.Second

// Resize forwards a terminal resize event to the remote command.
func (s *Session) Resize(rows, cols int) error {
	ctx, cancel := context.WithTimeout(context.Background(), resizeTimeout)
	defer cancel()
	return s.client.Resize(ctx, uint16(rows), uint16(cols))
}
