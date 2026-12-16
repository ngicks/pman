package commands

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/ngicks/pman/pmancli/pman/cli"
	"github.com/ngicks/pman/pmanlib/pman"
)

func statusDeleteCmd(parent *cobra.Command, rf *rootFlags) {
	cmd := &cobra.Command{
		Use:   "delete [ID|NAME]",
		Short: "Clear the status a command reports about itself",
		Long: `Clear the status a command reports about itself.

Without ID|NAME the command is taken from PMAN_CMD_ID, which pman sets in
a command it supervises unless --inject-env=false was given. The command must
be running: the status lives in the monitor of the current run.`,
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeCommandNames(rf, runningStates...),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runStatusDelete(cmd, args, rf)
		},
	}

	parent.AddCommand(cmd)
}

func runStatusDelete(cmd *cobra.Command, args []string, rf *rootFlags) error {
	target, err := cli.ResolveStatusTarget(args, os.Getenv(pman.ENV_PMAN_CMD_ID))
	if err != nil {
		return err
	}

	svc, err := pmanService(cmd, rf)
	if err != nil {
		return err
	}
	defer svc.Close()

	return svc.DeleteReportedStatus(cmd.Context(), target)
}
