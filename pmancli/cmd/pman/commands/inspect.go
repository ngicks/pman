package commands

import (
	"github.com/spf13/cobra"

	"github.com/ngicks/pman/pmancli/pman/cli"
)

func inspectCmd(parent *cobra.Command, rf *rootFlags) {
	var (
		flagFormat string
	)

	cmd := &cobra.Command{
		Use:               "inspect ID|NAME",
		Short:             "Show merged command definition, runtime state, and exit history",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeCommandNames(rf),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runInspect(cmd, args, rf, flagFormat)
		},
	}

	cmd.Flags().StringVar(&flagFormat, "format", "", cli.InspectFormatUsage())

	parent.AddCommand(cmd)
}

func runInspect(
	cmd *cobra.Command,
	args []string,
	rf *rootFlags,
	format string,
) error {
	svc, err := pmanService(cmd, rf)
	if err != nil {
		return err
	}
	defer svc.Close()

	out, err := svc.Inspect(cmd.Context(), args[0])
	if err != nil {
		return err
	}

	return cli.RenderInspect(cmd.OutOrStdout(), out, format)
}
