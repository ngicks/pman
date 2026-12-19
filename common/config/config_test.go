package config

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/ngicks/option/und"
	"gotest.tools/v3/assert"

	"github.com/ngicks/pman/common/eventlog"
	"github.com/ngicks/pman/common/logdriver"
	"github.com/ngicks/pman/common/model"
)

// configTestEnv installs a clean, isolated env for the load tests so the
// developer's real $HOME / $XDG_* / $PMAN_* cannot leak in. $PMAN_CONF
// points at a file that does not exist, so a test that wants a config file
// writes one and re-points it.
func configTestEnv(t *testing.T) string {
	t.Helper()
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(tmpHome, "run"))
	t.Setenv(ENV_PMAN_DATA_DIR, "")
	t.Setenv(ENV_PMAN_RUNTIME_DIR, "")
	t.Setenv(ENV_PMAN_PMON_PATH, "")
	t.Setenv(ENV_PMAN_CONF, filepath.Join(tmpHome, "no-such-config.json"))
	return tmpHome
}

// writeConf writes a config file at path and points $PMAN_CONF at it.
func writeConf(t *testing.T, path, content string) {
	t.Helper()
	assert.NilError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	assert.NilError(t, os.WriteFile(path, []byte(content), 0o600))
	t.Setenv(ENV_PMAN_CONF, path)
}

func TestDefaultConfig(t *testing.T) {
	home := configTestEnv(t)

	cfg, err := DefaultConfig()
	assert.NilError(t, err)

	cwd, err := os.Getwd()
	assert.NilError(t, err)

	assert.Equal(t, cfg.DataDir, filepath.Join(home, ".local", "share", "pman"))
	assert.Equal(t, cfg.RuntimeDir, filepath.Join(home, "run", "pman"))
	assert.Equal(t, cfg.DefaultWorkingDir, cwd)
	assert.Assert(t, len(cfg.DefaultEnvironment) > 0)
	assert.Equal(t, cfg.DefaultScrollbackBytes, DefaultScrollbackBytes)
	assert.Equal(t, cfg.DefaultLogDriver, model.DefaultLogDriver)
	assert.Equal(t, cfg.EventWatcherKind, defaultEventWatcherKind())
	assert.Assert(t, cfg.DefaultHooks == nil)
	assert.Equal(t, cfg.DefaultFrame, "")
	assert.Equal(t, cfg.HealthcheckScheduler, HealthcheckSchedulerSystemd)
	assert.NilError(t, cfg.Validate())
}

func TestConfigPartial_ApplyTo(t *testing.T) {
	base := Config{
		DataDir:                "/base/data",
		RuntimeDir:             "/base/runtime",
		DefaultWorkingDir:      "/base/wd",
		DefaultEnvironment:     []string{"A=1"},
		DefaultScrollbackBytes: 1024,
		DefaultLogDriver:       logdriver.LogDriver("k8s-file"),
		EventWatcherKind:       eventlog.WatcherKindPoll,
		DefaultHooks: model.HookSet{
			model.HookEventBell:  {Action: model.HookActionBlock},
			model.HookEventTitle: {Action: model.HookActionPassthrough},
		},
	}

	t.Run("absent fields leave the base", func(t *testing.T) {
		got := ConfigPartial{}.ApplyTo(base)
		assert.DeepEqual(t, got, base)
	})

	t.Run("scalars overwrite", func(t *testing.T) {
		got := ConfigPartial{
			DataDir:      und.Defined("/from/partial"),
			DefaultFrame: und.Defined("dev"),
		}.ApplyTo(base)
		assert.Equal(t, got.DataDir, "/from/partial")
		assert.Equal(t, got.DefaultFrame, "dev")
		assert.Equal(t, got.RuntimeDir, base.RuntimeDir)
	})

	t.Run("explicit zero overwrites", func(t *testing.T) {
		got := ConfigPartial{DefaultScrollbackBytes: und.Defined(0)}.ApplyTo(base)
		assert.Equal(t, got.DefaultScrollbackBytes, 0)
	})

	t.Run("slice overwrites wholesale", func(t *testing.T) {
		got := ConfigPartial{DefaultEnvironment: und.Defined([]string{"B=2"})}.ApplyTo(base)
		assert.DeepEqual(t, got.DefaultEnvironment, []string{"B=2"})
	})

	t.Run("map deep-merges by key", func(t *testing.T) {
		got := ConfigPartial{
			DefaultHooks: und.Defined(model.HookSet{
				model.HookEventBell: {
					Action: model.HookActionPassthrough,
					Exec:   []string{"notify-send"},
				},
				model.HookEventNotification: {Action: model.HookActionBlock},
			}),
		}.ApplyTo(base)

		assert.DeepEqual(t, got.DefaultHooks, model.HookSet{
			// overwritten by the incoming layer
			model.HookEventBell: {
				Action: model.HookActionPassthrough,
				Exec:   []string{"notify-send"},
			},
			// kept from the base
			model.HookEventTitle: {Action: model.HookActionPassthrough},
			// added by the incoming layer
			model.HookEventNotification: {Action: model.HookActionBlock},
		})
		// The base's own map must not be touched.
		assert.DeepEqual(t, base.DefaultHooks, model.HookSet{
			model.HookEventBell:  {Action: model.HookActionBlock},
			model.HookEventTitle: {Action: model.HookActionPassthrough},
		})
	})
}

