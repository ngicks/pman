package cli_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"gotest.tools/v3/assert"

	"github.com/ngicks/pman/common/config"
	"github.com/ngicks/pman/common/model"
	"github.com/ngicks/pman/pmancli/pman/cli"
	"github.com/ngicks/pman/pmanlib/pkg/muxctl"
	"github.com/ngicks/pman/pmanlib/pman/frame"
	"github.com/ngicks/pman/pmanlib/pman/mux"
)

func testExecutable(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	assert.NilError(t, err)
	return exe
}

func TestReexecArgvPanes(t *testing.T) {
	exe := testExecutable(t)
	cfg := config.Config{DataDir: "/data", RuntimeDir: "/run", Reexec: cli.ReexecArgv()}

	argv, err := cfg.AttachArgv("abc")
	assert.NilError(t, err)
	assert.DeepEqual(
		t,
		argv,
		[]string{
			exe,
			"--data-dir",
			"/data",
			"--runtime-dir",
			"/run",
			"--transient-store=false",
			"attach",
			"abc",
		},
	)

	// Sticky logs mirror sticky attach: the pane outlives each run.
	argv, err = cfg.LogsArgv("abc")
	assert.NilError(t, err)
	assert.DeepEqual(
		t,
		argv,
		[]string{
			exe,
			"--data-dir",
			"/data",
			"--runtime-dir",
			"/run",
			"--transient-store=false",
			"logs",
			"--sticky",
			"abc",
		},
	)

	// Empty dirs are left off rather than passed as empty flag values.
	argv, err = config.Config{Reexec: cli.ReexecArgv()}.AttachArgv("abc")
	assert.NilError(t, err)
	assert.DeepEqual(t, argv, []string{exe, "--transient-store=false", "attach", "abc"})
}

func TestReexecArgvCleanup(t *testing.T) {
	t.Setenv(config.ENV_PMAN_CONF, "")
	exe := testExecutable(t)
	cfg := config.Config{
		DataDir:    "/data",
		RuntimeDir: "/run",
		ConfigPath: "/etc/pman.json",
		Reexec:     cli.ReexecArgv(),
	}

	argv, err := cfg.CleanupArgv("abc")
	assert.NilError(t, err)
	assert.DeepEqual(t, argv, []string{
		exe,
		"--config", "/etc/pman.json",
		"--data-dir", "/data",
		"--runtime-dir", "/run",
		"--transient-store=false",
		"__cleanup", "--id", "abc",
	})

	// Without --config and $PMAN_CONF, the default location needs no flag.
	cfg.ConfigPath = ""
	argv, err = cfg.CleanupArgv("abc")
	assert.NilError(t, err)
	assert.DeepEqual(
		t,
		argv,
		[]string{
			exe,
			"--data-dir",
			"/data",
			"--runtime-dir",
			"/run",
			"--transient-store=false",
			"__cleanup",
			"--id",
			"abc",
		},
	)
}

func TestReexecArgvHealthcheck(t *testing.T) {
	t.Setenv(config.ENV_PMAN_CONF, "")
	exe := testExecutable(t)
	cfg := config.Config{
		DataDir:    "/data",
		RuntimeDir: "/run",
		ConfigPath: "/etc/pman.json",
		Reexec:     cli.ReexecArgv(),
	}

	argv, err := cfg.HealthcheckArgv("abc", model.HealthPhaseStart)
	assert.NilError(t, err)
	assert.DeepEqual(t, argv, []string{
		exe,
		"--config", "/etc/pman.json",
		"--data-dir", "/data",
		"--runtime-dir", "/run",
		"--transient-store=false",
		"healthcheck", "run", "--phase", "start", "abc",
	})

	cfg.ConfigPath = ""
	argv, err = cfg.HealthcheckArgv("abc", model.HealthPhaseStart)
	assert.NilError(t, err)
	assert.DeepEqual(
		t,
		argv,
		[]string{
			exe,
			"--data-dir",
			"/data",
			"--runtime-dir",
			"/run",
			"--transient-store=false",
			"healthcheck",
			"run",
			"--phase",
			"start",
			"abc",
		},
	)
}

// A timer runs in a working directory of its own, so a relative config path,
// from --config or from $PMAN_CONF, reaches it as an absolute --config.
func TestReexecArgvHealthcheckAbsoluteConfig(t *testing.T) {
	exe := testExecutable(t)
	wd, err := os.Getwd()
	assert.NilError(t, err)
	want := []string{
		exe, "--config", filepath.Join(wd, "conf", "pman.json"),
		"--transient-store=false",
		"healthcheck", "run", "--phase", "start", "abc",
	}

	t.Setenv(config.ENV_PMAN_CONF, "")
	argv, err := config.Config{ConfigPath: "conf/pman.json", Reexec: cli.ReexecArgv()}.
		HealthcheckArgv("abc", model.HealthPhaseStart)
	assert.NilError(t, err)
	assert.DeepEqual(t, argv, want)

	t.Setenv(config.ENV_PMAN_CONF, "conf/pman.json")
	argv, err = config.Config{
		Reexec: cli.ReexecArgv(),
	}.HealthcheckArgv(
		"abc",
		model.HealthPhaseStart,
	)
	assert.NilError(t, err)
	assert.DeepEqual(t, argv, want)
}

