package commands

import (
	"context"

	"github.com/spf13/cobra"

	"github.com/ngicks/pman/pmancli/pman/cli"
	"github.com/ngicks/pman/pmanlib/pman/mux"
)

func muxUpCmd(parent *cobra.Command, rf *rootFlags, parentSession *string) {
	var flagSession string

	cmd := &cobra.Command{
		Use:   "up [path]",
		Short: "Open a multiplexer dashboard for pman commands",
		Long: `Open a multiplexer dashboard described by a layout file.

Each leaf references a pman command (by ID or NAME); panes run pman attach
by default, or pman logs when mode: logs.

The layout file is a YAML document with a top-level mux: section. With no path
argument (or "-"), the spec is read from stdin.

With no --session, the dashboard targets the current tmux session when run
inside tmux, otherwise a session named "pman".`,
		Args: cobra.MaximumNArgs(1),
		// The positional arg is a layout file path; file completion is appropriate.
		RunE: func(cmd *cobra.Command, args []string) error {
			sess := flagSession
			if !cmd.Flags().Changed("session") && parentSession != nil {
				sess = *parentSession
			}
			return runMuxUp(cmd, rf, args, sess)
		},
	}
	cmd.Flags().StringVarP(
		&flagSession, "session", "s", "",
		"Target tmux session (default: current session when inside tmux, else pman)",
	)

	parent.AddCommand(cmd)
}

func runMuxUp(
	cmd *cobra.Command,
	rf *rootFlags,
	args []string,
	session string,
) error {
	op := func(ctx context.Context) error {
		return muxUpOp(ctx, cmd, rf, args, session)
	}

	path := specPathArg(args)
	if path == "-" {
		// The spec exists only on this process's stdin, so there is no file for
		// a worker to re-read (see openSpecSource).
		return cli.RunMuxOp(cmd.Context(), cli.MuxOpOptions{InProcess: true}, op)
	}

	logName, err := muxSpecLogName(cmd.Context(), path, session)
	if err != nil {
		return err
	}
	svc, err := pmanService(cmd, rf)
	if err != nil {
		return err
	}
	defer svc.Close()

	opts := muxOpOptions(cmd, svc, logName)
	return cli.RunMuxOp(cmd.Context(), opts, op)
}

// muxUpOp is everything `mux up` does, split out so [cli.RunMuxOp] decides
// where it runs: here, or in a worker that outlives the invoking pane.
func muxUpOp(
	ctx context.Context,
	cmd *cobra.Command,
	rf *rootFlags,
	args []string,
	session string,
) error {
	src, closer, err := openSpecSource(specPathArg(args))
	if err != nil {
		return err
	}
	defer closer()

	spec, err := mux.Decode(src)
	if err != nil {
		return err
	}

	svc, err := pmanService(cmd, rf)
	if err != nil {
		return err
	}
	defer svc.Close()

	cfg := svc.Config()
	built, err := mux.Build(ctx, mux.BuildOptions{
		Spec: spec,
		// Standalone mux names concrete pman commands, so there is no replica
		// cycling (nil counter). A leaf may still pin an explicit scale index,
		// which resolves the suffixed command name "<leaf>-<scaleIndex>".
		Resolver: svc.MuxResolver(),
		Replicas: nil,
		Opts:     mux.PaneArgvOpts{Config: cfg},
	})
	if err != nil {
		return err
	}

	return mux.Run(ctx, built, mux.RunOptions{
		SessionName: session,
		Config:      cfg,
		Svc:         cli.NewFrameSvc(svc),
		Stdout:      cmd.OutOrStdout(),
	})
}
