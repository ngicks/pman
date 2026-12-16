package commands

import (
	"github.com/spf13/cobra"

	"github.com/ngicks/pman/pmancli/pman/cli"
	"github.com/ngicks/pman/pmanlib/pman/compose"
)

func composeStopCmd(parent *cobra.Command, rf *rootFlags, cf *composeFlags) {
	var (
		flagProgress string
		flagScale    int
		flagTimeout  string
	)

	cmd := &cobra.Command{
		Use:               "stop [COMMAND...]",
		Short:             "Stop running compose commands",
		Args:              scaleArgs(cobra.ArbitraryArgs, &flagScale),
		ValidArgsFunction: completeComposeCommands(rf, cf),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runComposeStop(cmd, rf, cf, args, flagScale, flagProgress, flagTimeout)
		},
	}

	cmd.Flags().StringVar(&flagProgress, "progress", "auto", cli.ProgressFlagUsage)
	addScaleFlag(cmd, &flagScale)
	addStopTimeoutFlag(cmd, &flagTimeout)
	_ = cmd.RegisterFlagCompletionFunc("progress", progressCompletions)

	parent.AddCommand(cmd)
}

func runComposeStop(
	cmd *cobra.Command,
	rf *rootFlags,
	cf *composeFlags,
	commandNames []string,
	scale int,
	progress string,
	timeoutValue string,
) error {
	timeout, err := stopTimeoutFlag(cmd, timeoutValue)
	if err != nil {
		return err
	}
	parallel, err := composeParallelOption(cmd, cf)
	if err != nil {
		return err
	}

	selection, err := compose.LoadOrProject(cf.normalizeOpts())
	if err != nil {
		return err
	}

	svc, err := pmanService(cmd, rf)
	if err != nil {
		return err
	}
	defer svc.Close()

	prog, err := resolveComposeProgress(cmd, progress, "stop")
	if err != nil {
		return err
	}
	defer prog.Close()

	result, err := compose.NewService(svc, compose.WithReporter(prog), parallel).Stop(
		cmd.Context(), selection, compose.StopOption{
			Targets: composeTargets(commandNames, scale),
			Timeout: timeout,
		})
	if err != nil {
		return err
	}

	return cli.StopResultErr(result.Stops)
}
