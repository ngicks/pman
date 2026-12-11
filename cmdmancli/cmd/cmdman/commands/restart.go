package commands

import (
	"github.com/spf13/cobra"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman"
	"github.com/ngicks/cmdman/cmdmanlib/pkg/hrstr"
)

func restartCmd(parent *cobra.Command, rf *rootFlags) {
	var (
		flagSignal       string
		flagTimeout      string
		flagIgnoreErrors bool
	)

	cmd := &cobra.Command{
		Use:               "restart [flags] ID|NAME [ID|NAME...]",
		Short:             "Stop and start commands (alias of stop followed by start)",
		Args:              cobra.MinimumNArgs(1),
		ValidArgsFunction: completeCommandNames(rf, runningStates...),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runRestart(cmd, args, rf, flagSignal, flagTimeout, flagIgnoreErrors)
		},
	}

	cmd.Flags().
		StringVarP(&flagSignal, "signal", "s", "", "Signal to send before waiting for shutdown")
	addStopTimeoutFlag(cmd, &flagTimeout)
	cmd.Flags().BoolVar(&flagIgnoreErrors, "ignore-errors", false,
		"Exit 0 even when some targets failed; failures are still printed")
	_ = cmd.RegisterFlagCompletionFunc("signal", signalCompletions)

	parent.AddCommand(cmd)
}

func runRestart(
	cmd *cobra.Command,
	args []string,
	rf *rootFlags,
	sigName string,
	timeoutValue string,
	ignoreErrors bool,
) error {
	if sigName != "" {
		if _, _, err := hrstr.ParseSignal(sigName); err != nil {
			return err
		}
	}
	timeout, err := stopTimeoutFlag(cmd, timeoutValue)
	if err != nil {
		return err
	}

	svc, printSkews, err := startingService(cmd, rf)
	if err != nil {
		return err
	}
	defer svc.Close()
	defer printSkews()

	results, err := svc.Restart(cmd.Context(), cmdman.RestartRequest{
		Targets:   args,
		Signal:    sigName,
		Timeout:   timeout,
		Lifecycle: lifecycleOption(cmd),
	})
	if err != nil {
		return err
	}
	return reportTargetErrors(cmd.ErrOrStderr(), "restart", ignoreErrors,
		func(yield func(string, error) bool) {
			for _, result := range results {
				if !yield(result.ID, result.Err) {
					return
				}
			}
		})
}
