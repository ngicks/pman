package lifecycle

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"gotest.tools/v3/assert"

	"github.com/ngicks/cmdman/common/logdriver"
	"github.com/ngicks/cmdman/common/model"
)

// testOwner is command web with a compose-like context: one extra label and
// aliases for every hook variable.
func testOwner(hooks ...model.LifecycleHook) Owner {
	return Owner{
		Name:  "web",
		Dir:   "/wd/web",
		Env:   []string{"OWNER_VAR=owner"},
		Hooks: hooks,
		Context: model.LifecycleContext{
			Labels: map[string]string{"x.project": "proj"},
			EnvAliases: map[string]string{
				ENV_CMDMAN_LIFECYCLE_HOOK_NAME:  "X_HOOK_NAME",
				ENV_CMDMAN_LIFECYCLE_HOOK_EVENT: "X_HOOK_EVENT",
				ENV_CMDMAN_RESOURCE_KEY:         "X_RESOURCE_KEY",
				ENV_CMDMAN_RESOURCE_VALUE:       "X_RESOURCE_VALUE",
			},
		},
	}
}

// scratchHook acquires resource scratch at create_pre and releases it at
// remove_post, each with on_error.
func scratchHook(acquireOnError, releaseOnError model.OnError) model.LifecycleHook {
	return model.LifecycleHook{
		Name:     "scratch",
		Resource: "scratch",
		Events: map[model.LifecycleEvent]model.LifecycleExec{
			model.LifecycleCreatePre:  {Args: []string{"mktemp", "-d"}, OnError: acquireOnError},
			model.LifecycleRemovePost: {Args: []string{"rm", "-rf"}, OnError: releaseOnError},
		},
	}
}

// runEvent runs ev of the hooks of o alone.
func runEvent(
	ctx context.Context,
	f *fakeBackend,
	o Owner,
	opt Options,
	ev model.LifecycleEvent,
) (warnings []error, out Outcome, err error) {
	c := f.runner().call(o, opt)
	warnings, err = c.runEvent(ctx, ev)
	return warnings, c.outcome(), err
}

// putTestHolder stores a holder of resource key for o with value.
func putTestHolder(t *testing.T, f *fakeBackend, o Owner, key, value string) {
	t.Helper()
	assert.NilError(t, f.runner().PutHolder(t.Context(), Holder{
		Owner:   o.Name,
		Key:     key,
		Value:   value,
		Dir:     o.Dir,
		Env:     []string{"HOLDER_VAR=holder"},
		Context: o.Context,
	}))
}

func holderValue(f *fakeBackend, o Owner, key string) (string, bool) {
	e, ok := f.get(HolderName(o.Name, key))
	if !ok {
		return "", false
	}
	return e.Labels[LabelResourceValue], true
}

func envValue(env []string, key string) (string, bool) {
	for _, kv := range slices.Backward(env) {
		if k, v, ok := strings.Cut(kv, "="); ok && k == key {
			return v, true
		}
	}
	return "", false
}

