package config

import (
	"errors"
	"testing"

	"gotest.tools/v3/assert"

	"github.com/ngicks/pman/common/model"
)

// reexecBuilders fills every builder of a ReexecArgv with one that answers
// argv and err, so each Config method can be driven the same way.
func reexecBuilders(argv []string, err error) ReexecArgv {
	return ReexecArgv{
		Cleanup:     func(Config, string) ([]string, error) { return argv, err },
		Healthcheck: func(Config, string, model.HealthPhase) ([]string, error) { return argv, err },
		Attach:      func(Config, string) ([]string, error) { return argv, err },
		Logs:        func(Config, string) ([]string, error) { return argv, err },
		Widget:      func(Config, string, string) ([]string, error) { return argv, err },
	}
}

func TestConfigReexecArgv(t *testing.T) {
	methods := map[string]func(Config) ([]string, error){
		"Cleanup": func(c Config) ([]string, error) { return c.CleanupArgv("id") },
		"Healthcheck": func(c Config) ([]string, error) {
			return c.HealthcheckArgv("id", model.HealthPhaseRegular)
		},
		"Attach": func(c Config) ([]string, error) { return c.AttachArgv("id") },
		"Logs":   func(c Config) ([]string, error) { return c.LogsArgv("id") },
		"Widget": func(c Config) ([]string, error) { return c.WidgetArgv("switcher", "@1") },
	}
	errBuild := errors.New("boom")

	for name, call := range methods {
		t.Run(name, func(t *testing.T) {
			argv, err := call(Config{Reexec: reexecBuilders([]string{"/host", "x"}, nil)})
			assert.NilError(t, err)
			assert.DeepEqual(t, argv, []string{"/host", "x"})

			_, err = call(Config{})
			assert.Assert(t, errors.Is(err, ErrNoReexecArgv), "err = %v", err)
			assert.ErrorContains(t, err, name)

			_, err = call(Config{Reexec: reexecBuilders(nil, errBuild)})
			assert.Assert(t, errors.Is(err, errBuild), "err = %v", err)
			assert.ErrorContains(t, err, name)

			_, err = call(Config{Reexec: reexecBuilders(nil, nil)})
			assert.ErrorContains(t, err, "empty argv")
		})
	}
}

func TestConfigReexecArgvPassesInputs(t *testing.T) {
	cfg := Config{DataDir: "/data"}
	var got []string
	cfg.Reexec = ReexecArgv{
		Cleanup: func(c Config, id string) ([]string, error) {
			got = []string{"cleanup", c.DataDir, id}
			return []string{"/host"}, nil
		},
		Healthcheck: func(c Config, id string, phase model.HealthPhase) ([]string, error) {
			got = []string{"healthcheck", c.DataDir, id, string(phase)}
			return []string{"/host"}, nil
		},
		Attach: func(c Config, id string) ([]string, error) {
			got = []string{c.DataDir, id}
			return []string{"/host"}, nil
		},
		Widget: func(c Config, component, muxToken string) ([]string, error) {
			got = []string{c.DataDir, component, muxToken}
			return []string{"/host"}, nil
		},
	}

	_, err := cfg.CleanupArgv("abc")
	assert.NilError(t, err)
	assert.DeepEqual(t, got, []string{"cleanup", "/data", "abc"})

	_, err = cfg.HealthcheckArgv("abc", model.HealthPhaseStart)
	assert.NilError(t, err)
	assert.DeepEqual(t, got, []string{"healthcheck", "/data", "abc", "start"})

	_, err = cfg.AttachArgv("abc")
	assert.NilError(t, err)
	assert.DeepEqual(t, got, []string{"/data", "abc"})

	_, err = cfg.WidgetArgv("switcher", "@1")
	assert.NilError(t, err)
	assert.DeepEqual(t, got, []string{"/data", "switcher", "@1"})
}
