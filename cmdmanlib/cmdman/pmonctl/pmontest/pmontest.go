// Package pmontest runs a real pmon monitor in tests of packages that drive
// the Service against one.
//
// A test binary cannot run the monitor in-process: the monitor lives in the
// pmon module, which cmdmanlib does not require. pmontest builds pmon from the
// pmon module next to this cmdmanlib checkout instead, and runs it in the
// foreground as its daemon stage, so no double-fork leaves it running past the
// test.
package pmontest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"testing"

	"github.com/ngicks/cmdman/common/config"
	"github.com/ngicks/cmdman/common/pmoncmd"
)

var (
	buildOnce sync.Once
	buildDir  string
	buildBin  string
	buildErr  error
	// skipReason is set instead of buildErr when the environment cannot build
	// pmon at all, which is no failure of the code under test.
	skipReason string
)

// Main runs m and then removes the pmon binary [Binary] built, if any. Call it
// from TestMain: os.Exit(pmontest.Main(m)).
func Main(m *testing.M) int {
	code := m.Run()
	if buildDir != "" {
		_ = os.RemoveAll(buildDir)
	}
	return code
}

// Binary returns the path of a pmon binary built from source, building it once
// per test process. It skips t when there is no pmon source next to this
// package (cmdmanlib from the module cache) or no go tool.
func Binary(t testing.TB) string {
	t.Helper()
	buildOnce.Do(build)
	if skipReason != "" {
		t.Skip(skipReason)
	}
	if buildErr != nil {
		t.Fatal(buildErr)
	}
	return buildBin
}

func build() {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		skipReason = "pmontest: cannot locate its own source"
		return
	}
	// file is <repo>/cmdmanlib/cmdman/pmonctl/pmontest/pmontest.go.
	src := filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "pmon")
	if _, err := os.Stat(filepath.Join(src, "cmd", "pmon")); err != nil {
		skipReason = fmt.Sprintf("pmontest: no pmon source at %s: %v", src, err)
		return
	}
	goTool, err := exec.LookPath("go")
	if err != nil {
		skipReason = fmt.Sprintf("pmontest: the go tool is unavailable: %v", err)
		return
	}
	buildDir, buildErr = os.MkdirTemp("", "pmontest-*")
	if buildErr != nil {
		return
	}
	bin := filepath.Join(buildDir, pmoncmd.BinaryName)
	cmd := exec.Command(goTool, "build", "-o", bin, "./cmd/pmon")
	cmd.Dir = src
	if out, err := cmd.CombinedOutput(); err != nil {
		buildErr = fmt.Errorf("pmontest: build pmon: %w\n%s", err, out)
		return
	}
	buildBin = bin
}

// Runner runs pmon monitors in one test.
type Runner struct {
	bin      string
	confPath string
}

// NewRunner returns a Runner for t. It builds pmon or skips t the way [Binary]
// does, so call it from the test goroutine.
//
// The monitors read no config file of the user's: they get the dirs of the cfg
// passed to [Runner.Run] on their command line and an empty config file, which
// matches a cfg of defaults with its dirs moved.
func NewRunner(t testing.TB) *Runner {
	t.Helper()
	bin := Binary(t)
	confPath := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(confPath, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	return &Runner{bin: bin, confPath: confPath}
}

// Run runs pmon as the monitor of id under cfg until the monitor exits, and
// returns its error. Cancelling ctx sends the monitor SIGTERM, which stops the
// command and shuts the monitor down the way it does in production. Run may be
// called from any goroutine.
func (r *Runner) Run(ctx context.Context, cfg config.Config, id string) error {
	cfg.ConfigPath = r.confPath
	argv := pmoncmd.Argv(cfg, r.bin, id, "", nil)
	argv = append(argv, "--log=text", "--log-level=warn")

	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), pmoncmd.EnvDaemon+"=1")
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start pmon: %w", err)
	}

	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()
	select {
	case err := <-waited:
		return monitorExit(err)
	case <-ctx.Done():
	}
	err := cmd.Process.Signal(syscall.SIGTERM)
	if err != nil && !errors.Is(err, os.ErrProcessDone) {
		return fmt.Errorf("signal pmon: %w", err)
	}
	return monitorExit(<-waited)
}

func monitorExit(err error) error {
	if err != nil {
		return fmt.Errorf("pmon: %w", err)
	}
	return nil
}
