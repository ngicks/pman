package pman_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ngicks/pman/pmanlib/pman"
)

const transientFlag = "--transient-store"

func (e *testEnv) transientDir() string {
	return filepath.Join(e.runtimeDir, "transient")
}

// lsNames lists the names of the commands in every state that `ls` run with
// the root flags sees.
func (e *testEnv) lsNames(ctx context.Context, rootFlags ...string) []string {
	e.t.Helper()
	return strings.Fields(e.run(ctx, slices.Concat(rootFlags,
		[]string{"ls", "-a", "--format", "{{.Name}}"})...))
}

// runTransient runs argv as the command name in the transient store and
// returns its id.
func (e *testEnv) runTransient(ctx context.Context, name string, argv ...string) string {
	e.t.Helper()
	e.run(ctx, slices.Concat([]string{transientFlag, "run", "-n", name, "--"}, argv)...)
	e.t.Cleanup(func() {
		_, _, _ = e.exec(context.Background(), transientFlag, "rm", "-f", name)
	})
	return e.run(ctx, transientFlag, "inspect", "--format", "{{.ID}}", name)
}

func assertEmptyDir(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	must(t, err)
	if len(entries) != 0 {
		t.Fatalf("%s holds %v, want nothing", dir, entries)
	}
}

func TestTransientStore_IsSeparateFromThePersistentOne(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newTestEnv(t)

	id := env.runTransient(ctx, "tr", "/bin/sh", "-c", "echo hello-transient; exec sleep 300")
	if got := env.lsNames(ctx, transientFlag); !slices.Equal(got, []string{"tr"}) {
		t.Fatalf("ls %s = %v, want [tr]", transientFlag, got)
	}

	root := env.transientDir()
	for _, path := range []string{
		filepath.Join(root, "events.log"),
		filepath.Join(root, "data", "commands.db"),
		filepath.Join(root, "data", "commands", id, "config.json"),
		filepath.Join(root, "data", "commands", id, "state.json"),
		filepath.Join(root, "cmd", id, "pmon.sock"),
		filepath.Join(root, "cmd", id, "attach"),
		filepath.Join(root, "cmd", id, "pid"),
	} {
		if pathGone(path) {
			t.Errorf("%s does not exist", path)
		}
	}
	info, err := os.Stat(root)
	must(t, err)
	if perm := info.Mode().Perm(); perm != 0o700 {
		t.Errorf("mode of %s = %o, want 700", root, perm)
	}

	waitUntil(t, defaultTimeout, func() bool {
		return strings.Contains(env.run(ctx, transientFlag, "logs", "tr"), "hello-transient")
	}, "logs of tr lack its output")
	env.run(ctx, transientFlag, "stop", "tr")
	if got := env.run(
		ctx,
		transientFlag,
		"inspect",
		"--format",
		"{{.State}}",
		"tr",
	); got != "exited" {
		t.Errorf("state after stop = %q, want exited", got)
	}
	env.run(ctx, transientFlag, "start", "tr")

	// Everything so far ran in the transient store, so nothing else exists.
	// Any verb on the persistent store creates its database.
	assertEmptyDir(t, env.dataHome)
	entries, err := os.ReadDir(env.runtimeDir)
	must(t, err)
	if len(entries) != 1 || entries[0].Name() != "transient" {
		t.Errorf("runtime dir holds %v, want only transient", entries)
	}

	if got := env.lsNames(ctx); len(got) != 0 {
		t.Fatalf("ls without the flag = %v, want nothing", got)
	}
	env.runExpectFail(ctx, "inspect", "tr")

	// The same name is free in the other store.
	env.Create(ctx, "tr", "true")
	if got := env.lsNames(ctx); !slices.Equal(got, []string{"tr"}) {
		t.Fatalf("ls = %v, want [tr]", got)
	}

	env.run(ctx, transientFlag, "rm", "-f", "tr")
	if got := env.lsNames(ctx, transientFlag); len(got) != 0 {
		t.Fatalf("ls %s after rm = %v, want nothing", transientFlag, got)
	}
	if !pathGone(filepath.Join(root, "data", "commands", id)) {
		t.Errorf("the command dir of %s is left after rm", id)
	}
	if got := env.lsNames(ctx); !slices.Equal(got, []string{"tr"}) {
		t.Fatalf("rm in the transient store changed the persistent one: ls = %v", got)
	}
}

func TestTransientStore_NestedPmanReachesTheSameStore(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newTestEnv(t)

	env.runTransient(ctx, "outer", "/bin/sh", "-c",
		`echo "env=$PMAN_TRANSIENT_STORE"; echo "ls=$(`+shellQuote(pmanBin)+
			` ls -a --format '{{.Name}}')"; exec sleep 300`)
	var logs string
	waitUntil(t, defaultTimeout, func() bool {
		logs = env.run(ctx, transientFlag, "logs", "outer")
		return strings.Contains(logs, "ls=")
	}, "the nested ls printed nothing")
	if !strings.Contains(logs, "env=true") || !strings.Contains(logs, "ls=outer") {
		t.Fatalf("nested pman does not reach the transient store:\n%s", logs)
	}

	// A command of the persistent store gets an explicit false, whatever the
	// variable was where pman ran.
	out, stderr, err := env.execWithExtraEnv(ctx,
		[]string{pman.ENV_PMAN_TRANSIENT_STORE + "=true"},
		"--transient-store=false", "run", "-n", "persistent", "--", "sleep", "300")
	if err != nil {
		t.Fatalf("run: %v\nstdout: %s\nstderr: %s", err, out, stderr)
	}
	t.Cleanup(func() { env.cleanupCommand(context.Background(), "persistent") })
	want := pman.ENV_PMAN_TRANSIENT_STORE + "=false"
	if got := env.configEnv(ctx, "persistent"); !slices.Contains(got, want) {
		t.Errorf("stored env lacks %s: %v", want, got)
	}
}

