package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strconv"

	"github.com/caarlos0/env/v11"
	"github.com/ngicks/option/und"

	"github.com/ngicks/pman/common/eventlog"
	"github.com/ngicks/pman/common/logdriver"
	"github.com/ngicks/pman/common/model"
)

const (
	// ENV_PMAN_DATA_DIR, ENV_PMAN_RUNTIME_DIR and ENV_PMAN_TRANSIENT_STORE name
	// the env-settable config fields that select the store. [Load] does not
	// read them directly - the names live in the env tags of Config and are
	// parsed by caarlos0/env - but callers that build a child process
	// environment need them (see WithCommandContextEnv).
	ENV_PMAN_DATA_DIR        = "PMAN_DATA_DIR"
	ENV_PMAN_RUNTIME_DIR     = "PMAN_RUNTIME_DIR"
	ENV_PMAN_TRANSIENT_STORE = "PMAN_TRANSIENT_STORE"
	// ENV_PMAN_PMON_PATH names the env-settable PmonPath field. Errors that
	// report a missing monitor binary name it.
	ENV_PMAN_PMON_PATH = "PMAN_PMON_PATH"
	// ENV_PMAN_CMD_DATA_DIR, ENV_PMAN_CMD_ID and ENV_PMAN_CMD_NAME describe
	// a supervised command's own context; they are exported to the command, never
	// read back into a Config. ENV_PMAN_CMD_NAME is empty for an unnamed
	// command.
	ENV_PMAN_CMD_DATA_DIR = "PMAN_CMD_DATA_DIR"
	ENV_PMAN_CMD_ID       = "PMAN_CMD_ID"
	ENV_PMAN_CMD_NAME     = "PMAN_CMD_NAME"
	// ENV_PMAN_CONF overrides the config-file path. When unset, the file at
	// <user config dir>/pman/config.json is consulted if it exists. It is the
	// one variable read by hand: the path is needed before parsing, and it is
	// not a Config field.
	ENV_PMAN_CONF = "PMAN_CONF"
)

