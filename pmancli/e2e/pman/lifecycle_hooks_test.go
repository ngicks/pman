package pman_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// writeHooksFile writes a --lifecycle-hooks file holding src into a temp dir
// of t and returns its path.
func writeHooksFile(t *testing.T, src string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "hooks.yaml")
	must(t, os.WriteFile(path, []byte(src), 0o644))
	return path
}

// markEveryEventHooks is a hook list whose hook mark appends
// "<hook> <event>" to marker at every lifecycle event.
func markEveryEventHooks(marker string) string {
	script := fmt.Sprintf(
		`echo "$PMAN_LIFECYCLE_HOOK_NAME $PMAN_LIFECYCLE_HOOK_EVENT" >> %s`,
		shellQuote(marker))
	var b strings.Builder
	b.WriteString("- name: mark\n")
	for _, ev := range markHookEvents {
		fmt.Fprintf(&b, "  %s: [sh, -c, %q]\n", ev, script)
	}
	return b.String()
}

// markerLines returns the lines of marker in the order they were written.
func markerLines(t *testing.T, marker string) []string {
	t.Helper()
	b, err := os.ReadFile(marker)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	must(t, err)
	return strings.Fields(strings.ReplaceAll(strings.TrimSpace(string(b)), " ", "/"))
}

// hookCommandNames returns the names of the commands lifecycle hooks left.
func hookCommandNames(names []string) []string {
	var out []string
	for _, n := range names {
		if strings.Contains(n, ".hook.") || strings.Contains(n, ".res.") {
			out = append(out, n)
		}
	}
	return out
}

func TestLifecycleHooksFireOnPlainVerbs(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newTestEnv(t)
	marker := filepath.Join(t.TempDir(), "marker")
	hooks := writeHooksFile(t, markEveryEventHooks(marker))
	name := "lc-plain"
	t.Cleanup(func() { env.cleanupCommand(ctx, name) })

	env.Cmd("create", "-n", name, "--lifecycle-hooks", hooks, "--", "sleep", "300").Run(ctx, t)
	assertMarker(t, marker, "mark/create_pre", "mark/create_post")

	cfg, _ := env.inspectJSON(ctx, name)["Config"].(map[string]any)
	stored, _ := cfg["lifecycle_hooks"].([]any)
	if len(stored) != 1 || stored[0].(map[string]any)["name"] != "mark" {
		t.Fatalf("inspect should show the lifecycle hooks, got %v", cfg["lifecycle_hooks"])
	}

	env.Cmd("start", name).Run(ctx, t)
	env.waitForState(ctx, name, "running", defaultTimeout)
	assertMarker(t, marker, "mark/create_pre", "mark/create_post",
		"mark/start_pre", "mark/start_post")

	env.Cmd("stop", name).Run(ctx, t)
	assertMarker(t, marker, "mark/create_pre", "mark/create_post",
		"mark/start_pre", "mark/start_post", "mark/stop_pre", "mark/stop_post")

	env.Cmd("stop", name).Run(ctx, t)
	assertMarker(t, marker, "mark/create_pre", "mark/create_post",
		"mark/start_pre", "mark/start_post", "mark/stop_pre", "mark/stop_post")

	env.Cmd("rm", name).Run(ctx, t)
	assertMarker(t, marker, "mark/create_pre", "mark/create_post",
		"mark/start_pre", "mark/start_post", "mark/stop_pre", "mark/stop_post",
		"mark/remove_pre", "mark/remove_post")
	if left := hookCommandNames(commandNames(ctx, t, env)); len(left) != 0 {
		t.Errorf("successful hooks leave no command behind: %q", left)
	}
}

func assertMarker(t *testing.T, marker string, want ...string) {
	t.Helper()
	if got := markerLines(t, marker); !slices.Equal(got, want) {
		t.Fatalf("hook events = %q, want %q", got, want)
	}
}

