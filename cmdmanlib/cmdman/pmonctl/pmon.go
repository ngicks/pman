package pmonctl

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"

	"github.com/ngicks/cmdman/common/config"
	"github.com/ngicks/cmdman/common/pmoncmd"
)

// PmonBinaryName is the file name of the monitor binary. A configuration
// without [config.Config.PmonPath] looks it up on PATH.
const PmonBinaryName = pmoncmd.BinaryName

// ErrPmonNotFound reports that no runnable pmon binary was found.
var ErrPmonNotFound = errors.New(PmonBinaryName + " not found")

// ResolvePmonPath returns the absolute path of the pmon binary that
// supervises the commands of cfg. A set [config.Config.PmonPath] wins, and a
// file it names that cannot run is an error with no fallback to PATH. The
// returned error wraps [ErrPmonNotFound] and names both ways to provide the
// binary.
func ResolvePmonPath(cfg config.Config) (string, error) {
	if cfg.PmonPath != "" {
		abs, err := filepath.Abs(cfg.PmonPath)
		if err != nil {
			return "", fmt.Errorf("resolve pmon_path %q: %w", cfg.PmonPath, err)
		}
		// abs holds a separator, so LookPath only checks that the file runs and
		// never searches PATH.
		if _, err := exec.LookPath(abs); err != nil {
			return "", fmt.Errorf(
				"%w: pmon_path in the config file or $%s is %q;"+
					" fix it, or unset it to look up %s on PATH: %w",
				ErrPmonNotFound, config.ENV_CMDMAN_PMON_PATH, cfg.PmonPath, PmonBinaryName, err,
			)
		}
		return abs, nil
	}
	p, err := exec.LookPath(PmonBinaryName)
	if err != nil {
		return "", fmt.Errorf(
			"%w: put %s on PATH, or set pmon_path in the config file or $%s: %w",
			ErrPmonNotFound, PmonBinaryName, config.ENV_CMDMAN_PMON_PATH, err,
		)
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("resolve %s path %q: %w", PmonBinaryName, p, err)
	}
	return abs, nil
}

// PmonArgv returns the command line that runs the pmon binary at pmon
// as the monitor of command id, named name, under cfg (see [pmoncmd.Argv]).
//
// The exit command is the argv of cfg's [config.ReexecArgv.Cleanup] builder.
// Without the builder the monitor gets none, and the state files it leaves are
// folded on the next read.
func PmonArgv(cfg config.Config, pmon, id, name string) ([]string, error) {
	exitArgv, err := cfg.CleanupArgv(id)
	if errors.Is(err, config.ErrNoReexecArgv) {
		exitArgv = nil
	} else if err != nil {
		return nil, err
	}
	return pmoncmd.Argv(cfg, pmon, id, name, exitArgv), nil
}
