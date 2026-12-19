package commands

import (
	"github.com/spf13/cobra"
)

func healthcheckCmd(parent *cobra.Command, rf *rootFlags) {
	cmd := &cobra.Command{
		Use:   "healthcheck",
		Short: "Run the healthchecks of commands",
		Long: `Run the healthchecks of commands.

A command created with --health-cmd has a healthcheck. A timer runs
"pman healthcheck run" for the command every --health-interval while it runs;
the healthcheck_scheduler configuration key chooses what keeps that timer.`,
	}

	healthcheckRunCmd(cmd, rf)

	parent.AddCommand(cmd)
}
