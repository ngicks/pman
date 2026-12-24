// Package pmoncmd defines the command line of the pmon binary: its file name,
// its flag names, the argv that runs it, and the environment marker of its
// daemon stage. pman builds the command line, pmon parses it, and pmon builds
// it again to re-exec itself as the daemon, so all three agree through this
// package.
package pmoncmd

import (
	"strconv"

	"github.com/ngicks/pman/common/config"
)

// BinaryName is the file name of the monitor binary.
const BinaryName = "pmon"

// Flag names of the pmon command line. --data-dir, --runtime-dir and
// --transient-store are the flags [config.ConfigPartial.RegisterFlags] defines.
const (
	FlagDataDir        = "data-dir"
	FlagRuntimeDir     = "runtime-dir"
	FlagTransientStore = "transient-store"
	FlagConfig         = "config"
	FlagId             = "id"
	FlagName           = "name"
	FlagExitCommand    = "exit-command"
	FlagExitCommandArg = "exit-command-arg"
)

// EnvDaemon marks a pmon process as the final detached daemon, the grandchild
// of the double-fork. A pmon run with it set to "1" runs the monitor loop
// directly instead of daemonizing again.
const EnvDaemon = "__PMAN_INTERNAL_MONITOR_DAEMON"

// Argv returns the command line that runs the pmon binary at pmon as the
// monitor of command id, named name, under cfg, with the exit command
// exitArgv. Nil or empty exitArgv gives the monitor no exit command.
//
// The dirs, --transient-store and --config travel as flags so the monitor
// supervises the same store no matter what its own environment would resolve.
// --transient-store is written out even when false, so that neither the config
// file nor the environment of the monitor can turn it on. The child inherits
// $PMAN_CONF but not --config, and without it the file-only settings the
// monitor reads (config.DefaultHooks) would fall back to the default location.
func Argv(cfg config.Config, pmon, id, name string, exitArgv []string) []string {
	argv := []string{
		pmon,
		"--" + FlagDataDir, cfg.DataDir,
		"--" + FlagRuntimeDir, cfg.RuntimeDir,
		// A bool flag takes its value only in the = form.
		"--" + FlagTransientStore + "=" + strconv.FormatBool(cfg.TransientStore),
	}
	if cfg.ConfigPath != "" {
		argv = append(argv, "--"+FlagConfig, cfg.ConfigPath)
	}
	argv = append(argv, "--"+FlagId, id, "--"+FlagName, name)
	if len(exitArgv) > 0 {
		argv = append(argv, "--"+FlagExitCommand, exitArgv[0])
		for _, a := range exitArgv[1:] {
			// The = form keeps an argument that starts with a dash a value.
			argv = append(argv, "--"+FlagExitCommandArg+"="+a)
		}
	}
	return argv
}
