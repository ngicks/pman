// Package compose provides config parsing, normalization, hashing, dependency
// graph validation, and reconciliation planning for pman compose.
package compose

import (
	"fmt"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/ngicks/pman/common/logdriver"
	"github.com/ngicks/pman/common/model"
	"github.com/ngicks/pman/pmanlib/pman/lifecycle"
	"github.com/ngicks/pman/pmanlib/pman/mux"
)

// LabelPrefix is the reserved label key prefix. User labels using this prefix are rejected.
const LabelPrefix = "pman.compose."

// Reserved label keys.
const (
	LabelProject    = "pman.compose.project"
	LabelCommand    = "pman.compose.command"
	LabelConfigHash = "pman.compose.config-hash"
	LabelVersion    = "pman.compose.version"
	LabelWorkdir    = "pman.compose.workdir"
	LabelFile       = "pman.compose.file"
	LabelAfter      = "pman.compose.after"
	// LabelScaleIndex is the 1-based replica index of a scaled command's
	// instance (e.g. "2" for the api-2 replica). Every compose-created command
	// carries it; an unscaled command's sole instance has index "1".
	LabelScaleIndex = "pman.compose.scale-index"
	// LabelScale is the desired replica count of the command this instance
	// belongs to, recorded so stored state can be read back without the file.
	LabelScale = "pman.compose.scale"

	LabelVersionValue = "1"
)

// Labels of a compose job: the pman command that runs a compose verb for one
// project in the background, so the verb outlives whatever asked for it.
//
// A job never carries [LabelProject] or [LabelWorkdir], by which every compose
// verb selects the commands of a project, so no verb mistakes it for a replica,
// least of all the down it runs. It names its project with [LabelJobProject]
// and [LabelJobWorkdir] instead.
const (
	// LabelJob is the compose verb the job runs, such as [JobDown].
	LabelJob = "pman.compose.job"
	// LabelJobWorkdir is the real work directory of the project the job
	// acts on.
	LabelJobWorkdir = "pman.compose.job.workdir"
	// LabelJobProject is the name of that project.
	LabelJobProject = "pman.compose.job.project"
)

// JobDown is the [LabelJob] value of a job running `pman compose down`.
const JobDown = "down"

// AfterCondition is the dependency condition for a command's after spec.
type AfterCondition string

const (
	ConditionCompleted             AfterCondition = "completed"
	ConditionRunning               AfterCondition = "running"
	ConditionCompletedSuccessfully AfterCondition = "completed_successfully"
	// ConditionHealthy is satisfied once every replica of the dependency is
	// healthy. The dependency must have a healthcheck.
	ConditionHealthy AfterCondition = "healthy"
)

func (c AfterCondition) Validate() error {
	switch c {
	case ConditionCompleted, ConditionRunning, ConditionCompletedSuccessfully, ConditionHealthy:
		return nil
	default:
		return fmt.Errorf(
			"unknown condition %q (allowed: completed, running, completed_successfully, healthy)",
			c,
		)
	}
}

// ---- Raw YAML structs -------------------------------------------------------

// RawComposeSpec is the top-level raw YAML model.
type RawComposeSpec struct {
	Name    string `yaml:"name" json:"name"`
	WorkDir string `yaml:"work_dir" json:"work_dir"`
	// Env and EnvFile form the project environment layer. Every command starts
	// from it and layers its own env_file and env: on top.
	Env      []string              `yaml:"env" json:"env"`
	EnvFile  []EnvFileSpec         `yaml:"env_file" json:"env_file"`
	Commands map[string]RawCommand `yaml:"commands" json:"commands"`
	// Mux is the embedded pman mux layout, decoded straight into the
	// pman-layer spec type (nil when the file has no "mux:" section). Its
	// leaves still carry project-scoped service names; `pman compose mux`
	// resolves those to commands at run time. Storing a typed *mux.Spec
	// (rather than a raw yaml node or bytes) keeps any decoder-specific type
	// off this struct, so the spec format is not pinned to YAML.
	Mux *mux.Spec `yaml:"mux,omitempty" json:"mux,omitzero"`
	// Unknown captures unrecognized top-level keys so Normalize can warn about them.
	Unknown map[string]any `yaml:",inline" json:"-"`
}