func TestTransientStore_SwitchedOnByEnvAndConfigFile(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		conf     string
		extraEnv []string
	}{
		"env":         {extraEnv: []string{pman.ENV_PMAN_TRANSIENT_STORE + "=true"}},
		"config file": {conf: `{"transient_store": true}`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := testContext(t)
			env := newTestEnv(t)
			if tc.conf != "" {
				must(t, os.WriteFile(env.confPath, []byte(tc.conf), 0o644))
			}
			run := func(args ...string) string {
				t.Helper()
				return env.Cmd(args...).WithEnv(tc.extraEnv...).Run(ctx, t)
			}

			run("create", "-n", "tr", "--", "true")
			assertEmptyDir(t, env.dataHome)
			if got := run("ls", "-a", "--format", "{{.Name}}"); got != "tr" {
				t.Errorf("ls = %q, want tr", got)
			}
			got := run("--transient-store=false", "ls", "-a", "--format", "{{.Name}}")
			if got != "" {
				t.Errorf("ls --transient-store=false = %q, want nothing", got)
			}

			// The monitor and its exit command load the same config file and
			// environment, and still have to follow the flag.
			run("--transient-store=false", "run", "-n", "persistent", "--", "sleep", "300")
			t.Cleanup(func() {
				_ = env.Cmd("--transient-store=false", "rm", "-f", "persistent").
					Exec(context.Background())
			})
			if pathGone(filepath.Join(env.runtimeDir, "cmd")) {
				t.Errorf("the monitor does not run in the persistent store")
			}
		})
	}
}

// The exit command pmon runs removes an auto-remove command from the store the
// monitor belongs to.
func TestTransientStore_AutoRemove(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newTestEnv(t)

	id := env.run(ctx, transientFlag, "run", "--rm", "--", "/bin/sh", "-c", "sleep 1")
	commandDir := filepath.Join(env.transientDir(), "data", "commands", id)
	runtimeDir := filepath.Join(env.transientDir(), "cmd", id)
	if pathGone(commandDir) {
		t.Fatalf("command dir %s is gone while the command runs", commandDir)
	}
	waitUntil(t, defaultTimeout, func() bool {
		return pathGone(commandDir) && pathGone(runtimeDir)
	}, "the directories of %s were not removed", id)
	assertEmptyDir(t, env.dataHome)
}

func TestTransientStore_Healthcheck(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newHealthEnv(t)

	env.run(ctx, transientFlag, "run", "-n", "hc",
		"--health-cmd", `test "$PMAN_TRANSIENT_STORE" = true`, "--", "sleep", "300")
	t.Cleanup(func() {
		_, _, _ = env.exec(context.Background(), transientFlag, "rm", "-f", "hc")
	})
	env.run(ctx, transientFlag, "healthcheck", "run", "hc")
	got := env.run(ctx, transientFlag, "inspect", "--format", "{{health .Health}}", "hc")
	if got != "healthy" {
		t.Errorf("health = %q, want healthy", got)
	}
	assertEmptyDir(t, env.dataHome)
}

// A compose project, its lifecycle hooks included, stays in the transient
// store.
func TestTransientStore_Compose(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newTestEnv(t)
	wd := composeWorkdir(t)
	marker := filepath.Join(t.TempDir(), "marker")
	composePath := writeComposeFile(t, wd, `name: tr
commands:
  web:
    args: [sleep, "300"]
    hooks:
      - name: mark
        start_post: [sh, -c, 'echo "$$PMAN_TRANSIENT_STORE" > `+marker+`']
`)
	compose := func(args ...string) string {
		t.Helper()
		return env.run(ctx, slices.Concat(
			[]string{transientFlag, "compose", "--workdir", wd, "-f", composePath}, args)...)
	}
	t.Cleanup(func() {
		_, _, _ = env.exec(context.Background(),
			transientFlag, "compose", "--workdir", wd, "-f", composePath, "down")
	})

	compose("up")
	b, err := os.ReadFile(marker)
	must(t, err)
	if got := strings.TrimSpace(string(b)); got != "true" {
		t.Errorf("hook saw %s=%q, want true", pman.ENV_PMAN_TRANSIENT_STORE, got)
	}
	if got := env.lsNames(ctx, transientFlag); len(got) != 1 {
		t.Errorf("ls after up = %v, want one command", got)
	}
	compose("down")
	if got := env.lsNames(ctx, transientFlag); len(got) != 0 {
		t.Errorf("ls after down = %v, want nothing", got)
	}
	assertEmptyDir(t, env.dataHome)
}
