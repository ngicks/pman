package commands

import (
	"github.com/spf13/cobra"

	"github.com/ngicks/pman/common/model"
	"github.com/ngicks/pman/pmancli/pman/cli"
)

func healthcheckRunCmd(parent *cobra.Command, rf *rootFlags) {
	cmd := &cobra.Command{
		Use:   "run ID|NAME",
		Short: "Probe a running command once and record its health",
		Long: `Probe a running command once and record its health.

The command exits 0 when the probe passed. Otherwise it prints the health
status of the command and exits 1. A command that turns unhealthy gets its
--health-on-failure action.`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeCommandNames(rf, model.EventTypeRunning),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runHealthcheckRun(cmd, args, rf)
		},
	}

	parent.AddCommand(cmd)
}

func runHealthcheckRun(cmd *cobra.Command, args []string, rf *rootFlags) error {
	svc, err := pmanService(cmd, rf)
	if err != nil {
		return err
	}
	defer svc.Close()

	res, err := svc.HealthcheckRun(cmd.Context(), args[0])
	return cli.PrintHealthcheckRun(cmd.OutOrStdout(), res, err)
}
