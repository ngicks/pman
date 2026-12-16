package pman_test

import (
	"context"
	"runtime"
	"strings"
	"testing"

	"github.com/ngicks/pman/pmancli/internal/libver"
	"github.com/ngicks/pman/pmanlib/pman"
)

// TestVersionCommand checks that version and its --version alias print the
// binary's and the library's versions, the toolchain that built the binary,
// and the build settings, on stdout.
func TestVersionCommand(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	for _, args := range [][]string{{"version"}, {"--version"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			got := versionLines(env.run(ctx, args...))

			// TestMain builds the binary with the toolchain running the test.
			for key, want := range map[string]string{
				"version":     libver.Version,
				"lib version": pman.Version(),
				"go version":  runtime.Version(),
				"-compiler":   runtime.Compiler,
				"GOOS":        runtime.GOOS,
				"GOARCH":      runtime.GOARCH,
			} {
				if got[key] != want {
					t.Errorf("%s = %q, want %q; all lines: %v", key, got[key], want, got)
				}
			}
		})
	}
}

// versionLines maps each "key: value" line of the version output to its
// value.
func versionLines(out string) map[string]string {
	lines := map[string]string{}
	for line := range strings.Lines(out) {
		key, value, _ := strings.Cut(strings.TrimSuffix(line, "\n"), ":")
		lines[key] = strings.TrimSpace(value)
	}
	return lines
}
