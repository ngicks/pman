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

	"github.com/ngicks/cmdman/cmdmanlib/cmdman/config"
	"github.com/ngicks/cmdman/cmdmanlib/cmdman/monitor"
	"github.com/ngicks/cmdman/cmdmanlib/pkg/loggerfactory"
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
	fs := pflag.NewFlagSet(monitor.PmonBinaryName, pflag.ContinueOnError)
	var opt pmon.Option
	fs.StringVar(&opt.Id, "id", "", "ID of the command to supervise")
	fs.StringVar(&opt.ConfigPath, "config", "",
		"Config file path; overrides $"+config.ENV_CMDMAN_CONF+" and the default location")
	fs.BoolVar(&opt.Version, "version", false, "Print the versions and exit")
	opt.Log = loggerfactory.RegisterFlags(fs)
	new(config.ConfigPartial).RegisterFlags(fs, "")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, pflag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %q", fs.Args())
	}
	if err := opt.Flags.FromFlagSet(fs, ""); err != nil {
		return err
	}
	return pmon.Run(ctx, opt, os.Stdout, os.Stderr)
}