func TestLifecycleHooksRunAndRestart(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newTestEnv(t)
	marker := filepath.Join(t.TempDir(), "marker")
	hooks := writeHooksFile(t, markEveryEventHooks(marker))
	name := "lc-run"
	t.Cleanup(func() { env.cleanupCommand(ctx, name) })

	env.Cmd("run", "-n", name, "--lifecycle-hooks", hooks, "--", "sleep", "300").Run(ctx, t)
	env.waitForState(ctx, name, "running", defaultTimeout)
	assertMarker(t, marker, "mark/create_pre", "mark/create_post",
		"mark/start_pre", "mark/start_post")

	must(t, os.WriteFile(marker, nil, 0o644))
	env.Cmd("restart", name).Run(ctx, t)
	env.waitForState(ctx, name, "running", defaultTimeout)
	assertMarker(t, marker, "mark/stop_pre", "mark/stop_post",
		"mark/start_pre", "mark/start_post")
}

func TestLifecycleHooksOnError(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		event     string
		onError   string
		wantFail  bool
		wantState string
		wantNote  string
	}{
		{"start_pre", "fail", true, "created", "pman logs"},
		{"start_pre", "continue", false, "running", "(on_error: continue)"},
		{"start_pre", "ignore", false, "running", "(on_error: ignore)"},
		{"start_post", "fail", true, "running", "pman logs"},
		{"start_post", "continue", false, "running", "(on_error: continue)"},
		{"start_post", "ignore", false, "running", "(on_error: ignore)"},
	} {
		t.Run(tc.event+"-"+tc.onError, func(t *testing.T) {
			t.Parallel()
			ctx := testContext(t)
			env := newTestEnv(t)
			marker := filepath.Join(t.TempDir(), "marker")
			hooks := writeHooksFile(t, fmt.Sprintf(`
- name: gate
  %s:
    args: [sh, -c, "echo gate output; exit 3"]
    on_error: %s
- name: after
  start_post: [sh, -c, "echo after >> %s"]
`, tc.event, tc.onError, marker))
			name := "lc-onerror"
			t.Cleanup(func() { env.cleanupCommand(ctx, name) })
			env.Cmd("create", "-n", name, "--lifecycle-hooks", hooks, "--", "sleep", "300").
				Run(ctx, t)

			res := env.Cmd("start", name).Exec(ctx)

			if (res.Err != nil) != tc.wantFail {
				t.Fatalf("start error = %v, want failure %v; stderr:\n%s",
					res.Err, tc.wantFail, res.Stderr)
			}
			if tc.wantFail && !strings.Contains(res.Stderr, `hook "gate" `+tc.event) {
				t.Errorf("stderr should name the failed hook:\n%s", res.Stderr)
			}
			if !strings.Contains(res.Stderr, "exit code 3") ||
				!strings.Contains(res.Stderr, tc.wantNote) {
				t.Errorf("stderr should report exit code 3 and %q:\n%s", tc.wantNote, res.Stderr)
			}
			if !strings.Contains(res.Stderr, "gate output") {
				t.Errorf("stderr should carry the hook output:\n%s", res.Stderr)
			}
			if st := env.inspectJSON(ctx, name)["State"]; st != tc.wantState {
				t.Errorf("state = %v, want %s", st, tc.wantState)
			}
			ranAfter := len(markerLines(t, marker)) > 0
			// A failing hook under on_error fail ends the walk of its event,
			// and a failing start_pre skips the start with its start_post.
			if wantAfter := !tc.wantFail; ranAfter != wantAfter {
				t.Errorf("the later start_post hook ran = %v, want %v", ranAfter, wantAfter)
			}

			exec := name + ".hook.gate." + tc.event
			logs := env.Cmd("logs", exec).Run(ctx, t)
			if !strings.Contains(logs, "gate output") {
				t.Errorf("the failed hook command keeps its output, got %q", logs)
			}
		})
	}
}

