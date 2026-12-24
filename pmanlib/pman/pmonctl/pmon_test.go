package pmonctl

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"gotest.tools/v3/assert"

	"github.com/ngicks/pman/common/config"
)

// writeExecutable writes an executable file named name into dir.
func writeExecutable(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	assert.NilError(t, os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755))
	return p
}

func TestResolvePmonPathFromPath(t *testing.T) {
	dir := t.TempDir()
	want := writeExecutable(t, dir, PmonBinaryName)
	t.Setenv("PATH", dir)

	got, err := ResolvePmonPath(config.Config{})
	assert.NilError(t, err)
	assert.Equal(t, got, want)
}

func TestResolvePmonPathConfiguredWinsOverPath(t *testing.T) {
	onPath := t.TempDir()
	writeExecutable(t, onPath, PmonBinaryName)
	t.Setenv("PATH", onPath)
	configured := writeExecutable(t, t.TempDir(), "my-pmon")

	got, err := ResolvePmonPath(config.Config{PmonPath: configured})
	assert.NilError(t, err)
	assert.Equal(t, got, configured)
}

func TestResolvePmonPathMakesRelativeAbsolute(t *testing.T) {
	dir := t.TempDir()
	want := writeExecutable(t, dir, "my-pmon")
	t.Chdir(dir)

	got, err := ResolvePmonPath(config.Config{PmonPath: "my-pmon"})
	assert.NilError(t, err)
	assert.Equal(t, got, want)
}

func TestResolvePmonPathNotFound(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	notExecutable := filepath.Join(t.TempDir(), "not-executable")
	assert.NilError(t, os.WriteFile(notExecutable, nil, 0o644))

	cases := map[string]config.Config{
		"nothing on PATH":         {},
		"configured path missing": {PmonPath: filepath.Join(t.TempDir(), "missing")},
		"configured not runnable": {PmonPath: notExecutable},
	}
	for name, cfg := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ResolvePmonPath(cfg)
			assert.Assert(t, errors.Is(err, ErrPmonNotFound), "err = %v", err)
			assert.ErrorContains(t, err, "pmon_path")
			assert.ErrorContains(t, err, "$"+config.ENV_PMAN_PMON_PATH)
			assert.ErrorContains(t, err, PmonBinaryName+" on PATH")
		})
	}
}

func TestPmonArgv(t *testing.T) {
	cfg := config.Config{DataDir: "/data", RuntimeDir: "/run"}
	argv, err := PmonArgv(cfg, "/bin/pmon", "abc", "web")
	assert.NilError(t, err)
	// Without a Cleanup builder the monitor gets no exit command.
	assert.DeepEqual(t, argv, []string{
		"/bin/pmon", "--data-dir", "/data", "--runtime-dir", "/run", "--transient-store=false",
		"--id", "abc", "--name", "web",
	})

	// --config reaches the monitor only when the user passed it: the child
	// inherits $PMAN_CONF but not the flag.
	cfg.ConfigPath = "/etc/pman.json"
	cfg.TransientStore = true
	cfg.Reexec.Cleanup = func(cfg config.Config, id string) ([]string, error) {
		return []string{"/bin/pman", "--data-dir", cfg.DataDir, "__cleanup", "--id", id}, nil
	}
	argv, err = PmonArgv(cfg, "/bin/pmon", "abc", "")
	assert.NilError(t, err)
	assert.DeepEqual(t, argv, []string{
		"/bin/pmon",
		"--data-dir", "/data",
		"--runtime-dir", "/run",
		"--transient-store=true",
		"--config", "/etc/pman.json",
		"--id", "abc",
		"--name", "",
		"--exit-command", "/bin/pman",
		"--exit-command-arg=--data-dir",
		"--exit-command-arg=/data",
		"--exit-command-arg=__cleanup",
		"--exit-command-arg=--id",
		"--exit-command-arg=abc",
	})

	cfg.Reexec.Cleanup = func(config.Config, string) ([]string, error) {
		return nil, errors.New("no executable")
	}
	_, err = PmonArgv(cfg, "/bin/pmon", "abc", "")
	assert.ErrorContains(t, err, "no executable")
}