// The event log is runtime state: it lives in the runtime dir, not beside the
// SQLite database.
func TestConfig_EventLogPath(t *testing.T) {
	t.Run("under the runtime dir", func(t *testing.T) {
		got, err := Config{RuntimeDir: "/base/runtime"}.EventLogPath()
		assert.NilError(t, err)
		assert.Equal(t, got, filepath.Join("/base/runtime", "events.log"))
	})

	t.Run("empty runtime dir errors", func(t *testing.T) {
		_, err := Config{DataDir: "/base/data"}.EventLogPath()
		assert.ErrorContains(t, err, "runtime dir is empty")
	})
}

func TestLoad_ConfigFileBeatsDefaults(t *testing.T) {
	home := configTestEnv(t)

	const dataFromConf = "/tmp/data-from-conf"
	const runtimeFromConf = "/tmp/runtime-from-conf"
	const scrollbackFromConf = 4096
	writeConf(t, filepath.Join(home, "pman-config.json"), `{
  "data_dir": "`+dataFromConf+`",
  "runtime_dir": "`+runtimeFromConf+`",
  "default_working_dir": "`+home+`",
  "default_scrollback_bytes": `+strconv.Itoa(scrollbackFromConf)+`,
  "default_log_driver": "none",
  "event_watcher_kind": "poll",
  "default_frame": "dev",
  "pmon_path": "/opt/pmon"
}`)

	cfg, err := Load(LoadOption{})
	assert.NilError(t, err)
	assert.Equal(t, cfg.DataDir, dataFromConf)
	assert.Equal(t, cfg.RuntimeDir, runtimeFromConf)
	assert.Equal(t, cfg.DefaultWorkingDir, home)
	assert.Equal(t, cfg.DefaultScrollbackBytes, scrollbackFromConf)
	assert.Equal(t, cfg.DefaultLogDriver, logdriver.LogDriver("none"))
	assert.Equal(t, cfg.EventWatcherKind, eventlog.WatcherKindPoll)
	assert.Equal(t, cfg.DefaultFrame, "dev")
	assert.Equal(t, cfg.PmonPath, "/opt/pmon")
}

func TestLoad_EnvBeatsConfigFile(t *testing.T) {
	home := configTestEnv(t)
	writeConf(t, filepath.Join(home, "pman-config.json"),
		`{"data_dir": "/from-conf", "runtime_dir": "/from-conf"}`)

	dataEnv := filepath.Join(home, "env-data")
	runtimeEnv := filepath.Join(home, "env-runtime")
	t.Setenv(ENV_PMAN_DATA_DIR, dataEnv)
	t.Setenv(ENV_PMAN_RUNTIME_DIR, runtimeEnv)

	cfg, err := Load(LoadOption{})
	assert.NilError(t, err)
	assert.Equal(t, cfg.DataDir, dataEnv)
	assert.Equal(t, cfg.RuntimeDir, runtimeEnv)
}