func TestLifecycleHooksResources(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newTestEnv(t)
	dir := t.TempDir()
	released := filepath.Join(dir, "released")
	record := `echo "$PMAN_RESOURCE_KEY=$PMAN_RESOURCE_VALUE" >> ` + shellQuote(released)
	hooks := writeHooksFile(t, fmt.Sprintf(`
- name: scratch
  resource: scratch
  start_pre: [mktemp, -d]
  stop_post: [sh, -c, %q]
- name: slot
  resource: slot
  create_post: [echo, slot-1]
  remove_pre: [sh, -c, %q]
`, record+` && rmdir "$PMAN_RESOURCE_VALUE"`, record))

	t.Run("released by stop and rm", func(t *testing.T) {
		name := "lc-res"
		t.Cleanup(func() { env.cleanupCommand(ctx, name) })
		env.Cmd("run", "-n", name, "--lifecycle-hooks", hooks, "--", "sleep", "300").Run(ctx, t)
		env.waitForState(ctx, name, "running", defaultTimeout)
		holders := slices.Sorted(slices.Values(hookCommandNames(commandNames(ctx, t, env))))
		if !slices.Equal(holders, []string{name + ".res.scratch", name + ".res.slot"}) {
			t.Fatalf("holders = %q", holders)
		}
		scratch := holderValue(ctx, t, env, name+".res.scratch")
		if _, err := os.Stat(scratch); err != nil {
			t.Fatalf("the acquired scratch dir should exist: %v", err)
		}

		env.Cmd("stop", name).Run(ctx, t)
		assertLines(t, released, "scratch="+scratch)
		if _, err := os.Stat(scratch); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("stop_post should remove %s: %v", scratch, err)
		}

		env.Cmd("rm", name).Run(ctx, t)
		assertLines(t, released, "scratch="+scratch, "slot=slot-1")
		if left := hookCommandNames(commandNames(ctx, t, env)); len(left) != 0 {
			t.Errorf("released resources leave no holder: %q", left)
		}
	})

	t.Run("start resource of an exited command is released by rm", func(t *testing.T) {
		must(t, os.WriteFile(released, nil, 0o644))
		name := "lc-res-exited"
		t.Cleanup(func() { env.cleanupCommand(ctx, name) })
		env.Cmd("run", "-n", name, "--lifecycle-hooks", hooks, "--", "true").Run(ctx, t)
		env.waitForState(ctx, name, "exited", defaultTimeout)
		scratch := holderValue(ctx, t, env, name+".res.scratch")

		env.Cmd("rm", name).Run(ctx, t)

		assertLines(t, released, "scratch="+scratch, "slot=slot-1")
		if left := hookCommandNames(commandNames(ctx, t, env)); len(left) != 0 {
			t.Errorf("released resources leave no holder: %q", left)
		}
	})
}

// holderValue returns the resource value the holder name stores.
func holderValue(ctx context.Context, t *testing.T, e *testEnv, name string) string {
	t.Helper()
	cfg, _ := e.inspectJSON(ctx, name)["Config"].(map[string]any)
	labels, _ := cfg["labels"].(map[string]any)
	v, _ := labels["pman.lifecycle.resource.value"].(string)
	if v == "" {
		t.Fatalf("holder %s stores no value: %v", name, labels)
	}
	return v
}

func assertLines(t *testing.T, path string, want ...string) {
	t.Helper()
	got := fileLines(t, path)
	want = slices.Sorted(slices.Values(want))
	if !slices.Equal(got, want) {
		t.Fatalf("%s = %q, want %q", filepath.Base(path), got, want)
	}
}

