package commands

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/ngicks/pman/pmancli/pman/cli"
	"github.com/ngicks/pman/pmanlib/pman"
)

func statusSetCmd(parent *cobra.Command, rf *rootFlags) {
	var (
		flagDetail string
	)

	cmd := &cobra.Command{
		Use:   "set working|waiting|done [ID|NAME]",
		Short: "Set the status a command reports about itself",
		Long: `Set the status a command reports about itself, replacing any previous one.

Without ID|NAME the command is taken from PMAN_CMD_ID, which pman sets in
a command it supervises unless --inject-env=false was given. The command must
be running: the status lives in the monitor of the current run.`,
		Args:              cobra.RangeArgs(1, 2),
		ValidArgsFunction: completeReportedStatus(rf),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runStatusSet(cmd, args, rf, flagDetail)
		},
	}

	cmd.Flags().StringVar(
		&flagDetail, "detail", "",
		"Free-form detail shown beside the status; omitting it on a later set clears it",
	)

	parent.AddCommand(cmd)
}

func runStatusSet(
	cmd *cobra.Command,
	args []string,
	rf *rootFlags,
	detail string,
) error {
	target, err := cli.ResolveStatusTarget(args[1:], os.Getenv(pman.ENV_PMAN_CMD_ID))
	if err != nil {
		return err
	}

	svc, err := pmanService(cmd, rf)
	if err != nil {
		return err
	}
	defer svc.Close()

	return svc.SetReportedStatus(cmd.Context(), target, args[0], detail)
}
