package mux

import (
	"os"
	"testing"

	"github.com/ngicks/cmdman/common/config"
)

// testReexec stands in for the host binary's re-exec builders. The library
// leaves the argv shape to the host, so the fake argv names no real verb: it
// only records which builder ran and what it received.
func testReexec(exe string) config.ReexecArgv {
	prefix := func(cfg config.Config) []string {
		argv := []string{exe}
		if cfg.DataDir != "" {
			argv = append(argv, "data:"+cfg.DataDir)
		}
		if cfg.RuntimeDir != "" {
			argv = append(argv, "runtime:"+cfg.RuntimeDir)
		}
		return argv
	}
	return config.ReexecArgv{
		Attach: func(cfg config.Config, id string) ([]string, error) {
			return append(prefix(cfg), "fake-attach", id), nil
		},
		Logs: func(cfg config.Config, id string) ([]string, error) {
			return append(prefix(cfg), "fake-logs", id), nil
		},
		Widget: func(_ config.Config, component, muxToken string) ([]string, error) {
			argv := []string{exe, "fake-widget", component}
			if muxToken != "" {
				argv = append(argv, "token:"+muxToken)
			}
			return argv, nil
		},
	}
}

// testExecutable is the test binary, which stands in for the host binary in
// panes the tests spawn for real.
func testExecutable(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	return exe
}
