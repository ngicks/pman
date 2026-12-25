package compose_test

import (
	"os"
	"path/filepath"
	"testing"

	"gotest.tools/v3/assert"

	"github.com/ngicks/pman/pmanlib/pman/compose"
)

const symlinkComposeYAML = `name: symproj
commands:
  svc:
    args: [sleep, "300"]
mux:
  layouts:
    - name: solo
      root:
        command: svc
`

// linkedProject is a compose project at physical, which logical reaches through
// a symlink.
func linkedProject(t *testing.T) (physical, logical string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	assert.NilError(t, err)
	physical = filepath.Join(root, "real", "proj")
	assert.NilError(t, os.MkdirAll(physical, 0o755))
	assert.NilError(t, os.WriteFile(
		filepath.Join(physical, "cmd-compose.yaml"), []byte(symlinkComposeYAML), 0o644))
	logical = filepath.Join(root, "link")
	assert.NilError(t, os.Symlink(physical, logical))
	return physical, logical
}

func TestSelectionsUseTheRealWorkDir(t *testing.T) {
	physical, logical := linkedProject(t)
	elsewhere := t.TempDir()
	file := filepath.Join(physical, "cmd-compose.yaml")

	for name, tc := range map[string]struct {
		cwd    string
		opts   compose.NormalizeOpts
		choose func(compose.NormalizeOpts) (compose.ProjectSelection, error)
	}{
		"discovered in cwd": {logical, compose.NormalizeOpts{}, compose.LoadOrProject},
		"mux in cwd":        {logical, compose.NormalizeOpts{}, compose.SelectMuxProject},
		"listing of cwd": {
			logical, compose.NormalizeOpts{ProjectName: "symproj"}, compose.LoadOrWorkdir,
		},
		"workdir without a file": {
			elsewhere,
			compose.NormalizeOpts{WorkDir: logical, ProjectName: "symproj"},
			compose.LoadOrProject,
		},
		"file and workdir": {
			elsewhere, compose.NormalizeOpts{WorkDir: logical, File: file}, compose.LoadOrProject,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(tc.cwd)
			sel, err := tc.choose(tc.opts)
			assert.NilError(t, err)
			assert.Equal(t, sel.WorkDir, physical)
			assert.Equal(t, sel.ProjectIdentity(),
				compose.ProjectSelection{WorkDir: physical, Project: "symproj"}.ProjectIdentity())
			if sel.Spec != nil {
				assert.Equal(t, sel.Spec.ComposeFile, file)
			}
		})
	}
}

func TestSpecHashIsTheSameThroughASymlink(t *testing.T) {
	physical, logical := linkedProject(t)
	load := func(dir string) compose.ComposeSpec {
		t.Chdir(dir)
		spec, err := compose.LoadAndNormalize(compose.NormalizeOpts{})
		assert.NilError(t, err)
		return spec
	}
	assert.DeepEqual(t, load(logical), load(physical))
}

func TestRelativeWorkDirResolvesFromTheRealCwd(t *testing.T) {
	physical, logical := linkedProject(t)
	t.Chdir(logical)
	sel, err := compose.LoadOrProject(compose.NormalizeOpts{WorkDir: ".."})
	assert.NilError(t, err)
	assert.Equal(t, sel.WorkDir, filepath.Dir(physical))
}

// A symlinked compose file keeps its own name and directory: only the path to
// it is resolved.
func TestSymlinkedComposeFileIsNotFollowed(t *testing.T) {
	physical, _ := linkedProject(t)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	assert.NilError(t, err)
	file := filepath.Join(dir, "linked.yaml")
	assert.NilError(t, os.Symlink(filepath.Join(physical, "cmd-compose.yaml"), file))

	sel, err := compose.LoadOrProject(compose.NormalizeOpts{File: file})
	assert.NilError(t, err)
	assert.Equal(t, sel.Spec.ComposeFile, file)
}

func TestContextSelectionUsesTheRealWorkDir(t *testing.T) {
	physical, logical := linkedProject(t)
	lookup := func(key string) (string, bool) {
		v, ok := map[string]string{
			compose.ENV_PMAN_COMPOSE_WORK_DIR:    logical,
			compose.ENV_PMAN_COMPOSE_PROJECT:     "symproj",
			compose.ENV_PMAN_COMPOSE_COMMAND:     "svc",
			compose.ENV_PMAN_COMPOSE_SCALE_INDEX: "2",
		}[key]
		return v, ok
	}
	sel, err := compose.ResolveContextSelection(compose.NormalizeOpts{}, lookup)
	assert.NilError(t, err)
	assert.Equal(t, sel.WorkDir, physical)
	assert.Equal(t, compose.ContextScaleIndex(sel, "svc", lookup), 2)
}