// Config is the materialized process-wide configuration, after every layer
// (defaults < config file < environment < flags) has been applied. Its fields
// are value types - the merged config is always concrete - and carry both json
// and yaml tags so it can be marshaled for display and the file format can
// change without touching the field set. The config file is NOT decoded into
// Config: the generated [ConfigPartial] is the decode target, and it copies
// the tags written here.
//
// Only DataDir, RuntimeDir, TransientStore and PmonPath carry an env tag; every
// other field is file-only. The PMAN_ prefix is applied once via envOptions, so
// the tags hold the bare names (DATA_DIR -> PMAN_DATA_DIR).
//
// DefaultEnvironment, ConfigPath and Reexec are tagged json/yaml "-": no file
// sets them. The generator has no option to leave a field out of the partial
// variant, so ConfigPartial carries them too, and no layer [Load] reads
// defines them.
//
//kama:partial
//nolint:lll // json/yaml/env tags; one field per line, never wrap tags
type Config struct {
	// DataDir and RuntimeDir are the directories as configured. A path inside
	// the store derives from [Config.DataRoot] and [Config.RuntimeRoot] instead,
	// which honor TransientStore.
	//
	//kama:partial:flag name="data-dir", usage="Pman data directory"
	DataDir string `json:"data_dir" yaml:"data_dir" env:"DATA_DIR"`
	//kama:partial:flag name="runtime-dir", usage="Pman runtime directory"
	RuntimeDir string `json:"runtime_dir" yaml:"runtime_dir" env:"RUNTIME_DIR"`
	// TransientStore selects the store kept under RuntimeDir instead of the
	// persistent one. The two share no file. [Load] leaves DataDir and RuntimeDir
	// as they are: a child process loads its configuration again from the
	// forwarded dirs and this setting, and rewritten dirs would nest twice.
	//
	//kama:partial:flag name="transient-store", usage="Use the transient store under the runtime directory"
	TransientStore         bool                `json:"transient_store" yaml:"transient_store" env:"TRANSIENT_STORE"`
	DefaultWorkingDir      string              `json:"default_working_dir" yaml:"default_working_dir"`
	DefaultEnvironment     []string            `json:"-" yaml:"-"`
	DefaultScrollbackBytes int                 `json:"default_scrollback_bytes" yaml:"default_scrollback_bytes"`
	DefaultLogDriver       logdriver.LogDriver `json:"default_log_driver" yaml:"default_log_driver"`
	// EventWatcherKind selects the backend used by event-log subscribers
	// (the `events` subcommand and any caller of pman.Service.Events). Valid
	// values are "inotify" (linux only) and "poll".
	EventWatcherKind eventlog.WatcherKind `json:"event_watcher_kind" yaml:"event_watcher_kind"`
	// DefaultHooks configures OSC/BEL hooks for every command that does not
	// name the event itself in model.CommandConfig.Hooks (D17/D40). It is a
	// config-file field only: there is no flag or environment variable for it.
	// A layer setting it is merged key by key onto the lower one: its events
	// win, and the events only the lower layer names are kept.
	//
	//kama:partial:merge append
	DefaultHooks model.HookSet `json:"default_hooks" yaml:"default_hooks"`
	// DefaultFrame names the frame def applied when no def is named
	// explicitly (D15): a bare name resolved under the frame config dir
	// ([FrameConfigDir], <name>.yaml/.yml) or a path, exactly as a frame
	// flag would pass it. Empty means no default frame (D16). It is a
	// config-file field only: there is no flag or environment variable for
	// it; the frame verbs supply their own flag on top.
	DefaultFrame string `json:"default_frame" yaml:"default_frame"`
	// PmonPath is the path of the pmon binary that supervises each
	// command. Empty means a lookup of pmon on PATH. A relative path is
	// resolved against the working directory of the process that spawns the
	// monitor. Validate does not check the file: every verb loads the
	// configuration, and only a start needs the binary.
	PmonPath string `json:"pmon_path" yaml:"pmon_path" env:"PMON_PATH"`
	// HealthcheckScheduler names the driver of the timers that run the
	// healthchecks of running commands. Valid values are "systemd" and
	// "none". It is a config-file field only.
	HealthcheckScheduler HealthcheckScheduler `json:"healthcheck_scheduler" yaml:"healthcheck_scheduler"`
	// ConfigPath is the --config value [Load] resolved this Config with; it is
	// "" when the file came from $PMAN_CONF or the default location. It is
	// provenance rather than a setting - no layer sets it, and it has no
	// serialized key - and it exists so a process that starts a pman
	// process (the pmon monitor, the TUI popup) can forward --config:
	// a child inherits the environment but not the flags.
	ConfigPath string `json:"-" yaml:"-"`
	// Reexec builds the argv with which the library re-executes the host
	// binary (see [ReexecArgv]). Like ConfigPath, no layer can set it: the
	// host binary fills it after [Load].
	Reexec ReexecArgv `json:"-" yaml:"-"`
}

// HealthcheckScheduler names the driver of healthcheck timers.
type HealthcheckScheduler string

const (
	// HealthcheckSchedulerSystemd runs each timer as a transient systemd timer
	// unit.
	HealthcheckSchedulerSystemd HealthcheckScheduler = "systemd"
	// HealthcheckSchedulerNone runs no timer: only an explicit healthcheck run
	// probes a command.
	HealthcheckSchedulerNone HealthcheckScheduler = "none"
)

// IsHealthcheckScheduler reports whether s is a known [HealthcheckScheduler].
func IsHealthcheckScheduler(s string) bool {
	switch HealthcheckScheduler(s) {
	case HealthcheckSchedulerSystemd, HealthcheckSchedulerNone:
		return true
	}
	return false
}

// DefaultScrollbackBytes is the scrollback ring size a command gets when
// neither the command nor the config file sets one.
const DefaultScrollbackBytes = 1048576 // 1 MiB

