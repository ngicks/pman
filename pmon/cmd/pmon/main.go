// Command pmon is the monitor process of cmdman. cmdman starts one per
// supervised command; it is not meant to be run by hand.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/pflag"

	"github.com/ngicks/cmdman/common/config"
	"github.com/ngicks/cmdman/common/pkg/loggerfactory"
	"github.com/ngicks/cmdman/common/pmoncmd"
	"github.com/ngicks/cmdman/pmon/pmon"
)

func main() {
	// The monitor stops its command and shuts down when ctx is cancelled, so
	// the signals that end cmdman end the monitor the same way.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:])
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	opt, err := parseArgs(args)
	if err != nil {
		if errors.Is(err, pflag.ErrHelp) {
			return nil
		}
		return err
	}
	return pmon.Run(ctx, opt, os.Stdout, os.Stderr)
}

func parseArgs(args []string) (pmon.Option, error) {
	fs := pflag.NewFlagSet(pmoncmd.BinaryName, pflag.ContinueOnError)
	var opt pmon.Option
	fs.StringVar(&opt.Id, pmoncmd.FlagId, "", "ID of the command to supervise")
	fs.StringVar(&opt.Name, pmoncmd.FlagName, "", "Name of the command to supervise")
	fs.StringVar(&opt.ExitCommand, pmoncmd.FlagExitCommand, "",
		"Executable to start once, detached, when the monitor exits")
	// StringArray keeps each value whole; a StringSlice would split at commas.
	fs.StringArrayVar(&opt.ExitCommandArgs, pmoncmd.FlagExitCommandArg, nil,
		"Argument of the exit command; repeat for each argument")
	fs.StringVar(&opt.ConfigPath, pmoncmd.FlagConfig, "",
		"Config file path; overrides $"+config.ENV_CMDMAN_CONF+" and the default location")
	fs.BoolVar(&opt.Version, "version", false, "Print the versions and exit")
	opt.Log = loggerfactory.RegisterFlags(fs)
	new(config.ConfigPartial).RegisterFlags(fs, "")

	if err := fs.Parse(args); err != nil {
		return pmon.Option{}, err
	}
	if fs.NArg() > 0 {
		return pmon.Option{}, fmt.Errorf("unexpected arguments: %q", fs.Args())
	}
	if err := opt.Flags.FromFlagSet(fs, ""); err != nil {
		return pmon.Option{}, err
	}
	return opt, nil
}