func TestLifecycleHooksRestartPolicyRunsNoHooks(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newTestEnv(t)
	marker := filepath.Join(t.TempDir(), "marker")
	hooks := writeHooksFile(t, markEveryEventHooks(marker))
	name := "lc-policy"
	t.Cleanup(func() { env.cleanupCommand(ctx, name) })

	env.Cmd("run", "-n", name, "--restart", "on-failure:2", "--lifecycle-hooks", hooks,
		"--", "sh", "-c", "exit 1").Run(ctx, t)

	waitUntil(t, defaultTimeout, func() bool {
		history, _ := env.inspectJSON(ctx, name)["ExitHistory"].([]any)
		return len(history) == 3
	}, "the command should run three times")
	env.waitForState(ctx, name, "exited", defaultTimeout)
	time.Sleep(200 * time.Millisecond)
	assertMarker(t, marker, "mark/create_pre", "mark/create_post",
		"mark/start_pre", "mark/start_post")
}

func TestLifecycleHooksPlainVerbsOnComposeReplica(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newTestEnv(t)
	wd := composeWorkdir(t)
	project := "tc-lc-plain-verbs"
	marker := filepath.Join(wd, "marker.txt")
	composePath := writeComposeFile(t, wd, markedWebYAML(project, marker, "v1", 1))
	t.Cleanup(func() {
		ctx := context.Background()
		cleanupProject(ctx, env, wd, project)
		cleanupIntermediates(ctx, env, wd, project)
	})

	env.Cmd("compose", "--workdir", wd, "-f", composePath, "up").Run(ctx, t)
	name := composeReplica(ctx, env, wd, project, "web", 1)["Name"].(string)
	env.waitForState(ctx, name, "running", defaultTimeout)
	clearMarker(t, marker)

	env.Cmd("stop", name).Run(ctx, t)
	env.Cmd("rm", name).Run(ctx, t)

	want := []string{"v1 stop_pre", "v1 stop_post", "v1 remove_pre", "v1 remove_post"}
	if got := markedEvents(t, marker, "web", 1); !slices.Equal(got, want) {
		t.Errorf("hooks of web = %q, want %q", got, want)
	}
}

func TestLifecycleHooksFlag(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newTestEnv(t)

	t.Run("unknown keys are warned about", func(t *testing.T) {
		hooks := writeHooksFile(t, `
- name: note
  zzz: 1
  start_post:
    args: [true]
    retries: 2
  aaa: 2
`)
		name := "lc-flag"
		t.Cleanup(func() { env.cleanupCommand(ctx, name) })

		res := env.Cmd("create", "-n", name, "--lifecycle-hooks", hooks, "--", "true").Exec(ctx)

		if res.Err != nil {
			t.Fatalf("create failed: %v\n%s", res.Err, res.Stderr)
		}
		aaa := strings.Index(res.Stderr, `hook "note": unknown field "aaa"`)
		zzz := strings.Index(res.Stderr, `hook "note": unknown field "zzz"`)
		retries := strings.Index(res.Stderr, `hook "note": start_post: unknown field "retries"`)
		if aaa < 0 || zzz < aaa || retries < zzz {
			t.Errorf("want one warning per unknown key, in sorted order:\n%s", res.Stderr)
		}
		cfg, _ := env.inspectJSON(ctx, name)["Config"].(map[string]any)
		if stored, _ := cfg["lifecycle_hooks"].([]any); len(stored) != 1 {
			t.Errorf("the hooks are stored all the same: %v", cfg["lifecycle_hooks"])
		}
	})

	t.Run("stdin", func(t *testing.T) {
		name := "lc-flag-stdin"
		t.Cleanup(func() { env.cleanupCommand(ctx, name) })
		env.Cmd("create", "-n", name, "--lifecycle-hooks", "-", "--", "true").
			WithStdin(strings.NewReader(`[{"name": "note", "start_post": ["true"]}]`)).
			Run(ctx, t)
		cfg, _ := env.inspectJSON(ctx, name)["Config"].(map[string]any)
		if stored, _ := cfg["lifecycle_hooks"].([]any); len(stored) != 1 {
			t.Errorf("hooks read from stdin are stored: %v", cfg["lifecycle_hooks"])
		}
	})

	t.Run("invalid hooks fail the create", func(t *testing.T) {
		hooks := writeHooksFile(t, "- name: bad\n")
		env.Cmd("create", "-n", "lc-flag-bad", "--lifecycle-hooks", hooks, "--", "true").
			ExpectFail(ctx, t, "--lifecycle-hooks", `hook "bad": no lifecycle event is set`)
		if slices.Contains(commandNames(ctx, t, env), "lc-flag-bad") {
			t.Error("a create with invalid hooks stores nothing")
		}
	})
}