// DefaultConfig is the lowest-precedence layer: the built-in defaults, with no
// config file and no environment variable consulted.
//
// It deviates from the canonical infallible DefaultConfig() because the default
// working directory comes from os.Getwd. The default data dir is best-effort
// instead: it is left empty when no home directory can be resolved, so a run
// that gets its dirs from the config file, $PMAN_DATA_DIR or --data-dir needs
// no $HOME, and [Config.Validate] reports the empty value if none of them does.
func DefaultConfig() (Config, error) {
	workingDir, err := os.Getwd()
	if err != nil {
		return Config{}, fmt.Errorf("get working directory: %w", err)
	}
	return Config{
		DataDir:                defaultDataDir(),
		RuntimeDir:             defaultRuntimeDir(),
		DefaultWorkingDir:      workingDir,
		DefaultEnvironment:     os.Environ(),
		DefaultScrollbackBytes: DefaultScrollbackBytes,
		DefaultLogDriver:       model.DefaultLogDriver,
		EventWatcherKind:       defaultEventWatcherKind(),
		HealthcheckScheduler:   HealthcheckSchedulerSystemd,
	}, nil
}

// Validate ensures all required fields are explicitly populated.
func (c Config) Validate() error {
	switch {
	case c.DataDir == "":
		return errors.New("pman config: data dir is empty")
	case c.RuntimeDir == "":
		return errors.New("pman config: runtime dir is empty")
	case c.DefaultWorkingDir == "":
		return errors.New("pman config: default working dir is empty")
	case len(c.DefaultEnvironment) == 0:
		return errors.New("pman config: default environment is empty")
	case c.DefaultScrollbackBytes <= 0:
		return fmt.Errorf(
			"pman config: default scrollback bytes must be positive: %d",
			c.DefaultScrollbackBytes,
		)
	case !model.IsLogDriver(string(c.DefaultLogDriver)):
		return fmt.Errorf(
			"pman config: invalid default log driver %q",
			c.DefaultLogDriver,
		)
	case !eventlog.IsWatcherKind(string(c.EventWatcherKind)):
		return fmt.Errorf(
			"pman config: invalid event watcher kind %q",
			c.EventWatcherKind,
		)
	case !IsHealthcheckScheduler(string(c.HealthcheckScheduler)):
		return fmt.Errorf(
			"pman config: invalid healthcheck scheduler %q",
			c.HealthcheckScheduler,
		)
	}
	if err := c.DefaultHooks.Validate(); err != nil {
		return fmt.Errorf("pman config: default %w", err)
	}
	return nil
}

// RuntimeRoot returns the directory the runtime files of the selected store
// live in: RuntimeDir, or <RuntimeDir>/transient with TransientStore.
func (c Config) RuntimeRoot() (string, error) {
	if c.RuntimeDir == "" {
		return "", errors.New("pman config: runtime dir is empty")
	}
	if c.TransientStore {
		return filepath.Join(c.RuntimeDir, "transient"), nil
	}
	return c.RuntimeDir, nil
}

// DataRoot returns the directory the database and the command dirs of the
// selected store live in: DataDir, or <RuntimeDir>/transient/data with
// TransientStore.
func (c Config) DataRoot() (string, error) {
	if c.TransientStore {
		root, err := c.RuntimeRoot()
		if err != nil {
			return "", err
		}
		return filepath.Join(root, "data"), nil
	}
	if c.DataDir == "" {
		return "", errors.New("pman config: data dir is empty")
	}
	return c.DataDir, nil
}

// EventLogPath returns the configured event log file path. It lives in the
// runtime root, so it is ephemeral: it is cleared with the runtime dir, e.g. on
// reboot.
func (c Config) EventLogPath() (string, error) {
	root, err := c.RuntimeRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "events.log"), nil
}

// DBPath returns the configured SQLite database path.
func (c Config) DBPath() (string, error) {
	root, err := c.DataRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "commands.db"), nil
}