func TestReexecArgvWidget(t *testing.T) {
	t.Setenv(config.ENV_PMAN_CONF, "")
	exe := testExecutable(t)
	cfg := config.Config{Reexec: cli.ReexecArgv()}

	// --no-quit rides along on every component invocation (V6): a docked widget
	// that quits leaves the frame holding an empty pane.
	argv, err := cfg.WidgetArgv(frame.ComponentSwitcher, "@42")
	assert.NilError(t, err)
	assert.DeepEqual(
		t,
		argv,
		[]string{
			exe,
			"--transient-store=false",
			"tui",
			"widget",
			"switcher",
			"--no-quit",
			"--mux-token",
			"@42",
		},
	)

	// With no window resolved the flag is left off entirely.
	argv, err = cfg.WidgetArgv(frame.ComponentSwitcher, "")
	assert.NilError(t, err)
	assert.DeepEqual(
		t,
		argv,
		[]string{exe, "--transient-store=false", "tui", "widget", "switcher", "--no-quit"},
	)

	// The multiplexer server starts the pane, so its environment names neither
	// the store nor the config file.
	cfg.DataDir, cfg.RuntimeDir, cfg.ConfigPath = "/data", "/run", "/etc/pman.json"
	cfg.TransientStore = true
	argv, err = cfg.WidgetArgv(frame.ComponentSwitcher, "")
	assert.NilError(t, err)
	assert.DeepEqual(t, argv, []string{
		exe,
		"--config", "/etc/pman.json",
		"--data-dir", "/data",
		"--runtime-dir", "/run",
		"--transient-store=true",
		"tui", "widget", "switcher", "--no-quit",
	})
}

// Every builder names the store selection, so the process it starts cannot
// resolve another one from its own config file or environment.
func TestReexecArgvForwardsTransientStore(t *testing.T) {
	builders := map[string]func(config.Config) ([]string, error){
		"cleanup": func(c config.Config) ([]string, error) { return c.CleanupArgv("abc") },
		"healthcheck": func(c config.Config) ([]string, error) {
			return c.HealthcheckArgv("abc", model.HealthPhaseRegular)
		},
		"attach": func(c config.Config) ([]string, error) { return c.AttachArgv("abc") },
		"logs":   func(c config.Config) ([]string, error) { return c.LogsArgv("abc") },
		"widget": func(c config.Config) ([]string, error) {
			return c.WidgetArgv(frame.ComponentSwitcher, "")
		},
	}
	for name, build := range builders {
		for _, transient := range []bool{true, false} {
			argv, err := build(config.Config{
				DataDir:        "/data",
				RuntimeDir:     "/run",
				TransientStore: transient,
				Reexec:         cli.ReexecArgv(),
			})
			assert.NilError(t, err)
			want := fmt.Sprintf("--transient-store=%t", transient)
			assert.Assert(t, slices.Contains(argv, want), "%s argv %q lacks %s", name, argv, want)
			assert.Assert(t, slices.Contains(argv, "/run"), "%s argv %q: runtime dir", name, argv)
		}
	}
}

// TestReexecArgvBuildsDashboardPanes checks the builders through the seam they
// exist for: a dashboard spec resolves to panes running this binary's viewers.
func TestReexecArgvBuildsDashboardPanes(t *testing.T) {
	exe := testExecutable(t)
	spec := mux.Spec{Layouts: []mux.Layout{{
		Name: "main",
		Root: mux.PaneSpec{
			Dir:    mux.DirHorizontal,
			Splits: []muxctl.Size{{N: 50, Percent: true}, {N: 50, Percent: true}},
			Panes: []mux.PaneSpec{
				{Command: "api"},
				{Command: "web", Mode: mux.ModeLogs},
			},
		},
	}}}
	built, err := mux.Build(t.Context(), mux.BuildOptions{
		Spec: spec,
		Resolver: func(_ context.Context, leaf string, _ int) (string, error) {
			return leaf + "-id", nil
		},
		Opts: mux.PaneArgvOpts{Config: config.Config{Reexec: cli.ReexecArgv()}},
	})
	assert.NilError(t, err)
	panes := built.Layouts[0].Root.Panes
	assert.DeepEqual(t, panes[0].Cmd, []string{exe, "--transient-store=false", "attach", "api-id"})
	assert.DeepEqual(
		t,
		panes[1].Cmd,
		[]string{exe, "--transient-store=false", "logs", "--sticky", "web-id"},
	)
}
