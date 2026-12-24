package pman

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"gotest.tools/v3/assert"
)

// The transient store opens with no runtime dir there yet and needs no
// migration. Its directories are private to the user, and the data dir stays
// untouched.
func TestTransientStoreOpensFresh(t *testing.T) {
	base := t.TempDir()
	cfg := testConfig(t, base)
	cfg.DataDir = filepath.Join(base, "data")
	cfg.RuntimeDir = filepath.Join(base, "run")
	cfg.TransientStore = true
	svc := NewService(cfg)
	defer svc.Close()

	entries, err := svc.List(t.Context(), ListRequest{})
	assert.NilError(t, err)
	assert.Equal(t, len(entries), 0)

	_, err = os.Stat(filepath.Join(cfg.RuntimeDir, "transient", "data", "commands.db"))
	assert.NilError(t, err)
	for _, dir := range []string{cfg.RuntimeDir, filepath.Join(cfg.RuntimeDir, "transient")} {
		info, err := os.Stat(dir)
		assert.NilError(t, err)
		assert.Equal(t, info.Mode().Perm(), os.FileMode(0o700), dir)
	}
	_, err = os.Stat(cfg.DataDir)
	assert.Assert(t, errors.Is(err, fs.ErrNotExist), "err = %v", err)
}
