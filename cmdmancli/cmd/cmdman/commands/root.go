// Package commands implements the cmdman CLI subcommands. It composes the
// root cobra.Command, wires every leaf subcommand via its wrapper function,
// and translates parsed flags / positional arguments into calls on the
// service in cmdman.
package commands

import (
	"context"
	"fmt"
	"log/slog"
	"os"

	"github.com/ngicks/go-common/contextkey"
	"github.com/spf13/cobra"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman"
	"github.com/ngicks/cmdman/common/config"
	"github.com/ngicks/cmdman/common/pkg/loggerfactory"
)

func Execute(ctx context.Context) error {
	return rootCmd().ExecuteContext(ctx)
}

// rootFlags carries the root command's persistent --config flag. The flags
// that set config fields (--data-dir, --runtime-dir) are defined by the
// generated config.ConfigPartial.RegisterFlags and read back from the parsed
// flag set by loadConfig, so they need no field here.
type rootFlags struct {
	config string
}

func rootCmd() *cobra.Command {
	var (
		logConfig   *loggerfactory.Config
		rf          rootFlags
		flagVersion bool
	)

	cmd := &cobra.Command{
		Use:   "cmdman",
		Short: "command manager",
		Long: `cmdman, the command manager, is a simple command daemon.
It's the podman without pods, or the tmux without terminals.
It simply starts a monitor process and the monitor damonizes itself and starts specified commands.`,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		// Hidden so that completing co<TAB> resolves among compose / config
		// without the built-in completion command competing; `cmdman
		// completion <shell>` still works.
		CompletionOptions: cobra.CompletionOptions{HiddenDefaultCmd: true},
		PersistentPreRun: func(cmd *cobra.Command, args []string) {
			if err := loggerfactory.ReadEnv(logConfig, "cmdman", os.Environ()); err != nil {
				fmt.Fprintln(os.Stderr, "warning:", err)
			}
			logger := loggerfactory.BuildLogger(logConfig)
			slog.SetDefault(logger)
			cmd.SetContext(contextkey.WithSlogLogger(cmd.Context(), logger))
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if flagVersion {
				return runVersion(cmd, args)
			}
			return runRoot(cmd, args)
		},
	}

	logConfig = loggerfactory.RegisterFlags(cmd.PersistentFlags())
	cmd.Flags().BoolVar(&flagVersion, "version", false, "alias for the version subcommand")

	flags := cmd.PersistentFlags()
	flags.StringVar(&rf.config, "config", "",
		"Config file path; overrides $"+cmdman.ENV_CMDMAN_CONF+" and the default location")
	new(config.ConfigPartial).RegisterFlags(flags, "")

	versionCmd(cmd)
	configCmd(cmd, &rf)

	attachCmd(cmd, &rf)
	captureScreenCmd(cmd, &rf)
	cleanupCmd(cmd, &rf)
	createCmd(cmd, &rf)
	eventsCmd(cmd, &rf)
	inspectCmd(cmd, &rf)
	logsCmd(cmd, &rf)
	lsCmd(cmd, &rf)
	migrateCmd(cmd, &rf)
	muxCmd(cmd, &rf)
	restartCmd(cmd, &rf)
	rmCmd(cmd, &rf)
	runCmd(cmd, &rf)
	sendKeysCmd(cmd, &rf)
	signalCmd(cmd, &rf)
	startCmd(cmd, &rf)
	statusCmd(cmd, &rf)
	stopCmd(cmd, &rf)
	tuiCmd(cmd, &rf)
	waitCmd(cmd, &rf)

	composeCmd(cmd, &rf)

	return cmd
}

func runRoot(cmd *cobra.Command, _ []string) error {
	return cmd.Help()
}
