package commands

import (
	"github.com/spf13/cobra"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman"
	"github.com/ngicks/cmdman/cmdmanlib/cmdman/model"
)

func startCmd(parent *cobra.Command, rf *rootFlags) {
	cmd := &cobra.Command{
		Use:               "start ID_OR_NAME",
		Short:             "Start a created command",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeCommandNames(rf, model.EventTypeCreated),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runStart(cmd, args, rf)
		},
	}

	parent.AddCommand(cmd)
}

func runStart(cmd *cobra.Command, args []string, rf *rootFlags) error {
	return doStart(cmd, args[0], rf)
}

func doStart(cmd *cobra.Command, idOrName string, rf *rootFlags) error {
	svc, printSkews, err := startingService(cmd, rf)
	if err != nil {
		return err
	}
	defer svc.Close()
	defer printSkews()

	return svc.Start(cmd.Context(), cmdman.StartRequest{
		IDOrName:  idOrName,
		Lifecycle: lifecycleOption(cmd),
	})
}
