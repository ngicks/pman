package monitor

import (
	"os/exec"
	"sync"
)

// childRegistry tells the processes the monitor started itself from the ones
// it adopted as a subreaper. Both are children of the monitor and look alike in
// /proc, but only an adopted one may be waited on here: a wait takes the exit
// status, and the exec.Cmd that started the process would then fail its own
// Wait. Every process the monitor starts and waits on goes through start and
// wait for that reason. The exit command does not, because nobody waits on it
// and the reaper has stopped by the time it starts.
type childRegistry struct {
	// mu is held across a start and across the wait on an adopted process. A
	// process therefore never exists as a child without being in owned while
	// the reaper looks, not even one that exits before its start returns.
	mu sync.Mutex
	// owned maps the pid of each started process to its command until the
	// command has been waited on.
	owned map[int]*exec.Cmd
	// sweptSession is the session the run end is sweeping, 0 for none.
	sweptSession int
	// recheck asks the reaper for another pass. It has room for one request,
	// which covers every request made before the pass begins.
	recheck chan struct{}
}

func newChildRegistry() *childRegistry {
	return &childRegistry{
		owned:   make(map[int]*exec.Cmd),
		recheck: make(chan struct{}, 1),
	}
}

// start starts cmd by calling startFn and records its process as owned.
func (r *childRegistry) start(cmd *exec.Cmd, startFn func() error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := startFn(); err != nil {
		return err
	}
	r.owned[cmd.Process.Pid] = cmd
	return nil
}

// wait waits on a command that start started.
func (r *childRegistry) wait(cmd *exec.Cmd) error {
	err := cmd.Wait()
	r.mu.Lock()
	defer r.mu.Unlock()
	// The pid is free once the wait returns, and a later start may have been
	// given it already.
	if pid := cmd.Process.Pid; r.owned[pid] == cmd {
		delete(r.owned, pid)
	}
	return err
}

// claimSession keeps the reaper away from the processes of session sid until
// release is called. The run-end sweep signals the processes it finds there by
// pid, which is safe only while nobody else reaps them: a reaped pid can be
// handed out again to an unrelated process.
func (r *childRegistry) claimSession(sid int) (release func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sweptSession = sid
	return func() {
		r.mu.Lock()
		r.sweptSession = 0
		r.mu.Unlock()
		// A process the sweep gave up on may have exited while the reaper was
		// kept away from it, and its SIGCHLD is already spent.
		select {
		case r.recheck <- struct{}{}:
		default:
		}
	}
}
