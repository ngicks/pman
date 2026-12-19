package cli_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"gotest.tools/v3/assert"

	"github.com/ngicks/pman/common/config"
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
	assert.DeepEqual(t, argv,
		[]string{exe, "--data-dir", "/data", "--runtime-dir", "/run", "attach", "abc"})

	// Sticky logs mirror sticky attach: the pane outlives each run.
	argv, err = cfg.LogsArgv("abc")
	assert.NilError(t, err)
	assert.DeepEqual(t, argv,
		[]string{exe, "--data-dir", "/data", "--runtime-dir", "/run", "logs", "--sticky", "abc"})

	// Empty dirs are left off rather than passed as empty flag values.
	argv, err = config.Config{Reexec: cli.ReexecArgv()}.AttachArgv("abc")
	assert.NilError(t, err)
	assert.DeepEqual(t, argv, []string{exe, "attach", "abc"})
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
		"__cleanup", "--id", "abc",
	})

	// Without --config and $PMAN_CONF, the default location needs no flag.
	cfg.ConfigPath = ""
	argv, err = cfg.CleanupArgv("abc")
	assert.NilError(t, err)
	assert.DeepEqual(t, argv,
		[]string{exe, "--data-dir", "/data", "--runtime-dir", "/run", "__cleanup", "--id", "abc"})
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

	argv, err := cfg.HealthcheckArgv("abc")
	assert.NilError(t, err)
	assert.DeepEqual(t, argv, []string{
		exe,
		"--config", "/etc/pman.json",
		"--data-dir", "/data",
		"--runtime-dir", "/run",
		"healthcheck", "run", "abc",
	})

	cfg.ConfigPath = ""
	argv, err = cfg.HealthcheckArgv("abc")
	assert.NilError(t, err)
	assert.DeepEqual(t, argv,
		[]string{exe, "--data-dir", "/data", "--runtime-dir", "/run", "healthcheck", "run", "abc"})
}

// A timer runs in a working directory of its own, so a relative config path,
// from --config or from $PMAN_CONF, reaches it as an absolute --config.
func TestReexecArgvHealthcheckAbsoluteConfig(t *testing.T) {
	exe := testExecutable(t)
	wd, err := os.Getwd()
	assert.NilError(t, err)
	want := []string{
		exe, "--config", filepath.Join(wd, "conf", "pman.json"),
		"healthcheck", "run", "abc",
	}

	t.Setenv(config.ENV_PMAN_CONF, "")
	argv, err := config.Config{ConfigPath: "conf/pman.json", Reexec: cli.ReexecArgv()}.
		HealthcheckArgv("abc")
	assert.NilError(t, err)
	assert.DeepEqual(t, argv, want)

	t.Setenv(config.ENV_PMAN_CONF, "conf/pman.json")
	argv, err = config.Config{Reexec: cli.ReexecArgv()}.HealthcheckArgv("abc")
	assert.NilError(t, err)
	assert.DeepEqual(t, argv, want)
}

func TestReexecArgvWidget(t *testing.T) {
	exe := testExecutable(t)
	cfg := config.Config{Reexec: cli.ReexecArgv()}

	// --no-quit rides along on every component invocation (V6): a docked widget
	// that quits leaves the frame holding an empty pane.
	argv, err := cfg.WidgetArgv(frame.ComponentSwitcher, "@42")
	assert.NilError(t, err)
	assert.DeepEqual(t, argv,
		[]string{exe, "tui", "widget", "switcher", "--no-quit", "--mux-token", "@42"})

	// With no window resolved the flag is left off entirely.
	argv, err = cfg.WidgetArgv(frame.ComponentSwitcher, "")
	assert.NilError(t, err)
	assert.DeepEqual(t, argv, []string{exe, "tui", "widget", "switcher", "--no-quit"})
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
	assert.DeepEqual(t, panes[0].Cmd, []string{exe, "attach", "api-id"})
	assert.DeepEqual(t, panes[1].Cmd, []string{exe, "logs", "--sticky", "web-id"})
}
