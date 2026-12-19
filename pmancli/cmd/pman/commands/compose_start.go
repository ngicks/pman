package commands

import (
	"github.com/spf13/cobra"

	"github.com/ngicks/pman/pmancli/pman/cli"
	"github.com/ngicks/pman/pmanlib/pman/compose"
)

func composeStartCmd(parent *cobra.Command, rf *rootFlags, cf *composeFlags) {
	var (
		flagProgress string
		flagScale    int
	)

	cmd := &cobra.Command{
		Use:               "start [COMMAND...]",
		Short:             "Start compose commands honoring after.Condition",
		Args:              scaleArgs(cobra.ArbitraryArgs, &flagScale),
		ValidArgsFunction: completeComposeCommands(rf, cf),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runComposeStart(cmd, rf, cf, args, flagScale, flagProgress)
		},
	}

	cmd.Flags().StringVar(&flagProgress, "progress", "auto", cli.ProgressFlagUsage)
	addScaleFlag(cmd, &flagScale)
	_ = cmd.RegisterFlagCompletionFunc("progress", progressCompletions)

	parent.AddCommand(cmd)
}

func runComposeStart(
	cmd *cobra.Command,
	rf *rootFlags,
	cf *composeFlags,
	commandNames []string,
	scale int,
	progress string,
) error {
	selection, err := compose.LoadOrProject(cf.normalizeOpts())
	if err != nil {
		return err
	}

	svc, notes, err := startingService(cmd, rf)
	if err != nil {
		return err
	}
	defer svc.Close()
	defer notes.Print()

	prog, err := resolveComposeProgress(cmd, progress, "start")
	if err != nil {
		return err
	}
	notes.Above(prog)
	defer prog.Close()

	result, err := compose.NewService(svc, compose.WithReporter(prog)).Start(
		cmd.Context(), selection, compose.StartOption{
			Targets: composeTargets(commandNames, scale),
		})
	if err != nil {
		return err
	}

	return cli.StartResultErr(result.Starts)
}
