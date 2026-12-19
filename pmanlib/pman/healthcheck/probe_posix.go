//go:build !plan9 && !windows && !wasm

package healthcheck

import (
	"os/exec"
	"syscall"
)

// setProbeGroup makes the probe lead a process group of its own and makes its
// timeout kill that group. The timeout is all a probe gets, so the group is
// killed rather than asked to stop.
func setProbeGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}

// killProbeGroup kills what is left of the probe's process group. The members
// are not this process's children once the leader is reaped, so there is
// nothing to reap.
func killProbeGroup(cmd *exec.Cmd) {
	if cmd.Process != nil && cmd.Process.Pid > 0 {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
