package commands

import (
	"cmp"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/ngicks/cmdman/cmdmancli/cmdman/cli"
	"github.com/ngicks/cmdman/cmdmanlib/cmdman"
	"github.com/ngicks/cmdman/common/config"
	"github.com/ngicks/cmdman/common/logdriver"
	"github.com/ngicks/cmdman/common/model"
	"github.com/ngicks/cmdman/common/pkg/hrstr"
)

type createFlags struct {
	Name            string
	Dir             string
	Env             []string
	ImportHostEnv   bool
	InjectEnv       bool
	Label           []string
	Restart         string
	StopSignal      string
	StopTimeout     string
	Rm              bool
	Tty             bool
	ScrollbackBytes int
	LogDriver       string
	LogOpts         []string
	Replace         bool
	LifecycleHooks  string
}

func bindCreateFlags(cmd *cobra.Command, f *createFlags) {
	flags := cmd.Flags()
	flags.StringVarP(&f.Name, "name", "n", "", "Human-readable unique name")
	flags.StringVarP(&f.Dir, "workdir", "w", "", "Working directory for the command")
	flags.StringArrayVarP(&f.Env, "env", "E", nil, "Environment variable KEY=VALUE (repeatable)")
	flags.BoolVar(
		&f.ImportHostEnv,
		"import-host-env",
		true,
		"Import the host environment as the base; --env entries override it. "+
			"Set to false to start from an empty environment plus --env",
	)
	flags.BoolVar(
		&f.InjectEnv,
		"inject-env",
		true,
		"Set CMDMAN_DATA_DIR, CMDMAN_RUNTIME_DIR, CMDMAN_CMD_DATA_DIR, "+
			"CMDMAN_CMD_ID and CMDMAN_CMD_NAME for this command. Set to false to keep the values "+
			"inherited from an outer cmdman",
	)
	flags.StringArrayVarP(&f.Label, "label", "l", nil, "Metadata label KEY=VALUE (repeatable)")
	flags.StringVar(
		&f.Restart,
		"restart",
		string(model.RestartPolicyNo),
		"Restart policy: no, on-failure[:max-retries], always",
	)
	flags.StringVar(&f.StopSignal, "stop-signal", model.DefaultStopSignal, "Default stop signal")
	flags.StringVar(
		&f.StopTimeout,
		"stop-timeout",
		"",
		"Time a stop waits after the stop signal before SIGKILL, as integer seconds "+
			"or a duration like 1m30s (default 10s when unset)",
	)
	flags.BoolVar(&f.Rm, "rm", false, "Auto-remove on exit")
	flags.BoolVarP(&f.Tty, "tty", "t", false, "Allocate a pseudo-TTY")
	flags.IntVar(
		&f.ScrollbackBytes,
		"scrollback-bytes",
		config.DefaultScrollbackBytes,
		"Scrollback buffer size in bytes",
	)
	flags.StringVar(
		&f.LogDriver,
		"log-driver",
		"",
		"Log driver: k8s-file, none (default from config)",
	)
	flags.StringArrayVar(
		&f.LogOpts,
		"log-opt",
		nil,
		"Log driver option KEY=VALUE (repeatable; k8s-file: path, max-size, max-file)",
	)
	flags.BoolVar(
		&f.Replace,
		"replace",
		false,
		"Replace the stopped command of the same --name; refused while it is running",
	)

	flags.StringVar(
		&f.LifecycleHooks,
		"lifecycle-hooks",
		"",
		"Read lifecycle hooks run around create, start, stop and rm from a YAML or JSON "+
			"file (- for stdin), in the syntax of a compose command's hooks: list",
	)

	_ = cmd.RegisterFlagCompletionFunc("restart", restartPolicyCompletions)
	_ = cmd.RegisterFlagCompletionFunc("stop-signal", signalCompletions)
	_ = cmd.RegisterFlagCompletionFunc("log-driver", logDriverCompletions)
}

func createCmd(parent *cobra.Command, rf *rootFlags) {
	var flags createFlags

	cmd := &cobra.Command{
		Use:   "create [flags] -- COMMAND [ARGS...]",
		Short: "Create a new command without starting it",
		Args:  cobra.MinimumNArgs(1),
		// Positional args are an executable and its arguments; the shell's
		// default file completion is the right behavior, so ValidArgsFunction
		// is intentionally left unset.
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCreate(cmd, args, rf, &flags)
		},
	}

	bindCreateFlags(cmd, &flags)

	parent.AddCommand(cmd)
}

func runCreate(
	cmd *cobra.Command,
	args []string,
	rf *rootFlags,
	flags *createFlags,
) error {
	id, name, err := doCreate(cmd, args, rf, flags)
	if id != "" {
		// A create_post hook that fails leaves the command created.
		fmt.Fprintln(cmd.OutOrStdout(), cmp.Or(name, id))
	}
	return err
}

// doCreate treats args as the supervised command's argv. It returns the
// generated ID and the optional configured name of the command it created,
// which a failed create_post hook returns along with its error.
func doCreate(
	cmd *cobra.Command,
	args []string,
	rf *rootFlags,
	flags *createFlags,
) (id, name string, err error) {
	svc, err := cmdmanService(cmd, rf)
	if err != nil {
		return "", "", err
	}
	defer svc.Close()

	labels, err := parseLabels(flags.Label)
	if err != nil {
		return "", "", err
	}

	logOpts, err := parseLogOpts(flags.LogOpts)
	if err != nil {
		return "", "", err
	}

	restartPolicy := model.RestartPolicyNo
	var maxRetries int
	if flags.Restart != "" {
		restartPolicy, maxRetries, err = model.ParseRestartPolicy(flags.Restart)
		if err != nil {
			return "", "", err
		}
	}

	var stopTimeout time.Duration
	if cmd.Flags().Changed("stop-timeout") {
		stopTimeout, err = hrstr.ParseTimeout(flags.StopTimeout)
		if err != nil {
			return "", "", fmt.Errorf("--stop-timeout: %w", err)
		}
	}

	var lifecycleHooks []model.LifecycleHook
	if flags.LifecycleHooks != "" {
		lifecycleHooks, err = cli.ReadLifecycleHooksFile(
			flags.LifecycleHooks, cmd.InOrStdin(), cmd.ErrOrStderr())
		if err != nil {
			return "", "", fmt.Errorf("--lifecycle-hooks: %w", err)
		}
	}

	result, err := svc.Create(cmd.Context(), cmdman.CreateRequest{
		Name:            flags.Name,
		Dir:             flags.Dir,
		Env:             flags.Env,
		ImportHostEnv:   &flags.ImportHostEnv,
		InjectEnv:       &flags.InjectEnv,
		Labels:          labels,
		RestartPolicy:   restartPolicy,
		MaxRetries:      maxRetries,
		StopSignal:      flags.StopSignal,
		StopTimeout:     stopTimeout,
		AutoRemove:      flags.Rm,
		Tty:             flags.Tty,
		ScrollbackBytes: flags.ScrollbackBytes,
		LogDriver:       logdriver.LogDriver(flags.LogDriver),
		LogOpts:         logOpts,
		Argv:            args,
		Replace:         flags.Replace,
		LifecycleHooks:  lifecycleHooks,
		Lifecycle:       lifecycleOption(cmd),
	})
	if result == nil {
		return "", "", err
	}
	return result.ID, result.Name, err
}
