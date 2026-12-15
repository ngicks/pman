//go:build !plan9 && !windows && !wasm

package monitor

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"syscall"

	"github.com/ngicks/cmdman/common/config"
	"github.com/ngicks/cmdman/common/pmoncmd"
)

// This file implements the POSIX detach strategy for the per-command monitor:
// a double-fork built on setsid(2) (see forkMonitorDaemon). A Windows port
// would add a daemonize_windows.go providing its own DaemonizeMonitor —
// detachment there is a single CreateProcess with DETACHED_PROCESS /
// CREATE_NEW_PROCESS_GROUP flags, so no second stage and no daemon marker are
// needed.

// DaemonizeMonitor is the entry point of the pmon process that cmdman
// starts. It implements the monitor side of the double-fork:
//
//   - First invocation (the intermediate cmdman spawned): place the process in
//     its own session and fork the real daemon, then return so the
//     intermediate exits.
//   - Re-exec'd invocation (the daemon, marked by [pmoncmd.EnvDaemon]): run the
//     monitor loop with opts.
//
// The daemon gets the name of [WithName] and the exit command of
// [WithExitCommand] on its command line again; the other options only apply
// to the daemon's own call.
func DaemonizeMonitor(
	ctx context.Context,
	id string,
	cfg config.Config,
	logger *slog.Logger,
	opts ...RunOption,
) error {
	if os.Getenv(pmoncmd.EnvDaemon) == "1" {
		return RunMonitor(ctx, id, cfg, logger, opts...)
	}
	var flagged Monitor
	for _, opt := range opts {
		opt(&flagged)
	}
	return forkMonitorDaemon(cfg, id, flagged.Name, flagged.exitCommand)
}

// forkMonitorDaemon performs the double-fork from inside the intermediate
// monitor process. It detaches into a new session, then re-execs its own
// binary as the real monitor daemon with stdio redirected to /dev/null and the
// pmoncmd.EnvDaemon marker set. The daemon is released so it runs independently;
// because the intermediate returns right afterwards, the kernel reparents the
// daemon to init, and because the daemon is not a session leader it can never
// acquire a controlling terminal.
func forkMonitorDaemon(cfg config.Config, id, name string, exitArgv []string) error {
	// Detach into a brand-new session, becoming the session leader with no
	// controlling terminal. setsid(2) fails with EPERM if the caller is
	// already a process-group leader; this intermediate never is, since it is
	// a freshly exec'd child that inherited its parent's process group (its
	// PID differs from its PGID). The real daemon forked below is a child of
	// this leader, so it can never reacquire a controlling terminal.
	if _, err := syscall.Setsid(); err != nil {
		return fmt.Errorf("setsid: %w", err)
	}

	// The daemon runs the intermediate's own executable rather than a fresh
	// lookup, so both stages are the same binary even when PATH or the
	// configuration changes between them.
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve monitor executable: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	argv := pmoncmd.Argv(cfg, exe, id, name, exitArgv)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), pmoncmd.EnvDaemon+"=1")

	devNull, err := os.Open(os.DevNull)
	if err != nil {
		return fmt.Errorf("open %s: %w", os.DevNull, err)
	}
	defer devNull.Close()
	cmd.Stdin = devNull
	cmd.Stdout = devNull
	cmd.Stderr = devNull

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start monitor daemon: %w", err)
	}

	// Run independently; the daemon is reparented to init once this
	// intermediate process exits.
	return cmd.Process.Release()
}
