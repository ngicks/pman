//go:build plan9 || windows || wasm

package healthcheck

import "os/exec"

// setProbeGroup leaves the probe in this process's group: the platform has no
// process groups to kill.
func setProbeGroup(*exec.Cmd) {}

func killProbeGroup(*exec.Cmd) {}
