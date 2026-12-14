package main

import (
	"slices"
	"testing"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman/monitor"
	"github.com/ngicks/cmdman/common/config"
)

// The command line cmdman builds parses back into the same name and exit
// command, with arguments that look like flags or hold commas kept whole.
func TestParseArgsRoundTripsPmonArgv(t *testing.T) {
	exitArgv := []string{
		"/bin/cmdman", "--data-dir", "/data,1", "--config=/c.json", "__cleanup", "--id", "abc", "",
	}
	cfg := config.Config{
		DataDir:    "/data",
		RuntimeDir: "/run",
		ConfigPath: "/etc/cmdman.json",
		Reexec: config.ReexecArgv{
			Cleanup: func(config.Config, string) ([]string, error) { return exitArgv, nil },
		},
	}
	argv, err := monitor.PmonArgv(cfg, "/bin/pmon", "abc", "web,api")
	if err != nil {
		t.Fatal(err)
	}

	opt, err := parseArgs(argv[1:])
	if err != nil {
		t.Fatal(err)
	}
	if opt.Id != "abc" || opt.Name != "web,api" || opt.ConfigPath != "/etc/cmdman.json" {
		t.Errorf("id, name, config = %q, %q, %q", opt.Id, opt.Name, opt.ConfigPath)
	}
	if got := append(
		[]string{opt.ExitCommand},
		opt.ExitCommandArgs...); !slices.Equal(
		got,
		exitArgv,
	) {
		t.Errorf("exit command = %q, want %q", got, exitArgv)
	}
}
