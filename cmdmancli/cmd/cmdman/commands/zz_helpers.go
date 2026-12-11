package commands

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ngicks/cmdman/cmdmancli/cmdman/cli"
	"github.com/ngicks/cmdman/cmdmancli/internal/cmdsignals"
	"github.com/ngicks/cmdman/cmdmanlib/cmdman"
	"github.com/ngicks/cmdman/cmdmanlib/cmdman/config"
)

// loadConfig assembles the configuration for cmd: config.Load layers defaults <
// config file < environment < the explicitly-set root flags. cmd.Flags() sees
// the root's persistent flags, and FromFlagSet takes only the flags the user
// actually passed - an unset flag never overwrites a lower layer with its
// zero-value default. The result carries this binary's re-exec argv builders.
func loadConfig(cmd *cobra.Command, rf *rootFlags) (cmdman.CmdmanConfig, error) {
	var flags config.ConfigPartial
	if err := flags.FromFlagSet(cmd.Flags(), ""); err != nil {
		return cmdman.CmdmanConfig{}, err
	}
	cfg, err := config.Load(config.LoadOption{Path: rf.config, Flags: flags})
	if err != nil {
		return cmdman.CmdmanConfig{}, err
	}
	cfg.Reexec = cli.ReexecArgv()
	return cfg, nil
}

func cmdmanService(
	cmd *cobra.Command,
	rf *rootFlags,
	opts ...cmdman.ServiceOption,
) (*cmdman.Service, error) {
	cfg, err := loadConfig(cmd, rf)
	if err != nil {
		return nil, err
	}
	return cmdman.NewService(cfg, opts...), nil
}

// startingService is cmdmanService for a verb that starts commands. The
// monitor version skews its starts observe go to cmd's stderr when the caller
// runs printSkews, which it defers right after the service's Close.
func startingService(
	cmd *cobra.Command,
	rf *rootFlags,
) (svc *cmdman.Service, printSkews func(), err error) {
	notes := new(cli.VersionSkewNotes)
	svc, err = cmdmanService(cmd, rf, cmdman.WithVersionSkewHandler(notes.Handle))
	if err != nil {
		return nil, nil, err
	}
	return svc, func() { notes.Print(cmd.ErrOrStderr()) }, nil
}

func parseLabels(labelSlice []string) (map[string]string, error) {
	if len(labelSlice) == 0 {
		return nil, nil
	}
	labels := make(map[string]string)
	for _, l := range labelSlice {
		k, v, ok := strings.Cut(l, "=")
		if !ok {
			return nil, fmt.Errorf("invalid label format: %s (expected KEY=VALUE)", l)
		}
		labels[k] = v
	}
	return labels, nil
}

func parseLogOpts(opts []string) (map[string]string, error) {
	if len(opts) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(opts))
	for _, o := range opts {
		k, v, ok := strings.Cut(o, "=")
		if !ok || k == "" {
			return nil, fmt.Errorf("invalid log-opt format: %s (expected KEY=VALUE)", o)
		}
		out[k] = v
	}
	return out, nil
}

// attachSignalHooks returns the [cli.AttachOptions] PauseSignals /
// ResumeSignals hooks bound to the root Notifier stored in ctx.
//
// While attached, the root canceling handler is swapped for one that discards
// the signals: cli.Attach's own os/signal registration — installed by install
// and removed by remove — forwards them to the remote command instead. Both
// hooks report false when ctx carries no Notifier, which makes cli.Attach fall
// back to forwarding without touching the process-global handler.
func attachSignalHooks(ctx context.Context) (
	pause func(install func()) bool,
	resume func(remove func()) bool,
) {
	var discard *cmdsignals.Handler
	pause = func(install func()) bool {
		n, ok := cmdsignals.CtxValueNotifier(ctx)
		if !ok {
			return false
		}
		discard = cmdsignals.NewHandler(1, nil, nil)
		go discard.Run()
		// Swap before install: a signal landing in the gap is dropped rather
		// than cancelling the CLI.
		n.Swap(discard)
		install()
		return true
	}
	resume = func(remove func()) bool {
		n, ok := cmdsignals.CtxValueNotifier(ctx)
		if !ok {
			return false
		}
		n.Restore()
		remove()
		discard.Stop()
		return true
	}
	return pause, resume
}

// lifecycleOption is the lifecycle option of a plain verb: hook output and
// failures go to the command's stderr.
func lifecycleOption(cmd *cobra.Command) cmdman.LifecycleOption {
	return cmdman.LifecycleOption{Observer: cli.LifecycleHookPrinter(cmd.ErrOrStderr())}
}
