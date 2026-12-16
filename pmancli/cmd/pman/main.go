package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"

	"github.com/ngicks/pman/pmancli/cmd/pman/commands"
	"github.com/ngicks/pman/pmancli/internal/cmdsignals"
	"github.com/ngicks/pman/pmancli/pman/cli"

	// Register the tmux driver for muxctl lookup.
	_ "github.com/ngicks/pman/pmanlib/pkg/muxctl/tmux"
)

func main() {
	n, ctx, cancel := cmdsignals.NotifyContext(context.Background())

	var wg sync.WaitGroup
	wg.Go(n.Run)

	err := commands.Execute(ctx)

	// Check before cancel(nil) below — that call would set ctx.Err() and
	// manufacture a false positive.
	if err != nil && errors.Is(err, ctx.Err()) {
		if sigErr, ok := errors.AsType[*cmdsignals.SignalReceivedError](context.Cause(ctx)); ok {
			err = sigErr
		}
	}

	cancel(nil)
	n.Stop()
	wg.Wait()

	if err == nil {
		return
	}
	// A mux operation carried out by a detached worker reports the worker's own
	// exit status. Whatever the worker had to say was streamed to this
	// process's stderr as the worker wrote it, so there is nothing to print
	// here — only a status to exit with.
	if exitErr, ok := errors.AsType[*cli.ExitCodeError](err); ok {
		os.Exit(exitErr.ExitStatus())
	}
	// ErrForceExit means the user hit the force-exit sequence during an attach;
	// the terminal is already restored and the message is intentionally silent.
	if !errors.Is(err, cli.ErrForceExit) {
		fmt.Fprintln(os.Stderr, "error:", err)
	}
	os.Exit(1)
}