func TestLifecycleHooksForcedRemove(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newTestEnv(t)
	dir := t.TempDir()
	marker := filepath.Join(dir, "marker")
	record := fmt.Sprintf(`echo "$PMAN_LIFECYCLE_HOOK_NAME $PMAN_LIFECYCLE_HOOK_EVENT" >> %s`,
		shellQuote(marker))
	hooks := writeHooksFile(t, fmt.Sprintf(`
- name: port
  resource: port
  start_pre: [echo, port-1]
  stop_post: [sh, -c, %[1]q]
- name: mark
  stop_pre: [sh, -c, %[1]q]
  remove_pre: [sh, -c, %[1]q]
- name: gate
  start_post:
    args: [sh, -c, "exit 4"]
    on_error: continue
`, record))
	name := "lc-rm-force"
	t.Cleanup(func() { env.cleanupCommand(ctx, name) })
	env.Cmd("run", "-n", name, "--lifecycle-hooks", hooks, "--", "sleep", "300").Run(ctx, t)
	env.waitForState(ctx, name, "running", defaultTimeout)
	exec := name + ".hook.gate.start_post"
	if !slices.Contains(commandNames(ctx, t, env), exec) {
		t.Fatalf("the failed hook should keep %s", exec)
	}

	// The owner takes the hook command its failed hook left along; naming that
	// command too in the same call is no error.
	env.Cmd("rm", "-f", name, exec).Run(ctx, t)

	assertMarker(t, marker, "mark/remove_pre", "port/stop_post")
	if left := hookCommandNames(commandNames(ctx, t, env)); len(left) != 0 {
		t.Errorf("rm -f leaves no hook command or holder behind: %q", left)
	}
}

func TestLifecycleHooksOfUnnamedCommand(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newTestEnv(t)
	marker := filepath.Join(t.TempDir(), "marker")
	hooks := writeHooksFile(t, fmt.Sprintf(`
- name: slot
  resource: slot
  create_post: [echo, slot-1]
  remove_post: [sh, -c, %q]
`, `echo "$PMAN_RESOURCE_VALUE" >> `+shellQuote(marker)))

	id := env.Cmd("create", "--lifecycle-hooks", hooks, "--", "true").Run(ctx, t)
	t.Cleanup(func() { env.cleanupCommand(ctx, id) })

	if !slices.Contains(commandNames(ctx, t, env), id+".res.slot") {
		t.Fatalf("the holder of an unnamed command is named after its ID: %q",
			commandNames(ctx, t, env))
	}
	env.Cmd("rm", id).Run(ctx, t)
	assertMarker(t, marker, "slot-1")
}