// RawCommand is the raw YAML shape for a single command.
type RawCommand struct {
	Dir     string        `yaml:"dir" json:"dir"`
	Args    []string      `yaml:"args" json:"args"`
	Env     []string      `yaml:"env" json:"env"`
	EnvFile []EnvFileSpec `yaml:"env_file" json:"env_file"`
	// ImportHostEnv controls whether the host environment is imported as the
	// base for this command (env_file + env: are layered on top as overrides).
	// A pointer so absence (nil → default true) is distinguishable from an
	// explicit false.
	ImportHostEnv *bool `yaml:"import_host_env" json:"import_host_env"` //nolint:lll // pointer detects absence; defaults to true
	// InjectEnv controls whether the command's environment gets PMAN_DATA_DIR,
	// PMAN_RUNTIME_DIR, PMAN_TRANSIENT_STORE, PMAN_CMD_DATA_DIR, PMAN_CMD_ID and
	// PMAN_CMD_NAME pointing at this command. A pointer so absence (nil → default true) is
	// distinguishable from
	// an explicit false.
	InjectEnv       *bool                `yaml:"inject_env" json:"inject_env"`
	Labels          map[string]string    `yaml:"labels" json:"labels"`
	RestartPolicy   string               `yaml:"restart_policy" json:"restart_policy"`
	StopSignal      string               `yaml:"stop_signal" json:"stop_signal"`
	StopGracePeriod string               `yaml:"stop_grace_period" json:"stop_grace_period"`
	Stop            *RawStopCommand      `yaml:"stop" json:"stop"`
	Healthcheck     *RawHealthcheck      `yaml:"healthcheck" json:"healthcheck"`
	Tty             bool                 `yaml:"tty" json:"tty"`
	ScrollbackBytes int                  `yaml:"scrollback_bytes" json:"scrollback_bytes"`
	LogDriver       string               `yaml:"log_driver" json:"log_driver"`
	LogOpts         map[string]string    `yaml:"log_opts" json:"log_opts"`
	After           map[string]AfterSpec `yaml:"after" json:"after"`
	// Scale is the desired replica count. A pointer so absence (nil → default 1)
	// is distinguishable from an explicit value; Normalize rejects values < 1.
	Scale *int `yaml:"scale" json:"scale"`
	// Hooks is the command's lifecycle hooks, written in the syntax of
	// [lifecycle.RawHook].
	Hooks []lifecycle.RawHook `yaml:"hooks" json:"hooks"`
	// Unknown captures unrecognized per-command keys so Normalize can warn about them.
	Unknown map[string]any `yaml:",inline" json:"-"`
}

// RawStopCommand is the raw YAML shape of a command's stop: field. In YAML it
// is either an argv list or a mapping with args; see
// [RawStopCommand.UnmarshalYAML].
type RawStopCommand struct {
	Args []string `yaml:"args" json:"args"`
	// Unknown captures unrecognized keys of the mapping form so Normalize can
	// warn about them.
	Unknown map[string]any `yaml:",inline" json:"-"`
}

// UnmarshalYAML accepts either a sequence, read as the argv list, or a mapping
// with the [RawStopCommand] fields.
func (s *RawStopCommand) UnmarshalYAML(node *yaml.Node) error {
	switch node.Kind {
	case yaml.SequenceNode:
		var args []string
		if err := node.Decode(&args); err != nil {
			return err
		}
		*s = RawStopCommand{Args: args}
		return nil
	case yaml.MappingNode:
		type rawStop RawStopCommand
		var r rawStop
		if err := node.Decode(&r); err != nil {
			return err
		}
		*s = RawStopCommand(r)
		return nil
	default:
		return fmt.Errorf("line %d: stop must be an argv list or a mapping with args", node.Line)
	}
}

// RawHealthcheck is the raw YAML shape of a command's healthcheck: field.
// Durations are integer seconds or Go durations.
type RawHealthcheck struct {
	Test RawHealthcheckTest `yaml:"test" json:"test"`
	// Interval also accepts "disable", which keeps the probe off any timer.
	Interval    string `yaml:"interval" json:"interval"`
	Timeout     string `yaml:"timeout" json:"timeout"`
	StartPeriod string `yaml:"start_period" json:"start_period"`
	// StartInterval replaces Interval while the command is starting within its
	// start period.
	StartInterval string `yaml:"start_interval" json:"start_interval"`
	// Retries is a pointer so an explicit 0 is told apart from absence and
	// rejected instead of taking the default.
	Retries   *int   `yaml:"retries" json:"retries"`
	OnFailure string `yaml:"on_failure" json:"on_failure"`
	// StartupTest is the startup probe, in the forms of Test. The other startup
	// fields need it.
	StartupTest     RawHealthcheckTest `yaml:"startup_test" json:"startup_test"`
	StartupInterval string             `yaml:"startup_interval" json:"startup_interval"`
	StartupTimeout  string             `yaml:"startup_timeout" json:"startup_timeout"`
	StartupRetries  *int               `yaml:"startup_retries" json:"startup_retries"`
	StartupSuccess  *int               `yaml:"startup_success" json:"startup_success"`
	// MaxLogCount and MaxLogSize are pointers because 0 means no limit and
	// absence the default.
	MaxLogCount *int `yaml:"max_log_count" json:"max_log_count"`
	MaxLogSize  *int `yaml:"max_log_size" json:"max_log_size"`
	// Disable turns the healthcheck off, as test: ["NONE"] does.
	Disable bool `yaml:"disable" json:"disable"`
	// Unknown captures unrecognized keys so Normalize can warn about them.
	Unknown map[string]any `yaml:",inline" json:"-"`
}

// RawHealthcheckTest is the test: of a [RawHealthcheck]. A list starts with
// "CMD", "CMD-SHELL" or "NONE"; see [RawHealthcheckTest.UnmarshalYAML] for the
// string form.
type RawHealthcheckTest []string