func TestAcquireStoresValue(t *testing.T) {
	f := newFakeBackend()
	f.run = func(string, CommandSpec) fakeRun {
		return fakeRun{
			exit:   new(0),
			stdout: []string{"creating", "  /tmp/scratch.1  ", "", "   "},
			stderr: []string{"warning: noisy"},
		}
	}
	obs := &recordingObserver{}
	o := testOwner(scratchHook("", ""))
	exec := ExecCommandName(o.Name, "scratch", model.LifecycleCreatePre)

	warnings, _, err := runEvent(t.Context(), f, o, Options{Observer: obs},
		model.LifecycleCreatePre)

	assert.NilError(t, err)
	assert.Equal(t, len(warnings), 0)
	value, ok := holderValue(f, o, "scratch")
	assert.Assert(t, ok, "holder should exist")
	assert.Equal(t, value, "/tmp/scratch.1")

	holder, _ := f.get(HolderName(o.Name, "scratch"))
	decoded, err := DecodeHolder(holder)
	assert.NilError(t, err)
	assert.DeepEqual(t, decoded.Release, &Release{
		Event: model.LifecycleRemovePost, Args: []string{"rm", "-rf"}, OnError: model.OnErrorFail,
	})
	assert.DeepEqual(t, decoded.Context, o.Context)
	assert.Equal(t, holder.Labels["x.project"], "proj")
	spec := f.spec(HolderName(o.Name, "scratch"))
	assert.DeepEqual(t, spec.Argv, []string{"true"})
	assert.Equal(t, spec.LogDriver, logdriver.DriverNone)
	assert.Assert(t, spec.Replace)
	assert.Assert(t, !spec.InjectEnv)
	assert.Equal(t, spec.Dir, o.Dir)
	event, _ := envValue(spec.Env, ENV_CMDMAN_LIFECYCLE_HOOK_EVENT)
	assert.Equal(t, event, string(model.LifecycleRemovePost), "holder env is the release hook's")

	_, execLeft := f.get(exec)
	assert.Assert(t, !execLeft, "a successful exec command is removed")
	assert.DeepEqual(t, obs.phases("scratch"), []Phase{
		PhaseRunning, PhaseOutput, PhaseOutput, PhaseOutput, PhaseOutput, PhaseOutput,
		PhaseSucceeded,
	})
}

func TestExecSpec(t *testing.T) {
	f := newFakeBackend()
	var got CommandSpec
	f.run = func(_ string, spec CommandSpec) fakeRun {
		got = spec
		return fakeRun{exit: new(0)}
	}
	o := testOwner(scratchHook("", ""))
	putTestHolder(t, f, o, "scratch", "/tmp/old")

	_, _, err := runEvent(t.Context(), f, o, Options{}, model.LifecycleRemovePost)
	assert.NilError(t, err)

	assert.Equal(t, got.Name, ExecCommandName(o.Name, "scratch", model.LifecycleRemovePost))
	assert.Equal(t, got.Dir, o.Dir)
	assert.DeepEqual(t, got.Argv, []string{"rm", "-rf"})
	assert.Equal(t, got.LogDriver, logdriver.DriverK8sFile)
	assert.Assert(t, got.InjectEnv)
	assert.DeepEqual(t, got.Labels, map[string]string{
		"x.project":       "proj",
		LabelIntermediate: IntermediateExec,
		LabelOwner:        o.Name,
		LabelHook:         "scratch",
		LabelHookEvent:    string(model.LifecycleRemovePost),
	})
	for key, want := range map[string]string{
		"OWNER_VAR":                     "owner",
		ENV_CMDMAN_LIFECYCLE_HOOK_NAME:  "scratch",
		"X_HOOK_NAME":                   "scratch",
		ENV_CMDMAN_LIFECYCLE_HOOK_EVENT: string(model.LifecycleRemovePost),
		"X_HOOK_EVENT":                  string(model.LifecycleRemovePost),
		ENV_CMDMAN_RESOURCE_KEY:         "scratch",
		"X_RESOURCE_KEY":                "scratch",
		ENV_CMDMAN_RESOURCE_VALUE:       "/tmp/old",
		"X_RESOURCE_VALUE":              "/tmp/old",
		"CMDMAN_DATA_DIR":               "/data",
	} {
		v, ok := envValue(got.Env, key)
		assert.Assert(t, ok, "env %s is missing", key)
		assert.Equal(t, v, want, "env %s", key)
	}
	_, held := holderValue(f, o, "scratch")
	assert.Assert(t, !held, "a successful release removes the holder")
}

