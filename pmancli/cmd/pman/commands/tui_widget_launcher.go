package commands

import (
	"github.com/spf13/cobra"

	"github.com/ngicks/pman/pmancli/pman/cli"
	"github.com/ngicks/pman/pmancli/pman/tui"
)

func tuiWidgetLauncherCmd(parent *cobra.Command, rf *rootFlags, noQuit *bool) {
	var flagWorkDir string

	cmd := &cobra.Command{
		Use:   "launcher",
		Short: "Quick-launch selector: locations left, their compose projects right",
		Long: `Run the quick-launch selector.

The left pane lists target locations — with the input empty, the directories you
have brought projects up in, most recent first, then the directories the projects
named under pman's config compose/ directory declare with work_dir:, sorted by
the name each row shows; typing widens that to everything the filter reaches. The
right pane lists the compose projects at the location under the cursor, toggled
on or off: one brought up before arrives on, one known only from the config
compose/ directory arrives off until space turns it on. A project named there
that declares no work_dir: belongs to no directory of its own, so it is offered
at every location: select or type the directory you want it in, and it starts
there. Type to filter; tab completes the path over the locations and the
directories on disk, and lists the candidates it cannot choose between — tab and
shift+tab then put them in the input one at a time and enter accepts the one it
stands on.
Otherwise enter steps input -> locations -> projects, and esc drops the list —
taking back whatever it put in the input — before it walks the zones back and
dismisses. On a list, s starts the enabled projects and S launches and lands in
one; d tears a project's dashboard down and leaves its commands running, and D
stops and removes those commands after a y on the note line — any other key
takes the question back. In the input every key is text, so ctrl+c is the
dismissal that works from anywhere (unless --no-quit took the quit keys away).

The selector fills its window, so the popup framing belongs to the multiplexer.
Bind it as a tmux popup to summon it from anywhere:

  bind-key -n M-Space display-popup -E -w 80% -h 60% 'pman tui widget launcher'`,
		Args:              cobra.NoArgs,
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runTuiWidget(cmd, args, rf, cli.TUIWidgetOptions{
				Widget:  tui.WidgetLauncher,
				WorkDir: flagWorkDir,
				NoQuit:  *noQuit,
			})
		},
	}

	cmd.Flags().StringVarP(&flagWorkDir, "workdir", "w", "",
		"Override the effective work directory for compose project discovery")

	parent.AddCommand(cmd)
}
