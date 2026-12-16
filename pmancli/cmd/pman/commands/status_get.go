package commands

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/ngicks/pman/pmancli/pman/cli"
	"github.com/ngicks/pman/pmanlib/pman"
)

func statusGetCmd(parent *cobra.Command, rf *rootFlags) {
	var (
		flagFormat string
	)

	cmd := &cobra.Command{
		Use:   "get [ID|NAME]",
		Short: "Print the status a command reports about itself",
		Long: `Print the status a command reports about itself.

Without ID|NAME the command is taken from PMAN_CMD_ID, which pman sets in
a command it supervises unless --inject-env=false was given. A command that
reported nothing - and one that is not running, which can hold no status -
prints nothing.`,
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeCommandNames(rf),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runStatusGet(cmd, args, rf, flagFormat)
		},
	}

	cmd.Flags().StringVar(&flagFormat, "format", "", cli.StatusFormatUsage())

	parent.AddCommand(cmd)
}

func runStatusGet(
	cmd *cobra.Command,
	args []string,
	rf *rootFlags,
	format string,
) error {
	target, err := cli.ResolveStatusTarget(args, os.Getenv(pman.ENV_PMAN_CMD_ID))
	if err != nil {
		return err
	}

	svc, err := pmanService(cmd, rf)
	if err != nil {
		return err
	}
	defer svc.Close()

	info, err := svc.GetReportedStatus(cmd.Context(), target)
	if err != nil {
		return err
	}
	return cli.RenderReportedStatus(cmd.OutOrStdout(), info, format)
}
