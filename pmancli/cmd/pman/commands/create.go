package commands

import (
	"cmp"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/ngicks/pman/common/config"
	"github.com/ngicks/pman/common/logdriver"
	"github.com/ngicks/pman/common/model"
	"github.com/ngicks/pman/common/pkg/hrstr"
	"github.com/ngicks/pman/pmancli/pman/cli"
	"github.com/ngicks/pman/pmanlib/pman"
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
	Health          healthFlags
}

// healthFlags are the healthcheck flags of create and run.
type healthFlags struct {
	Cmd         string
	Interval    string
	Timeout     string
	Retries     int
	StartPeriod string
	OnFailure   string
	None        bool

	StartInterval   string
	StartupCmd      string
	StartupInterval string
	StartupTimeout  string
	StartupRetries  int
	StartupSuccess  int
	MaxLogCount     int
	MaxLogSize      int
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
		"Set PMAN_DATA_DIR, PMAN_RUNTIME_DIR, PMAN_TRANSIENT_STORE, PMAN_CMD_DATA_DIR, "+
			"PMAN_CMD_ID and PMAN_CMD_NAME for this command. Set to false to keep the values "+
			"inherited from an outer pman",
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

	flags.StringVar(
		&f.Health.Cmd,
		"health-cmd",
		"",
		"Healthcheck probe: a JSON array is the argv; any other string runs as sh -c STRING; "+
			"none creates the command without a healthcheck",
	)
	flags.StringVar(
		&f.Health.Interval,
		"health-interval",
		"",
		"Time between two probes, as integer seconds or a duration like 1m30s, "+
			"or disable to run no timer (default 30s)",
	)
	flags.StringVar(
		&f.Health.Timeout,
		"health-timeout",
		"",
		"Time a probe may run before it counts as failed (default 30s)",
	)
	flags.IntVar(
		&f.Health.Retries,
		"health-retries",
		0,
		"Consecutive failed probes that make the command unhealthy (default 3)",
	)
	flags.StringVar(
		&f.Health.StartPeriod,
		"health-start-period",
		"",
		"Time after the start during which a failed probe of a starting command "+
			"does not count (default 0)",
	)
	flags.StringVar(
		&f.Health.OnFailure,
		"health-on-failure",
		"",
		"Action on a command that turns unhealthy: none, kill, stop, restart (default none)",
	)
	flags.StringVar(
		&f.Health.StartInterval,
		"health-start-interval",
		"",
		"Time between two probes while the command is starting within the start period "+
			"(default: the --health-interval value)",
	)
	flags.StringVar(
		&f.Health.StartupCmd,
		"health-startup-cmd",
		"",
		"Startup probe, in the forms of --health-cmd: --health-cmd first runs once it has passed",
	)
	flags.StringVar(
		&f.Health.StartupInterval,
		"health-startup-interval",
		"",
		"Time between two startup probes (default 30s)",
	)
	flags.StringVar(
		&f.Health.StartupTimeout,
		"health-startup-timeout",
		"",
		"Time a startup probe may run before it counts as failed (default 30s)",
	)
	flags.IntVar(
		&f.Health.StartupRetries,
		"health-startup-retries",
		0,
		"Failed startup probes that restart the command; 0 never restarts it (default 0)",
	)
	flags.IntVar(
		&f.Health.StartupSuccess,
		"health-startup-success",
		0,
		"Passed startup probes that end the startup; 0 ends it at the first (default 0)",
	)
	flags.IntVar(
		&f.Health.MaxLogCount,
		"health-max-log-count",
		model.DefaultHealthMaxLogCount,
		"Probes the health log keeps; 0 keeps all of them",
	)
	flags.IntVar(
		&f.Health.MaxLogSize,
		"health-max-log-size",
		model.DefaultHealthMaxLogSize,
		"Bytes of output the health log keeps of each probe; 0 keeps all of it",
	)
	flags.BoolVar(
		&f.Health.None,
		"no-healthcheck",
		false,
		"Create the command without a healthcheck",
	)

	_ = cmd.RegisterFlagCompletionFunc("restart", restartPolicyCompletions)
	_ = cmd.RegisterFlagCompletionFunc("health-on-failure", healthOnFailureCompletions)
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
	svc, err := pmanService(cmd, rf)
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

	healthcheck, err := parseHealthFlags(cmd.Flags(), flags.Health)
	if err != nil {
		return "", "", err
	}

	var lifecycleHooks []model.LifecycleHook
	if flags.LifecycleHooks != "" {
		lifecycleHooks, err = cli.ReadLifecycleHooksFile(
			flags.LifecycleHooks, cmd.InOrStdin(), cmd.ErrOrStderr())
		if err != nil {
			return "", "", fmt.Errorf("--lifecycle-hooks: %w", err)
		}
	}

	result, err := svc.Create(cmd.Context(), pman.CreateRequest{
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
		Healthcheck:     healthcheck,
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
