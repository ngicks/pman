package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/ngicks/pman/common/config"
	"github.com/ngicks/pman/common/model"
)

// ReexecArgv returns the builders with which pmanlib re-executes this binary:
// the attach, logs and tui widget commands a multiplexer pane runs, the
// cleanup command pmon runs when a monitor exits, and the healthcheck command a
// healthcheck timer runs. The wiring
// layer stores the result on [config.Config.Reexec] right after loading the
// configuration.
func ReexecArgv() config.ReexecArgv {
	return config.ReexecArgv{
		Cleanup:     cleanupArgv,
		Healthcheck: healthcheckArgv,
		Attach:      attachPaneArgv,
		Logs:        logsPaneArgv,
		Widget:      widgetPaneArgv,
	}
}

// cleanupArgv is
// `pman [--config C] <store flags> __cleanup --id <id>` (see [storeFlags]).
// The monitor's environment is not the one this process loaded its config
// from, so --config travels too: without it the cleanup could resolve another
// store.
func cleanupArgv(cfg config.Config, id string) ([]string, error) {
	argv, err := detachedArgvPrefix(cfg)
	if err != nil {
		return nil, err
	}
	return append(argv, "__cleanup", "--id", id), nil
}

// healthcheckArgv is
// `pman [--config C] <store flags> healthcheck run --phase P <id>`.
// A timer runs it far from this process, with only part of its environment,
// so it carries the same flags as cleanupArgv.
func healthcheckArgv(cfg config.Config, id string, phase model.HealthPhase) ([]string, error) {
	argv, err := detachedArgvPrefix(cfg)
	if err != nil {
		return nil, err
	}
	return append(argv, "healthcheck", "run", "--phase", string(phase), id), nil
}

// detachedArgvPrefix is paneArgvPrefix with --config, for a command another
// process runs with an environment and a working directory of its own.
func detachedArgvPrefix(cfg config.Config) ([]string, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("locate pman binary: %w", err)
	}
	confFlag, err := configFlag(cfg)
	if err != nil {
		return nil, err
	}
	return slices.Concat([]string{exe}, confFlag, storeFlags(cfg)), nil
}

// configFlag names the config file of cfg to a process with an environment and
// a working directory of its own.
//
// The config file comes from --config, else from $PMAN_CONF. Either may be
// relative to the working directory of this process, so --config carries the
// absolute path. A config file from the default location is left to the
// HOME and XDG_CONFIG_HOME of the other process.
func configFlag(cfg config.Config) ([]string, error) {
	path := cfg.ConfigPath
	if path == "" {
		path = os.Getenv(config.ENV_PMAN_CONF)
	}
	if path == "" {
		return nil, nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve config path: %w", err)
	}
	return []string{"--config", abs}, nil
}

// storeFlags is
// `[--data-dir D] [--runtime-dir R] --transient-store=true|false`, the root
// flags with which another pman process reaches the store of cfg.
func storeFlags(cfg config.Config) []string {
	var flags []string
	if cfg.DataDir != "" {
		flags = append(flags, "--data-dir", cfg.DataDir)
	}
	if cfg.RuntimeDir != "" {
		flags = append(flags, "--runtime-dir", cfg.RuntimeDir)
	}
	return append(flags, transientStoreFlag(cfg.TransientStore))
}

// transientStoreFlag is written out even when v is false: without it the config
// file or the environment of the other process could turn the setting on. The
// = form is the only one in which a bool flag takes a value.
func transientStoreFlag(v bool) string {
	return "--transient-store=" + strconv.FormatBool(v)
}

// attachPaneArgv is `pman <store flags> attach <id>`.
// Sticky-attach is the default (opt out with `--auto-exit`), so the pane stays
// open across command restarts.
func attachPaneArgv(cfg config.Config, id string) ([]string, error) {
	argv, err := paneArgvPrefix(cfg)
	if err != nil {
		return nil, err
	}
	return append(argv, "attach", id), nil
}

// logsPaneArgv is `pman <store flags> logs --sticky <id>`.
// `--sticky` mirrors the attach default: the pane stays open across command
// restarts, with injected `#|`-prefixed meta lines marking each exit.
func logsPaneArgv(cfg config.Config, id string) ([]string, error) {
	argv, err := paneArgvPrefix(cfg)
	if err != nil {
		return nil, err
	}
	return append(argv, "logs", "--sticky", id), nil
}

// paneArgvPrefix runs the pane with the running binary, and passes the store
// flags so the pane process talks to the same pman runtime as the process that
// built the pane.
func paneArgvPrefix(cfg config.Config) ([]string, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("locate pman binary: %w", err)
	}
	return append([]string{exe}, storeFlags(cfg)...), nil
}

// widgetPaneArgv is `pman [--config C] <store flags> tui widget <component>
// --no-quit [--mux-token T]`. The multiplexer server starts the pane with its
// own environment, so the config file and the store travel as flags.
//
// The running binary docks its own widgets rather than whatever pman is on
// PATH; an unresolvable executable falls back to that PATH lookup, which is the
// best a pane can do with no path to the running binary.
//
// --no-quit is not optional here: a widget docked in a frame pane must not exit
// from a keypress, or the fixture keeps a dead pane where the widget was (V6).
// An empty muxToken leaves the flag off: an empty token says no more than an
// absent one, and the argv stays one a person can rerun by hand.
func widgetPaneArgv(cfg config.Config, component, muxToken string) ([]string, error) {
	exe, err := os.Executable()
	if err != nil {
		exe = "pman"
	}
	confFlag, err := configFlag(cfg)
	if err != nil {
		return nil, err
	}
	argv := slices.Concat([]string{exe}, confFlag, storeFlags(cfg),
		[]string{"tui", "widget", component, "--no-quit"})
	if muxToken != "" {
		argv = append(argv, "--mux-token", muxToken)
	}
	return argv, nil
}