func TestLoad_PmonPathEnvBeatsConfigFile(t *testing.T) {
	home := configTestEnv(t)
	writeConf(t, filepath.Join(home, "pman-config.json"), `{"pmon_path": "/from-conf"}`)
	t.Setenv(ENV_PMAN_PMON_PATH, "/from-env")

	cfg, err := Load(LoadOption{})
	assert.NilError(t, err)
	assert.Equal(t, cfg.PmonPath, "/from-env")
}

// An env var that exists but is empty means "unset", the behavior every caller
// that clears a variable with t.Setenv(k, "") depends on.
func TestLoad_EmptyEnvVarIsAbsent(t *testing.T) {
	home := configTestEnv(t)
	writeConf(t, filepath.Join(home, "pman-config.json"),
		`{"data_dir": "/from-conf", "runtime_dir": "/from-conf"}`)

	t.Setenv(ENV_PMAN_DATA_DIR, "")

	cfg, err := Load(LoadOption{})
	assert.NilError(t, err)
	assert.Equal(t, cfg.DataDir, "/from-conf")
}

func TestLoad_FlagPathBeatsEnv(t *testing.T) {
	home := configTestEnv(t)
	writeConf(t, filepath.Join(home, "env-config.json"),
		`{"data_dir": "/from-env-conf", "runtime_dir": "/from-env-conf"}`)

	flagPath := filepath.Join(home, "flag-config.json")
	assert.NilError(t, os.WriteFile(
		flagPath,
		[]byte(`{"data_dir": "/from-flag-conf", "runtime_dir": "/from-flag-conf"}`),
		0o600,
	))

	cfg, err := Load(LoadOption{Path: flagPath})
	assert.NilError(t, err)
	assert.Equal(t, cfg.DataDir, "/from-flag-conf")
	assert.Equal(t, cfg.ConfigPath, flagPath)
}

func TestLoad_FlagsBeatEnv(t *testing.T) {
	home := configTestEnv(t)
	writeConf(t, filepath.Join(home, "pman-config.json"),
		`{"data_dir": "/from-conf", "runtime_dir": "/from-conf"}`)
	t.Setenv(ENV_PMAN_DATA_DIR, "/from-env")
	t.Setenv(ENV_PMAN_RUNTIME_DIR, "/from-env")

	cfg, err := Load(LoadOption{Flags: ConfigPartial{DataDir: und.Defined("/from-flag")}})
	assert.NilError(t, err)
	assert.Equal(t, cfg.DataDir, "/from-flag")
	assert.Equal(t, cfg.RuntimeDir, "/from-env")
}

// A null member of the config file is absent: it keeps the lower layer
// instead of clearing it.
func TestLoad_NullConfigKeyIsAbsent(t *testing.T) {
	home := configTestEnv(t)
	writeConf(t, filepath.Join(home, "pman-config.json"), `{
  "data_dir": null,
  "default_scrollback_bytes": null,
  "default_hooks": null,
  "default_frame": "dev"
}`)

	cfg, err := Load(LoadOption{})
	assert.NilError(t, err)
	assert.Equal(t, cfg.DataDir, filepath.Join(home, ".local", "share", "pman"))
	assert.Equal(t, cfg.DefaultScrollbackBytes, DefaultScrollbackBytes)
	assert.Assert(t, cfg.DefaultHooks == nil)
	assert.Equal(t, cfg.DefaultFrame, "dev")
}

