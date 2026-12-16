package commands

import (
	"github.com/spf13/cobra"

	"github.com/ngicks/pman/pmancli/internal/libver"
	"github.com/ngicks/pman/pmancli/internal/versioninfo"
	"github.com/ngicks/pman/pmancli/pman/cli"
	"github.com/ngicks/pman/pmanlib/pman"
)

func versionCmd(parent *cobra.Command) {
	cmd := &cobra.Command{
		Use:               "version",
		Short:             "Print version information",
		Args:              cobra.NoArgs,
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE:              runVersion,
	}

	parent.AddCommand(cmd)
}

// runVersion writes to stdout so the output can be piped; cmd.Printf would
// route it to stderr.
func runVersion(cmd *cobra.Command, args []string) error {
	return cli.Version(
		cmd.OutOrStdout(),
		versioninfo.ReadVersionInfo(libver.Version, pman.Version()),
	)
}
