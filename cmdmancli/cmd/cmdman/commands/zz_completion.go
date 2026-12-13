package commands

import (
	"strings"

	"github.com/spf13/cobra"

	"github.com/ngicks/cmdman/cmdmancli/cmdman/tui"
	"github.com/ngicks/cmdman/cmdmanlib/cmdman"
	"github.com/ngicks/cmdman/cmdmanlib/cmdman/compose"
	"github.com/ngicks/cmdman/cmdmanlib/cmdman/frame"
	"github.com/ngicks/cmdman/common/model"
)

// runningStates are the states in which a command owns a live monitor / PTY and
// can be attached to, signalled, or stopped.
var runningStates = []model.EventType{model.EventTypeStarting, model.EventTypeRunning}

// completeCommandNames returns a [cobra.CompletionFunc] that completes a command
// target (NAME, falling back to ID) from the cmdman store. When states is
// non-empty only commands in one of those states are offered. Already-supplied
// positional arguments are filtered out so repeated targets are not
// re-suggested.
func completeCommandNames(
	rf *rootFlags,
	states ...model.EventType,
) cobra.CompletionFunc {
	stateSet := make(map[model.EventType]struct{}, len(states))
	for _, s := range states {
		stateSet[s] = struct{}{}
	}

	return func(
		cmd *cobra.Command,
		args []string,
		toComplete string,
	) ([]cobra.Completion, cobra.ShellCompDirective) {
		svc, err := cmdmanService(cmd, rf)
		if err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		defer svc.Close()

		entries, err := svc.List(cmd.Context(), cmdman.ListRequest{AllStates: true})
		if err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}

		seen := make(map[string]struct{}, len(args))
		for _, a := range args {
			seen[a] = struct{}{}
		}

		var out []cobra.Completion
		for _, e := range entries {
			if len(stateSet) > 0 {
				if _, ok := stateSet[e.State]; !ok {
					continue
				}
			}
			cand := e.Name
			if cand == "" {
				cand = e.ID
			}
			if _, ok := seen[cand]; ok {
				continue
			}
			if !strings.HasPrefix(cand, toComplete) {
				continue
			}
			out = append(out, cobra.CompletionWithDesc(cand, string(e.State)))
		}
		return out, cobra.ShellCompDirectiveNoFileComp
	}
}

// completeComposeCommands returns a [cobra.CompletionFunc] that completes the
// service names of the selected compose project. Names come from the loaded
// compose spec when available, otherwise from the project's stored commands.
// Already-supplied positional arguments are filtered out.
func completeComposeCommands(
	rf *rootFlags,
	cf *composeFlags,
) cobra.CompletionFunc {
	return func(
		cmd *cobra.Command,
		args []string,
		toComplete string,
	) ([]cobra.Completion, cobra.ShellCompDirective) {
		// Keys after a `--` separator (e.g. compose send-keys) are arbitrary and
		// must not be completed as command names.
		if dash := cmd.ArgsLenAtDash(); dash >= 0 && len(args) >= dash {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}

		names := composeCommandNames(cmd, rf, cf)

		seen := make(map[string]struct{}, len(args))
		for _, a := range args {
			seen[a] = struct{}{}
		}

		var out []cobra.Completion
		for _, n := range names {
			if _, ok := seen[n]; ok {
				continue
			}
			if !strings.HasPrefix(n, toComplete) {
				continue
			}
			out = append(out, n)
		}
		return out, cobra.ShellCompDirectiveNoFileComp
	}
}

// completeFirstComposeCommand is completeComposeCommands for a verb whose
// first argument alone is a compose command name.
func completeFirstComposeCommand(rf *rootFlags, cf *composeFlags) cobra.CompletionFunc {
	complete := completeComposeCommands(rf, cf)
	return func(
		cmd *cobra.Command,
		args []string,
		toComplete string,
	) ([]cobra.Completion, cobra.ShellCompDirective) {
		if len(args) > 0 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return complete(cmd, args, toComplete)
	}
}

// composeCommandNames resolves the candidate compose service names for the
// current selection, returning nil on any error so completion degrades to no
// suggestions rather than failing.
func composeCommandNames(
	cmd *cobra.Command,
	rf *rootFlags,
	cf *composeFlags,
) []string {
	selection, err := compose.LoadOrProject(cf.normalizeOpts())
	if err != nil {
		return nil
	}

	if selection.Spec != nil {
		names := make([]string, 0, len(selection.Spec.Commands))
		for _, c := range selection.Spec.Commands {
			names = append(names, c.Name)
		}
		return names
	}

	svc, err := cmdmanService(cmd, rf)
	if err != nil {
		return nil
	}
	defer svc.Close()

	statuses, err := compose.NewService(svc).Ps(cmd.Context(), selection, compose.PsOption{})
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(statuses))
	for _, s := range statuses {
		// An intermediate's command may have no replica left to act on.
		if s.Intermediate != "" {
			continue
		}
		names = append(names, s.Command)
	}
	return names
}

