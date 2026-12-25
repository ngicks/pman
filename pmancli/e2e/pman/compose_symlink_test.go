package pman_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ngicks/pman/pmanlib/pman"
	"github.com/ngicks/pman/pmanlib/pman/compose"
)

// symlinkedWorkdir returns the two spellings of one compose work directory: the
// real path, and a path that reaches it through a symlinked parent.
func symlinkedWorkdir(t *testing.T) (physical, logical string) {
	t.Helper()
	root := resolvedPath(t, composeWorkdir(t))
	physical = filepath.Join(root, "real", "proj")
	must(t, os.MkdirAll(physical, 0o755))
	must(t, os.Symlink(filepath.Join(root, "real"), filepath.Join(root, "link")))
	return physical, filepath.Join(root, "link", "proj")
}

// standingIn runs c in dir under the $PWD a shell that went to dir exports.
// os.Getwd answers with $PWD when it names the current directory, and exec.Cmd
// leaves $PWD alone when it is handed an environment.
func standingIn(c *Cmd, dir string) *Cmd {
	return c.InDir(dir).WithEnv("PWD=" + dir)
}

// spellings pairs the directory a project is brought up from with the directory
// it is looked up from. The subtest names land in the tmux socket path, and a
// comma there would split $TMUX.
func spellings(t *testing.T, run func(t *testing.T, up, lookup, physical string)) {
	t.Helper()
	t.Run("up logical", func(t *testing.T) {
		physical, logical := symlinkedWorkdir(t)
		run(t, logical, physical, physical)
	})
	t.Run("up physical", func(t *testing.T) {
		physical, logical := symlinkedWorkdir(t)
		run(t, physical, logical, physical)
	})
}

// A project is one project whichever spelling of its directory a verb runs in.
func TestCompose_SymlinkedWorkdirIsOneProject(t *testing.T) {
	requireTmux(t)
	spellings(t, func(t *testing.T, up, lookup, physical string) {
		ctx := testContext(t)
		env := newTestEnv(t)
		tmuxTmpdir := t.TempDir()
		t.Cleanup(func() { killDefaultTmuxServer(t, tmuxTmpdir) })

		const project, service = "symproj", "symsvc"
		writeComposeFile(t, physical, summonMuxYAML(project, service, 1))
		t.Cleanup(func() {
			cleanupProject(ctx, env, up, project)
			cleanupProject(ctx, env, lookup, project)
		})
		in := func(dir string, args ...string) *Cmd {
			return standingIn(env.Cmd(args...).WithTmuxTmpdir(tmuxTmpdir), dir)
		}
		ids := func() []string {
			var out []string
			for _, e := range env.lsJSON(ctx, "-l", "pman.compose.project="+project) {
				out = append(out, e["ID"].(string))
			}
			return out
		}

		in(up, "compose", "up", "--mux").Run(ctx, t)
		window := "pman-" + project
		waitForTmuxWindow(t, tmuxTmpdir, window, 30*time.Second)
		firstIds := ids()

		if got := in(lookup, "compose", "ps").Run(ctx, t); !strings.Contains(got, service) {
			t.Errorf("compose ps from %s does not list the project:\n%s", lookup, got)
		}
		want := compose.ProjectSelection{WorkDir: physical, Project: project}.ProjectIdentity()
		if got := tmuxWindowOptionTmpdir(t, tmuxTmpdir, window, "@pman_window"); got != want {
			t.Errorf("window identity = %q, want %q, the one of the real path", got, want)
		}

		in(lookup, "compose", "up", "--mux").Run(ctx, t)
		if got := ids(); !slices.Equal(got, firstIds) {
			t.Errorf("a second up replaced or added commands: %v, want %v", got, firstIds)
		}
		if got := tmuxWindowIDsTmpdir(t, tmuxTmpdir, window); len(got) != 1 {
			t.Errorf("a second up built another window: %v", got)
		}

		in(lookup, "compose", "down").Run(ctx, t)
		if got := ids(); len(got) != 0 {
			t.Errorf("compose down from %s left %v", lookup, got)
		}
	})
}

// The switcher stands in one spelling of the project's directory while the
// project was brought up from the other. The panel it opens in a tmux popup must
// count the project's replicas.
func TestTUIWidget_PopupManagesSymlinkedProject(t *testing.T) {
	requireTmux(t)
	spellings(t, func(t *testing.T, up, lookup, physical string) {
		ctx := testContext(t)
		env := newTestEnv(t)
		tmuxTmpdir := t.TempDir()
		t.Cleanup(func() { killDefaultTmuxServer(t, tmuxTmpdir) })

		const project, service = "sympopup", "popupsvc"
		writeComposeFile(t, physical, summonMuxYAML(project, service, 3))
		t.Cleanup(func() {
			cleanupProject(ctx, env, up, project)
			cleanupProject(ctx, env, lookup, project)
		})
		standingIn(env.Cmd("compose", "create"), up).Run(ctx, t)

		tmuxRunWithTmpdir(t, tmuxTmpdir,
			"new-session", "-d", "-s", "work", "-n", "home", "-x", "140", "-y", "40")
		client := attachTmuxClient(t, ctx, env, tmuxTmpdir, "work")
		pane := tmuxRunWithTmpdir(t, tmuxTmpdir,
			"new-window", "-d", "-a", "-t", "=work:", "-c", lookup, "-P", "-F", "#{pane_id}",
			"-e", pman.ENV_PMAN_DATA_DIR+"="+env.dataHome,
			"-e", pman.ENV_PMAN_RUNTIME_DIR+"="+env.runtimeDir,
			"-e", pman.ENV_PMAN_CONF+"="+env.confPath,
			"PWD="+lookup+" "+pmanBin+" tui widget switcher",
		)
		waitForPaneText(t, tmuxTmpdir, pane, "active", 20*time.Second)

		tmuxRunWithTmpdir(t, tmuxTmpdir, "send-keys", "-t", pane, "m")
		waitUntil(t, 20*time.Second, func() bool {
			return strings.Contains(client.Output(), "×3")
		}, "the popup never showed %s at ×3; switcher pane:\n%s\nclient:\n%q",
			service, lazyPane{t, tmuxTmpdir, pane}, lazyOutput{client})
		client.Send("q")
	})
}

// lazyPane and lazyOutput render at failure time, after the wait they explain.
type lazyPane struct {
	t                *testing.T
	tmuxTmpdir, pane string
}

func (p lazyPane) String() string { return capturePane(p.t, p.tmuxTmpdir, p.pane) }

type lazyOutput struct{ s *Session }

func (o lazyOutput) String() string { return o.s.Output() }

// down selects the project of a directory that is gone, named through a symlink
// that is still there.
func TestComposeDown_DeletedSymlinkedWorkdir(t *testing.T) {
	ctx := testContext(t)
	env := newTestEnv(t)
	physical, logical := symlinkedWorkdir(t)

	const project = "symgone"
	writeComposeFile(t, physical, composeBasicYAML(project))
	t.Cleanup(func() { cleanupProject(ctx, env, physical, project) })
	standingIn(env.Cmd("compose", "create"), logical).Run(ctx, t)
	if got := env.lsJSON(ctx, "-l", "pman.compose.project="+project); len(got) == 0 {
		t.Fatal("compose create stored no command")
	}
	must(t, os.RemoveAll(physical))

	env.Cmd("compose", "--workdir", logical, "-p", project, "down").InDir(t.TempDir()).Run(ctx, t)
	if got := env.lsJSON(ctx, "-l", "pman.compose.project="+project); len(got) != 0 {
		t.Errorf("compose down left %d commands", len(got))
	}
}