// A process invoked with a minimal environment - no $HOME, no config file, only
// the PMAN_* dirs - must still load: the home-derived default is skipped, not
// fatal. The events e2e drives the binary exactly that way.
func TestLoad_WithoutHomeDir(t *testing.T) {
	t.Run("dirs from the environment", func(t *testing.T) {
		home := configTestEnv(t)
		t.Setenv("HOME", "")
		t.Setenv(ENV_PMAN_CONF, "")
		t.Setenv(ENV_PMAN_DATA_DIR, filepath.Join(home, "data"))
		t.Setenv(ENV_PMAN_RUNTIME_DIR, filepath.Join(home, "run"))

		cfg, err := Load(LoadOption{})
		assert.NilError(t, err)
		assert.Equal(t, cfg.DataDir, filepath.Join(home, "data"))
	})

	t.Run("dirs from the flags", func(t *testing.T) {
		home := configTestEnv(t)
		t.Setenv("HOME", "")
		t.Setenv(ENV_PMAN_CONF, "")

		cfg, err := Load(LoadOption{Flags: ConfigPartial{
			DataDir:    und.Defined(filepath.Join(home, "data")),
			RuntimeDir: und.Defined(filepath.Join(home, "run")),
		}})
		assert.NilError(t, err)
		assert.Equal(t, cfg.DataDir, filepath.Join(home, "data"))
	})

	t.Run("nothing supplies the data dir", func(t *testing.T) {
		configTestEnv(t)
		t.Setenv("HOME", "")
		t.Setenv(ENV_PMAN_CONF, "")

		_, err := Load(LoadOption{})
		assert.ErrorContains(t, err, "data dir is empty")
	})
}

func TestLoad_MissingConfigFileIsOK(t *testing.T) {
	home := configTestEnv(t)

	cfg, err := Load(LoadOption{})
	assert.NilError(t, err)
	assert.Equal(t, cfg.DataDir, filepath.Join(home, ".local", "share", "pman"))
}

func TestLoad_MalformedConfigFileFails(t *testing.T) {
	home := configTestEnv(t)
	writeConf(t, filepath.Join(home, "pman-config.json"), "not json")

	_, err := Load(LoadOption{})
	assert.ErrorContains(t, err, "parse config")
}

func TestLoad_DefaultHooksFromConfigFile(t *testing.T) {
	home := configTestEnv(t)
	writeConf(t, filepath.Join(home, "pman-config.json"), `{
  "default_hooks": {
    "bell": {"action": "block", "exec": ["notify-send", "bell"]},
    "title": {"action": "passthrough"}
  }
}`)

	cfg, err := Load(LoadOption{})
	assert.NilError(t, err)
	assert.DeepEqual(t, cfg.DefaultHooks, model.HookSet{
		model.HookEventBell: {
			Action: model.HookActionBlock,
			Exec:   []string{"notify-send", "bell"},
		},
		model.HookEventTitle: {Action: model.HookActionPassthrough},
	})
}

func TestLoad_RejectsUnknownHookEvent(t *testing.T) {
	home := configTestEnv(t)
	writeConf(t, filepath.Join(home, "pman-config.json"),
		`{"default_hooks": {"bel": {"action": "block"}}}`)

	_, err := Load(LoadOption{})
	assert.ErrorContains(t, err, `unknown event "bel"`)
}

func TestLoad_RejectsInvalidWatcherKind(t *testing.T) {
	home := configTestEnv(t)
	writeConf(t, filepath.Join(home, "pman-config.json"),
		`{"event_watcher_kind": "epoll"}`)

	_, err := Load(LoadOption{})
	assert.ErrorContains(t, err, "invalid event watcher kind")
}

func TestLoad_HealthcheckSchedulerFromConfigFile(t *testing.T) {
	home := configTestEnv(t)
	writeConf(t, filepath.Join(home, "pman-config.json"),
		`{"healthcheck_scheduler": "none"}`)

	cfg, err := Load(LoadOption{})
	assert.NilError(t, err)
	assert.Equal(t, cfg.HealthcheckScheduler, HealthcheckSchedulerNone)
}

func TestLoad_RejectsInvalidHealthcheckScheduler(t *testing.T) {
	home := configTestEnv(t)
	writeConf(t, filepath.Join(home, "pman-config.json"),
		`{"healthcheck_scheduler": "cron"}`)

	_, err := Load(LoadOption{})
	assert.ErrorContains(t, err, `invalid healthcheck scheduler "cron"`)
}