// completeComposeFile completes the compose -f/--file flag with the names of
// projects discoverable under the default compose dir, while still letting the
// shell offer its default file-path completion (ShellCompDirectiveDefault).
func completeComposeFile(
	_ *cobra.Command,
	_ []string,
	toComplete string,
) ([]cobra.Completion, cobra.ShellCompDirective) {
	names, err := compose.ListNamedProjects()
	if err != nil {
		return nil, cobra.ShellCompDirectiveDefault
	}
	var out []cobra.Completion
	for _, n := range names {
		if strings.HasPrefix(n, toComplete) {
			out = append(out, n)
		}
	}
	return out, cobra.ShellCompDirectiveDefault
}

// completeFrameDefs completes the optional DEF argument of `mux frame show`
// with the def names discoverable under the frame config dir, while still
// letting the shell offer its default file-path completion
// (ShellCompDirectiveDefault): DEF is a bare name or a path to a def file.
func completeFrameDefs(
	_ *cobra.Command,
	args []string,
	toComplete string,
) ([]cobra.Completion, cobra.ShellCompDirective) {
	if len(args) != 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	names, err := frame.ListNamedDefs()
	if err != nil {
		return nil, cobra.ShellCompDirectiveDefault
	}
	var out []cobra.Completion
	for _, n := range names {
		if strings.HasPrefix(n, toComplete) {
			out = append(out, n)
		}
	}
	return out, cobra.ShellCompDirectiveDefault
}

// completeComposeMuxLayout completes the optional layout argument with the
// project's layout names, best-effort (a load failure yields no completions).
func completeComposeMuxLayout(cf *composeFlags) cobra.CompletionFunc {
	return func(
		cmd *cobra.Command,
		args []string,
		toComplete string,
	) ([]string, cobra.ShellCompDirective) {
		if len(args) != 0 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		selection, err := compose.ResolveMuxSelection(cf.normalizeOpts())
		if err != nil || selection.Spec == nil || selection.Spec.Mux == nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		var names []string
		for _, l := range selection.Spec.Mux.Layouts {
			names = append(names, l.Name)
		}
		return names, cobra.ShellCompDirectiveNoFileComp
	}
}

// signalCompletions offers the common POSIX signal names. hrstr.ParseSignal also
// accepts bare names (TERM) and numbers (15); these canonical hints cover the
// usual cases without enumerating every platform signal.
var signalCompletions = cobra.FixedCompletions(
	[]cobra.Completion{
		"SIGTERM", "SIGKILL", "SIGINT", "SIGHUP", "SIGQUIT",
		"SIGUSR1", "SIGUSR2", "SIGSTOP", "SIGCONT", "SIGWINCH",
	},
	cobra.ShellCompDirectiveNoFileComp,
)

// waitConditionCompletions offers the states accepted by `wait --condition`.
var waitConditionCompletions = cobra.FixedCompletions(
	[]cobra.Completion{
		string(model.EventTypeStopped),
		string(model.EventTypeCreated),
		string(model.EventTypeStarting),
		string(model.EventTypeRunning),
		string(model.EventTypeExited),
		string(model.EventTypeFailed),
	},
	cobra.ShellCompDirectiveNoFileComp,
)

// progressCompletions offers the modes accepted by the compose `--progress` flag.
var progressCompletions = cobra.FixedCompletions(
	[]cobra.Completion{"auto", "tty", "json", "quiet"},
	cobra.ShellCompDirectiveNoFileComp,
)

// tabCompletions offers the tabs accepted by the tui `--tab` flag, derived from
// the tui package's canonical tab table so the two never drift.
func tabCompletions(
	*cobra.Command,
	[]string,
	string,
) ([]cobra.Completion, cobra.ShellCompDirective) {
	keys := tui.TabKeys()
	out := make([]cobra.Completion, len(keys))
	for i, k := range keys {
		out[i] = cobra.Completion(k)
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}

// restartPolicyCompletions offers the policies accepted by `--restart`.
var restartPolicyCompletions = cobra.FixedCompletions(
	[]cobra.Completion{"no", "on-failure", "always"},
	cobra.ShellCompDirectiveNoFileComp,
)

// logDriverCompletions offers the drivers accepted by `--log-driver`.
var logDriverCompletions = cobra.FixedCompletions(
	[]cobra.Completion{"k8s-file", "none"},
	cobra.ShellCompDirectiveNoFileComp,
)

// completeReportedStatus completes the positional arguments of `status set`:
// the status vocabulary first, then a running command to report about.
func completeReportedStatus(rf *rootFlags) cobra.CompletionFunc {
	return func(
		cmd *cobra.Command,
		args []string,
		toComplete string,
	) ([]cobra.Completion, cobra.ShellCompDirective) {
		switch len(args) {
		case 0:
			var out []cobra.Completion
			for _, s := range []string{
				cmdman.ReportedStatusWorking,
				cmdman.ReportedStatusWaiting,
				cmdman.ReportedStatusDone,
			} {
				if strings.HasPrefix(s, toComplete) {
					out = append(out, s)
				}
			}
			return out, cobra.ShellCompDirectiveNoFileComp
		case 1:
			// nil args, not the real ones: the status word already consumed is
			// not a command name that should be filtered out of the candidates.
			return completeCommandNames(rf, runningStates...)(cmd, nil, toComplete)
		default:
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
	}
}