func TestHookWithoutResourceGetsNoResourceEnv(t *testing.T) {
	f := newFakeBackend()
	var got CommandSpec
	f.run = func(_ string, spec CommandSpec) fakeRun {
		got = spec
		return fakeRun{exit: new(0)}
	}
	o := testOwner(
		model.LifecycleHook{Name: "note", Events: map[model.LifecycleEvent]model.LifecycleExec{
			model.LifecycleStartPost: {Args: []string{"true"}},
		}},
	)
	o.Context = model.LifecycleContext{}

	_, _, err := runEvent(t.Context(), f, o, Options{}, model.LifecycleStartPost)

	assert.NilError(t, err)
	_, ok := envValue(got.Env, ENV_CMDMAN_RESOURCE_KEY)
	assert.Assert(t, !ok)
	_, ok = envValue(got.Env, ENV_CMDMAN_RESOURCE_VALUE)
	assert.Assert(t, !ok)
	assert.DeepEqual(t, got.Labels, map[string]string{
		LabelIntermediate: IntermediateExec,
		LabelOwner:        o.Name,
		LabelHook:         "note",
		LabelHookEvent:    string(model.LifecycleStartPost),
	})
}

func TestNonZeroExitKeepsExec(t *testing.T) {
	f := newFakeBackend()
	f.run = func(string, CommandSpec) fakeRun {
		return fakeRun{exit: new(3), stdout: []string{"/tmp/new"}}
	}
	obs := &recordingObserver{}
	o := testOwner(scratchHook("", ""))
	putTestHolder(t, f, o, "scratch", "/tmp/old")
	exec := ExecCommandName(o.Name, "scratch", model.LifecycleCreatePre)

	_, _, err := runEvent(t.Context(), f, o, Options{Observer: obs}, model.LifecycleCreatePre)

	assert.ErrorContains(t, err, "exited with code 3")
	var he *HookError
	assert.Assert(t, errors.As(err, &he))
	assert.Equal(t, he.Exec, exec)
	assert.Equal(t, he.Event, model.LifecycleCreatePre)
	assert.Assert(t, he.ExitCode != nil && *he.ExitCode == 3)
	kept, ok := f.get(exec)
	assert.Assert(t, ok, "a failed exec command is kept for inspection")
	assert.Equal(t, kept.State, model.EventTypeExited)
	value, _ := holderValue(f, o, "scratch")
	assert.Equal(t, value, "/tmp/old", "a failed acquire leaves the holder alone")
	assert.Equal(t, obs.last().Phase, PhaseFailed)
}

func TestNilExitCodeFails(t *testing.T) {
	f := newFakeBackend()
	f.run = func(string, CommandSpec) fakeRun { return fakeRun{exit: nil} }
	o := testOwner(scratchHook("", ""))

	_, _, err := runEvent(t.Context(), f, o, Options{}, model.LifecycleCreatePre)

	assert.ErrorContains(t, err, "ended without an exit code")
	_, held := holderValue(f, o, "scratch")
	assert.Assert(t, !held)
	_, kept := f.get(ExecCommandName(o.Name, "scratch", model.LifecycleCreatePre))
	assert.Assert(t, kept)
}

func TestClearsStaleExec(t *testing.T) {
	for _, state := range []model.EventType{model.EventTypeRunning, model.EventTypeCreated} {
		t.Run(string(state), func(t *testing.T) {
			f := newFakeBackend()
			o := testOwner(scratchHook("", ""))
			exec := ExecCommandName(o.Name, "scratch", model.LifecycleCreatePre)
			f.put(CommandSpec{
				Name: exec,
				Argv: []string{"sleep", "300"},
				Labels: execLabels(o.Name, o.Context.Labels, "scratch",
					model.LifecycleCreatePre),
			}, state)

			_, _, err := runEvent(t.Context(), f, o, Options{}, model.LifecycleCreatePre)
			assert.NilError(t, err)

			calls := f.callLog()
			stop := slices.Index(calls, "stop "+exec)
			remove := slices.Index(calls, "remove "+exec)
			create := slices.Index(calls, "create "+exec)
			assert.Assert(t, remove >= 0 && remove < create, "calls %v", calls)
			if state == model.EventTypeRunning {
				assert.Assert(t, stop >= 0 && stop < remove, "calls %v", calls)
			} else {
				assert.Assert(t, stop < 0,
					"a command that never started has no monitor to stop; calls %v", calls)
			}
			_, held := holderValue(f, o, "scratch")
			assert.Assert(t, held, "the hook ran and acquired the resource")
		})
	}
}

