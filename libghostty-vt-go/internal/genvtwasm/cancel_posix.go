//go:build !plan9 && !windows && !wasm

package genvtwasm

import (
	"os/exec"
	"syscall"
)

// cancelGroup makes the cancellation of cmd terminate its whole process group.
// zig compiles in child processes that outlive a signal to zig alone and keep
// writing to the work directory while it is being removed.
func cancelGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
}
