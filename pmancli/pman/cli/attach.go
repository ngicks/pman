// Package cli holds CLI-presentation helpers for the pman binary —
// terminal control, key parsing, table rendering, and other display logic
// that lives outside the wiring layer under ./cmd.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/ngicks/go-common/contextkey"
	"github.com/ngicks/go-common/iopipe"
	"golang.org/x/term"
)

// ErrForceExit indicates the user pressed the force-exit signal sequence
// (3 consecutive SIGINT/SIGTERM) during an attach session. The terminal has
// already been restored before this error is returned. Callers at the binary
// boundary should propagate it so the process exits non-zero.
var ErrForceExit = errors.New("attach: force exit requested")

// ErrRemoteEOF indicates the remote attach stream closed gracefully (the
// monitored command exited or the monitor went away). Distinguished from
// the detach-keys path (which still returns nil) so the sticky-attach loop
// in [AttachSticky] can prompt the user for restart.
var ErrRemoteEOF = errors.New("attach: remote stream closed")

// errDetach is the sentinel [detachKeyReader] returns once the detach-key
// sequence is seen. It is package-internal: both the attach and sticky-prompt
// readers signal detach with it, and callers consume it as a graceful exit
// (Attach swallows it, the prompt maps it to [PromptDetach]) so it never
// escapes the package.
var errDetach = errors.New("attach: detach-keys pressed")

// forwardedSignals are forwarded to the remote command during an attach
// session.
var forwardedSignals = []os.Signal{
	syscall.SIGINT,
	syscall.SIGTERM,
	syscall.SIGQUIT,
	syscall.SIGUSR1,
	syscall.SIGUSR2,
	syscall.SIGTSTP,
	syscall.SIGCONT,
	syscall.SIGWINCH,
}

// AttachSession is the minimal interface the attach loop needs from a remote
// session. *pman.Session satisfies it.
//
// Close is invoked by Attach on shutdown to unblock a pending Recv. It
// must be safe to call alongside (or before) any defer Close the caller
// wires up.
type AttachSession interface {
	Recv() ([]byte, error)
	SendStdin([]byte) error
	Signal(ctx context.Context, sig int32) error
	Resize(rows, cols int) error
	CloseSend() error
	Close() error
}

// DefaultDetachKeys is the detach-key sequence used when a caller does not
// override it: Ctrl-P, Ctrl-Q. Intercepted locally by Attach and never
// forwarded to the remote command.
const DefaultDetachKeys = "ctrl-p,ctrl-q"

// AttachOptions configure a single attach run. All four I/O fields are
// required; Attach does not fall back to os.Stdin / os.Stdout.
//
// Stdin and Stdout are the raw *os.File handles used to inspect and
// modify terminal state (term.IsTerminal probing, raw-mode toggling,
// SIGWINCH ioctl). They are never read from or written to as byte
// streams.
//
// StdinPipe and StdoutPipe carry the byte streams: iopipe controllers
// fronting the real stdin source and display sink. The caller constructs
// them and starts their Run loops; Attach (and each [AttachSticky] wait
// prompt) derives one pipe per run via Pipe and closes only that derived
// pipe on exit, unblocking its pending Read/Write while the underlying
// source and sink stay open for the next consumer.
type AttachOptions struct {
	NoStdin    bool
	SigProxy   bool
	DetachKeys string

	// WorkDir, when non-empty, is best-effort chdir'd into before the attach
	// loop, so a terminal multiplexer derives the pane's path from the
	// supervised command rather than from the invoker.
	//
	// It is an override: [AttachCommand] and [AttachCommandSticky] default it
	// to the attached command's configured directory when it is left empty.
	WorkDir string

	// PauseSignals and ResumeSignals bracket Attach's signal forwarding so the
	// process-global SIGINT/SIGTERM handler installed by the binary does not
	// also fire while attached.
	//
	// When SigProxy is set and both hooks are non-nil, Attach calls
	// PauseSignals(install) — where install registers Attach's own forwarding
	// handler — before forwarding begins, and ResumeSignals(remove) — where
	// remove unregisters it — once forwarding stops. The command layer wires
	// these to a swap of the root Notifier's canceling handler for a discarding
	// one, so SIGINT/SIGTERM reach the remote command during an attach and
	// normal CLI cancellation is restored on detach. The swap keeps the
	// process-global os/signal registration in place throughout, leaving no
	// window where the signals fall back to their default behavior.
	//
	// Both nil (the TUI and test callers) means Attach installs its forwarding
	// handler directly and never touches the global handler.
	PauseSignals  func(install func()) bool
	ResumeSignals func(remove func()) bool

	Stdin      *os.File
	Stdout     *os.File
	StdinPipe  *iopipe.Reader
	StdoutPipe *iopipe.Writer
}

func (o AttachOptions) validate() error {
	switch {
	case o.Stdin == nil:
		return errors.New("attach: Stdin is required")
	case o.Stdout == nil:
		return errors.New("attach: Stdout is required")
	case o.StdinPipe == nil:
		return errors.New("attach: StdinPipe is required")
	case o.StdoutPipe == nil:
		return errors.New("attach: StdoutPipe is required")
	}
	return nil
}