func TestCancelledStartStopsNoUnstartedExec(t *testing.T) {
	f := newFakeBackend()
	ctx, cancel := context.WithCancel(t.Context())
	f.startErr = func(string) error {
		cancel()
		return context.Canceled
	}
	o := testOwner(scratchHook("", ""))
	exec := ExecCommandName(o.Name, "scratch", model.LifecycleCreatePre)

	_, _, err := runEvent(ctx, f, o, Options{}, model.LifecycleCreatePre)

	assert.Assert(t, errors.Is(err, context.Canceled), "got %v", err)
	assert.Assert(t, !slices.Contains(f.callLog(), "stop "+exec), "calls %v", f.callLog())
	left, ok := f.get(exec)
	assert.Assert(t, ok)
	assert.Equal(t, left.State, model.EventTypeCreated)
}

func TestCancellationStopsExec(t *testing.T) {
	f := newFakeBackend()
	f.run = func(string, CommandSpec) fakeRun { return fakeRun{block: true} }
	ctx, cancel := context.WithCancel(t.Context())
	f.started = func(string) { cancel() }
	obs := &recordingObserver{}
	// ignore must not swallow a cancellation.
	o := testOwner(scratchHook(model.OnErrorIgnore, ""))
	exec := ExecCommandName(o.Name, "scratch", model.LifecycleCreatePre)

	_, _, err := runEvent(ctx, f, o, Options{Observer: obs}, model.LifecycleCreatePre)

	assert.Assert(t, errors.Is(err, context.Canceled), "got %v", err)
	assert.Assert(t, slices.Contains(f.callLog(), "stop "+exec))
	stopped, ok := f.get(exec)
	assert.Assert(t, ok)
	assert.Assert(t, stopped.State != model.EventTypeRunning)
	assert.Equal(t, obs.last().Phase, PhaseFailed)
}

func TestOnErrorContinue(t *testing.T) {
	f := newFakeBackend()
	f.run = func(string, CommandSpec) fakeRun { return fakeRun{exit: new(1)} }
	obs := &recordingObserver{}
	o := testOwner(scratchHook("", model.OnErrorContinue))
	putTestHolder(t, f, o, "scratch", "/tmp/old")

	warnings, _, err := runEvent(t.Context(), f, o, Options{Observer: obs},
		model.LifecycleRemovePost)

	assert.NilError(t, err)
	assert.Equal(t, len(warnings), 1)
	assert.ErrorContains(t, warnings[0], "exited with code 1")
	value, ok := holderValue(f, o, "scratch")
	assert.Assert(t, ok, "a failed release under continue keeps the holder")
	assert.Equal(t, value, "/tmp/old")
	assert.Equal(t, obs.last().Phase, PhaseWarning)
}

func TestOnErrorIgnore(t *testing.T) {
	f := newFakeBackend()
	f.run = func(string, CommandSpec) fakeRun { return fakeRun{exit: new(1)} }
	obs := &recordingObserver{}
	o := testOwner(scratchHook("", model.OnErrorIgnore))
	putTestHolder(t, f, o, "scratch", "/tmp/old")

	warnings, _, err := runEvent(t.Context(), f, o, Options{Observer: obs},
		model.LifecycleRemovePost)

	assert.NilError(t, err)
	assert.Equal(t, len(warnings), 0)
	_, held := holderValue(f, o, "scratch")
	assert.Assert(t, !held, "a failed release under ignore still drops the holder")
	assert.DeepEqual(t, obs.phases("scratch"), []Phase{PhaseRunning, PhaseIgnored})
	ignored := obs.last()
	assert.ErrorContains(t, ignored.Err, "exited with code 1")
	assert.Assert(t, ignored.ExitCode != nil && *ignored.ExitCode == 1)
}