// CommandDir returns the configured per-command directory.
func (c Config) CommandDir(id string) (string, error) {
	root, err := c.DataRoot()
	if err != nil {
		return "", err
	}
	if id == "" {
		return "", errors.New("pman config: command id is empty")
	}
	return filepath.Join(root, "commands", id), nil
}

// MonitorRuntimeDir returns the configured per-command runtime directory.
func (c Config) MonitorRuntimeDir(id string) (string, error) {
	root, err := c.RuntimeRoot()
	if err != nil {
		return "", err
	}
	if id == "" {
		return "", errors.New("pman config: command id is empty")
	}
	return filepath.Join(root, "cmd", id), nil
}

// PmonSocketPath returns the configured path of the pmon control socket of
// command id.
func (c Config) PmonSocketPath(id string) (string, error) {
	runtimeDir, err := c.MonitorRuntimeDir(id)
	if err != nil {
		return "", err
	}
	return filepath.Join(runtimeDir, "pmon.sock"), nil
}

// AttachSocketPath returns the configured path of the pmon attach socket of
// command id.
func (c Config) AttachSocketPath(id string) (string, error) {
	runtimeDir, err := c.MonitorRuntimeDir(id)
	if err != nil {
		return "", err
	}
	return filepath.Join(runtimeDir, "attach"), nil
}

// MonitorPIDPath returns the configured PID file path for a monitor.
func (c Config) MonitorPIDPath(id string) (string, error) {
	runtimeDir, err := c.MonitorRuntimeDir(id)
	if err != nil {
		return "", err
	}
	return filepath.Join(runtimeDir, "pid"), nil
}

// envOptions configures caarlos0/env for the env layer in [Load]. The variable
// names live in the env tags of Config, which the generator copies onto
// ConfigPartial; the PMAN_ prefix is applied here, yielding PMAN_DATA_DIR and
// so on.
//
// caarlos0/env cannot set an und.Und field by itself, so FuncMap teaches it
// und.Und[string] and und.Und[bool], the types of the env-settable fields. A
// field of another type gaining an env tag fails to parse with a "no parser"
// error rather than being skipped.
var envOptions = env.Options{
	Prefix: "PMAN_",
	FuncMap: map[reflect.Type]env.ParserFunc{
		reflect.TypeFor[und.Und[string]](): func(v string) (any, error) {
			return und.Defined(v), nil
		},
		reflect.TypeFor[und.Und[bool]](): func(v string) (any, error) {
			b, err := strconv.ParseBool(v)
			if err != nil {
				return nil, err
			}
			return und.Defined(b), nil
		},
	},
}

// LoadOption configures [Load].
type LoadOption struct {
	// Path is the --config value, "" when the flag is unset. [Load] keeps it
	// on the result as [Config.ConfigPath].
	Path string
	// Flags is the layer of the explicitly set flags, as
	// [ConfigPartial.FromFlagSet] reads it. It wins over every other layer.
	Flags ConfigPartial
}

// Load merges defaults < config file < environment < opt.Flags through
// [ConfigPartial.Merge] and validates the result.
//
// The env layer fills a ConfigPartial with caarlos0/env: a field is defined
// only when its variable is present and non-empty, so absent ones leave the
// lower layer untouched. The error is non-nil only when a present value fails
// to parse - a hard error that aborts startup.
func Load(opt LoadOption) (Config, error) {
	defaults, err := DefaultConfig()
	if err != nil {
		return Config{}, err
	}

	path, err := configPath(opt.Path)
	if err != nil {
		return Config{}, err
	}
	file, err := unmarshalConfigFile(path)
	if err != nil {
		return Config{}, err
	}

	var envLayer ConfigPartial
	if err := env.ParseWithOptions(&envLayer, envOptions); err != nil {
		return Config{}, err
	}

	var base ConfigPartial
	base.FromValue(defaults)
	cfg := base.Merge(file).Merge(envLayer).Merge(opt.Flags).ToValue()
	cfg.ConfigPath = opt.Path

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// unmarshalConfigFile only reads + decodes; it never merges. It decodes into a
// fresh zero ConfigPartial and returns the zero value when the file does not
// exist (or when path is "", i.e. no config location could be resolved). A
// non-ENOENT read error or a JSON parse error aborts.
//
// A top-level null counts as absent and keeps the lower layer. Decoded
// directly, it would give a null und.Und, which overwrites the lower layer
// with the zero value.
func unmarshalConfigFile(path string) (ConfigPartial, error) {
	if path == "" {
		return ConfigPartial{}, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ConfigPartial{}, nil
		}
		return ConfigPartial{}, fmt.Errorf("read config %q: %w", path, err)
	}
	b, err = dropTopLevelNulls(b)
	if err != nil {
		return ConfigPartial{}, fmt.Errorf("parse config %q: %w", path, err)
	}
	var p ConfigPartial
	if err := json.Unmarshal(b, &p); err != nil {
		return ConfigPartial{}, fmt.Errorf("parse config %q: %w", path, err)
	}
	return p, nil
}