func TestLifecycleHooksReplace(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newTestEnv(t)
	dir := t.TempDir()
	counter := filepath.Join(dir, "counter")
	released := filepath.Join(dir, "released")
	marker := filepath.Join(dir, "marker")
	acquire := fmt.Sprintf(`n=$(cat %[1]s 2>/dev/null || echo 0); n=$((n+1)); `+
		`echo $n > %[1]s; echo port-$n`, shellQuote(counter))
	hooks := writeHooksFile(t, fmt.Sprintf(`
- name: port
  resource: port
  start_pre: [sh, -c, %q]
  stop_post: [sh, -c, %q]
- name: mark
  remove_pre: [sh, -c, %q]
  remove_post: [sh, -c, %q]
`,
		acquire,
		`echo "$PMAN_RESOURCE_VALUE" >> `+shellQuote(released),
		`echo remove_pre >> `+shellQuote(marker),
		`echo remove_post >> `+shellQuote(marker)))
	name := "lc-replace"
	t.Cleanup(func() { env.cleanupCommand(ctx, name) })

	env.Cmd("run", "-n", name, "--lifecycle-hooks", hooks, "--", "true").Run(ctx, t)
	env.waitForState(ctx, name, "exited", defaultTimeout)
	oldID := env.resolvedID(ctx, name)

	env.Cmd("run", "--replace", "-n", name, "--lifecycle-hooks", hooks, "--", "sleep", "300").
		Run(ctx, t)
	env.waitForState(ctx, name, "running", defaultTimeout)

	if env.resolvedID(ctx, name) == oldID {
		t.Fatal("replace should create a new command")
	}
	assertLines(t, released, "port-1")
	assertMarker(t, marker, "remove_pre", "remove_post")
	if got := holderValue(ctx, t, env, name+".res.port"); got != "port-2" {
		t.Errorf("the new command holds %q, want port-2", got)
	}

	env.Cmd("rm", "-f", name).Run(ctx, t)
	assertLines(t, released, "port-1", "port-2")
}

func TestLifecycleHooksReplaceFailsOnFailedRemovePre(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newTestEnv(t)
	hooks := writeHooksFile(t, `
- name: gate
  remove_pre: [sh, -c, "echo keep me; exit 2"]
`)
	name := "lc-replace-kept"
	t.Cleanup(func() { env.cleanupCommand(ctx, name) })
	env.Cmd("create", "-n", name, "--lifecycle-hooks", hooks, "--", "true").Run(ctx, t)
	oldID := env.resolvedID(ctx, name)

	env.Cmd("create", "--replace", "-n", name, "--", "true").
		ExpectFail(ctx, t, `hook "gate" remove_pre`, "keep me")

	if got := env.resolvedID(ctx, name); got != oldID {
		t.Errorf("a failed remove_pre keeps the old command: id %s, want %s", got, oldID)
	}
}

func TestLifecycleHooksAutoRemove(t *testing.T) {
	t.Parallel()
	ctx := testContext(t)
	env := newTestEnv(t)

	t.Run("a resource is rejected", func(t *testing.T) {
		hooks := writeHooksFile(t, `
- name: port
  resource: port
  start_pre: [echo, port-1]
`)
		env.Cmd("run", "--rm", "-n", "lc-auto-res", "--lifecycle-hooks", hooks, "--", "true").
			ExpectFail(ctx, t,
				`hook "port": resource "port" is never released on an auto-remove command`)
		if slices.Contains(commandNames(ctx, t, env), "lc-auto-res") {
			t.Error("a rejected create stores nothing")
		}
	})

	t.Run("a stop event is rejected", func(t *testing.T) {
		hooks := writeHooksFile(t, "- name: note\n  stop_post: [\"true\"]\n")
		env.Cmd("create", "--rm", "-n", "lc-auto-stop", "--lifecycle-hooks", hooks,
			"--", "true").
			ExpectFail(ctx, t, `hook "note": stop_post never runs on an auto-remove command`)
	})

	t.Run("start hooks run", func(t *testing.T) {
		marker := filepath.Join(t.TempDir(), "marker")
		hooks := writeHooksFile(t, fmt.Sprintf("- name: note\n  start_post: [sh, -c, %q]\n",
			`echo started >> `+shellQuote(marker)))
		name := "lc-auto-start"
		t.Cleanup(func() { env.cleanupCommand(ctx, name) })

		env.Cmd("run", "--rm", "-n", name, "--lifecycle-hooks", hooks, "--", "true").Run(ctx, t)

		assertMarker(t, marker, "started")
		waitUntil(t, defaultTimeout, func() bool {
			return !slices.Contains(commandNames(ctx, t, env), name)
		}, "the command removes itself")
	})
}