// The config subdirectories track $PMAN_CONF, and fall back to the user
// config dir. They never see the --config flag: their callers sit deep inside
// compose / frame discovery.
func TestConfigSubDirs(t *testing.T) {
	t.Run("beside $PMAN_CONF", func(t *testing.T) {
		home := configTestEnv(t)
		conf := filepath.Join(home, "etc", "config.json")
		t.Setenv(ENV_PMAN_CONF, conf)

		composeDir, err := ComposeConfigDir()
		assert.NilError(t, err)
		assert.Equal(t, composeDir, filepath.Join(home, "etc", "compose"))

		frameDir, err := FrameConfigDir()
		assert.NilError(t, err)
		assert.Equal(t, frameDir, filepath.Join(home, "etc", "frame"))
	})

	t.Run("under the user config dir", func(t *testing.T) {
		home := configTestEnv(t)
		t.Setenv(ENV_PMAN_CONF, "")
		xdg := filepath.Join(home, "xdg-config")
		t.Setenv("XDG_CONFIG_HOME", xdg)

		composeDir, err := ComposeConfigDir()
		assert.NilError(t, err)
		assert.Equal(t, composeDir, filepath.Join(xdg, "pman", "compose"))
	})
}

func TestWithCommandContextEnv(t *testing.T) {
	cfg := Config{DataDir: "/data", RuntimeDir: "/run"}
	// Entries an outer pman left behind must not survive, even the name of a
	// command that has none.
	base := []string{
		"PATH=/bin",
		ENV_PMAN_DATA_DIR + "=/outer-data",
		ENV_PMAN_RUNTIME_DIR + "=/outer-run",
		ENV_PMAN_CMD_DATA_DIR + "=/outer-data/commands/outer",
		ENV_PMAN_CMD_ID + "=outer",
		ENV_PMAN_CMD_NAME + "=outer-name",
	}
	want := func(name string) []string {
		return []string{
			"PATH=/bin",
			ENV_PMAN_DATA_DIR + "=/data",
			ENV_PMAN_RUNTIME_DIR + "=/run",
			ENV_PMAN_CMD_DATA_DIR + "=/data/commands/cmd-1",
			ENV_PMAN_CMD_ID + "=cmd-1",
			ENV_PMAN_CMD_NAME + "=" + name,
		}
	}
	assert.DeepEqual(
		t,
		WithCommandContextEnv(base, cfg, "cmd-1", "proj-web-1", "/data/commands/cmd-1"),
		want("proj-web-1"),
	)
	assert.DeepEqual(
		t,
		WithCommandContextEnv(base, cfg, "cmd-1", "", "/data/commands/cmd-1"),
		want(""),
	)
}

func TestWithStopCommandEnv(t *testing.T) {
	base := []string{
		"PATH=/bin",
		ENV_PMAN_CMD_ID + "=cmd-1",
		// A command that exported its own PMAN_MAIN_PID must not be able to
		// point its stop command at another process.
		ENV_PMAN_MAIN_PID + "=1",
	}
	assert.DeepEqual(t, WithStopCommandEnv(base, 4242), []string{
		"PATH=/bin",
		ENV_PMAN_CMD_ID + "=cmd-1",
		ENV_PMAN_MAIN_PID + "=4242",
	})
	assert.DeepEqual(t, WithStopCommandEnv(base, 0), []string{
		"PATH=/bin",
		ENV_PMAN_CMD_ID + "=cmd-1",
		ENV_PMAN_MAIN_PID + "=",
	})
}

func TestWithHookEventEnv(t *testing.T) {
	env := WithHookEventEnv(
		[]string{
			"PATH=/bin",
			ENV_PMAN_CMD_ID + "=cmd-1",
			// A command that exported its own hook variables must not be able
			// to lie to the hook about what happened.
			ENV_PMAN_HOOK_EVENT + "=bogus",
			ENV_PMAN_HOOK_TITLE + "=bogus",
			ENV_PMAN_HOOK_BODY + "=bogus",
		},
		HookEventEnv{Event: model.HookEventNotification, Title: "Agent", Body: "needs input"},
	)
	assert.DeepEqual(t, env, []string{
		"PATH=/bin",
		ENV_PMAN_CMD_ID + "=cmd-1",
		ENV_PMAN_HOOK_EVENT + "=notification",
		ENV_PMAN_HOOK_TITLE + "=Agent",
		ENV_PMAN_HOOK_BODY + "=needs input",
	})
}
