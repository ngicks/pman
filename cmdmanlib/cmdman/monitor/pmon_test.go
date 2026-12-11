package monitor

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"gotest.tools/v3/assert"

	pb "github.com/ngicks/cmdman/cmdmanlib/api/gen/proto/go/cmdman/v1"
	"github.com/ngicks/cmdman/cmdmanlib/cmdman/config"
	"github.com/ngicks/cmdman/cmdmanlib/internal/libver"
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
			assert.ErrorContains(t, err, "$"+config.ENV_CMDMAN_PMON_PATH)
			assert.ErrorContains(t, err, PmonBinaryName+" on PATH")
		})
	}
}

func TestPmonArgv(t *testing.T) {
	cfg := config.Config{DataDir: "/data", RuntimeDir: "/run"}
	assert.DeepEqual(t, PmonArgv(cfg, "/bin/pmon", "abc"), []string{
		"/bin/pmon", "--data-dir", "/data", "--runtime-dir", "/run", "--id", "abc",
	})

	// --config reaches the monitor only when the user passed it: the child
	// inherits $CMDMAN_CONF but not the flag.
	cfg.ConfigPath = "/etc/cmdman.json"
	assert.DeepEqual(t, PmonArgv(cfg, "/bin/pmon", "abc"), []string{
		"/bin/pmon",
		"--data-dir", "/data",
		"--runtime-dir", "/run",
		"--config", "/etc/cmdman.json",
		"--id", "abc",
	})
}

func TestMonitorServerVersion(t *testing.T) {
	m := &Monitor{}
	WithBinaryVersion("v9.9.9")(m)

	resp, err := (&monitorServer{monitor: m}).Version(t.Context(), &pb.VersionRequest{})
	assert.NilError(t, err)
	assert.Equal(t, resp.GetLibraryVersion(), libver.Version)
	assert.Equal(t, resp.GetBinaryVersion(), "v9.9.9")
}
