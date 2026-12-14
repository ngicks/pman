package main

import (
	"slices"
	"testing"

	"github.com/ngicks/cmdman/common/config"
	"github.com/ngicks/cmdman/common/pmoncmd"
)

// The command line cmdman builds parses back into the same dirs, config, id,
// name and exit command, with arguments that look like flags or hold commas
// kept whole.
func TestParseArgsRoundTripsPmonArgv(t *testing.T) {
	exitArgv := []string{
		"/bin/cmdman", "--data-dir", "/data,1", "--config=/c.json", "__cleanup", "--id", "abc", "",
	}
	cfg := config.Config{
		DataDir:    "/data",
		RuntimeDir: "/run",
		ConfigPath: "/etc/cmdman.json",
	}
	argv := pmoncmd.Argv(cfg, "/bin/pmon", "abc", "web,api", exitArgv)

	opt, err := parseArgs(argv[1:])
	if err != nil {
		t.Fatal(err)
	}
	if opt.Id != "abc" || opt.Name != "web,api" || opt.ConfigPath != "/etc/cmdman.json" {
		t.Errorf("id, name, config = %q, %q, %q", opt.Id, opt.Name, opt.ConfigPath)
	}
	if opt.Flags.DataDir.Value() != "/data" || opt.Flags.RuntimeDir.Value() != "/run" {
		t.Errorf("data dir, runtime dir = %v, %v", opt.Flags.DataDir, opt.Flags.RuntimeDir)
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
