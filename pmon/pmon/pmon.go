// Package pmon runs the pmon binary: the monitor process that
// supervises one cmdman command. cmdman starts it with the command line
// pmoncmd.Argv builds, and the process daemonizes itself before it runs the
// command.
package pmon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/ngicks/go-common/contextkey"

	"github.com/ngicks/cmdman/common"
	"github.com/ngicks/cmdman/common/config"
	"github.com/ngicks/cmdman/common/pkg/loggerfactory"
	"github.com/ngicks/cmdman/common/pmoncmd"
	"github.com/ngicks/cmdman/pmon/internal/libver"
	"github.com/ngicks/cmdman/pmon/monitor"
)

// Option is what the command line of pmon asks for.
type Option struct {
	// Id is the command to supervise.
	Id string
	// Name is the name of the command, "" for an unnamed command.
	Name string
	// ExitCommand is the executable the monitor starts once, detached, as its
	// last act, with ExitCommandArgs. "" starts nothing.
	ExitCommand     string
	ExitCommandArgs []string
	// ConfigPath is the --config value, "" when the flag is unset.
	ConfigPath string
	// Flags is the configuration layer of the explicitly set flags.
	Flags config.ConfigPartial
	// Log is the logger configuration of the --log flags. Nil means the flags
	// were not registered.
	Log *loggerfactory.Config
	// Version prints the versions to stdout instead of running a monitor.
	Version bool
}

// Run runs the monitor opt describes. ctx must be cancelled on SIGTERM: the
// monitor stops its command and shuts down when it is. Warnings that do not
// stop the monitor go to stderr.
func Run(ctx context.Context, opt Option, stdout, stderr io.Writer) error {
	if opt.Version {
		return PrintVersion(stdout)
	}
	if opt.Id == "" {
		return errors.New("--id is required")
	}
	if opt.ExitCommand == "" && len(opt.ExitCommandArgs) > 0 {
		return errors.New("--exit-command-arg needs --exit-command")
	}

	logCfg := opt.Log
	if logCfg == nil {
		logCfg = &loggerfactory.Config{}
	}
	// The app name stays "cmdman" so the CMDMAN_LOG_* variables of the cmdman
	// process that spawned the monitor reach it through the environment.
	if err := loggerfactory.ReadEnv(logCfg, "cmdman", os.Environ()); err != nil {
		fmt.Fprintln(stderr, "warning:", err)
	}
	logger := loggerfactory.BuildLoggerTo(logCfg, stderr)
	ctx = contextkey.WithSlogLogger(ctx, logger)

	cfg, err := config.Load(config.LoadOption{Path: opt.ConfigPath, Flags: opt.Flags})
	if err != nil {
		return err
	}
	runOpts := []monitor.RunOption{
		monitor.WithBinaryVersion(libver.Version),
		monitor.WithName(opt.Name),
	}
	if opt.ExitCommand != "" {
		runOpts = append(runOpts, monitor.WithExitCommand(
			append([]string{opt.ExitCommand}, opt.ExitCommandArgs...)))
	}
	return monitor.DaemonizeMonitor(ctx, opt.Id, cfg, logger, runOpts...)
}

// PrintVersion writes the version of pmon and of the common module it
// links to w, one per line.
func PrintVersion(w io.Writer) error {
	_, err := fmt.Fprintf(w, "%s %s\ncommon %s\n",
		pmoncmd.BinaryName, libver.Version, common.Version())
	return err
}
