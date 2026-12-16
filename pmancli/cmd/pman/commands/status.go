package commands

import (
	"github.com/spf13/cobra"
)

func statusCmd(parent *cobra.Command, rf *rootFlags) {
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Read and write the status a command reports about itself",
		Long: `Read and write the status a command reports about itself.

The status is one of working, waiting or done, plus an optional detail. It is
held by the monitor of the current run: it is cleared when the command restarts
and is gone once the command exits.

A command pman supervises gets PMAN_CMD_ID in its environment unless it was
created with --inject-env=false, so a command reports about itself with no
argument at all:

  pman status set waiting --detail "needs input"

From outside, name the command instead:

  pman status get my-command`,
	}

	statusSetCmd(cmd, rf)
	statusGetCmd(cmd, rf)
	statusDeleteCmd(cmd, rf)

	parent.AddCommand(cmd)
}