// Attach runs the attach loop against session: terminal raw mode, signal
// forwarding, stdin/stdout multiplexing, and detach-key detection.
//
// All goroutines started by Attach are joined before it returns. Attach
// triggers their termination by canceling its internal context, closing
// the session, and closing the pipes it derived from StdinPipe /
// StdoutPipe. The controllers themselves (and their sources) stay open.
//
// When the stdin source is already exhausted, Attach runs output-only, as
// if the source had EOFed right after attaching.
//
// Returns ErrForceExit when the user pressed SIGINT/SIGTERM three times
// in a row; the terminal has already been restored.
func Attach(ctx context.Context, session AttachSession, opts AttachOptions) error {
	if err := opts.validate(); err != nil {
		return err
	}

	detachKeys, err := parseDetachKeys(opts.DetachKeys)
	if err != nil {
		return fmt.Errorf("invalid detach-keys: %w", err)
	}

	chdirWorkDir(ctx, opts.WorkDir)

	attachCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	stdoutPipe, _, err := opts.StdoutPipe.Pipe(attachCtx)
	if err != nil {
		return fmt.Errorf("attach: derive stdout pipe: %w", err)
	}
	defer func() { _ = stdoutPipe.Close() }()

	var stdinPipe io.ReadCloser
	if !opts.NoStdin {
		stdinPipe, _, err = opts.StdinPipe.Pipe(attachCtx)
		switch {
		case errors.Is(err, io.EOF):
			stdinPipe = nil
		case err != nil:
			return fmt.Errorf("attach: derive stdin pipe: %w", err)
		default:
			defer func() { _ = stdinPipe.Close() }()
		}
	}

	restoreTerminal := setupRawTerminal(opts.NoStdin, opts.Stdin, opts.Stdout)
	defer restoreTerminal()

	sendResize(session, opts.Stdout)

	var wg sync.WaitGroup
	forceExitCh := make(chan struct{})

	if opts.SigProxy {
		sigCh := make(chan os.Signal, 4)
		install := func() { signal.Notify(sigCh, forwardedSignals...) }
		remove := func() { signal.Stop(sigCh) }

		// Suspend the binary's process-global SIGINT/SIGTERM handler for the
		// duration of the attach so those signals are forwarded to the remote
		// command instead of cancelling the CLI, then restore it on return.
		// PauseSignals installs our forwarding handler alongside the suspension
		// (and ResumeSignals removes it on the way out). When the hooks are
		// unset (TUI / tests) we forward directly and never touch the global
		// handler. Suspending — rather than signal.Reset — leaves SIGPIPE and
		// every other unrelated signal trapped as it was.
		if opts.PauseSignals != nil && opts.ResumeSignals != nil && opts.PauseSignals(install) {
			defer opts.ResumeSignals(remove)
		} else {
			install()
			defer remove()
		}

		wg.Go(func() {
			handleAttachSignals(attachCtx, sigCh, session, opts.Stdout, forceExitCh)
		})
	}

	errCh := make(chan error, 2)
	wg.Go(func() {
		pumpStreamToStdout(session, stdoutPipe, errCh)
	})
	if stdinPipe != nil {
		wg.Go(func() {
			pumpStdinToStream(stdinPipe, session, detachKeys, errCh)
		})
	}

	var exitErr error
	select {
	case err := <-errCh:
		isEscape := errors.Is(err, errDetach)
		switch {
		case isEscape:
			// User pressed detach-keys; treat as a graceful exit.
		case err == io.EOF:
			// Remote stream closed (command exited / monitor gone).
			exitErr = ErrRemoteEOF
		default:
			exitErr = err
		}
	case <-forceExitCh:
		exitErr = ErrForceExit
	case <-ctx.Done():
	}

	// Trigger goroutine termination, then join them all before returning.
	cancel()            // signal handler exits via attachCtx.Done
	_ = session.Close() // pumpStreamToStdout: Recv errors out
	if stdinPipe != nil {
		_ = stdinPipe.Close() // pumpStdinToStream: Read returns closed-pipe
	}
	_ = stdoutPipe.Close() // detaches from the sink; an in-flight Write settles first
	wg.Wait()

	_ = session.CloseSend()
	restoreTerminal()

	return exitErr
}

// chdirWorkDir moves the process into dir. A directory that is gone or
// unreadable is not a reason to refuse an attach that would otherwise work —
// only the pane path is lost — so the failure is logged and nothing else.
func chdirWorkDir(ctx context.Context, dir string) {
	if dir == "" {
		return
	}
	if err := os.Chdir(dir); err != nil {
		contextkey.ValueSlogLoggerDefault(ctx).DebugContext(
			ctx, "attach: chdir to work dir", "dir", dir, "error", err,
		)
	}
}

