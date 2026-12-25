//go:build plan9 || windows || wasm

package genvtwasm

import "os/exec"

// cancelGroup keeps the default cancellation. nix does not run on these
// platforms, so no build gets far enough to leave child processes.
func cancelGroup(*exec.Cmd) {}