// dropTopLevelNulls re-encodes the JSON object b without its null members.
// Every member value stays as written, so the decode into ConfigPartial that
// follows matches keys and parses values exactly as it would on b. Only the
// top level is touched: Config has no nested struct a null could clear.
func dropTopLevelNulls(b []byte) ([]byte, error) {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(b, &members); err != nil {
		return nil, err
	}
	maps.DeleteFunc(members, func(_ string, v json.RawMessage) bool {
		return bytes.Equal(bytes.TrimSpace(v), []byte("null"))
	})
	return json.Marshal(members)
}

// ComposeConfigDir returns the directory that holds named compose projects: the
// "compose" subdirectory of the config directory (the directory containing the
// config file).
//
// Examples:
//
//	$PMAN_CONF=/etc/pman/config.json -> /etc/pman/compose
//	default                              -> <user config dir>/pman/compose
//
// Unlike [Load] it does not see the --config flag: its callers sit deep inside
// compose project discovery, so only $PMAN_CONF and the default location are
// consulted.
//
// Returns "" (without an error) when no config path can be determined (e.g. no
// $HOME) - there is simply nowhere to look.
func ComposeConfigDir() (string, error) {
	return configSubDir("compose")
}

// FrameConfigDir returns the directory that holds named frame definitions: the
// "frame" subdirectory of the config directory, resolved exactly like
// [ComposeConfigDir] - the --config flag is not seen here either.
//
// Examples:
//
//	$PMAN_CONF=/etc/pman/config.json -> /etc/pman/frame
//	default                              -> <user config dir>/pman/frame
//
// Returns "" (without an error) when no config path can be determined.
func FrameConfigDir() (string, error) {
	return configSubDir("frame")
}

func configSubDir(name string) (string, error) {
	path, err := configPath("")
	if err != nil {
		return "", err
	}
	if path == "" {
		return "", nil
	}
	return filepath.Join(filepath.Dir(path), name), nil
}

// configPath resolves the config file path: the --config flag value, else
// $PMAN_CONF, else <user config dir>/pman/config.json.
//
// os.UserConfigDir honors $XDG_CONFIG_HOME and is platform-native. Its error -
// no resolvable config dir, e.g. no $HOME - is swallowed into an empty path
// rather than propagated: a run configured entirely by flags and environment
// has nowhere to look for a file, which is not a failure.
func configPath(flagPath string) (string, error) {
	if flagPath != "" {
		return flagPath, nil
	}
	if path := os.Getenv(ENV_PMAN_CONF); path != "" {
		return path, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", nil
	}
	return filepath.Join(dir, "pman", "config.json"), nil
}

// defaultDataDir is $XDG_DATA_HOME/pman, else ~/.local/share/pman, else ""
// when no home directory is resolvable - an environment that supplies the data
// dir some other way is not an error here (see [DefaultConfig]).
func defaultDataDir() string {
	dir := os.Getenv("XDG_DATA_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return ""
		}
		dir = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(dir, "pman")
}

func defaultRuntimeDir() string {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		dir = "/tmp"
	}
	return filepath.Join(dir, "pman")
}
