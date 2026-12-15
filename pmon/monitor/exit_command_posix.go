//go:build !plan9 && !windows && !wasm

package monitor

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"

	"github.com/ngicks/cmdman/common/pmoncmd"
)

// spawnExitCommand starts argv detached and does not wait for it: it gets a
// session of its own, stdio on the null device, and the monitor's environment
// without the daemon marker. The monitor exits right afterwards, and the exit
// command outlives it.
func spawnExitCommand(_ context.Context, argv []string) error {
	cmd := exec.Command(argv[0], argv[1:]...)
	// The marker would make an exit command that is itself a pmon run the
	// monitor loop instead of daemonizing.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, pmoncmd.EnvDaemon+"=")
	})
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %q: %w", argv[0], err)
	}
	return cmd.Process.Release()
}
