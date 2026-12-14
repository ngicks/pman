package commands

import (
	"github.com/spf13/cobra"
)

// cleanupCmd registers the hidden `cmdman __cleanup` subcommand: the exit
// command pmon runs once a monitor exits. It folds the monitor's state files
// into the store and removes an auto-remove command whose run exited. It is
// internal and excluded from help and completion.
func cleanupCmd(parent *cobra.Command, rf *rootFlags) {
	var (
		flagId string
	)

	cmd := &cobra.Command{
		Use:               "__cleanup --id ID",
		Short:             "Internal: fold a command's monitor state after the monitor exits",
		Hidden:            true,
		Args:              cobra.NoArgs,
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCleanup(cmd, args, rf, flagId)
		},
	}

	cmd.Flags().StringVar(&flagId, "id", "", "Exact ID of the command whose monitor exited")
	_ = cmd.MarkFlagRequired("id")

	parent.AddCommand(cmd)
}

func runCleanup(cmd *cobra.Command, _ []string, rf *rootFlags, id string) error {
	svc, err := cmdmanService(cmd, rf)
	if err != nil {
		return err
	}
	defer svc.Close()

	return svc.FoldAndCleanup(cmd.Context(), id)
}
