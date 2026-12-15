package monitor

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman/config"
)

// PmonBinaryName is the file name of the monitor binary. A configuration
// without [config.Config.PmonPath] looks it up on PATH.
const PmonBinaryName = "pmon"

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
// as the monitor of command id under cfg.
//
// The dirs and --config travel as flags so the monitor supervises the same
// store no matter what its own environment would resolve. The child inherits
// $CMDMAN_CONF but not --config, and without it the file-only settings the
// monitor reads (config.DefaultHooks) would fall back to the default location.
func PmonArgv(cfg config.Config, pmon, id string) []string {
	argv := []string{
		pmon,
		"--data-dir", cfg.DataDir,
		"--runtime-dir", cfg.RuntimeDir,
	}
	if cfg.ConfigPath != "" {
		argv = append(argv, "--config", cfg.ConfigPath)
	}
	return append(argv, "--id", id)
}

// newMonitorCmd builds an exec.Cmd that runs the pmon binary at pmon as
// the monitor of id. extraEnv is appended to the inherited environment; pass
// nil to inherit it unchanged.
func newMonitorCmd(cfg config.Config, pmon, id string, extraEnv []string) (*exec.Cmd, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	argv := PmonArgv(cfg, pmon, id)
	cmd := exec.Command(argv[0], argv[1:]...)
	if extraEnv != nil {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	return cmd, nil
}
