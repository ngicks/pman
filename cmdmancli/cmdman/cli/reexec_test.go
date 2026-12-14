package cli_test

import (
	"context"
	"os"
	"testing"

	"gotest.tools/v3/assert"

	"github.com/ngicks/cmdman/cmdmancli/cmdman/cli"
	"github.com/ngicks/cmdman/cmdmanlib/cmdman/frame"
	"github.com/ngicks/cmdman/cmdmanlib/cmdman/mux"
	"github.com/ngicks/cmdman/cmdmanlib/pkg/muxctl"
	"github.com/ngicks/cmdman/common/config"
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
	exe := testExecutable(t)
	cfg := config.Config{
		DataDir:    "/data",
		RuntimeDir: "/run",
		ConfigPath: "/etc/cmdman.json",
		Reexec:     cli.ReexecArgv(),
	}

	argv, err := cfg.CleanupArgv("abc")
	assert.NilError(t, err)
	assert.DeepEqual(t, argv, []string{
		exe,
		"--config", "/etc/cmdman.json",
		"--data-dir", "/data",
		"--runtime-dir", "/run",
		"__cleanup", "--id", "abc",
	})

	// --config is forwarded only when the user passed it.
	cfg.ConfigPath = ""
	argv, err = cfg.CleanupArgv("abc")
	assert.NilError(t, err)
	assert.DeepEqual(t, argv,
		[]string{exe, "--data-dir", "/data", "--runtime-dir", "/run", "__cleanup", "--id", "abc"})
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