// UnmarshalYAML accepts a sequence as it is and a plain string as the shell
// form: s decodes as ["CMD-SHELL", s].
func (t *RawHealthcheckTest) UnmarshalYAML(node *yaml.Node) error {
	switch node.Kind {
	case yaml.SequenceNode:
		var test []string
		if err := node.Decode(&test); err != nil {
			return err
		}
		*t = test
		return nil
	case yaml.ScalarNode:
		var s string
		if err := node.Decode(&s); err != nil {
			return err
		}
		*t = RawHealthcheckTest{healthcheckTestShell, s}
		return nil
	default:
		return fmt.Errorf("line %d: healthcheck test must be a list or a string", node.Line)
	}
}

// EnvFileSpec describes an env file to load for a command.
type EnvFileSpec struct {
	Path     string `yaml:"path" json:"path"`
	Required *bool  `yaml:"required" json:"required"` //nolint:lll // pointer so we can detect absence; defaults to true
}

// AfterSpec is the dependency specification for a command.
// Name is filled from the map key during normalization.
type AfterSpec struct {
	Name string `yaml:"name" json:"name"`
	// Condition defaults to "completed".
	Condition AfterCondition `yaml:"condition" json:"condition"`
}

func (a AfterSpec) Validate() error {
	if a.Name == "" {
		return fmt.Errorf("dependency name is empty")
	}
	if err := a.Condition.Validate(); err != nil {
		return fmt.Errorf("dependency %q: %w", a.Name, err)
	}
	return nil
}

// ---- Normalized model -------------------------------------------------------

// ComposeSpec is the validated, resolved compose configuration.
type ComposeSpec struct {
	// ComposeFile and WorkDir are absolute. WorkDir and the directory of
	// ComposeFile are real paths (see [realpath.Resolve]).
	ComposeFile string
	Project     string
	WorkDir     string
	// WorkDirDeclared reports that WorkDir was chosen — by the file's work_dir:
	// or by the caller's override — rather than defaulted to the working
	// directory the load happened to run in. A project that declares none runs
	// wherever it is started from, which is a different thing from one that
	// belongs to a directory.
	WorkDirDeclared bool
	// Commands preserves normalization order.
	Commands []Command
	// Mux is the embedded "mux:" layout from the compose file (nil when
	// absent), with project-scoped service names still in its leaves.
	// `pman compose mux` resolves those to commands and runs it through the
	// same path as standalone `pman mux`.
	Mux *mux.Spec
}

// Command is a single command after normalization.
type Command struct {
	Name string
	Dir  string
	Args []string
	// Env is the merged environment (project env_file + env:, then command
	// env_file + env: overrides), interpolated, in KEY=VALUE form. Does NOT
	// include OS environment; callers inject that.
	Env []string
	// ImportHostEnv controls whether the host environment is imported as the
	// base for this command, with Env layered on top as overrides. Resolved from
	// RawCommand.ImportHostEnv during normalization; defaults to true.
	ImportHostEnv bool
	// InjectEnv controls whether the command's environment gets PMAN_DATA_DIR,
	// PMAN_RUNTIME_DIR, PMAN_TRANSIENT_STORE, PMAN_CMD_DATA_DIR, PMAN_CMD_ID and
	// PMAN_CMD_NAME pointing at this command. Resolved from RawCommand.InjectEnv during
	// normalization; defaults
	// to true.
	InjectEnv bool
	// Labels are user-supplied labels. Reserved pman.compose.* labels are absent here;
	// they are added by Plan when building CreateRequest inputs.
	Labels        map[string]string
	RestartPolicy model.RestartPolicy
	// MaxRetries is the on-failure restart cap parsed from restart_policy
	// ("on-failure:N"). Zero means unlimited.
	MaxRetries int
	StopSignal string
	// StopGracePeriod is the parsed stop_grace_period. Zero means unset.
	StopGracePeriod time.Duration
	// Stop is the stop: argv with its args interpolated. Nil means unset.
	Stop []string
	// Healthcheck is the probe with its test resolved to an argv and its
	// test interpolated. Nil means no healthcheck. Fields the author left
	// unset stay zero; pman fills the defaults at create.
	Healthcheck     *model.Healthcheck
	Tty             bool
	ScrollbackBytes int
	LogDriver       logdriver.LogDriver
	LogOpts         map[string]string
	After           []AfterSpec
	// Hooks are the command's lifecycle hooks in declaration order, with event
	// args interpolated and every on_error resolved.
	Hooks []model.LifecycleHook
	// Scale is the desired replica count (>= 1). Each replica is a distinct
	// pman command named <GeneratedName>-<index> for index in 1..Scale.
	Scale int
	// GeneratedName is the deterministic pman command base name:
	// <workdir-hash>-<escaped-project>-<escaped-command>. The concrete per-replica
	// command name appends the 1-based scale index (see InstanceName).
	GeneratedName string
}

// InstanceNames returns the per-replica pman command names for this command,
// ordered by scale index (index 1 first). It always returns at least one name.
func (c Command) InstanceNames() []string {
	n := max(c.Scale, 1)
	out := make([]string, n)
	for i := range out {
		out[i] = InstanceName(c.GeneratedName, i+1)
	}
	return out
}
