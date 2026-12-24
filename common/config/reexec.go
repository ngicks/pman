package config

import (
	"errors"
	"fmt"

	"github.com/ngicks/pman/common/model"
)

// ErrNoReexecArgv reports that a feature needs to re-execute the host binary
// and [Config.Reexec] carries no builder for it.
var ErrNoReexecArgv = errors.New("pman config: no re-exec argv builder")

// ReexecArgv builds the command lines with which pman re-executes its host
// binary: the processes a multiplexer pane runs, and the exit command pmon
// runs when a monitor exits. The library names no CLI verb; the host binary
// knows its own executable, flags and subcommands, and fills every builder.
// The monitor is no re-exec: it runs as the separate pmon binary, whose
// command line the pmoncmd package defines.
//
// Each builder returns the whole argv, the executable included. A nil builder
// makes the feature that needs it fail with [ErrNoReexecArgv].
//
// No layer of [Load] sets it, so it gets no partial variant of its own.
//
//kama:partial ignore
type ReexecArgv struct {
	// Cleanup returns the argv pmon runs once, when the monitor of command id
	// exits.
	Cleanup func(cfg Config, id string) ([]string, error)
	// Healthcheck returns the argv the healthcheck timer of phase runs to
	// probe command id once. The process it starts has to learn phase from it.
	Healthcheck func(cfg Config, id string, phase model.HealthPhase) ([]string, error)
	// Attach returns the argv of a pane that attaches to command id.
	Attach func(cfg Config, id string) ([]string, error)
	// Logs returns the argv of a pane that follows the logs of command id
	// across its restarts.
	Logs func(cfg Config, id string) ([]string, error)
	// Widget returns the argv of a frame pane that runs the built-in
	// component. muxToken names the multiplexer window the frame is docked
	// in, or is empty when no window was resolved.
	Widget func(cfg Config, component, muxToken string) ([]string, error)
}

// CleanupArgv returns the argv [ReexecArgv.Cleanup] builds for id under c.
func (c Config) CleanupArgv(id string) ([]string, error) {
	if c.Reexec.Cleanup == nil {
		return nil, fmt.Errorf("%w: Cleanup", ErrNoReexecArgv)
	}
	return checkArgv("Cleanup")(c.Reexec.Cleanup(c, id))
}

// HealthcheckArgv returns the argv [ReexecArgv.Healthcheck] builds for id and
// phase under c.
func (c Config) HealthcheckArgv(id string, phase model.HealthPhase) ([]string, error) {
	if c.Reexec.Healthcheck == nil {
		return nil, fmt.Errorf("%w: Healthcheck", ErrNoReexecArgv)
	}
	return checkArgv("Healthcheck")(c.Reexec.Healthcheck(c, id, phase))
}

// AttachArgv returns the argv [ReexecArgv.Attach] builds for id under c.
func (c Config) AttachArgv(id string) ([]string, error) {
	if c.Reexec.Attach == nil {
		return nil, fmt.Errorf("%w: Attach", ErrNoReexecArgv)
	}
	return checkArgv("Attach")(c.Reexec.Attach(c, id))
}

// LogsArgv returns the argv [ReexecArgv.Logs] builds for id under c.
func (c Config) LogsArgv(id string) ([]string, error) {
	if c.Reexec.Logs == nil {
		return nil, fmt.Errorf("%w: Logs", ErrNoReexecArgv)
	}
	return checkArgv("Logs")(c.Reexec.Logs(c, id))
}

// WidgetArgv returns the argv [ReexecArgv.Widget] builds for component under
// c.
func (c Config) WidgetArgv(component, muxToken string) ([]string, error) {
	if c.Reexec.Widget == nil {
		return nil, fmt.Errorf("%w: Widget", ErrNoReexecArgv)
	}
	return checkArgv("Widget")(c.Reexec.Widget(c, component, muxToken))
}

// checkArgv wraps a builder's error with the builder's name and rejects an
// empty argv, which would otherwise surface as an opaque exec failure.
func checkArgv(name string) func([]string, error) ([]string, error) {
	return func(argv []string, err error) ([]string, error) {
		if err != nil {
			return nil, fmt.Errorf("build %s argv: %w", name, err)
		}
		if len(argv) == 0 {
			return nil, fmt.Errorf("build %s argv: builder returned an empty argv", name)
		}
		return argv, nil
	}
}