// setupRawTerminal puts stdin into raw mode (when applicable) and returns
// the deferred restore function. The returned closure is wrapped in
// sync.OnceFunc so callers can invoke it both via defer and explicitly
// without double-restoring.
func setupRawTerminal(noStdin bool, stdin, stdout *os.File) func() {
	if noStdin {
		return func() {}
	}
	stdinFd := int(stdin.Fd())
	if !term.IsTerminal(stdinFd) {
		return func() {}
	}
	savedState, err := term.MakeRaw(stdinFd)
	if err != nil {
		return func() {}
	}
	return sync.OnceFunc(func() {
		_ = term.Restore(stdinFd, savedState)
		// stdin and stdout can differ in odd half-interactive setups
		// such as `cmd attach ID | tee out.log`: stdin is still the
		// user's tty, so termios restore is valid, while stdout is a
		// pipe, so writing display-reset escapes there would just emit
		// junk into the pipeline.
		if term.IsTerminal(int(stdout.Fd())) {
			restoreDisplayModes(stdout)
		}
	})
}

// handleAttachSignals processes signals during an attach session:
//   - SIGWINCH → send a resize event
//   - SIGINT/SIGTERM → forward to remote; close forceExitCh after 3 in a row
//   - all others → forward to remote
func handleAttachSignals(
	ctx context.Context,
	sigCh <-chan os.Signal,
	session AttachSession,
	stdout *os.File,
	forceExitCh chan<- struct{},
) {
	var once sync.Once
	forceCount := 0
	for {
		select {
		case sig, ok := <-sigCh:
			if !ok {
				return
			}
			sigNum, ok := sig.(syscall.Signal)
			if !ok {
				continue
			}

			if sigNum == syscall.SIGWINCH {
				sendResize(session, stdout)
				forceCount = 0
				continue
			}

			_ = session.Signal(ctx, int32(sigNum))

			if sigNum == syscall.SIGINT || sigNum == syscall.SIGTERM {
				forceCount++
				if forceCount >= 3 {
					once.Do(func() { close(forceExitCh) })
					return
				}
			} else {
				forceCount = 0
			}

		case <-ctx.Done():
			return
		}
	}
}

func pumpStreamToStdout(session AttachSession, stdout io.Writer, errCh chan<- error) {
	for {
		data, err := session.Recv()
		if err != nil {
			errCh <- err
			return
		}
		_, _ = stdout.Write(data)
	}
}

func pumpStdinToStream(
	stdin io.Reader,
	session AttachSession,
	detachKeys []byte,
	errCh chan<- error,
) {
	r := stdin
	if len(detachKeys) > 0 {
		r = newDetachKeyReader(stdin, detachKeys)
	}
	if d, ok := r.(*detachKeyReader); ok {
		defer d.wait()
	}
	buf := make([]byte, 32*1024)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			data := make([]byte, n)
			copy(data, buf[:n])
			if sendErr := session.SendStdin(data); sendErr != nil {
				errCh <- sendErr
				return
			}
		}
		if err != nil {
			if err != io.EOF {
				errCh <- err
			}
			return
		}
	}
}

func sendResize(session AttachSession, stdout *os.File) {
	rows, cols := terminalSize(stdout)
	if rows > 0 && cols > 0 {
		_ = session.Resize(rows, cols)
	}
}

// restoreDisplayModes resets tty-driven display state that the attached
// program may have left behind. Terminal state restore only restores
// termios, not screen modes.
//
// This remains heuristic: attach is cleaning up after arbitrary programs
// whose terminal feature set we do not control or track.
//
// Side note: Bubble Tea's (*Program).restoreTerminal is narrower and
// state-driven. It only emits cleanup for modes Bubble Tea knows it
// enabled, for example \033[?1049l when alt screen was active, \033[?2004l
// when bracketed paste was enabled, and mouse-disable sequences when mouse
// mode was enabled. attach differs because it is cleaning up after
// arbitrary remote programs whose terminal state it did not enable and
// cannot observe, so it falls back to a broader unconditional best-effort
// cleanup sequence.
func restoreDisplayModes(w io.Writer) {
	_, _ = io.WriteString(w, displayModeResetSeq)
}

const displayModeResetSeq = "" +
	// Ahead of the SGR reset, because a terminal that ignores the '>' reads this
	// as "underline on".
	"\033[>4m" + // Reset modifyOtherKeys.
	"\033[0m" + // Reset SGR (colors/bold).
	"\033[?25h" + // Show cursor.
	"\033[?1l" + // Leave application cursor-key mode.
	"\033[?1000l" + // Disable normal mouse tracking.
	"\033[?1002l" + // Disable button-event mouse tracking.
	"\033[?1003l" + // Disable any-event mouse tracking.
	"\033[?1004l" + // Disable focus reporting.
	"\033[?1006l" + // Disable SGR mouse reporting.
	"\033[?1015l" + // Disable urxvt mouse reporting.
	"\033[?2004l" + // Disable bracketed paste.
	"\033[?1049l" + // Leave the alternate screen buffer.
	"\033>\r\n" // Leave application keypad mode and move to a fresh shell line.