func TestFailStopsTheWalk(t *testing.T) {
	f := newFakeBackend()
	f.run = func(name string, _ CommandSpec) fakeRun {
		if strings.Contains(name, ".first.") {
			return fakeRun{exit: new(1)}
		}
		return fakeRun{exit: new(0)}
	}
	o := testOwner(
		model.LifecycleHook{Name: "first", Events: map[model.LifecycleEvent]model.LifecycleExec{
			model.LifecycleStartPost: {Args: []string{"false"}},
		}},
		model.LifecycleHook{Name: "second", Events: map[model.LifecycleEvent]model.LifecycleExec{
			model.LifecycleStartPost: {Args: []string{"true"}},
		}},
	)

	_, _, err := runEvent(t.Context(), f, o, Options{}, model.LifecycleStartPost)

	assert.ErrorContains(t, err, `hook "first" start_post of web`)
	second := ExecCommandName(o.Name, "second", model.LifecycleStartPost)
	assert.Assert(t, !slices.Contains(f.callLog(), "create "+second))
}

func TestFailedHolderReplacementKeepsOldValue(t *testing.T) {
	f := newFakeBackend()
	f.run = func(string, CommandSpec) fakeRun {
		return fakeRun{exit: new(0), stdout: []string{"/tmp/new"}}
	}
	o := testOwner(scratchHook("", ""))
	putTestHolder(t, f, o, "scratch", "/tmp/old")
	holder := HolderName(o.Name, "scratch")
	f.createErr = func(spec CommandSpec) error {
		if spec.Name == holder {
			return errors.New("disk full")
		}
		return nil
	}

	_, _, err := runEvent(t.Context(), f, o, Options{}, model.LifecycleCreatePre)

	assert.ErrorContains(t, err, "disk full")
	value, _ := holderValue(f, o, "scratch")
	assert.Equal(t, value, "/tmp/old")
	_, kept := f.get(ExecCommandName(o.Name, "scratch", model.LifecycleCreatePre))
	assert.Assert(t, kept, "the exec command keeps the value that could not be stored")
}

func TestSkipsHooksWithoutTheEvent(t *testing.T) {
	f := newFakeBackend()

	warnings, _, err := runEvent(t.Context(), f, testOwner(scratchHook("", "")), Options{},
		model.LifecycleStartPre)

	assert.NilError(t, err)
	assert.Equal(t, len(warnings), 0)
	assert.Equal(t, len(f.callLog()), 0)
}

func TestRecordsFailedRelease(t *testing.T) {
	for _, onError := range []model.OnError{
		model.OnErrorFail, model.OnErrorContinue, model.OnErrorIgnore,
	} {
		t.Run(string(onError), func(t *testing.T) {
			f := newFakeBackend()
			o := testOwner(scratchHook("", onError))
			f.run = func(string, CommandSpec) fakeRun {
				return fakeRun{exit: new(0), stdout: []string{"/tmp/scratch.1"}}
			}
			_, _, err := runEvent(t.Context(), f, o, Options{}, model.LifecycleCreatePre)
			assert.NilError(t, err)
			stored, ok := f.get(HolderName(o.Name, "scratch"))
			assert.Assert(t, ok)
			want, err := DecodeHolder(stored)
			assert.NilError(t, err)
			f.run = func(string, CommandSpec) fakeRun { return fakeRun{exit: new(1)} }

			_, out, _ := runEvent(t.Context(), f, o, Options{}, model.LifecycleRemovePost)

			assert.Equal(t, len(out.FailedReleases), 1)
			failed := out.FailedReleases[0]
			assert.DeepEqual(t, failed.Holder, want)
			assert.Equal(t, failed.Holder.Value, "/tmp/scratch.1")
			assert.Equal(t, failed.OnError, onError)
			assert.Equal(t, failed.Fails(), onError == model.OnErrorFail)
			assert.Assert(t, !failed.ReportOnly, "the record copies the stored holder")
			assert.ErrorContains(t, failed.Err, `value "/tmp/scratch.1"`)
			_, held := holderValue(f, o, "scratch")
			assert.Equal(t, held, onError != model.OnErrorIgnore,
				"ignore drops the holder, and the record still has its copy")
		})
	}
}

