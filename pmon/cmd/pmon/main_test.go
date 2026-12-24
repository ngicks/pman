package main

import (
	"slices"
	"testing"

	"github.com/ngicks/pman/common/config"
	"github.com/ngicks/pman/common/pmoncmd"
)

// The command line pman builds parses back into the same dirs, config, id,
// name and exit command, with arguments that look like flags or hold commas
// kept whole.
func TestParseArgsRoundTripsPmonArgv(t *testing.T) {
	exitArgv := []string{
		"/bin/pman", "--data-dir", "/data,1", "--config=/c.json", "__cleanup", "--id", "abc", "",
	}
	cfg := config.Config{
		DataDir:        "/data",
		RuntimeDir:     "/run",
		TransientStore: true,
		ConfigPath:     "/etc/pman.json",
	}
	argv := pmoncmd.Argv(cfg, "/bin/pmon", "abc", "web,api", exitArgv)

	opt, err := parseArgs(argv[1:])
	if err != nil {
		t.Fatal(err)
	}
	if opt.Id != "abc" || opt.Name != "web,api" || opt.ConfigPath != "/etc/pman.json" {
		t.Errorf("id, name, config = %q, %q, %q", opt.Id, opt.Name, opt.ConfigPath)
	}
	if opt.Flags.DataDir.Value() != "/data" || opt.Flags.RuntimeDir.Value() != "/run" {
		t.Errorf("data dir, runtime dir = %v, %v", opt.Flags.DataDir, opt.Flags.RuntimeDir)
	}
	if !opt.Flags.TransientStore.Value() {
		t.Errorf("transient store = %v, want true", opt.Flags.TransientStore)
	}
	if got := append(
		[]string{opt.ExitCommand},
		opt.ExitCommandArgs...); !slices.Equal(
		got,
		exitArgv,
	) {
		t.Errorf("exit command = %q, want %q", got, exitArgv)
	}

	// An explicit false has to reach the flag layer, or the config file or the
	// environment of the monitor could turn the setting on.
	cfg.TransientStore = false
	opt, err = parseArgs(pmoncmd.Argv(cfg, "/bin/pmon", "abc", "", nil)[1:])
	if err != nil {
		t.Fatal(err)
	}
	if opt.Flags.TransientStore.IsUndefined() || opt.Flags.TransientStore.Value() {
		t.Errorf("transient store = %v, want an explicit false", opt.Flags.TransientStore)
	}
}
