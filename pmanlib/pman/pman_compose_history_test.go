package pman

import (
	"os"
	"path/filepath"
	"testing"

	"gotest.tools/v3/assert"
)

// One project recorded through a symlink and at its real path is one row, and
// the listed directory deletes it.
func TestComposeHistoryRecordsTheRealWorkDir(t *testing.T) {
	svc := NewService(testConfig(t, t.TempDir()))
	defer svc.Close()
	ctx := t.Context()

	root, err := filepath.EvalSymlinks(t.TempDir())
	assert.NilError(t, err)
	physical, logical := filepath.Join(root, "real"), filepath.Join(root, "link")
	assert.NilError(t, os.Mkdir(physical, 0o755))
	assert.NilError(t, os.Symlink(physical, logical))

	for _, dir := range []string{logical, physical} {
		assert.NilError(t, svc.RecordComposeHistory(ctx, ComposeHistoryRequest{
			WorkDir: dir, Project: "p", File: "cmd-compose.yaml",
		}))
	}
	rows, err := svc.ListComposeHistory(ctx)
	assert.NilError(t, err)
	assert.Equal(t, len(rows), 1)
	assert.Equal(t, rows[0].WorkDir, physical)

	removed, err := svc.DeleteComposeHistory(ctx, rows[0].WorkDir, "p")
	assert.NilError(t, err)
	assert.Assert(t, removed)
}