func TestRecordsReleaseWithoutHolder(t *testing.T) {
	f := newFakeBackend()
	f.run = func(string, CommandSpec) fakeRun { return fakeRun{exit: new(1)} }
	hook := scratchHook("", model.OnErrorContinue)
	o := testOwner(hook)

	_, out, err := runEvent(t.Context(), f, o, Options{}, model.LifecycleRemovePost)

	assert.NilError(t, err)
	assert.Equal(t, len(out.FailedReleases), 1)
	failed := out.FailedReleases[0]
	assert.Assert(t, failed.ReportOnly, "no stored holder backs the record")
	h := failed.Holder
	assert.Equal(t, h.Name(), HolderName(o.Name, "scratch"))
	assert.Equal(t, h.Value, "")
	assert.DeepEqual(t, h.Release, &Release{
		Event:   model.LifecycleRemovePost,
		Args:    []string{"rm", "-rf"},
		OnError: model.OnErrorContinue,
	})
	assert.Equal(t, h.Dir, o.Dir)
	assert.DeepEqual(t, h.Env, slices.Concat(o.Env,
		f.runner().hookEnv(o.Context, hook, model.LifecycleRemovePost)))
}

func TestRecordsCancelledReleaseAsFailing(t *testing.T) {
	f := newFakeBackend()
	f.run = func(string, CommandSpec) fakeRun { return fakeRun{block: true} }
	ctx, cancel := context.WithCancel(t.Context())
	f.started = func(string) { cancel() }
	o := testOwner(scratchHook("", model.OnErrorIgnore))
	putTestHolder(t, f, o, "scratch", "/tmp/old")

	_, out, err := runEvent(ctx, f, o, Options{}, model.LifecycleRemovePost)

	assert.Assert(t, errors.Is(err, context.Canceled), "got %v", err)
	assert.Equal(t, len(out.FailedReleases), 1)
	assert.Equal(t, out.FailedReleases[0].OnError, model.OnErrorFail)
	assert.Equal(t, out.FailedReleases[0].Holder.Value, "/tmp/old")
	_, held := holderValue(f, o, "scratch")
	assert.Assert(t, held, "a cancelled release keeps the holder")
}

func TestResourceValue(t *testing.T) {
	cases := map[string]struct {
		stdout []string
		want   string
	}{
		"empty":                {nil, ""},
		"all blank":            {[]string{"", "  ", "\t"}, ""},
		"last line":            {[]string{"a", "b"}, "b"},
		"trailing blank lines": {[]string{"a", "  b \r", "", " "}, "b"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, resourceValue(tc.stdout), tc.want)
		})
	}
}

func TestLineAssemblerJoinsPartialRecords(t *testing.T) {
	var a lineAssembler
	_, ok := a.add(
		logdriver.LogLine{Stream: logdriver.StreamStdout, Partial: true, Line: []byte("ab")},
	)
	assert.Assert(t, !ok)
	_, ok = a.add(
		logdriver.LogLine{Stream: logdriver.StreamStderr, Partial: true, Line: []byte("e")},
	)
	assert.Assert(t, !ok)
	line, ok := a.add(logdriver.LogLine{Stream: logdriver.StreamStdout, Line: []byte("c\r\n")})
	assert.Assert(t, ok)
	assert.Equal(t, line, "abc")
	_, ok = a.add(
		logdriver.LogLine{Stream: logdriver.StreamStdout, Partial: true, Line: []byte("d")},
	)
	assert.Assert(t, !ok)

	assert.DeepEqual(t, a.rest(), []logdriver.LogLine{
		{Stream: logdriver.StreamStderr, Line: []byte("e")},
		{Stream: logdriver.StreamStdout, Line: []byte("d")},
	})
	assert.Equal(t, len(a.rest()), 0)
}

func TestHookExit(t *testing.T) {
	_, err := hookExit("x", new(0), nil)
	assert.NilError(t, err)
	_, err = hookExit("x", new(2), nil)
	assert.ErrorContains(t, err, "exited with code 2")
	_, err = hookExit("x", nil, nil)
	assert.ErrorContains(t, err, "ended without an exit code")
	_, err = hookExit("x", nil, errors.New("gone"))
	assert.ErrorContains(t, err, "gone")
}
