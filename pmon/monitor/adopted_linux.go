//go:build linux

package monitor

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/ngicks/go-common/contextkey"
	"golang.org/x/sync/errgroup"
)

// startReaper reaps the adopted children of the monitor as they exit, until
// stop is called. An adopted child is a process whose own parent is gone,
// whichever session it is in. A live one is never signalled.
//
// The reaper outlives the cancellation of ctx, because the run end and the
// shutdown that follow it still leave processes to reap.
func (r *childRegistry) startReaper(ctx context.Context) (stop func()) {
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	// The kernel sends SIGCHLD when a child exits and also when an exited
	// process is reparented here. One slot is enough: a signal that finds it
	// taken is covered by the pass the pending one is about to start.
	exited := make(chan os.Signal, 1)
	signal.Notify(exited, syscall.SIGCHLD)

	var g errgroup.Group
	g.Go(func() error {
		for {
			r.reapAdopted(ctx)
			select {
			case <-ctx.Done():
				return nil
			case <-exited:
			case <-r.recheck:
			}
		}
	})
	return func() {
		signal.Stop(exited)
		cancel()
		_ = g.Wait()
	}
}

// reapAdopted reaps every adopted child that has exited, except those in a
// session the run end is sweeping.
func (r *childRegistry) reapAdopted(ctx context.Context) {
	self := os.Getpid()
	// The scan runs without the lock, so a long process table does not hold up
	// a start. reapIfAdopted looks at each process again under the lock.
	zombies, err := childrenOf(self, procIDs.exited)
	if err != nil {
		contextkey.ValueSlogLoggerDefault(ctx).WarnContext(
			ctx, "reap adopted: scan processes", slog.String("error", err.Error()))
		return
	}
	for _, pid := range zombies {
		r.reapIfAdopted(self, pid)
	}
}

// reapIfAdopted reaps pid when it is an exited child that the monitor did not
// start.
func (r *childRegistry) reapIfAdopted(self, pid int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.owned[pid]; ok {
		return
	}
	ids, err := readProcIDs(pid)
	if err != nil || ids.ppid != self || !ids.exited() {
		// Reaped since the scan. The pid may belong to another process by now.
		return
	}
	if r.sweptSession != 0 && ids.session == r.sweptSession {
		return
	}
	reapGone([]int{pid})
}
