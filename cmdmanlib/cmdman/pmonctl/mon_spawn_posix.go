//go:build !plan9 && !windows && !wasm

package pmonctl

import (
	"fmt"
	"os/exec"

	"github.com/ngicks/cmdman/common/config"
)

// SpawnMonitor launches the per-command monitor as a detached daemon.
//
// It runs the pmon binary at pmon (see [ResolvePmonPath]) with the
// argv of [PmonArgv] and waits for that process to return. That first monitor
// process is the intermediate of a double-fork: it places itself in a new
// session (setsid), forks the real monitor daemon and exits. Waiting for it
// here reaps the intermediate and surfaces any daemonization error, while the
// daemon itself is reparented to init and keeps running.
//
// Detachment is owned by pmon, not this call site: this function only starts
// the binary and reaps the intermediate. A Windows port would detach with a
// single CreateProcess in a sibling file.
func SpawnMonitor(cfg config.Config, pmon, id, name string) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	argv, err := PmonArgv(cfg, pmon, id, name)
	if err != nil {
		return err
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start monitor: %w", err)
	}

	// The intermediate exits as soon as it has forked the daemon. Reaping it
	// here avoids a zombie and propagates any daemonization failure.
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("monitor failed to daemonize: %w", err)
	}
	return nil
}
