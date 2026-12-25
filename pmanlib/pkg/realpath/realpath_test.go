package realpath_test

import (
	"os"
	"path/filepath"
	"testing"

	"gotest.tools/v3/assert"

	"github.com/ngicks/pman/pmanlib/pkg/realpath"
)

// linkedTree is root/real/proj with root/link -> root/real. root is free of
// symlinks.
func linkedTree(t *testing.T) (root string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	assert.NilError(t, err)
	assert.NilError(t, os.MkdirAll(filepath.Join(root, "real", "proj"), 0o755))
	assert.NilError(t, os.Symlink(filepath.Join(root, "real"), filepath.Join(root, "link")))
	return root
}

func TestResolve(t *testing.T) {
	root := linkedTree(t)
	proj := filepath.Join(root, "real", "proj")

	for name, tc := range map[string]struct{ in, want string }{
		"empty":            {"", ""},
		"root":             {"/", "/"},
		"real path":        {proj, proj},
		"symlink":          {filepath.Join(root, "link"), filepath.Join(root, "real")},
		"symlinked parent": {filepath.Join(root, "link", "proj"), proj},
		"unclean":          {root + "/link//proj/./", proj},
		"missing":          {root + "/no/such", filepath.Join(root, "no", "such")},
		"missing below symlinked dir": {
			root + "/link/no/such", filepath.Join(root, "real", "no", "such"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, realpath.Resolve(tc.in), tc.want)
		})
	}
}

func TestResolveRelativeToSymlinkedWorkingDirectory(t *testing.T) {
	root := linkedTree(t)
	assert.NilError(t, os.Symlink(
		filepath.Join(root, "real", "proj"), filepath.Join(root, "shortcut")))
	// t.Chdir sets $PWD to the path it is given.
	t.Chdir(filepath.Join(root, "shortcut"))

	assert.Equal(t, realpath.Resolve("."), filepath.Join(root, "real", "proj"))
	assert.Equal(t, realpath.Resolve("sub"), filepath.Join(root, "real", "proj", "sub"))
	assert.Equal(t, realpath.Resolve(".."), filepath.Join(root, "real"))
}
